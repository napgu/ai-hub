package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// UsageFundingSnapshot is an account-wide reference, never an admission
// decision. It deliberately has no user, provider, seller or ledger details.
type UsageFundingSnapshot struct {
	PersonalRemainingUSD  string              `json:"personal_remaining_usd"`
	SharedReferenceUSD    string              `json:"shared_reference_usd"`
	ReferenceRemainingUSD string              `json:"reference_remaining_usd"`
	Wallet                UsageWallet         `json:"wallet"`
	Subscriptions         []UsageSubscription `json:"subscriptions"`
	Groups                []UsageGroup        `json:"groups"`
}

type UsageWallet struct {
	BalanceGuga   string `json:"balance_guga"`
	ChargeEnabled bool   `json:"charge_enabled"`
	Priority      int    `json:"priority"`
	AvailableUSD  string `json:"available_usd"`
}

type UsageSubscription struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	Source            string     `json:"source"`
	Priority          int        `json:"priority"`
	ChargeEnabled     bool       `json:"charge_enabled"`
	UnavailableReason string     `json:"unavailable_reason,omitempty"`
	ModelIDs          []string   `json:"model_ids"`
	PeriodDays        int        `json:"period_days"`
	PeriodNumber      int        `json:"period_number"`
	PeriodStartsAt    time.Time  `json:"period_starts_at"`
	PeriodEndsAt      time.Time  `json:"period_ends_at"`
	ResetsAt          *time.Time `json:"resets_at"`
	ExpiresAt         *time.Time `json:"expires_at"`
	AllowanceUSD      string     `json:"allowance_usd"`
	UsedUSD           string     `json:"used_usd"`
	RemainingUSD      string     `json:"remaining_usd"`
}

type UsageGroup struct {
	ID                string    `json:"id"`
	Shared            bool      `json:"shared"`
	Priority          int       `json:"priority"`
	PeriodStartsAt    time.Time `json:"period_starts_at"`
	*UsageGroupPeriod           // nil until the first period starts
}

type UsageGroupPeriod struct {
	PeriodNumber       int        `json:"period_number"`
	PeriodEndsAt       time.Time  `json:"period_ends_at"`
	ResetsAt           *time.Time `json:"resets_at"`
	ExpiresAt          *time.Time `json:"expires_at"`
	MemberLimitUSD     *string    `json:"member_limit_usd"`
	MemberUsedUSD      string     `json:"member_used_usd"`
	MemberRemainingUSD *string    `json:"member_remaining_usd"`
	MemberAvailableUSD string     `json:"member_available_usd"`
}

const usageFundingZero = "0.000000000000"

// The caller authenticates the key and authorizes account visibility inside
// this same read-only snapshot. Key model/channel filters do not change it.
func readUsageFundingTx(ctx context.Context, tx *sql.Tx, userID string, at time.Time) (UsageFundingSnapshot, error) {
	var snapshot UsageFundingSnapshot
	w := &snapshot.Wallet
	// The historical balance_usd column stores signed Guga. Only positive,
	// enabled balances offset API charges, at one USD per Guga.
	err := tx.QueryRowContext(ctx, `SELECT balance_usd::text, NOT cash_source_disabled, cash_priority,
		(CASE WHEN cash_source_disabled THEN 0 ELSE GREATEST(balance_usd,0) END)::numeric(30,12)::text
		FROM billing_accounts WHERE user_id=$1`, userID).Scan(&w.BalanceGuga, &w.ChargeEnabled, &w.Priority, &w.AvailableUSD)
	if err != nil {
		return snapshot, mapDBError("read usage wallet", err)
	}
	snapshot.PersonalRemainingUSD = w.AvailableUSD
	snapshot.SharedReferenceUSD = usageFundingZero
	if err := snapshot.readSubscriptions(ctx, tx, userID, at); err != nil {
		return UsageFundingSnapshot{}, err
	}
	if err := snapshot.readGroups(ctx, tx, userID, at); err != nil {
		return UsageFundingSnapshot{}, err
	}
	snapshot.ReferenceRemainingUSD, err = billingAdd(snapshot.PersonalRemainingUSD, snapshot.SharedReferenceUSD)
	return snapshot, err
}

