package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestAlphaSearchOnlyAcceptsPost(t *testing.T) {
	h := newResponsesWebSocketTestHarness(t)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		r := httptest.NewRequest(method, "/v1/alpha/search", nil)
		w := httptest.NewRecorder()
		h.handler.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "POST" {
			t.Fatalf("%s returned %d, Allow=%q", method, w.Code, w.Header().Get("Allow"))
		}
	}
	if h.upstreamCalls.Load() != 0 || len(h.database.queriesSnapshot()) != 0 {
		t.Fatal("unsupported method triggered a database or upstream call")
	}
}

func TestAlphaSearchRejectionsBeforeForwarding(t *testing.T) {
	pricing, err := config.DefaultUsagePricing()
	if err != nil {
		t.Fatal(err)
	}
	const search = `{"model":"gpt-6-astra","commands":{"search_query":[{"q":"weather"}]}}`
	for _, tc := range []struct {
		name, body string
		status     int
		code       string
	}{
		{"missing bearer", search, 401, "invalid_api_key"},
		{"anthropic key", search, 401, "invalid_api_key"},
		{"invalid model", `{"input":{"model":"gpt-6-astra"}}`, 400, "model_required"},
		{"duplicate model", `{"model":"gpt-6-astra","model":"gpt-6-astra"}`, 400, "model_required"},
		{"invalid JSON", `{"model":"gpt-6-astra","commands":invalid}`, 400, "invalid_json"},
		{"duplicate session", `{"model":"gpt-6-astra","id":"one","ID":"two"}`, 400, "invalid_json"},
		{"invalid session", `{"model":"gpt-6-astra","id":"a\r\nb"}`, 400, "invalid_search_id"},
		{"long session", `{"model":"gpt-6-astra","id":"` + strings.Repeat("x", 4097) + `"}`, 400, "invalid_search_id"},
		{"stream", `{"model":"gpt-6-astra","stream":true}`, 400, "stream_not_supported"},
		{"duplicate stream", `{"model":"gpt-6-astra","stream":true,"stream":false}`, 400, "invalid_json"},
		{"invalid stream", `{"model":"gpt-6-astra","stream":"true"}`, 400, "invalid_json"},
		{"service tier", `{"model":"gpt-6-astra","service_tier":"fast"}`, 400, "service_tier_not_supported"},
		{"unpriced", `{"model":"gpt-unknown"}`, 400, "model_pricing_not_found"},
		{"internal governance", `{"model":"codex-auto-review"}`, 400, "model_provider_mismatch"},
		{"claude", `{"model":"claude-opus-5"}`, 400, "model_provider_mismatch"},
		{"gemini", `{"model":"gemini-3.8-flash-high"}`, 400, "model_provider_mismatch"},
		{"route to claude", `{"model":"alias-claude"}`, 400, "model_route_incompatible"},
		{"route to gemini", `{"model":"alias-gemini"}`, 400, "model_route_incompatible"},
		{"failed lookup", search, 503, "model_route_unavailable"},
		{"key disallows target", `{"model":"alias-codex"}`, 403, "model_not_allowed"},
		{"user disallows target", `{"model":"alias-codex"}`, 403, "model_not_allowed"},
		{"invalid project", search, 400, "invalid_project"},
		{"legacy pricing", search, 503, "alpha_search_pricing_unavailable"},
		{"CPA size limit", search, 413, "request_too_large"},
		{"chunked limit", search, 413, "request_too_large"},
		{"larger routed model", `{"model":"short"}`, 413, "request_too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newResponsesWebSocketTestHarness(t)
			h.server.config.BodyLimit = 64 << 20
			h.server.config.UsagePricing = pricing
			routes := &fakeModelRoutes{routes: map[string]string{"alias-claude": "claude-opus-5", "alias-gemini": "gemini-3.8-flash-high", "alias-codex": "gpt-6-astra", "short": "gpt-6-astra"}}
			h.server.modelRouteRepo = routes
			// Permit only authentication and model access reads, so unexpected
			// quota/billing activity also fails when an admission rolls back.
			db := &geminiAdmissionTestConnector{auth: h.database, model: "gpt-6-astra"}
			h.server.store = store.New(sql.OpenDB(db))
			t.Cleanup(func() { _ = h.server.store.Close() })
			r := httptest.NewRequest(http.MethodPost, "/v1/alpha/search", strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+h.apiKey)
			var wantBegins int64
			switch tc.name {
			case "missing bearer":
				r.Header.Del("Authorization")
			case "anthropic key":
				r.Header.Del("Authorization")
				r.Header.Set("X-Api-Key", h.apiKey)
			case "failed lookup":
				routes.err = errors.New("unavailable")
			case "key disallows target":
				db.keyAllowlist = `["alias-codex"]`
			case "user disallows target":
				db.keyAllowlist = `["gpt-6-astra"]`
				wantBegins = 1
			case "invalid project":
				r.Header["X-Codex-Project"] = []string{"one", "two"}
			case "legacy pricing":
				h.server.config.UsagePricing.SchemaVersion = config.PricingSchemaV1
			case "CPA size limit":
				r.ContentLength = (16 << 20) + 1
			case "chunked limit":
				h.server.config.BodyLimit = int64(len(tc.body) - 1)
				r.ContentLength = -1
			case "larger routed model":
				h.server.config.BodyLimit = int64(len(tc.body))
			}
			w := httptest.NewRecorder()
			h.handler.ServeHTTP(w, r)
			var result httpx.ErrorBody
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != tc.status || result.Error.Code != tc.code {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, tc.status, tc.code)
			}
			if h.upstreamCalls.Load() != 0 || len(h.server.spoolSlots) != 0 {
				t.Fatalf("upstream calls=%d, spool slots=%d", h.upstreamCalls.Load(), len(h.server.spoolSlots))
			}
			if tc.status != 401 && (db.begins.Load() != wantBegins || db.rollbacks.Load() != wantBegins || db.commits.Load() != 0 || db.writes.Load() != 0) {
				t.Fatalf("begins=%d rollbacks=%d commits=%d writes=%d", db.begins.Load(), db.rollbacks.Load(), db.commits.Load(), db.writes.Load())
			}
		})
	}
}
