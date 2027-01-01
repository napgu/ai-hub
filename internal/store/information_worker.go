package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// RunInformationCleanupBatch commits both deletions and progress together.
// An interrupted batch rolls back; another process can immediately resume it.
// Failures remain retryable rather than dropping the durable job.
func (s *Store) RunInformationCleanupBatch(ctx context.Context, limit int) (*InformationCleanupJob, error) {
	if limit <= 0 || limit > 10_000 {
		limit = 500
	}
	var job *InformationCleanupJob
	var before InformationCleanupJob
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockInformationMaintenanceTx(ctx, tx); err != nil {
			return err
		}
		value, err := scanInformationJob(tx.QueryRowContext(ctx, `SELECT `+informationJobColumns+`
			FROM information_cleanup_jobs WHERE status IN ('pending','running') ORDER BY created_at LIMIT 1 FOR UPDATE`))
		if errors.Is(err, ErrNotFound) {
			return backfillRemovedAccountsTx(ctx, tx, limit)
		}
		if err != nil {
			return err
		}
		job = &value
		before = value
		if _, err := tx.ExecContext(ctx, `UPDATE information_cleanup_jobs SET status='running',updated_at=now(),last_error='' WHERE id=$1`, job.ID); err != nil {
			return err
		}
		job.Status = "running"
		finished, err := runInformationBatchTx(ctx, tx, job, limit)
		if err != nil {
			return err
		}
		if finished {
			finished, err = purgeRemovedAccountsTx(ctx, tx, &job.Report, limit)
			if err != nil {
				return err
			}
		}
		job.BatchCount++
		job.FailureCount = 0
		job.RetryAt = nil
		if finished {
			retained := newInformationReport(job.Cutoff)
			if err := informationReportTx(ctx, tx, job.Cutoff, &retained, job.Category, false); err != nil {
				return err
			}
			job.Report.RetainedCounts = retained.RetainedCounts
			job.Report.RetainedReasons = retained.RetainedReasons
			job.Status = "completed"
			at := s.now().UTC()
			job.CompletedAt = &at
			if _, err := tx.ExecContext(ctx, `INSERT INTO audit_events(event_type,subject_type,subject_id,metadata)
				VALUES ('information.cleanup_completed','information_cleanup',$1,jsonb_build_object('cutoff',$2::timestamptz,'category',$3::text,'automatic',$4::boolean,'deleted',$5::jsonb))`, job.ID, job.Cutoff, job.Category, job.Automatic, job.Report.DeleteCounts); err != nil {
				return mapDBError("audit completed information cleanup", err)
			}
		}
		report, err := json.Marshal(job.Report)
		if err != nil {
			return err
		}
		job.Error = ""
		job.UpdatedAt = s.now().UTC()
		_, err = tx.ExecContext(ctx, `UPDATE information_cleanup_jobs SET status=$2,report=$3,updated_at=$4,completed_at=$5,last_error='',batch_count=batch_count+1,failure_count=0,retry_at=NULL WHERE id=$1`,
			job.ID, job.Status, report, job.UpdatedAt, job.CompletedAt)
		return mapDBError("save information cleanup progress", err)
	})
	if err != nil && job != nil && ctx.Err() == nil {
		// Never persist raw SQL error strings, credentials, or parameter values
		// in an administrator-visible status response.
		errorCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		err = errors.Join(err, s.RecordInformationFailure(errorCtx, before))
	}
	if err != nil {
		return nil, err
	}
	return job, nil
}

