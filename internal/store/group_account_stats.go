package store

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"
)

// Group reports include other users' costs on the same accounts, including
// requests that the selected group did not pay for. Restrict only the debit
// side to group_period_id. The archive is split at existing period boundaries.
const retainedGroupUsage = `
	SELECT COALESCE(usage_requested_at,created_at) usage_at,COALESCE(usage_requested_at,created_at) usage_until,
		user_id,upstream_account_id,group_period_id,group_charged_usd,actual_cost_usd,
		billing_original_cost_usd(l) original_cost_usd
	FROM billing_ledger_entries l WHERE entry_type='usage_charge'
	UNION ALL
	SELECT usage_at,usage_until,user_id,upstream_account_id,group_period_id,group_charged_usd,actual_cost_usd,original_cost_usd
	FROM retention_account_usage_daily`

// A backdated group created after archival can cut through an existing daily
// bucket. Omit that bucket and flag the result instead of counting outside
// the period. A partial history can still have recent ledger entries.
const groupUsageIncomplete = `(
	p.starts_at < COALESCE((` + informationSummaryBoundarySQL + `),'-infinity'::timestamptz)
	OR EXISTS (SELECT 1 FROM retention_account_usage_daily a
		WHERE a.usage_at >= date_trunc('day',p.starts_at,'UTC') AND a.usage_at < p.starts_at AND a.usage_until > p.starts_at)
	OR EXISTS (SELECT 1 FROM retention_account_usage_daily a
		WHERE a.usage_at >= date_trunc('day',p.ends_at,'UTC') AND a.usage_at < p.ends_at AND a.usage_until > p.ends_at)
	OR (p.used_usd>0 AND NOT EXISTS (SELECT 1 FROM (` + retainedGroupUsage + `) l WHERE l.group_period_id=p.id))
)`

type GroupUsagePeriodSummary struct {
	DataComplete    bool      `json:"data_complete"`
	ID              string    `json:"id"`
	StartsAt        time.Time `json:"starts_at"`
	EndsAt          time.Time `json:"ends_at"`
	UsedUSD         string    `json:"used_usd"`
	GroupChargedUSD string    `json:"group_charged_usd"`
}

type GroupAccountStat struct {
	AccountID       string  `json:"account_id"`
	Provider        string  `json:"provider"`
	DisplayName     string  `json:"display_name,omitempty"`
	Alias           string  `json:"alias,omitempty"`
	EmailMasked     string  `json:"email_masked,omitempty"`
	GroupChargedUSD string  `json:"group_charged_usd"`
	ActualCostUSD   string  `json:"actual_cost_usd"`
	Share           *string `json:"share"`
	DataComplete    bool    `json:"data_complete"`
}

