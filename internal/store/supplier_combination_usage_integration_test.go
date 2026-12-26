//go:build integration

package store

import (
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/feature"
)

func usageTestCombination(t *testing.T, f *billingPlanFixture, repo *Store, actor User) SupplierCombination {
	t.Helper()
	who := EgressActor{UserID: actor.ID}
	combo := SupplierCombination{Name: "Usage pool", AccessMode: "shared", Members: []SupplierMember{
		{ID: "ace0000000000001", Revision: 1, Rule: &feature.Rule{Exclude: []string{"video_read"}}},
		{ID: "ace0000000000002", Revision: 1, Rule: &feature.Rule{Only: []string{"video_read"}}},
	}}
	for _, m := range combo.Members {
		if err := repo.CreateModelSupplier(f.ctx, ModelSupplier{
			ID: m.ID, Ciphertext: []byte("opaque"), BaseURL: "https://supplier.example/v1", Models: []string{"billing-priced-model"},
		}, "", who); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := repo.SaveSupplierCombination(f.ctx, combo, false, false, who)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func chargeCombinationMember(t *testing.T, f *billingPlanFixture, combo SupplierCombination) {
	t.Helper()
	const request = "combination-member-usage"
	if _, err := f.s.AdmitRequest(f.ctx, billingIntegrationAdmission(f.user, f.key, request, f.now)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CompleteUsageRequest(f.ctx, CompleteUsageRequestParams{
		RequestID: request, State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second),
		ActualModel: "billing-priced-model", InputTokens: 1_000_000, OutputTokens: 42,
		UpstreamAccountID: combo.Members[0].ID, CombinationID: combo.ID, CombinationName: combo.Name,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SettleBilling(f.ctx, request, f.now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestGroupUsageBreakdownCombinationPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	combo := usageTestCombination(t, f, f.s, f.actor)
	write := func() BillingWriteParams { return billingIntegrationWrite(t, f.actor.ID, "group usage", f.now) }
	group, err := f.s.PutGroup(f.ctx, PutGroupParams{BillingWriteParams: write(), Name: "Group", LimitUSD: "5", Period: "week"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetGroupMembers(f.ctx, SetGroupMembersParams{
		BillingWriteParams: write(), GroupID: group.ID, Action: "add", UserIDs: []string{f.user.ID},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetGroupUpstreamAccounts(f.ctx, SetGroupUpstreamAccountsParams{
		BillingWriteParams: write(), GroupID: group.ID, Provider: UpstreamProviderCodex,
		Strategy: "selected", AccountIDs: []string{combo.ID},
	}); err != nil {
		t.Fatal(err)
	}
	chargeCombinationMember(t, f, combo)
	check := func(inPool bool, count int) {
		t.Helper()
		usage, err := f.s.GroupUsageBreakdown(f.ctx, group.ID, group.PeriodID)
		if err != nil || len(usage.Accounts) != count {
			t.Fatalf("usage = %+v, %v", usage, err)
		}
		used := usage.Accounts[0]
		if used.AccountID != combo.Members[0].ID || used.InPool != inPool || used.GroupChargedUSD != "1.000000000000" || used.MemberCostUSD != "1.000000000000" {
			t.Fatalf("executing member = %+v", used)
		}
		if inPool {
			if idle := usage.Accounts[1]; idle.AccountID != combo.Members[1].ID || !idle.InPool || idle.TotalCostUSD != "0.000000000000" {
				t.Fatalf("idle member = %+v", idle)
			}
		}
	}
	check(true, 2)
	if _, err := f.s.SaveSupplierCombination(f.ctx, SupplierCombination{ID: combo.ID, Revision: combo.Revision}, false, true, EgressActor{UserID: f.actor.ID}); err != nil {
		t.Fatal(err)
	}
	check(false, 1)
}

func TestSellerCombinationUsageAfterTransferPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "2")
	seller, plan := memberPeriodTestPlan(t, f, "2", 1)
	repo := f.s.WithUpstreamOwner(seller.ID)
	combo := usageTestCombination(t, f, repo, seller)
	memberID := combo.Members[0].ID
	buy := f.purchase(t, plan.BillingPlan, 0, 1)
	buy.AcknowledgeThirdParty = true
	if _, err := f.s.PurchaseBillingPlan(f.ctx, buy); err != nil {
		t.Fatal(err)
	}
	chargeCombinationMember(t, f, combo)
	check := func(label, provider string) {
		t.Helper()
		const charged = "1.000000000000"
		usage, err := f.s.SellerPlanUsage(f.ctx, seller.ID, plan.ID)
		want := SellerPlanAccountUsage{AccountID: memberID, Label: label, Provider: provider, Requests: 1, InputTokens: 1_000_000, OutputTokens: 42, ChargedUSD: charged}
		if err != nil || len(usage.Accounts) != 1 || usage.Accounts[0] != want || usage.ConsumedUSD != charged {
			t.Fatalf("seller plan usage = %+v, %v", usage, err)
		}
		sold, err := f.s.SellerSubscriptions(f.ctx, seller.ID)
		expected := SellerSubscriptionUsage{Key: memberID, Label: label, Provider: provider, Requests: 1, InputTokens: 1_000_000, OutputTokens: 42, ChargedUSD: charged}
		if err != nil || len(sold.Subscriptions) != 1 || len(sold.Subscriptions[0].Accounts) != 1 || sold.Subscriptions[0].Accounts[0] != expected {
			t.Fatalf("seller subscription usage = %+v, %v", sold, err)
		}
	}
	check("supplier-"+memberID, UpstreamProviderCodex)
	if _, err := repo.SaveSupplierCombination(f.ctx, SupplierCombination{ID: combo.ID, Revision: combo.Revision}, false, true, EgressActor{UserID: seller.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.TransferUpstreamAccountOwner(f.ctx, TransferUpstreamAccountParams{
		AccountID: memberID, ExpectedOwnerUserID: seller.ID, NewOwnerUserID: f.user.ID, Actor: EgressActor{UserID: f.actor.ID},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.WithUpstreamOwner(f.user.ID).SetUpstreamAccountAlias(f.ctx, SetUpstreamAccountAliasParams{
		AccountID: memberID, Alias: "private new owner alias", ActorUserID: f.user.ID,
	}); err != nil {
		t.Fatal(err)
	}
	check(memberID, "")
}
