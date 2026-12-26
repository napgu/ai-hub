//go:build integration

package store

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/feature"
)

func TestCombinationAllocationAndSettlementPostgres(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "2")
	ctx, repo := f.ctx, f.s
	actor := EgressActor{UserID: f.actor.ID}
	ids := []string{"a710000000000001", "a710000000000002", "a710000000000003"}
	if _, err := repo.db.ExecContext(ctx, `UPDATE marketplace_settings SET enabled=true`); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := repo.CreateModelSupplier(ctx, ModelSupplier{ID: id, Ciphertext: []byte("opaque"), BaseURL: "https://supplier.example/v1", Models: []string{"billing-priced-model"}}, "", actor); err != nil {
			t.Fatal(err)
		}
	}
	save := SupplierCombination{Name: "对话", AccessMode: "shared", Members: []SupplierMember{
		{ID: ids[0], Revision: 1, Rule: &feature.Rule{Exclude: []string{"video_read"}}},
		{ID: ids[1], Revision: 1, Rule: &feature.Rule{Only: []string{"video_read"}}},
	}}
	combo, err := repo.SaveSupplierCombination(ctx, save, false, false, actor)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.ReplaceModelSupplierRule(ctx, ids[0], 2, feature.Rule{}, actor); !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping update %v", err)
	}
	if err := repo.SetModelSupplierEnabled(ctx, ids[1], false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("independent disable %v", err)
	}
	if err := repo.DeleteModelSupplier(ctx, ids[1]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("direct delete %v", err)
	}
	if _, err := repo.SetUpstreamAccountAllocationWeight(ctx, SetUpstreamAccountAllocationWeightParams{AccountID: ids[0], ActorUserID: f.actor.ID, Weight: 9, At: f.now}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("independent weight %v", err)
	}
	candidates := []string{combo.ID, ids[2]}
	permitted, err := repo.EligibleUpstreamAccounts(ctx, f.user.ID, append(slices.Clone(ids), combo.ID))
	slices.Sort(candidates)
	if err != nil || !slices.Equal(permitted, candidates) {
		t.Fatalf("eligibility %v, %v want %v", permitted, err, candidates)
	}
	plan := f.plan(t, BillingTierDay, 1)
	purchased, err := repo.PurchaseBillingPlan(ctx, f.purchase(t, plan, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetPlanProviderScope(ctx, SetPlanProviderScopeParams{PlanID: plan.ID, Mode: PlanProviderScopeSelected, AccountIDs: ids[:1], ActorUserID: f.actor.ID, At: f.now}); err == nil {
		t.Fatal("plan admitted member directly")
	}
	if _, err := repo.SetPlanProviderScope(ctx, SetPlanProviderScopeParams{PlanID: plan.ID, Mode: PlanProviderScopeSelected, AccountIDs: candidates, ActorUserID: f.actor.ID, At: f.now}); err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		request := "combo-" + id
		adm, err := repo.AdmitRequest(ctx, billingIntegrationAdmission(f.user, f.key, request, f.now))
		if err != nil || adm.CombinationRevisions[combo.ID] != 1 {
			t.Fatalf("snapshot %+v, %v", adm.CombinationRevisions, err)
		}
		params := CompleteUsageRequestParams{RequestID: request, State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second), InputTokens: []int64{800000, 200000, 600000}[i], ActualModel: "billing-priced-model", UpstreamAccountID: id}
		if i < 2 {
			params.CombinationID, params.CombinationName = combo.ID, combo.Name
		}
		for range 2 {
			if _, err := repo.CompleteUsageRequest(ctx, params); err != nil {
				t.Fatal(err)
			}
			settled, err := repo.SettleBilling(ctx, request, f.now.Add(2*time.Second))
			if err != nil {
				t.Fatal(err)
			}
			cost := []string{"0.800000000000", "0.200000000000", "0.600000000000"}[i]
			assertBillingChannelSettlement(t, settled, cost, cost, "0.000000000000")
		}
	}
	until := f.now.Add(time.Minute)
	layer := UpstreamAllocationGroup{GroupID: purchased.Subscription.ID, AccountIDs: candidates}
	if got, err := repo.SelectLayerUpstreamAccount(ctx, f.user.ID, layer, until); err != nil || got != ids[2] {
		t.Fatalf("weighted plan selection %q, %v", got, err)
	}
	if got, err := repo.SelectUpstreamAccount(ctx, f.user.ID, candidates, until); err != nil || got != ids[2] {
		t.Fatalf("weighted platform selection %q, %v", got, err)
	}
	assertUsage := func() {
		rows, err := repo.SummarizeUpstreamAccounts(ctx, UpstreamAccountSummaryFilter{From: f.now, Until: until})
		if err != nil {
			t.Fatal(err)
		}
		for i, id := range ids {
			row := findUpstreamAccountSummary(rows, &id)
			if row == nil || row.RequestCount != 1 || !equalAllocationDecimal(row.EquivalentCostUSD, []string{"0.8", "0.2", "0.6"}[i]) {
				t.Fatalf("member usage: %+v", row)
			}
		}
		if row := findUpstreamAccountSummary(rows, &combo.ID); row != nil && (row.RequestCount != 0 || !equalAllocationDecimal(row.EquivalentCostUSD, "0")) {
			t.Fatalf("duplicate: %+v", row)
		}
	}
	assertUsage()
	if _, err := repo.SaveSupplierCombination(ctx, SupplierCombination{ID: combo.ID, Revision: 1}, false, true, actor); err != nil {
		t.Fatal(err)
	}
	assertUsage()
	if got, err := repo.EligibleUpstreamAccounts(ctx, f.user.ID, []string{combo.ID}); err != nil || len(got) > 0 {
		t.Fatalf("dissolved combination still eligible %v %v", got, err)
	}
}

