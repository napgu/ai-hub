package server

import (
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/feature"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestCombinationSelectsOneCompleteRequest(t *testing.T) {
	member := func(rule feature.Rule) store.ModelSupplier {
		return store.ModelSupplier{Enabled: true, Models: []string{"m", "other"}, Rule: rule,
			CombinationID: "group", CombinationEnabled: true, CombinationRevision: 3}
	}
	basic := member(feature.Rule{Only: []string{"responses"}, Exclude: []string{"video_read"}, OnlyModels: []string{"m"}})
	video := member(feature.Rule{Only: []string{"video_read"}, ExcludeModels: []string{"other"}})
	eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{{ID: "group", ConcurrentLimit: 2}}}}
	for _, tc := range []struct {
		name, model, endpoint, input, want string
	}{
		{"ordinary", "m", "responses", `{"input":"hello"}`, "basic"},
		{"video", "m", "responses", `{"tools":[{"type":"video_read"}]}`, "video"},
		{"endpoint gap", "m", "alpha.search", `{"commands":{"search_query":[]}}`, ""},
		{"outside rules", "other", "responses", `{"input":"hello"}`, ""},
		{"outside supported models", "unknown", "responses", `{"tools":[{"type":"video_read"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := preparedAPIRequest{endpoint: tc.endpoint, model: tc.model, combinationRevisions: map[string]int64{"group": 3},
				body: &countingBody{replay: func() io.Reader { return strings.NewReader(tc.input) }}}
			suppliers := map[string]store.ModelSupplier{"basic": basic, "video": video}
			sel, failure := req.mixedSelection(eligible, suppliers, nil)
			if tc.want == "" {
				if len(sel.limits) != 0 || failure == nil || failure.Code != "upstream_feature_unavailable" {
					t.Fatalf("unexpected routing through a coverage gap: %+v, %v", sel, failure)
				}
				return
			}
			if failure != nil || len(sel.pools) != 1 || len(sel.pools[0]) != 1 ||
				sel.pools[0][0].id != "group" || len(sel.limits) != 1 || sel.limits["group"] != 2 || sel.executionID("group") != tc.want {
				t.Fatalf("incorrect logical or physical choice: %+v, %v", sel, failure)
			}
			if c, err := sel.choose(t.Context(), nil, gatewayproxy.ForwardOptions{}, "group"); err != nil || c.id != "group" {
				t.Fatalf("soft affinity did not follow the combination: %+v, %v", c, err)
			}
			if _, failure := req.mixedSelection(eligible, suppliers, []string{tc.want}); failure == nil {
				t.Fatal("local hop re-entered the same credential")
			}
			req.combinationRevisions["group"]++
			if _, failure := req.mixedSelection(eligible, suppliers, nil); failure == nil {
				t.Fatal("changed membership bypassed admission")
			}
		})
	}
	p := preparedAPIRequest{model: "m", features: feature.Facts{Present: map[string]bool{"responses": true, "video_read": true}}}
	basic.Rule.Exclude = nil
	sel, failure := p.mixedSelection(eligible, map[string]store.ModelSupplier{"basic": basic, "video": video}, nil)
	if failure == nil || !slices.Equal(sel.conflicts, []string{"group"}) || len(sel.limits) != 0 {
		t.Fatalf("ambiguous members accepted: %+v", sel)
	}
}

func TestCombinationAffinityAndCooldown(t *testing.T) {
	now := time.Now()
	a := store.ModelSupplier{ID: "a", CombinationID: "group"}
	b := store.ModelSupplier{ID: "b", CombinationID: "group"}
	rt := supplierRuntime{
		slots:        map[string]map[string]supplierSlot{"group": {"first": {active: 1}}},
		memberActive: map[string]int{"a": 1},
	}
	if rt.supplierAvailableLocked(b, "second", 1, now) || !rt.supplierAvailableLocked(b, "first", 1, now) {
		t.Fatal("member used an independent conversation limit")
	}
	rt.releaseSupplier(a, "first", dropSupplierSlot, &gatewayproxy.Failure{Code: "supplier_rate_limited"})
	if rt.active("a") != 0 || rt.active("group") != 0 || rt.supplierAvailableLocked(a, "second", 1, now) || !rt.supplierAvailableLocked(b, "second", 1, now) {
		t.Fatal("rate limit or active count leaked across credentials")
	}
	rt.rememberResources(feature.Facts{}, "codex", "scope", "a", "response", now)
	state := feature.Facts{Stateful: true, PreviousResponseID: "response"}
	sel := mixedSelection{limits: map[string]int{"group": 1, "other": 1}, executors: map[string]store.ModelSupplier{"group": b}}
	if sel.pinResources(&rt, state, "codex", "scope", now) {
		t.Fatal("response owned by a different member was accepted")
	}
	sel.executors["group"] = a
	if !sel.pinResources(&rt, state, "codex", "scope", now) || len(sel.limits) != 1 || sel.limits["group"] != 1 {
		t.Fatal("resource pinning failed to retain just the original credential")
	}
}

func TestOAuthSelectionOnConvertedResponses(t *testing.T) {
	for _, tc := range []struct {
		model, endpoint string
	}{
		{"claude-haiku-5-5", "messages"},
		{"gemini-3.8-flash-high", "stream_generate_content"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			req := preparedAPIRequest{endpoint: "responses", model: tc.model, claude: strings.HasPrefix(tc.model, "claude-"),
				body: &countingBody{replay: func() io.Reader {
					return strings.NewReader(`{"input":"hello","stream":true,"reasoning":{"effort":"high"}}`)
				}}}
			eligible := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
				{ID: "denied", ConcurrentLimit: 2}, {ID: "preferred", ConcurrentLimit: 1}, {ID: "excluded", ConcurrentLimit: 1}, {ID: "default", ConcurrentLimit: 1},
			}}}
			values := map[string]store.ModelSupplier{
				"denied":    {OAuth: true, Enabled: true, Rule: feature.Rule{Only: []string{"thinking"}, ExcludeModels: []string{tc.model}, Policy: "strict"}},
				"preferred": {OAuth: true, Enabled: true, Rule: feature.Rule{Only: []string{tc.endpoint}, Policy: "fallback"}},
				"excluded":  {OAuth: true, Enabled: true, Rule: feature.Rule{Exclude: []string{"thinking"}}},
			}
			sel, failure := req.mixedSelection(eligible, values, nil)
			if failure != nil || len(sel.pools) != 2 || len(sel.limits) != 2 || sel.pools[0][0].id != "preferred" ||
				sel.pools[1][0].id != "default" || sel.pools[1][0].reason != "fallback" {
				t.Fatalf("provider-specific rules were bypassed: %+v, %v, features=%v", sel, failure, req.features.SafeIDs())
			}
		})
	}
}
