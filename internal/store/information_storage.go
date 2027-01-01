package store

import (
	"context"
	"time"
)

type InformationStorage struct {
	Category             string     `json:"category"`
	RowCount             int64      `json:"row_count"`
	Bytes                int64      `json:"bytes"`
	OldestAt             *time.Time `json:"oldest_at"`
	EstimatedDeleteCount *int64     `json:"estimated_delete_count"`
}

// Include indexes and TOAST. The physical storage of shared tables can only
// be estimated: apportion it by row count, without double-counting bytes.
// Audit events have their own retention policy and are excluded here.
const informationStorageSQL = `WITH inventory(category,n,bytes,oldest) AS (
 SELECT 'runtime',count(*),pg_total_relation_size('usage_requests'),min(requested_at) FROM usage_requests
 UNION ALL SELECT 'runtime',count(*),pg_total_relation_size('quota_reservations'),min(created_at) FROM quota_reservations
 UNION ALL SELECT 'runtime',count(*),pg_total_relation_size('concurrency_leases'),min(created_at) FROM concurrency_leases
 UNION ALL SELECT 'runtime',count(*),pg_total_relation_size('quota_counters'),min(quota_day)::timestamp AT TIME ZONE 'UTC' FROM quota_counters
 UNION ALL SELECT 'runtime',count(*),pg_total_relation_size('quota_rate_windows'),min(window_start) FROM quota_rate_windows
 UNION ALL SELECT 'consumption',count(*),pg_total_relation_size('billing_charge_allocations'),min(created_at) FROM billing_charge_allocations
 UNION ALL SELECT CASE WHEN b.state='released' THEN 'runtime' ELSE 'consumption' END,count(*),
    round(pg_total_relation_size('billing_reservation_layers')::numeric*count(*)/sum(count(*)) OVER ())::bigint,
    min(b.created_at) FROM billing_reservation_layers JOIN billing_reservations b USING(request_id) GROUP BY 1
 UNION ALL SELECT CASE WHEN b.state='released' THEN 'runtime' ELSE 'consumption' END,count(*),
    round(pg_total_relation_size('billing_reservation_sources')::numeric*count(*)/sum(count(*)) OVER ())::bigint,
    min(b.created_at) FROM billing_reservation_sources JOIN billing_reservations b USING(request_id) GROUP BY 1
 UNION ALL SELECT CASE WHEN b.state='released' THEN 'runtime' ELSE 'consumption' END,count(*),
    round(pg_total_relation_size('billing_reservations')::numeric*count(*)/sum(count(*)) OVER ())::bigint,
    min(b.created_at) FROM billing_reservations b GROUP BY 1
 UNION ALL SELECT CASE WHEN entry_type='usage_charge' THEN 'consumption' ELSE 'finance' END,count(*),
    round(pg_total_relation_size('billing_ledger_entries')::numeric*count(*)/sum(count(*)) OVER ())::bigint,
    min(coalesce(usage_requested_at,created_at)) FROM billing_ledger_entries GROUP BY 1
 UNION ALL SELECT 'summaries',count(*),pg_total_relation_size('usage_daily'),min(usage_day)::timestamp AT TIME ZONE 'UTC' FROM usage_daily
 UNION ALL SELECT 'summaries',count(*),pg_total_relation_size('usage_monthly'),min(usage_month)::timestamp AT TIME ZONE 'UTC' FROM usage_monthly
 UNION ALL SELECT 'summaries',a.* FROM (` + informationArchivedStorage + `) a
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('billing_operations'),min(created_at) FROM billing_operations
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('billing_cash_credit_lots'),min(created_at) FROM billing_cash_credit_lots
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('billing_subscriptions'),min(created_at) FROM billing_subscriptions
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('billing_subscription_periods'),min(starts_at) FROM billing_subscription_periods
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('billing_subscription_entitlements'),min(created_at) FROM billing_subscription_entitlements
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('billing_subscription_operation_snapshots'),NULL FROM billing_subscription_operation_snapshots
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('marketplace_sales'),min(created_at) FROM marketplace_sales
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('billing_subscription_refunds'),min(created_at) FROM billing_subscription_refunds
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('redemption_batches'),min(created_at) FROM redemption_batches
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('redemption_items'),NULL FROM redemption_items
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('recharge_allocations'),NULL FROM recharge_allocations
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('redemption_codes'),min(created_at) FROM redemption_codes
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('redemption_operations'),min(created_at) FROM redemption_operations
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('user_cards'),min(received_at) FROM user_cards
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('card_uses'),min(used_at) FROM card_uses
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('channel_rate_grants'),min(starts_at) FROM channel_rate_grants
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('card_draw_versions'),min(created_at) FROM card_draw_versions
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('card_draw_orders'),min(created_at) FROM card_draw_orders
 UNION ALL SELECT 'finance',count(*),pg_total_relation_size('card_draw_items'),NULL FROM card_draw_items
) SELECT category,sum(n)::bigint,sum(bytes)::bigint,min(oldest) FROM inventory GROUP BY category`

func (s *Store) InformationStorageOverview(ctx context.Context, settings InformationSettings, estimate bool) ([]InformationStorage, error) {
	rows, err := s.db.QueryContext(ctx, informationStorageSQL)
	if err != nil {
		return nil, mapDBError("inventory retention storage", err)
	}
	defer rows.Close()
	byCategory := map[string]InformationStorage{}
	for rows.Next() {
		var entry InformationStorage
		if err := rows.Scan(&entry.Category, &entry.RowCount, &entry.Bytes, &entry.OldestAt); err != nil {
			return nil, err
		}
		byCategory[entry.Category] = entry
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	entries := make([]InformationStorage, 0, len(settings.Policies))
	now := s.now()
	for _, p := range settings.Policies {
		entry := byCategory[p.Category]
		if estimate {
			cutoff, err := InformationCutoff(now, p.RetentionDays)
			if err != nil {
				return nil, err
			}
			report, err := s.PreviewInformationCategory(ctx, cutoff, p.Category)
			if err != nil {
				return nil, err
			}
			var total int64
			for table, n := range report.DeleteCounts {
				// Account and audit metadata are outside the four storage inventories.
				if table != "audit_events" && table != "upstream_accounts" {
					total += n
				}
			}
			entry.EstimatedDeleteCount = &total
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
