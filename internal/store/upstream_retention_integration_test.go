//go:build integration

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestUpstreamRetentionUpgrade(t *testing.T) {
	ctx := t.Context()
	s := newInformationIntegrationStore(t, ctx)
	migrations, err := EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations {
		if m.Name >= "0096" {
			break
		}
		if _, err := s.db.ExecContext(ctx, m.SQL); err != nil {
			t.Fatalf("%s: %v", m.Name, err)
		}
	}
	// Simulate a released account with only seller summaries and obsolete
	// grants, an unused supplier, a disabled account and a dissolved pool.
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO upstream_accounts(id,credential_kind,credential_removed_at) VALUES
			('a100000000000001','oauth',NULL), ('a100000000000002','supplier',now()),
			('a100000000000003','oauth',NULL), ('a100000000000004','combination',now());
		INSERT INTO retention_seller_usage_daily
			(usage_at,seller_user_id,user_id,plan_id,model,upstream_account_id,request_count,input_tokens,output_tokens,charged_usd)
			VALUES(now()-interval '1 year',gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),'model','a100000000000001',1,10,20,1);
		INSERT INTO upstream_account_egress(account_id,revision) VALUES('a100000000000001',1);
		INSERT INTO egress_registrations(id,provider,account_id,state,revision,created_at)
			VALUES(gen_random_uuid(),'codex','a100000000000002','committed',1,now());
		INSERT INTO upstream_quota_guard_states(account_id) VALUES('a100000000000001');
		INSERT INTO model_identifications(account_id,requested_model,run_id,run_status,run_started_at)
			VALUES('a100000000000001','model',gen_random_uuid(),'running',now());
		UPDATE billing_channels SET provider_mode='selected',revision=5 WHERE is_default;
		INSERT INTO billing_channel_accounts(channel_id,account_id)
			SELECT id,'a100000000000001' FROM billing_channels WHERE is_default;
		UPDATE upstream_accounts SET status='available',credential_removed_at=now() WHERE id='a100000000000001';`); err != nil {
		t.Fatal(err)
	}
	billingIntegrationHelperMigration(t, ctx, s, "0096_upstream_account_retention.sql")
	f := &billingPlanFixture{s: s, ctx: ctx}
	retentionCount(t, f, 2, `SELECT count(*) FROM upstream_retired_ids`)
	retentionCount(t, f, 1, `SELECT count(*) FROM upstream_accounts WHERE id='a100000000000001' AND status='unavailable'`)
	retentionCount(t, f, 1, `SELECT count(*) FROM upstream_accounts WHERE id='a100000000000002'`)
	retentionCount(t, f, 2, `SELECT count(*) FROM upstream_accounts WHERE id IN ('a100000000000003','a100000000000004')`)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_channels WHERE provider_mode='selected' AND revision=6`)
	retentionCount(t, f, 2, `SELECT version FROM egress_state`)
	retentionCount(t, f, 0, `SELECT (SELECT count(*) FROM billing_channel_accounts) + (SELECT count(*) FROM egress_registrations)
		+ (SELECT count(*) FROM upstream_account_egress) + (SELECT count(*) FROM upstream_quota_guard_states) + (SELECT count(*) FROM model_identifications)`)
	// Upgrading never deletes account metadata. Idle maintenance processes
	// at most one ID here and resumes from its cursor after a restart.
	if _, err := s.db.ExecContext(ctx, `UPDATE information_retention_policies SET enabled=false`); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []int64{1, 0, 0} {
		if job, err := New(s.db).RunInformationCleanupBatch(ctx, 1); err != nil || job != nil {
			t.Fatalf("idle maintenance: %+v %v", job, err)
		}
		retentionCount(t, f, expected, `SELECT count(*) FROM upstream_accounts WHERE id='a100000000000002'`)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM information_retention_settings WHERE upstream_reclaim_after IS NULL`)
	retentionCount(t, f, 1, `SELECT count(*) FROM upstream_accounts WHERE id='a100000000000001'`)
	for _, query := range []string{
		`UPDATE upstream_accounts SET credential_removed_at=NULL WHERE id='a100000000000001'`,
		`INSERT INTO upstream_accounts(id) VALUES('a100000000000002')`,
	} {
		if _, err := s.db.ExecContext(ctx, query); err == nil {
			t.Fatalf("retired identity reused: %s", query)
		}
	}
	// A real automatic job must retire the account when the last archive
	// disappears, even with an entirely independent consumption policy.
	if _, err := s.db.ExecContext(ctx, `UPDATE information_retention_policies SET enabled=(category='summaries')`); err != nil {
		t.Fatal(err)
	}
	settings, err := s.GetInformationSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return settings.NextRunAt }
	if err := s.ScheduleInformationCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		job, err := s.RunInformationCleanupBatch(ctx, 1)
		if err != nil || job == nil || !job.Automatic || job.Category != InformationSummaries {
			t.Fatalf("scheduled summary: %+v %v", job, err)
		}
		if job.Status == "completed" {
			if job.Report.DeleteCounts["upstream_accounts"] != 1 || job.Report.DeleteCounts["archived_usage"] != 1 {
				t.Fatalf("automatic report: %+v", job.Report)
			}
			retentionCount(t, f, 0, `SELECT count(*) FROM upstream_accounts WHERE id='a100000000000001'`)
			retentionCount(t, f, 2, `SELECT count(*) FROM upstream_retired_ids`)
			return
		}
	}
	t.Fatal("automatic summary cleanup failed to converge")
}

func TestUpstreamRetentionAttribution(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.s.now = func() time.Time { return f.now }
	const account = "f0f0f0f0f0f0f0f0"
	f.now = f.now.AddDate(0, 0, -230)
	f.fund(t, "10")
	billingIntegrationFundingAccount(t, f.ctx, f.s)
	retentionRequest(t, f, "upstream-account-retention-test", f.now, false)
	f.now = f.now.AddDate(0, 0, 230)
	for _, query := range []string{
		`INSERT INTO upstream_account_users(upstream_account_id,user_id) VALUES('f0f0f0f0f0f0f0f0',$1)`,
		`INSERT INTO user_upstream_access(user_id,provider,mode) VALUES($1,'codex','selected')`,
		`INSERT INTO user_upstream_access_accounts(user_id,provider,upstream_account_id) VALUES($1,'codex','f0f0f0f0f0f0f0f0')`,
	} {
		if _, err := f.s.db.ExecContext(f.ctx, query, f.user.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.ReleaseUpstreamAccount(f.ctx, account, EgressActor{UserID: f.actor.ID}); err != nil {
		t.Fatal(err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM upstream_accounts WHERE id=$1 AND credential_removed_at IS NOT NULL`, account)
	retentionCount(t, f, 1, `SELECT count(*) FROM user_upstream_access WHERE user_id=$1 AND mode='selected'`, f.user.ID)
	retentionCount(t, f, 0, `SELECT (SELECT count(*) FROM upstream_account_users)+(SELECT count(*) FROM user_upstream_access_accounts)`)
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO upstream_account_users(upstream_account_id,user_id) VALUES($1,$2)`, account, f.user.ID); err == nil {
		t.Fatal("stale editor restored account access")
	}
	preview := func(category string, days int, deleted int64) {
		t.Helper()
		cutoff, _ := InformationCutoff(f.now, days)
		p, err := f.s.PreviewInformationCategory(f.ctx, cutoff, category)
		if err != nil || p.DeleteCounts["upstream_accounts"] != deleted || p.RetainedCounts["upstream_accounts"] != 1-deleted {
			t.Fatalf("%s preview: %+v, %v", category, p, err)
		}
	}
	preview(InformationAll, 30, 1)
	preview(InformationRuntime, 30, 0)
	drainUsageArchiveJob(t, f, InformationRuntime, 30)
	preview(InformationConsumption, 60, 0)
	drainUsageArchiveJob(t, f, InformationConsumption, 60)
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_ledger_entries WHERE upstream_account_id=$1`, account)
	retentionCount(t, f, 1, `SELECT count(*) FROM retention_account_usage_daily WHERE upstream_account_id=$1 AND charged_usd=1`, account)
	retentionCount(t, f, 1, `SELECT count(*) FROM upstream_accounts WHERE id=$1`, account)
	preview(InformationSummaries, 300, 0)
	preview(InformationSummaries, 180, 1)
	report := drainUsageArchiveJob(t, f, InformationSummaries, 180)
	if report.DeleteCounts["upstream_accounts"] != 1 || report.RetainedCounts["upstream_accounts"] != 0 {
		t.Fatalf("summary cleanup: %+v", report)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM upstream_accounts WHERE id=$1`, account)
	retentionCount(t, f, 1, `SELECT count(*) FROM upstream_retired_ids WHERE id=$1`, account)
}

func TestUpstreamRetentionImmediatePurge(t *testing.T) {
	f := newBillingPlanFixture(t)
	billingIntegrationFundingAccount(t, f.ctx, f.s)
	const account = "f0f0f0f0f0f0f0f0"
	plan := f.plan(t, BillingTierDay, 1)
	scope, err := f.s.SetPlanProviderScope(f.ctx, SetPlanProviderScopeParams{
		PlanID: plan.ID, Mode: PlanProviderScopeSelected, AccountIDs: []string{account}, ActorUserID: f.actor.ID, At: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	group, err := f.s.PutGroup(f.ctx, PutGroupParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "retirement", f.now),
		Name:               "Retirement group", LimitUSD: "10", Period: "day",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetGroupUpstreamAccounts(f.ctx, SetGroupUpstreamAccountsParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "retirement pool", f.now),
		GroupID:            group.ID, Provider: UpstreamProviderCodex, Strategy: "selected", AccountIDs: []string{account},
	}); err != nil {
		t.Fatal(err)
	}
	// Start retirement before a group editor tries to write the same
	// selection and a plan editor tries to clear its last selected account.
	// Both must wait on the account, without locking grants or the scope.
	tx, err := f.s.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(f.ctx, `SELECT version FROM egress_state WHERE singleton FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := tx.QueryRowContext(f.ctx, `UPDATE upstream_accounts SET credential_removed_at=now()
		WHERE id=$1 RETURNING pg_backend_pid()`, account).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	groupWrite := billingIntegrationWrite(t, f.actor.ID, "stale pool", f.now)
	groupDone, planDone := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := f.s.SetGroupUpstreamAccounts(f.ctx, SetGroupUpstreamAccountsParams{
			BillingWriteParams: groupWrite, GroupID: group.ID, Provider: UpstreamProviderCodex,
			Strategy: "selected", AccountIDs: []string{account},
		})
		groupDone <- err
	}()
	go func() {
		_, err := f.s.SetPlanProviderScope(f.ctx, SetPlanProviderScopeParams{
			PlanID: plan.ID, Mode: PlanProviderScopeAll, ExpectedRevision: scope.Revision, ActorUserID: f.actor.ID, At: f.now,
		})
		planDone <- err
	}()
	waitCtx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	billingSourcePreferenceWaitForLock(t, waitCtx, f.s, pid, 2)
	if err := finalizeRemovedAccountTx(f.ctx, tx, account); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-groupDone; !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale group grant: %v", err)
	}
	if err := <-planDone; !errors.Is(err, ErrConflict) {
		t.Fatalf("stale plan grant: %v", err)
	}
	if scopes, err := f.s.PlanProviderScopes(f.ctx, ""); err != nil || scopes[plan.ID].Revision != scope.Revision+1 ||
		scopes[plan.ID].Mode != PlanProviderScopeSelected || len(scopes[plan.ID].Accounts) != 0 {
		t.Fatalf("retired plan scope: %+v, %v", scopes, err)
	}
	if pool, err := f.s.GetGroupUpstreamAccounts(f.ctx, group.ID, UpstreamProviderCodex); err != nil ||
		pool.Strategy != "selected" || len(pool.AccountIDs) != 0 {
		t.Fatalf("retired group pool: %+v, %v", pool, err)
	}
	tenant := f.s.WithUpstreamOwner(f.user.ID)
	supplier := ModelSupplier{ID: "a500000000000001", BaseURL: "https://supplier.example/v1", Ciphertext: []byte("opaque"), Models: []string{"test"}}
	if err := tenant.CreateModelSupplier(f.ctx, supplier, "", EgressActor{UserID: f.user.ID}); err != nil {
		t.Fatal(err)
	}
	if err := tenant.SetModelSupplierEnabled(f.ctx, supplier.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := tenant.DeleteModelSupplier(f.ctx, supplier.ID); err != nil {
		t.Fatal(err)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM upstream_accounts`)
	retentionCount(t, f, 0, `SELECT count(*) FROM model_suppliers`)
	retentionCount(t, f, 2, `SELECT count(*) FROM upstream_retired_ids`)
}

// The last upstream trace can commit as the drained account is being retired.
// The foreign key takes a key-share lock before the terminal bill exists.
func TestUpstreamRetentionConcurrentAttribution(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "10")
	billingIntegrationFundingAccount(t, f.ctx, f.s)
	const request = "pending-attribution-retirement"
	const account = "f0f0f0f0f0f0f0f0"
	retentionRequest(t, f, request, f.now, true)
	tx, err := f.s.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var pid int
	if err := tx.QueryRowContext(f.ctx, `UPDATE usage_requests SET upstream_account_id=$2
		WHERE request_id=$1 RETURNING pg_backend_pid()`, request, account).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- f.s.ReleaseUpstreamAccount(f.ctx, account, EgressActor{UserID: f.actor.ID})
	}()
	billingSourcePreferenceWaitForLock(t, f.ctx, f.s, pid, 1)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM upstream_accounts WHERE id=$1 AND credential_removed_at IS NOT NULL`, account)
	settleRetentionRequest(t, f, request, f.now)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_ledger_entries WHERE request_id=$1 AND upstream_account_id=$2`, request, account)
}
