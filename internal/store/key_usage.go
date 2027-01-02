package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// UsageToday counts requests by admission time. Requests includes in-flight
// and failed calls, while the charge is the sum of settled ledger rows only.
type UsageToday struct {
	Requests     int64  `json:"requests"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	ChargedUSD   string `json:"charged_usd"`
}

type usagePrincipal struct {
	at         time.Time
	account    bool
	member     bool
	expires    *time.Time
	dailyLimit *int
}

var ErrUsageKeyInactive = errors.New("usage: key no longer active")

// Recheck the live key and its grants in the same snapshot as the amounts.
// In particular, a secret that passed authentication before a permission
// change cannot use the pre-change permission to read post-change balances.
func (s *Store) withUsageSnapshot(ctx context.Context, userID, keyID string, read func(*sql.Tx, usagePrincipal) error) error {
	return s.withTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(tx *sql.Tx) error {
		p := usagePrincipal{at: s.now().UTC()}
		var visible bool
		err := tx.QueryRowContext(ctx, `SELECT k.allow_account_usage, k.allow_member_channel, k.expires_at,
			k.daily_request_limit, EXISTS (SELECT 1 FROM billing_channels c WHERE c.id=k.channel_id AND `+visibleBillingChannelSQL+`)
			FROM api_keys k JOIN users u ON u.id=k.user_id
			WHERE k.user_id=$1 AND k.id=$2 AND k.status='active' AND u.status='active'
				AND (k.expires_at IS NULL OR k.expires_at>$3)`, userID, keyID, p.at).
			Scan(&p.account, &p.member, &p.expires, &p.dailyLimit, &visible)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUsageKeyInactive
		}
		if err != nil {
			return mapDBError("check usage access", err)
		}
		if !visible {
			return ErrChannelRevoked
		}
		return read(tx, p)
	})
}

type KeyUsageSnapshot struct {
	AsOf                         time.Time
	ExpiresAt                    *time.Time
	AllowMemberChannel           bool
	DailyRequestLimit            *int
	KeyRequests, AccountRequests int64
	KeyToday, AccountToday       UsageToday
	Funding                      *UsageFundingSnapshot // nil for a key-only read
}

// KeyUsage never calls AdmitRequest or advances a period. A missing counter
// means there have been no reservations for that scope today.
func (s *Store) KeyUsage(ctx context.Context, userID, keyID string) (KeyUsageSnapshot, error) {
	var out KeyUsageSnapshot
	err := s.withUsageSnapshot(ctx, userID, keyID, func(tx *sql.Tx, p usagePrincipal) error {
		out.AsOf, out.ExpiresAt, out.AllowMemberChannel, out.DailyRequestLimit = p.at, p.expires, p.member, p.dailyLimit
		day := p.at.Truncate(24 * time.Hour)
		err := tx.QueryRowContext(ctx, `SELECT
			COALESCE(max(requests_reserved) FILTER (WHERE scope_type='key'),0),
			COALESCE(max(requests_reserved) FILTER (WHERE scope_type='user'),0)
			FROM quota_counters WHERE quota_day=$1::date AND
			((scope_type='key' AND scope_id=$2) OR ($4 AND scope_type='user' AND scope_id=$3))`,
			day.Format("2006-01-02"), keyID, userID, p.account).Scan(&out.KeyRequests, &out.AccountRequests)
		if err != nil {
			return mapDBError("read usage daily counters", err)
		}

		// Count this key and its account in one scan. In key-only mode
		// exclude all other credentials before joining the ledger.
		k, a := &out.KeyToday, &out.AccountToday
		err = tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE u.api_key_id=$2),
			COALESCE(sum(u.input_tokens) FILTER (WHERE u.api_key_id=$2),0),
			COALESCE(sum(u.output_tokens) FILTER (WHERE u.api_key_id=$2),0),
			COALESCE(sum(l.charged_usd) FILTER (WHERE u.api_key_id=$2),0)::text,
			count(*),COALESCE(sum(u.input_tokens),0),COALESCE(sum(u.output_tokens),0),
			COALESCE(sum(l.charged_usd),0)::text
			FROM usage_requests u LEFT JOIN billing_ledger_entries l
				ON l.request_id=u.request_id AND l.user_id=u.user_id AND l.entry_type='usage_charge'
			WHERE u.user_id=$1 AND ($5 OR u.api_key_id=$2)
				AND u.requested_at >= $3 AND u.requested_at <= $4`, userID, keyID, day, p.at, p.account).
			Scan(&k.Requests, &k.InputTokens, &k.OutputTokens, &k.ChargedUSD, &a.Requests, &a.InputTokens, &a.OutputTokens, &a.ChargedUSD)
		if err != nil {
			return mapDBError("read usage today", err)
		}
		if !p.account {
			out.AccountToday = UsageToday{}
			return nil
		}
		funding, err := readUsageFundingTx(ctx, tx, userID, p.at)
		if err != nil {
			return err
		}
		out.Funding = &funding
		return nil
	})
	if err != nil {
		return KeyUsageSnapshot{}, err
	}
	return out, nil
}
