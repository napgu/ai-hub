package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const projectColumns = `id, user_id, slug, name, status, created_at, updated_at, archived_at`

func scanProject(row rowScanner) (Project, error) {
	var project Project
	err := row.Scan(
		&project.ID, &project.UserID, &project.Slug, &project.Name, &project.Status,
		&project.CreatedAt, &project.UpdatedAt, &project.ArchivedAt,
	)
	return project, err
}

type CreateProjectParams struct {
	ID     string
	UserID string
	Slug   string
	Name   string
}

func (s *Store) CreateProject(ctx context.Context, params CreateProjectParams) (Project, error) {
	params.Slug = strings.ToLower(strings.TrimSpace(params.Slug))
	params.Name = strings.TrimSpace(params.Name)
	if params.UserID == "" || params.Slug == "" || params.Name == "" {
		return Project{}, fmt.Errorf("%w: project owner, slug and name are required", ErrInvalid)
	}
	if params.ID == "" {
		var err error
		params.ID, err = newUUID()
		if err != nil {
			return Project{}, err
		}
	}
	var project Project
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockNonPendingUserTx(ctx, tx, params.UserID); err != nil {
			return err
		}
		var err error
		project, err = scanProject(tx.QueryRowContext(ctx, `
			INSERT INTO projects (id, user_id, slug, name) VALUES ($1, $2, $3, $4)
			RETURNING `+projectColumns, params.ID, params.UserID, params.Slug, params.Name,
		))
		return mapDBError("create project", err)
	})
	return project, err
}

func (s *Store) GetProject(ctx context.Context, userID, projectID string) (Project, error) {
	project, err := scanProject(s.db.QueryRowContext(ctx,
		`SELECT `+projectColumns+` FROM projects WHERE id = $1 AND user_id = $2`, projectID, userID,
	))
	return project, mapDBError("get project", err)
}

// ResolveProject only returns an active project belonging to the current user.
func (s *Store) ResolveProject(ctx context.Context, userID, slug string) (Project, error) {
	project, err := scanProject(s.db.QueryRowContext(ctx, `
		SELECT `+projectColumns+` FROM projects
		WHERE user_id = $1 AND slug = lower($2) AND status = 'active'`, userID, strings.TrimSpace(slug),
	))
	return project, mapDBError("resolve project", err)
}

func (s *Store) ListProjects(ctx context.Context, userID string) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+projectColumns+` FROM projects WHERE user_id = $1 ORDER BY created_at`, userID,
	)
	if err != nil {
		return nil, mapDBError("list projects", err)
	}
	defer rows.Close()
	result := make([]Project, 0)
	for rows.Next() {
		project, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("scan project: %w", err)
		}
		result = append(result, project)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate projects: %w", err)
	}
	return result, nil
}