// Terminal reservations cannot become reserved again. They are selected with
// their usage and lease state in a single snapshot. Unlike admission, pruning
// them does not change a live quota or balance. Finance locks just the owners
// of the selected sources, in the same order as money transfers.
func runInformationBatchTx(ctx context.Context, tx *sql.Tx, job *InformationCleanupJob, limit int) (bool, error) {
	if err := prepareInformationCandidates(ctx, tx, job.Cutoff, limit, job.Category); err != nil {
		return false, err
	}
	if job.Category == InformationSummaries {
		return finishInformationSummaries(ctx, tx, job, limit)
	}
	var requests bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM info_requests)`).Scan(&requests); err != nil {
		return false, err
	}
	finance := includesCategory(job.Category, InformationFinance)
	var sources bool
	if finance {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM info_lots) OR EXISTS(SELECT FROM info_ledger)
            OR EXISTS(SELECT FROM info_periods) OR EXISTS(SELECT FROM info_subscriptions)
            OR EXISTS(SELECT FROM info_sales) OR EXISTS(SELECT FROM info_refunds)`).Scan(&sources); err != nil {
			return false, err
		}
		if sources {
			if _, err := tx.ExecContext(ctx, `SELECT user_id FROM billing_accounts WHERE user_id IN (
                SELECT user_id FROM billing_cash_credit_lots JOIN info_lots USING(id)
                UNION SELECT user_id FROM billing_subscription_periods JOIN info_periods USING(id)
                UNION SELECT user_id FROM billing_subscriptions JOIN info_subscriptions USING(id)
                UNION SELECT user_id FROM billing_ledger_entries JOIN info_ledger USING(id)
                UNION SELECT buyer_user_id FROM marketplace_sales JOIN info_sales USING(id)
                UNION SELECT seller_user_id FROM marketplace_sales JOIN info_sales USING(id)
            ) ORDER BY user_id FOR UPDATE`); err != nil {
				return false, mapDBError("lock billing history owners", err)
			}
			// Selection can precede a concurrent refund commit. Once both
			// parties are locked, recheck the live links before removing a
			// sale (purchase_sale_id intentionally has no foreign key).
			if _, err := tx.ExecContext(ctx, `DELETE FROM info_sales i
                WHERE EXISTS (SELECT 1 FROM billing_subscription_refunds r WHERE r.purchase_sale_id=i.id AND r.created_at>=$1)
                OR EXISTS(SELECT 1 FROM billing_subscription_entitlements e JOIN billing_subscriptions s ON s.id=e.subscription_id
                    WHERE e.purchase_sale_id=i.id AND s.enabled AND e.superseded_at IS NULL AND (e.ends_at IS NULL OR e.ends_at>now()))`, job.Cutoff); err != nil {
				return false, err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM info_refunds i USING billing_subscription_refunds r
                WHERE i.entitlement_id=r.entitlement_id AND i.operation_id=r.operation_id AND r.purchase_sale_id IS NOT NULL
                AND NOT EXISTS (SELECT 1 FROM info_sales s WHERE s.id=r.purchase_sale_id)`); err != nil {
				return false, err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM info_subscriptions i USING billing_subscriptions s
                WHERE s.id=i.id AND (s.enabled OR s.disabled_at IS NULL OR s.disabled_at >= $1)`, job.Cutoff); err != nil {
				return false, err
			}
		}
	}
	if requests || sources {
		if err := deleteInformationCandidates(ctx, tx, job); err != nil {
			return false, err
		}
		return false, nil
	}
	if includesCategory(job.Category, InformationRuntime) {
		previous := job.Report.DeleteCounts["quota_counters"] + job.Report.DeleteCounts["quota_rate_windows"]
		if err := informationDelete(ctx, tx, &job.Report, "quota_counters", `DELETE FROM quota_counters WHERE ctid IN
            (SELECT ctid FROM quota_counters c WHERE `+expiredQuotaCounters+` ORDER BY quota_day LIMIT $2)`, job.Cutoff, limit); err != nil {
			return false, err
		}
		if err := informationDelete(ctx, tx, &job.Report, "quota_rate_windows", `DELETE FROM quota_rate_windows WHERE ctid IN
            (SELECT ctid FROM quota_rate_windows WHERE window_start<$1 ORDER BY window_start LIMIT $2)`, job.Cutoff, limit); err != nil {
			return false, err
		}
		if job.Report.DeleteCounts["quota_counters"]+job.Report.DeleteCounts["quota_rate_windows"] > previous {
			return false, nil
		}
	}
	if job.Category == InformationAll {
		return finishInformationSummaries(ctx, tx, job, limit)
	}
	return true, nil
}

