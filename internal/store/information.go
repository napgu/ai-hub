package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// InformationMaintenanceLock serializes explicit cleanup, aggregation, automatic
// retention, and user deletion across every gateway instance.
const InformationMaintenanceLock int64 = 72770313

var ErrBillingOperationCleaned = fmt.Errorf("billing operation history was cleaned; operation ID cannot be reused: %w", ErrConflict)

const (
	InformationRuntime     = "runtime"
	InformationConsumption = "consumption"
	InformationSummaries   = "summaries"
	InformationFinance     = "finance"
	// InformationAll preserves the scope of pre-upgrade jobs.
	InformationAll = "all"
)

func ValidInformationCategory(category string) bool {
	switch category {
	case InformationRuntime, InformationConsumption, InformationSummaries, InformationFinance:
		return true
	}
	return false
}

const informationSummaryBoundarySQL = `SELECT max(cutoff) FROM information_cleanup_jobs
    WHERE category IN ('all','summaries') AND (status IN ('pending','running','completed') OR batch_count>0)`

type InformationCleanupReport struct {
	AffectedUsers   int64            `json:"affected_users"`
	Cutoff          time.Time        `json:"cutoff"`
	DeleteCounts    map[string]int64 `json:"delete_counts"`
	RetainedCounts  map[string]int64 `json:"retained_counts"`
	RetainedReasons map[string]int64 `json:"retained_reasons"`
}

type InformationCleanupParams struct {
	Category                                                      string
	OperationID, ActorUserID, ActorSessionID, SourceIP, RequestID string
	RetentionDays                                                 int
	Cutoff                                                        time.Time
}

type InformationCleanupJob struct {
	Category      string                   `json:"category"`
	Automatic     bool                     `json:"automatic"`
	BatchCount    int                      `json:"batch_count"`
	FailureCount  int                      `json:"failure_count"`
	RetryAt       *time.Time               `json:"retry_at"`
	ID            string                   `json:"id"`
	RetentionDays int                      `json:"retention_days"`
	Cutoff        time.Time                `json:"cutoff"`
	Status        string                   `json:"status"`
	CreatedAt     time.Time                `json:"created_at"`
	UpdatedAt     time.Time                `json:"updated_at"`
	CompletedAt   *time.Time               `json:"completed_at"`
	Report        InformationCleanupReport `json:"report"`
	Error         string                   `json:"error"`
}

// InformationCutoff deliberately uses calendar arithmetic, avoiding duration
// overflow and local daylight-saving transitions.
func InformationCutoff(now time.Time, retentionDays int) (time.Time, error) {
	if retentionDays <= 0 || retentionDays > 36500 {
		return time.Time{}, fmt.Errorf("%w: retention days must be between 1 and 36500", ErrInvalid)
	}
	now = now.UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -retentionDays)
	if cutoff.Year() < 1 {
		return time.Time{}, fmt.Errorf("%w: retention days exceed supported calendar range", ErrInvalid)
	}
	return cutoff, nil
}

func lockInformationMaintenanceTx(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, InformationMaintenanceLock)
	return mapDBError("lock information maintenance", err)
}

func newInformationReport(cutoff time.Time) InformationCleanupReport {
	return InformationCleanupReport{Cutoff: cutoff, DeleteCounts: map[string]int64{}, RetainedCounts: map[string]int64{}, RetainedReasons: map[string]int64{}}
}

const informationJobColumns = `id, retention_days, cutoff, status, created_at, updated_at, completed_at, report, last_error, category, automatic, batch_count, failure_count, retry_at`

func scanInformationJob(row rowScanner) (InformationCleanupJob, error) {
	var job InformationCleanupJob
	var report []byte
	err := row.Scan(&job.ID, &job.RetentionDays, &job.Cutoff, &job.Status, &job.CreatedAt, &job.UpdatedAt, &job.CompletedAt, &report, &job.Error, &job.Category, &job.Automatic, &job.BatchCount, &job.FailureCount, &job.RetryAt)
	if err != nil {
		return job, mapDBError("read information cleanup job", err)
	}
	// pgx returns timestamptz in local time. A later date parameter binds
	// the calendar day directly, which must be the confirmed UTC day.
	job.Cutoff = job.Cutoff.UTC()
	job.Report = newInformationReport(job.Cutoff)
	if err := json.Unmarshal(report, &job.Report); err != nil {
		return job, fmt.Errorf("decode information cleanup report: %w", err)
	}
	return job, nil
}

