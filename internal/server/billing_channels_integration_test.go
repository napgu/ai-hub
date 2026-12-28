//go:build integration

package server

import (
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
		assertJSONKeys(t, c, "id", "name", "is_default", "families", "model_ids")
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
