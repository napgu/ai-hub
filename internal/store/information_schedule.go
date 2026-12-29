package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// RunTime is a Beijing wall clock. The timestamp used for retention remains
// UTC midnight, exactly as it is for a manually confirmed cleanup.
type InformationSettings struct {
	Policies  []InformationPolicy `json:"policies"`
	RunTime   string              `json:"run_time"`
	NextRunAt time.Time           `json:"next_run_at"`
	Revision  int64               `json:"revision"`
}

type InformationPolicy struct {
	Category      string `json:"category"`
	RetentionDays int    `json:"retention_days"`
	Enabled       bool   `json:"enabled"`
}

var informationBeijing = time.FixedZone("UTC+8", 8*60*60)

func nextInformationRun(now time.Time, runTime string) (time.Time, error) {
	clock, err := time.Parse("15:04", runTime)
	if err != nil || clock.Format("15:04") != runTime {
		return time.Time{}, fmt.Errorf("%w: expected Beijing HH:MM", ErrInvalid)
	}
	local := now.In(informationBeijing)
	next := time.Date(local.Year(), local.Month(), local.Day(), clock.Hour(), clock.Minute(), 0, 0, informationBeijing)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next.UTC(), nil
}

func ValidateInformationSettings(settings InformationSettings) error {
	if settings.Revision < 1 || len(settings.Policies) != 4 {
		return fmt.Errorf("%w: four policies and a revision are required", ErrInvalid)
	}
	if _, err := nextInformationRun(time.Time{}, settings.RunTime); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, policy := range settings.Policies {
		if !ValidInformationCategory(policy.Category) {
			return fmt.Errorf("%w: invalid retention category", ErrInvalid)
		}
		if seen[policy.Category] || policy.RetentionDays < 1 || policy.RetentionDays > 36500 {
			return fmt.Errorf("%w: duplicate category or invalid retention days", ErrInvalid)
		}
		seen[policy.Category] = true
	}
	return nil
}

// A single statement keeps the policies and revision from separate updates
// from being mixed in a dashboard response.
func readInformationSettings(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (InformationSettings, error) {
	rows, err := db.QueryContext(ctx, `SELECT run_time,next_run_at,revision,category,retention_days,enabled
		FROM information_retention_settings CROSS JOIN information_retention_policies
		ORDER BY CASE category WHEN 'runtime' THEN 1 WHEN 'consumption' THEN 2 WHEN 'summaries' THEN 3 ELSE 4 END`)
	if err != nil {
		return InformationSettings{}, mapDBError("read information settings", err)
	}
	defer rows.Close()
	var settings InformationSettings
	for rows.Next() {
		var policy InformationPolicy
		if err := rows.Scan(&settings.RunTime, &settings.NextRunAt, &settings.Revision, &policy.Category, &policy.RetentionDays, &policy.Enabled); err != nil {
			return InformationSettings{}, fmt.Errorf("scan information settings: %w", err)
		}
		settings.Policies = append(settings.Policies, policy)
	}
	if err := rows.Err(); err != nil {
		return InformationSettings{}, err
	}
	if err := ValidateInformationSettings(settings); err != nil {
		return InformationSettings{}, err
	}
	return settings, nil
}

func (s *Store) GetInformationSettings(ctx context.Context) (InformationSettings, error) {
	return readInformationSettings(ctx, s.db)
}

func lockInformationOwnerTx(ctx context.Context, tx *sql.Tx, actor string) error {
	if err := lockInformationMaintenanceTx(ctx, tx); err != nil {
		return err
	}
	var owner bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND role='owner' AND status='active' FOR SHARE)`, actor).Scan(&owner); err != nil {
		return mapDBError("verify information maintenance owner", err)
	}
	if !owner {
		return fmt.Errorf("%w: active Owner required", ErrInvalid)
	}
	return nil
}

func informationSettingsAudit(settings InformationSettings) map[string]any {
	values := map[string]any{"run_time": settings.RunTime, "revision": settings.Revision}
	for _, policy := range settings.Policies {
		values[policy.Category] = map[string]any{"retention_days": policy.RetentionDays, "enabled": policy.Enabled}
	}
	return values
}

func (s *Store) UpdateInformationSettings(ctx context.Context, actor BillingWriteParams, settings InformationSettings) (InformationSettings, error) {
	if err := ValidateInformationSettings(settings); err != nil {
		return InformationSettings{}, err
	}
	var saved InformationSettings
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockInformationOwnerTx(ctx, tx, actor.ActorUserID); err != nil {
			return err
		}
		previous, err := readInformationSettings(ctx, tx)
		if err != nil {
			return err
		}
		if settings.Revision != previous.Revision {
			return fmt.Errorf("%w: information settings changed", ErrConflict)
		}
		actor.At = normalizedBillingTime(actor.At, s.now)
		next, err := nextInformationRun(s.now(), settings.RunTime)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE information_retention_settings
			SET revision=revision+1,run_time=$1,next_run_at=$2 WHERE singleton`, settings.RunTime, next); err != nil {
			return mapDBError("save information schedule", err)
		}
		for _, policy := range settings.Policies {
			if _, err := tx.ExecContext(ctx, `UPDATE information_retention_policies SET retention_days=$2,enabled=$3 WHERE category=$1`,
				policy.Category, policy.RetentionDays, policy.Enabled); err != nil {
				return mapDBError("save information policy", err)
			}
		}
		// A new policy must not require resuming an obsolete cutoff. Retire
		// old automatic jobs with their committed counts intact. A clock-only
		// edit withdraws the queue but does not interrupt work in progress.
		result, err := tx.ExecContext(ctx, `UPDATE information_cleanup_jobs j
			SET status='superseded',retry_at=NULL,updated_at=$1
			FROM information_retention_policies p
			WHERE j.category=p.category AND j.automatic AND j.status NOT IN ('completed','superseded')
			AND (NOT p.enabled OR p.retention_days<>j.retention_days OR ($2 AND j.status='queued'))`,
			s.now().UTC(), previous.RunTime != settings.RunTime)
		if err != nil {
			return mapDBError("retire outdated information cleanup", err)
		}
		retired, err := result.RowsAffected()
		if err != nil {
			return err
		}
		saved, err = readInformationSettings(ctx, tx)
		if err != nil {
			return err
		}
		return appendBillingAuditTx(ctx, tx, actor, "information.settings_updated", "information_settings", "retention",
			map[string]any{"previous": informationSettingsAudit(previous), "current": informationSettingsAudit(saved),
				"superseded_jobs": retired})
	})
	if err != nil {
		return InformationSettings{}, err
	}
	return saved, nil
}

