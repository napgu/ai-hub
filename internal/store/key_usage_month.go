package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var (
	ErrAccountUsageDisabled   = errors.New("usage: account access disabled for this key")
	ErrUsageHistoryIncomplete = errors.New("usage: monthly charge history is incomplete")
)

// UsageMonth is settled account spending in the current UTC calendar month.
// PeriodEnd is exclusive. ChargedUSD retains the full ledger precision.
type UsageMonth struct {
	AsOf, PeriodStart, PeriodEnd time.Time
	ChargedUSD                   string
}

func (s *Store) UsageMonth(ctx context.Context, userID, keyID string) (UsageMonth, error) {
	var result UsageMonth
	err := s.withUsageSnapshot(ctx, userID, keyID, func(tx *sql.Tx, p usagePrincipal) error {
		if !p.account {
			return ErrAccountUsageDisabled
		}
		var err error
		result, err = readUsageMonthTx(ctx, tx, userID, p.at)
		return err
	})
	if err != nil {
		return UsageMonth{}, err
	}
	return result, nil
}

// The caller has already checked account access in this read-only transaction.
func readUsageMonthTx(ctx context.Context, tx *sql.Tx, userID string, at time.Time) (UsageMonth, error) {
	at = at.UTC()
	start := time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
	out := UsageMonth{AsOf: at, PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0)}

	// Runtime cleanup preserves the ledger. Consumption cleanup replaces it
	// with daily totals. Only retiring those totals can lose monthly history,
	// and only for accounts already in existence before the cutoff.
	var retired bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM information_cleanup_jobs
		WHERE category IN ('all','summaries') AND cutoff>GREATEST($2::timestamptz,u.created_at)
			AND `+effectiveInformationJobs+`
	) FROM users u WHERE u.id=$1`, userID, start).Scan(&retired)
	if err != nil {
		return UsageMonth{}, mapDBError("read monthly usage boundary", err)
	}
	if retired {
		return UsageMonth{}, ErrUsageHistoryIncomplete
	}

	// The UNION assigns each charge to its request start, including calls
	// settled after midnight. Archived UTC days must fit in the range in full.
	var missing bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(sum(charged_usd),0.000000000000)::text,
			count(*)<>count(charged_usd)
		FROM (`+retainedUsageCharges+`) l
		WHERE user_id=$1 AND usage_at>=$2 AND usage_at<$3 AND usage_until<=$4`,
		userID, start, out.PeriodEnd, at).Scan(&out.ChargedUSD, &missing)
	if err != nil {
		return UsageMonth{}, mapDBError("sum monthly usage charges", err)
	}
	if missing {
		return UsageMonth{}, ErrUsageHistoryIncomplete
	}
	return out, nil
}