func (s *Store) ArchiveProject(ctx context.Context, userID, projectID string, at time.Time) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE projects SET status = 'archived', archived_at = $3
		WHERE id = $1 AND user_id = $2 AND status = 'active'`, projectID, userID, at,
	)
	if err != nil {
		return mapDBError("archive project", err)
	}
	return requireAffected("archive project", result)
}

// An explicit channel can disappear while a key form is open. Surface this
// separately from unrelated validation errors; never substitute the default.
var ErrInvalidAPIKeyChannel = fmt.Errorf("%w: unknown API key channel", ErrInvalid)

func mapAPIKeyWriteError(operation string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "api_keys_channel_id_fkey" {
		return ErrInvalidAPIKeyChannel
	}
	return mapDBError(operation, err)
}

type CreateAPIKeyParams struct {
	ChannelID          string // Empty selects the default at insertion.
	AllowMemberChannel *bool  // nil is enabled for clients predating channel selection.
	AllowAccountUsage  *bool  // nil enables account summaries on new credentials.
	ID                 string
	PublicID           string
	KeyPrefix          string
	KeyHash            []byte
	SecretCiphertext   []byte
	UserID             string
	DefaultProjectID   string
	Name               string
	ModelAllowlist     []string
	RPMLimit           *int
	ConcurrentLimit    *int
	DailyRequestLimit  *int
	DailyTokenLimit    *int64
	CreatedAt          time.Time
	ExpiresAt          time.Time
	RotatedFromID      string
}

// Key reads alias api_keys as k. A revoked binding retains its ID so the
// user can replace it, but the private channel's current name is withheld.
// #nosec G101 -- This constant contains SQL column names and expressions, not API key values.
const apiKeyCoreColumns = `id, public_id, key_prefix, key_hash, user_id,
	default_project_id, name, status, to_json(model_allowlist)::text,
	rpm_limit, concurrent_limit, daily_request_limit, daily_token_limit,
	created_at, expires_at, last_used_at, secret_ciphertext IS NOT NULL, rotated_from_id, COALESCE(app_id, ''),
	channel_id, COALESCE((SELECT c.name FROM billing_channels c WHERE c.id=k.channel_id AND ` + visibleBillingChannelSQL + `), ''), allow_member_channel, allow_account_usage`

func scanAPIKeyCore(row rowScanner, extra ...any) (APIKey, error) {
	var key APIKey
	var allowlist []byte
	var expiresAt sql.NullTime
	fields := []any{
		&key.ID, &key.PublicID, &key.KeyPrefix, &key.KeyHash, &key.UserID,
		&key.DefaultProjectID, &key.Name, &key.Status, &allowlist, &key.RPMLimit,
		&key.ConcurrentLimit, &key.DailyRequestLimit, &key.DailyTokenLimit,
		&key.CreatedAt, &expiresAt, &key.LastUsedAt, &key.SecretAvailable,
		&key.RotatedFromID, &key.AppID, &key.ChannelID, &key.ChannelName, &key.AllowMemberChannel, &key.AllowAccountUsage,
	}
	err := row.Scan(append(fields, extra...)...)
	if err == nil {
		err = unmarshalStringArray(allowlist, &key.ModelAllowlist)
	}
	if err == nil && expiresAt.Valid {
		key.ExpiresAt = expiresAt.Time
	}
	return key, err
}

func scanAPIKeyHistory(row rowScanner) (APIKeyHistory, error) {
	var history APIKeyHistory
	err := row.Scan(
		&history.ID, &history.UserID, &history.KeyPrefix, &history.CreatedAt,
	)
	return history, err
}

func (s *Store) CreateAPIKey(ctx context.Context, params CreateAPIKeyParams) (APIKey, error) {
	if err := s.prepareAPIKey(&params); err != nil {
		return APIKey{}, err
	}
	var key APIKey
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockKeyChannelOwnerTx(ctx, tx, params.UserID, false); err != nil {
			return err
		}
		var err error
		key, err = insertAPIKeyTx(ctx, tx, params, "")
		return err
	})
	return key, err
}

func validateAPIKeyExpiry(expiry, from time.Time) error {
	if !expiry.IsZero() && (!expiry.After(from) || expiry.After(from.Add(365*24*time.Hour))) {
		return fmt.Errorf("%w: API key expiry must be within 365 days", ErrInvalid)
	}
	return nil
}

func (s *Store) prepareAPIKey(params *CreateAPIKeyParams) error {
	params.Name = strings.TrimSpace(params.Name)
	if len(params.KeyHash) != 32 || len(params.SecretCiphertext) == 0 ||
		params.PublicID == "" || params.KeyPrefix == "" ||
		params.UserID == "" || params.Name == "" || (params.ChannelID != "" && !validUUIDText(params.ChannelID)) {
		return fmt.Errorf("%w: invalid API key metadata", ErrInvalid)
	}
	if params.CreatedAt.IsZero() {
		params.CreatedAt = s.now().UTC()
	}
	if err := validateAPIKeyExpiry(params.ExpiresAt, params.CreatedAt); err != nil {
		return err
	}
	if params.ID == "" {
		var err error
		params.ID, err = newUUID()
		if err != nil {
			return err
		}
	}
	return nil
}

func insertAPIKeyTx(ctx context.Context, tx *sql.Tx, params CreateAPIKeyParams, appID string) (APIKey, error) {
	channelID, err := selectKeyChannelTx(ctx, tx, params.UserID, params.ChannelID)
	if err != nil {
		return APIKey{}, err
	}
	if params.RotatedFromID != "" {
		// Rotation must never widen the source credential's visibility.
		var allowed bool
		if err := tx.QueryRowContext(ctx, `SELECT allow_account_usage FROM api_keys
			WHERE id=$1 AND user_id=$2 FOR SHARE`, params.RotatedFromID, params.UserID).Scan(&allowed); err != nil {
			return APIKey{}, mapDBError("read previous API key usage access", err)
		}
		if !allowed {
			params.AllowAccountUsage = &allowed
		}
	}
	allowlist, err := marshalStringArray(params.ModelAllowlist)
	if err != nil {
		return APIKey{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO api_key_history (id, user_id, key_prefix, created_at)
		VALUES ($1, $2, $3, $4)`,
		params.ID, params.UserID, params.KeyPrefix, params.CreatedAt,
	); err != nil {
		return APIKey{}, mapDBError("create API key history", err)
	}
	key, err := scanAPIKeyCore(tx.QueryRowContext(ctx, `
		INSERT INTO api_keys AS k
			(id, public_id, key_prefix, key_hash, secret_ciphertext, user_id,
			 default_project_id, name, model_allowlist, rpm_limit, concurrent_limit,
			 daily_request_limit, daily_token_limit, created_at, expires_at, rotated_from_id, app_id,
			 channel_id, allow_member_channel, allow_account_usage)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8,
			ARRAY(SELECT jsonb_array_elements_text($9::jsonb)), $10, $11, $12, $13, $14, $15, $16, $17,
			$18, COALESCE($19::boolean,true), COALESCE($20::boolean,true))
		RETURNING `+apiKeyCoreColumns,
		params.ID, params.PublicID, params.KeyPrefix, params.KeyHash,
		params.SecretCiphertext, params.UserID,
		valueOrNil(params.DefaultProjectID), params.Name, allowlist,
		params.RPMLimit, params.ConcurrentLimit, params.DailyRequestLimit,
		params.DailyTokenLimit, params.CreatedAt, valueOrNilTime(params.ExpiresAt),
		valueOrNil(params.RotatedFromID), valueOrNil(appID), channelID, params.AllowMemberChannel, params.AllowAccountUsage,
	))
	return key, mapAPIKeyWriteError("create API key", err)
}

