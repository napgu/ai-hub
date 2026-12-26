package server

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/feature"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestSupplierSelectionUsesOnlyAuthorizedRules(t *testing.T) {
	read := 0
	body := `{"input":"a","input":"b"}`
	req := preparedAPIRequest{endpoint: "responses", model: "m", body: &countingBody{replay: func() io.Reader {
		read++
		return strings.NewReader(body)
	}}}
	suppliers := map[string]store.ModelSupplier{
		"plain": {Enabled: true, Models: []string{"m"}},
		"video": {Enabled: false, Models: []string{"m"}, Rule: feature.Rule{Only: []string{"video_read"}, Policy: "strict"}},
	}
	platform := store.UpstreamLayerEligibility{Kind: store.LayerEligibilityPlatform, Accounts: []store.UpstreamAccountEligibility{
		{ID: "plain", ConcurrentLimit: 3}, {ID: "official", ConcurrentLimit: 2},
	}}
	seller := store.UpstreamLayerEligibility{Kind: store.LayerEligibilitySubscription, Accounts: []store.UpstreamAccountEligibility{
		{ID: "video", ConcurrentLimit: 1}, {ID: "seller-official", ConcurrentLimit: 1},
	}}
	sel, fail := req.mixedSelection([]store.UpstreamLayerEligibility{platform}, suppliers, nil)
	if fail != nil || len(sel.limits) != 2 || read != 0 || req.routeReason != "" {
		t.Fatalf("inaccessible rule affected default route: %+v, %v", sel, fail)
	}
	layers := []store.UpstreamLayerEligibility{seller, platform}
	if _, fail := req.mixedSelection(layers, suppliers, nil); fail == nil || fail.Code != "invalid_feature_request" {
		t.Fatal("accepted ambiguous JSON with rules enabled")
	}
	body = `{"tools":[{"type":"video_read"}]}`
	sel, fail = req.mixedSelection(layers, suppliers, []string{"plain"})
	if fail != nil || read != 2 || len(sel.limits) != 1 || sel.limits["official"] != 2 || sel.pools[0][0].layer != 1 {
		t.Fatalf("seller layer escaped its scope or bound the platform: %+v, %v", sel, fail)
	}
	if _, fail := req.mixedSelection(layers[:1], suppliers, nil); fail == nil || fail.Code != "upstream_feature_unavailable" {
		t.Fatal("disabled strict supplier opened an OAuth route")
	}
}

func TestSupplierSelectionCompoundProtection(t *testing.T) {
	f := feature.Facts{Present: map[string]bool{"input_audio": true}, Declared: map[string]bool{"video_read": true}}
	audio := feature.Rule{Only: []string{"input_audio"}, Policy: "fallback"}
	video := feature.Rule{Only: []string{"video_read"}, Exclude: []string{"input_audio"}, Policy: "strict"}
	both := feature.Rule{Only: []string{"input_audio", "video_read"}}
	var policy featurePolicy
	policy.include(audio, f)
	if policy.official() != "fallback" || policy.decision(audio, f) != "preferred" || policy.decision(feature.Rule{}, f) != "" {
		t.Fatal("incorrect fallback priority")
	}
	policy.include(video, f)
	if policy.official() != "" || policy.decision(audio, f) != "" || policy.decision(video, f) != "" || policy.decision(both, f) != "strict" {
		t.Fatal("partial support was accepted or strict protection was weakened")
	}
	both.Match = "used"
	if policy.decision(both, f) != "" {
		t.Fatal("a supplier ignoring declarations cannot satisfy a reserved declaration")
	}
}

