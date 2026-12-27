package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/store"
)

type fakeGatewayRuntime struct {
	settings store.GatewayRuntimeSettings
	err      error
	writes   []store.SetGatewayRuntimeSettingsParams
}

func (f *fakeGatewayRuntime) GatewayRuntimeGroup(_ context.Context, group string) (json.RawMessage, error) {
	if group == "connect" {
		return f.settings.Connect, f.err
	}
	return f.settings.Gemini, f.err
}
func (f *fakeGatewayRuntime) GatewayRuntimeSettings(context.Context) (store.GatewayRuntimeSettings, error) {
	return f.settings, f.err
}
func (f *fakeGatewayRuntime) SetGatewayRuntimeSettings(_ context.Context, p store.SetGatewayRuntimeSettingsParams) (store.GatewayRuntimeSettings, error) {
	f.writes = append(f.writes, p)
	return f.settings, f.err
}

func TestGatewayRuntimeOwnerAPI(t *testing.T) {
	const valid = `{"revision":1,"overrides":{"key_concurrent":3,"user_concurrent":null,"global_concurrent":16}}`
	now := time.Now()
	for _, tc := range []struct {
		name, method, role, group, body string
		status                          int
	}{
		{"anonymous", "GET", "", "", "", 401},
		{"read member", "GET", "member", "", "", 403},
		{"write member", "PUT", "member", "limits", valid, 403},
		{"origin", "PUT", "owner", "limits", valid, 403},
		{"verification", "PUT", "owner", "limits", valid, 403},
		{"other group", "PUT", "owner", "secrets", valid, 404},
		{"query", "PUT", "owner", "limits?a=1", valid, 400},
		{"too large", "PUT", "owner", "limits", valid + strings.Repeat(" ", 64<<10), 413},
		{"invalid revision", "PUT", "owner", "limits", strings.Replace(valid, ":1,", ":0,", 1), 400},
		{"omitted field", "PUT", "owner", "limits", strings.Replace(valid, `"user_concurrent":null,`, "", 1), 400},
		{"case folded", "PUT", "owner", "limits", strings.Replace(valid, "key_", "Key_", 1), 400},
		{"out of range", "PUT", "owner", "limits", strings.Replace(valid, ":3,", ":2147483648,", 1), 400},
		{"wrong group", "PUT", "owner", "gemini", valid, 400},
		{"negative", "PUT", "owner", "limits", strings.Replace(valid, ":3,", ":-1,", 1), 400},
		{"duplicate", "PUT", "owner", "limits", strings.Replace(valid, ":3,", `:3,"key_concurrent":4,`, 1), 400},
		{"reserved", "PUT", "owner", "connect", `{"revision":1,"overrides":{"connect_apps":{"thirdparty_s":"app"}}}`, 400},
		{"repeated ID", "PUT", "owner", "connect", `{"revision":1,"overrides":{"connect_apps":{"a":"app","\\u0061":"app2"}}}`, 400},
		{"wrong model", "PUT", "owner", "gemini", `{"revision":1,"overrides":{"gemini_models":["gemini-unknown"]}}`, 400},
		{"stale", "PUT", "owner", "limits", valid, 409},
		{"save", "PUT", "owner", "limits", valid, 200},
		{"unavailable", "GET", "owner", "", "", 500},
		{"read", "GET", "owner", "", "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verified := &now
			if tc.name == "verification" {
				verified = nil
			}
			s, _ := newBillingSourceTestServer(t, tc.role, verified)
			repo := &fakeGatewayRuntime{}
			s.gatewayRuntimeRepo = repo
			if tc.name == "stale" {
				repo.err = store.ErrConflict
			}
			if tc.name == "unavailable" {
				repo.err = errors.New("database unavailable")
			}
			path := "/admin/gateway-runtime"
			if tc.group != "" {
				path += "/" + tc.group
			}
			req := siteTestRequest(t, tc.method, path, []byte(tc.body), tc.role != "")
			if tc.name == "origin" {
				req.Header.Set("Origin", "https://other.example")
			}
			w := serveSite(s, req)
			if w.Code != tc.status {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if tc.name == "save" || tc.name == "stale" {
				if len(repo.writes) != 1 {
					t.Fatal("missing write")
				}
				p := repo.writes[0]
				if p.ActorUserID != "self-1" || p.ActorSessionID != "session-1" || p.RequestID == "" || p.Group != "limits" || p.Revision != 1 {
					t.Fatal("wrong actor, revision or group")
				}
			} else if len(repo.writes) > 0 {
				t.Fatal("unexpected write")
			}
		})
	}
}

