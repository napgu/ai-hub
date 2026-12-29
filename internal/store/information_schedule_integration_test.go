//go:build integration

package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInformationScheduleUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := newInformationIntegrationStore(t, ctx)
	migrations, err := EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations {
		if migration.Name >= "0087" {
			break
		}
		if _, err := s.db.ExecContext(ctx, migration.SQL); err != nil {
			t.Fatalf("apply predecessor %s: %v", migration.Name, err)
		}
	}
	var id string
	if err := s.db.QueryRowContext(ctx, `INSERT INTO information_cleanup_jobs(id,retention_days,cutoff,status,report)
		VALUES(gen_random_uuid(),90,'2025-01-01T00:00:00Z','running','{"delete_counts":{"usage_requests":42}}')
		RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC()
	billingIntegrationHelperMigration(t, ctx, s, "0087_retention_policies.sql")
	settings, err := s.GetInformationSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next, err := nextInformationRun(time.Now(), "04:00")
	early, _ := nextInformationRun(before, "04:00")
	if err != nil || (!settings.NextRunAt.Equal(next) && !settings.NextRunAt.Equal(early)) || settings.RunTime != "04:00" || settings.Revision != 1 ||
		!slices.Equal(settings.Policies, []InformationPolicy{{"runtime", 30, true}, {"consumption", 60, true}, {"summaries", 180, true}, {"finance", 180, true}}) {
		t.Fatalf("upgrade settings %+v, err %v", settings, err)
	}
	s.now = func() time.Time { return settings.NextRunAt.Add(-time.Second) }
	if err := s.ScheduleInformationCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.InformationCleanupHistory(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].ID != id || jobs[0].Status != "running" || jobs[0].Category != InformationAll ||
		jobs[0].Automatic || jobs[0].Report.DeleteCounts["usage_requests"] != 42 {
		t.Fatalf("migration changed legacy cleanup: %+v %v", jobs, err)
	}
}

func TestInformationScheduleConcurrentDispatchAndControls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := informationIntegrationStore(t, ctx)
	owner := globalUsageIntegrationUser(t, ctx, s, "retention-owner", UserRoleOwner)
	member := globalUsageIntegrationUser(t, ctx, s, "retention-member", UserRoleMember)
	settings, err := s.GetInformationSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := settings.NextRunAt.Add(-time.Second)
	s.now = func() time.Time { return now }
	if err := s.ScheduleInformationCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if jobs, err := s.InformationCleanupHistory(ctx); err != nil || len(jobs) != 0 {
		t.Fatalf("scheduled before first run: %+v %v", jobs, err)
	}

	// Simulate a restart after missing two daily ticks and UTC midnight.
	scheduled := settings.NextRunAt.AddDate(0, 0, 2)
	now = scheduled.Add(5 * time.Hour)
	results := make(chan error, 6)
	for range cap(results) {
		instance := New(s.db)
		instance.now = s.now
		go func() { results <- instance.ScheduleInformationCleanup(ctx) }()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := s.InformationCleanupHistory(ctx)
	if err != nil || len(jobs) != 4 {
		t.Fatalf("scheduled jobs: %+v %v", jobs, err)
	}
	var runtime InformationCleanupJob
	for _, job := range jobs {
		expected, err := InformationCutoff(scheduled, job.RetentionDays)
		if err != nil || !job.Cutoff.Equal(expected) || !job.Automatic {
			t.Fatalf("unexpected job snapshot %+v, err %v", job, err)
		}
		if job.Category == InformationRuntime {
			runtime = job
		} else if job.Status != "queued" {
			t.Fatalf("more than one active category: %+v", jobs)
		}
	}
	if runtime.Status != "pending" {
		t.Fatalf("first job %+v", runtime)
	}
	current, err := s.GetInformationSettings(ctx)
	if err != nil || !current.NextRunAt.Equal(scheduled.AddDate(0, 0, 1)) || current.Revision != settings.Revision {
		t.Fatalf("schedule did not advance atomically: %+v, err %v", current, err)
	}
	actor := billingIntegrationWrite(t, owner.ID, "change schedule", now)
	denied := billingIntegrationWrite(t, member.ID, "denied", now)
	if _, err := s.UpdateInformationSettings(ctx, denied, current); !errors.Is(err, ErrInvalid) {
		t.Fatalf("member update: %v", err)
	}
	if _, err := s.ControlInformationJob(ctx, denied, runtime.ID, "pause"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("member pause: %v", err)
	}
	paused, err := s.ControlInformationJob(ctx, actor, runtime.ID, "pause")
	if err != nil || paused.Status != "paused" || paused.RetryAt != nil {
		t.Fatalf("manual pause: %+v %v", paused, err)
	}
	if err := s.ScheduleInformationCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlInformationJob(ctx, actor, runtime.ID, "resume"); !errors.Is(err, ErrConflict) {
		t.Fatalf("resume would preempt other category: %v", err)
	}
	// Disable the active category and one queued category. Change the
	// remaining queued policy; neither stale queued cutoff may still run.
	current.Policies[1].Enabled = false
	current.Policies[2].Enabled = false
	current.Policies[3].RetentionDays = 365
	saved, err := s.UpdateInformationSettings(ctx, actor, current)
	if err != nil || saved.Revision != 2 || !slices.Equal(saved.Policies, current.Policies) {
		t.Fatalf("saved settings: %+v %v", saved, err)
	}
	if _, err := s.UpdateInformationSettings(ctx, actor, current); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale settings: %v", err)
	}
	jobs, err = s.InformationCleanupHistory(ctx)
	if err != nil || len(jobs) != 4 {
		t.Fatalf("retired jobs lost: %+v %v", jobs, err)
	}
	for _, job := range jobs {
		if job.ID == runtime.ID {
			if job.Status != "paused" {
				t.Fatalf("unchanged category lost pause: %+v", job)
			}
			continue
		}
		if job.Status != "superseded" || job.RetryAt != nil {
			t.Fatalf("outdated automatic job still active: %+v", job)
		}
		if _, err := s.ControlInformationJob(ctx, actor, job.ID, "resume"); !errors.Is(err, ErrConflict) {
			t.Fatalf("resumed superseded job: %v", err)
		}
	}
	resumed, err := s.ControlInformationJob(ctx, actor, runtime.ID, "resume")
	if err != nil || resumed.Status != "pending" || !resumed.Cutoff.Equal(runtime.Cutoff) {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	saved.RunTime = "23:45"
	saved, err = s.UpdateInformationSettings(ctx, actor, saved)
	expected, _ := nextInformationRun(now, "23:45")
	if err != nil || !saved.NextRunAt.Equal(expected) {
		t.Fatalf("clock update: %+v %v", saved, err)
	}
	now = saved.NextRunAt
	if err := s.ScheduleInformationCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err = s.InformationCleanupHistory(ctx)
	if err != nil || len(jobs) != 5 || jobs[0].Category != InformationFinance || jobs[0].RetentionDays != 365 {
		t.Fatalf("independent policy switches: %+v %v", jobs, err)
	}
	var audits int
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_events WHERE actor_user_id=$1 AND event_type IN
		('information.cleanup_paused','information.cleanup_resumed','information.settings_updated')`, owner.ID).Scan(&audits)
	if err != nil || audits != 4 {
		t.Fatalf("control audit count=%d err=%v", audits, err)
	}
}