// LookupAPIKey returns key material and owning-user state in one query.
// Callers must still compare KeyHash in constant time and check expiry,
// key status, user status and model allowlist.
func (s *Store) LookupAPIKey(ctx context.Context, publicID string) (APIKey, error) {
	var key APIKey
	var allowlist []byte
	var expiresAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT k.id, k.public_id, k.key_prefix, k.key_hash, k.user_id,
			k.default_project_id, k.name, k.status, to_json(k.model_allowlist)::text,
			k.rpm_limit, k.concurrent_limit, k.daily_request_limit, k.daily_token_limit,
			k.created_at, k.expires_at, k.last_used_at,
			k.secret_ciphertext IS NOT NULL, k.rotated_from_id, u.status, p.slug, k.channel_id, k.allow_member_channel, k.allow_account_usage
		FROM api_keys k
		JOIN users u ON u.id = k.user_id
		LEFT JOIN projects p ON p.id = k.default_project_id AND p.user_id = k.user_id
		WHERE k.public_id = $1`, publicID,
	).Scan(
		&key.ID, &key.PublicID, &key.KeyPrefix, &key.KeyHash, &key.UserID,
		&key.DefaultProjectID, &key.Name, &key.Status, &allowlist, &key.RPMLimit,
		&key.ConcurrentLimit, &key.DailyRequestLimit, &key.DailyTokenLimit,
		&key.CreatedAt, &expiresAt, &key.LastUsedAt, &key.SecretAvailable,
		&key.RotatedFromID, &key.UserStatus,
		&key.DefaultProjectSlug, &key.ChannelID, &key.AllowMemberChannel, &key.AllowAccountUsage,
	)
	if err == nil && expiresAt.Valid {
		key.ExpiresAt = expiresAt.Time
	}
	if err == nil {
		err = unmarshalStringArray(allowlist, &key.ModelAllowlist)
	}
	return key, mapDBError("lookup API key", err)
}

func (s *Store) GetAPIKey(ctx context.Context, userID, keyID string) (APIKey, error) {
	key, err := scanAPIKeyCore(s.db.QueryRowContext(ctx,
		`SELECT `+apiKeyCoreColumns+` FROM api_keys k WHERE id = $1 AND user_id = $2`, keyID, userID,
	))
	return key, mapDBError("get API key", err)
}

func (s *Store) ListAPIKeys(ctx context.Context, userID string) ([]APIKey, error) {
	// last_used_at includes failed attempts. Catalog discovery and token
	// counting also do not prove the client completed a model call.
	// Daily aggregates preserve this evidence after detail retention expires.
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+apiKeyCoreColumns+`, EXISTS (
			SELECT 1 FROM usage_requests u
			WHERE u.user_id = $1 AND u.api_key_id = k.id
			  AND u.endpoint NOT IN ('models', 'messages.count_tokens', 'alpha.search')
			  AND u.state IN ('completed', 'degraded')
			  AND u.http_status BETWEEN 200 AND 299 AND u.error_code IS NULL
		) OR k.id IN (
			SELECT d.api_key_id FROM usage_daily d
			WHERE d.user_id = $1 AND d.status_class = 2 AND d.error_code IS NULL
			  AND d.endpoint NOT IN ('models', 'messages.count_tokens', 'alpha.search')
			  AND d.request_count > d.error_count
		) FROM api_keys k
		WHERE k.user_id = $1 ORDER BY k.created_at DESC`, userID,
	)
	if err != nil {
		return nil, mapDBError("list API keys", err)
	}
	defer rows.Close()
	result := make([]APIKey, 0)
	for rows.Next() {
		var successful bool
		key, err := scanAPIKeyCore(rows, &successful)
		if err != nil {
			return nil, fmt.Errorf("scan API key: %w", err)
		}
		key.HasSuccessfulRequest = successful
		result = append(result, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate API keys: %w", err)
	}
	return result, nil
}

// GetAPIKeySecret is the only store method that loads encrypted API key
// material. Callers must decrypt and independently verify the canonical key,
// public ID and stored HMAC before returning plaintext.
func (s *Store) GetAPIKeySecret(ctx context.Context, userID, keyID string) (APIKeySecret, error) {
	if userID == "" || keyID == "" {
		return APIKeySecret{}, fmt.Errorf("%w: API key owner and id are required", ErrInvalid)
	}
	var secret APIKeySecret
	err := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, public_id, key_prefix, key_hash, secret_ciphertext
		FROM api_keys WHERE id = $1 AND user_id = $2`, keyID, userID,
	).Scan(
		&secret.ID, &secret.UserID, &secret.PublicID, &secret.KeyPrefix,
		&secret.KeyHash, &secret.SecretCiphertext,
	)
	return secret, mapDBError("get API key secret", err)
}

