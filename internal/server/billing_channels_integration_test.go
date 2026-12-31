//go:build integration

package server

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAPIKeyChannelsHTTP(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	f.s.config.KeyPepper = []byte(strings.Repeat("k", 32))
	f.s.config.APIKeyEncryptionKey = []byte(strings.Repeat("e", 32))
	f.s.config.ConnectApps = map[string]string{"writer": "写作助手"}
	user, _, member := profileHTTPMember(t, f, "channel-user")
	const admin = "/admin/billing/channels"
	const keys = "/admin/api-keys"
	const account = "0123456789abcdea"
	if _, err := f.s.store.DB().ExecContext(t.Context(), `INSERT INTO upstream_accounts(id,provider,status,alias)
		VALUES($1,'codex','available','private alias')`, account); err != nil {
		t.Fatal(err)
	}
	ownerList := invitationResponse(t, f.send(t, "GET", admin, nil, f.cookie, 200))
	original := ownerList["channels"].([]any)[0].(map[string]any)
	picker := ownerList["accounts"].([]any)[0].(map[string]any)
	if picker["credential_kind"] != "oauth" || picker["id"] != account || ownerList["models"].([]any)[0] != "gpt-test" {
		t.Fatal("incomplete channel editor options")
	}
	edit := map[string]any{"name": "custom", "families": original["families"], "provider_mode": "selected", "account_ids": []string{account}, "is_default": true, "operation_id": uuid.NewString(), "model_ids": []string{}}
	f.send(t, "POST", admin, edit, member, 403)
	custom := invitationResponse(t, f.send(t, "POST", admin, edit, f.cookie, 200))["channel"].(map[string]any)
	if custom["is_default"] != true || custom["account_ids"].([]any)[0] != account {
		t.Fatal("channel did not retain provider selection")
	}
	revisions := map[string]any{}
	for _, item := range invitationResponse(t, f.send(t, "GET", admin, nil, f.cookie, 200))["channels"].([]any) {
		c := item.(map[string]any)
		revisions[c["id"].(string)] = c["revision"]
	}
	modelChange := map[string]any{"model": "gpt-test", "operation_id": uuid.NewString(), "channel_ids": []any{original["id"], custom["id"]}, "revisions": revisions}
	f.send(t, "PUT", admin+"/models", modelChange, member, 403)
	f.send(t, "PUT", admin+"/models", modelChange, f.cookie, 204)
	f.send(t, "PUT", admin+"/models", modelChange, f.cookie, 204)
	modelChange["operation_id"] = uuid.NewString()
	f.send(t, "PUT", admin+"/models", modelChange, f.cookie, 409)
	f.send(t, "GET", keys+"/channels", nil, "", 401)
	options := invitationResponse(t, f.send(t, "GET", keys+"/channels", nil, member, 200))
	assertJSONKeys(t, options, "channels")
	for _, item := range options["channels"].([]any) {
		c := item.(map[string]any)
		assertJSONKeys(t, c, "id", "name", "is_default", "families", "model_ids", "visibility", "revision")
		if len(c["model_ids"].([]any)) != 1 {
			t.Fatal("model change did not reach key picker")
		}
	}
	for _, bad := range []any{uuid.NewString(), "", nil, 123, "member"} {
		w := f.send(t, "POST", keys, map[string]any{"name": "bad channel", "channel_id": bad}, member, 400)
		if !strings.Contains(w.Body.String(), "invalid_api_key_channel") {
			t.Fatal("missing channel validation feedback")
		}
	}
	f.send(t, "POST", keys, map[string]any{"name": "bad toggle", "allow_member_channel": nil}, member, 400)
	key := invitationResponse(t, f.send(t, "POST", keys, map[string]any{"name": "legacy client"}, member, 201))
	if key["channel_id"] != custom["id"] || key["channel_name"] != "custom" || key["allow_member_channel"] != true {
		t.Fatal("missing default key configuration")
	}
	path := keys + "/" + key["id"].(string) + "/channel"
	change := map[string]any{"channel_id": original["id"], "allow_member_channel": false}
	f.send(t, "PUT", path, change, f.cookie, 404)
	updated := invitationResponse(t, f.send(t, "PUT", path, change, member, 200))
	if updated["channel_id"] != original["id"] || updated["allow_member_channel"] != false {
		t.Fatal("key update lost explicit false")
	}
	listed := invitationResponse(t, f.send(t, "GET", "/admin/state", nil, member, 200))["api_keys"].([]any)[0].(map[string]any)
	if listed["channel_id"] != original["id"] || listed["allow_member_channel"] != false || listed["channel_name"] != original["name"] {
		t.Fatal("state does not reflect key channel")
	}
	selection := map[string]any{"name": "explicit", "channel_id": original["id"], "allow_member_channel": false}
	explicit := invitationResponse(t, f.send(t, "POST", keys, selection, member, 201))
	if explicit["channel_id"] != original["id"] || explicit["allow_member_channel"] != false {
		t.Fatal("explicit choices lost in key creation")
	}
	selection["id"] = "writer"
	selection["user_id"] = user.ID
	f.send(t, "POST", "/api/connect/confirm", selection, member, 200)
	selection["channel_id"] = custom["id"]
	selection["allow_member_channel"] = true
	f.send(t, "POST", "/api/connect/confirm", selection, member, 200)
	grant := invitationResponse(t, f.send(t, "GET", "/api/connect/info?id=writer&name=explicit", nil, member, 200))["key"].(map[string]any)
	if grant["channel_id"] != original["id"] || grant["allow_member_channel"] != false {
		t.Fatal("re-authorization must keep the existing key selection")
	}
}

