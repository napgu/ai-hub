package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// GatewaySettings controls admission of new API requests across gateway instances.
type GatewaySettings struct {
	Enabled   bool                   `json:"enabled"`
	Revision  int64                  `json:"revision"`
	UpdatedAt time.Time              `json:"updated_at"`
	Runtime   GatewayRuntimeSettings `json:"-"`
}

type SetGatewaySettingsParams struct {
	Enabled        bool
	Revision       int64 // Revision the Owner saw before making the change.
	ActorUserID    string
	ActorSessionID string
	RequestID      string
	SourceIP       string
	At             time.Time
}

func (s *Store) GatewaySettings(ctx context.Context) (GatewaySettings, error) {
	var settings GatewaySettings
	err := s.db.QueryRowContext(ctx, `SELECT enabled, revision, updated_at
		FROM gateway_settings WHERE singleton`).Scan(&settings.Enabled, &settings.Revision, &settings.UpdatedAt)
	return settings, mapDBError("read gateway settings", err)
}

// GatewayAdmission reads only the switch and the policy used by this request
// in a single snapshot. A missing row in either table prevents admission.
func (s *Store) GatewayAdmission(ctx context.Context, includeSocket bool) (GatewaySettings, error) {
	const columns = `SELECT enabled, limits_overrides, gemini_overrides`
	const source = ` FROM gateway_settings JOIN gateway_runtime_settings USING (singleton) WHERE singleton`
	var settings GatewaySettings
	var err error
	if includeSocket {
		err = s.db.QueryRowContext(ctx, columns+`, websocket_overrides`+source).Scan(
			&settings.Enabled, &settings.Runtime.Limits, &settings.Runtime.Gemini, &settings.Runtime.WebSocket)
	} else {
		err = s.db.QueryRowContext(ctx, columns+source).Scan(
			&settings.Enabled, &settings.Runtime.Limits, &settings.Runtime.Gemini)
	}
	return settings, mapDBError("read gateway admission", err)
}

func (s *Store) SetGatewaySettings(ctx context.Context, params SetGatewaySettingsParams) (GatewaySettings, error) {
	if params.Revision < 1 || strings.TrimSpace(params.ActorUserID) == "" {
		return GatewaySettings{}, fmt.Errorf("%w: invalid gateway settings", ErrInvalid)
	}
	if params.At.IsZero() {
		params.At = s.now()
	}
	params.At = params.At.UTC()
	var settings GatewaySettings
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		var previous, owner bool
		var revision int64
		if err := tx.QueryRowContext(ctx, `SELECT enabled, revision,
			EXISTS(SELECT 1 FROM users WHERE id=$1 AND role='owner' AND status='active')
			FROM gateway_settings WHERE singleton FOR UPDATE`, params.ActorUserID).Scan(&previous, &revision, &owner); err != nil {
			return mapDBError("lock gateway settings", err)
		}
		if !owner {
			return fmt.Errorf("%w: active Owner required", ErrInvalid)
		}
		if revision != params.Revision {
			return fmt.Errorf("%w: gateway settings revision changed", ErrConflict)
		}
		if err := tx.QueryRowContext(ctx, `UPDATE gateway_settings
			SET enabled=$1, revision=revision+1, updated_at=$2 WHERE singleton
			RETURNING enabled, revision, updated_at`, params.Enabled, params.At).Scan(
			&settings.Enabled, &settings.Revision, &settings.UpdatedAt); err != nil {
			return mapDBError("update gateway settings", err)
		}
		metadata, err := marshalSafeMetadata(map[string]any{
			"previous_enabled": previous, "enabled": settings.Enabled, "revision": settings.Revision,
		})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_events
			(occurred_at, actor_user_id, actor_session_id, event_type, severity,
			 success, source_ip, subject_type, subject_id, request_id, metadata)
			VALUES ($1,$2,$3,'gateway.requests_enabled_changed','warning',true,
			 $4::inet,'gateway_setting','requests_enabled',$5,$6::jsonb)`,
			params.At, params.ActorUserID, valueOrNil(params.ActorSessionID),
			valueOrNil(params.SourceIP), valueOrNil(params.RequestID), metadata)
		return mapDBError("audit gateway settings", err)
	})
	if err != nil {
		return GatewaySettings{}, err
	}
	return settings, nil
}