// SetAPIKeyStatus changes an active credential between active and disabled.
// The bool reports whether a database mutation was necessary.
func (s *Store) SetAPIKeyStatus(
	ctx context.Context,
	userID, keyID, status string,
	at time.Time,
) (APIKey, bool, error) {
	status = strings.TrimSpace(status)
	if userID == "" || keyID == "" || (status != StatusActive && status != StatusDisabled) {
		return APIKey{}, false, fmt.Errorf("%w: invalid API key status", ErrInvalid)
	}
	if at.IsZero() {
		at = s.now().UTC()
	} else {
		at = at.UTC()
	}
	var key APIKey
	changed := false
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		current, err := scanAPIKeyCore(tx.QueryRowContext(ctx, `
			SELECT `+apiKeyCoreColumns+` FROM api_keys k
			WHERE id = $1 AND user_id = $2 FOR UPDATE`, keyID, userID,
		))
		if err != nil {
			return mapDBError("lock API key status", err)
		}
		if current.Status == status {
			key = current
			return nil
		}
		if status == StatusActive && !current.ExpiresAt.IsZero() && !current.ExpiresAt.After(at) {
			return fmt.Errorf("enable API key: %w", ErrAPIKeyExpired)
		}
		key, err = scanAPIKeyCore(tx.QueryRowContext(ctx, `
			UPDATE api_keys AS k SET status = $3
			WHERE id = $1 AND user_id = $2
			RETURNING `+apiKeyCoreColumns, keyID, userID, status,
		))
		if err != nil {
			return mapDBError("set API key status", err)
		}
		changed = true
		return nil
	})
	if err != nil {
		return APIKey{}, false, err
	}
	return key, changed, nil
}

