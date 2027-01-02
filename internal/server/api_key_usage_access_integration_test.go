//go:build integration

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/store"
)

func TestAPIKeyUsageAccessHTTP(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	f.s.config.KeyPepper = []byte(strings.Repeat("k", 32))
	f.s.config.APIKeyEncryptionKey = []byte(strings.Repeat("e", 32))
	user, session, cookie := profileHTTPMember(t, f, "usage-access")
	const keys = "/admin/api-keys"
	for _, body := range []string{
		`{"name":"bad","allow_account_usage":null}`,
		`{"name":"bad","allow_account_usage":"false"}`,
		`{"name":"bad","allow_account_usage":false,"allow_account_usage":true}`,
	} {
		f.send(t, "POST", keys, json.RawMessage(body), cookie, 400)
	}
	key := invitationResponse(t, f.send(t, "POST", keys, map[string]string{"name": "ordinary"}, cookie, 201))
	if key["allow_account_usage"] != true {
		t.Fatal("new API key should default to account usage access")
	}
	keyID := key["id"].(string)
	path := keys + "/" + keyID + "/usage-access"
	off := map[string]bool{"allow_account_usage": false}
	f.send(t, "PUT", path, off, f.cookie, 404) // Even an Owner cannot change a member's key.
	for _, body := range []string{
		`{}`, `{"allow_account_usage":null}`, `{"allow_account_usage":1}`,
		`{"allow_account_usage":false,"user_id":"other"}`,
		`{"allow_account_usage":true,"allow_account_usage":false}`,
	} {
		f.send(t, "PUT", path, json.RawMessage(body), cookie, 400)
	}
	r := httptest.NewRequest("PUT", path, strings.NewReader(`{"allow_account_usage":false}`))
	r.Header.Set("Origin", "https://elsewhere.example")
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin write returned %d", w.Code)
	}
	for range 2 {
		updated := invitationResponse(t, f.send(t, "PUT", path, off, cookie, 200))
		if len(updated) != 1 || updated["allow_account_usage"] != false {
			t.Fatal("usage access change did not return the requested setting")
		}
	}
	state := invitationResponse(t, f.send(t, "GET", "/admin/state", nil, cookie, 200))
	listed := state["api_keys"].([]any)[0].(map[string]any)
	if listed["allow_account_usage"] != false || listed["status"] != "active" || listed["channel_id"] != key["channel_id"] {
		t.Fatal("usage access change lost or affected inference settings")
	}
	events, err := f.s.store.ListAuditEvents(t.Context(), store.AuditFilter{EventType: "api_key.usage_access_changed"})
	if err != nil || len(events) != 1 {
		t.Fatalf("expected one audit on a repeated update, got %d, err=%v", len(events), err)
	}
	event := events[0]
	if event.SubjectID != keyID || event.ActorUserID == nil || *event.ActorUserID != user.ID ||
		event.ActorSessionID == nil || *event.ActorSessionID != session.ID ||
		event.Metadata["previous_allow_account_usage"] != true || event.Metadata["allow_account_usage"] != false {
		t.Fatal("usage access audit missing actor or transition")
	}
	explicit := invitationResponse(t, f.send(t, "POST", keys, map[string]any{"name": "restricted", "allow_account_usage": false}, cookie, 201))
	if explicit["allow_account_usage"] != false {
		t.Fatal("explicit opt-out ignored on creation")
	}
	f.send(t, "PUT", keys+"/"+keyID+"/status", map[string]string{"status": "disabled"}, cookie, 200)
	on := map[string]bool{"allow_account_usage": true}
	f.send(t, "PUT", path, on, cookie, 200)
	f.enableRecentVerification(t, cookie)
	if _, err := f.s.store.DB().ExecContext(t.Context(), "UPDATE sessions SET recently_verified_at=NULL WHERE id=$1", session.ID); err != nil {
		t.Fatal(err)
	}
	f.send(t, "PUT", path, off, cookie, 403)
	current, err := f.s.store.GetAPIKey(t.Context(), user.ID, keyID)
	if err != nil || !current.AllowAccountUsage || current.Status != store.StatusDisabled {
		t.Fatalf("usage setting lost or disabled key reactivated: %v", err)
	}
}

