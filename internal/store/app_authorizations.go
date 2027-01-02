package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

const (
	appAuthorizationPurpose = "app_authorization"
	AppCodeTTL              = time.Hour
)

type ConfirmAppAuthorizationParams struct {
	AppID         string
	ExpectedKeyID string
	Key           CreateAPIKeyParams
	ResetExpiry   bool
	CodeHash      []byte
	CodeChallenge string
}

func (s *Store) GetAppAPIKey(ctx context.Context, userID, appID string) (APIKey, error) {
	key, err := scanAPIKeyCore(s.db.QueryRowContext(ctx,
		`SELECT `+apiKeyCoreColumns+` FROM api_keys k WHERE user_id = $1 AND app_id = $2`, userID, appID,
	))
	return key, mapDBError("get app API key", err)
}

// ConfirmAppAuthorization issues a fresh handoff code, creating an API key
// only on first authorization. Its bool reports whether the key was created.
func (s *Store) ConfirmAppAuthorization(ctx context.Context, p ConfirmAppAuthorizationParams) (APIKey, bool, error) {
	p.Key.Name = strings.TrimSpace(p.Key.Name)
	if p.AppID == "" || p.Key.UserID == "" || p.Key.Name == "" || len(p.Key.ModelAllowlist) != 0 {
		return APIKey{}, false, fmt.Errorf("%w: invalid app authorization", ErrInvalid)
	}
	var key APIKey
	var created bool
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		// Serialize even when there is no row to lock for this app yet.
		if err := lockKeyChannelOwnerTx(ctx, tx, p.Key.UserID, true); err != nil {
			return err
		}
		current, err := scanAPIKeyCore(tx.QueryRowContext(ctx, `
			SELECT `+apiKeyCoreColumns+` FROM api_keys k
			WHERE user_id = $1 AND app_id = $2 FOR UPDATE`, p.Key.UserID, p.AppID,
		))
		now := s.now().UTC()
		switch {
		case p.ExpectedKeyID != "" && (isNoRows(err) || (err == nil && current.ID != p.ExpectedKeyID)):
			// A stale confirmation must not recreate a revoked grant or update its replacement.
			return ErrConflict
		case isNoRows(err):
			if err := s.prepareAPIKey(&p.Key); err != nil {
				return err
			}
			key, err = insertAPIKeyTx(ctx, tx, p.Key, p.AppID)
			if err != nil {
				return err
			}
			created = true
		case err != nil:
			return mapDBError("lock app API key", err)
		case current.Status != StatusActive || !current.SecretAvailable:
			return ErrConflict
		case p.Key.AllowAccountUsage != nil && !*p.Key.AllowAccountUsage && current.AllowAccountUsage:
			// Another tab may have created this grant or widened its scope
			// after the preview. Never hand out more access than confirmed.
			return ErrConflict
		case current.ChannelName == "":
			return ErrChannelRevoked
		default:
			// Reuse preserves the existing binding. Still reject a submitted
			// selection the user is not entitled to make.
			if p.Key.ChannelID != "" && p.Key.ChannelID != current.ChannelID {
				if _, err := selectKeyChannelTx(ctx, tx, p.Key.UserID, p.Key.ChannelID); err != nil {
					return err
				}
			}
			key = current
			expiry := current.ExpiresAt
			if p.ResetExpiry {
				expiry = p.Key.ExpiresAt
				if err := validateAPIKeyExpiry(expiry, now); err != nil {
					return err
				}
			} else if !expiry.IsZero() && !expiry.After(now) {
				return ErrAPIKeyExpired
			}
			if current.Name != p.Key.Name || !current.ExpiresAt.Equal(expiry) {
				key, err = scanAPIKeyCore(tx.QueryRowContext(ctx, `
					UPDATE api_keys AS k SET name = $2, expires_at = $3 WHERE id = $1
					RETURNING `+apiKeyCoreColumns, current.ID, p.Key.Name, valueOrNilTime(expiry),
				))
				if err != nil {
					return mapDBError("update app API key", err)
				}
			}
		}
		return issueOneTimeCodeTx(ctx, tx, oneTimeCode{
			Hash: p.CodeHash, Purpose: appAuthorizationPurpose, UserID: key.UserID,
			ResourceID: key.ID, Challenge: p.CodeChallenge, CreatedAt: now, ExpiresAt: now.Add(AppCodeTTL),
		})
	})
	if err != nil {
		return APIKey{}, false, err
	}
	return key, created, nil
}

func (s *Store) ConsumeAppCode(ctx context.Context, codeHash []byte, challenge string) (APIKey, error) {
	var key APIKey
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		now := s.now().UTC()
		userID, keyID, err := consumeOneTimeCodeTx(ctx, tx, appAuthorizationPurpose, codeHash, challenge, now)
		if err != nil {
			return err
		}
		key, err = scanAPIKeyCore(tx.QueryRowContext(ctx, `
			SELECT `+apiKeyCoreColumns+` FROM api_keys k
			WHERE id = $1 AND user_id = $2 AND app_id IS NOT NULL AND status = 'active'
			  AND secret_ciphertext IS NOT NULL AND (expires_at IS NULL OR expires_at > $3)
			  AND EXISTS (SELECT 1 FROM users WHERE id = $2 AND status = 'active')`,
			keyID, userID, now,
		))
		if err == nil && key.ChannelName == "" {
			return ErrNotFound
		}
		return mapDBError("get authorized app API key", err)
	})
	if err != nil {
		return APIKey{}, err
	}
	return key, nil
}
