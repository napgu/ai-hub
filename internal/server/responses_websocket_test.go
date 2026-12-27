package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/config"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
)

func TestWebSocketRestrictedHandshake(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*config.Config, *http.Request)
		want   int
	}{
		{"key not enrolled", func(c *config.Config, _ *http.Request) { c.ResponsesWebSocketKeyIDs = []string{"another-key"} }, 426},
		{"no eligible model", func(c *config.Config, _ *http.Request) {
			c.ResponsesWebSocketModels = nil
			c.UsagePricing.Models = map[string]config.ModelPricing{"claude-test": {}}
		}, 426},
		{"mixed supplier policy", func(c *config.Config, _ *http.Request) { c.SuppliersEnabled = true }, 426},
		{"non-upgrade", func(_ *config.Config, r *http.Request) { r.Header.Del("Upgrade") }, 426},
		{"origin", func(_ *config.Config, r *http.Request) { r.Header.Set("Origin", "https://another.invalid") }, 403},
		{"query", func(_ *config.Config, r *http.Request) { r.URL.RawQuery = "key=other" }, 400},
		{"no connection slots", func(c *config.Config, _ *http.Request) { c.ResponsesWebSocketMaxPerKey = 0 }, 429},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newResponsesWebSocketTestHarness(t)
			cfg := &h.server.config
			cfg.ResponsesWebSockets = true
			cfg.UsagePricing.Models = map[string]config.ModelPricing{"gpt-test": {}}
			cfg.ResponsesWebSocketModels = []string{"gpt-test"}
			cfg.ResponsesWebSocketMaxConnections = 1
			cfg.ResponsesWebSocketMaxPerKey = 1
			req := httptest.NewRequest("GET", "/v1/responses", nil)
			req.Header.Set("Authorization", "Bearer "+h.apiKey)
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
			test.mutate(cfg, req)
			w := httptest.NewRecorder()
			h.handler.ServeHTTP(w, req)
			if w.Code != test.want || h.upstreamCalls.Load() != 0 {
				t.Fatalf("status=%d, calls=%d", w.Code, h.upstreamCalls.Load())
			}
		})
	}
}

func TestWebSocketInvalidPolicyDoesNotBlockHTTP(t *testing.T) {
	h := newResponsesWebSocketTestHarness(t)
	h.server.config.ResponsesWebSockets = true
	settings := &fakeGatewaySettings{enabled: true}
	settings.runtime.WebSocket = json.RawMessage(`{"ws_models":["retired-model"]}`)
	h.server.gatewaySettingsRepo = settings
	admit := h.server.requireAPIKey(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		method string
		want   int
	}{{"GET", 503}, {"POST", 204}} {
		req := httptest.NewRequest(tc.method, "/v1/responses", nil)
		req.Header.Set("Authorization", "Bearer "+h.apiKey)
		w := httptest.NewRecorder()
		admit.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s status=%d, want %d", tc.method, w.Code, tc.want)
		}
	}
}

func TestWebSocketModelScope(t *testing.T) {
	var cfg config.Config
	cfg.UsagePricing = config.UsagePricing{
		SchemaVersion: config.PricingSchemaV2,
		Models: map[string]config.ModelPricing{
			"gpt-first": {}, "gpt-new": {}, "claude-test": {}, config.AntigravityPublicModel: {},
			config.InternalGovernanceModel: {},
		},
	}
	for _, tc := range []struct {
		name          string
		ws, key, want []string
	}{
		{"all priced Codex text", nil, nil, []string{"gpt-first", "gpt-new"}},
		{"key narrows catalog", nil, []string{"gpt-new", config.DefaultImageModel}, []string{"gpt-new"}},
		{"key has no eligible model", nil, []string{"gpt-unknown", "claude-test", config.DefaultImageModel}, nil},
		{"explicit selection", []string{"gpt-first"}, nil, []string{"gpt-first"}},
		{"no overlap", []string{"gpt-first"}, []string{"gpt-new"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.ResponsesWebSocketModels = tc.ws
			want := make(map[string]struct{})
			for _, model := range tc.want {
				want[model] = struct{}{}
			}
			if got := socketModelsForKey(&cfg, tc.key); !maps.Equal(got, want) {
				t.Fatalf("preflight models = %v, want %v", got, want)
			}
		})
	}
	cfg.ResponsesWebSocketModels = nil
	for _, model := range []string{"gpt-unknown", config.DefaultImageModel, config.InternalGovernanceModel, "claude-test", config.AntigravityPublicModel} {
		if socketModelAllowed(&cfg, model) {
			t.Errorf("turn allowed ineligible model %q", model)
		}
	}
}

func TestWebSocketClaimAuthentication(t *testing.T) {
	s := Server{config: config.Config{SidecarToken: "sidecar"}, allocations: gatewayproxy.NewAllocationLedger()}
	const valid = `{"connection_id":"x","request_id":"y","model":"m","user_id":"z","affinity":"a","generate":false}`
	for _, test := range []struct {
		body, auth string
		want       int
	}{
		{valid, "wrong", 401},
		{valid, "sidecar", 409},
		{strings.Replace(valid, "false", "null", 1), "sidecar", 400},
		{strings.Replace(valid, "false", `false,"generate":true`, 1), "sidecar", 400},
		{strings.Replace(valid, "false", `false,"Token":"extra"`, 1), "sidecar", 400},
	} {
		req := httptest.NewRequest(http.MethodPost, "/internal/upstream-accounts/ws-claim", strings.NewReader(test.body))
		req.Header.Set("Authorization", "Bearer "+test.auth)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.claimWebSocket(w, req)
		if w.Code != test.want {
			t.Fatalf("claim status=%d, want %d", w.Code, test.want)
		}
	}
}

func TestWebSocketInterruptCannotStartGeneration(t *testing.T) {
	x := wsExchange{turn: wsTurn{responseID: "resp_current"}}
	for _, body := range []string{
		`{"type":"response.create"}`,
		`{"type":"response.create","Type":"response.interrupt"}`,
		`{"type":"response.interrupt","type":"response.create"}`,
		`{"type":"response.interrupt","input":"new"}`,
		`{"type":"response.interrupt","response_id":"resp_other"}`,
		`{"type":"response.interrupt","mode":"unrecognized"}`,
	} {
		if x.interrupt([]byte(body)) != nil {
			t.Errorf("unexpected control frame: %s", body)
		}
	}
	for _, body := range []string{`{"type":"response.interrupt"}`, `{"type":"response.interrupt","response_id":"resp_current","mode":"discard_partial_items"}`} {
		if x.interrupt([]byte(body)) == nil {
			t.Errorf("valid interrupt rejected: %s", body)
		}
	}
}