func informationDelete(ctx context.Context, tx *sql.Tx, report *InformationCleanupReport, table, query string, args ...any) error {
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return mapDBError("clean information "+table, err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count cleaned %s: %w", table, err)
	}
	report.DeleteCounts[table] += count
	return nil
}

func deleteInformationCandidates(ctx context.Context, tx *sql.Tx, job *InformationCleanupJob) error {
	runtime := includesCategory(job.Category, InformationRuntime)
	finance := includesCategory(job.Category, InformationFinance)
	consumption := includesCategory(job.Category, InformationConsumption)
	if job.Category == InformationRuntime {
		if err := preserveRequestSummariesTx(ctx, tx); err != nil {
			return err
		}
	}
	if job.Category == InformationConsumption {
		if err := archiveInformationUsageTx(ctx, tx); err != nil {
			return err
		}
	}
	if finance || consumption {
		if err := authorizeInformationLedgerTx(ctx, tx, job); err != nil {
			return err
		}
	}
	if finance {
		if err := informationDelete(ctx, tx, &job.Report, "audit_events", `DELETE FROM audit_events a WHERE `+expiredBillingAudit, job.Cutoff); err != nil {
			return err
		}
		if err := informationDelete(ctx, tx, &job.Report, "billing_subscription_refunds", `DELETE FROM billing_subscription_refunds
            WHERE (operation_id,entitlement_id) IN (SELECT operation_id,entitlement_id FROM info_refunds)`); err != nil {
			return err
		}
		if err := informationDelete(ctx, tx, &job.Report, "marketplace_sales", `DELETE FROM marketplace_sales WHERE id IN (SELECT id FROM info_sales)`); err != nil {
			return err
		}
	}
	for _, statement := range []struct {
		apply        bool
		table, query string
	}{
		{consumption, "billing_charge_allocations", `DELETE FROM billing_charge_allocations WHERE request_id IN (SELECT request_id FROM info_requests)`},
		{runtime || consumption, "billing_reservation_sources", `DELETE FROM billing_reservation_sources WHERE request_id IN (SELECT request_id FROM info_requests WHERE remove_billing)`},
		{runtime || consumption, "billing_reservation_layers", `DELETE FROM billing_reservation_layers WHERE request_id IN (SELECT request_id FROM info_requests WHERE remove_billing)`},
		{runtime || consumption, "billing_reservations", `DELETE FROM billing_reservations WHERE request_id IN (SELECT request_id FROM info_requests WHERE remove_billing)`},
		{runtime, "quota_reservations", `DELETE FROM quota_reservations WHERE request_id IN (SELECT request_id FROM info_requests)`},
		{runtime, "concurrency_leases", `DELETE FROM concurrency_leases WHERE request_id IN (SELECT request_id FROM info_requests)`},
		{finance, "billing_cash_credit_lots", `DELETE FROM billing_cash_credit_lots WHERE id IN (SELECT id FROM info_lots)`},
		{finance, "billing_subscription_operation_snapshots", `DELETE FROM billing_subscription_operation_snapshots WHERE ledger_entry_id IN (SELECT id FROM info_ledger)`},
		{finance, "billing_operations", `DELETE FROM billing_operations WHERE result_ledger_entry_id IN (SELECT id FROM info_ledger)`},
		{finance || consumption, "billing_ledger_entries", `DELETE FROM billing_ledger_entries WHERE id IN (SELECT id FROM info_ledger)`},
		{runtime, "usage_requests", `DELETE FROM usage_requests WHERE request_id IN (SELECT request_id FROM info_requests)`},
	} {
		if !statement.apply {
			continue
		}
		if err := informationDelete(ctx, tx, &job.Report, statement.table, statement.query); err != nil {
			return err
		}
	}
	if finance {
		if _, err := tx.ExecContext(ctx, `UPDATE billing_subscriptions SET current_period_id=NULL
		WHERE NOT enabled AND current_period_id IN (SELECT id FROM info_periods)`); err != nil {
			return mapDBError("detach ended subscription history", err)
		}
		if err := informationDelete(ctx, tx, &job.Report, "billing_subscription_periods", `DELETE FROM billing_subscription_periods WHERE id IN (SELECT id FROM info_periods)`); err != nil {
			return err
		}
		if err := informationDelete(ctx, tx, &job.Report, "billing_subscription_entitlements", `DELETE FROM billing_subscription_entitlements WHERE subscription_id IN (SELECT id FROM info_subscriptions)`); err != nil {
			return err
		}
		if err := informationDelete(ctx, tx, &job.Report, "billing_subscriptions", `DELETE FROM billing_subscriptions WHERE id IN (SELECT id FROM info_subscriptions)`); err != nil {
			return err
		}

	}
	if !finance && !consumption {
		return nil
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM information_cleanup_authorizations WHERE transaction_id=txid_current()`)
	return mapDBError("close information deletion authorization", err)
}

func authorizeInformationLedgerTx(ctx context.Context, tx *sql.Tx, job *InformationCleanupJob) error {
	// Billing operation IDs are serialized independently of the mutable
	// operation row, so deleting that row cannot permit an in-flight replay.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('billing.operation.'||operation_id::text,0))
		FROM billing_operations WHERE result_ledger_entry_id IN (SELECT id FROM info_ledger) ORDER BY operation_id`); err != nil {
		return mapDBError("lock cleaned billing operation IDs", err)
	}
	if _, err := tx.ExecContext(ctx, `SET CONSTRAINTS billing_operations_result_ledger_fk,billing_ledger_entries_operation_id_fkey DEFERRED`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO information_cleanup_authorizations(transaction_id,job_id,table_name,row_id)
		SELECT txid_current(),$1::uuid,'billing_ledger_entries',id FROM info_ledger
		UNION ALL SELECT txid_current(),$1::uuid,'billing_subscription_operation_snapshots',ledger_entry_id
		FROM billing_subscription_operation_snapshots WHERE ledger_entry_id IN (SELECT id FROM info_ledger)`, job.ID); err != nil {
		return mapDBError("authorize selected information deletion", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO billing_operation_tombstones(operation_id)
		SELECT operation_id FROM billing_operations WHERE result_ledger_entry_id IN (SELECT id FROM info_ledger) ON CONFLICT DO NOTHING`); err != nil {
		return mapDBError("retain cleaned operation IDs", err)
	}
	return nil
}

