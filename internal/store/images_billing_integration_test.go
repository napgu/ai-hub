//go:build integration

package store

import (
	"errors"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
)

func imageTestAdmission(f *billingPlanFixture, id, endpoint string) AdmitRequestParams {
	p := billingIntegrationAdmission(f.user, f.key, id, f.now)
	p.Usage.Endpoint, p.Usage.Model = endpoint, config.DefaultImageModel
	p.Usage.PricingRuleVersion = config.PricingSchemaV2
	p.RequireModelAccess = true
	p.Billing = &BillingReservationParams{
		RequestID: id, UserID: f.user.ID, APIKeyID: f.key.ID, Model: p.Usage.Model,
		PricingModel: p.Usage.Model, PricingRuleVersion: config.PricingSchemaV2,
		BillingMode: BillingModeImages,
	}
	return p
}

func TestImagesBillingPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	billingIntegrationModelScopes(t, ctx, s, config.DefaultImageModel, "billing-priced-model")
	initial, err := s.ImagesPrice(ctx)
	if err != nil || initial.USDPerRequest != "0.05" || initial.Revision != 1 {
		t.Fatalf("initial image price = %+v, %v", initial, err)
	}
	var insufficient *InsufficientFundsError
	if _, err := s.AdmitRequest(ctx, imageTestAdmission(f, "images-no-funds-request", "images.generations")); !errors.As(err, &insufficient) {
		t.Fatalf("unfunded image request: %v", err)
	}
	f.fund(t, "1")
	account := upstreamIntegrationAccountID("images")
	admit := func(id, endpoint string) {
		t.Helper()
		a, err := s.AdmitRequest(ctx, imageTestAdmission(f, id, endpoint))
		if err != nil || a.Billing == nil || len(a.Billing.AllocationGroups) == 0 || a.Billing.PricingMultiplier != "1.000000000000" {
			t.Fatalf("admit %s = %+v, %v", id, a.Billing, err)
		}
	}
	admit("images-request-generation", "images.generations")
	write := ImagesPriceWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "images price change", f.now),
		USDPerRequest:      "0.123456789012", Revision: 1,
	}
	changed, err := s.SetImagesPrice(ctx, write)
	if err != nil || changed.USDPerRequest != write.USDPerRequest || changed.Revision != 2 {
		t.Fatalf("changed price = %+v, %v", changed, err)
	}
	if replay, err := s.SetImagesPrice(ctx, write); err != nil || replay != changed {
		t.Fatalf("price replay = %+v, %v", replay, err)
	}
	if _, err := s.SetAlphaSearchPrice(ctx, write); !errors.Is(err, ErrConflict) {
		t.Fatalf("operation replay across endpoints = %v", err)
	}
	if search, err := s.AlphaSearchPrice(ctx); err != nil || search.USDPerRequest != "0" || search.Revision != 1 {
		t.Fatalf("images update changed search pricing: %+v, %v", search, err)
	}
	var audits int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_events WHERE event_type='billing.images_price_updated'
        AND metadata->>'operation_id'=$1 AND metadata->'previous'->>'usd_per_request'='0.05'
        AND metadata->'current'->>'usd_per_request'=$2`, write.OperationID, write.USDPerRequest).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("image price audits = %d, %v", audits, err)
	}
	const dated = "gpt-image-2-2026-04-21"
	for _, tc := range []struct {
		id, state, account, model, price, cost string
		status                                 int
		tokens                                 int64
	}{
		{"images-request-generation", "completed", account, config.DefaultImageModel, "0.05", "0.05", 200, 0},
		{"images-request-edit", "degraded", account, dated, changed.USDPerRequest, changed.USDPerRequest, 200, 5000},
		{"images-request-failed", "failed", account, config.DefaultImageModel, changed.USDPerRequest, "0", 502, 10},
		{"images-request-cancelled", "cancelled", account, config.DefaultImageModel, changed.USDPerRequest, "0", 499, 0},
		{"images-request-unattributed", "completed", "", config.DefaultImageModel, changed.USDPerRequest, "0", 200, 0},
	} {
		if tc.id != "images-request-generation" {
			admit(tc.id, "images.edits")
		}
		if _, err := s.CompleteUsageRequest(ctx, CompleteUsageRequestParams{
			RequestID: tc.id, State: tc.state, HTTPStatus: tc.status, UpstreamAccountID: tc.account,
			CompletedAt: f.now.Add(time.Second), ActualModel: tc.model, OutputTokens: tc.tokens,
		}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := s.SettleRequest(ctx, tc.id, f.now.Add(2*time.Second)); err != nil {
				t.Fatalf("settle %s: %v", tc.id, err)
			}
		}
		var rows int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM billing_ledger_entries l
            JOIN billing_reservations b USING(request_id) JOIN quota_reservations q USING(request_id)
            WHERE request_id=$1 AND entry_type='usage_charge' AND b.billing_mode='images'
            AND l.transaction_snapshot->>'images_usd_per_request'=$2 AND b.pricing_snapshot->>'images_usd_per_request'=$2
            AND l.charged_usd=$3::numeric AND b.actual_cost_usd=$3::numeric AND l.original_cost_usd=$3::numeric
            AND billing_historical_cost_usd(l)=$3::numeric AND l.output_tokens=$4 AND q.actual_tokens=$4
            AND l.actual_model=$5 AND l.pricing_service_tier IS NULL AND l.applied_input_usd_per_million IS NULL`,
			tc.id, tc.price, tc.cost, tc.tokens, tc.model).Scan(&rows); err != nil || rows != 1 {
			t.Fatalf("ledger rows for %s = %d, %v", tc.id, rows, err)
		}
	}
	assertOriginalCostTotals(t, f, config.DefaultImageModel, "0.05", "0.05")
	assertOriginalCostTotals(t, f, dated, changed.USDPerRequest, changed.USDPerRequest)
	if err := s.AggregateUsageDay(ctx, f.now, "UTC"); err != nil {
		t.Fatal(err)
	}
	if err := s.AggregateUsageMonth(ctx, f.now, "UTC"); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`SELECT count(DISTINCT endpoint), sum(request_count), sum(output_tokens) FROM usage_daily`,
		`SELECT count(DISTINCT endpoint), sum(request_count), sum(output_tokens) FROM usage_monthly`,
	} {
		var endpoints, count, tokens int
		if err := s.db.QueryRowContext(ctx, query).Scan(&endpoints, &count, &tokens); err != nil || endpoints != 2 || count != 5 || tokens != 5010 {
			t.Fatalf("image rollup = %d endpoints, %d requests, %d tokens, %v", endpoints, count, tokens, err)
		}
	}
}

func TestImagesAdmissionGuardsPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	billingIntegrationModelScopes(t, ctx, s, config.DefaultImageModel, "billing-priced-model")
	if _, err := s.SetImagesPrice(ctx, ImagesPriceWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "free images", f.now),
		USDPerRequest:      "0", Revision: 1,
	}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*AdmitRequestParams){
		func(p *AdmitRequestParams) { p.RequireModelAccess = false },
		func(p *AdmitRequestParams) { p.Billing = nil },
		func(p *AdmitRequestParams) { p.Billing.BillingMode = BillingModeAlphaSearch },
		func(p *AdmitRequestParams) { p.Billing.PricingSnapshot = []byte(`{"images_usd_per_request":"0"}`) },
		func(p *AdmitRequestParams) { p.Usage.Endpoint = "responses" },
		func(p *AdmitRequestParams) { p.UpstreamProvider = UpstreamProviderAnthropic },
		func(p *AdmitRequestParams) {
			p.Usage.Model = "billing-priced-model"
			p.Billing.Model, p.Billing.PricingModel = p.Usage.Model, p.Usage.Model
		},
	} {
		p := imageTestAdmission(f, "images-invalid-request", "images.edits")
		change(&p)
		if _, err := s.AdmitRequest(ctx, p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid images request accepted: %v", err)
		}
	}
	p := imageTestAdmission(f, "images-free-request", "images.edits")
	if _, err := s.AdmitRequest(ctx, p); err != nil {
		t.Fatalf("free image editing without funds = %v", err)
	}
	if err := s.ReleaseRequest(ctx, p.Usage.RequestID, f.now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	billingIntegrationAssertReservationStates(t, ctx, s, p.Usage.RequestID, "released", "released")
	if _, err := s.db.ExecContext(ctx, `DELETE FROM images_price_settings`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdmitRequest(ctx, imageTestAdmission(f, "images-missing-request", "images.edits")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing price must fail admission: %v", err)
	}
}

// Exercise all four funding layers on the same buyer. The serving account
// selects the payer. In particular, a seller cannot consume platform funds.
func TestImagesFundingLayersPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	billingIntegrationModelScopes(t, ctx, s, config.DefaultImageModel, "billing-priced-model")
	if _, err := s.db.ExecContext(ctx, `UPDATE marketplace_settings SET enabled=true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=2 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	const own, platform, supplier = "9f72a6bd8304acde", "f0f0f0f0f0f0f0f0", "8e61b5ac7203bcde"
	seller := globalUsageIntegrationUser(t, ctx, s, "images-seller", UserRoleMember)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,access_mode,owner_user_id,credential_kind)
        VALUES($1,'codex','available','shared',$2,'oauth'),($3,'codex','available','shared',NULL,'oauth'),
        ($4,'codex','available','shared',$5,'supplier')`, own, f.user.ID, platform, supplier, seller.ID); err != nil {
		t.Fatal(err)
	}

	// Self-use requires no top-up. The original price still counts for
	// account allocation and reporting.
	complete := func(account string) CompleteUsageRequestParams {
		return CompleteUsageRequestParams{State: "completed", HTTPStatus: 200, UpstreamAccountID: account}
	}
	self := imageTestAdmission(f, "images-self-funded", "images.generations")
	settleOriginalCostRequest(t, f, self, complete(own), "0.05")
	billingIntegrationAssertAllocations(t, ctx, s, self.Usage.RequestID, nil, nil)

	// Official discounts apply to purchasing the plan. The Key rate prices
	// the entire image request before the group and subscription split it.
	f.fund(t, "3")
	setTestOfficialDiscount(t, f, true, "0.5")
	p := f.purchase(t, officialDiscountTestPlan(t, f, "2"), 0, 1)
	p.DiscountRatio = "0.5"
	if bought, err := s.PurchaseBillingPlan(ctx, p); err != nil || bought.TotalUSD != "1.000000000000" {
		t.Fatalf("official plan price = %s, %v", bought.TotalUSD, err)
	}
	write := func() BillingWriteParams { return billingIntegrationWrite(t, f.actor.ID, "image group", f.now) }
	g, err := s.PutGroup(ctx, PutGroupParams{BillingWriteParams: write(), Name: "Images group", LimitUSD: "0.02", Period: "week"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGroupMembers(ctx, SetGroupMembersParams{BillingWriteParams: write(), GroupID: g.ID, Action: "add", UserIDs: []string{f.user.ID}}); err != nil {
		t.Fatal(err)
	}

	// Buying a seller plan opts into a real supplier and its optional
	// virtual quota route. The latter must never be forwarded an image.
	plan, err := s.CreateSellerPlan(ctx, SellerPlanParams{
		UseOwnQuota: new(true), BillingWriteParams: billingIntegrationWrite(t, seller.ID, "sell images", f.now),
		Name: "Seller images", PriceUSD: "1", Tier: BillingTierDay, AllowanceUSD: "0.03", Active: true, ModelIDs: []string{config.DefaultImageModel},
	})
	if err != nil {
		t.Fatal(err)
	}
	review := PlanReviewWriteParams{PlanID: plan.ID, Version: plan.Version, ActorUserID: seller.ID, At: f.now}
	plan, err = s.SubmitSellerPlan(ctx, review)
	if err != nil {
		t.Fatal(err)
	}
	review.ActorUserID, review.Version = f.actor.ID, plan.Version
	plan, err = s.ReviewSellerPlan(ctx, ReviewSellerPlanParams{PlanReviewWriteParams: review, Approve: true})
	if err != nil {
		t.Fatal(err)
	}
	buy := f.purchase(t, plan.BillingPlan, 0, 1)
	buy.AcknowledgeThirdParty = true
	third, err := s.PurchaseBillingPlan(ctx, buy)
	if err != nil {
		t.Fatal(err)
	}
	request := imageTestAdmission(f, "images-member-supplier", "images.edits")
	admitted, err := s.AdmitRequest(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	pools := admitted.Billing.AllocationGroups
	if len(pools) != 4 || !pools[0].Tenant || pools[1].GroupID != g.ID || pools[2].GroupID != third.Subscription.ID ||
		!pools[2].Tenant || len(pools[2].AccountIDs) != 1 || pools[2].AccountIDs[0] != supplier || !pools[3].AllAccounts {
		t.Fatalf("wrong buyer pools: %+v", pools)
	}
	result := complete(supplier)
	result.RequestID, result.CompletedAt = request.Usage.RequestID, f.now.Add(time.Second)
	if _, err := s.CompleteUsageRequest(ctx, result); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleRequest(ctx, result.RequestID, result.CompletedAt); err != nil {
		t.Fatal(err)
	}
	settled, err := s.SettleBilling(ctx, result.RequestID, result.CompletedAt)
	if err != nil {
		t.Fatal(err)
	}
	assertBillingChannelSettlement(t, settled, "0.050000000000", "0.030000000000", "0.020000000000")
	billingIntegrationAssertAllocations(t, ctx, s, result.RequestID, []string{"subscription"}, []string{"0.030000000000"})

	official := imageTestAdmission(f, "images-split-official", "images.generations")
	settleOriginalCostRequest(t, f, official, complete(platform), "0.05")
	billingIntegrationAssertAllocations(t, ctx, s, official.Usage.RequestID, []string{"group", "subscription"}, []string{"0.020000000000", "0.080000000000"})
	if balance := officialDiscountTestBalance(t, f, f.user.ID); balance != "1.000000000000" {
		t.Fatalf("unexpected cash balance = %s", balance)
	}
	assertOriginalCostTotals(t, f, config.DefaultImageModel, "0.15", "0.13")
}
