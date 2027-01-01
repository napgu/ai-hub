//go:build integration

package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestSupplierRouteAlternativesPostgres(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	s, ctx := f.s, t.Context()
	s.config.SuppliersEnabled = true
	s.config.EgressControlKey = strings.Repeat("k", 32)
	repo := s.store.WithUpstreamProvider("codex")
	actor := store.EgressActor{UserID: f.owner.ID}
	const first, second = "a500000000000001", "b500000000000002"
	const astra, chat = "gpt-6.3-astra", "gpt-test"
	const base = "/admin/cpa/api/codex"
	const suppliers = base + "/suppliers"
	const path = suppliers + "/" + first + "/rule"
	create := func(id string, rule feature.Rule) {
		t.Helper()
		if err := repo.CreateModelSupplier(ctx, store.ModelSupplier{ID: id, BaseURL: "https://supplier.example/v1", Ciphertext: []byte("opaque"), Models: []string{astra, chat}, Rule: rule}, "", actor); err != nil {
			t.Fatal(err)
		}
	}
	create(first, feature.Rule{})
	rule := feature.Rule{Routes: []feature.Rule{
		{Only: []string{"alpha_search"}},
		{Exclude: []string{"alpha_search"}, ExcludeModels: []string{astra}},
	}}
	save := map[string]any{"revision": 1, "rule": rule}
	f.send(t, "PUT", path, save, f.cookie, 200)
	f.send(t, "PUT", path, save, f.cookie, 409)
	f.send(t, "PUT", path, json.RawMessage(`{"revision":2,"rule":{"routes":[{},{"onyl":["alpha_search"]}]}}`), f.cookie, 400)
	list := f.send(t, "GET", suppliers+"/rules", nil, f.cookie, 200)
	var data struct{ Suppliers []supplierRuleDTO }
	if err := json.Unmarshal(list.Body.Bytes(), &data); err != nil || len(data.Suppliers) != 1 || data.Suppliers[0].Revision != 2 || len(data.Suppliers[0].Rule.Routes) != 2 {
		t.Fatalf("invalid routes view: %s", list.Body)
	}
	allowed := map[string]struct{}{chat: {}, astra: {}}
	models, _ := s.directSupplierCatalog(ctx, f.owner.ID, "codex", allowed, false, nil, "")
	if !slices.Equal(models, []string{chat}) {
		t.Fatalf("expected only the conversation model, got %v", models)
	}

	// A request may match two rules on one account. Only overlaps between
	// separate members must prevent either a preview or a committed change.
	other := feature.Rule{Routes: []feature.Rule{
		{Only: []string{"responses"}, OnlyModels: []string{astra}},
		{Only: []string{"responses"}, OnlyModels: []string{astra}},
	}}
	create(second, other)
	members := []store.SupplierMember{{ID: first, Revision: 2}, {ID: second, Revision: 1}}
	combination := map[string]any{"name": "组合", "members": members}
	const combinations = base + "/supplier-combinations"
	f.send(t, "POST", combinations+"/preview", combination, f.cookie, 200)
	response := invitationResponse(t, f.send(t, "POST", combinations, combination, f.cookie, 200))
	id := response["id"].(string)
	simulate := func(draft *feature.Rule) supplierPreview {
		t.Helper()
		payload := map[string]any{"model": astra, "features": []string{"responses"}}
		if draft != nil {
			payload["id"], payload["rule"] = first, draft
		}
		w := f.send(t, "POST", suppliers+"/simulate", payload, f.cookie, 200)
		var result struct{ Results []supplierPreview }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Results) != 1 || result.Results[0].ID != id {
			t.Fatalf("wrong logical account: %s", w.Body)
		}
		return result.Results[0]
	}
	if got := simulate(nil); !got.Eligible || got.MatchedID != second || got.MatchedRule != 1 || got.Conflict {
		t.Fatalf("overlap within one supplier duplicated its allocation: %+v", got)
	}
	rule.Routes[1].ExcludeModels = nil
	if got := simulate(&rule); got.Eligible || !got.Conflict {
		t.Fatalf("overlap between suppliers was missed: %+v", got)
	}
	clash := f.send(t, "PUT", path, map[string]any{"revision": 3, "rule": rule}, f.cookie, 409)
	if !strings.Contains(clash.Body.String(), "supplier_overlap") || !strings.Contains(clash.Body.String(), "规则 2") ||
		!strings.Contains(clash.Body.String(), astra) {
		t.Fatalf("missing conflict example: %s", clash.Body)
	}
	if got := simulate(nil); !got.Eligible || got.MatchedID != second {
		t.Fatalf("failed edit persisted: %+v", got)
	}
}
