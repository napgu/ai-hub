package server

import (
	"slices"
	"testing"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestSupplierRoutesByEndpointAndModel(t *testing.T) {
	const astra, other = "gpt-6.3-astra", "gpt-6-astra"
	rule := feature.Rule{Routes: []feature.Rule{
		{Only: []string{"alpha_search"}},
		{Exclude: []string{"alpha_search"}, ExcludeModels: []string{astra}},
	}}
	if oauthOffersModel("codex", astra, rule) || !oauthOffersModel("codex", other, rule) {
		t.Fatal("OAuth catalog joined generation and model from different routes")
	}
	key := store.ModelSupplier{ID: "key", Provider: "codex", Enabled: true, Models: []string{astra, other}, Rule: rule}
	eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{{ID: key.ID, ConcurrentLimit: 7}}}}
	for _, tc := range []struct {
		model              string
		features, declared []string
		wantRule           int
	}{
		{astra, []string{"alpha_search"}, nil, 1},
		{astra, []string{"alpha_weather"}, nil, 1},
		{astra, nil, nil, 0},
		{astra, []string{"responses"}, []string{"web_search"}, 0},
		{other, []string{"alpha_search"}, nil, 1},
		{other, []string{"responses"}, nil, 2},
	} {
		f, ok := (simulateSupplierInput{Features: tc.features, Declared: tc.declared}).facts("codex")
		if !ok {
			t.Fatalf("invalid case: %+v", tc)
		}
		for _, oauth := range []bool{false, true} {
			key.OAuth = oauth
			preview := (&Server{}).previewSuppliers(tc.model, f, []store.ModelSupplier{key}, false)
			if len(preview) != 1 || preview[0].Eligible != (tc.wantRule > 0) || preview[0].MatchedRule != tc.wantRule {
				t.Fatalf("bad preview for %+v, OAuth %t: %+v", tc, oauth, preview)
			}
			p := preparedAPIRequest{model: tc.model, features: f}
			sel, failure := p.mixedSelection(eligible, map[string]store.ModelSupplier{key.ID: key}, nil)
			if tc.wantRule == 0 {
				if failure == nil || failure.Code != "upstream_feature_unavailable" {
					t.Fatalf("unexpected match for %+v, OAuth %t: %+v", tc, oauth, sel)
				}
			} else if failure != nil || len(sel.pools) != 1 || len(sel.pools[0]) != 1 || sel.limits[key.ID] != 7 {
				t.Fatalf("unexpected selection for %+v, OAuth %t: %+v, %v", tc, oauth, sel, failure)
			}
		}
	}
}

func TestSupplierRoutePolicyRequiresOneCompleteMatch(t *testing.T) {
	f := feature.Facts{Present: map[string]bool{"responses": true, "input_audio": true, "video_read": true}}
	v := store.ModelSupplier{ID: "key", Models: []string{"m"}, Enabled: true, Rule: feature.Rule{Routes: []feature.Rule{
		{Only: []string{"input_audio"}, Policy: "strict"},
		{Only: []string{"video_read"}, Policy: "fallback"},
	}}}
	p := preparedAPIRequest{model: "m", features: f}
	eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
		{ID: v.ID, ConcurrentLimit: 2}, {ID: "official", ConcurrentLimit: 1},
	}}}
	choose := func() mixedSelection {
		t.Helper()
		sel, failure := p.mixedSelection(eligible, map[string]store.ModelSupplier{v.ID: v}, nil)
		if failure != nil {
			t.Fatal(failure)
		}
		return sel
	}
	if _, failure := p.mixedSelection(eligible, map[string]store.ModelSupplier{v.ID: v}, nil); failure == nil {
		t.Fatal("two alternatives combined to satisfy a protected compound request")
	}
	v.Rule.Routes = append(v.Rule.Routes, feature.Rule{Only: []string{"input_audio", "video_read"}})
	if sel := choose(); len(sel.pools) != 1 || len(sel.pools[0]) != 1 || sel.pools[0][0].reason != "strict" || sel.executionID(v.ID) != v.ID {
		t.Fatalf("multiple routes duplicated the strict candidate: %+v", sel)
	}
	v.Rule.Routes[0].OnlyModels = []string{"other"}
	if sel := choose(); len(sel.pools) != 2 || sel.pools[0][0].reason != "preferred" || sel.pools[1][0].reason != "fallback" {
		t.Fatalf("another model reserved a strict rule: %+v", sel)
	}
	v.OAuth = true
	v.Rule.Routes[0] = feature.Rule{}
	if got := (&Server{}).previewSuppliers("m", f, []store.ModelSupplier{v}, false); len(got) != 1 || !got[0].Eligible || got[0].MatchedRule != 2 {
		t.Fatalf("a fallback hid a preferred OAuth route: %+v", got)
	}
}

func TestSupplierRouteFormatStaysWithModel(t *testing.T) {
	const model = config.AntigravityPublicModel
	native, compatible := feature.GeminiNative, feature.GeminiResponses
	v := store.ModelSupplier{ID: "key", Provider: "antigravity", Enabled: true, Models: []string{model}, Rule: feature.Rule{Routes: []feature.Rule{
		{GeminiFormats: []string{native}, ExcludeModels: []string{model}, Only: []string{"stream"}, Policy: "strict"},
		{GeminiFormats: []string{compatible}},
		{GeminiFormats: []string{compatible}, Only: []string{"stream"}},
	}}}
	if !slices.Equal(supplierGeminiFormats(v.Rule), []string{native, compatible}) || offersGeminiModel(v, model, native) ||
		!offersGeminiModel(v, model, compatible) || oauthOffersFormat(v.Provider, model, v.Rule, native) {
		t.Fatal("Gemini catalog combined formats across routes or repeated discovery")
	}
	for _, format := range []string{native, compatible} {
		f, _ := (simulateSupplierInput{GeminiFormat: format, Features: []string{"stream"}}).facts("antigravity")
		got := (&Server{}).previewSuppliers(model, f, []store.ModelSupplier{v, {ID: "official", OAuth: true, Enabled: true, Models: v.Models}}, false)
		if len(got) != 2 || got[0].Eligible != (format == compatible) || !got[1].Eligible {
			t.Fatalf("unexpected %s preview: %+v", format, got)
		}
	}
}