// ScheduleInformationCleanup coalesces missed days into one daily run. The
// durable next_run_at and all four job snapshots advance in one transaction.
// A cheap idle check avoids contending with the worker on every scheduler tick.
func (s *Store) ScheduleInformationCleanup(ctx context.Context) error {
	now := s.now().UTC()
	var ready bool
	err := s.db.QueryRowContext(ctx, `SELECT next_run_at <= $1 OR (
		NOT EXISTS (SELECT 1 FROM information_cleanup_jobs WHERE status IN ('pending','running'))
		AND EXISTS (SELECT 1 FROM information_cleanup_jobs WHERE status NOT IN ('completed','superseded')
			AND (status='queued' OR retry_at<=$1)))
		FROM information_retention_settings WHERE singleton`, now).Scan(&ready)
	if err != nil || !ready {
		return mapDBError("check information schedule", err)
	}
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockInformationMaintenanceTx(ctx, tx); err != nil {
			return err
		}
		settings, err := readInformationSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !now.Before(settings.NextRunAt) {
			next, err := nextInformationRun(now, settings.RunTime)
			if err != nil {
				return err
			}
			// A delayed start must not advance the cutoff beyond the last
			// scheduled time, even if UTC midnight has since passed.
			scheduled := next.AddDate(0, 0, -1)
			_, err = tx.ExecContext(ctx, `WITH queued AS (
				INSERT INTO information_cleanup_jobs
					(id,category,automatic,status,retention_days,cutoff,created_at,updated_at)
				SELECT gen_random_uuid(),category,true,'queued',retention_days,
					(($1::timestamptz AT TIME ZONE 'UTC')::date-retention_days)::timestamp AT TIME ZONE 'UTC',$2,$2
				FROM information_retention_policies
				WHERE enabled AND NOT EXISTS (SELECT 1 FROM information_cleanup_jobs WHERE category='all' AND status NOT IN ('completed','superseded'))
				ON CONFLICT (category) WHERE status NOT IN ('completed','superseded') DO NOTHING
				RETURNING id,category,retention_days,cutoff
			) INSERT INTO audit_events(occurred_at,event_type,subject_type,subject_id,metadata)
				SELECT $2,'information.cleanup_scheduled','information_cleanup',id::text,
					jsonb_build_object('category',category,'retention_days',retention_days,'cutoff',cutoff,
						'scheduled_at',$1::timestamptz,'revision',$3::bigint) FROM queued`, scheduled, now, settings.Revision)
			if err != nil {
				return mapDBError("queue scheduled information cleanup", err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE information_retention_settings SET next_run_at=$1 WHERE singleton`, next); err != nil {
				return mapDBError("advance information schedule", err)
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE information_cleanup_jobs SET status='pending',retry_at=NULL,updated_at=$1
			WHERE id=(SELECT id FROM information_cleanup_jobs WHERE status NOT IN ('completed','superseded')
				AND (status='queued' OR retry_at<=$1)
				ORDER BY created_at, CASE category WHEN 'runtime' THEN 1 WHEN 'consumption' THEN 2 WHEN 'summaries' THEN 3 ELSE 4 END
				LIMIT 1)
			AND NOT EXISTS (SELECT 1 FROM information_cleanup_jobs WHERE status IN ('pending','running'))`, now)
		return mapDBError("activate scheduled information cleanup", err)
	})
}

