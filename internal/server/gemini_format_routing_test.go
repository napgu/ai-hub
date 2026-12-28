package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestGeminiFormatDefaultsAndFastPath(t *testing.T) {
	s := &Server{}
	s.config.SuppliersEnabled = true
	req := preparedAPIRequest{endpoint: "responses", upstreamPath: "/v1/responses", model: config.AntigravityPublicModel,
		body: &countingBody{replay: func() io.Reader { t.Fatal("legacy route parsed a request"); return nil }}}
	legacy := store.ModelSupplier{Provider: "antigravity", Enabled: true, Models: []string{req.model}}
	quota := store.ModelSupplier{Provider: "antigravity", Enabled: true, OwnQuota: true}
	values := map[string]store.ModelSupplier{"legacy": legacy, "quota": quota}
	eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
		{ID: "legacy", ConcurrentLimit: 1}, {ID: "quota", ConcurrentLimit: 1}, {ID: "official", ConcurrentLimit: 1},
	}}}
	if !s.supportsMixedRequest(req, "antigravity") || req.acceptsSupplier(legacy) || req.acceptsSupplier(quota) {
		t.Fatal("only opted-in Gemini keys can serve Responses")
	}
	sel, failure := req.mixedSelection(eligible, values, nil)
	if failure != nil || len(sel.limits) != 1 || sel.limits["official"] != 1 || req.features.GeminiFormat != feature.GeminiResponses {
		t.Fatalf("legacy Responses route changed: %+v, %v", sel, failure)
	}
	req.upstreamPath = "/v1/responses/compact"
	if s.supportsMixedRequest(req, "antigravity") {
		t.Fatal("enabled compact for Gemini")
	}
	req.endpoint, req.upstreamPath, req.gemini = "gemini.generateContent", "/v1beta/models/"+req.model+":generateContent", true
	sel, failure = req.mixedSelection(eligible, values, nil)
	if failure != nil || len(sel.limits) != 3 || req.features.GeminiFormat != feature.GeminiNative {
		t.Fatalf("legacy native route changed: %+v, %v", sel, failure)
	}
}

func TestGeminiFormatCombinationAndPolicy(t *testing.T) {
	const model = config.AntigravityPublicModel
	member := func(id, format string) store.ModelSupplier {
		return store.ModelSupplier{ID: id, Provider: "antigravity", Models: []string{model}, Enabled: true,
			CombinationID: "combo", CombinationEnabled: true, Rule: feature.Rule{GeminiFormats: []string{format}, Only: []string{"stream"}}}
	}
	native := member("native-key", feature.GeminiNative)
	native.Rule.Policy = "strict"
	responses := member("responses-key", feature.GeminiResponses)
	responses.Rule.Policy = "fallback"
	official := store.ModelSupplier{ID: "official", OAuth: true, Enabled: true, Models: []string{model}}
	blocked := official
	blocked.ID, blocked.Rule = "restricted", feature.Rule{GeminiFormats: []string{feature.GeminiNative}}
	values := map[string]store.ModelSupplier{native.ID: native, responses.ID: responses, blocked.ID: blocked}
	eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
		{ID: "combo", ConcurrentLimit: 1}, {ID: blocked.ID, ConcurrentLimit: 1}, {ID: official.ID, ConcurrentLimit: 1},
	}}}
	for _, tc := range []struct {
		format, endpoint, body, wantMember string
		fallback                           bool
	}{
		{"", "gemini.streamGenerateContent", `{"contents":[]}`, native.ID, false},
		{feature.GeminiResponses, "responses", `{"input":"hello","stream":true}`, responses.ID, true},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			f, ok := (simulateSupplierInput{GeminiFormat: tc.format, Features: []string{"stream"}}).facts("antigravity")
			if !ok {
				t.Fatal("valid format preview rejected")
			}
			preview := (&Server{}).previewSuppliers(model, f, []store.ModelSupplier{native, responses, blocked, official}, false)
			if len(preview) != 3 || !preview[0].Eligible || preview[0].MatchedID != tc.wantMember ||
				preview[1].Eligible || preview[2].Eligible != tc.fallback {
				t.Fatalf("wrong preview: %+v", preview)
			}
			req := preparedAPIRequest{endpoint: tc.endpoint, model: model,
				body: &countingBody{replay: func() io.Reader { return strings.NewReader(tc.body) }}}
			sel, failure := req.mixedSelection(eligible, values, nil)
			if failure != nil || sel.executionID("combo") != tc.wantMember || req.features.GeminiFormat != f.GeminiFormat ||
				sel.limits[blocked.ID] != 0 || (sel.limits[official.ID] > 0) != tc.fallback {
				t.Fatalf("live route disagrees with preview: %+v, %v", sel, failure)
			}
			if tc.fallback && (len(sel.pools) != 2 || sel.pools[1][0].reason != "fallback") {
				t.Fatalf("expected restricted official fallback: %+v", sel.pools)
			}
		})
	}
}

