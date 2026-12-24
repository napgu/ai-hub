//go:build integration

package store

import (
	"context"
	"testing"
	"time"
)

func TestBillingLedgerFoldsBeforePagination(t *testing.T) {
	ctx := context.Background()
	s := informationIntegrationStore(t, ctx)
	member := globalUsageIntegrationUser(t, ctx, s, "ledger-member", UserRoleMember)
	other := globalUsageIntegrationUser(t, ctx, s, "ledger-other", UserRoleMember)
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	list := func(fold bool, limit, offset int) BillingState {
		t.Helper()
		page, err := s.GetBillingStateWithLedger(ctx, member.ID, limit, offset, fold)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	operation := func(userID, kind string, when time.Time) {
		t.Helper()
		_, err := s.db.ExecContext(ctx, `INSERT INTO billing_ledger_entries
			(user_id, entry_type, amount_usd, reason, created_at) VALUES ($1, $2, 5, 'test operation', $3)`, userID, kind, when)
		if err != nil {
			t.Fatal(err)
		}
	}
	charges := func(prefix string, n int, when time.Time) {
		t.Helper()
		_, err := s.db.ExecContext(ctx, `INSERT INTO billing_ledger_entries
			(user_id, entry_type, request_id, created_at, amount_usd, actual_cost_usd, charged_usd,
			 personal_charged_usd, group_charged_usd, cash_delta_usd, uncovered_usd)
			SELECT $1, 'usage_charge', 'billing-request-' || $2 || i::text, $3, 3.250000000001, 3.250000000001, 3.000000000001,
			 2.500000000001, 0.5, -1.000000000001, 0.25 FROM generate_series(1, $4::int) AS i`,
			member.ID, prefix, when, n)
		if err != nil {
			t.Fatal(err)
		}
	}
	if page := list(true, 2, 0); len(page.Ledger) != 0 || page.LedgerTotal != 0 {
		t.Fatalf("empty ledger: %+v", page)
	}
	charges("old-", 1, at.Add(-time.Hour))
	if page := list(true, 1, 0); len(page.Ledger) != 1 || page.LedgerTotal != 1 || page.Ledger[0].Summary.Requests != 1 {
		t.Fatalf("requests only: %+v", page)
	}
	operation(member.ID, "recharge", at.Add(-time.Minute))
	charges("a-", 30, at.Add(-30*time.Second))
	operation(other.ID, "adjustment", at)
	charges("b-", 30, at)
	operation(member.ID, "plan_refund", at)
	operation(member.ID, "adjustment", at)
	// A self-use charge has a recorded cost, with no money paid or uncovered.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO billing_ledger_entries
		(user_id, entry_type, request_id, created_at, amount_usd, actual_cost_usd, charged_usd,
		 personal_charged_usd, group_charged_usd, uncovered_usd)
		VALUES ($1,'usage_charge','billing-self-use-request',$2,10,10,0,0,0,0)`, member.ID, at); err != nil {
		t.Fatal(err)
	}
	first, middle, last := list(true, 2, 0), list(true, 2, 2), list(true, 2, 4)
	if len(first.Ledger) != 2 || len(middle.Ledger) != 2 || len(last.Ledger) != 2 ||
		first.LedgerTotal != 6 || middle.LedgerTotal != 6 || last.LedgerTotal != 6 {
		t.Fatalf("unexpected folded pages: %+v %+v %+v", first, middle, last)
	}
	if first.Ledger[0].Summary == nil || first.Ledger[0].Summary.ChargedUSD != "0.000000000000" ||
		first.Ledger[0].Summary.UncoveredUSD != "0.000000000000" || first.Ledger[1].EntryType != "adjustment" ||
		middle.Ledger[0].EntryType != "plan_refund" || last.Ledger[0].EntryType != "recharge" ||
		last.Ledger[0].Reason != "test operation" || last.Ledger[1].Summary.Requests != 1 {
		t.Fatal("folded rows lost the order, non-request details or self-use amounts")
	}
	row := middle.Ledger[1]
	sum := row.Summary
	if row.BillingLedgerEntry != nil || sum == nil || sum.Requests != 60 ||
		sum.ChargedUSD != "180.000000000060" || sum.SubscriptionUSD != "90.000000000000" ||
		sum.CashUSD != "60.000000000060" || sum.GroupUSD != "30.000000000000" || sum.UncoveredUSD != "15.000000000000" ||
		!sum.FirstAt.Equal(at.Add(-30*time.Second)) || !sum.LastAt.Equal(at) {
		t.Fatalf("mixed funding summary: %+v", sum)
	}
	if beyond := list(true, 2, 10); beyond.LedgerTotal != 6 || len(beyond.Ledger) != 0 {
		t.Fatalf("page past end: %+v", beyond)
	}
	raw := list(false, 100, 0)
	if raw.LedgerTotal != 65 || len(raw.Ledger) != 65 || !raw.Ledger[0].SelfUse || raw.Ledger[3].Summary != nil ||
		*raw.Ledger[3].RequestID != "billing-request-b-30" || *raw.Ledger[64].RequestID != "billing-request-old-1" {
		t.Fatalf("unexpected raw ledger: %d entries", len(raw.Ledger))
	}
	for _, funding := range []*UsageFunding{raw.Ledger[0].Funding, first.Ledger[0].Summary.Funding} {
		if funding == nil || funding.SelfUseUSD != "10.000000000000" || funding.WalletGuga != "0.000000000000" {
			t.Fatalf("self-use split: %+v", funding)
		}
	}
	if sum.Funding == nil || sum.Funding.GroupUSD != sum.GroupUSD || sum.Funding.WalletUSD != sum.CashUSD ||
		sum.Funding.WalletGuga != sum.CashUSD || sum.Funding.SubscriptionUSD != sum.SubscriptionUSD ||
		sum.Funding.UncoveredUSD != sum.UncoveredUSD || sum.Funding.SelfUseUSD != "0.000000000000" {
		t.Fatalf("folded split: %+v", sum.Funding)
	}
	item := raw.Ledger[3]
	if item.OriginalCostUSD == nil || *item.OriginalCostUSD != "3.250000000001" || raw.Ledger[1].OriginalCostUSD != nil {
		t.Fatalf("unexpected historical price on a charge or adjustment: %+v, %+v", item.OriginalCostUSD, raw.Ledger[1].OriginalCostUSD)
	}
	if item.Funding == nil || item.Funding.GroupUSD != "0.500000000000" ||
		item.Funding.SubscriptionUSD != "1.500000000000" || item.Funding.WalletGuga != "1.000000000001" ||
		item.Funding.UncoveredUSD != "0.250000000000" || item.CashDeltaGuga != "-1.000000000001" {
		t.Fatalf("historical split: %+v", item.Funding)
	}
}

func TestUsageFundingPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "50")
	settle := func(requestID string, tokens int64, offset time.Duration) {
		t.Helper()
		at := f.now.Add(offset)
		billingIntegrationReserveAndComplete(t, f.ctx, f.s, f.user, f.key, requestID, at, tokens, "1", "billing-priced-model")
		if _, err := f.s.SettleBilling(f.ctx, requestID, at.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	settle("funding-wallet-only", 5_000_000, 0)
	if _, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, f.plan(t, BillingTierDay, 1), 0, 1)); err != nil {
		t.Fatal(err)
	}
	settle("funding-plan-only", 8_000_000, 2*time.Second)
	settle("funding-plan-wallet", 5_000_000, 4*time.Second)

	want := map[string]struct{ charged, subscription, wallet string }{
		"funding-wallet-only": {"5.000000000000", "0.000000000000", "5.000000000000"},
		"funding-plan-only":   {"8.000000000000", "8.000000000000", "0.000000000000"},
		"funding-plan-wallet": {"5.000000000000", "2.000000000000", "3.000000000000"},
	}
	filter := UsageFilter{UserID: f.user.ID}
	rows, err := f.s.ListUsageRequests(f.ctx, filter)
	if err != nil || len(rows) != len(want) {
		t.Fatalf("usage rows = %d, %v", len(rows), err)
	}
	for _, row := range rows {
		w := want[row.RequestID]
		if row.ChargedUSD == nil || *row.ChargedUSD != w.charged || row.Funding == nil ||
			row.Funding.SubscriptionUSD != w.subscription || row.Funding.WalletGuga != w.wallet || row.Funding.WalletUSD != w.wallet {
			t.Fatalf("funding for %s: %+v", row.RequestID, row.Funding)
		}
	}
	filter.Limit = 1
	summary, err := f.s.SummarizeUsageRequests(f.ctx, filter)
	if err != nil || summary.ChargedUSD != "18.000000000000" || summary.Funding == nil ||
		summary.Funding.SubscriptionUSD != "10.000000000000" || summary.Funding.WalletGuga != "8.000000000000" ||
		summary.Funding.WalletUSD != "8.000000000000" {
		t.Fatalf("funding across pages: %+v, %v", summary.Funding, err)
	}
	// Buying the plan costs 2 Guga in addition to the 8 Guga paid per request.
	state, err := f.s.GetBillingStateWithLedger(f.ctx, f.user.ID, 10, 0, false)
	if err != nil || state.BalanceUSD != "40.000000000000" || len(state.Ledger) == 0 {
		t.Fatalf("balance = %s, %v", state.BalanceUSD, err)
	}
	row := state.Ledger[0]
	if row.OriginalCostUSD == nil || *row.OriginalCostUSD != "5.000000000000" || row.CashDeltaGuga != "-3.000000000000" ||
		row.CashDeltaGuga != row.CashDeltaUSD || row.Funding == nil || *row.Funding != *rows[0].Funding {
		t.Fatalf("wallet debit for mixed charge: %+v", row.BillingLedgerEntry)
	}
}

func TestUsageFundingMissingOrMismatchedLedgerPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	billingIntegrationComplete(t, f.ctx, f.s, f.user, f.key, "wrong-user-ledger", f.now, 100, "billing-priced-model")
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO billing_ledger_entries
		(user_id, entry_type, request_id, amount_usd, actual_cost_usd, charged_usd,
		 personal_charged_usd, group_charged_usd, cash_delta_usd, uncovered_usd, original_cost_usd)
		VALUES ($1, 'usage_charge', 'wrong-user-ledger', 7, 7, 7, 7, 0, -7, 0, 7)`, f.actor.ID); err != nil {
		t.Fatal(err)
	}
	filter := UsageFilter{UserID: f.user.ID}
	rows, err := f.s.ListUsageRequests(f.ctx, filter)
	if err != nil || len(rows) != 1 || rows[0].Funding != nil || rows[0].OriginalCostUSD != nil || rows[0].ChargedUSD != nil {
		t.Fatalf("mismatched usage rows: %+v, %v", rows, err)
	}
	summary, err := f.s.SummarizeUsageRequests(f.ctx, filter)
	if err != nil || summary.Funding != nil || summary.OriginalCostUSD != "0" || summary.ChargedUSD != "0" {
		t.Fatalf("mismatched summary: %+v, %v", summary, err)
	}
	models, err := f.s.SummarizeUsageByModel(f.ctx, filter)
	if err != nil || models.TotalOriginalCostUSD != "0.000000000000" || models.TotalChargedUSD != "0.000000000000" {
		t.Fatalf("mismatched model summary: %+v, %v", models, err)
	}
}