// Select one effective entitlement per subscription, including a renewal that
// has started while the account was idle. A new period starts at full value.
// The source plan survives unbinding. Only a live renewal binding can keep a
// depleted final period open (endDepletedUnboundBillingSubscriptionsTx).
func (s *UsageFundingSnapshot) readSubscriptions(ctx context.Context, tx *sql.Tx, userID string, at time.Time) error {
	market, err := marketplaceEnabledTx(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT s.id, s.name, s.priority, s.charge_enabled, s.expires_at,
		CASE WHEN bp.seller_user_id IS NOT NULL THEN 'member'
		     WHEN s.source_plan_id IS NOT NULL THEN 'platform' ELSE 'manual' END,
		e.model_ids, e.starts_at, e.first_period_number, e.period_days, e.allowance_usd::text,
		(e.allowance_usd-e.remaining_usd)::text, e.remaining_usd::text
		FROM billing_subscriptions s
		JOIN billing_subscription_periods p ON p.id=s.current_period_id
		LEFT JOIN billing_plans bp ON bp.id=s.source_plan_id
		LEFT JOIN LATERAL (
			SELECT model_ids, starts_at, first_period_number, period_days, allowance_usd,
				CASE WHEN p.ends_at>$2 THEN p.remaining_usd ELSE allowance_usd END AS remaining_usd
			FROM billing_subscription_entitlements
			WHERE subscription_id=s.id AND superseded_at IS NULL
				AND starts_at<=$2 AND (ends_at IS NULL OR ends_at>$2)
			ORDER BY starts_at DESC LIMIT 1
		) e ON true
		WHERE s.user_id=$1 AND s.enabled AND p.closed_at IS NULL AND p.starts_at<=$2
			AND (s.expires_at IS NULL OR s.expires_at>$2)
			AND NOT (s.period_count>0 AND p.period_number>=s.period_count AND p.remaining_usd=0
				AND NOT EXISTS (SELECT 1 FROM billing_plans WHERE id=s.plan_id AND deleted_at IS NULL))
		ORDER BY s.priority, e.period_days DESC, e.remaining_usd DESC, s.id`, userID, at)
	if err != nil {
		return mapDBError("read usage subscriptions", err)
	}
	defer rows.Close()
	s.Subscriptions = []UsageSubscription{}
	for rows.Next() {
		var sub UsageSubscription
		var expires sql.NullTime
		var models []byte
		var start time.Time
		var first int
		if err := rows.Scan(&sub.ID, &sub.Name, &sub.Priority, &sub.ChargeEnabled, &expires,
			&sub.Source, &models, &start, &first, &sub.PeriodDays, &sub.AllowanceUSD,
			&sub.UsedUSD, &sub.RemainingUSD); err != nil {
			return mapDBError("scan usage subscription", err)
		}
		if err := json.Unmarshal(models, &sub.ModelIDs); err != nil {
			return err
		}
		sub.PeriodStartsAt, sub.PeriodEndsAt, sub.PeriodNumber, err = billingEntitlementPeriod(start, sub.PeriodDays, first, at)
		if err != nil {
			return err
		}
		sub.ExpiresAt = nullTimePtr(expires)
		if sub.ExpiresAt == nil || sub.PeriodEndsAt.Before(*sub.ExpiresAt) {
			sub.ResetsAt = &sub.PeriodEndsAt
		}
		if sub.Source == "member" && !market {
			sub.UnavailableReason = "marketplace_disabled"
		} else if sub.ChargeEnabled {
			s.PersonalRemainingUSD, err = billingAdd(s.PersonalRemainingUSD, sub.RemainingUSD)
			if err != nil {
				return err
			}
		}
		s.Subscriptions = append(s.Subscriptions, sub)
	}
	return mapDBError("iterate usage subscriptions", rows.Err())
}

// Memberships are authoritative. Mirror userFundingGroupsTx's single-group
// fallback without ever counting a legacy billing_accounts link twice.
func (s *UsageFundingSnapshot) readGroups(ctx context.Context, tx *sql.Tx, userID string, at time.Time) error {
	rows, err := tx.QueryContext(ctx, `WITH memberships AS (
		SELECT group_id, priority FROM group_memberships WHERE user_id=$1
		UNION ALL
		SELECT group_id, 100 FROM billing_accounts WHERE user_id=$1 AND group_id IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM group_memberships WHERE user_id=$1)
	)
	SELECT g.id, m.priority, g.period, g.custom_days, g.period_count, g.current_period_number, g.expires_at,
		p.starts_at, p.ends_at, g.limit_usd::text, g.member_limit_usd::text,
		GREATEST(g.limit_usd-p.used_usd,0)::numeric(30,12)::text,
		COALESCE(u.used_usd,0)::numeric(30,12)::text,
		CASE WHEN g.member_limit_usd IS NOT NULL
			THEN GREATEST(g.member_limit_usd-COALESCE(u.used_usd,0),0)::numeric(30,12)::text END
	FROM memberships m JOIN user_groups g ON g.id=m.group_id
	JOIN group_usage_periods p ON p.id=g.current_period_id
	LEFT JOIN group_member_usage u ON u.period_id=p.id AND u.user_id=$1
	WHERE g.archived_at IS NULL AND (g.expires_at IS NULL OR g.expires_at>$2)
	ORDER BY m.priority, g.id`, userID, at)
	if err != nil {
		return mapDBError("read usage groups", err)
	}
	defer rows.Close()
	s.Groups = []UsageGroup{}
	for rows.Next() {
		var stored GroupSummary
		var expires sql.NullTime
		var period UsageGroupPeriod
		group := UsageGroup{Shared: true}
		if err := rows.Scan(&group.ID, &group.Priority, &stored.Period, &stored.CustomDays, &stored.PeriodCount,
			&stored.CurrentPeriodNumber, &expires, &stored.PeriodStartsAt, &stored.PeriodEndsAt, &stored.LimitUSD,
			&stored.MemberLimitUSD, &stored.RemainingUSD, &period.MemberUsedUSD, &period.MemberRemainingUSD); err != nil {
			return mapDBError("scan usage group", err)
		}
		stored.ExpiresAt = nullTimePtr(expires)
		g, err := groupPeriodAt(stored, at)
		if err != nil {
			return err
		}
		group.PeriodStartsAt = g.PeriodStartsAt.UTC()
		if at.Before(g.PeriodStartsAt) {
			s.Groups = append(s.Groups, group)
			continue
		}
		if !groupPeriodActive(&g, at) {
			continue
		}
		period.PeriodNumber, period.PeriodEndsAt = g.CurrentPeriodNumber, g.PeriodEndsAt.UTC()
		period.MemberLimitUSD, period.ExpiresAt = g.MemberLimitUSD, g.ExpiresAt
		if groupHasNextPeriod(&g) {
			period.ResetsAt = &period.PeriodEndsAt
		}
		// A projected period starts with both counters at zero, regardless
		// of how many periods have passed since the last actual request.
		if g.CurrentPeriodNumber != stored.CurrentPeriodNumber {
			g.RemainingUSD = g.LimitUSD
			period.MemberUsedUSD, period.MemberRemainingUSD = usageFundingZero, g.MemberLimitUSD
		}
		period.MemberAvailableUSD = g.RemainingUSD
		if period.MemberRemainingUSD != nil {
			period.MemberAvailableUSD, err = billingMin(g.RemainingUSD, *period.MemberRemainingUSD)
			if err != nil {
				return err
			}
		}
		s.SharedReferenceUSD, err = billingAdd(s.SharedReferenceUSD, period.MemberAvailableUSD)
		if err != nil {
			return err
		}
		group.UsageGroupPeriod = &period
		s.Groups = append(s.Groups, group)
	}
	return mapDBError("iterate usage groups", rows.Err())
}