func finishInformationSummaries(ctx context.Context, tx *sql.Tx, job *InformationCleanupJob, limit int) (bool, error) {
	archived, err := deleteArchivedUsageTx(ctx, tx, job.Cutoff, limit)
	if err != nil {
		return false, err
	}
	job.Report.DeleteCounts["archived_usage"] += archived
	previous := job.Report.DeleteCounts["usage_daily"] + job.Report.DeleteCounts["usage_monthly"]
	if err := informationDelete(ctx, tx, &job.Report, "usage_daily", `DELETE FROM usage_daily WHERE id IN
		(SELECT id FROM usage_daily WHERE usage_day < $1::date ORDER BY usage_day,id LIMIT $2)`, job.Cutoff, limit); err != nil {
		return false, err
	}
	if err := informationDelete(ctx, tx, &job.Report, "usage_monthly", `DELETE FROM usage_monthly WHERE ctid IN
		(SELECT ctid FROM usage_monthly WHERE usage_month < date_trunc('month',$1::timestamptz AT TIME ZONE 'UTC')::date ORDER BY usage_month LIMIT $2)`, job.Cutoff, limit); err != nil {
		return false, err
	}
	if archived > 0 || job.Report.DeleteCounts["usage_daily"]+job.Report.DeleteCounts["usage_monthly"] > previous {
		return false, nil
	}
	// Extending retention cannot bring back a month retired by a
	// previous policy, even if its raw requests have not expired yet.
	var retired bool
	if err := tx.QueryRowContext(ctx, `SELECT ($1::timestamptz < (`+informationSummaryBoundarySQL+`))`, job.Cutoff).Scan(&retired); err != nil || retired {
		return true, err
	}
	return true, rebuildInformationMonthTx(ctx, tx, job.Cutoff, "UTC")
}

