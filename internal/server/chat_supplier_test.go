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

func TestChatSupplierProtection(t *testing.T) {
	f, _, _, err := feature.ExtractChat(strings.NewReader(`{"model":"gpt-test","messages":[{"role":"user","content":"Hi"}],"stream":true,"tools":[{"type":"function","function":{"name":"Run"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := preparedAPIRequest{
		model: "gpt-test", endpoint: "chat.completions", upstreamPath: gatewayproxy.ChatCompletionsPath,
		features: f, body: &countingBody{replay: func() io.Reader { t.Fatal("reread Chat body"); return nil }},
	}
	s := &Server{}
	s.config.SuppliersEnabled = true
	if !s.supportsMixedRequest(p, "codex") || s.supportsMixedRequest(p, "anthropic") || s.supportsMixedRequest(p, "antigravity") {
		t.Fatal("must evaluate only Codex supplier policies")
	}
	direct := store.ModelSupplier{ID: "direct", Enabled: true, Provider: "codex", Models: []string{p.model}}
	if p.acceptsSupplier(direct) {
		t.Fatal("unverified Chat transport accepted")
	}
	supplier := store.UpstreamAccountEligibility{ID: direct.ID, ConcurrentLimit: 2}
	official := store.UpstreamAccountEligibility{ID: "official", ConcurrentLimit: 1}
	layer := func(accounts ...store.UpstreamAccountEligibility) store.UpstreamLayerEligibility {
		return store.UpstreamLayerEligibility{Accounts: accounts}
	}
	onlyKey := layer(supplier)
	both := layer(supplier, official)
	values := map[string]store.ModelSupplier{direct.ID: direct}
	unavailable := func(l store.UpstreamLayerEligibility) {
		t.Helper()
		sel, failure := p.mixedSelection([]store.UpstreamLayerEligibility{l}, values, nil)
		if failure == nil || failure.Code != "upstream_feature_unavailable" || len(sel.limits) != 0 {
			t.Fatalf("expected capability rejection: %+v, %v", sel, failure)
		}
	}
	allowed := func(reason string, layer int, layers ...store.UpstreamLayerEligibility) {
		t.Helper()
		sel, failure := p.mixedSelection(layers, values, nil)
		if failure != nil || len(sel.pools) != 1 || len(sel.pools[0]) != 1 || len(sel.limits) != 1 ||
			sel.pools[0][0] != (mixedChoice{id: official.ID, layer: layer, reason: reason}) {
			t.Fatalf("unexpected Chat selection: %+v, %v", sel, failure)
		}
	}
	unavailable(onlyKey)
	allowed("official", 0, both)
	direct.OwnQuota = true
	if p.acceptsSupplier(direct) {
		t.Fatal("accepted a seller-quota loopback")
	}
	direct.OwnQuota = false
	direct.Rule = feature.Rule{Only: []string{"function:Run"}, Policy: "strict"}
	values[direct.ID] = direct
	unavailable(both)
	allowed("official", 0, layer(official))          // an unauthorized supplier cannot bind this layer
	allowed("official", 1, onlyKey, layer(official)) // rules never confer authority across layers
	direct.Enabled = false
	values[direct.ID] = direct
	unavailable(both)
	oauth := store.ModelSupplier{ID: official.ID, Enabled: true, OAuth: true, Rule: feature.Rule{Only: []string{"function:Run"}}}
	values[official.ID] = oauth
	allowed("strict", 0, both)
	direct.Rule.Policy = "fallback"
	values[direct.ID] = direct
	oauth.Rule = feature.Rule{Only: []string{"responses"}}
	values[official.ID] = oauth
	allowed("fallback", 0, both)
	oauth.Rule.Exclude = []string{"stream"}
	values[official.ID] = oauth
	unavailable(both)
	oauth.Rule = feature.Rule{Only: []string{"function:Run"}, Match: "used"}
	values[official.ID] = oauth
	unavailable(both)
}

func TestChatRetryOnlyBeforeExecution(t *testing.T) {
	var zero gatewayproxy.Result
	for _, tc := range []struct {
		code   string
		result gatewayproxy.Result
		want   bool
	}{
		{"upstream_access_protocol_unavailable", zero, true},
		{"upstream_allocation_unavailable", zero, true},
		{"upstream_concurrency_exceeded", zero, true},
		{"upstream_concurrency_exceeded", gatewayproxy.Result{UpstreamAccountID: "id"}, false},
		{"upstream_concurrency_exceeded", gatewayproxy.Result{FirstByteAt: time.Now()}, false},
		{"upstream_invalid_chat_response", gatewayproxy.Result{StatusCode: 200}, false},
		{"upstream_invalid_chat_response", zero, false},
		{"upstream_chat_request_failed", gatewayproxy.Result{StatusCode: 503}, false},
		{"upstream_timeout", zero, false},
		{"upstream_stream_error", gatewayproxy.Result{AbortStream: true}, false},
	} {
		if mixedRetryable(gatewayproxy.ChatCompletionsPath, tc.result, &gatewayproxy.Failure{Status: 502, Code: tc.code}) != tc.want {
			t.Errorf("retry %q with %+v, wanted %t", tc.code, tc.result, tc.want)
		}
	}
}
