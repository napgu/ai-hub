//go:build integration

package store

import (
	"errors"
	"testing"
	"time"
)

func TestUsageMonthUTCSettlementAndArchival(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.s.now = func() time.Time { return f.now }
	f.fund(t, "40")
	billingIntegrationFundingAccount(t, f.ctx, f.s)
	_, other := billingPrincipalWithUser(t, f.ctx, f.s, f.user, "usage-month-other")
	// The next two month boundaries are both within the test keys' lifetimes.
	start := time.Date(f.now.Year(), f.now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	charge := func(key APIKey, id, price string, at time.Time) {
		t.Helper()
		req := billingIntegrationAdmission(f.user, key, id, at)
		req.Billing.InputUSDPerMillion = price
		if _, err := f.s.AdmitRequest(f.ctx, req); err != nil {
			t.Fatal(err)
		}
		settleRetentionRequest(t, f, id, at) // 1M input tokens, settled two seconds later
	}
	charge(f.key, "month-previous-late", "8", start.Add(-time.Second))
	charge(f.key, "month-start-charge", "1.234567890123", start)
	charge(other, "month-other-key-charge", "2", start.AddDate(0, 0, 8))
	retentionRequest(t, f, "month-not-yet-settled", start.AddDate(0, 0, 9), true)
	f.now = start.AddDate(0, 0, 10)
	f.fund(t, "4") // A wallet credit in the same month is not consumption.
	check := func() {
		t.Helper()
		for _, key := range []APIKey{f.key, other} {
			got, err := f.s.UsageMonth(f.ctx, f.user.ID, key.ID)
			if err != nil || got.AsOf != f.now || got.PeriodStart != start || got.PeriodEnd != end ||
				got.ChargedUSD != "3.234567890123" {
				t.Fatalf("monthly account amount: %+v, err=%v", got, err)
			}
		}
	}
	check()
	drainUsageArchiveJob(t, f, InformationRuntime, 5)
	if report := drainUsageArchiveJob(t, f, InformationConsumption, 5); report.DeleteCounts["billing_ledger_entries"] != 2 {
		t.Fatalf("expected two archived charges: %+v", report)
	}
	check()
	// Removing only days before this month must preserve the result.
	drainUsageArchiveJob(t, f, InformationSummaries, 10)
	check()
	drainUsageArchiveJob(t, f, InformationSummaries, 6)
	if got, err := f.s.UsageMonth(f.ctx, f.user.ID, f.key.ID); !errors.Is(err, ErrUsageHistoryIncomplete) || got != (UsageMonth{}) {
		t.Fatalf("partial month must not look like a complete total: %+v, err=%v", got, err)
	}
	// At 00:00 UTC it is still the previous month in this location.
	f.now = end.In(time.FixedZone("west", -8*3600))
	got, err := f.s.UsageMonth(f.ctx, f.user.ID, f.key.ID)
	if err != nil || got.PeriodStart != end || got.AsOf != end || got.ChargedUSD != "0.000000000000" {
		t.Fatalf("UTC rollover: %+v, err=%v", got, err)
	}
}

func TestUsageMonthAccessAndPartialCleanup(t *testing.T) {
	f := newBillingPlanFixture(t)
	start := time.Date(f.now.Year(), f.now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	cutoff := start.AddDate(0, 0, 2)
	f.now = start.AddDate(0, 0, 8)
	f.s.now = func() time.Time { return f.now }
	check := func(userID string, want error) {
		t.Helper()
		got, err := f.s.UsageMonth(f.ctx, userID, f.key.ID)
		if !errors.Is(err, want) || (want != nil && got != (UsageMonth{})) {
			t.Fatalf("monthly access: %+v, err=%v, want %v", got, err, want)
		}
	}
	check(f.actor.ID, ErrUsageKeyInactive)
	jobID := billingIntegrationWrite(t, f.actor.ID, "monthly summary cleanup", f.now).OperationID
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO information_cleanup_jobs
		(id,category,retention_days,cutoff,status) VALUES ($1,'all',6,$2,'pending')`, jobID, cutoff); err != nil {
		t.Fatal(err)
	}
	check(f.user.ID, nil)
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE information_cleanup_jobs SET status='paused',
		batch_count=1,report='{"delete_counts":{"archived_usage":1}}' WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	check(f.user.ID, ErrUsageHistoryIncomplete)
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE api_keys SET allow_account_usage=false WHERE id=$1`, f.key.ID); err != nil {
		t.Fatal(err)
	}
	check(f.user.ID, ErrAccountUsageDisabled)
	// The account did not exist in the deleted part of the month.
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE users SET created_at=$2 WHERE id=$1`, f.user.ID, cutoff.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE api_keys SET allow_account_usage=true WHERE id=$1`, f.key.ID); err != nil {
		t.Fatal(err)
	}
	check(f.user.ID, nil)
}