func TestGatewayRuntimeRedactsInvalidDeploymentListsAndIsolatesGroups(t *testing.T) {
	const secret = "cgk_v1_never_return_this"
	s := &Server{config: config.Config{DatabaseURL: secret, SidecarToken: secret, ResponsesWebSocketKeyIDs: []string{secret}, ResponsesWebSocketModels: []string{secret}}}
	rt := store.GatewayRuntimeSettings{Limits: json.RawMessage(`{"key_concurrent":10}`), WebSocket: json.RawMessage(`{"ws_enabled":true}`)}
	view := s.gatewayRuntimeView(rt)
	data, err := json.Marshal(view)
	if err != nil || strings.Contains(string(data), secret) || len(view.InvalidDefaults) != 2 || view.Errors["websocket"] == "" || *view.Overrides.KeyConcurrent != 10 {
		t.Fatal("invalid defaults exposed or unrelated group unavailable")
	}
	if _, err := s.gatewayRuntimeSnapshot(rt.WebSocket); err == nil {
		t.Fatal("activated unvalidated deployment lists")
	}
	rt.WebSocket = json.RawMessage(`{"ws_enabled":true,"ws_models":[],"ws_key_ids":[],"ws_idle_timeout":"90s"}`)
	view = s.gatewayRuntimeView(rt)
	if len(view.Errors) != 0 || len(view.InvalidDefaults) != 2 || *view.Overrides.WSIdleTimeout != "1m30s" {
		t.Fatal("valid repair failed")
	}
	for _, raw := range []string{
		`{"ws_max_connections":0}`, `{"ws_max_per_key":-2}`, `{"ws_idle_timeout":"0m"}`, `{"ws_models":["*"]}`,
		`{"ws_key_ids":["cgk_v1_never_return_this"]}`, `{"ws_key_ids":["00000000-0000-0000-0000-000000000000"]}`,
		`{"gemini_models":["gemini-3-flash","gemini-3-flash"]}`,
	} {
		var values runtimeValues
		c := s.config
		if json.Unmarshal([]byte(raw), &values) == nil && values.apply(&c) == nil {
			t.Errorf("accepted invalid runtime override: %s", raw)
		}
	}
}

func TestGatewayRuntimeRetiredSocketModelPreservesKeyRestriction(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	s := newResponsesWebSocketTestHarness(t).server
	rt := store.GatewayRuntimeSettings{WebSocket: json.RawMessage(`{"ws_enabled":true,"ws_models":["retired-model"],"ws_key_ids":["` + id + `"],"ws_max_per_key":2}`)}
	if _, err := s.gatewayRuntimeSnapshot(rt.WebSocket); err == nil {
		t.Fatal("retired model must block WebSocket admission until repaired")
	}
	view := s.gatewayRuntimeView(rt)
	if view.Errors["websocket"] == "" || !view.HiddenOverrides["ws_models"] || len(view.HiddenOverrides) != 1 ||
		view.Overrides.WSModels != nil || !slices.Equal(view.Overrides.WSKeyIDs, []string{id}) ||
		view.Overrides.WSMaxPerKey == nil || *view.Overrides.WSMaxPerKey != 2 {
		t.Fatal("retiring a model must redact only the model list")
	}
	rt.WebSocket = json.RawMessage(`{"ws_key_ids":["cgk_v1_never_return_this"],"ws_models":[]}`)
	view = s.gatewayRuntimeView(rt)
	if !view.HiddenOverrides["ws_key_ids"] || len(view.HiddenOverrides) != 1 ||
		view.Overrides.WSKeyIDs != nil || view.Overrides.WSModels == nil {
		t.Fatal("invalid Key list must be hidden without clearing model selection")
	}
}

func TestGatewayRuntimeAdmissionSnapshots(t *testing.T) {
	const model = "gemini-4-argon-high"
	h := newResponsesWebSocketTestHarness(t)
	s := h.server
	pricing, err := config.DefaultUsagePricing()
	if err != nil {
		t.Fatal(err)
	}
	s.config.UsagePricing = pricing
	s.config.AntigravityModelRoutes = map[string]string{"gemini-3-flash": "gemini-3-flash"}
	s.config.Limits.KeyConcurrent = 3
	repo := &fakeGatewaySettings{enabled: true, runtime: store.GatewayRuntimeSettings{
		Limits: json.RawMessage(`{"key_concurrent":8,"user_concurrent":9,"global_concurrent":18}`),
		Gemini: json.RawMessage(`{"gemini_models":["gemini-4-argon-high"]}`),
	}}
	s.gatewaySettingsRepo = repo
	r := httptest.NewRequest("GET", "/v1/models", nil)
	req := s.admitGatewayRequest(httptest.NewRecorder(), r)
	ctx := req.Context()
	override := 12
	custom := s.quotaLimits(ctx, store.APIKey{ConcurrentLimit: &override})
	if custom.KeyConcurrent != 12 || custom.UserConcurrent != 9 || custom.GlobalConcurrent != 18 {
		t.Fatalf("wrong limits %+v", custom)
	}
	if !s.configuredGeminiModel(ctx, model) || s.configuredGeminiModel(ctx, "gemini-3-flash") || !slices.Equal(s.supplierModels(ctx, store.UpstreamProviderAntigravity), []string{model}) {
		t.Fatal("supplier/model catalog ignored routes")
	}
	repo.runtime = store.GatewayRuntimeSettings{}
	next := s.admitGatewayRequest(httptest.NewRecorder(), req)
	if s.quotaLimits(ctx, store.APIKey{}).KeyConcurrent != 8 || s.quotaLimits(next.Context(), store.APIKey{}).KeyConcurrent != 3 ||
		s.configuredGeminiModel(next.Context(), model) || !s.configuredGeminiModel(ctx, model) {
		t.Fatal("reset leaked across snapshots")
	}
	repo.runtime.Gemini = json.RawMessage(`{"gemini_models":["gemini-retired"]}`)
	blocked := s.admitGatewayRequest(httptest.NewRecorder(), r)
	if blocked == nil || len(s.runtimeConfig(blocked.Context()).AntigravityModelRoutes) != 0 || s.gatewayRuntimeView(repo.runtime).Errors["gemini"] == "" {
		t.Fatal("a retired Gemini selection must block only Gemini and signal repair")
	}
	repo.runtime.Limits = json.RawMessage(`{"user_concurrent":0}`)
	w := httptest.NewRecorder()
	if s.admitGatewayRequest(w, r) != nil || w.Code != 503 {
		t.Fatal("invalid configuration did not block admission")
	}
}
