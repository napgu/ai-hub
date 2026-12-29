package store

import (
	"context"
	"database/sql"
	"time"
)

const informationArchivedCounts = `SELECT
	(SELECT count(*) FROM retention_account_usage_daily WHERE usage_at < $1) +
	(SELECT count(*) FROM retention_seller_usage_daily WHERE usage_at < $1)`

const informationArchivedStorage = `SELECT sum(n)::bigint,sum(bytes)::bigint,min(oldest) FROM (
	SELECT count(*) n,pg_total_relation_size('retention_account_usage_daily') bytes,min(usage_at) oldest FROM retention_account_usage_daily
	UNION ALL
	SELECT count(*),pg_total_relation_size('retention_seller_usage_daily'),min(usage_at) FROM retention_seller_usage_daily
) archived`

// The archive and the removal of its contributing rows commit together. An
// interrupted batch cannot duplicate its contribution on retry. Exclude days
// already retired by a summary job, including late settlements for those days.
func archiveInformationUsageTx(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `WITH charges AS (
		SELECT l.*,COALESCE(l.usage_requested_at,l.created_at) at_time,
			billing_original_cost_usd(l) original
		FROM info_requests r JOIN billing_ledger_entries l USING(request_id)
		JOIN info_ledger i ON i.id=l.id
		WHERE l.entry_type='usage_charge' AND COALESCE(l.usage_requested_at,l.created_at) >=
			COALESCE((`+informationSummaryBoundarySQL+`),'-infinity'::timestamptz)
	)
	INSERT INTO retention_account_usage_daily AS a (
		usage_at,usage_until,user_id,upstream_account_id,group_period_id,model,
		pricing_rule_version,pricing_service_tier,context_class,pricing_fallback_reason,
		request_count,ledger_tokens,cache_write_tokens,cache_write_5m_tokens,cache_write_1h_tokens,
		original_cost_usd,actual_cost_usd,charged_usd,group_charged_usd,uncovered_usd,self_use_usd)
	SELECT greatest(date_trunc('day',at_time,'UTC'),
			(SELECT max(starts_at) FROM group_usage_periods WHERE starts_at<=at_time),
			(SELECT max(ends_at) FROM group_usage_periods WHERE ends_at<=at_time)),
		least(date_trunc('day',at_time,'UTC')+interval '24 hours',
			(SELECT min(starts_at) FROM group_usage_periods WHERE starts_at>at_time),
			(SELECT min(ends_at) FROM group_usage_periods WHERE ends_at>at_time)),
		user_id,upstream_account_id,group_period_id,COALESCE(actual_model,model,''),
		pricing_rule_version,pricing_service_tier,context_class,pricing_fallback_reason,
		count(*),sum(COALESCE(input_tokens,0)+COALESCE(output_tokens,0)),
		COALESCE(sum(cache_write_tokens),0),COALESCE(sum(cache_write_5m_tokens),0),COALESCE(sum(cache_write_1h_tokens),0),
		COALESCE(sum(original),0),COALESCE(sum(actual_cost_usd),0),COALESCE(sum(charged_usd),0),
		COALESCE(sum(group_charged_usd),0),COALESCE(sum(uncovered_usd),0),
		COALESCE(sum(actual_cost_usd) FILTER (WHERE charged_usd=0 AND uncovered_usd=0),0)
	FROM charges GROUP BY 1,2,3,4,5,6,7,8,9,10
	ON CONFLICT ON CONSTRAINT retention_account_usage_key DO UPDATE SET
		request_count=a.request_count+excluded.request_count,
		ledger_tokens=a.ledger_tokens+excluded.ledger_tokens,
		cache_write_tokens=a.cache_write_tokens+excluded.cache_write_tokens,
		cache_write_5m_tokens=a.cache_write_5m_tokens+excluded.cache_write_5m_tokens,
		cache_write_1h_tokens=a.cache_write_1h_tokens+excluded.cache_write_1h_tokens,
		original_cost_usd=a.original_cost_usd+excluded.original_cost_usd,
		actual_cost_usd=a.actual_cost_usd+excluded.actual_cost_usd,
		charged_usd=a.charged_usd+excluded.charged_usd,
		group_charged_usd=a.group_charged_usd+excluded.group_charged_usd,
		uncovered_usd=a.uncovered_usd+excluded.uncovered_usd,
		self_use_usd=a.self_use_usd+excluded.self_use_usd`)
	if err != nil {
		return mapDBError("archive account usage", err)
	}

	// Build plan and subscription amounts per request first. One request can
	// debit multiple subscriptions of the same plan but has one token count.
	_, err = tx.ExecContext(ctx, `WITH charged AS (
		SELECT r.request_id,p.seller_user_id,p.id plan_id,s.id subscription_id,sum(a.amount_usd) amount
		FROM info_requests r JOIN billing_charge_allocations a USING(request_id)
		JOIN billing_subscription_periods sp ON sp.id=a.subscription_period_id
		JOIN billing_subscriptions s ON s.id=sp.subscription_id
		JOIN billing_plans p ON p.id=s.source_plan_id
		WHERE a.source_type='subscription' AND p.seller_user_id IS NOT NULL
		GROUP BY r.request_id,p.seller_user_id,p.id,GROUPING SETS ((s.id),())
	)
	INSERT INTO retention_seller_usage_daily AS a (
		usage_at,seller_user_id,user_id,plan_id,subscription_id,model,upstream_account_id,
		request_count,input_tokens,output_tokens,charged_usd)
	SELECT date_trunc('day',COALESCE(l.usage_requested_at,l.created_at),'UTC'),
		c.seller_user_id,l.user_id,c.plan_id,c.subscription_id,COALESCE(l.model,''),l.upstream_account_id,
		count(*),COALESCE(sum(l.input_tokens),0),COALESCE(sum(l.output_tokens),0),sum(c.amount)
	FROM charged c JOIN billing_ledger_entries l USING(request_id)
	JOIN info_ledger i ON i.id=l.id
	WHERE l.entry_type='usage_charge' AND COALESCE(l.usage_requested_at,l.created_at) >=
		COALESCE((`+informationSummaryBoundarySQL+`),'-infinity'::timestamptz)
	GROUP BY 1,2,3,4,5,6,7
	ON CONFLICT ON CONSTRAINT retention_seller_usage_key DO UPDATE SET
		request_count=a.request_count+excluded.request_count,
		input_tokens=a.input_tokens+excluded.input_tokens,
		output_tokens=a.output_tokens+excluded.output_tokens,
		charged_usd=a.charged_usd+excluded.charged_usd`)
	return mapDBError("archive sold subscription usage", err)
}

