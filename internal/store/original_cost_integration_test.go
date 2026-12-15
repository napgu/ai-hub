//go:build integration

package store

import (
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
)

func settleOriginalCostRequest(t *testing.T, f *billingPlanFixture, p AdmitRequestParams, completion CompleteUsageRequestParams, original string) {
	t.Helper()
	if _, err := f.s.AdmitRequest(f.ctx, p); err != nil {
		t.Fatal(err)
	}
	completion.RequestID = p.Usage.RequestID
	completion.CompletedAt = p.Usage.RequestedAt.Add(time.Second)
	if _, err := f.s.CompleteUsageRequest(f.ctx, completion); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SettleRequest(f.ctx, completion.RequestID, completion.CompletedAt); err != nil {
		t.Fatal(err)
	}
	// Mask the added column on a copy of the row to exercise the historical
	// reader without modifying the immutable ledger or its triggers.
	var stored, historical, debit string
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT original_cost_usd::text,
			billing_original_cost_usd(jsonb_populate_record(l, '{"original_cost_usd":null}'))::text, charged_usd::text
		FROM billing_ledger_entries l WHERE request_id=$1 AND entry_type='usage_charge'`, completion.RequestID).
		Scan(&stored, &historical, &debit); err != nil {
		t.Fatal(err)
	}
	if !equalAllocationDecimal(stored, original) || !equalAllocationDecimal(historical, original) {
		t.Fatalf("original price of %s: stored=%s, historical=%s, want %s", completion.RequestID, stored, historical, original)
	}
	rows, err := f.s.ListUsageRequests(f.ctx, UsageFilter{UserID: f.user.ID, Model: p.Usage.Model})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.RequestID == completion.RequestID && row.OriginalCostUSD != nil && *row.OriginalCostUSD == stored &&
			row.ChargedUSD != nil && *row.ChargedUSD == debit {
			return
		}
	}
	t.Fatalf("missing original price and charge for %s in request details", completion.RequestID)
}

func assertOriginalCostTotals(t *testing.T, f *billingPlanFixture, model, original, charged string) {
	t.Helper()
	filter := UsageFilter{UserID: f.user.ID, Model: model}
	summary, err := f.s.SummarizeUsageRequests(f.ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	models, err := f.s.SummarizeUsageByModel(f.ctx, filter)
	if err != nil || len(models.Models) != 1 {
		t.Fatalf("model breakdown = %+v, %v", models, err)
	}
	rows, err := f.s.GlobalUsage(f.ctx, f.now, f.now.Add(time.Minute), model, false, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	user := findGlobalUsageIntegrationRow(t, rows, f.user.ID)
	for _, got := range []struct{ source, original, charged string }{
		{"summary", summary.OriginalCostUSD, summary.ChargedUSD},
		{"model", models.Models[0].OriginalCostUSD, models.Models[0].ChargedUSD},
		{"model totals", models.TotalOriginalCostUSD, models.TotalChargedUSD},
		{"global", user.OriginalCostUSD, user.ChargedUSD},
	} {
		if !equalAllocationDecimal(got.original, original) || !equalAllocationDecimal(got.charged, charged) {
			t.Errorf("%s original/charged = %s/%s, want %s/%s", got.source, got.original, got.charged, original, charged)
		}
	}
}

func TestOriginalCostMixedFundingAndAllocationPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "20")
	s, ctx := f.s, f.ctx
	const model = "billing-priced-model"
	searchID, tokenID := upstreamIntegrationAccountID("search"), upstreamIntegrationAccountID("tokens")
	if _, err := s.db.ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status)
		VALUES ($1,'codex','available'),($2,'codex','available')`, searchID, tokenID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=2 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PurchaseBillingPlan(ctx, f.purchase(t, f.plan(t, BillingTierDay, 1), 0, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetModelMultiplier(ctx, SetModelMultiplierParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "token multiplier", f.now),
		Model:              model, Multiplier: "3",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAlphaSearchPrice(ctx, AlphaSearchPriceWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "search price", f.now),
		USDPerRequest:      "4", Revision: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// A failed search retains its unit price snapshot but costs zero. The
	// successful search takes $8 from the $10 subscription at 2x.
	settleOriginalCostRequest(t, f, searchTestAdmission(f, "original-cost-search-failed"), CompleteUsageRequestParams{
		State: "failed", HTTPStatus: 502, UpstreamAccountID: searchID,
	}, "0")
	search := searchTestAdmission(f, "original-cost-search-paid")
	settleOriginalCostRequest(t, f, search, CompleteUsageRequestParams{
		State: "completed", HTTPStatus: 200, UpstreamAccountID: searchID,
	}, "4")
	billingIntegrationAssertAllocations(t, ctx, s, search.Usage.RequestID, []string{"subscription"}, []string{"8.000000000000"})

	// $3 at 3x leaves $9 to fund. The remaining $2 of the subscription
	// covers $1, and the other $8 comes from cash.
	pricing := modelPriceAcceptanceCatalog(model, config.PricingSchemaV2, "3")
	token := modelPriceAcceptanceAdmission(t, f.user, f.device, f.key, model, "original-cost-tokens-paid", pricing, f.now)
	settleOriginalCostRequest(t, f, token, CompleteUsageRequestParams{
		State: "completed", HTTPStatus: 200, UpstreamAccountID: tokenID, InputTokens: 1_000_000, ActualServiceTier: "standard",
	}, "3")
	billingIntegrationAssertAllocations(t, ctx, s, token.Usage.RequestID, []string{"subscription", "cash"}, []string{"2.000000000000", "8.000000000000"})
	assertOriginalCostTotals(t, f, model, "7", "18")

	// At equal weights the less expensive account by original price ($3 vs
	// $4) is the more expensive one by actual charge ($10 vs $8).
	until := f.now.Add(time.Minute)
	ids := []string{searchID, tokenID}
	if got, err := s.SelectUpstreamAccount(ctx, f.user.ID, ids, until); err != nil || got != tokenID {
		t.Fatalf("platform selection = %q, %v, want %q", got, err, tokenID)
	}
	if got, err := s.selectAuthorizedUpstreamAccount(ctx, ids, until); err != nil || got != tokenID {
		t.Fatalf("authorized selection = %q, %v, want %q", got, err, tokenID)
	}
	allocations, err := s.ListUpstreamAccountAllocations(ctx, until)
	if err != nil || len(allocations) != 2 {
		t.Fatalf("allocations = %+v, %v", allocations, err)
	}
	want := map[string]string{searchID: "4", tokenID: "3"}
	for _, a := range allocations {
		if !equalAllocationDecimal(a.CostUSD, want[a.AccountID]) {
			t.Errorf("rolling allocation = %+v, want %s", a, want[a.AccountID])
		}
	}
}

func TestOriginalCostSelfUsePostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	own := upstreamIntegrationAccountID("self-use")
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE marketplace_settings SET enabled=true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO upstream_accounts(id,provider,status,owner_user_id)
		VALUES ($1,'codex','available',$2)`, own, f.user.ID); err != nil {
		t.Fatal(err)
	}
	p := billingIntegrationAdmission(f.user, f.device, f.key, "original-cost-self-use", f.now)
	if _, err := f.s.SetModelMultiplier(f.ctx, SetModelMultiplierParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "self-use multiplier", f.now),
		Model:              p.Usage.Model, Multiplier: "0.5",
	}); err != nil {
		t.Fatal(err)
	}
	settleOriginalCostRequest(t, f, p, CompleteUsageRequestParams{
		State: "completed", HTTPStatus: 200, UpstreamAccountID: own, InputTokens: 3_000_000,
	}, "3")
	assertOriginalCostTotals(t, f, p.Usage.Model, "3", "0")
	rows, err := f.s.WithUpstreamOwner(f.user.ID).SummarizeUpstreamAccounts(f.ctx, UpstreamAccountSummaryFilter{
		From: f.now, Until: f.now.Add(time.Minute),
	})
	if err != nil || len(rows) != 1 || !equalAllocationDecimal(rows[0].EquivalentCostUSD, "3") {
		t.Fatalf("self-use account summary = %+v, %v", rows, err)
	}
}

func TestOriginalCostCacheWriteTTLPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "10")
	const model = "claude-test"
	billingIntegrationModelScopes(t, f.ctx, f.s, model, "billing-priced-model")
	if _, err := f.s.SetBillingCashModels(f.ctx, SetBillingCashModelsParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "fund Claude requests", f.now), ModelIDs: []string{model},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetModelMultiplier(f.ctx, SetModelMultiplierParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "Claude multiplier", f.now),
		Model:              model, Multiplier: "1.5",
	}); err != nil {
		t.Fatal(err)
	}
	pricing := modelPriceAcceptanceCatalog(model, config.PricingSchemaV2, "3")
	pricing.Models[model] = config.ModelPricing{
		CacheWriteMode: config.CacheWriteSeparateByTTL, MaxInputTokens: 200000, LongContextThresholdTokens: 200000,
		ServiceTiers: map[string]config.ServiceTierPricing{config.PricingTierStandard: {Short: &config.TokenPricing{
			InputUSDPerMillion: "3", CachedInputUSDPerMillion: "0.3", OutputUSDPerMillion: "15",
			CacheWrite5mUSDPerMillion: new("3.75"), CacheWrite1hUSDPerMillion: new("6"),
		}}},
	}
	// Both requests have 400 regular input, 100 cached, 500 written and
	// 80 output tokens. Unknown TTL uses the higher rate for all 500 writes.
	for _, id := range []string{"observed", "unknown"} {
		p := modelPriceAcceptanceAdmission(t, f.user, f.device, f.key, model, "original-cost-ttl-"+id, pricing, f.now)
		p.Usage.Endpoint, p.Billing.BillingMode = "messages", BillingModeAnthropicAPIEquivalent
		c := CompleteUsageRequestParams{State: "completed", HTTPStatus: 200, ActualServiceTier: "standard",
			InputTokens: 1000, CachedInputTokens: 100, CacheWriteTokens: 500, CacheWriteTokensPresent: true, OutputTokens: 80}
		original := "0.00543"
		if id == "observed" {
			c.CacheWriteTTLPresent, c.CacheWrite5mTokens, c.CacheWrite1hTokens = true, 300, 200
			original = "0.004755"
		}
		settleOriginalCostRequest(t, f, p, c, original)
	}
	assertOriginalCostTotals(t, f, model, "0.010185", "0.0152775")
	rows, err := f.s.GlobalPricingBreakdown(f.ctx, f.now, f.now.Add(time.Minute), model, false)
	if err != nil || len(rows) != 3 {
		t.Fatalf("pricing breakdown = %+v, %v", rows, err)
	}
	for _, row := range rows {
		original, charged := "0.010185", "0.0152775"
		if row.Dimension == "fallback" {
			original, charged = "0.00543", "0.008145"
		}
		if !equalAllocationDecimal(row.OriginalCostUSD, original) || !equalAllocationDecimal(row.ChargedUSD, charged) {
			t.Errorf("pricing breakdown = %+v, want original/charged %s/%s", row, original, charged)
		}
	}
}