func TestSupplierFeatureCatalogScope(t *testing.T) {
	for _, tc := range []struct {
		rule feature.Rule
		want bool
	}{
		{feature.Rule{}, true},
		{feature.Rule{Exclude: []string{"responses"}}, false},
		{feature.Rule{Only: []string{"alpha_search", "alpha_weather"}}, false},
		{feature.Rule{Only: []string{"responses_compact"}}, false},
		{feature.Rule{Only: []string{"images_generations", "images_edits"}}, false},
		{feature.Rule{Only: []string{"image_generation"}}, true},
		{feature.Rule{Only: []string{"alpha_search", "input_audio"}}, true},
	} {
		if offersResponses(tc.rule) != tc.want {
			t.Errorf("wrong discovery for %+v", tc.rule)
		}
	}
}

func TestImageSupplierEligibility(t *testing.T) {
	s := &Server{}
	s.config.SuppliersEnabled = true
	p := preparedAPIRequest{
		upstreamPath: gatewayproxy.ImagesEditsPath, endpoint: "images.edits", model: "gpt-image-2",
		body:     &countingBody{replay: func() io.Reader { t.Fatal("read multipart as JSON"); return nil }},
		features: feature.ImagesFacts("images.edits", false),
	}
	if !s.supportsMixedRequest(p, "codex") || s.supportsMixedRequest(p, "anthropic") || s.supportsMixedRequest(p, "antigravity") {
		t.Fatal("Images must use only the Codex supplier pool")
	}
	value := store.ModelSupplier{Provider: "codex", Enabled: true, Models: []string{p.model}}
	if p.acceptsSupplier(value) || offersImages(value.Rule) {
		t.Fatal("supplier with empty rule advertised or accepted Images")
	}
	value.Rule = feature.Rule{Only: []string{"images_edits"}, Policy: "fallback"}
	if !p.acceptsSupplier(value) || !offersImages(value.Rule) {
		t.Fatal("explicitly supported image route rejected")
	}
	eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
		{ID: "supplier", ConcurrentLimit: 1}, {ID: "official", ConcurrentLimit: 2},
	}}}
	selected, failure := p.mixedSelection(eligible, map[string]store.ModelSupplier{"supplier": value}, nil)
	if failure != nil || len(selected.pools) != 2 || selected.pools[0][0].reason != "preferred" || selected.pools[1][0].reason != "fallback" {
		t.Fatalf("image fallback selection: %+v, %v", selected, failure)
	}
	value.OwnQuota = true
	if p.acceptsSupplier(value) {
		t.Fatal("accepted seller quota loopback")
	}
	value.OwnQuota, value.Provider = false, "anthropic"
	if p.acceptsSupplier(value) {
		t.Fatal("accepted non-Codex provider")
	}
}

func TestSupplierResourcesKeepIsolatedOwner(t *testing.T) {
	var rt supplierRuntime
	now := time.Now()
	file := feature.Facts{Stateful: true, Resources: []string{"file_id:private-file"}}
	resume := feature.Facts{Stateful: true, PreviousResponseID: "private-id"}
	pool := func() map[string]int { return map[string]int{"a": 1, "b": 2} }
	if rt.pinResources(file, "codex", "scope", pool(), now) || !rt.pinResources(file, "codex", "scope", map[string]int{"a": 1}, now) {
		t.Fatal("initial file use requires an unambiguous target")
	}
	if rt.pinResources(file, "codex", "scope", map[string]int{"b": 2}, now) {
		t.Fatal("two simultaneous first uses can reach different accounts")
	}
	rt.rememberResources(file, "codex", "scope", "a", "private-id", now)
	for key := range rt.resources.entries {
		if strings.Contains(key, "private") || strings.Contains(key, "scope") {
			t.Fatal("stored raw resource information")
		}
	}
	rt.dropIdleLocked("a")
	for _, f := range []feature.Facts{file, resume} {
		limits := pool()
		if !rt.pinResources(f, "codex", "scope", limits, now) || len(limits) != 1 || limits["a"] != 1 {
			t.Fatal("failed to restrict dispatch to owner")
		}
		if rt.pinResources(f, "codex", "scope", map[string]int{"b": 2}, now) ||
			rt.pinResources(f, "codex", "other", pool(), now) || rt.pinResources(f, "other", "scope", pool(), now) {
			t.Fatal("routed across credential or API key scope")
		}
	}
	rt.rememberResources(feature.Facts{}, "codex", "scope", "b", "other-id", now)
	file.PreviousResponseID = "other-id"
	if rt.pinResources(file, "codex", "scope", pool(), now) {
		t.Fatal("accepted conflicting resource owners")
	}
	rt.rememberResources(feature.Facts{}, "codex", "scope", "b", "private-id", now)
	if rt.pinResources(resume, "codex", "scope", pool(), now) {
		t.Fatal("accepted ambiguous response id")
	}
	later := now.Add(supplierStickyTTL)
	if rt.resources.active("codex", "scope", later) || rt.pinResources(resume, "codex", "scope", pool(), later) {
		t.Fatal("accepted expired affinity")
	}
}

