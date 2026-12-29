package store

import (
	"context"
	"database/sql"
	"time"
)

// Preserve the full population before removing the first detail of a day.
// A normal hourly rollup already covers most batches. Repair missing months,
// missing dimensions and late completions before their raw rows disappear.
func preserveRequestSummariesTx(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `WITH boundary AS (`+informationSummaryBoundarySQL+`)
      SELECT DISTINCT greatest(date_trunc('month',u.requested_at,'UTC'), (SELECT * FROM boundary)) AS since
      FROM info_requests r JOIN usage_requests u USING(request_id)
      LEFT JOIN usage_daily d ON d.usage_day=(u.requested_at AT TIME ZONE 'UTC')::date
      AND d.user_id=u.user_id AND d.api_key_id=u.api_key_id
      AND d.project_id IS NOT DISTINCT FROM u.project_id AND d.upstream_account_id IS NOT DISTINCT FROM u.upstream_account_id
      AND d.model=u.model AND d.endpoint=u.endpoint AND d.status_class=COALESCE(u.http_status/100,0)::smallint
      AND d.error_code IS NOT DISTINCT FROM u.error_code
      WHERE u.requested_at>=COALESCE((SELECT * FROM boundary),'-infinity'::timestamptz)
      AND (d.id IS NULL OR d.updated_at<u.completed_at OR NOT EXISTS (
        SELECT 1 FROM usage_monthly m WHERE m.usage_month=date_trunc('month',u.requested_at AT TIME ZONE 'UTC')::date
        AND m.user_id=u.user_id AND m.api_key_id=u.api_key_id AND m.model=u.model
        AND m.upstream_account_id IS NOT DISTINCT FROM u.upstream_account_id
        AND m.project_id IS NOT DISTINCT FROM u.project_id AND m.endpoint=u.endpoint
        AND m.status_class=d.status_class AND m.error_code IS NOT DISTINCT FROM d.error_code AND m.updated_at>=u.completed_at))`)
	if err != nil {
		return mapDBError("check usage snapshots", err)
	}
	var months []time.Time
	defer rows.Close()
	for rows.Next() {
		var start time.Time
		if err := rows.Scan(&start); err != nil {
			return err
		}
		months = append(months, start.UTC())
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, start := range months {
		if err := rebuildInformationMonthTx(ctx, tx, start, "UTC"); err != nil {
			return err
		}
	}
	return nil
}

// A raw detail cutoff must never advance the separate aggregate boundary.
const informationDetailBoundarySQL = `SELECT max(cutoff) FROM information_cleanup_jobs
    WHERE category IN ('runtime','all') AND (status='completed' OR batch_count>0)`

// Both account and global usage have a live window longer than the default
// detail horizon. For complete UTC days that may already have lost detail,
// read the durable population and add only later or unmatched completions.
// Never expand a partial-day filter to include a whole day's activity.
func retainedRequestUsageSQL(all bool) string {
	start, end := "$1", "$2"
	history := ""
	if all {
		start, end = "$2", "$3"
		history = `SELECT user_id,model,upstream_account_id,request_count,error_count,input_tokens,cached_input_tokens,
            cache_write_tokens,cache_write_5m_tokens,cache_write_1h_tokens,output_tokens,reasoning_tokens
            FROM usage_monthly WHERE usage_month<$1::date UNION ALL `
	}
	// #nosec G202 -- window argument positions and projection are constants.
	return `WITH days AS (
        SELECT * FROM usage_daily WHERE usage_day < ((` + informationDetailBoundarySQL + `) AT TIME ZONE 'UTC')::date
        AND usage_day::timestamp AT TIME ZONE 'UTC'>=` + start + `
        AND (usage_day+1)::timestamp AT TIME ZONE 'UTC'<=` + end + `
    ) ` + history + `
    SELECT user_id,model,upstream_account_id,request_count,error_count,input_tokens,cached_input_tokens,
        cache_write_tokens,cache_write_5m_tokens,cache_write_1h_tokens,output_tokens,reasoning_tokens FROM days
    UNION ALL
    SELECT u.user_id,u.model,u.upstream_account_id,1::bigint,
        CASE WHEN state IN ('failed','cancelled') OR http_status>=400 OR u.error_code IS NOT NULL THEN 1 ELSE 0 END::bigint,
        u.input_tokens,u.cached_input_tokens,u.cache_write_tokens,u.cache_write_5m_tokens,u.cache_write_1h_tokens,u.output_tokens,u.reasoning_tokens
    FROM usage_requests u WHERE u.state<>'in_progress' AND u.completed_at IS NOT NULL
        AND u.requested_at>=` + start + ` AND u.requested_at<` + end + `
        AND NOT EXISTS (SELECT 1 FROM days d WHERE d.usage_day=(u.requested_at AT TIME ZONE 'UTC')::date
            AND d.user_id=u.user_id AND d.api_key_id=u.api_key_id AND d.model=u.model AND d.endpoint=u.endpoint
            AND d.upstream_account_id IS NOT DISTINCT FROM u.upstream_account_id
            AND d.project_id IS NOT DISTINCT FROM u.project_id AND d.status_class=COALESCE(u.http_status/100,0)::smallint
            AND d.error_code IS NOT DISTINCT FROM u.error_code AND u.completed_at<=d.updated_at)`
}
