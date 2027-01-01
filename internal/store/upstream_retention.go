package store

import (
	"context"
	"database/sql"
)

// The caller has disabled and drained the credential and holds the egress
// lock and the account row lock. The migration backfill uses the same routine.
func finalizeRemovedAccountTx(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `SELECT retire_upstream_accounts(ARRAY[$1::text])`, id)
	return mapDBError("retire upstream account", err)
}

const removedPhysicalAccount = `a.credential_removed_at IS NOT NULL AND a.credential_kind IN ('oauth','supplier')
	AND NOT EXISTS (SELECT FROM model_suppliers WHERE account_id=a.id)`

// Upgrade cleanup makes a single pass over the partial removed-account
// index. Persist the cursor atomically with each batch. A NULL cursor ends
// the pass and makes future idle ticks check only the singleton settings.
func backfillRemovedAccountsTx(ctx context.Context, tx *sql.Tx, limit int) error {
	_, err := tx.ExecContext(ctx, `WITH batch AS MATERIALIZED (
		SELECT a.id FROM upstream_accounts a WHERE `+removedPhysicalAccount+`
			AND a.id>(SELECT upstream_reclaim_after FROM information_retention_settings WHERE singleton)
			ORDER BY a.id LIMIT $1)
		UPDATE information_retention_settings SET upstream_reclaim_after=(SELECT max(id) FROM batch)
		WHERE singleton AND upstream_reclaim_after IS NOT NULL
		RETURNING retire_upstream_accounts(ARRAY(SELECT id FROM batch WHERE NOT upstream_account_has_history(id)))`, limit)
	return mapDBError("reclaim legacy removed upstream accounts", err)
}

// Recheck actual rows after the last category batch, including any freshly
// archived charges and the rebuilt month. Neither a cutoff nor the absence of
// a ledger entry alone is enough to retire an account.
func purgeRemovedAccountsTx(ctx context.Context, tx *sql.Tx, report *InformationCleanupReport, limit int) (bool, error) {
	var removed int64
	var finished bool
	err := tx.QueryRowContext(ctx, `WITH batch AS MATERIALIZED (
		SELECT a.id FROM upstream_accounts a WHERE `+removedPhysicalAccount+`
		AND NOT upstream_account_has_history(a.id) ORDER BY a.id LIMIT ($1::int+1))
		SELECT retire_upstream_accounts(ARRAY(SELECT id FROM batch ORDER BY id LIMIT $1)),
		(SELECT count(*) FROM batch)<=$1`, limit).Scan(&removed, &finished)
	if err != nil {
		return false, mapDBError("clean removed upstream accounts", err)
	}
	report.DeleteCounts["upstream_accounts"] += removed
	return finished, nil
}

// Project which removed accounts will still have history after this job.
// Runtime and consumption jobs create summaries before dropping details, except
// for days a previous summary job has already retired. The all-in-one cleanup
// (legacy manual jobs) removes both at the same cutoff and creates no archive.
func previewRemovedAccountsSQL(category string) string {
	const boundary = `COALESCE((` + informationSummaryBoundarySQL + `),'-infinity'::timestamptz)`
	var requests, ledger, daily, monthly, archive string
	if includesCategory(category, InformationRuntime) {
		requests = ` AND NOT EXISTS (SELECT FROM info_requests r WHERE r.request_id=u.request_id)`
		if category == InformationRuntime {
			requests = ` AND (u.requested_at>=` + boundary + ` OR NOT EXISTS (SELECT FROM info_requests r WHERE r.request_id=u.request_id))`
		}
	}
	if category != InformationRuntime && category != InformationSummaries {
		ledger = ` AND NOT EXISTS (SELECT FROM info_ledger i WHERE i.id=l.id)`
		if category == InformationConsumption {
			ledger = ` AND (COALESCE(l.usage_requested_at,l.created_at)>=` + boundary + ` OR NOT EXISTS (SELECT FROM info_ledger i WHERE i.id=l.id))`
		}
	}
	if includesCategory(category, InformationSummaries) {
		daily = ` AND usage_day >= ($1::timestamptz AT TIME ZONE 'UTC')::date`
		// The cutoff month is rebuilt from surviving daily and raw rows
		// unless an earlier job already retired it.
		monthly = ` AND (usage_month>date_trunc('month',$1::timestamptz AT TIME ZONE 'UTC')::date
			OR (usage_month=date_trunc('month',$1::timestamptz AT TIME ZONE 'UTC')::date AND $1<` + boundary + `))`
		archive = ` AND usage_at >= $1::timestamptz`
	}
	// #nosec G202 -- all category-specific predicates above are constant SQL.
	return `SELECT a.id,a.owner_user_id FROM upstream_accounts a WHERE ` + removedPhysicalAccount + `
		AND NOT EXISTS (SELECT FROM usage_requests u WHERE (u.upstream_account_id=a.id OR u.combination_id=a.id)` + requests + `)
		AND NOT EXISTS (SELECT FROM billing_ledger_entries l WHERE (l.upstream_account_id=a.id OR l.combination_id=a.id)` + ledger + `)
		AND NOT EXISTS (SELECT FROM usage_daily WHERE upstream_account_id=a.id` + daily + `)
		AND NOT EXISTS (SELECT FROM usage_monthly WHERE upstream_account_id=a.id` + monthly + `)
		AND NOT EXISTS (SELECT FROM retention_account_usage_daily WHERE upstream_account_id=a.id` + archive + `)
		AND NOT EXISTS (SELECT FROM retention_seller_usage_daily WHERE upstream_account_id=a.id` + archive + `)`
}