func TestCombinationConcurrentRulesPostgres(t *testing.T) {
	repo := informationIntegrationStore(t, t.Context())
	actor := EgressActor{UserID: usageSummaryUser(t, t.Context(), repo, "combo-actor").ID}
	input := SupplierCombination{Name: "并发编辑"}
	for i, id := range []string{"c100000000000001", "c100000000000002"} {
		err := repo.CreateModelSupplier(t.Context(), ModelSupplier{ID: id, Ciphertext: []byte("key"), BaseURL: "https://supplier.example/v1", Models: []string{"one", "two", "both"}, Rule: feature.Rule{OnlyModels: []string{[]string{"one", "two"}[i]}}}, "", actor)
		if err != nil {
			t.Fatal(err)
		}
		input.Members = append(input.Members, SupplierMember{ID: id, Revision: 1})
	}
	if _, err := repo.SaveSupplierCombination(t.Context(), input, false, false, actor); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	var results [2]error
	for i, m := range input.Members {
		group.Go(func() {
			results[i] = repo.ReplaceModelSupplierRule(t.Context(), m.ID, 2, feature.Rule{OnlyModels: []string{"both"}}, actor)
		})
	}
	group.Wait()
	if !(results[0] == nil && errors.Is(results[1], ErrConflict) || results[1] == nil && errors.Is(results[0], ErrConflict)) {
		t.Fatalf("expected exactly one conflict, got %v", results)
	}
}

func TestCombinationOwnershipTransferPostgres(t *testing.T) {
	ctx := t.Context()
	repo := informationIntegrationStore(t, ctx)
	actor := EgressActor{UserID: usageSummaryUser(t, ctx, repo, "transfer-actor").ID}
	newOwner := usageSummaryUser(t, ctx, repo, "new-account-owner")
	save := SupplierCombination{Name: "转移测试"}
	for i, id := range []string{"d700000000000001", "d700000000000002", "d700000000000003"} {
		err := repo.CreateModelSupplier(ctx, ModelSupplier{ID: id, Ciphertext: []byte("key"), BaseURL: "https://supplier.example/v1", Models: []string{"one", "two"}}, "", actor)
		if err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			save.Members = append(save.Members, SupplierMember{ID: id, Revision: 1, Rule: &feature.Rule{OnlyModels: []string{[]string{"one", "two"}[i]}}})
		}
	}
	combo, err := repo.SaveSupplierCombination(ctx, save, false, false, actor)
	if err != nil {
		t.Fatal(err)
	}
	move := func(id string) error {
		_, err := repo.TransferUpstreamAccountOwner(ctx, TransferUpstreamAccountParams{AccountID: id, NewOwnerUserID: newOwner.ID, Actor: actor})
		return err
	}
	for _, id := range []string{save.Members[0].ID, combo.ID} {
		if err := move(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("transferring active combination or member %s: %v", id, err)
		}
	}
	const standalone = "d700000000000003"
	if err := move(standalone); err != nil {
		t.Fatal(err)
	}
	tenant := repo.WithUpstreamOwner(newOwner.ID)
	suppliers, err := tenant.ModelSuppliers(ctx)
	if err != nil || len(suppliers) != 1 || suppliers[0].ID != standalone || suppliers[0].Revision <= 1 {
		t.Fatalf("transfer did not invalidate selection: %+v, %v", suppliers, err)
	}
	if err := tenant.ReplaceModelSupplierRule(ctx, standalone, 1, feature.Rule{}, EgressActor{UserID: newOwner.ID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("pre-transfer revision accepted: %v", err)
	}
}
