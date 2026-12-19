package store

import (
	"context"
	"database/sql"
	"time"
)

// A caller supplies a random code's digest and chooses the purpose, lifetime,
// resource and optional proof challenge. The raw code never enters the store.
type oneTimeCode struct {
	Hash       []byte
	Purpose    string
	UserID     string
	ResourceID string
	Challenge  string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

func issueOneTimeCodeTx(ctx context.Context, tx *sql.Tx, code oneTimeCode) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO one_time_codes
			(code_hash, purpose, user_id, resource_id, challenge, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		code.Hash, code.Purpose, valueOrNil(code.UserID), code.ResourceID,
		code.Challenge, code.CreatedAt, code.ExpiresAt,
	)
	return mapDBError("issue one-time code", err)
}

// Consume and apply the business operation in the same transaction. A wrong
// purpose, proof mismatch, expiry and replay are indistinguishable to callers.
func consumeOneTimeCodeTx(ctx context.Context, tx *sql.Tx, purpose string, hash []byte, challenge string, at time.Time) (userID, resourceID string, err error) {
	err = tx.QueryRowContext(ctx, `
		UPDATE one_time_codes SET used_at = $4
		WHERE purpose = $1 AND code_hash = $2 AND challenge = $3
		  AND used_at IS NULL AND expires_at > $4
		RETURNING COALESCE(user_id::text, ''), resource_id`,
		purpose, hash, challenge, at,
	).Scan(&userID, &resourceID)
	return userID, resourceID, mapDBError("consume one-time code", err)
}

func (s *Store) PurgeExpiredOneTimeCodes(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM one_time_codes WHERE expires_at <= $1`, s.now().UTC())
	if err != nil {
		return 0, mapDBError("purge expired one-time codes", err)
	}
	return result.RowsAffected()
}
