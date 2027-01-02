package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

type fakeGatewaySettings struct {
	runtime store.GatewayRuntimeSettings
	enabled bool
	err     error
	writes  []store.SetGatewaySettingsParams
}

func (f *fakeGatewaySettings) GatewaySettings(context.Context) (store.GatewaySettings, error) {
	return store.GatewaySettings{Enabled: f.enabled, Revision: 1, Runtime: f.runtime}, f.err
}

func (f *fakeGatewaySettings) GatewayAdmission(ctx context.Context, socket bool) (store.GatewaySettings, error) {
	g, err := f.GatewaySettings(ctx)
	if !socket {
		g.Runtime.WebSocket = nil
	}
	return g, err
}

func (f *fakeGatewaySettings) SetGatewaySettings(_ context.Context, p store.SetGatewaySettingsParams) (store.GatewaySettings, error) {
	f.writes = append(f.writes, p)
	return store.GatewaySettings{Enabled: p.Enabled, Revision: p.Revision + 1}, f.err
}

func TestGatewayMaintenanceBlocksAPIAndProbes(t *testing.T) {
	h := newResponsesWebSocketTestHarness(t)
	settings := &fakeGatewaySettings{}
	h.server.gatewaySettingsRepo = settings
	for _, tc := range []struct{ method, path, format string }{
		{"GET", "/v1/models", "openai"},
		{"GET", "/v1/usage", "openai"},
		{"GET", "/v1/usage/me", "openai"},
		{"GET", "/api/usage/token/", "openai"},
		{"GET", "/dashboard/billing/usage", "openai"},
		{"GET", "/v1/dashboard/billing/subscription", "openai"},
		{"GET", "/v1/responses", "openai"},
		{"POST", "/v1/responses", "openai"},
		{"POST", "/v1/responses/compact", "openai"},
		{"POST", "/v1/alpha/search", "openai"},
		{"POST", "/v1/messages", "anthropic"},
		{"POST", "/v1/messages/count_tokens", "anthropic"},
		{"POST", "/v1beta/models/gemini-test:generateContent", "gemini"},
		{"POST", "/v1beta/models/gemini-test:streamGenerateContent?alt=sse", "gemini"},
		{"POST", "/v1/responses", "seller"},
	} {
		t.Run(tc.method+tc.path+tc.format, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
			want := []string{"网关维护中，停止服务"}
			switch tc.format {
			case "seller":
				r = r.WithContext(context.WithValue(r.Context(), sellerQuotaHopKey{}, sellerQuotaHop{}))
			case "gemini":
				r.Header.Set("X-Goog-Api-Key", h.apiKey)
				want = append(want, `"status":"UNAVAILABLE"`, `"code":503`)
			case "anthropic":
				r.Header.Set("X-Api-Key", h.apiKey)
				want = append(want, `"type":"api_error"`, `"code":"gateway_maintenance"`)
			default:
				r.Header.Set("Authorization", "Bearer "+h.apiKey)
				want = append(want, `"type":"server_error"`, `"code":"gateway_maintenance"`)
			}
			w := httptest.NewRecorder()
			h.handler.ServeHTTP(w, r)
			for _, part := range want {
				if w.Code != 503 || !strings.Contains(w.Body.String(), part) {
					t.Fatalf("expected %s in maintenance response, got %d %s", part, w.Code, w.Body)
				}
			}
		})
	}
	for _, handle := range []http.HandlerFunc{h.server.createModelIdentificationRun, h.server.saveModelSupplier, h.server.refreshModelSupplierModels} {
		w := httptest.NewRecorder()
		handle(w, httptest.NewRequest("POST", "/", nil))
		if w.Code != 503 || !strings.Contains(w.Body.String(), "gateway_maintenance") {
			t.Fatalf("active probe got %d %s", w.Code, w.Body)
		}
	}
	settings.err = errors.New("unavailable")
	w := serveSite(h.server, httptest.NewRequest("GET", "/v1/models", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "gateway_settings_unavailable") {
		t.Fatalf("unreadable switch: %d %s", w.Code, w.Body)
	}
	if len(h.database.queriesSnapshot()) != 0 || h.upstreamCalls.Load() != 0 {
		t.Fatal("blocked requests reached authentication, admission or upstream")
	}
}

func TestGatewaySettingsAccessAndValidation(t *testing.T) {
	now := time.Now()
	const valid = `{"enabled":false,"revision":1}`
	for _, tc := range []struct {
		name, method, role, body string
		status                   int
	}{
		{"no session", "GET", "", "", 401},
		{"read member", "GET", "member", "", 403},
		{"write member", "PUT", "member", valid, 403},
		{"verification", "PUT", "owner", valid, 403},
		{"origin", "PUT", "owner", valid, 403},
		{"missing", "PUT", "owner", `{"revision":1}`, 400},
		{"null", "PUT", "owner", `{"enabled":null,"revision":1}`, 400},
		{"duplicate", "PUT", "owner", `{"enabled":true,"enabled":false,"revision":1}`, 400},
		{"nonpositive", "PUT", "owner", `{"enabled":false,"revision":0}`, 400},
		{"unknown", "PUT", "owner", `{"enabled":true,"revision":1,"actor":"x"}`, 400},
		{"stale", "PUT", "owner", valid, 409},
		{"success", "PUT", "owner", valid, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verified := &now
			if tc.name == "verification" {
				verified = nil
			}
			s, _ := newBillingSourceTestServer(t, tc.role, verified)
			settings := &fakeGatewaySettings{enabled: true}
			if tc.name == "stale" {
				settings.err = store.ErrConflict
			}
			s.gatewaySettingsRepo = settings
			r := siteTestRequest(t, tc.method, "/admin/gateway-settings", []byte(tc.body), tc.role != "")
			if tc.name == "origin" {
				r.Header.Set("Origin", "https://other.example")
			}
			w := serveSite(s, r)
			if w.Code != tc.status {
				t.Fatalf("got %d %s", w.Code, w.Body)
			}
			switch tc.status {
			case 200:
				if len(settings.writes) != 1 || settings.writes[0].ActorUserID != "self-1" || settings.writes[0].ActorSessionID != "session-1" || settings.writes[0].Enabled || settings.writes[0].RequestID == "" {
					t.Fatalf("incorrect audit or switch parameters: %+v", settings.writes)
				}
			case 409:
				if !strings.Contains(w.Body.String(), "gateway_settings_conflict") {
					t.Fatal(w.Body)
				}
			default:
				if len(settings.writes) != 0 {
					t.Fatal("invalid request changed settings")
				}
			}
		})
	}
}