func TestSupplierNativeEndpointPreviewMatchesDispatch(t *testing.T) {
	for _, tc := range []struct {
		provider, endpoint, raw, selectID, required string
	}{
		{"codex", "responses", `{"input":[{"type":"video_read_call","execution":"server"}]}`, "video_read_server", "video_read"},
		{"codex", "responses.compact", `{"input":"previous conversation"}`, "responses_compact", "responses_compact"},
		{"codex", "alpha.search", `{"commands":{"weather":[{"location":"test"}]}}`, "alpha_weather", "alpha_search"},
		{"codex", "images.generations", `{"prompt":"draw"}`, "images_generations", "images_generations"},
		{"codex", "images.edits", `{"prompt":"edit","images":[{"image_url":"data:image/png;base64,YQ=="}]}`, "images_edits", "images_edits"},
		{"anthropic", "messages", `{"thinking":{"type":"enabled"}}`, "thinking", "messages"},
		{"anthropic", "messages.count_tokens", `{"messages":[]}`, "count_tokens", "count_tokens"},
		{"antigravity", "gemini.generateContent", `{"contents":[{"parts":[{"text":"test"}]}]}`, "input_text", "generate_content"},
		{"antigravity", "gemini.streamGenerateContent", `{"contents":[]}`, "stream", "stream_generate_content"},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			preview, ok := (simulateSupplierInput{Features: []string{tc.selectID}}).facts(tc.provider)
			if !ok || !preview.Present[tc.required] {
				t.Fatalf("missing inferred preview feature %s", tc.required)
			}
			only := feature.Rule{Only: []string{tc.required}, Policy: "strict"}
			values := []store.ModelSupplier{
				{ID: "basic", Provider: tc.provider, Enabled: true, Models: []string{"m"}},
				{ID: "special", Provider: tc.provider, Enabled: true, Models: []string{"m"}, Rule: only},
			}
			results := (&Server{}).previewSuppliers("m", preview, values, false)
			if results[0].Eligible || !results[1].Eligible {
				t.Fatalf("preview candidates: %+v", results)
			}
			req := preparedAPIRequest{endpoint: tc.endpoint, model: "m", body: &countingBody{
				replay: func() io.Reader { return strings.NewReader(tc.raw) },
			}}
			switch tc.endpoint {
			case "alpha.search":
				req.upstreamPath = "/v1/alpha/search"
			case "responses.compact":
				req.upstreamPath = "/v1/responses/compact"
			case "images.generations":
				req.upstreamPath = gatewayproxy.ImagesGenerationsPath
			case "images.edits":
				req.upstreamPath = gatewayproxy.ImagesEditsPath
			}
			eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
				{ID: "basic", ConcurrentLimit: 1}, {ID: "special", ConcurrentLimit: 1}, {ID: "official", ConcurrentLimit: 1},
			}}}
			selection, failure := req.mixedSelection(eligible, map[string]store.ModelSupplier{"basic": values[0], "special": values[1]}, nil)
			if failure != nil || len(selection.limits) != 1 || selection.limits["special"] != 1 || !req.features.Present[tc.selectID] {
				t.Fatalf("live selection disagrees with preview: %+v, %v", selection, failure)
			}
		})
	}
}
