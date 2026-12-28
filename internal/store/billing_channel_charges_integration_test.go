//go:build integration

package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestBillingChannelChargesPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "12")
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_channels SET gpt_multiplier=2 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	plan, err := f.s.CreateBillingPlan(f.ctx, CreateBillingPlanParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "test channel plan", f.now),
		Name:               "Channel plan", Tier: BillingTierDay, PriceUSD: "2", AllowanceUSD: "4", MinPeriodCount: 1, Active: true,
		ModelIDs: []string{"billing-priced-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetModelMultiplier(f.ctx, SetModelMultiplierParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "test channel and model factors", f.now),
		Model:              "billing-priced-model", Multiplier: "2",
	}); err != nil {
		t.Fatal(err)
	}
	r := billingIntegrationReserveAndComplete(t, f.ctx, f.s, f.user, f.key, "split-channel-funding", f.now,
		5_000_000, "0.5", "billing-priced-model")
	channels, err := readTestBillingChannelSnapshot(f, r.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	original := channels["platform"]
	if len(channels) != 1 || original.ID == "" || original.Name != "默认渠道" || !equalAllocationDecimal(original.Multiplier, "2") {
		t.Fatalf("captured channel = %+v", channels)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_channels SET gpt_multiplier=3 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	settled, err := f.s.SettleBilling(f.ctx, r.RequestID, f.now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	assertBillingChannelSettlement(t, settled, "10.000000000000", "10.000000000000", "0.000000000000")
	var body []byte
	var cashDelta string
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT transaction_snapshot,cash_delta_usd::text
		FROM billing_ledger_entries WHERE request_id=$1`, r.RequestID).Scan(&body, &cashDelta); err != nil {
		t.Fatal(err)
	}
	var entry struct {
		ChannelCharges []billingChannelCharge `json:"channel_charges"`
	}
	if err := json.Unmarshal(body, &entry); err != nil {
		t.Fatal(err)
	}
	want := []billingChannelCharge{{fundingChannel: original, AmountUSD: "10.000000000000"}}
	if !reflect.DeepEqual(entry.ChannelCharges, want) || cashDelta != "-6.000000000000" {
		t.Fatalf("channel charges = %+v, cash delta = %s", entry.ChannelCharges, cashDelta)
	}
	replayed, err := f.s.SettleBilling(f.ctx, r.RequestID, f.now.Add(2*time.Second))
	if err != nil || !reflect.DeepEqual(replayed, settled) {
		t.Fatalf("settlement replay = %+v, %v", replayed, err)
	}
	assertOriginalCostTotals(t, f, "billing-priced-model", "2.5", "10")
	summary, err := f.s.SummarizeUsageRequests(f.ctx, UsageFilter{UserID: f.user.ID})
	if err != nil || summary.Funding == nil || summary.Funding.SubscriptionUSD != "4.000000000000" ||
		summary.Funding.WalletUSD != "6.000000000000" || summary.Funding.WalletGuga != "6.000000000000" {
		t.Fatalf("channel-adjusted split: %+v, %v", summary.Funding, err)
	}
	// Reconstruct both pre-upgrade cases: the normal reservation snapshot
	// and an imported entry where only channel allocations remain.
	var historical, imported string
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT
		billing_original_cost_usd(jsonb_populate_record(l, '{"original_cost_usd":null}'))::text,
		billing_original_cost_usd(jsonb_populate_record(l, '{"original_cost_usd":null,"request_id":null}'))::text
		FROM billing_ledger_entries l WHERE request_id=$1`, r.RequestID).Scan(&historical, &imported); err != nil {
		t.Fatal(err)
	}
	if !equalAllocationDecimal(historical, "2.5") || !equalAllocationDecimal(imported, "2.5") {
		t.Fatalf("historical original price with/without reservation = %s/%s", historical, imported)
	}
}

func TestBillingChannelFamilyFundingPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	billingIntegrationModelScopes(t, f.ctx, f.s, "billing-priced-model", "gemini-channel-model", "claude-channel-model")
	f.fund(t, "2")
	var channelID string
	if err := f.s.db.QueryRowContext(f.ctx, `INSERT INTO billing_channels
		(name,gpt_enabled,gpt_multiplier,gemini_enabled,gemini_multiplier,claude_enabled,claude_multiplier)
		VALUES ('渠道测试',true,2,false,3,true,4) RETURNING id`).Scan(&channelID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO billing_channel_models(channel_id,model)
        SELECT $1,model FROM model_access_defaults`, channelID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE api_keys SET channel_id=$1 WHERE id=$2`, channelID, f.key.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := f.s.CreateBillingPlan(f.ctx, CreateBillingPlanParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "test family channel plan", f.now),
		Name:               "Family channel plan", Tier: BillingTierDay, PriceUSD: "2", AllowanceUSD: "4", MinPeriodCount: 1, Active: true,
		ModelIDs: []string{"billing-priced-model", "gemini-channel-model", "claude-channel-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan, 0, 1)); err != nil {
		t.Fatal(err)
	}
	admit := func(id, model, provider string) (RequestAdmission, error) {
		params := billingIntegrationAdmission(f.user, f.key, id, f.now)
		params.Usage.Model, params.Billing.Model, params.UpstreamProvider = model, model, provider
		if provider == UpstreamProviderAnthropic {
			// This request was routed from a Gemini model whose channel is
			// closed. Pricing and funding use the resolved Claude model.
			params.Usage.RequestedModel = "gemini-channel-model"
		}
		return f.s.AdmitRequest(f.ctx, params)
	}
	_, err = admit("disabled-family-channel", "gemini-channel-model", UpstreamProviderAntigravity)
	var insufficient *InsufficientFundsError
	if !errors.As(err, &insufficient) || insufficient.RetryAfter != 0 {
		t.Fatalf("disabled family admitted or retry suggested: %v", err)
	}
	for _, tc := range []struct {
		requestID, model, provider, multiplier string
	}{
		{"gpt-family-channel", "billing-priced-model", UpstreamProviderCodex, "2"},
		{"claude-family-channel", "claude-channel-model", UpstreamProviderAnthropic, "4"},
		{"gemini-family-channel", "gemini-channel-model", UpstreamProviderAntigravity, "3"},
	} {
		if tc.provider == UpstreamProviderAntigravity {
			if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_channels SET gemini_enabled=true WHERE id=$1`, channelID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := admit(tc.requestID, tc.model, tc.provider); err != nil {
			t.Fatal(err)
		}
		channels, err := readTestBillingChannelSnapshot(f, tc.requestID)
		if err != nil || len(channels) != 1 {
			t.Fatalf("snapshot for %s = %+v, %v", tc.model, channels, err)
		}
		for _, channel := range channels {
			if channel.ID != channelID || !equalAllocationDecimal(channel.Multiplier, tc.multiplier) {
				t.Fatalf("snapshot for %s = %+v", tc.model, channel)
			}
		}
	}
	if _, err := f.s.CompleteUsageRequest(f.ctx, CompleteUsageRequestParams{
		RequestID: "claude-family-channel", State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second),
		InputTokens: 2_000_000, ActualModel: "claude-channel-model",
	}); err != nil {
		t.Fatal(err)
	}
	r, err := f.s.SettleBilling(f.ctx, "claude-family-channel", f.now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	// The wallet only covers GPT in this fixture. The cost includes the
	// full channel rate but only the subscription balance can be charged.
	assertBillingChannelSettlement(t, r, "8.000000000000", "4.000000000000", "4.000000000000")
	assertOriginalCostTotals(t, f, "claude-channel-model", "2", "4")
}

func TestBillingRestrictedChannelFundingPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "2")
	const upstreamID = "e87a0d5703b731f8"
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE marketplace_settings SET enabled=true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_channels SET gpt_multiplier=0.5 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO upstream_accounts(id,provider,status,access_mode)
		VALUES($1,'codex','available','shared')`, upstreamID); err != nil {
		t.Fatal(err)
	}
	plan := f.plan(t, BillingTierDay, 1)
	_, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetPlanProviderScope(f.ctx, SetPlanProviderScopeParams{
		PlanID: plan.ID, Mode: PlanProviderScopeSelected, AccountIDs: []string{upstreamID},
		ActorUserID: f.actor.ID, At: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	const requestID = "restricted-channel-funding"
	admission, err := f.s.AdmitRequest(f.ctx, billingIntegrationAdmission(f.user, f.key, requestID, f.now))
	if err != nil {
		t.Fatal(err)
	}
	if admission.Billing.FundingRuleVersion != 5 || len(admission.Billing.OrderedFundingSources) != 0 ||
		!reflect.DeepEqual(admission.Billing.AllocationLayerKinds, []string{FundingLayerSubscription}) {
		t.Fatalf("channel scope admission = %+v", admission.Billing)
	}
	channels, err := readTestBillingChannelSnapshot(f, requestID)
	if err != nil || len(channels) != 1 || !equalAllocationDecimal(channels["platform"].Multiplier, "0.5") {
		t.Fatalf("restricted funding snapshot = %+v, %v", channels, err)
	}
	if _, err := f.s.CompleteUsageRequest(f.ctx, CompleteUsageRequestParams{
		RequestID: requestID, State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second),
		InputTokens: 5_000_000, ActualModel: "billing-priced-model", UpstreamAccountID: upstreamID,
	}); err != nil {
		t.Fatal(err)
	}
	settled, err := f.s.SettleBilling(f.ctx, requestID, f.now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	assertBillingChannelSettlement(t, settled, "2.500000000000", "2.500000000000", "0.000000000000")
}

func TestBillingSellerPlanIndependentOfKeyChannelPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "2")
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE marketplace_settings SET enabled=true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_channels SET gpt_multiplier=7 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	seller := globalUsageIntegrationUser(t, f.ctx, f.s, "plan-seller", UserRoleMember)
	const upstreamID = "9f72a6bd8304acde"
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO upstream_accounts(id,provider,status,access_mode,owner_user_id)
		VALUES($1,'codex','available','shared',$2)`, upstreamID, seller.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := f.s.CreateSellerPlan(f.ctx, SellerPlanParams{UseOwnQuota: new(false),
		BillingWriteParams: billingIntegrationWrite(t, seller.ID, "test member channel exemption", f.now),
		Name:               "Member plan", Tier: BillingTierDay, PriceUSD: "2", AllowanceUSD: "10", Active: true,
		ModelIDs: []string{"billing-priced-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err = f.s.SubmitSellerPlan(f.ctx, PlanReviewWriteParams{PlanID: plan.ID, Version: plan.Version, ActorUserID: seller.ID, At: f.now})
	if err != nil {
		t.Fatal(err)
	}
	plan, err = f.s.ReviewSellerPlan(f.ctx, ReviewSellerPlanParams{Approve: true, PlanReviewWriteParams: PlanReviewWriteParams{
		PlanID: plan.ID, Version: plan.Version, ActorUserID: f.actor.ID, At: f.now,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan.BillingPlan, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetModelMultiplier(f.ctx, SetModelMultiplierParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "test member plan model rate", f.now),
		Model:              "billing-priced-model", Multiplier: "2",
	}); err != nil {
		t.Fatal(err)
	}
	// Block the platform model and its suppliers. Neither restriction
	// applies to a purchased member subscription.
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_channels SET gpt_enabled=false,provider_mode='selected' WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE api_keys SET allow_member_channel=false WHERE id=$1`, f.key.ID); err != nil {
		t.Fatal(err)
	}
	var insufficient *InsufficientFundsError
	if _, err := f.s.AdmitRequest(f.ctx, billingIntegrationAdmission(f.user, f.key, "seller-disabled", f.now)); !errors.As(err, &insufficient) || insufficient.RetryAfter != 0 {
		t.Fatalf("member opt-out: %v", err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE api_keys SET allow_member_channel=true WHERE id=$1`, f.key.ID); err != nil {
		t.Fatal(err)
	}
	const requestID = "seller-channel-exemption"
	if _, err := f.s.AdmitRequest(f.ctx, billingIntegrationAdmission(f.user, f.key, requestID, f.now)); err != nil {
		t.Fatal(err)
	}
	if channels, err := readTestBillingChannelSnapshot(f, requestID); err != nil || len(channels) != 1 || channels["member"].Multiplier != "1" {
		t.Fatalf("seller plan must only use the member rate = %+v, %v", channels, err)
	}
	if _, err := f.s.CompleteUsageRequest(f.ctx, CompleteUsageRequestParams{
		RequestID: requestID, State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second),
		InputTokens: 2_000_000, ActualModel: "billing-priced-model", UpstreamAccountID: upstreamID,
	}); err != nil {
		t.Fatal(err)
	}
	settled, err := f.s.SettleBilling(f.ctx, requestID, f.now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	assertBillingChannelSettlement(t, settled, "4.000000000000", "4.000000000000", "0.000000000000")
}

func readTestBillingChannelSnapshot(f *billingPlanFixture, requestID string) (map[string]fundingChannel, error) {
	var channels map[string]fundingChannel
	var body []byte
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT channel_snapshot FROM billing_reservations WHERE request_id=$1`, requestID).Scan(&body); err != nil {
		return nil, err
	}
	err := json.Unmarshal(body, &channels)
	return channels, err
}

func assertBillingChannelSettlement(t *testing.T, reservation BillingReservation, cost, charged, uncovered string) {
	t.Helper()
	if reservation.ActualCostUSD == nil || *reservation.ActualCostUSD != cost ||
		reservation.ChargedUSD == nil || *reservation.ChargedUSD != charged ||
		reservation.UncoveredUSD == nil || *reservation.UncoveredUSD != uncovered {
		t.Fatalf("settlement = %+v, want %s cost, %s charged, %s uncovered", reservation, cost, charged, uncovered)
	}
}

// All official sources share the Key rate, even across a capped group debit,
// a manually granted subscription, cash lots and the remaining overdraft.
func TestKeyChannelMixedOfficialFunding(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "1")
	billingIntegrationFundingAccount(t, f.ctx, f.s)
	write := func() BillingWriteParams { return billingIntegrationWrite(t, f.actor.ID, "mixed channel", f.now) }
	g, err := f.s.PutGroup(f.ctx, PutGroupParams{BillingWriteParams: write(), Name: "Mixed group", LimitUSD: "1", Period: "week"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.SetGroupMembers(f.ctx, SetGroupMembersParams{BillingWriteParams: write(), GroupID: g.ID, Action: "add", UserIDs: []string{f.user.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.PutSubscription(f.ctx, PutSubscriptionParams{BillingWriteParams: write(), UserID: f.user.ID, Name: "Manual", Tier: BillingTierDay, AllowanceUSD: "1", ModelIDs: []string{"billing-priced-model"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.db.ExecContext(f.ctx, `UPDATE billing_channels SET gpt_multiplier=2 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	r := billingIntegrationReserveAndComplete(t, f.ctx, f.s, f.user, f.key, "key-official-split", f.now, 2_000_000, "1", "billing-priced-model")
	if _, err = f.s.db.ExecContext(f.ctx, `DELETE FROM billing_channel_models WHERE model='billing-priced-model'`); err != nil {
		t.Fatal(err)
	}
	var insufficient *InsufficientFundsError
	if _, err = f.s.AdmitRequest(f.ctx, billingIntegrationAdmission(f.user, f.key, "key-forbidden-model", f.now)); !errors.As(err, &insufficient) {
		t.Fatalf("group or manual subscription bypassed model scope: %v", err)
	}
	settled, err := f.s.SettleBilling(f.ctx, r.RequestID, f.now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	assertBillingChannelSettlement(t, settled, "4.000000000000", "4.000000000000", "0.000000000000")
	var paid bool
	if err = f.s.db.QueryRowContext(f.ctx, `SELECT sum(amount_usd) FILTER (WHERE source_type='group')=1
    AND sum(amount_usd) FILTER (WHERE source_type='subscription')=1
    AND sum(amount_usd) FILTER (WHERE source_type='cash')=2
    AND count(*) FILTER (WHERE source_type='cash')=2
    FROM billing_charge_allocations WHERE request_id=$1`, r.RequestID).Scan(&paid); err != nil || !paid {
		t.Fatalf("wrong funding split: %v", err)
	}
}

func TestKeyChannelsPriceOneOfficialSubscriptionIndependently(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "2")
	plan := f.plan(t, BillingTierDay, 1)
	bought, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	channels, err := f.s.ListBillingChannels(f.ctx)
	if err != nil || len(channels) != 1 {
		t.Fatalf("initial channels: %+v, %v", channels, err)
	}
	families := channels[0].Families
	families["gpt"] = BillingChannelFamily{Enabled: true, Multiplier: "1.5"}
	next, err := f.s.CreateBillingChannel(f.ctx, BillingChannelWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "move default", f.now),
		Name:               "新默认", Families: families, ModelIDs: []string{"billing-priced-model"}, IsDefault: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	newKey := usageSummaryKey(t, f.ctx, f.s, f.user.ID, "second", f.now)
	if newKey.ChannelID != next.ID || f.key.ChannelID == next.ID {
		t.Fatalf("default switch did not distinguish the two keys")
	}
	for _, tc := range []struct {
		key        APIKey
		id, amount string
	}{
		{f.key, "same-plan-old-key", "2.000000000000"},
		{newKey, "same-plan-new-key", "3.000000000000"},
	} {
		r := billingIntegrationReserveAndComplete(t, f.ctx, f.s, f.user, tc.key, tc.id, f.now, 2_000_000, "1", "billing-priced-model")
		got, err := f.s.SettleBilling(f.ctx, r.RequestID, f.now.Add(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		assertBillingChannelSettlement(t, got, tc.amount, tc.amount, "0.000000000000")
	}
	var remaining string
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT remaining_usd::text FROM billing_subscription_periods WHERE id=$1`,
		*bought.Subscription.PeriodID).Scan(&remaining); err != nil || !equalAllocationDecimal(remaining, "5") {
		t.Fatalf("shared official subscription remaining = %s, %v", remaining, err)
	}
	if _, err := f.s.DeleteAPIKey(f.ctx, f.user.ID, f.key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AdmitRequest(f.ctx, billingIntegrationAdmission(f.user, f.key, "same-plan-deleted-key", f.now)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted key must not acquire the current default: %v", err)
	}
}

func TestLegacyPeriodChannelSnapshotSurvivesKeyMigration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "12")
	plan := f.plan(t, BillingTierDay, 1)
	bought, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	r := billingIntegrationReserveAndComplete(t, f.ctx, f.s, f.user, f.key, "legacy-channel-split", f.now, 7_000_000, "1", "billing-priced-model")
	// Reproduce the pre-0084 snapshot. Ten dollars of quota at x2 pay
	// for five dollars of usage, leaving the legacy x1 cash debit of two.
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_reservations SET channel_snapshot=jsonb_build_object(
   $2::text,jsonb_build_object('channel_id',$3::text,'channel_name','Legacy','multiplier','2'))
   WHERE request_id=$1`, r.RequestID, *bought.Subscription.PeriodID, f.key.ChannelID); err != nil {
		t.Fatal(err)
	}
	settled, err := f.s.SettleBilling(f.ctx, r.RequestID, f.now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	assertBillingChannelSettlement(t, settled, "12.000000000000", "12.000000000000", "0.000000000000")
}
