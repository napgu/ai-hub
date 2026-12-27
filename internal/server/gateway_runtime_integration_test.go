//go:build integration

package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestGatewayRuntimePostgresIntegration(t *testing.T) {
	f := newAlphaSearchHTTPFixture(t)
	const root = "/admin/gateway-runtime"
	const first, second = "gemini-3.8-flash-high", "gemini-4-argon-high"
	f.s.config.AntigravityModelRoutes = map[string]string{first: first}
	f.s.config.Limits.KeyConcurrent = 8
	f.s.config.Limits.UserConcurrent = 9
	f.s.config.ConnectApps = map[string]string{"reader": "阅读"}
	put := func(group string, revision int, overrides map[string]any, status int) {
		t.Helper()
		f.send(t, "PUT", root+"/"+group, map[string]any{"revision": revision, "overrides": overrides}, f.cookie, status)
	}
	get := func(path string) string {
		t.Helper()
		return f.send(t, "GET", path, nil, f.cookie, 200).Body.String()
	}
	api := func(method, path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+f.token)
		req.Header.Set("Content-Type", "application/json")
		w := serveSite(f.s, req)
		if w.Code != want {
			t.Fatalf("%s: want %d got %d %s", path, want, w.Code, w.Body)
		}
	}
	// The same live lease must be counted against each newly saved limit.
	if _, err := f.s.store.ReserveQuota(t.Context(), store.ReserveQuotaParams{RequestID: uuid.NewString(), UserID: f.owner.ID, APIKeyID: f.keyID}); err != nil {
		t.Fatal(err)
	}
	for i, field := range []string{"key_concurrent", "user_concurrent", "global_concurrent"} {
		settings := map[string]any{"key_concurrent": nil, "user_concurrent": nil, "global_concurrent": nil}
		settings[field] = 1
		put("limits", i+1, settings, 200)
		put("limits", i+1, settings, 409)
		api("GET", "/v1/models", "", 429)
	}
	// A fresh server inherits fields that were not saved, including a changed
	// deployment default. The independently versioned switch stays untouched.
	cfg := f.s.config
	cfg.Limits.UserConcurrent = 12
	var err error
	f.s, err = New(cfg, f.s.store, f.s.logger)
	if err != nil {
		t.Fatal(err)
	}
	runtime := invitationResponse(t, f.send(t, "GET", root, nil, f.cookie, 200))
	values := runtime["overrides"].(map[string]any)
	if values["global_concurrent"] != float64(1) || values["user_concurrent"] != nil || runtime["defaults"].(map[string]any)["user_concurrent"] != float64(12) {
		t.Fatal("settings did not survive restart")
	}
	if strings.Contains(get("/admin/gateway-settings"), "global_concurrent") || strings.TrimSpace(get("/public/gateway-status")) != `{"enabled":true}` {
		t.Fatal("switch response exposed overrides")
	}
	put("limits", 4, map[string]any{"key_concurrent": nil, "user_concurrent": nil, "global_concurrent": nil}, 200)

	checkModels := func(wantFirst, wantSecond bool) {
		t.Helper()
		body := get("/admin/model-catalog?scope=client_setup")
		if strings.Contains(body, first) != wantFirst || strings.Contains(body, second) != wantSecond {
			t.Fatal("unexpected client catalog", body)
		}
	}
	checkModels(true, false)
	put("gemini", 1, map[string]any{"gemini_models": []string{second}}, 200)
	checkModels(false, true)
	api("POST", "/v1beta/models/"+first+":generateContent", nativeGeminiText, 404)
	// This key is independently restricted to a Codex model.
	api("POST", "/v1beta/models/"+second+":generateContent", nativeGeminiText, 403)
	put("gemini", 2, map[string]any{"gemini_models": []string{}}, 200)
	checkModels(true, true)
	put("gemini", 3, map[string]any{"gemini_models": nil}, 200)
	checkModels(true, false)

	const info = "/api/connect/info?id=writer&name=Example"
	const confirm = "/api/connect/confirm"
	request := map[string]any{"id": "writer", "name": "Example", "user_id": f.owner.ID}
	f.send(t, "GET", info, nil, f.cookie, 403)
	put("connect", 1, map[string]any{"connect_apps": map[string]string{"writer": "写作"}}, 200)
	if !strings.Contains(get(info), `"official_name":"写作"`) {
		t.Fatal("preview omitted official name")
	}
	f.send(t, "POST", confirm, request, f.cookie, 200)
	if !strings.Contains(get("/admin/state"), `"app_official":true`) {
		t.Fatal("official app not marked")
	}
	put("connect", 2, map[string]any{"connect_apps": map[string]string{}}, 200)
	f.send(t, "POST", confirm, request, f.cookie, 403)
	if state := get("/admin/state"); strings.Contains(state, `"app_official":true`) || !strings.Contains(state, `"app_id":"writer"`) {
		t.Fatal("removed app must lose label but keep key")
	}
	put("connect", 3, map[string]any{"connect_apps": nil}, 200)
	get("/api/connect/info?id=reader&name=Reader")
}
