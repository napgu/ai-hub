//go:build integration

package store

import (
	"fmt"
	"testing"
	"time"
)

func retentionCount(t *testing.T, f *billingPlanFixture, want int64, query string, args ...any) {
	t.Helper()
	var got int64
	if err := f.s.db.QueryRowContext(f.ctx, query, args...).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d, want %d, err %v", query, got, want, err)
	}
}

func retentionRequest(t *testing.T, f *billingPlanFixture, id string, at time.Time, pending bool) {
	t.Helper()
	if _, err := f.s.AdmitRequest(f.ctx, billingIntegrationAdmission(f.user, f.key, id, at)); err != nil {
		t.Fatal(err)
	}
	if pending {
		return
	}
	settleRetentionRequest(t, f, id, at)
}

func settleRetentionRequest(t *testing.T, f *billingPlanFixture, id string, at time.Time) {
	t.Helper()
	if _, err := f.s.CompleteUsageRequest(f.ctx, CompleteUsageRequestParams{
		RequestID: id, State: "completed", HTTPStatus: 200, CompletedAt: at.Add(time.Second),
		ActualModel: "billing-priced-model", InputTokens: 1_000_000, UpstreamAccountID: "f0f0f0f0f0f0f0f0",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SettleRequest(f.ctx, id, at.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionCategoriesPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.s.now = func() time.Time { return f.now }
	today := f.now.Truncate(24 * time.Hour)
	f.now = today.AddDate(0, 0, -200)
	f.fund(t, "100")
	billingIntegrationFundingAccount(t, f.ctx, f.s)
	for _, days := range []int{181, 180, 61, 60, 31, 30, 1} {
		f.now = today.AddDate(0, 0, -days)
		retentionRequest(t, f, fmt.Sprintf("retention-test-%03d", days), f.now, false)
	}
	f.now = today
	settings, err := f.s.GetInformationSettings(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	storage, err := f.s.InformationStorageOverview(f.ctx, settings, true)
	if err != nil || len(storage) != 4 {
		t.Fatalf("storage: %+v %v", storage, err)
	}
	for _, item := range storage {
		if item.EstimatedDeleteCount == nil || item.Bytes <= 0 || *item.EstimatedDeleteCount > item.RowCount {
			t.Fatalf("invalid storage: %+v", item)
		}
		if (item.Category == InformationRuntime || item.Category == InformationConsumption) && (*item.EstimatedDeleteCount == 0 || item.OldestAt == nil) {
			t.Fatalf("missing estimate: %+v", item)
		}
	}
	runtime := drainUsageArchiveJob(t, f, InformationRuntime, 30)
	if runtime.DeleteCounts["usage_requests"] != 5 || runtime.DeleteCounts["billing_reservations"] != 0 {
		t.Fatalf("runtime %+v", runtime)
	}
	retentionCount(t, f, 2, "SELECT count(*) FROM usage_requests")
	retentionCount(t, f, 7, "SELECT count(*) FROM billing_ledger_entries WHERE entry_type='usage_charge'")
	retentionCount(t, f, 7, "SELECT count(*) FROM billing_charge_allocations")
	rows, err := f.s.GlobalUsage(f.ctx, today.AddDate(0, 0, -181), today, "", false, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	assertGlobalUsageIntegrationTotals(t, rows, 7, 7_000_000, 0)
	charges := drainUsageArchiveJob(t, f, InformationConsumption, 60)
	if charges.DeleteCounts["billing_reservations"] != 3 || charges.DeleteCounts["billing_ledger_entries"] != 3 {
		t.Fatalf("charges %+v", charges)
	}
	retentionCount(t, f, 4, "SELECT count(*) FROM billing_charge_allocations")
	retentionCount(t, f, 3, "SELECT sum(request_count) FROM retention_account_usage_daily")
	drainUsageArchiveJob(t, f, InformationSummaries, 180)
	retentionCount(t, f, 2, "SELECT sum(request_count) FROM retention_account_usage_daily")
	retentionCount(t, f, 1, "SELECT sum(request_count) FROM usage_daily WHERE usage_day <= $1::date", today.AddDate(0, 0, -180))
	retentionCount(t, f, 1, "SELECT sum(request_count) FROM usage_monthly WHERE usage_month<= $1::date", today.AddDate(0, 0, -180))
	finance := drainUsageArchiveJob(t, f, InformationFinance, 180)
	retired, daily, err := f.s.InformationUsageBoundaries(f.ctx)
	if err != nil || retired == nil || daily == nil || !retired.Equal(today.AddDate(0, 0, -180)) || !daily.Equal(today.AddDate(0, 0, -30)) {
		t.Fatalf("report boundaries: retired=%v daily=%v err=%v", retired, daily, err)
	}
	if finance.RetainedReasons["available_cash"] != 1 {
		t.Fatalf("finance %+v", finance)
	}
	retentionCount(t, f, 1, "SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=93", f.user.ID)
}

func TestRetentionPeriodLayersPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	now := f.now
	f.s.now = func() time.Time { return f.now }
	f.now = now.AddDate(0, 0, -200)
	f.fund(t, "20")
	_, plan := memberPeriodTestPlan(t, f, "10", 1)
	if _, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan.BillingPlan, 0, 1)); err != nil {
		t.Fatal(err)
	}
	billingIntegrationFundingAccount(t, f.ctx, f.s)
	// Each request had a restricted subscription as an option but used
	// platform cash. Only the layer still refers to the expired period.
	const pending = "retention-period-z"
	for _, id := range []string{"retention-period-a", "retention-period-b", pending} {
		retentionRequest(t, f, id, f.now, id == pending)
	}
	const released = "retention-period-released"
	retentionRequest(t, f, released, f.now, true)
	if err := f.s.ReleaseRequest(f.ctx, released, f.now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	f.now = now
	if _, err := f.s.ExpireBillingSubscriptions(f.ctx, now, 10); err != nil {
		t.Fatal(err)
	}
	// A concurrent transaction on an unrelated account must not delay
	// either pruning of terminal requests or cleanup of expired financing.
	untouched := globalUsageIntegrationUser(t, f.ctx, f.s, "retention-unrelated", UserRoleMember)
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO billing_accounts(user_id) VALUES($1) ON CONFLICT DO NOTHING`, untouched.ID); err != nil {
		t.Fatal(err)
	}
	tx, err := f.s.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var locked string
	if err := tx.QueryRowContext(f.ctx, `SELECT user_id FROM billing_accounts WHERE user_id=$1 FOR UPDATE`, untouched.ID).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	report := drainUsageArchiveJob(t, f, InformationRuntime, 30)
	if report.DeleteCounts["billing_reservations"] != 1 {
		t.Fatalf("released reservation: %+v", report)
	}
	retentionCount(t, f, 3, "SELECT count(*) FROM billing_reservation_layers WHERE subscription_period_id IS NOT NULL")
	drainUsageArchiveJob(t, f, InformationConsumption, 60)
	drainUsageArchiveJob(t, f, InformationFinance, 180)
	retentionCount(t, f, 1, "SELECT count(*) FROM billing_subscription_periods")
	retentionCount(t, f, 1, "SELECT count(*) FROM billing_reservations WHERE state='reserved'")
	settleRetentionRequest(t, f, pending, now)
	drainUsageArchiveJob(t, f, InformationConsumption, 60)
	drainUsageArchiveJob(t, f, InformationFinance, 180)
	retentionCount(t, f, 0, "SELECT count(*) FROM billing_subscription_periods")
}

func TestRetentionBulkPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	const n = 5001
	at := f.now.AddDate(0, 0, -40)
	insertGlobalUsageSeries(t, f.ctx, f.s, f.user, f.key, "billing-priced-model", "retention-bulk", at, n, 1, 0, 1, 0)
	cutoff, err := InformationCutoff(f.now, 30)
	if err != nil {
		t.Fatal(err)
	}
	id := billingIntegrationWrite(t, f.actor.ID, "cleanup bulk", f.now).OperationID
	if _, err := f.s.CreateInformationCleanupJob(f.ctx, InformationCleanupParams{Category: InformationRuntime, RetentionDays: 30, Cutoff: cutoff, ActorUserID: f.actor.ID, OperationID: id}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for i := 1; i <= 12; i++ {
		job, err := f.s.RunInformationCleanupBatch(f.ctx, 500)
		if err != nil || job == nil || job.BatchCount != i || job.Report.DeleteCounts["usage_requests"] != min(int64(i*500), n) {
			t.Fatalf("batch %d: %+v %v", i, job, err)
		}
		if (job.Status == "completed") != (i == 12) {
			t.Fatalf("batch %d: %s", i, job.Status)
		}
	}
	t.Logf("removed %d details in %v", n, time.Since(start))
	retentionCount(t, f, n, "SELECT sum(request_count) FROM usage_daily")
	retentionCount(t, f, n, "SELECT sum(request_count) FROM usage_monthly")
	// Even with raw detail retained for a longer time, extending a summary
	// policy must not repopulate a previously retired month.
	at = f.now.AddDate(0, 0, -180)
	insertGlobalUsageSeries(t, f.ctx, f.s, f.user, f.key, "billing-priced-model", "older-history", at, 1, 1, 0, 1, 0)
	drainUsageArchiveJob(t, f, InformationSummaries, 30)
	drainUsageArchiveJob(t, f, InformationSummaries, 180)
	retentionCount(t, f, 0, "SELECT count(*) FROM usage_monthly WHERE usage_month <= $1::date", at)
}
