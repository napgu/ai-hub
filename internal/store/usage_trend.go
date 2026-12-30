package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// UsageInterval contains no request metadata. Charges are kept as exact
// decimals, using the same settled ledger entries as the model breakdown.
type UsageInterval struct {
	Requests     int64
	InputTokens  int64
	OutputTokens int64
	ChargedUSD   string
}

// UsageTrend reads the full range once, independent of request pagination.
// Boundaries are the client's local midnights expressed as absolute instants.
// width_bucket uses a closed lower bound and open upper bound for each day.
func (s *Store) UsageTrend(ctx context.Context, userID string, boundaries []time.Time) ([]UsageInterval, error) {
	if userID == "" || len(boundaries) < 2 {
		return nil, errors.New("missing usage trend user or range")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT width_bucket(u.requested_at, $4::timestamptz[]) AS bucket,
			count(*), COALESCE(sum(u.input_tokens),0)::bigint,
			COALESCE(sum(u.output_tokens),0)::bigint,
			COALESCE(sum(l.charged_usd),0::numeric)::text
		FROM usage_requests u
		LEFT JOIN billing_ledger_entries l
		  ON l.request_id = u.request_id AND l.user_id = u.user_id AND l.entry_type = 'usage_charge'
		WHERE u.user_id = $1 AND u.requested_at >= $2 AND u.requested_at < $3
		GROUP BY bucket`, userID, boundaries[0], boundaries[len(boundaries)-1], boundaries)
	if err != nil {
		return nil, mapDBError("usage trend", err)
	}
	defer rows.Close()
	days := make([]UsageInterval, len(boundaries)-1)
	for i := range days {
		days[i].ChargedUSD = "0"
	}
	for rows.Next() {
		var day UsageInterval
		var bucket int
		if err := rows.Scan(&bucket, &day.Requests, &day.InputTokens, &day.OutputTokens, &day.ChargedUSD); err != nil {
			return nil, fmt.Errorf("scan usage trend: %w", err)
		}
		if bucket < 1 || bucket > len(days) {
			return nil, errors.New("usage trend bucket outside range")
		}
		days[bucket-1] = day
	}
	if err := rows.Err(); err != nil {
		return nil, mapDBError("usage trend", err)
	}
	return days, nil
}