func TestInformationScheduleRetryAndAlert(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := informationIntegrationStore(t, ctx)
	owner := globalUsageIntegrationUser(t, ctx, s, "retention-owner", UserRoleOwner)
	settings, err := s.GetInformationSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := settings.NextRunAt
	s.now = func() time.Time { return now }
	if err := s.ScheduleInformationCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM information_cleanup_jobs WHERE category='runtime'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	actor := billingIntegrationWrite(t, owner.ID, "control", now)
	// Force an exception at the end of the batch, after real worker work,
	// to verify transaction rollback and the separate failure receipt.
	if _, err := s.db.ExecContext(ctx, `CREATE FUNCTION fail_batch() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'private SQL error'; END $$;
		CREATE TRIGGER fail_batch BEFORE UPDATE OF batch_count ON information_cleanup_jobs
		FOR EACH ROW WHEN (NEW.batch_count > OLD.batch_count) EXECUTE FUNCTION fail_batch()`); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 5; attempt++ {
		before, err := s.GetInformationCleanupJob(ctx, id)
		if err != nil || before.Status != "pending" {
			t.Fatalf("attempt %d: %+v %v", attempt, before, err)
		}
		if _, err := s.RunInformationCleanupBatch(ctx, 5); err == nil || !strings.Contains(err.Error(), "private SQL error") {
			t.Fatalf("expected simulated batch failure, got %v", err)
		}
		// A competing failure report for this batch must not increment twice.
		if err := s.RecordInformationFailure(ctx, before); err != nil {
			t.Fatal(err)
		}
		after, err := s.GetInformationCleanupJob(ctx, id)
		if err != nil || after.Status != "paused" || after.FailureCount != attempt || after.BatchCount != 0 || after.Error == "" || strings.Contains(after.Error, "private SQL error") {
			t.Fatalf("failure %d: %+v %v", attempt, after, err)
		}
		if attempt == 5 {
			if after.RetryAt != nil {
				t.Fatal("retry limit ignored")
			}
			break
		}
		want := now.Add(time.Minute << (attempt - 1))
		if after.RetryAt == nil || !after.RetryAt.Equal(want) {
			t.Fatalf("retry %d at %v want %v", attempt, after.RetryAt, want)
		}
		// Backoff leaves the worker available. Hold the other jobs manually
		// so an early retry cannot be masked by an active job.
		if attempt == 1 {
			if err := s.ScheduleInformationCleanup(ctx); err != nil {
				t.Fatal(err)
			}
			jobs, err := s.InformationCleanupHistory(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, job := range jobs {
				if job.Category == InformationRuntime {
					continue
				}
				if job.Category == InformationConsumption && job.Status != "pending" {
					t.Fatalf("backoff blocked next job: %+v", job)
				}
				if _, err := s.ControlInformationJob(ctx, actor, job.ID, "pause"); err != nil {
					t.Fatal(err)
				}
			}
		}
		now = want.Add(-time.Second)
		if err := s.ScheduleInformationCleanup(ctx); err != nil {
			t.Fatal(err)
		}
		if job, err := s.GetInformationCleanupJob(ctx, id); err != nil || job.Status != "paused" {
			t.Fatalf("retried early: %+v %v", job, err)
		}
		now = want
		if err := s.ScheduleInformationCleanup(ctx); err != nil {
			t.Fatal(err)
		}
	}
	alerts, err := s.ListAlerts(ctx, "open", 10, 0)
	if err != nil || len(alerts) != 1 || alerts[0].Type != "information.cleanup_paused" || alerts[0].Details["job_id"] != id {
		t.Fatalf("failure alert: %+v %v", alerts, err)
	}
	now = now.Add(2 * 24 * time.Hour)
	if err := s.ScheduleInformationCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if jobs, err := s.InformationCleanupHistory(ctx); err != nil || len(jobs) != 4 {
		t.Fatalf("paused categories rescheduled: %+v %v", jobs, err)
	}
	resumed, err := s.ControlInformationJob(ctx, actor, id, "resume")
	if err != nil || resumed.Status != "pending" || resumed.FailureCount != 0 || resumed.RetryAt != nil || resumed.Error != "" {
		t.Fatalf("manual recovery: %+v %v", resumed, err)
	}
	if _, err := s.db.ExecContext(ctx, `DROP TRIGGER fail_batch ON information_cleanup_jobs`); err != nil {
		t.Fatal(err)
	}
	if job, err := s.RunInformationCleanupBatch(ctx, 5); err != nil || job == nil || job.Status != "completed" || job.BatchCount != 1 {
		t.Fatalf("worker recovery: %+v %v", job, err)
	}
}