func TestMemberChannelHTTPVisibilityPricesAndRevocation(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	f.s.config.KeyPepper = []byte(strings.Repeat("k", 32))
	f.s.config.APIKeyEncryptionKey = []byte(strings.Repeat("e", 32))
	f.s.config.ConnectApps = map[string]string{"writer": "写作助手"}
	a, _, alice := profileHTTPMember(t, f, "alice-channels")
	b, _, bob := profileHTTPMember(t, f, "bob-channels")
	const admin = "/admin/billing/channels"
	const keys = "/admin/api-keys"
	view := func(path, cookie string) map[string]any {
		return invitationResponse(t, f.send(t, "GET", path, nil, cookie, 200))
	}
	initial := view(admin, f.cookie)
	if len(initial["users"].([]any)) != 3 {
		t.Fatal("member directory missing")
	}
	base := initial["channels"].([]any)[0].(map[string]any)
	baseID := base["id"].(string)
	public := map[string]any{
		"name": base["name"], "families": base["families"], "revision": base["revision"], "operation_id": uuid.NewString(),
		"visibility": "public", "member_ids": []string{}, "default_user_ids": []string{},
		"member_multipliers": []any{map[string]any{"user_id": a.ID, "gpt": "0.8", "claude": "1.3"}},
	}
	f.send(t, "PUT", admin+"/"+baseID, public, alice, 403)
	f.send(t, "PUT", admin+"/"+baseID, public, f.cookie, 200)
	for _, tc := range []struct{ cookie, price string }{{alice, "0.800000000000"}, {bob, "1.000000000000"}} {
		options := view(keys+"/channels", tc.cookie)["channels"].([]any)
		promo := view("/admin/state", tc.cookie)["promotions"].(map[string]any)["default_channel"]
		for _, item := range []any{options[0], promo} {
			c := item.(map[string]any)
			for _, name := range []string{"account_ids", "member_ids", "member_multipliers", "default_user_ids", "key_counts"} {
				if _, ok := c[name]; ok {
					t.Fatalf("leaked %s", name)
				}
			}
			rates := c["families"].(map[string]any)
			gpt := rates["gpt"].(map[string]any)
			if gpt["multiplier"] != tc.price || (tc.cookie == alice && gpt["public_multiplier"] != "1.000000000000") ||
				(tc.cookie == bob && gpt["public_multiplier"] != nil) || rates["gemini"].(map[string]any)["public_multiplier"] != nil {
				t.Fatalf("incorrect personal price: %+v", rates)
			}
		}
	}
	private := map[string]any{"name": "专属线", "families": base["families"], "model_ids": []string{"gpt-test"}, "operation_id": uuid.NewString(),
		"visibility": "selected", "member_ids": []string{a.ID}, "default_user_ids": []string{a.ID}, "member_multipliers": []any{}}
	created := invitationResponse(t, f.send(t, "POST", admin, private, f.cookie, 200))["channel"].(map[string]any)
	id := created["id"].(string)
	offers := view(keys+"/channels", alice)["channels"].([]any)
	preview := admin + "/preview/" + a.ID
	f.send(t, "GET", preview, nil, bob, 403)
	f.send(t, "GET", admin+"/preview/bad-user", nil, f.cookie, 400)
	if got := view(preview, f.cookie)["channels"]; !reflect.DeepEqual(got, offers) {
		t.Fatalf("owner preview differs from member catalog: %+v", got)
	}
	if len(offers) != 2 || offers[0].(map[string]any)["visibility"] != "selected" || offers[0].(map[string]any)["is_default"] != true || offers[1].(map[string]any)["is_default"] != false {
		t.Fatalf("wrong selected channels: %+v", offers)
	}
	for _, path := range []string{keys + "/channels", "/admin/state"} {
		if strings.Contains(f.send(t, "GET", path, nil, bob, 200).Body.String(), id) {
			t.Fatalf("private channel leaked via %s", path)
		}
	}
	f.send(t, "POST", keys, map[string]any{"name": "unauthorized", "channel_id": id}, bob, 400)
	bKey := invitationResponse(t, f.send(t, "POST", keys, map[string]any{"name": "bob"}, bob, 201))
	f.send(t, "PUT", keys+"/"+bKey["id"].(string)+"/channel", map[string]any{"channel_id": id, "allow_member_channel": true}, bob, 400)
	app := map[string]any{"name": "writer", "id": "writer", "user_id": b.ID, "channel_id": id}
	f.send(t, "POST", "/api/connect/confirm", app, bob, 400)
	app["user_id"] = a.ID
	f.send(t, "POST", "/api/connect/confirm", app, alice, 200)
	key := invitationResponse(t, f.send(t, "POST", keys, map[string]any{"name": "personal default"}, alice, 201))
	if key["channel_id"] != id {
		t.Fatal("legacy Key did not use personal default")
	}
	counts := view(admin, f.cookie)["channels"].([]any)[1].(map[string]any)["key_counts"].(map[string]any)
	if counts[a.ID] != float64(2) {
		t.Fatalf("incorrect impact preview %+v", counts)
	}
	private["member_ids"], private["default_user_ids"] = []string{}, []string{}
	private["revision"], private["operation_id"] = created["revision"], uuid.NewString()
	private["expected_revocations"] = map[string]int{a.ID: 1}
	f.send(t, "PUT", admin+"/"+id, private, f.cookie, 409)
	private["expected_revocations"] = map[string]int{a.ID: 2}
	f.send(t, "PUT", admin+"/"+id, private, f.cookie, 200)
	for _, item := range view("/admin/state", alice)["api_keys"].([]any) {
		k := item.(map[string]any)
		if k["channel_revoked"] != true || k["channel_name"] != "" {
			t.Fatalf("stale Key not flagged: %+v", k)
		}
	}
	f.send(t, "POST", "/api/connect/confirm", app, alice, 403)
	r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r.Header.Set("Authorization", "Bearer "+key["api_key"].(string))
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "api_key_channel_revoked") {
		t.Fatalf("revoked Key status %d: %s", w.Code, w.Body)
	}
	f.send(t, "PUT", keys+"/"+key["id"].(string)+"/channel", map[string]any{"channel_id": baseID, "allow_member_channel": false}, alice, 200)
	if len(view(keys+"/channels", alice)["channels"].([]any)) != 1 {
		t.Fatal("revoked channel still listed")
	}
}