// SetAPIKeyChannel changes only the caller's credential. Repeating the same
// selection does not produce a second audit event.
func (s *Store) SetAPIKeyChannel(ctx context.Context, actor BillingWriteParams, keyID, channelID string, allowMember bool) (APIKey, error) {
	if !validUUIDText(actor.ActorUserID) || !validUUIDText(keyID) || !validUUIDText(channelID) {
		return APIKey{}, fmt.Errorf("%w: invalid API key channel selection", ErrInvalid)
	}
	actor.At = normalizedBillingTime(actor.At, s.now)
	var key APIKey
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockKeyChannelOwnerTx(ctx, tx, actor.ActorUserID, false); err != nil {
			return err
		}
		current, err := scanAPIKeyCore(tx.QueryRowContext(ctx, `SELECT `+apiKeyCoreColumns+`
			FROM api_keys k WHERE id=$1 AND user_id=$2 FOR UPDATE`, keyID, actor.ActorUserID))
		if err != nil {
			return mapDBError("lock API key channel", err)
		}
		if _, err := selectKeyChannelTx(ctx, tx, actor.ActorUserID, channelID); err != nil {
			return err
		}
		if current.ChannelID == channelID && current.AllowMemberChannel == allowMember {
			key = current
			return nil
		}
		key, err = scanAPIKeyCore(tx.QueryRowContext(ctx, `UPDATE api_keys AS k SET channel_id=$3, allow_member_channel=$4
			WHERE id=$1 AND user_id=$2 RETURNING `+apiKeyCoreColumns, keyID, actor.ActorUserID, channelID, allowMember))
		if err != nil {
			return mapAPIKeyWriteError("change API key channel", err)
		}
		return appendBillingAuditTx(ctx, tx, actor, "api_key.channel_changed", "api_key", keyID, map[string]any{
			"previous_channel_id": current.ChannelID, "previous_allow_member_channel": current.AllowMemberChannel,
			"channel_id": channelID, "allow_member_channel": allowMember,
		})
	})
	return key, err
}