// Rebuild additive metrics from retained daily rows. Days lacking a summary
// are supplied by detail rows, so a cleanup of the current month remains
// complete. Daily p95 values cannot be combined into a monthly percentile.
func rebuildInformationMonthTx(ctx context.Context, tx *sql.Tx, cutoff time.Time, timezone string) error {
	month := monthBucket(cutoff)
	// Persist the chosen daily population in the same transaction. Historical
	// daily totals can outlive their raw rows; late completions must therefore
	// become part of that durable population before their own detail expires.
	if err := persistInformationMonthDaysTx(ctx, tx, cutoff, timezone); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_monthly WHERE usage_month=$1::date`, month); err != nil {
		return mapDBError("clear retained monthly usage", err)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO usage_monthly (
		usage_month,user_id,api_key_id,project_id,upstream_account_id,model,endpoint,status_class,error_code,
		request_count,error_count,input_tokens,cached_input_tokens,cache_write_tokens,cache_write_5m_tokens,cache_write_1h_tokens,output_tokens,reasoning_tokens,
		request_bytes,response_bytes,p95_ttft_ms,p95_duration_ms)
		SELECT $1::date,user_id,api_key_id,project_id,upstream_account_id,model,endpoint,status_class,error_code,
		sum(request_count),sum(error_count),sum(input_tokens),sum(cached_input_tokens),sum(cache_write_tokens),sum(cache_write_5m_tokens),sum(cache_write_1h_tokens),sum(output_tokens),sum(reasoning_tokens),
		sum(request_bytes),sum(response_bytes),NULL,NULL
		FROM usage_daily WHERE usage_day >= $2::date AND usage_day >= $1::date AND usage_day < ($1::date+interval '1 month')::date
		GROUP BY user_id,api_key_id,project_id,upstream_account_id,model,endpoint,status_class,error_code`, month, cutoff)
	if err != nil {
		return mapDBError("rebuild retained monthly usage", err)
	}
	// Exact p95 is available only for dimensions whose complete retained
	// request population is still present. Never substitute an average p95.
	_, err = tx.ExecContext(ctx, `WITH exact AS (
		SELECT user_id,api_key_id,project_id,upstream_account_id,model,endpoint,
		COALESCE(http_status/100,0)::smallint status_class,error_code,count(*) n,
		ROUND(percentile_cont(0.95) WITHIN GROUP (ORDER BY ttft_ms))::bigint ttft,
		ROUND(percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms))::bigint duration
		FROM usage_requests WHERE state<>'in_progress' AND completed_at IS NOT NULL AND requested_at >= $2
		AND date_trunc('month',requested_at AT TIME ZONE $3)::date=$1::date
		GROUP BY user_id,api_key_id,project_id,upstream_account_id,model,endpoint,COALESCE(http_status/100,0)::smallint,error_code)
		UPDATE usage_monthly m SET p95_ttft_ms=e.ttft,p95_duration_ms=e.duration FROM exact e
		WHERE m.usage_month=$1::date AND m.request_count=e.n AND m.user_id=e.user_id AND m.api_key_id=e.api_key_id
		AND m.project_id IS NOT DISTINCT FROM e.project_id AND m.upstream_account_id IS NOT DISTINCT FROM e.upstream_account_id
		AND m.model=e.model AND m.endpoint=e.endpoint AND m.status_class=e.status_class AND m.error_code IS NOT DISTINCT FROM e.error_code`, month, cutoff, timezone)
	return mapDBError("restore exact retained monthly percentiles", err)
}

