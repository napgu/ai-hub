package store

import (
	"context"
	"database/sql"
	"time"
)

// UsageBalance holds only the values needed by relay balance readers.
type UsageBalance struct {
	ExpiresAt             *time.Time
	ReferenceRemainingUSD string
	Month                 UsageMonth // populated only for the legacy billing subtraction
}

// Read the monthly basis and available funding in one snapshot, so a payment
// cannot land between them. Token-only readers do not depend on ledger history.
func (s *Store) UsageBalance(ctx context.Context, userID, keyID string, includeMonth bool) (UsageBalance, error) {
	var out UsageBalance
	err := s.withUsageSnapshot(ctx, userID, keyID, func(tx *sql.Tx, p usagePrincipal) error {
		if !p.account {
			return ErrAccountUsageDisabled
		}
		funding, err := readUsageFundingTx(ctx, tx, userID, p.at)
		if err != nil {
			return err
		}
		out.ExpiresAt, out.ReferenceRemainingUSD = p.expires, funding.ReferenceRemainingUSD
		if includeMonth {
			out.Month, err = readUsageMonthTx(ctx, tx, userID, p.at)
		}
		return err
	})
	if err != nil {
		return UsageBalance{}, err
	}
	return out, nil
}