func (s *Store) ControlInformationJob(ctx context.Context, actor BillingWriteParams, id, action string) (InformationCleanupJob, error) {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed == uuid.Nil || parsed.String() != id || (action != "pause" && action != "resume") {
		return InformationCleanupJob{}, fmt.Errorf("%w: expected job id and pause or resume", ErrInvalid)
	}
	var job InformationCleanupJob
	err = s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockInformationOwnerTx(ctx, tx, actor.ActorUserID); err != nil {
			return err
		}
		current, err := scanInformationJob(tx.QueryRowContext(ctx, `SELECT `+informationJobColumns+` FROM information_cleanup_jobs WHERE id=$1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if current.Status == "completed" || current.Status == "superseded" || (action == "resume" && current.Status == "queued") {
			return fmt.Errorf("%w: cannot %s %s job", ErrConflict, action, current.Status)
		}
		resume := action == "resume"
		if (resume && current.Status != "paused") || (!resume && current.Status == "paused" && current.RetryAt == nil) {
			job = current
			return nil
		}
		status, event := "paused", "information.cleanup_paused"
		if resume {
			status, event = "pending", "information.cleanup_resumed"
		}
		actor.At = normalizedBillingTime(actor.At, s.now)
		job, err = scanInformationJob(tx.QueryRowContext(ctx, `UPDATE information_cleanup_jobs
			SET status=$2,updated_at=now(),retry_at=NULL,last_error='',
				failure_count=CASE WHEN $3 THEN 0 ELSE failure_count END
			WHERE id=$1 RETURNING `+informationJobColumns, id, status, resume))
		if err != nil {
			return err
		}
		return appendBillingAuditTx(ctx, tx, actor, event, "information_cleanup", id, map[string]any{
			"category": job.Category, "previous_status": current.Status, "batch_count": job.BatchCount,
			"automatic": job.Automatic, "retention_days": job.RetentionDays, "cutoff": job.Cutoff.UTC().Format(time.RFC3339),
		})
	})
	if err != nil {
		return InformationCleanupJob{}, err
	}
	return job, nil
}

const informationFailureLimit = 5

// RecordInformationFailure runs after the failed transaction rolls back.
// A worker on another instance may already have committed progress, or an
// Owner may have intervened. Only act on the exact failed batch snapshot.
func (s *Store) RecordInformationFailure(ctx context.Context, job InformationCleanupJob) error {
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := lockInformationMaintenanceTx(ctx, tx); err != nil {
			return err
		}
		now := s.now().UTC()
		count := job.FailureCount + 1
		var retry *time.Time
		message := "清理批次连续失败，任务已暂停，请检查服务后手动恢复。"
		if count < informationFailureLimit {
			at := now.Add(time.Minute << job.FailureCount)
			retry = &at
			message = "清理批次失败，将自动重试。"
		}
		var category string
		err := tx.QueryRowContext(ctx, `UPDATE information_cleanup_jobs
			SET status='paused',failure_count=failure_count+1,last_error=$1,retry_at=$2,updated_at=$3
			WHERE id=$4 AND status IN ('pending','running') AND batch_count=$5 AND failure_count=$6 AND updated_at=$7
			RETURNING category`, message, retry, now, job.ID, job.BatchCount, job.FailureCount, job.UpdatedAt).Scan(&category)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return mapDBError("record information cleanup failure", err)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_events(occurred_at,event_type,severity,success,subject_type,subject_id,metadata)
			VALUES ($1,'information.cleanup_failed','warning',false,'information_cleanup',$2,
				jsonb_build_object('category',$3::text,'failure_count',$4::integer,'retry_at',$5::timestamptz))`, now, job.ID, category, count, retry)
		if err != nil {
			return mapDBError("audit information cleanup failure", err)
		}
		if retry != nil {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO alerts
			(created_at,updated_at,last_occurred_at,alert_type,severity,dedupe_key,title,details)
			VALUES ($1,$1,$1,'information.cleanup_paused','warning','information.cleanup_paused.'||$2::text,
				'数据维护连续失败，清理任务已暂停',
				jsonb_build_object('job_id',$2::text,'category',$3::text,'failure_count',$4::integer))
			ON CONFLICT (dedupe_key) WHERE status<>'resolved' AND dedupe_key IS NOT NULL
			DO UPDATE SET status='open',acknowledged_at=NULL,acknowledged_by=NULL,
				occurrence_count=alerts.occurrence_count+1,last_occurred_at=$1,updated_at=$1,details=EXCLUDED.details`,
			now, job.ID, category, count)
		return mapDBError("alert on repeated information cleanup failure", err)
	})
}