// Existing daily rows plus observed later completions and complete raw daily
// populations compete within each full dimension tuple. Choosing the largest
// population preserves already-pruned history; equal complete raw populations
// also permit exact daily percentiles. The event-time watermark only advances
// over rows present in this statement's snapshot.
func persistInformationMonthDaysTx(ctx context.Context, tx *sql.Tx, cutoff time.Time, timezone string) error {
	_, err := tx.ExecContext(ctx, `WITH raw AS (
		SELECT u.*,d.id snapshot_id,d.updated_at snapshot_at FROM usage_requests u LEFT JOIN usage_daily d
		ON d.usage_day=(u.requested_at AT TIME ZONE $3)::date AND u.user_id=d.user_id AND u.api_key_id=d.api_key_id
		AND u.project_id IS NOT DISTINCT FROM d.project_id AND u.upstream_account_id IS NOT DISTINCT FROM d.upstream_account_id
		AND u.model=d.model AND u.endpoint=d.endpoint AND COALESCE(u.http_status/100,0)::smallint=d.status_class
		AND u.error_code IS NOT DISTINCT FROM d.error_code
		WHERE u.state<>'in_progress' AND u.completed_at IS NOT NULL AND u.requested_at >= $2
		AND date_trunc('month',u.requested_at AT TIME ZONE $3)::date=$1::date
	), detail AS (
		SELECT (requested_at AT TIME ZONE $3)::date usage_day,user_id,api_key_id,project_id,upstream_account_id,model,endpoint,
		COALESCE(http_status/100,0)::smallint status_class,error_code,count(*)::bigint request_count,
		count(*) FILTER (WHERE state IN ('failed', 'cancelled') OR http_status>=400 OR error_code IS NOT NULL)::bigint error_count,
		sum(input_tokens)::bigint input_tokens,sum(cached_input_tokens)::bigint cached_input_tokens,
		sum(cache_write_tokens)::bigint cache_write_tokens,sum(cache_write_5m_tokens)::bigint cache_write_5m_tokens,sum(cache_write_1h_tokens)::bigint cache_write_1h_tokens,sum(output_tokens)::bigint output_tokens,
		sum(reasoning_tokens)::bigint reasoning_tokens,sum(request_bytes)::bigint request_bytes,sum(response_bytes)::bigint response_bytes,
		count(ttft_ms)::bigint ttft_count,COALESCE(sum(ttft_ms),0)::numeric ttft_sum_ms,
		ROUND(percentile_cont(0.95) WITHIN GROUP (ORDER BY ttft_ms))::bigint p95_ttft_ms,
		count(duration_ms)::bigint duration_count,COALESCE(sum(duration_ms),0)::numeric duration_sum_ms,
		ROUND(percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms))::bigint p95_duration_ms,
		GREATEST(now(),max(completed_at)) updated_at
		FROM raw GROUP BY (requested_at AT TIME ZONE $3)::date,user_id,api_key_id,project_id,upstream_account_id,model,endpoint,COALESCE(http_status/100,0)::smallint,error_code
	), late AS (
		SELECT snapshot_id,count(*)::bigint request_count,
		count(*) FILTER (WHERE state IN ('failed', 'cancelled') OR http_status>=400 OR error_code IS NOT NULL)::bigint error_count,
		sum(input_tokens)::bigint input_tokens,sum(cached_input_tokens)::bigint cached_input_tokens,
		sum(cache_write_tokens)::bigint cache_write_tokens,sum(cache_write_5m_tokens)::bigint cache_write_5m_tokens,sum(cache_write_1h_tokens)::bigint cache_write_1h_tokens,sum(output_tokens)::bigint output_tokens,
		sum(reasoning_tokens)::bigint reasoning_tokens,sum(request_bytes)::bigint request_bytes,sum(response_bytes)::bigint response_bytes,
		count(ttft_ms)::bigint ttft_count,COALESCE(sum(ttft_ms),0)::numeric ttft_sum_ms,
		count(duration_ms)::bigint duration_count,COALESCE(sum(duration_ms),0)::numeric duration_sum_ms,max(completed_at) completed_through
		FROM raw WHERE snapshot_id IS NOT NULL AND completed_at>snapshot_at GROUP BY snapshot_id
	), candidates AS (
		SELECT d.usage_day,d.user_id,d.api_key_id,d.project_id,d.upstream_account_id,d.model,d.endpoint,d.status_class,d.error_code,
		d.request_count+COALESCE(l.request_count,0) request_count,d.error_count+COALESCE(l.error_count,0) error_count,d.input_tokens+COALESCE(l.input_tokens,0) input_tokens,
		d.cached_input_tokens+COALESCE(l.cached_input_tokens,0) cached_input_tokens,d.cache_write_tokens+COALESCE(l.cache_write_tokens,0) cache_write_tokens,
		d.cache_write_5m_tokens+COALESCE(l.cache_write_5m_tokens,0) cache_write_5m_tokens,d.cache_write_1h_tokens+COALESCE(l.cache_write_1h_tokens,0) cache_write_1h_tokens,
		d.output_tokens+COALESCE(l.output_tokens,0) output_tokens,d.reasoning_tokens+COALESCE(l.reasoning_tokens,0) reasoning_tokens,
		d.request_bytes+COALESCE(l.request_bytes,0) request_bytes,d.response_bytes+COALESCE(l.response_bytes,0) response_bytes,
		d.ttft_count+COALESCE(l.ttft_count,0) ttft_count,d.ttft_sum_ms+COALESCE(l.ttft_sum_ms,0) ttft_sum_ms,
		CASE WHEN l.snapshot_id IS NULL THEN d.p95_ttft_ms ELSE NULL END p95_ttft_ms,
		d.duration_count+COALESCE(l.duration_count,0) duration_count,d.duration_sum_ms+COALESCE(l.duration_sum_ms,0) duration_sum_ms,
		CASE WHEN l.snapshot_id IS NULL THEN d.p95_duration_ms ELSE NULL END p95_duration_ms,
		GREATEST(d.updated_at,l.completed_through) updated_at,0 preference
		FROM usage_daily d LEFT JOIN late l ON l.snapshot_id=d.id
		WHERE d.usage_day >= $2::date AND d.usage_day >= $1::date AND d.usage_day < ($1::date+interval '1 month')::date
		UNION ALL SELECT detail.*,1 preference FROM detail
	), retained AS (
		SELECT *,row_number() OVER (PARTITION BY usage_day,user_id,api_key_id,project_id,upstream_account_id,model,endpoint,status_class,error_code
		ORDER BY request_count DESC,preference DESC) selected FROM candidates
	) INSERT INTO usage_daily (
		usage_day,user_id,api_key_id,project_id,upstream_account_id,model,endpoint,status_class,error_code,
		request_count,error_count,input_tokens,cached_input_tokens,cache_write_tokens,cache_write_5m_tokens,cache_write_1h_tokens,output_tokens,reasoning_tokens,request_bytes,response_bytes,
		ttft_count,ttft_sum_ms,p95_ttft_ms,duration_count,duration_sum_ms,p95_duration_ms,updated_at)
		SELECT usage_day,user_id,api_key_id,project_id,upstream_account_id,model,endpoint,status_class,error_code,
		request_count,error_count,input_tokens,cached_input_tokens,cache_write_tokens,cache_write_5m_tokens,cache_write_1h_tokens,output_tokens,reasoning_tokens,request_bytes,response_bytes,
		ttft_count,ttft_sum_ms,p95_ttft_ms,duration_count,duration_sum_ms,p95_duration_ms,updated_at FROM retained WHERE selected=1
		ON CONFLICT ON CONSTRAINT usage_daily_dimensions_key DO UPDATE SET
		request_count=EXCLUDED.request_count,error_count=EXCLUDED.error_count,input_tokens=EXCLUDED.input_tokens,
		cached_input_tokens=EXCLUDED.cached_input_tokens,cache_write_tokens=EXCLUDED.cache_write_tokens,cache_write_5m_tokens=EXCLUDED.cache_write_5m_tokens,cache_write_1h_tokens=EXCLUDED.cache_write_1h_tokens,output_tokens=EXCLUDED.output_tokens,
		reasoning_tokens=EXCLUDED.reasoning_tokens,request_bytes=EXCLUDED.request_bytes,response_bytes=EXCLUDED.response_bytes,
		ttft_count=EXCLUDED.ttft_count,ttft_sum_ms=EXCLUDED.ttft_sum_ms,p95_ttft_ms=EXCLUDED.p95_ttft_ms,
		duration_count=EXCLUDED.duration_count,duration_sum_ms=EXCLUDED.duration_sum_ms,p95_duration_ms=EXCLUDED.p95_duration_ms,updated_at=EXCLUDED.updated_at`,
		monthBucket(cutoff), cutoff, timezone)
	return mapDBError("persist retained daily usage", err)
}
