package server

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestChatCompletionsRoutes(t *testing.T) {
	h := newResponsesWebSocketTestHarness(t)
	for _, path := range []string{"/v1/chat/completions", "/v1"} {
		for _, method := range []string{"GET", "HEAD", "POST"} {
			req := httptest.NewRequest(method, path, nil)
			w := httptest.NewRecorder()
			h.handler.ServeHTTP(w, req)
			if method == "POST" {
				if w.Code != 401 || !strings.Contains(w.Body.String(), "invalid_api_key") {
					t.Fatalf("%s did not require a bearer key: %d %s", path, w.Code, w.Body)
				}
			} else if w.Code != 405 || w.Header().Get("Allow") != "POST" {
				t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
			}
		}
	}
	for _, path := range []string{"/v1/", "/v1/chat", "/v1/chat/completions/", "/v1/completions"} {
		w := httptest.NewRecorder()
		h.handler.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != 405 {
			t.Fatalf("unexpected route for POST %s: %d", path, w.Code)
		}
	}
	if h.upstreamCalls.Load() != 0 {
		t.Fatal("unexpected upstream request")
	}
}

func TestChatCompletionsRejectedBeforeBilling(t *testing.T) {
	pricing, err := config.DefaultUsagePricing()
	if err != nil {
		t.Fatal(err)
	}
	const chat = `{"model":"alias","messages":[{"role":"user","content":"private-input"}]}`
	for _, tc := range []struct {
		name, body string
		status     int
		code       string
	}{
		{"query", chat, 400, "invalid_query"},
		{"form", chat, 415, "unsupported_media_type"},
		{"x-api-key", chat, 401, "invalid_api_key"},
		{"response body", `{"model":"alias","input":"private-input"}`, 400, "invalid_chat_request"},
		{"duplicate model", `{"model":"alias","model":"gpt-6-astra"}`, 400, "model_required"},
		{"stream mismatch", `{"model":"alias","messages":[{"role":"user","content":"hi"}],"stream_options":{"include_usage":true}}`, 400, "invalid_chat_request"},
		{"image", `{"model":"gpt-image-2"}`, 400, "model_provider_mismatch"},
		{"internal", `{"model":"codex-auto-review"}`, 400, "model_provider_mismatch"},
		{"claude", `{"model":"claude-opus-5"}`, 400, "model_provider_mismatch"},
		{"gemini", `{"model":"gemini-3.8-flash-high"}`, 400, "model_provider_mismatch"},
		{"routed to claude", chat, 400, "model_route_incompatible"},
		{"larger after routing", chat, 413, "request_too_large"},
		{"chunked limit", chat, 413, "request_too_large"},
		{"denied key", chat, 403, "model_not_allowed"},
		{"denied user", chat, 403, "model_not_allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newResponsesWebSocketTestHarness(t)
			s := h.server
			s.config.BodyLimit = 1 << 20
			s.config.UsagePricing = pricing
			routes := &fakeModelRoutes{routes: map[string]string{"alias": "gpt-6-astra"}}
			s.modelRouteRepo = routes
			db := &geminiAdmissionTestConnector{auth: h.database, model: "gpt-6-astra"}
			s.store = store.New(sql.OpenDB(db))
			t.Cleanup(func() { _ = s.store.Close() })
			req := httptest.NewRequest("POST", "/v1", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+h.apiKey)
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
			var begins int64
			switch tc.name {
			case "query":
				req.URL.RawQuery = "beta=true"
			case "form":
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			case "x-api-key":
				req.Header.Del("Authorization")
				req.Header.Set("X-Api-Key", h.apiKey)
			case "routed to claude":
				routes.routes["alias"] = "claude-opus-5"
			case "larger after routing":
				s.config.BodyLimit = int64(len(tc.body))
			case "chunked limit":
				req.ContentLength = -1
				s.config.BodyLimit = int64(len(tc.body) - 1)
			case "denied key":
				db.keyAllowlist = `["alias"]`
			case "denied user":
				db.keyAllowlist = `["gpt-6-astra"]`
				begins = 1
			}
			w := httptest.NewRecorder()
			h.handler.ServeHTTP(w, req)
			var result httpx.ErrorBody
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || w.Code != tc.status || result.Error.Code != tc.code || strings.Contains(w.Body.String(), "private-input") {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, tc.status, tc.code)
			}
			if h.upstreamCalls.Load() != 0 || len(s.spoolSlots) != 0 {
				t.Fatal("upstream dispatched or request spool not released")
			}
			if tc.status != 401 && (db.begins.Load() != begins || db.rollbacks.Load() != begins || db.commits.Load() != 0 || db.writes.Load() != 0) {
				t.Fatal("unexpected billing or quota mutation")
			}
		})
	}
}
