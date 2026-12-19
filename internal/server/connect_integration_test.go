//go:build integration

package server

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnectHTTPAuthorization(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	f.s.config.KeyPepper = []byte(strings.Repeat("k", 32))
	f.s.config.APIKeyEncryptionKey = []byte(strings.Repeat("e", 32))
	f.s.config.ConnectApps = map[string]string{"writer": "写作助手"}
	const info = "/api/connect/info?id=writer&name=New"
	const confirm = "/api/connect/confirm"
	const exchange = "/api/connect/exchange"
	f.send(t, "GET", info, nil, "", 401)
	f.send(t, "GET", "/api/connect/info?id=unknown&name=writer", nil, f.cookie, 403)
	f.send(t, "GET", "/api/connect/info?id=thirdparty_&name=writer", nil, f.cookie, 400)
	third := invitationResponse(t, f.send(t, "GET", "/api/connect/info?id=thirdparty_writer&name=writer", nil, f.cookie, 200))
	if third["official"] != false || third["key"] != nil {
		t.Fatal("unexpected third-party identity")
	}
	before := invitationResponse(t, f.send(t, "GET", info, nil, f.cookie, 200))
	if before["official"] != true || before["official_name"] != "写作助手" || before["name"] != "New" || before["key"] != nil || before["user_id"] != f.owner.ID {
		t.Fatal("official name or owner missing")
	}

	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	request := map[string]any{"id": "writer", "name": "New", "user_id": f.owner.ID, "code_challenge": challenge}
	f.send(t, "POST", confirm, request, "", 401)
	_, _, otherCookie := profileHTTPMember(t, f, "other-user")
	f.send(t, "POST", confirm, request, otherCookie, 409)
	for _, tc := range []struct {
		field  string
		value  any
		status int
	}{{"id", "unknown", 403}, {"name", "", 400}, {"code_challenge", "invalid", 400}, {"expires_days", 366, 400}} {
		old := request[tc.field]
		request[tc.field] = tc.value
		f.send(t, "POST", confirm, request, f.cookie, tc.status)
		request[tc.field] = old
	}
	if keys, err := f.s.store.ListAPIKeys(t.Context(), f.owner.ID); err != nil || len(keys) != 0 {
		t.Fatal("preview or failed request modified keys")
	}
	issue := func() string {
		t.Helper()
		res := f.send(t, "POST", confirm, request, f.cookie, 200)
		body := invitationResponse(t, res)
		if body["expires_in"] != float64(3600) || body["api_key"] != nil || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("invalid authorization response")
		}
		return body["code"].(string)
	}
	redeem := func(code, proof string, status int) map[string]any {
		t.Helper()
		res := f.send(t, "POST", exchange, map[string]string{"code": code, "code_verifier": proof}, "", status)
		if res.Header().Get("Cache-Control") != "no-store" || res.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("unexpected exchange cache or CORS policy")
		}
		return invitationResponse(t, res)
	}
	checkBearer := func(token string, want int) {
		t.Helper()
		// GET reaches the existing upgrade-required handler only after bearer authentication.
		req := httptest.NewRequest("GET", "/v1/responses", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		f.s.Handler().ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("bearer status %d, want %d", res.Code, want)
		}
	}

	code := issue()
	redeem(code, "", 410)
	redeem(code, strings.Repeat("x", 43), 410)
	first := redeem(code, verifier, 200)
	redeem(code, verifier, 410)
	if first["app_id"] != "writer" || first["app_name"] != "New" || first["base_url"] != "https://gateway.example/v1" || first["expires_at"] != nil {
		t.Fatal("invalid connection configuration")
	}
	token := first["api_key"].(string)
	checkBearer(token, 426)
	state := invitationResponse(t, f.send(t, "GET", "/admin/state", nil, f.cookie, 200))
	key := state["api_keys"].([]any)[0].(map[string]any)
	if key["app_id"] != "writer" || key["app_official"] != true || len(key["model_allowlist"].([]any)) != 0 {
		t.Fatal("missing app metadata or extra model restrictions")
	}
	path := "/admin/api-keys/" + key["id"].(string)
	f.send(t, "PUT", path+"/expiry", map[string]int{"expires_days": 7}, f.cookie, 200)
	request["expected_key_id"] = key["id"]
	request["name"] = "Renamed"
	delete(request, "code_challenge") // Manual handoff
	reused := redeem(issue(), "", 200)
	if reused["api_key"] != token || reused["app_name"] != "Renamed" || reused["expires_at"] == nil {
		t.Fatal("reuse must keep the key and expiry")
	}
	request["reset_expiry"] = true
	request["expires_days"] = 0
	if renewed := redeem(issue(), "", 200); renewed["api_key"] != token || renewed["expires_at"] != nil {
		t.Fatal("reset should only change the expiry")
	}
	preview := f.send(t, "GET", info, nil, f.cookie, 200)
	if strings.Contains(preview.Body.String(), token) || invitationResponse(t, preview)["key"].(map[string]any)["name"] != "Renamed" {
		t.Fatal("preview must not expose or change the key")
	}
	pending := issue()
	f.send(t, "DELETE", path, nil, f.cookie, 200)
	checkBearer(token, 401)
	redeem(pending, "", 410)
	// A page that was opened before revocation cannot bring the grant back.
	f.send(t, "POST", confirm, request, f.cookie, 409)
	delete(request, "expected_key_id")
	if redeem(issue(), "", 200)["api_key"] == token {
		t.Fatal("revocation must be permanent")
	}
	request["expected_key_id"] = key["id"]
	f.send(t, "POST", confirm, request, f.cookie, 409)
	f.enableRecentVerification(t, f.cookie)
	if _, err := f.s.store.DB().ExecContext(t.Context(), "UPDATE sessions SET recently_verified_at=NULL WHERE user_id=$1", f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if res := f.send(t, "POST", confirm, request, f.cookie, 403); !strings.Contains(res.Body.String(), "recent_identity_verification_required") {
		t.Fatal("confirmation omitted user verification policy")
	}
}