// SetAPIKeyUsageAccess only changes the caller's own key. The audit and
// permission changes commit together, including when the key is disabled.
func (s *Store) SetAPIKeyUsageAccess(ctx context.Context, actor BillingWriteParams, keyID string, allow bool) error {
	if !validUUIDText(actor.ActorUserID) || !validUUIDText(keyID) {
		return fmt.Errorf("%w: invalid API key usage access", ErrInvalid)
	}
	actor.At = normalizedBillingTime(actor.At, s.now)
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockAPIKeyOwnerTx(ctx, tx, actor.ActorUserID, true); err != nil {
			return err
		}
		var current bool
		if err := tx.QueryRowContext(ctx, `SELECT allow_account_usage FROM api_keys
			WHERE id=$1 AND user_id=$2 FOR UPDATE`, keyID, actor.ActorUserID).Scan(&current); err != nil {
			return mapDBError("lock API key usage access", err)
		}
		if current == allow {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET allow_account_usage=$3
			WHERE id=$1 AND user_id=$2`, keyID, actor.ActorUserID, allow); err != nil {
			return mapAPIKeyWriteError("change API key usage access", err)
		}
		if allow {
			// Pending Connect codes were issued for a key-only grant.
			if _, err := tx.ExecContext(ctx, `DELETE FROM one_time_codes
				WHERE app_key_id=$1 AND used_at IS NULL`, keyID); err != nil {
				return mapDBError("invalidate restricted app grants", err)
			}
		}
		return appendBillingAuditTx(ctx, tx, actor, "api_key.usage_access_changed", "api_key", keyID, map[string]any{
			"previous_allow_account_usage": current, "allow_account_usage": allow,
		})
	})
}

// SetAPIKeyExpiry changes the expiry without changing the key's enabled state.
// A zero expiry means the key never expires.
func (s *Store) SetAPIKeyExpiry(
	ctx context.Context,
	userID, keyID string,
	expiresAt, at time.Time,
) (APIKey, bool, error) {
	if userID == "" || keyID == "" {
		return APIKey{}, false, fmt.Errorf("%w: API key owner and id are required", ErrInvalid)
	}
	if at.IsZero() {
		at = s.now().UTC()
	} else {
		at = at.UTC()
	}
	expiresAt = expiresAt.UTC()
	if err := validateAPIKeyExpiry(expiresAt, at); err != nil {
		return APIKey{}, false, err
	}
	var key APIKey
	changed := false
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		current, err := scanAPIKeyCore(tx.QueryRowContext(ctx, `
			SELECT `+apiKeyCoreColumns+` FROM api_keys k
			WHERE id = $1 AND user_id = $2 FOR UPDATE`, keyID, userID,
		))
		if err != nil {
			return mapDBError("lock API key expiry", err)
		}
		if current.ExpiresAt.Equal(expiresAt) || (current.ExpiresAt.IsZero() && expiresAt.IsZero()) {
			key = current
			return nil
		}
		key, err = scanAPIKeyCore(tx.QueryRowContext(ctx, `
			UPDATE api_keys AS k SET expires_at = $3
			WHERE id = $1 AND user_id = $2
			RETURNING `+apiKeyCoreColumns, keyID, userID, valueOrNilTime(expiresAt),
		))
		if err != nil {
			return mapDBError("set API key expiry", err)
		}
		changed = true
		return nil
	})
	if err != nil {
		return APIKey{}, false, err
	}
	return key, changed, nil
}

// DeleteAPIKey permanently removes authentication and management material but
// leaves its immutable history identity available to existing accounting rows.
func (s *Store) DeleteAPIKey(ctx context.Context, userID, keyID string) (APIKeyHistory, error) {
	if userID == "" || keyID == "" {
		return APIKeyHistory{}, fmt.Errorf("%w: API key owner and id are required", ErrInvalid)
	}
	history, err := scanAPIKeyHistory(s.db.QueryRowContext(ctx, `
		WITH deleted AS (
			DELETE FROM api_keys WHERE id = $1 AND user_id = $2
			RETURNING id
		)
		SELECT h.id, h.user_id, h.key_prefix, h.created_at
		FROM api_key_history h JOIN deleted d ON d.id = h.id`, keyID, userID,
	))
	return history, mapDBError("delete API key", err)
}

func (s *Store) RecordAPIKeyUse(ctx context.Context, keyID string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE api_keys SET last_used_at = $2 WHERE id = $1`, keyID, at,
	)
	if err != nil {
		return mapDBError("record API key use", err)
	}
	return nil
}

func valueOrNilTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value
}
