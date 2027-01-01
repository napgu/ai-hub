package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// A day with outstanding reservations still needs its quota counters for
// settlement. Never infer that a request timed out from its age.
const expiredQuotaCounters = `quota_day < $1::date AND NOT EXISTS
    (SELECT 1 FROM quota_reservations r WHERE r.quota_day=c.quota_day AND r.state='reserved'
    AND ((c.scope_type='user' AND r.user_id=c.scope_id) OR (c.scope_type='key' AND r.api_key_id=c.scope_id)))`

const expiredBillingAudit = `a.occurred_at < $1 AND a.severity='info' AND a.success AND a.event_type IN ` + informationBillingAuditKinds + `
    AND EXISTS (SELECT 1 FROM billing_operations o JOIN info_ledger l ON l.id=o.result_ledger_entry_id WHERE a.metadata->>'operation_id'=o.operation_id::text
        AND (a.event_type<>'billing.card_used' OR a.metadata->>'ledger_id'=l.id::text))`

func informationReportTx(ctx context.Context, tx *sql.Tx, cutoff time.Time, report *InformationCleanupReport, category string, preview bool) error {
	deleteQueries := map[string]string{}
	retained := map[string]string{}
	reasons := map[string]string{}
	var users []string
	if includesCategory(category, InformationRuntime) {
		deleteQueries["usage_requests"] = `SELECT count(*) FROM usage_requests WHERE request_id IN (SELECT request_id FROM info_requests)`
		deleteQueries["quota_reservations"] = `SELECT count(*) FROM quota_reservations WHERE request_id IN (SELECT request_id FROM info_requests)`
		deleteQueries["concurrency_leases"] = `SELECT count(*) FROM concurrency_leases WHERE request_id IN (SELECT request_id FROM info_requests)`
		deleteQueries["quota_rate_windows"] = `SELECT count(*) FROM quota_rate_windows WHERE window_start < $1`
		deleteQueries["quota_counters"] = `SELECT count(*) FROM quota_counters c WHERE ` + expiredQuotaCounters
		retained["usage_requests"] = `SELECT count(*) FROM usage_requests WHERE requested_at < $1 AND request_id NOT IN (SELECT request_id FROM info_requests)`
		retained["quota_reservations"] = `SELECT count(*) FROM quota_reservations WHERE created_at < $1 AND request_id NOT IN (SELECT request_id FROM info_requests)`
		retained["concurrency_leases"] = `SELECT count(*) FROM concurrency_leases WHERE created_at < $1 AND request_id NOT IN (SELECT request_id FROM info_requests)`
		users = append(users, `SELECT user_id FROM usage_requests JOIN info_requests USING(request_id)
            UNION SELECT user_id FROM quota_reservations JOIN info_requests USING(request_id)
            UNION SELECT user_id FROM concurrency_leases JOIN info_requests USING(request_id)
            UNION SELECT scope_id FROM quota_rate_windows WHERE scope_type='user' AND window_start < $1
            UNION SELECT scope_id FROM quota_counters c WHERE scope_type='user' AND `+expiredQuotaCounters)
	}
	if includesCategory(category, InformationConsumption) || category == InformationRuntime {
		keep := ""
		if category == InformationRuntime {
			keep = " AND b.state<>'settled'"
		} else if category == InformationConsumption {
			keep = " AND b.state<>'released'"
		}
		deleteQueries["billing_reservations"] = `SELECT count(*) FROM billing_reservations b JOIN info_requests USING(request_id) WHERE remove_billing`
		deleteQueries["billing_reservation_sources"] = `SELECT count(*) FROM billing_reservation_sources JOIN billing_reservations b USING(request_id) JOIN info_requests USING(request_id) WHERE remove_billing`
		deleteQueries["billing_reservation_layers"] = `SELECT count(*) FROM billing_reservation_layers JOIN billing_reservations b USING(request_id) JOIN info_requests USING(request_id) WHERE remove_billing`
		retained["billing_reservations"] = `SELECT count(*) FROM billing_reservations b WHERE created_at < $1 AND request_id NOT IN (SELECT request_id FROM info_requests)` + keep
		reasons["running_requests"] = `SELECT count(*) FROM usage_requests WHERE requested_at < $1 AND state='in_progress'`
		reasons["unsettled_billing"] = `SELECT count(*) FROM billing_reservations WHERE created_at < $1 AND state='reserved'`
		reasons["unsettled_quota"] = `SELECT count(*) FROM quota_reservations WHERE created_at < $1 AND state='reserved'`
		users = append(users, `SELECT b.user_id FROM billing_reservations b JOIN info_requests USING(request_id) WHERE remove_billing`)
	}
	if includesCategory(category, InformationConsumption) {
		deleteQueries["billing_charge_allocations"] = `SELECT count(*) FROM billing_charge_allocations WHERE request_id IN (SELECT request_id FROM info_requests)`
		retained["billing_charge_allocations"] = `SELECT count(*) FROM billing_charge_allocations a JOIN billing_reservations b USING(request_id) WHERE b.created_at < $1 AND a.request_id NOT IN (SELECT request_id FROM info_requests)`
	}
	if includesCategory(category, InformationFinance) || category == InformationConsumption {
		deleteQueries["billing_ledger_entries"] = `SELECT count(*) FROM info_ledger`
		query := `SELECT count(*) FROM billing_ledger_entries WHERE COALESCE(usage_requested_at,created_at) < $1 AND id NOT IN (SELECT id FROM info_ledger)`
		if category == InformationFinance {
			query += ` AND entry_type<>'usage_charge'`
		}
		if category == InformationConsumption {
			query += ` AND entry_type='usage_charge'`
		}
		retained["billing_ledger_entries"] = query
		reasons["referenced_history"] = query
		users = append(users, `SELECT user_id FROM billing_ledger_entries JOIN info_ledger USING(id)`)
	}
	if includesCategory(category, InformationFinance) {
		deleteQueries["billing_operations"] = `SELECT count(*) FROM billing_operations WHERE result_ledger_entry_id IN (SELECT id FROM info_ledger)`
		deleteQueries["billing_subscription_operation_snapshots"] = `SELECT count(*) FROM billing_subscription_operation_snapshots WHERE ledger_entry_id IN (SELECT id FROM info_ledger)`
		deleteQueries["billing_cash_credit_lots"] = `SELECT count(*) FROM info_lots`
		deleteQueries["billing_subscription_periods"] = `SELECT count(*) FROM info_periods`
		deleteQueries["billing_subscriptions"] = `SELECT count(*) FROM info_subscriptions`
		deleteQueries["billing_subscription_entitlements"] = `SELECT count(*) FROM billing_subscription_entitlements WHERE subscription_id IN (SELECT id FROM info_subscriptions)`
		deleteQueries["marketplace_sales"] = `SELECT count(*) FROM info_sales`
		deleteQueries["billing_subscription_refunds"] = `SELECT count(*) FROM info_refunds`
		deleteQueries["audit_events"] = `SELECT count(*) FROM audit_events a WHERE ` + expiredBillingAudit
		retained["billing_cash_credit_lots"] = `SELECT count(*) FROM billing_cash_credit_lots WHERE created_at < $1 AND id NOT IN (SELECT id FROM info_lots)`
		retained["billing_subscription_periods"] = `SELECT count(*) FROM billing_subscription_periods WHERE starts_at < $1 AND id NOT IN (SELECT id FROM info_periods)`
		retained["billing_subscriptions"] = `SELECT count(*) FROM billing_subscriptions WHERE created_at < $1 AND id NOT IN (SELECT id FROM info_subscriptions)`
		retained["billing_operations"] = `SELECT count(*) FROM billing_operations WHERE created_at < $1 AND (result_ledger_entry_id IS NULL OR result_ledger_entry_id NOT IN (SELECT id FROM info_ledger))`
		retained["billing_subscription_operation_snapshots"] = `SELECT count(*) FROM billing_subscription_operation_snapshots o JOIN billing_ledger_entries l ON l.id=o.ledger_entry_id WHERE l.created_at < $1 AND l.id NOT IN (SELECT id FROM info_ledger)`
		retained["audit_events"] = `SELECT count(*) FROM audit_events a WHERE a.occurred_at < $1 AND NOT (` + expiredBillingAudit + `)`
		// Card receipts and their issuance items are durable, even after the
		// corresponding financial operation and ledger row have been retired.
		retained["card_history"] = `SELECT count(*) FROM user_cards WHERE received_at < $1`
		reasons["card_history"] = retained["card_history"]
		retained["marketplace_sales"] = `SELECT count(*) FROM marketplace_sales WHERE created_at < $1 AND id NOT IN (SELECT id FROM info_sales)`
		retained["billing_subscription_refunds"] = `SELECT count(*) FROM billing_subscription_refunds WHERE created_at < $1 AND (operation_id,entitlement_id) NOT IN (SELECT operation_id,entitlement_id FROM info_refunds)`
		reasons["available_cash"] = `SELECT count(*) FROM billing_cash_credit_lots WHERE created_at < $1 AND remaining_usd > 0`
		reasons["active_subscriptions"] = `SELECT count(*) FROM billing_subscriptions WHERE created_at < $1 AND enabled`
		users = append(users, `SELECT user_id FROM billing_cash_credit_lots JOIN info_lots USING(id)
            UNION SELECT user_id FROM billing_subscription_periods JOIN info_periods USING(id)
            UNION SELECT user_id FROM billing_subscriptions JOIN info_subscriptions USING(id)
            UNION SELECT buyer_user_id FROM marketplace_sales JOIN info_sales USING(id)
            UNION SELECT seller_user_id FROM marketplace_sales JOIN info_sales USING(id)
            UNION SELECT buyer_user_id FROM billing_subscription_refunds JOIN info_refunds USING(operation_id,entitlement_id)
            UNION SELECT seller_user_id FROM billing_subscription_refunds JOIN info_refunds USING(operation_id,entitlement_id)`)
	}
	if includesCategory(category, InformationSummaries) {
		deleteQueries["usage_daily"] = `SELECT count(*) FROM usage_daily WHERE usage_day < $1::date`
		deleteQueries["usage_monthly"] = `SELECT count(*) FROM usage_monthly WHERE usage_month < date_trunc('month',$1::timestamptz AT TIME ZONE 'UTC')::date`
		deleteQueries["archived_usage"] = informationArchivedCounts
		users = append(users, `SELECT user_id FROM usage_daily WHERE usage_day < ($1::timestamptz AT TIME ZONE 'UTC')::date
            UNION SELECT user_id FROM usage_monthly WHERE usage_month < date_trunc('month',$1::timestamptz AT TIME ZONE 'UTC')::date
            UNION SELECT user_id FROM retention_account_usage_daily WHERE usage_at < $1
            UNION SELECT user_id FROM retention_seller_usage_daily WHERE usage_at < $1
            UNION SELECT seller_user_id FROM retention_seller_usage_daily WHERE usage_at < $1`)
	}
	retained["upstream_accounts"] = `SELECT count(*) FROM upstream_accounts a WHERE ` + removedPhysicalAccount
	if preview {
		var args []any
		if includesCategory(category, InformationSummaries) {
			args = append(args, cutoff)
		}
		// #nosec G202 -- only constant predicates vary with the category.
		if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE info_removed_accounts ON COMMIT DROP AS `+previewRemovedAccountsSQL(category), args...); err != nil {
			return mapDBError("preview removed upstream accounts", err)
		}
		deleteQueries["upstream_accounts"] = `SELECT count(*) FROM info_removed_accounts`
		retained["upstream_accounts"] += ` AND NOT EXISTS (SELECT FROM info_removed_accounts x WHERE x.id=a.id)`
		users = append(users, `SELECT owner_user_id FROM info_removed_accounts`)
	}
	count := func(query string) (int64, error) {
		var n int64
		var args []any
		if strings.Contains(query, "$1") {
			args = append(args, cutoff)
		}
		err := tx.QueryRowContext(ctx, query, args...).Scan(&n)
		return n, mapDBError("count information records", err)
	}
	if preview {
		// #nosec G202 -- UNION of fixed projections; no caller SQL.
		n, err := count(`SELECT count(user_id) FROM (` + strings.Join(users, " UNION ") + `) affected(user_id)`)
		if err != nil {
			return err
		}
		report.AffectedUsers = n
	} else {
		deleteQueries = nil
	}
	for _, group := range []struct {
		queries map[string]string
		target  map[string]int64
	}{
		{queries: deleteQueries, target: report.DeleteCounts}, {queries: retained, target: report.RetainedCounts}, {queries: reasons, target: report.RetainedReasons},
	} {
		for key, query := range group.queries {
			n, err := count(query)
			if err != nil {
				return err
			}
			group.target[key] = n
		}
	}
	return nil
}