func (s *Store) GetInformationCleanupJob(ctx context.Context, id string) (InformationCleanupJob, error) {
	return scanInformationJob(s.db.QueryRowContext(ctx, `SELECT `+informationJobColumns+` FROM information_cleanup_jobs WHERE id=$1`, id))
}

func (s *Store) InformationCleanupHistory(ctx context.Context) ([]InformationCleanupJob, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+informationJobColumns+` FROM information_cleanup_jobs
        WHERE status NOT IN ('completed','superseded') OR id IN (SELECT id FROM information_cleanup_jobs WHERE status IN ('completed','superseded') ORDER BY updated_at DESC,id DESC LIMIT 20)
        ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, mapDBError("read cleanup history", err)
	}
	defer rows.Close()
	jobs := []InformationCleanupJob{}
	for rows.Next() {
		job, err := scanInformationJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// A partially committed job has already removed history even if an
// operator pauses or supersedes it. A merely queued job has no effect.
const effectiveInformationJobs = `(status='completed'
    OR EXISTS (SELECT 1 FROM jsonb_each_text(report->'delete_counts') c WHERE c.value::bigint>0))`

func (s *Store) InformationCleanedBefore(ctx context.Context) (*time.Time, error) {
	var cutoff *time.Time
	err := s.db.QueryRowContext(ctx, `SELECT max(cutoff) FROM information_cleanup_jobs
        WHERE category IN ('all','runtime') AND `+effectiveInformationJobs).Scan(&cutoff)
	return cutoff, mapDBError("read request history boundary", err)
}

// For global reports distinguish retired history from days that can still
// be counted in full, but without per-request precision. Finance has no
// effect on either horizon.
func (s *Store) InformationUsageBoundaries(ctx context.Context) (retired, dailyOnly *time.Time, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT max(cutoff) FILTER (WHERE category IN ('all','summaries')),
        max(cutoff) FILTER (WHERE category IN ('runtime','consumption'))
        FROM information_cleanup_jobs WHERE `+effectiveInformationJobs).Scan(&retired, &dailyOnly)
	return retired, dailyOnly, mapDBError("read global usage boundaries", err)
}

