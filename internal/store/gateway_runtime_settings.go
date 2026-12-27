package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// GatewayRuntimeSettings contains only overrides, never deployment defaults.
// The server validates each group against the current deployment's capabilities.
type GatewayRuntimeSettings struct {
	Limits    json.RawMessage
	Connect   json.RawMessage
	Gemini    json.RawMessage
	WebSocket json.RawMessage
	Revisions map[string]int64
}

type SetGatewayRuntimeSettingsParams struct {
	Group          string
	Overrides      json.RawMessage
	Revision       int64 // Revision of this group, independent of all other groups.
	ActorUserID    string
	ActorSessionID string
	RequestID      string
	SourceIP       string
	At             time.Time
}

const gatewayRuntimeColumns = `limits_overrides, limits_revision, connect_overrides, connect_revision,
	gemini_overrides, gemini_revision, websocket_overrides, websocket_revision`

func scanGatewayRuntime(row rowScanner) (GatewayRuntimeSettings, error) {
	var settings GatewayRuntimeSettings
	var limits, connect, gemini, websocket int64
	if err := row.Scan(&settings.Limits, &limits, &settings.Connect, &connect,
		&settings.Gemini, &gemini, &settings.WebSocket, &websocket); err != nil {
		return GatewayRuntimeSettings{}, err
	}
	settings.Revisions = map[string]int64{
		"limits": limits, "connect": connect, "gemini": gemini, "websocket": websocket,
	}
	return settings, nil
}

// GatewayRuntimeGroup reads just the policy needed by a dashboard action.
func (s *Store) GatewayRuntimeGroup(ctx context.Context, group string) (json.RawMessage, error) {
	var query string
	switch group {
	case "connect":
		query = `SELECT connect_overrides FROM gateway_runtime_settings WHERE singleton`
	case "gemini":
		query = `SELECT gemini_overrides FROM gateway_runtime_settings WHERE singleton`
	default:
		return nil, fmt.Errorf("%w: invalid dashboard runtime group", ErrInvalid)
	}
	var overrides json.RawMessage
	err := s.db.QueryRowContext(ctx, query).Scan(&overrides)
	return overrides, mapDBError("read dashboard runtime group", err)
}

func (s *Store) GatewayRuntimeSettings(ctx context.Context) (GatewayRuntimeSettings, error) {
	settings, err := scanGatewayRuntime(s.db.QueryRowContext(ctx,
		`SELECT `+gatewayRuntimeColumns+` FROM gateway_runtime_settings WHERE singleton`))
	return settings, mapDBError("read gateway runtime settings", err)
}

func (s *Store) SetGatewayRuntimeSettings(ctx context.Context, params SetGatewayRuntimeSettingsParams) (GatewayRuntimeSettings, error) {
	if params.Revision < 1 || strings.TrimSpace(params.ActorUserID) == "" || !json.Valid(params.Overrides) {
		return GatewayRuntimeSettings{}, fmt.Errorf("%w: invalid gateway runtime settings", ErrInvalid)
	}
	// Only ever update the requested group. PostgreSQL rechecks its revision
	// after waiting for another writer, preserving concurrent saves to other groups.
	// Null restores inheritance. Strip it on write so a fully inherited
	// group reads as {}, preserving explicit false, [] and {} values.
	const update = `UPDATE gateway_runtime_settings SET `
	const returning = ` RETURNING ` + gatewayRuntimeColumns
	var query string
	switch params.Group {
	case "limits":
		query = update + `limits_overrides=jsonb_strip_nulls($1::jsonb), limits_revision=limits_revision+1
			WHERE singleton AND limits_revision=$2` + returning
	case "connect":
		query = update + `connect_overrides=jsonb_strip_nulls($1::jsonb), connect_revision=connect_revision+1
			WHERE singleton AND connect_revision=$2` + returning
	case "gemini":
		query = update + `gemini_overrides=jsonb_strip_nulls($1::jsonb), gemini_revision=gemini_revision+1
			WHERE singleton AND gemini_revision=$2` + returning
	case "websocket":
		query = update + `websocket_overrides=jsonb_strip_nulls($1::jsonb), websocket_revision=websocket_revision+1
			WHERE singleton AND websocket_revision=$2` + returning
	default:
		return GatewayRuntimeSettings{}, fmt.Errorf("%w: unknown gateway runtime group", ErrInvalid)
	}

	if params.At.IsZero() {
		params.At = s.now()
	}
	var settings GatewayRuntimeSettings
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		var owner bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM users WHERE id=$1 AND role='owner' AND status='active' FOR SHARE
		)`, params.ActorUserID).Scan(&owner); err != nil {
			return mapDBError("verify gateway settings owner", err)
		}
		if !owner {
			return fmt.Errorf("%w: active Owner required", ErrInvalid)
		}
		var err error
		settings, err = scanGatewayRuntime(tx.QueryRowContext(ctx, query, params.Overrides, params.Revision))
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: gateway runtime group revision changed", ErrConflict)
		}
		if err != nil {
			return mapDBError("update gateway runtime settings", err)
		}
		// Do not include app names, key IDs or any other submitted values.
		metadata, err := marshalSafeMetadata(map[string]any{
			"group": params.Group, "revision": settings.Revisions[params.Group],
		})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_events
			(occurred_at, actor_user_id, actor_session_id, event_type, severity,
			 success, source_ip, subject_type, subject_id, request_id, metadata)
			VALUES ($1,$2,$3,'gateway.runtime_settings_changed','warning',true,
			 $4::inet,'gateway_setting',$5,$6,$7::jsonb)`,
			params.At.UTC(), params.ActorUserID, valueOrNil(params.ActorSessionID),
			valueOrNil(params.SourceIP), params.Group, valueOrNil(params.RequestID), metadata)
		return mapDBError("audit gateway runtime settings", err)
	})
	if err != nil {
		return GatewayRuntimeSettings{}, err
	}
	return settings, nil
}