func TestConnectUsageAccessHTTP(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	f.s.config.KeyPepper = []byte(strings.Repeat("k", 32))
	f.s.config.APIKeyEncryptionKey = []byte(strings.Repeat("e", 32))
	const confirm = "/api/connect/confirm"
	const info = "/api/connect/info?id=thirdparty_reader&name=reader"
	input := map[string]any{"id": "thirdparty_reader", "name": "reader", "user_id": f.owner.ID}
	grant := invitationResponse(t, f.send(t, "POST", confirm, input, f.cookie, 200))
	if grant["allow_account_usage"] != true {
		t.Fatal("new Connect key did not default to account usage access")
	}
	key := invitationResponse(t, f.send(t, "GET", info, nil, f.cookie, 200))["key"].(map[string]any)
	f.send(t, "PUT", "/admin/api-keys/"+key["id"].(string)+"/usage-access", map[string]bool{"allow_account_usage": false}, f.cookie, 200)
	input["allow_account_usage"], input["reset_expiry"], input["expires_days"] = true, true, 7
	renewed := invitationResponse(t, f.send(t, "POST", confirm, input, f.cookie, 200))
	reused := invitationResponse(t, f.send(t, "GET", info, nil, f.cookie, 200))["key"].(map[string]any)
	if reused["id"] != key["id"] || reused["allow_account_usage"] != false || renewed["allow_account_usage"] != false {
		t.Fatal("Connect reauthorization reset the existing key's usage permission")
	}
	input["id"], input["allow_account_usage"] = "thirdparty_other", false
	other := invitationResponse(t, f.send(t, "POST", confirm, input, f.cookie, 200))
	if other["allow_account_usage"] != false {
		t.Fatal("Connect ignored explicit opt-out on creation")
	}
}

func TestConnectUsageAccessStaleConfirmation(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	f.s.config.KeyPepper = []byte(strings.Repeat("k", 32))
	f.s.config.APIKeyEncryptionKey = []byte(strings.Repeat("e", 32))
	const confirm = "/api/connect/confirm"
	const info = "/api/connect/info?id=thirdparty_reader&name=reader"
	const exchange = "/api/connect/exchange"
	input := map[string]any{"id": "thirdparty_reader", "name": "reader", "user_id": f.owner.ID}
	preview := func() any {
		return invitationResponse(t, f.send(t, "GET", info, nil, f.cookie, 200))["key"]
	}
	if preview() != nil {
		t.Fatal("expected a first-time authorization")
	}
	// A separate tab has already issued an unrestricted key for this app.
	f.send(t, "POST", confirm, input, f.cookie, 200)
	input["allow_account_usage"], input["name"] = false, "stale"
	f.send(t, "POST", confirm, input, f.cookie, 409)
	key := preview().(map[string]any)
	if key["name"] != "reader" || key["allow_account_usage"] != true {
		t.Fatal("stale confirmation changed the new grant")
	}

	// A later preview was restricted. Widening access in another tab must
	// invalidate both that preview and any unredeemed restricted code.
	path := "/admin/api-keys/" + key["id"].(string) + "/usage-access"
	f.send(t, "PUT", path, map[string]bool{"allow_account_usage": false}, f.cookie, 200)
	key = preview().(map[string]any)
	input["expected_key_id"], input["allow_account_usage"], input["name"] = key["id"], key["allow_account_usage"], key["name"]
	pending := invitationResponse(t, f.send(t, "POST", confirm, input, f.cookie, 200))
	f.send(t, "PUT", path, map[string]bool{"allow_account_usage": true}, f.cookie, 200)
	f.send(t, "POST", confirm, input, f.cookie, 409)
	f.send(t, "POST", exchange, map[string]any{"code": pending["code"]}, "", 410)
	input["allow_account_usage"] = true
	fresh := invitationResponse(t, f.send(t, "POST", confirm, input, f.cookie, 200))
	f.send(t, "POST", exchange, map[string]any{"code": fresh["code"]}, "", 200)
}
