//go:build integration

package store

import (
	"reflect"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
)

// A one-request batch exercises merging multiple contributions into the same
// daily bucket and deleting multiple kinds of summaries on separate commits.
func drainUsageArchiveJob(t *testing.T, f *billingPlanFixture, category string, days int) InformationCleanupReport {
	t.Helper()
	cutoff, err := InformationCutoff(f.now, days)
	if err != nil {
		t.Fatal(err)
	}
	id := billingIntegrationWrite(t, f.actor.ID, "retention test", f.now).OperationID
	job, err := f.s.CreateInformationCleanupJob(f.ctx, InformationCleanupParams{
		OperationID: id, ActorUserID: f.actor.ID, Category: category, RetentionDays: days, Cutoff: cutoff,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		result, err := f.s.RunInformationCleanupBatch(f.ctx, 1)
		if err != nil || result == nil || result.ID != job.ID {
			t.Fatalf("run %s: %+v, %v", category, result, err)
		}
		if result.Status == "completed" {
			return result.Report
		}
	}
	t.Fatalf("%s failed to converge", category)
	return InformationCleanupReport{}
}

func TestRetentionSellerUsagePostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.s.now = func() time.Time { return f.now }
	f.now = f.now.Truncate(24 * time.Hour).Add(12 * time.Hour)
	f.fund(t, "4")
	seller, plan := memberPeriodTestPlan(t, f, "2", 2)
	buy := f.purchase(t, plan.BillingPlan, 0, 1)
	buy.Quantity = 2
	if _, err := f.s.PurchaseBillingPlan(f.ctx, buy); err != nil {
		t.Fatal(err)
	}
	// The first request exhausts the first copy with one dollar uncovered.
	// Both subsequent requests debit the second subscription.
	for i, tokens := range []int64{6_000_000, 1_000_000, 1_000_000} {
		at := f.now.Add(time.Duration(i+1) * time.Minute)
		id := []string{"archive-seller-first-request", "archive-seller-next-request", "archive-seller-last-request"}[i]
		if _, err := f.s.AdmitRequest(f.ctx, billingIntegrationAdmission(f.user, f.key, id, at)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.CompleteUsageRequest(f.ctx, CompleteUsageRequestParams{
			RequestID: id, State: "completed", HTTPStatus: 200, CompletedAt: at.Add(time.Second),
			InputTokens: tokens, OutputTokens: 42, UpstreamAccountID: "8e61b5ac7203bcde",
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.s.SettleRequest(f.ctx, id, at.Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	f.now = f.now.AddDate(0, 0, 100)
	before, err := f.s.SellerSubscriptions(f.ctx, seller.ID)
	if err != nil || len(before.Subscriptions) != 2 || !before.Subscriptions[0].DataComplete {
		t.Fatalf("sold subscriptions: %+v, %v", before, err)
	}
	usage, err := f.s.SellerPlanUsage(f.ctx, seller.ID, plan.ID)
	if err != nil || !usage.DataComplete || usage.ConsumedUSD != "7.000000000000" ||
		len(usage.Accounts) != 1 || usage.Accounts[0].Requests != 3 || usage.Accounts[0].InputTokens != 8_000_000 {
		t.Fatalf("plan usage: %+v, %v", usage, err)
	}
	drainUsageArchiveJob(t, f, InformationRuntime, 30)
	removed := drainUsageArchiveJob(t, f, InformationConsumption, 60)
	if removed.DeleteCounts["billing_charge_allocations"] != 3 || removed.DeleteCounts["billing_ledger_entries"] != 3 {
		t.Fatalf("consumption report: %+v", removed)
	}
	if after, err := f.s.SellerSubscriptions(f.ctx, seller.ID); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("sold subscriptions changed: before %+v, after %+v, %v", before, after, err)
	}
	if after, err := f.s.SellerPlanUsage(f.ctx, seller.ID, plan.ID); err != nil || !reflect.DeepEqual(usage, after) {
		t.Fatalf("plan totals changed: before %+v, after %+v, %v", usage, after, err)
	}
	var count, bytes int64
	var oldest time.Time
	if err := f.s.db.QueryRowContext(f.ctx, informationArchivedStorage).Scan(&count, &bytes, &oldest); err != nil || count != 4 || bytes <= 0 || oldest.IsZero() {
		t.Fatalf("archive size=%d bytes=%d oldest=%s, %v", count, bytes, oldest, err)
	}
	f.now = f.now.AddDate(0, 0, 81)
	cutoff, _ := InformationCutoff(f.now, 180)
	preview, err := f.s.PreviewInformationCategory(f.ctx, cutoff, InformationSummaries)
	if err != nil || preview.DeleteCounts["archived_usage"] != count {
		t.Fatalf("summary preview: %+v, %v", preview, err)
	}
	if report := drainUsageArchiveJob(t, f, InformationSummaries, 180); report.DeleteCounts["archived_usage"] != count {
		t.Fatalf("summaries: %+v", report)
	}
	if after, err := f.s.SellerPlanUsage(f.ctx, seller.ID, plan.ID); err != nil || after.DataComplete || len(after.Accounts) != 0 {
		t.Fatalf("expired plan: %+v, %v", after, err)
	}
	if after, err := f.s.SellerSubscriptions(f.ctx, seller.ID); err != nil || len(after.Subscriptions) != 2 ||
		after.Subscriptions[0].DataComplete || after.Subscriptions[0].Requests != 0 {
		t.Fatalf("expired subscriptions: %+v, %v", after, err)
	}
}

func TestRetentionGroupAndGlobalUsagePostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.s.now = func() time.Time { return f.now }
	const model = "billing-priced-model"
	// Use an intraday group boundary to ensure the archive counts the
	// same-day member's earlier cash request only in the global totals.
	f.now = f.now.Truncate(24 * time.Hour).Add(8 * time.Hour)
	f.fund(t, "10")
	account := upstreamIntegrationAccountID("archived-account")
	if err := f.s.SyncUpstreamAccounts(f.ctx, []UpstreamAccountSnapshot{{ID: account, MaskedEmail: "a***@archive.example", Status: UpstreamAccountStatusAvailable}}, f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetModelMultiplier(f.ctx, SetModelMultiplierParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "archived multiplier", f.now), Model: model, Multiplier: "2",
	}); err != nil {
		t.Fatal(err)
	}
	pricing := modelPriceAcceptanceCatalog(model, config.PricingSchemaV2, "1")
	charge := func(id string) {
		t.Helper()
		request := modelPriceAcceptanceAdmission(t, f.user, f.key, model, id, pricing, f.now)
		settleOriginalCostRequest(t, f, request, CompleteUsageRequestParams{
			State: "completed", HTTPStatus: 200, ActualServiceTier: "standard", InputTokens: 1_000, UpstreamAccountID: account,
		}, "0.001")
	}
	charge("archive-before-member")
	f.now = f.now.Add(time.Hour)
	group, err := f.s.PutGroup(f.ctx, PutGroupParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "archive group", f.now),
		Name:               "Archive group", LimitUSD: "10", Period: "custom", CustomDays: 220, StartsAt: &f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetGroupMembers(f.ctx, SetGroupMembersParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "archive group", f.now),
		GroupID:            group.ID, Action: "add", UserIDs: []string{f.user.ID},
	}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	charge("archive-member-old-one")
	f.now = f.now.Add(time.Minute)
	charge("archive-member-old-two")
	f.now = f.now.AddDate(0, 0, 100)
	charge("archive-member-recent")
	f.now = f.now.Add(time.Minute)
	drainUsageArchiveJob(t, f, InformationRuntime, 30)
	drainUsageArchiveJob(t, f, InformationConsumption, 60)
	check := func(complete bool, groupAmount, original, charged string, count int64) {
		t.Helper()
		b, err := f.s.GroupUsageBreakdown(f.ctx, group.ID, group.PeriodID)
		if err != nil || b.DataComplete != complete || b.UsedUSD != "0.006000000000" || len(b.Accounts) != 1 ||
			!equalAllocationDecimal(b.Accounts[0].GroupChargedUSD, groupAmount) {
			t.Fatalf("group report: %+v, %v", b, err)
		}
		stats, err := f.s.GroupAccountStats(f.ctx, group.ID, []string{group.PeriodID})
		if err != nil || len(stats) != 1 || stats[0].DataComplete != complete ||
			!equalAllocationDecimal(stats[0].ActualCostUSD, groupAmount) || !equalAllocationDecimal(stats[0].GroupChargedUSD, groupAmount) {
			t.Fatalf("group accounts: %+v, %v", stats, err)
		}
		periods, err := f.s.ListGroupUsagePeriods(f.ctx, group.ID, 1)
		if err != nil || len(periods) != 1 || periods[0].DataComplete != complete || !equalAllocationDecimal(periods[0].GroupChargedUSD, groupAmount) {
			t.Fatalf("group periods: %+v, %v", periods, err)
		}
		rows, err := f.s.GlobalUsage(f.ctx, time.Time{}, f.now, model, true, f.now.AddDate(0, -1, 0))
		if err != nil {
			t.Fatal(err)
		}
		user := findGlobalUsageIntegrationRow(t, rows, f.user.ID)
		if !equalAllocationDecimal(user.OriginalCostUSD, original) || !equalAllocationDecimal(user.ChargedUSD, charged) || user.LedgerTokens != count*1_000 {
			t.Fatalf("global totals: %+v", user)
		}
		prices, err := f.s.GlobalPricingBreakdown(f.ctx, time.Time{}, f.now, model, true)
		if err != nil || len(prices) != 2 {
			t.Fatalf("price dimensions: %+v, %v", prices, err)
		}
		for _, v := range prices {
			if v.RequestCount != count || !equalAllocationDecimal(v.OriginalCostUSD, original) || !equalAllocationDecimal(v.ChargedUSD, charged) {
				t.Fatalf("price totals: %+v", v)
			}
		}
		accounts, err := f.s.SummarizeUpstreamAccounts(f.ctx, UpstreamAccountSummaryFilter{All: true, LiveFrom: f.now.AddDate(0, -1, 0), Until: f.now})
		if err != nil || len(accounts) != 1 || !equalAllocationDecimal(accounts[0].EquivalentCostUSD, original) {
			t.Fatalf("upstream totals: %+v, %v", accounts, err)
		}
	}
	check(true, "0.006", "0.004", "0.008", 4)
	f.now = f.now.AddDate(0, 0, 81)
	drainUsageArchiveJob(t, f, InformationSummaries, 180)
	check(false, "0.002", "0.001", "0.002", 1)
	f.now = f.now.AddDate(0, 0, 100)
	drainUsageArchiveJob(t, f, InformationConsumption, 60)
	drainUsageArchiveJob(t, f, InformationSummaries, 180)
	if stats, complete, err := f.s.GroupAccountStatsWithCompleteness(f.ctx, group.ID, []string{group.PeriodID}); err != nil || complete || len(stats) != 0 {
		t.Fatalf("expired group report: %+v, complete=%v, %v", stats, complete, err)
	}
}