func TestGeminiModelAndFormatMustMatchSameAccount(t *testing.T) {
	const model = config.AntigravityPublicModel
	key := store.ModelSupplier{ID: "key", Provider: "antigravity", Models: []string{model}, Enabled: true,
		GeminiModels: store.GeminiModels{feature.GeminiResponses: {model: "gemini-3.8-flash"}},
		Rule:         feature.Rule{Only: []string{"stream"}, Policy: "strict"}}
	if offersGeminiModel(key, model, "") {
		t.Fatal("advertised model discovered only on a disabled interface")
	}
	key.Rule.GeminiFormats = []string{feature.GeminiNative, feature.GeminiResponses}
	if !offersGeminiModel(key, model, "") || offersGeminiModel(key, model, feature.GeminiNative) {
		t.Fatal("shared catalog and native seller catalog should differ")
	}
	f, _ := (simulateSupplierInput{Features: []string{"stream"}}).facts("antigravity")
	official := store.ModelSupplier{ID: "oauth", OAuth: true, Enabled: true, Models: []string{model}}
	preview := (&Server{}).previewSuppliers(model, f, []store.ModelSupplier{key, official}, false)
	if preview[0].Eligible || !preview[1].Eligible {
		t.Fatalf("missing native mapping reserved a strict route: %+v", preview)
	}
	req := preparedAPIRequest{model: model, features: f}
	eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
		{ID: key.ID, ConcurrentLimit: 1}, {ID: official.ID, ConcurrentLimit: 1},
	}}}
	sel, failure := req.mixedSelection(eligible, map[string]store.ModelSupplier{key.ID: key}, nil)
	if failure != nil || len(sel.limits) != 1 || sel.limits[official.ID] != 1 || req.acceptsSupplier(key) {
		t.Fatalf("wrong account for native request: %+v, %v", sel, failure)
	}
	for _, tc := range []struct{ provider, format string }{
		{"codex", "native"}, {"anthropic", "responses"}, {"antigravity", "chat"},
	} {
		if _, ok := (simulateSupplierInput{GeminiFormat: tc.format}).facts(tc.provider); ok {
			t.Fatalf("invalid format accepted: %+v", tc)
		}
	}
}

func TestGeminiSupplierOnlyIgnoresOAuth(t *testing.T) {
	const model = "gemini-4-carbon"
	official := store.ModelSupplier{ID: "oauth", OAuth: true, Enabled: true, Models: []string{model},
		Rule: feature.Rule{Only: []string{"generate_content"}, Policy: "strict"}}
	key := store.ModelSupplier{ID: "key", Enabled: true, Models: []string{model}}
	eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
		{ID: key.ID, ConcurrentLimit: 1}, {ID: official.ID, ConcurrentLimit: 1}, {ID: "unconfigured", ConcurrentLimit: 1},
	}}}
	s := &Server{}
	f, _ := (simulateSupplierInput{}).facts("antigravity")
	req := preparedAPIRequest{model: model, features: f, gemini: true}
	preview := s.previewSuppliers(model, f, []store.ModelSupplier{key, official}, false)
	if !preview[0].Eligible || preview[1].Eligible || oauthOffersModel("antigravity", model, official.Rule) {
		t.Fatalf("OAuth affected supplier-only catalog or preview: %+v", preview)
	}
	sel, failure := req.mixedSelection(eligible, map[string]store.ModelSupplier{official.ID: official, key.ID: key}, nil)
	if failure != nil || len(sel.limits) != 1 || sel.limits[key.ID] != 1 {
		t.Fatalf("OAuth affected supplier-only selection: %+v, %v", sel, failure)
	}
	if _, failed := req.mixedSelection(eligible, nil, nil); failed == nil {
		t.Fatal("supplier-only model fell back to unconfigured CPA")
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if _, failure, mixed := s.forwardMixed(httptest.NewRecorder(), r, &req, "antigravity", gatewayproxy.ForwardOptions{}, nil); !mixed || failure == nil {
		t.Fatal("disabled suppliers fell through to CPA")
	}
}
