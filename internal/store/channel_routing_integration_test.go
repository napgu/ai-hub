//go:build integration

package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// A channel is an additional restriction. The same permission must survive
// each kind of platform layer and missing pools must never become "all".
func TestChannelAccountPoolsPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	ctx, s := f.ctx, f.s
	f.fund(t, "20")
	const a, b, excluded = "1111111111111111", "2222222222222222", "3333333333333333"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE marketplace_settings SET enabled=true")
	exec("UPDATE billing_channels SET provider_mode='selected',gpt_multiplier=2 WHERE is_default")
	exec(`INSERT INTO upstream_accounts(id,provider,status,access_mode)
	    VALUES ($1,'codex','available','shared'), ($2,'codex','available','shared'), ($3,'codex','available','exclusive')`, a, b, excluded)
	exec(`INSERT INTO billing_channel_accounts(channel_id,account_id) SELECT id, unnest($1::text[]) FROM billing_channels WHERE is_default`, []string{a, excluded})
	write := func() BillingWriteParams {
		return billingIntegrationWrite(t, f.actor.ID, "test account intersection", f.now)
	}
	g, err := s.PutGroup(ctx, PutGroupParams{BillingWriteParams: write(), Name: "Key channel group", LimitUSD: "1", Period: "week"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGroupUpstreamAccounts(ctx, SetGroupUpstreamAccountsParams{BillingWriteParams: write(), GroupID: g.ID, Provider: UpstreamProviderCodex, Strategy: "selected", AccountIDs: []string{a, b}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGroupMembers(ctx, SetGroupMembersParams{BillingWriteParams: write(), GroupID: g.ID, Action: "add", UserIDs: []string{f.user.ID}}); err != nil {
		t.Fatal(err)
	}
	plan := f.plan(t, BillingTierDay, 1)
	if _, err := s.SetPlanProviderScope(ctx, SetPlanProviderScopeParams{PlanID: plan.ID, Mode: "selected", AccountIDs: []string{b}, ActorUserID: f.actor.ID, At: f.now}); err != nil {
		t.Fatal(err)
	}
	purchase, err := s.PurchaseBillingPlan(ctx, f.purchase(t, plan, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	admit := func(id string) (RequestAdmission, error) {
		p := billingIntegrationAdmission(f.user, f.key, id, f.now)
		p.UpstreamProvider = UpstreamProviderCodex
		return s.AdmitRequest(ctx, p)
	}
	first, err := admit("channel-group-and-cash")
	if err != nil {
		t.Fatal(err)
	}
	want := []UpstreamAllocationGroup{{GroupID: g.ID, AccountIDs: []string{a}}, {GroupID: scopedPersonalLayerID, AccountIDs: []string{a}}}
	if !reflect.DeepEqual(first.Billing.AllocationGroups, want) {
		t.Fatalf("admitted pools %+v", first.Billing.AllocationGroups)
	}

	// Move the same key to a disjoint account after the first admission.
	exec(`UPDATE billing_channel_accounts SET account_id=$1 WHERE account_id=$2`, b, a)
	if _, err = s.CompleteUsageRequest(ctx, CompleteUsageRequestParams{RequestID: first.Usage.RequestID, State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second), InputTokens: 1_000_000, ActualModel: "billing-priced-model", UpstreamAccountID: a}); err != nil {
		t.Fatal(err)
	}
	if err = s.SettleRequest(ctx, first.Usage.RequestID, f.now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	r, err := s.SettleBilling(ctx, first.Usage.RequestID, f.now.Add(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	groupBillingAssertSplit(t, r, "1", "1", "0")
	second, err := admit("channel-plan-and-cash")
	if err != nil {
		t.Fatal(err)
	}
	want = []UpstreamAllocationGroup{{GroupID: purchase.Subscription.ID, AccountIDs: []string{b}}, {GroupID: scopedPersonalLayerID, AccountIDs: []string{b}}}
	if !reflect.DeepEqual(second.Billing.AllocationGroups, want) {
		t.Fatalf("updated channel pools %+v", second.Billing.AllocationGroups)
	}
	exec("DELETE FROM billing_channel_accounts")
	if _, err := admit("empty-channel-account"); !errors.As(err, new(*NoUpstreamAccountError)) {
		t.Fatalf("empty channel admitted: %v", err)
	}
}

// Free count requests must use the same account grants as generation, even
// when a seller pool is the only source offering the channel-blocked model.
func TestChannelMemberCountAndCatalogPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	ctx, s := f.ctx, f.s
	const model, account = "claude-channel-test", "cccccccccccccccc"
	billingIntegrationModelScopes(t, ctx, s, model)
	f.fund(t, "2")
	seller := globalUsageIntegrationUser(t, ctx, s, "catalog-seller", UserRoleMember)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE marketplace_settings SET enabled=true,allow_member_suppliers=true`)
	exec(`UPDATE billing_channels SET claude_enabled=false,provider_mode='selected' WHERE is_default`)
	exec(`INSERT INTO upstream_accounts(id,provider,status,owner_user_id) VALUES($1,'anthropic','available',$2)`, account, seller.ID)
	plan, err := s.CreateSellerPlan(ctx, SellerPlanParams{
		BillingWriteParams: billingIntegrationWrite(t, seller.ID, "member catalog", f.now),
		Name:               "Catalog test", Tier: BillingTierDay, PriceUSD: "1", AllowanceUSD: "1", ModelIDs: []string{model}, Active: true, UseOwnQuota: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	review := PlanReviewWriteParams{PlanID: plan.ID, Version: plan.Version, ActorUserID: seller.ID, At: f.now}
	if _, err = s.SubmitSellerPlan(ctx, review); err != nil {
		t.Fatal(err)
	}
	review.ActorUserID = f.actor.ID
	if _, err = s.ReviewSellerPlan(ctx, ReviewSellerPlanParams{PlanReviewWriteParams: review, Approve: true}); err != nil {
		t.Fatal(err)
	}
	p := f.purchase(t, plan.BillingPlan, 0, 1)
	p.AcknowledgeThirdParty = true
	purchased, err := s.PurchaseBillingPlan(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	count := func(id string) (RequestAdmission, error) {
		p := billingIntegrationAdmission(f.user, f.key, id, f.now)
		p.Billing = nil
		p.Usage.Endpoint, p.Usage.Model = "messages.count_tokens", model
		p.UpstreamProvider = UpstreamProviderAnthropic
		return s.AdmitRequest(ctx, p)
	}
	access, err := s.CatalogAccessForKey(ctx, f.user.ID, f.key.ID)
	if err != nil || !access.Allows(account, model) || access.Allows(account, "claude-other") {
		t.Fatalf("seller scope: %+v, %v", access, err)
	}
	available, err := s.WithUpstreamProvider(UpstreamProviderAnthropic).SellerQuotaCatalog(ctx, f.user.ID, access.TenantIDs)
	if err != nil || len(available) != 1 {
		t.Fatalf("seller quota catalog: %v, %v", available, err)
	}
	for identity, models := range available {
		if identity.UserID != seller.ID || identity.KeyID == "" || !reflect.DeepEqual(models, []string{model}) {
			t.Fatalf("unexpected seller scope: %+v", available)
		}
	}
	admitted, err := count("channel-count-member")
	if err != nil || admitted.Billing != nil || len(admitted.UnbilledGroups) != 1 || !admitted.UnbilledGroups[0].Tenant || admitted.UnbilledGroups[0].GroupID != purchased.Subscription.ID || len(admitted.UnbilledGroups[0].AccountIDs) != 2 {
		t.Fatalf("count admission %+v, %v", admitted, err)
	}
	if err := s.ReleaseRequest(ctx, "channel-count-member", f.now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE api_keys SET allow_member_channel=false WHERE id=$1", f.key.ID)
	if _, err := count("channel-count-disabled"); !errors.Is(err, ErrModelNotAllowed) {
		t.Fatalf("disabled member count: %v", err)
	}
	access, err = s.CatalogAccessForKey(ctx, f.user.ID, f.key.ID)
	if err != nil || len(access.TenantIDs) != 0 || access.Allows(account, model) {
		t.Fatalf("disabled seller catalog: %+v, %v", access, err)
	}
}
