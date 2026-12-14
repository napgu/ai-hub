//go:build integration

package store

import (
	"errors"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
)

func searchTestAdmission(f *billingPlanFixture, id string) AdmitRequestParams {
	p := billingIntegrationAdmission(f.user, f.device, f.key, id, f.now)
	p.Usage.Endpoint = "alpha.search"
	p.Usage.PricingRuleVersion = config.PricingSchemaV2
	p.RequireModelAccess = true
	p.Billing = &BillingReservationParams{
		RequestID: id, UserID: f.user.ID, APIKeyID: f.key.ID, Model: p.Usage.Model,
		PricingModel: p.Usage.Model, PricingRuleVersion: config.PricingSchemaV2,
		BillingMode: BillingModeAlphaSearch,
	}
	return p
}

func TestAlphaSearchBillingPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	const price = "0.012345678901"
	setPrice := func(value string, revision int64) {
		t.Helper()
		if _, err := s.SetAlphaSearchPrice(ctx, AlphaSearchPriceWriteParams{
			BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "adjust search price", f.now),
			USDPerRequest:      value, Revision: revision,
		}); err != nil {
			t.Fatal(err)
		}
	}
	admit := func(id string) {
		t.Helper()
		a, err := s.AdmitRequest(ctx, searchTestAdmission(f, id))
		if err != nil || a.Billing == nil || len(a.Billing.AllocationGroups) == 0 || a.Billing.PricingMultiplier != "1.000000000000" {
			t.Fatalf("admit %s = %+v, %v", id, a.Billing, err)
		}
	}
	admit("alpha-search-free")
	setPrice(price, 1)
	var insufficient *InsufficientFundsError
	if _, err := s.AdmitRequest(ctx, searchTestAdmission(f, "alpha-search-unfunded")); !errors.As(err, &insufficient) {
		t.Fatalf("paid search without funds = %v", err)
	}
	f.fund(t, "1")
	if _, err := s.SetModelMultiplier(ctx, SetModelMultiplierParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "unrelated token multiplier", f.now),
		Model:              "billing-priced-model", Multiplier: "3",
	}); err != nil {
		t.Fatal(err)
	}
	admit("alpha-search-released")
	if err := s.ReleaseRequest(ctx, "alpha-search-released", f.now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	billingIntegrationAssertReservationStates(t, ctx, s, "alpha-search-released", "released", "released")
	const zero = "0.000000000000"
	for _, tc := range []struct {
		id, state        string
		status           int
		snapshot, charge string
	}{
		{"alpha-search-failed", "failed", 502, price, zero},
		{"alpha-search-cancelled", "cancelled", 499, price, zero},
		{"alpha-search-unattributed", "completed", 200, price, zero},
		{"alpha-search-free", "completed", 200, "0", zero},
		{"alpha-search-paid", "completed", 200, price, price},
	} {
		if tc.id != "alpha-search-free" {
			admit(tc.id)
		}
		accountID := upstreamIntegrationAccountID("search-account")
		if tc.id == "alpha-search-unattributed" {
			accountID = ""
		}
		if _, err := s.CompleteUsageRequest(ctx, CompleteUsageRequestParams{
			RequestID: tc.id, State: tc.state, HTTPStatus: tc.status,
			CompletedAt: f.now.Add(time.Second), UpstreamAccountID: accountID,
		}); err != nil {
			t.Fatal(err)
		}
		if tc.id == "alpha-search-paid" {
			setPrice("0", 2)
			// Simulate recovery after completion committed but before settlement.
			if n, err := s.RetryUnsettledBilling(ctx, 10); n != 1 || err != nil {
				t.Fatalf("retry settled %d, %v", n, err)
			}
		}
		for range 2 {
			if err := s.SettleRequest(ctx, tc.id, f.now.Add(2*time.Second)); err != nil {
				t.Fatalf("settle %s: %v", tc.id, err)
			}
		}
		billingIntegrationAssertReservationStates(t, ctx, s, tc.id, "settled", "settled")
		var entries int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM billing_ledger_entries l
			JOIN billing_reservations b USING(request_id) JOIN quota_reservations q USING(request_id)
			WHERE request_id=$1 AND entry_type='usage_charge' AND b.billing_mode='alpha_search'
			AND l.transaction_snapshot->>'alpha_search_usd_per_request'=$2
			AND b.pricing_snapshot->>'alpha_search_usd_per_request'=$2
			AND l.charged_usd=$3::numeric AND b.actual_cost_usd=$3::numeric AND q.actual_tokens=0
			AND l.pricing_service_tier IS NULL AND l.applied_input_usd_per_million IS NULL`,
			tc.id, tc.snapshot, tc.charge).Scan(&entries); err != nil || entries != 1 {
			t.Fatalf("%s ledger rows = %d, %v", tc.id, entries, err)
		}
	}
	var balance string
	if err := s.db.QueryRowContext(ctx, "SELECT balance_usd::text FROM billing_accounts WHERE user_id=$1", f.user.ID).Scan(&balance); err != nil || balance != "0.987654321099" {
		t.Fatalf("balance = %s, %v", balance, err)
	}
	if err := s.AggregateUsageDay(ctx, f.now, "UTC"); err != nil {
		t.Fatal(err)
	}
	if err := s.AggregateUsageMonth(ctx, f.now, "UTC"); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`SELECT sum(request_count) FROM usage_daily WHERE endpoint='alpha.search'`,
		`SELECT sum(request_count) FROM usage_monthly WHERE endpoint='alpha.search'`,
	} {
		var count int
		if err := s.db.QueryRowContext(ctx, query).Scan(&count); err != nil || count != 6 {
			t.Fatalf("rollup = %d, %v", count, err)
		}
	}
	keys, err := s.ListAPIKeys(ctx, f.user.ID)
	if err != nil || len(keys) != 1 || keys[0].HasSuccessfulRequest {
		t.Fatalf("search counted as model onboarding: %v", err)
	}
}

func TestAlphaSearchBillingAdmissionGuards(t *testing.T) {
	f := newBillingPlanFixture(t)
	for _, change := range []func(*AdmitRequestParams){
		func(p *AdmitRequestParams) { p.RequireModelAccess = false },
		func(p *AdmitRequestParams) { p.Billing = nil },
		func(p *AdmitRequestParams) { p.Billing.BillingMode = BillingModeInternalZero },
		func(p *AdmitRequestParams) {
			p.Billing.PricingSnapshot = []byte(`{"alpha_search_usd_per_request":"0"}`)
		},
		func(p *AdmitRequestParams) { p.Usage.Endpoint = "responses" },
		func(p *AdmitRequestParams) { p.UpstreamProvider = UpstreamProviderAnthropic },
	} {
		p := searchTestAdmission(f, "alpha-search-invalid")
		change(&p)
		if _, err := f.s.AdmitRequest(f.ctx, p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid search accepted: %v", err)
		}
	}
}

func TestAlphaSearchFreeKeepsGroupPool(t *testing.T) {
	f := newBillingPlanFixture(t)
	billingIntegrationFundingAccount(t, f.ctx, f.s)
	write := func() BillingWriteParams {
		return billingIntegrationWrite(t, f.actor.ID, "search pool", f.now)
	}
	g, err := f.s.PutGroup(f.ctx, PutGroupParams{BillingWriteParams: write(), Name: "Search group", LimitUSD: "10", Period: "week"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetGroupMembers(f.ctx, SetGroupMembersParams{BillingWriteParams: write(), GroupID: g.ID, Action: "add", UserIDs: []string{f.user.ID}}); err != nil {
		t.Fatal(err)
	}
	p := searchTestAdmission(f, "search-group-only")
	admission, err := f.s.AdmitRequest(f.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	pools := admission.Billing.AllocationGroups
	if len(pools) != 1 || pools[0].GroupID != g.ID || pools[0].AllAccounts || len(pools[0].AccountIDs) == 0 {
		t.Fatalf("free search widened account pool: %+v", pools)
	}
	if _, err := f.s.CompleteUsageRequest(f.ctx, CompleteUsageRequestParams{
		RequestID: p.Usage.RequestID, State: "completed", HTTPStatus: 200,
		CompletedAt: f.now.Add(time.Second), UpstreamAccountID: pools[0].AccountIDs[0],
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SettleRequest(f.ctx, p.Usage.RequestID, f.now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	billingIntegrationAssertReservationStates(t, f.ctx, f.s, p.Usage.RequestID, "settled", "settled")
}

func TestAlphaSearchSubscriptionChannelSnapshot(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "10")
	s, ctx := f.s, f.ctx
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=2 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	plan := f.plan(t, BillingTierDay, 1)
	if _, err := s.PurchaseBillingPlan(ctx, f.purchase(t, plan, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAlphaSearchPrice(ctx, AlphaSearchPriceWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "set search unit price", f.now),
		USDPerRequest:      "0.01", Revision: 1,
	}); err != nil {
		t.Fatal(err)
	}
	const id = "search-subscription"
	if _, err := s.AdmitRequest(ctx, searchTestAdmission(f, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=3 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteUsageRequest(ctx, CompleteUsageRequestParams{
		RequestID: id, State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second),
		UpstreamAccountID: upstreamIntegrationAccountID("search-account"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleRequest(ctx, id, f.now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := s.db.QueryRowContext(ctx, `SELECT charged_usd=0.02 AND cash_delta_usd=0
		AND transaction_snapshot->>'alpha_search_usd_per_request'='0.01'
		AND (transaction_snapshot->'channel_charges'->0->>'amount_usd')::numeric=0.02
		FROM billing_ledger_entries WHERE request_id=$1`, id).Scan(&ok); err != nil || !ok {
		t.Fatalf("channel and search snapshots did not settle together: %v", err)
	}
}