func (s *Store) ListGroupUsagePeriods(ctx context.Context, groupID string, limit int) ([]GroupUsagePeriodSummary, error) {
	gid, err := canonicalGroupID(groupID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_groups WHERE id=$1)`, gid).Scan(&exists); err != nil {
		return nil, mapDBError("check group periods group", err)
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,p.starts_at,p.ends_at,p.used_usd::text,NOT `+groupUsageIncomplete+`,
      COALESCE((SELECT sum(l.group_charged_usd) FROM (`+retainedGroupUsage+`) l WHERE l.group_period_id=p.id),0)::numeric(30,12)::text
      FROM group_usage_periods p WHERE p.group_id=$1 ORDER BY p.starts_at DESC,p.id DESC LIMIT $2`, gid, limit)
	if err != nil {
		return nil, mapDBError("list group usage periods", err)
	}
	defer rows.Close()
	result := make([]GroupUsagePeriodSummary, 0)
	for rows.Next() {
		var v GroupUsagePeriodSummary
		if err := rows.Scan(&v.ID, &v.StartsAt, &v.EndsAt, &v.UsedUSD, &v.DataComplete, &v.GroupChargedUSD); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

func parsePeriodIDs(ids []string) ([]string, error) {
	if len(ids) == 0 || len(ids) > 100 {
		return nil, fmt.Errorf("%w: select 1-100 periods", ErrInvalid)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		v, e := canonicalGroupID(strings.TrimSpace(id))
		if e != nil || seen[v] {
			return nil, fmt.Errorf("%w: invalid period id", ErrInvalid)
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out, nil
}

func (s *Store) GroupAccountStats(ctx context.Context, groupID string, periodIDs []string) ([]GroupAccountStat, error) {
	stats, _, err := s.GroupAccountStatsWithCompleteness(ctx, groupID, periodIDs)
	return stats, err
}

// GroupAccountStatsWithCompleteness also reports missing history when no
// account rows remain in any of the selected periods.
func (s *Store) GroupAccountStatsWithCompleteness(ctx context.Context, groupID string, periodIDs []string) ([]GroupAccountStat, bool, error) {
	gid, err := canonicalGroupID(groupID)
	if err != nil {
		return nil, false, err
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_groups WHERE id=$1)`, gid).Scan(&exists); err != nil {
		return nil, false, mapDBError("check group statistics group", err)
	}
	if !exists {
		return nil, false, ErrNotFound
	}
	periodIDs, err = parsePeriodIDs(periodIDs)
	if err != nil {
		return nil, false, err
	}
	encoded, _ := marshalStringArray(periodIDs)
	var incomplete bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM group_usage_periods p WHERE p.group_id=$1 AND p.id IN (SELECT value::uuid FROM jsonb_array_elements_text($2::jsonb)) AND `+groupUsageIncomplete+`)`, gid, encoded).Scan(&incomplete); err != nil {
		return nil, false, mapDBError("check group account statistics completeness", err)
	}
	rows, err := s.db.QueryContext(ctx, `WITH selected AS (
		SELECT p.id,p.starts_at,p.ends_at FROM group_usage_periods p
		WHERE p.group_id=$1 AND p.id IN (SELECT value::uuid FROM jsonb_array_elements_text($2::jsonb))
	), charges AS NOT MATERIALIZED (`+retainedGroupUsage+`),
	nums AS (
		SELECT l.upstream_account_id account_id,COALESCE(sum(l.group_charged_usd),0)::numeric(30,12)::text charged
		FROM charges l WHERE l.group_period_id IN (SELECT id FROM selected) GROUP BY l.upstream_account_id
	), dens AS (
		SELECT l.upstream_account_id account_id,COALESCE(sum(l.actual_cost_usd),0)::numeric(30,12)::text cost
		FROM charges l WHERE l.upstream_account_id IS NOT NULL AND EXISTS (
			SELECT 1 FROM selected sw WHERE l.usage_at>=sw.starts_at AND l.usage_at<sw.ends_at AND l.usage_until<=sw.ends_at
		) GROUP BY l.upstream_account_id
	), combined AS (SELECT COALESCE(n.account_id,d.account_id) account_id,COALESCE(n.charged,'0') charged,COALESCE(d.cost,'0') cost FROM nums n FULL OUTER JOIN dens d ON d.account_id=n.account_id)
    SELECT c.account_id,a.provider,a.display_name,a.alias,a.masked_email,c.charged,c.cost FROM combined c JOIN upstream_accounts a ON a.id=c.account_id ORDER BY a.provider,a.id`, gid, encoded)
	if err != nil {
		return nil, false, mapDBError("calculate group account statistics", err)
	}
	defer rows.Close()
	result := []GroupAccountStat{}
	for rows.Next() {
		var id, provider, displayName, alias, emailMasked, charged, cost string
		if err := rows.Scan(&id, &provider, &displayName, &alias, &emailMasked, &charged, &cost); err != nil {
			return nil, false, err
		}
		v := GroupAccountStat{AccountID: id, Provider: provider, GroupChargedUSD: charged, ActualCostUSD: cost, DisplayName: displayName, Alias: alias, EmailMasked: emailMasked, DataComplete: !incomplete}
		if r, ok := new(big.Rat).SetString(cost); ok && r.Sign() > 0 {
			n, _ := new(big.Rat).SetString(charged)
			q := new(big.Rat).Quo(n, r).FloatString(12)
			v.Share = &q
		}
		result = append(result, v)
	}
	return result, !incomplete, rows.Err()
}
