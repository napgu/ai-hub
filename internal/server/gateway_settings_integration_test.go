//go:build integration

package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGatewayMaintenancePostgresIntegration(t *testing.T) {
	f := newAlphaSearchHTTPFixture(t)
	const settings = "/admin/gateway-settings"
	assertStatus := func(enabled bool) {
		t.Helper()
		w := f.send(t, "GET", "/public/gateway-status", nil, "", 200)
		body := invitationResponse(t, w)
		if len(body) != 1 || body["enabled"] != enabled || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("public status = %s, %v", w.Body, w.Header())
		}
		if admin := invitationResponse(t, f.send(t, "GET", settings, nil, f.cookie, 200)); admin["enabled"] != enabled || admin["revision"] == nil {
			t.Fatalf("owner status = %v", admin)
		}
	}
	assertStatus(true)
	disable := map[string]any{"enabled": false, "revision": 1}
	f.send(t, "PUT", settings, disable, f.cookie, 200)
	f.send(t, "PUT", settings, disable, f.cookie, 409)
	assertStatus(false)
	for _, path := range []string{"/healthz", "/readyz", "/admin/usage/global"} {
		f.send(t, "GET", path, nil, f.cookie, 200)
	}
	post := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(`{"model":"`+searchTestDeniedModel+`"}`))
		r.Header.Set("Authorization", "Bearer "+f.token)
		r.Header.Set("Content-Type", "application/json")
		return serveSite(f.s, r)
	}
	for _, path := range []string{"/v1/alpha/search", "/v1/images/generations", "/v1/images/edits"} {
		if w := post(path); w.Code != 503 || !strings.Contains(w.Body.String(), "gateway_maintenance") {
			t.Fatalf("disabled %s: %d %s", path, w.Code, w.Body)
		}
	}
	var untouched bool
	if err := f.s.store.DB().QueryRowContext(t.Context(), `SELECT
		NOT EXISTS (SELECT FROM usage_requests) AND NOT EXISTS (SELECT FROM quota_reservations)
		AND NOT EXISTS (SELECT FROM billing_reservations) AND NOT EXISTS (SELECT FROM concurrency_leases)
		AND NOT EXISTS (SELECT FROM billing_ledger_entries WHERE entry_type='usage_charge')`).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("blocked request affected usage, quota or billing: %v", err)
	}
	f.send(t, "PUT", settings, map[string]any{"enabled": true, "revision": 2}, f.cookie, 200)
	assertStatus(true)
	// A legitimate key again reaches normal authorization, with no upstream required.
	if w := post("/v1/alpha/search"); w.Code != 403 || !strings.Contains(w.Body.String(), "model_not_allowed") {
		t.Fatalf("reopened: %d %s", w.Code, w.Body)
	}
}