func (s *Store) CreateInformationCleanupJob(ctx context.Context, params InformationCleanupParams) (InformationCleanupJob, error) {
	var job InformationCleanupJob
	if params.Category == "" {
		params.Category = InformationAll
	}
	if !ValidInformationCategory(params.Category) && params.Category != InformationAll {
		return job, ErrInvalid
	}
	if params.OperationID == "" || params.ActorUserID == "" {
		return job, fmt.Errorf("%w: cleanup operation and actor are required", ErrInvalid)
	}
	expected, err := InformationCutoff(s.now(), params.RetentionDays)
	if err != nil {
		return job, err
	}
	// A preview from an earlier UTC day remains safe to confirm; a later or
	// non-midnight cutoff cannot silently remove more than the chosen retention.
	if params.Cutoff.IsZero() || params.Cutoff.After(expected) || !params.Cutoff.Equal(params.Cutoff.UTC().Truncate(24*time.Hour)) {
		return job, fmt.Errorf("%w: cleanup cutoff must be a confirmed UTC midnight", ErrInvalid)
	}
	err = s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockInformationMaintenanceTx(ctx, tx); err != nil {
			return err
		}
		var actor string
		existing, err := scanInformationJob(tx.QueryRowContext(ctx, `SELECT `+informationJobColumns+` FROM information_cleanup_jobs WHERE id=$1`, params.OperationID))
		if err == nil {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(actor_user_id::text,'') FROM information_cleanup_jobs WHERE id=$1`, params.OperationID).Scan(&actor); err != nil {
				return err
			}
			if existing.Category != params.Category || actor != params.ActorUserID || existing.RetentionDays != params.RetentionDays || !existing.Cutoff.Equal(params.Cutoff) {
				return fmt.Errorf("cleanup operation replay mismatch: %w", ErrConflict)
			}
			job = existing
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		var conflict bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM information_cleanup_jobs
            WHERE status NOT IN ('completed','superseded') AND (category='all' OR $1::text='all' OR category=$1 OR status IN ('pending','running')))`, params.Category).Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return ErrConflict
		}
		report, _ := json.Marshal(newInformationReport(params.Cutoff))
		job, err = scanInformationJob(tx.QueryRowContext(ctx, `INSERT INTO information_cleanup_jobs
			(id,actor_user_id,retention_days,cutoff,report,category) VALUES ($1,$2,$3,$4,$5,$6)
			RETURNING `+informationJobColumns, params.OperationID, params.ActorUserID, params.RetentionDays, params.Cutoff, report, params.Category))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_events
			(actor_user_id,actor_session_id,event_type,source_ip,subject_type,subject_id,request_id,metadata)
			VALUES ($1,$2,'information.cleanup_created',$3::inet,'information_cleanup',$4,$5,
			jsonb_build_object('retention_days',$6::integer,'cutoff',$7::timestamptz,'category',$8::text))`,
			params.ActorUserID, valueOrNil(params.ActorSessionID), valueOrNil(params.SourceIP), params.OperationID,
			valueOrNil(params.RequestID), params.RetentionDays, params.Cutoff, params.Category)
		return mapDBError("audit information cleanup", err)
	})
	return job, err
}

func validateInformationCutoff(cutoff time.Time) error {
	if cutoff.IsZero() || !cutoff.Equal(cutoff.UTC().Truncate(24*time.Hour)) {
		return fmt.Errorf("%w: cutoff must be UTC midnight", ErrInvalid)
	}
	return nil
}

func (s *Store) PreviewInformationCleanup(ctx context.Context, cutoff time.Time) (InformationCleanupReport, error) {
	return s.PreviewInformationCategory(ctx, cutoff, InformationAll)
}

func (s *Store) PreviewInformationCategory(ctx context.Context, cutoff time.Time, category string) (InformationCleanupReport, error) {
	report := newInformationReport(cutoff)
	if !ValidInformationCategory(category) && category != InformationAll {
		return report, ErrInvalid
	}
	if err := validateInformationCutoff(cutoff); err != nil {
		return report, err
	}
	// A consistent read is sufficient for a preview. Temporary tables are
	// private to this transaction, so previews never block maintenance.
	err := s.withTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if err := prepareInformationCandidates(ctx, tx, cutoff, 2147483647, category); err != nil {
			return err
		}
		return informationReportTx(ctx, tx, cutoff, &report, category, true)
	})
	return report, err
}

// A request may have lost its raw detail already. Keep admission time as
// the common boundary. Only seed IDs from records that this category can
// actually remove, otherwise an earlier category can starve later batches.
// Apply the limit before deduplication so a small batch can stop reading
// eligible rows without sorting the entire backlog. A request appearing
// in more than one source may make a batch smaller, never empty.
const informationRequestCandidates = `
    WITH ids AS (
        SELECT request_id FROM usage_requests WHERE $3 AND requested_at < $1
        UNION ALL SELECT request_id FROM quota_reservations WHERE $3 AND created_at < $1
        UNION ALL SELECT request_id FROM concurrency_leases WHERE $3 AND created_at < $1
        UNION ALL SELECT request_id FROM billing_reservations WHERE (($4 AND state='settled') OR ($3 AND state='released')) AND created_at < $1
        UNION ALL SELECT request_id FROM billing_ledger_entries WHERE $4 AND entry_type='usage_charge'
            AND request_id IS NOT NULL AND COALESCE(usage_requested_at,created_at) < $1
    ), candidates AS (
    SELECT i.request_id, COALESCE(($3 AND b.state='released') OR ($4 AND b.state='settled'),false) AS remove_billing
    FROM ids i
    LEFT JOIN usage_requests u USING(request_id)
    LEFT JOIN billing_reservations b USING(request_id)
    LEFT JOIN quota_reservations q USING(request_id)
    LEFT JOIN concurrency_leases c USING(request_id)
    LEFT JOIN billing_ledger_entries l ON l.request_id=i.request_id AND l.entry_type='usage_charge'
    WHERE COALESCE(u.requested_at,l.usage_requested_at,b.created_at,q.created_at,l.created_at,c.created_at) < $1
        AND (u.request_id IS NULL OR (u.state<>'in_progress' AND u.completed_at IS NOT NULL))
        AND (b.request_id IS NULL OR b.state IN ('settled','released'))
        AND (q.request_id IS NULL OR q.state IN ('settled','released'))
        AND (c.request_id IS NULL OR c.lease_expires_at<=now())
    LIMIT $2
    ) SELECT DISTINCT request_id,remove_billing FROM candidates`

func includesCategory(category, part string) bool {
	return category == part || category == InformationAll
}

func prepareInformationCandidates(ctx context.Context, tx *sql.Tx, cutoff time.Time, limit int, category string) error {
	if category == InformationSummaries {
		return nil
	}
	runtime := includesCategory(category, InformationRuntime)
	charges := includesCategory(category, InformationConsumption)
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE info_requests ON COMMIT DROP AS `+informationRequestCandidates, cutoff, limit, runtime, charges); err != nil {
		return mapDBError("prepare request cleanup", err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX ON info_requests(request_id)`); err != nil {
		return err
	}
	if category == InformationRuntime {
		return nil
	}
	if category == InformationConsumption {
		_, err := tx.ExecContext(ctx, `CREATE TEMP TABLE info_ledger ON COMMIT DROP AS
            SELECT id FROM billing_ledger_entries WHERE entry_type='usage_charge' AND request_id IN (SELECT request_id FROM info_requests)`)
		return mapDBError("select usage charges", err)
	}
	statements := []string{
		`CREATE TEMP TABLE info_lots ON COMMIT DROP AS SELECT l.id FROM billing_cash_credit_lots l
		 WHERE l.created_at < $1 AND l.remaining_usd=0
		 AND NOT EXISTS (SELECT 1 FROM billing_charge_allocations a WHERE a.cash_credit_lot_id=l.id AND NOT EXISTS (SELECT 1 FROM info_requests r WHERE r.request_id=a.request_id))
		 AND NOT EXISTS (SELECT 1 FROM billing_reservations b WHERE b.user_id=l.user_id AND b.state='reserved' AND b.cash_lot_cutoff >= l.lot_sequence)
		 AND NOT EXISTS (SELECT 1 FROM billing_reservation_sources f JOIN billing_reservations b USING(request_id) WHERE f.user_id=l.user_id AND b.state='reserved' AND f.cash_lot_cutoff>=l.lot_sequence)
		 ORDER BY l.id LIMIT $2`,
		`CREATE TEMP TABLE info_ledger ON COMMIT DROP AS SELECT l.id FROM billing_ledger_entries l
		 WHERE ((l.request_id IS NULL AND l.entry_type <> 'usage_charge' AND l.created_at < $1) OR (l.entry_type='usage_charge' AND EXISTS (SELECT 1 FROM info_requests r WHERE r.request_id=l.request_id)))
		 AND NOT EXISTS (SELECT 1 FROM billing_cash_credit_lots c WHERE c.source_ledger_entry_id=l.id AND NOT EXISTS (SELECT 1 FROM info_lots x WHERE x.id=c.id))
		 AND (l.entry_type='usage_charge' OR NOT EXISTS (SELECT 1 FROM billing_subscriptions s WHERE s.enabled AND s.current_period_id=l.subscription_period_id))
		 AND (l.entry_type <> 'plan_purchase' OR NOT EXISTS (
		     SELECT 1 FROM jsonb_array_elements(l.transaction_snapshot->'additional_subscriptions') copy
		     JOIN billing_subscriptions s ON s.id=(copy->>'id')::uuid
		     WHERE s.enabled AND s.current_period_id=(copy->>'period_id')::uuid))
		 AND NOT EXISTS (SELECT 1 FROM billing_subscription_operation_snapshots o JOIN billing_subscriptions s ON s.id=o.subscription_id WHERE o.ledger_entry_id=l.id AND s.enabled)
		 ORDER BY (l.request_id IS NOT NULL) DESC,l.id LIMIT ($2::bigint + (SELECT count(*) FROM billing_ledger_entries WHERE request_id IN (SELECT request_id FROM info_requests)))`,
		`CREATE TEMP TABLE info_periods ON COMMIT DROP AS SELECT p.id FROM billing_subscription_periods p
		 WHERE p.ends_at < $1 AND p.closed_at IS NOT NULL
		 AND NOT EXISTS (SELECT 1 FROM billing_subscriptions s WHERE s.enabled AND s.current_period_id=p.id)
		 AND NOT EXISTS (SELECT 1 FROM billing_reservations b WHERE p.id IN (b.day_period_id,b.week_period_id,b.month_period_id) AND NOT EXISTS (SELECT 1 FROM info_requests r WHERE r.request_id=b.request_id))
		 AND NOT EXISTS (SELECT 1 FROM billing_reservation_sources f WHERE f.subscription_period_id=p.id AND NOT EXISTS (SELECT 1 FROM info_requests r WHERE r.request_id=f.request_id))
		 AND NOT EXISTS (SELECT 1 FROM billing_reservation_layers f WHERE f.subscription_period_id=p.id AND NOT EXISTS (SELECT 1 FROM info_requests r WHERE r.request_id=f.request_id))
         AND NOT EXISTS (SELECT 1 FROM billing_charge_allocations a WHERE a.subscription_period_id=p.id AND NOT EXISTS (SELECT 1 FROM info_requests r WHERE r.request_id=a.request_id))
		 AND NOT EXISTS (SELECT 1 FROM billing_ledger_entries l WHERE l.subscription_period_id=p.id AND NOT EXISTS (SELECT 1 FROM info_ledger x WHERE x.id=l.id))
		 ORDER BY p.id LIMIT $2`,
		`CREATE TEMP TABLE info_subscriptions ON COMMIT DROP AS SELECT s.id FROM billing_subscriptions s
		 WHERE NOT s.enabled AND s.disabled_at < $1
		 AND NOT EXISTS (SELECT 1 FROM billing_subscription_periods p WHERE p.subscription_id=s.id AND NOT EXISTS (SELECT 1 FROM info_periods x WHERE x.id=p.id))
		 AND NOT EXISTS (SELECT 1 FROM billing_subscription_operation_snapshots o WHERE o.subscription_id=s.id AND NOT EXISTS (SELECT 1 FROM info_ledger x WHERE x.id=o.ledger_entry_id))
		 ORDER BY s.id LIMIT $2`,
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement, cutoff, limit); err != nil {
			return mapDBError("prepare finance cleanup", err)
		}
	}
	// Keep sale provenance while a copy can still be refunded, even when
	// the original ledger links have already expired.
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE info_sales ON COMMIT DROP AS SELECT m.id FROM marketplace_sales m
        WHERE m.created_at < $1
        AND (m.buyer_ledger_entry_id IS NULL OR m.buyer_ledger_entry_id IN (SELECT id FROM info_ledger))
        AND (m.seller_ledger_entry_id IS NULL OR m.seller_ledger_entry_id IN (SELECT id FROM info_ledger))
        AND NOT EXISTS (SELECT 1 FROM billing_subscription_entitlements e JOIN billing_subscriptions s ON s.id=e.subscription_id
             WHERE e.purchase_sale_id=m.id AND s.enabled AND e.superseded_at IS NULL AND (e.ends_at IS NULL OR e.ends_at>now()))
        AND NOT EXISTS (SELECT 1 FROM billing_subscription_refunds r WHERE r.purchase_sale_id=m.id AND r.created_at >= $1)
        ORDER BY m.id LIMIT $2`, cutoff, limit); err != nil {
		return mapDBError("prepare information cleanup sales", err)
	}
	_, err := tx.ExecContext(ctx, `CREATE TEMP TABLE info_refunds ON COMMIT DROP AS
        (SELECT operation_id,entitlement_id FROM billing_subscription_refunds
            WHERE created_at < $1 AND purchase_sale_id IS NULL ORDER BY created_at LIMIT $2)
        UNION ALL SELECT operation_id,entitlement_id FROM billing_subscription_refunds
            WHERE purchase_sale_id IN (SELECT id FROM info_sales)`, cutoff, limit)
	return mapDBError("prepare information cleanup refunds", err)
}

const informationBillingAuditKinds = `('billing.rate_updated','billing.model_multiplier_updated','billing.model_price_updated',
	'billing.recharged','billing.adjusted','billing.subscription_updated','billing.subscription_disabled','billing.card_used','billing.card_draw',
	'billing.plan_create','billing.plan_update','billing.plan_delete','billing.plan_purchase','billing.plan_renewal',
	'billing.subscription_preferences','billing.cash_preferences','billing.cash_models_updated',
	'billing.channel_create','billing.channel_update','billing.channel_delete','billing.model_channels_changed',
	'billing.official_discount_updated','billing.alpha_search_price_updated','billing.images_price_updated','billing.plan_refund')`