func deleteArchivedUsageTx(ctx context.Context, tx *sql.Tx, cutoff time.Time, limit int) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `WITH accounts AS (
		DELETE FROM retention_account_usage_daily WHERE ctid IN (
			SELECT ctid FROM retention_account_usage_daily WHERE usage_at<$1 ORDER BY usage_at LIMIT $2)
		RETURNING 1
	), sellers AS (
		DELETE FROM retention_seller_usage_daily WHERE ctid IN (
			SELECT ctid FROM retention_seller_usage_daily WHERE usage_at<$1 ORDER BY usage_at LIMIT ($2-(SELECT count(*) FROM accounts)))
		RETURNING 1
	) SELECT (SELECT count(*) FROM accounts)+(SELECT count(*) FROM sellers)`, cutoff, limit).Scan(&n)
	return n, mapDBError("delete expired usage archives", err)
}

// Each contribution lives in exactly one branch of this UNION ALL. Preserve the
// original reporting dimensions and the self-use subtotal at aggregation time
// without reconstructing a funding split from the sum of unrelated charges.
// As in retainedRequestUsageSQL, include archived UTC days only in full.
// Group-specific slices must not turn an arbitrary intraday query into an
// estimate of that day's global cost.
const retainedUsageCharges = `
	SELECT COALESCE(usage_requested_at,created_at) usage_at,COALESCE(usage_requested_at,created_at) usage_until,
		user_id,upstream_account_id,
		COALESCE(actual_model,model,'') model,pricing_rule_version,pricing_service_tier,context_class,pricing_fallback_reason,
		1::bigint request_count,COALESCE(input_tokens,0)+COALESCE(output_tokens,0) ledger_tokens,
		cache_write_tokens,cache_write_5m_tokens,cache_write_1h_tokens,
		billing_original_cost_usd(l) original_cost_usd,actual_cost_usd,charged_usd,uncovered_usd,
		CASE WHEN charged_usd=0 AND uncovered_usd=0 THEN actual_cost_usd END self_use_usd
	FROM billing_ledger_entries l WHERE entry_type='usage_charge'
	UNION ALL
	SELECT date_trunc('day',usage_at,'UTC'),date_trunc('day',usage_at,'UTC')+interval '24 hours',
		user_id,upstream_account_id,model,pricing_rule_version,pricing_service_tier,context_class,pricing_fallback_reason,
		request_count,ledger_tokens,cache_write_tokens,cache_write_5m_tokens,cache_write_1h_tokens,
		original_cost_usd,actual_cost_usd,charged_usd,uncovered_usd,self_use_usd
	FROM retention_account_usage_daily`
