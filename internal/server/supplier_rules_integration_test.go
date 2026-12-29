//go:build integration

package server

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestSupplierWebSocketSettingsPostgresIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	s, ctx := f.s, t.Context()
	alice, _, cookie := profileHTTPMember(t, f, "ws-alice")
	_, _, other := profileHTTPMember(t, f, "ws-bob")
	s.config.SuppliersEnabled = true
	s.config.EgressControlKey = strings.Repeat("k", 32)
	if _, err := s.store.DB().ExecContext(ctx, "UPDATE marketplace_settings SET enabled=true, allow_member_suppliers=true"); err != nil {
		t.Fatal(err)
	}
	const admin = "/admin/cpa/api/codex/suppliers"
	const member = "/admin/me/providers/codex/suppliers"
	const platformID, aliceID, localID = "a000000000000001", "b000000000000002", "c000000000000003"
	const remote = "https://supplier.example.com/compatible/v1"
	for _, tc := range []struct{ id, owner, base string }{
		{platformID, "", remote}, {aliceID, alice.ID, remote}, {localID, "", "https://gateway.example:443/v1/"},
	} {
		value := store.ModelSupplier{ID: tc.id, BaseURL: tc.base, Models: []string{"gpt-test"}, Ciphertext: []byte("opaque")}
		if err := s.store.WithUpstreamOwner(tc.owner).CreateModelSupplier(ctx, value, "", store.EgressActor{}); err != nil {
			t.Fatal(err)
		}
	}
	optIn := map[string]any{"revision": 1, "enabled": true}
	platformPath := admin + "/" + platformID + "/websocket"
	alicePath := member + "/" + aliceID + "/websocket"
	f.send(t, "PUT", alicePath, optIn, other, 404)
	f.send(t, "PUT", platformPath, optIn, cookie, 403)
	f.send(t, "PUT", admin+"/"+aliceID+"/websocket", optIn, f.cookie, 404)
	f.send(t, "PUT", member+"/"+platformID+"/websocket", optIn, cookie, 404)
	f.send(t, "PUT", admin+"/"+localID+"/websocket", optIn, f.cookie, 400)
	f.send(t, "PUT", strings.Replace(platformPath, "codex", "anthropic", 1), optIn, f.cookie, 404)
	for _, invalid := range []string{
		`{"revision":1}`, `{"enabled":true}`, `{"enabled":null,"revision":1}`,
		`{"enabled":false,"enabled":true,"revision":1}`, `{"enabled":true,"revision":1,"url":"https://other.example"}`,
	} {
		f.send(t, "PUT", platformPath, json.RawMessage(invalid), f.cookie, 400)
	}
	for _, tc := range []struct{ id, path, session, actor string }{
		{platformID, admin, f.cookie, f.owner.ID}, {aliceID, member, cookie, alice.ID},
	} {
		path := tc.path + "/" + tc.id + "/websocket"
		result := invitationResponse(t, f.send(t, "PUT", path, optIn, tc.session, 200))
		if result["account_id"] != tc.id || result["revision"] != float64(2) || result["responses_ws_enabled"] != true {
			t.Fatalf("invalid opt-in reply: %v", result)
		}
		watch := s.watchSupplierSocket(tc.id, "")
		f.send(t, "PUT", path, optIn, tc.session, 409)
		list := f.send(t, "GET", tc.path+"/rules", nil, tc.session, 200)
		var data struct{ Suppliers []supplierRuleDTO }
		if err := json.Unmarshal(list.Body.Bytes(), &data); err != nil || len(data.Suppliers) == 0 ||
			data.Suppliers[0].ID != tc.id || !data.Suppliers[0].ResponsesWSAvailable || !data.Suppliers[0].ResponsesWSEnabled ||
			data.Suppliers[0].Revision != 2 || strings.Contains(list.Body.String(), "supplier.example.com") {
			t.Fatalf("invalid supplier view: %s", list.Body)
		}
		if tc.id == platformID && (len(data.Suppliers) != 2 || data.Suppliers[1].ResponsesWSAvailable || data.Suppliers[1].ResponsesWSEnabled) {
			t.Fatalf("local supplier offered WS: %s", list.Body)
		}
		preview := map[string]any{"model": "gpt-test", "websocket": true}
		w := f.send(t, "POST", tc.path+"/simulate", preview, tc.session, 200)
		var sim struct{ Results []supplierPreview }
		if err := json.Unmarshal(w.Body.Bytes(), &sim); err != nil || len(sim.Results) != len(data.Suppliers) ||
			!sim.Results[0].Eligible || len(sim.Results) == 2 && sim.Results[1].Eligible {
			t.Fatalf("unexpected WS preview: %s", w.Body)
		}
		events, err := s.store.ListAuditEvents(ctx, store.AuditFilter{ActorUserID: tc.actor, EventType: "upstream_account.supplier_websocket_updated"})
		if err != nil || len(events) != 1 || events[0].SubjectID != tc.id {
			t.Fatalf("opt-in audit: %+v, %v", events, err)
		}
		select {
		case <-watch.retired:
			t.Fatal("a rejected update or preview retired the connection")
		default:
		}
		f.send(t, "PUT", path, map[string]any{"revision": 2, "enabled": false}, tc.session, 200)
		select {
		case <-watch.retired:
		default:
			t.Fatal("disable did not retire the connection")
		}
	}
	if _, err := s.store.DB().ExecContext(ctx, "UPDATE marketplace_settings SET allow_member_suppliers=false"); err != nil {
		t.Fatal(err)
	}
	f.send(t, "PUT", alicePath, optIn, cookie, 403)
	s.config.SuppliersEnabled = false
	f.send(t, "PUT", platformPath, optIn, f.cookie, 404)
}

func TestSupplierRulesHTTPPostgresIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	s, ctx := f.s, t.Context()
	alice, _, aliceCookie := profileHTTPMember(t, f, "rules-alice")
	_, _, bobCookie := profileHTTPMember(t, f, "rules-bob")
	const ownerPath = "/admin/cpa/api/codex/suppliers"
	const memberPath = "/admin/me/providers/codex/suppliers"
	const platformID, aliceID = "a000000000000001", "b000000000000002"
	const secret = "ciphertext-not-for-the-dashboard"
	s.config.EgressControlKey = strings.Repeat("k", 32)
	f.send(t, "GET", ownerPath+"/rules", nil, f.cookie, 404)
	s.config.SuppliersEnabled = true
	if _, err := s.store.DB().ExecContext(ctx, "UPDATE marketplace_settings SET enabled=true, allow_member_suppliers=true"); err != nil {
		t.Fatal(err)
	}
	create := func(owner, id string, rule feature.Rule) {
		t.Helper()
		actor := owner
		if actor == "" {
			actor = f.owner.ID
		}
		err := s.store.WithUpstreamOwner(owner).CreateModelSupplier(ctx, store.ModelSupplier{
			ID: id, BaseURL: "https://supplier.example.com/v1", Ciphertext: []byte(secret),
			Models: []string{"gpt-test"}, Rule: rule,
		}, "", store.EgressActor{UserID: actor})
		if err != nil {
			t.Fatal(err)
		}
	}
	create("", platformID, feature.Rule{})
	create(alice.ID, aliceID, feature.Rule{Exclude: []string{"input_audio"}})

	list := func(path, cookie string) []supplierRuleDTO {
		t.Helper()
		resp := f.send(t, "GET", path+"/rules", nil, cookie, 200)
		for _, sensitive := range []string{secret, base64.StdEncoding.EncodeToString([]byte(secret)), "supplier.example.com"} {
			if strings.Contains(resp.Body.String(), sensitive) {
				t.Fatal("supplier credentials or origin exposed in routing editor")
			}
		}
		var data struct {
			Catalog   []feature.Definition `json:"catalog"`
			Suppliers []supplierRuleDTO    `json:"suppliers"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &data); err != nil || len(data.Catalog) == 0 || data.Suppliers == nil {
			t.Fatalf("invalid rule editor response: %v", err)
		}
		return data.Suppliers
	}
	if got := list(ownerPath, f.cookie); len(got) != 1 || got[0].ID != platformID || got[0].Revision != 1 || !got[0].Enabled || len(got[0].Rule.Only)+len(got[0].Rule.Exclude) != 0 {
		t.Fatalf("unexpected platform scope: %+v", got)
	}
	if got := list(memberPath, aliceCookie); len(got) != 1 || got[0].ID != aliceID || !slices.Equal(got[0].Rule.Exclude, []string{"input_audio"}) {
		t.Fatalf("unexpected member scope: %+v", got)
	}
	if got := list(memberPath, bobCookie); len(got) != 0 {
		t.Fatalf("other member saw suppliers: %+v", got)
	}
	f.send(t, "GET", ownerPath+"/rules", nil, aliceCookie, 403)
	f.send(t, "GET", memberPath+"/rules", nil, f.cookie, 403)

	save := map[string]any{"revision": 1, "rule": feature.Rule{
		Only: []string{"video_read", "function:private_tool"}, Exclude: []string{"alpha_search"}, Match: "used", Policy: "strict",
	}}
	memberRule := memberPath + "/" + aliceID + "/rule"
	ownerRule := ownerPath + "/" + platformID + "/rule"
	f.send(t, "PUT", memberRule, save, bobCookie, 404)
	f.send(t, "PUT", ownerPath+"/"+aliceID+"/rule", save, f.cookie, 404)
	f.send(t, "PUT", memberPath+"/"+platformID+"/rule", save, aliceCookie, 404)
	f.send(t, "PUT", ownerRule, save, aliceCookie, 403)
	f.send(t, "PUT", strings.Replace(ownerRule, "codex", "anthropic", 1), map[string]any{"revision": 1, "rule": feature.Rule{}}, f.cookie, 404)
	for _, payload := range []string{
		`{"revision":1}`, `{"revision":1,"rule":null}`, `{"rule":{}}`,
		`{"revision":1,"rule":{"only":["not_supported"]}}`,
		`{"revision":1,"rule":{"only":["input_audio"],"exclude":["input_audio"]}}`,
		`{"revision":1,"rule":{"exclude":[],"exclude":["input_audio"]}}`,
		`{"revision":1,"rule":{"onyl":["input_audio"]}}`,
		`{"revision":1,"rule":{"only":null}}`,
	} {
		f.send(t, "PUT", ownerRule, json.RawMessage(payload), f.cookie, 400)
	}
	// Creating a supplier must validate its rule before probing the URL.
	f.send(t, "POST", ownerPath, map[string]any{"api_key": "synthetic", "url": "https://supplier.example.com/v1",
		"rule": feature.Rule{Only: []string{"messages"}}}, f.cookie, 400)
	f.send(t, "PUT", ownerPath+"/"+platformID, map[string]any{"api_key": "synthetic", "rule": feature.Rule{}}, f.cookie, 400)

	// A member may preview a draft only with their own suppliers. Merely
	// previewing a rule cannot consume a revision or generate an audit.
	preview := map[string]any{"id": aliceID, "model": "gpt-test", "features": []string{"input_audio"}, "rule": feature.Rule{}}
	f.send(t, "POST", memberPath+"/simulate", preview, bobCookie, 404)
	f.send(t, "POST", ownerPath+"/simulate", preview, f.cookie, 404)
	w := f.send(t, "POST", memberPath+"/simulate", preview, aliceCookie, 200)
	var simulated struct {
		Results []supplierPreview `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &simulated); err != nil || len(simulated.Results) != 1 || simulated.Results[0].ID != aliceID || !simulated.Results[0].Eligible {
		t.Fatalf("unexpected scoped simulation: %s %v", w.Body, err)
	}

	result := invitationResponse(t, f.send(t, "PUT", memberRule, save, aliceCookie, 200))
	if result["revision"] != float64(2) || result["account_id"] != aliceID {
		t.Fatalf("save response: %v", result)
	}
	f.send(t, "PUT", memberRule, save, aliceCookie, 409)
	got := list(memberPath, aliceCookie)
	if len(got) != 1 || got[0].Rule.Policy != "strict" || got[0].Rule.Match != "used" || got[0].Revision != 2 {
		t.Fatalf("persisted rule: %+v", got)
	}
	events, err := s.store.ListAuditEvents(ctx, store.AuditFilter{ActorUserID: alice.ID, EventType: "upstream_account.supplier_rule_updated"})
	if err != nil || len(events) != 2 || events[0].SubjectID != aliceID {
		t.Fatalf("rule create and update audit: %v %v", events, err)
	}
	audit, err := json.Marshal(events)
	if err != nil || strings.Contains(string(audit), "private_tool") || strings.Contains(string(audit), secret) {
		t.Fatalf("unsafe audit: %v", err)
	}
	f.send(t, "PUT", memberRule, map[string]any{"revision": 2, "rule": feature.Rule{}}, aliceCookie, 200)
	if got := list(memberPath, aliceCookie); len(got) != 1 || got[0].Revision != 3 || len(got[0].Rule.Only)+len(got[0].Rule.Exclude) != 0 {
		t.Fatalf("explicit reset failed: %+v", got)
	}

	f.send(t, "PUT", ownerRule, save, f.cookie, 200)
	f.enableRecentVerification(t, f.cookie)
	if _, err := s.store.DB().ExecContext(ctx, "UPDATE sessions SET recently_verified_at=NULL WHERE user_id=$1", f.owner.ID); err != nil {
		t.Fatal(err)
	}
	f.send(t, "PUT", ownerRule, save, f.cookie, 403)
	if _, err := s.store.DB().ExecContext(ctx, "UPDATE marketplace_settings SET allow_member_suppliers=false"); err != nil {
		t.Fatal(err)
	}
	f.send(t, "GET", memberPath+"/rules", nil, aliceCookie, 403)
	f.send(t, "PUT", memberRule, save, aliceCookie, 403)
}

func TestSupplierRulesGeminiRuntimePostgresIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	ctx := t.Context()
	const keep, remove = "gemini-3-flash", config.AntigravityPublicModel
	const base = "/admin/cpa/api/antigravity/"
	const supplier, oauth = "a000000000000001", "b000000000000002"
	f.s.config.SuppliersEnabled = true
	f.s.config.AntigravityModelRoutes = map[string]string{keep: keep, remove: remove}
	f.s.config.UsagePricing.Models = map[string]config.ModelPricing{keep: {}, remove: {}}
	repo := f.s.store.WithUpstreamProvider(store.UpstreamProviderAntigravity)
	if err := repo.CreateModelSupplier(ctx, store.ModelSupplier{
		ID: supplier, BaseURL: "https://supplier.example.com/v1beta", Ciphertext: []byte("opaque"),
		Models: []string{keep, remove},
	}, "", store.EgressActor{UserID: f.owner.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind)
		VALUES ($1,'antigravity','available','oauth')`, oauth); err != nil {
		t.Fatal(err)
	}

	save := func(revision int, models []string) {
		t.Helper()
		f.send(t, "PUT", "/admin/gateway-runtime/gemini", map[string]any{
			"revision": revision, "overrides": map[string]any{"gemini_models": models},
		}, f.cookie, 200)
	}
	checkCatalog := func(path string, want []string) {
		t.Helper()
		w := f.send(t, "GET", base+path+"/rules", nil, f.cookie, 200)
		var data struct {
			Models    []string
			Suppliers []supplierRuleDTO
		}
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || !slices.Equal(data.Models, want) ||
			len(data.Suppliers) != 1 || !slices.Equal(data.Suppliers[0].Models, want) {
			t.Fatalf("unexpected %s catalog: %s", path, w.Body)
		}
	}
	save(1, []string{keep})
	for _, path := range []string{"suppliers", "oauth-accounts"} {
		checkCatalog(path, []string{keep})
		f.send(t, "POST", base+path+"/simulate", map[string]any{"model": remove}, f.cookie, 400)
		w := f.send(t, "POST", base+path+"/simulate", map[string]any{"model": keep}, f.cookie, 200)
		var sim struct{ Results []supplierPreview }
		if err := json.Unmarshal(w.Body.Bytes(), &sim); err != nil || len(sim.Results) != 2 ||
			!sim.Results[0].Eligible || !sim.Results[1].Eligible {
			t.Fatalf("unexpected %s simulation: %s", path, w.Body)
		}
	}
	// A new unsaved supplier must not introduce a disabled model into the preview.
	f.send(t, "POST", base+"suppliers/simulate", map[string]any{"model": remove, "rule": feature.Rule{}}, f.cookie, 400)
	f.send(t, "POST", base+"suppliers/simulate", map[string]any{"model": keep, "gemini_format": "invalid"}, f.cookie, 400)
	previewFormat := func(path, format, want string) {
		t.Helper()
		w := f.send(t, "POST", base+path+"/simulate", map[string]any{"model": keep, "gemini_format": format}, f.cookie, 200)
		var sim struct{ Results []supplierPreview }
		if err := json.Unmarshal(w.Body.Bytes(), &sim); err != nil || len(sim.Results) != 2 {
			t.Fatalf("bad format preview: %s", w.Body)
		}
		for _, result := range sim.Results {
			if result.Eligible != (result.ID == want) {
				t.Fatalf("unexpected %s route: %s", format, w.Body)
			}
		}
	}
	previewFormat("suppliers", feature.GeminiResponses, oauth)
	for _, tc := range []struct{ path, id, format string }{
		{"suppliers", supplier, feature.GeminiResponses}, {"oauth-accounts", oauth, feature.GeminiNative},
	} {
		endpoint := base + tc.path + "/" + tc.id + "/rule"
		f.send(t, "PUT", endpoint, map[string]any{"revision": 1, "rule": map[string]any{"gemini_formats": []string{}}}, f.cookie, 400)
		body := map[string]any{"revision": 1, "rule": feature.Rule{GeminiFormats: []string{tc.format}}}
		f.send(t, "PUT", endpoint, body, f.cookie, 200)
		f.send(t, "PUT", endpoint, body, f.cookie, 409)
	}
	previewFormat("suppliers", feature.GeminiNative, oauth)
	previewFormat("oauth-accounts", feature.GeminiResponses, supplier)
	save(2, nil)
	checkCatalog("suppliers", []string{keep, remove})
}

func TestOAuthRuleHTTPPostgresIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	s, ctx := f.s, t.Context()
	alice, _, aliceCookie := profileHTTPMember(t, f, "oauth-rules-alice")
	const ownerPath = "/admin/cpa/api/codex/oauth-accounts"
	const memberPath = "/admin/me/providers/codex/oauth-accounts"
	const platformID, memberID = "af00000000000001", "bf00000000000002"
	s.config.SuppliersEnabled = false
	s.config.EgressControlKey = strings.Repeat("k", 32)
	if _, err := s.store.DB().ExecContext(ctx, "UPDATE marketplace_settings SET enabled=true, allow_member_suppliers=false"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.DB().ExecContext(ctx, `INSERT INTO upstream_accounts (id,provider,status,credential_kind,owner_user_id)
	VALUES ($1,'codex','available','oauth',NULL),($2,'codex','available','oauth',$3)`, platformID, memberID, alice.ID); err != nil {
		t.Fatal(err)
	}
	save := map[string]any{"revision": 1, "rule": feature.Rule{OnlyModels: []string{"gpt-test"}, Exclude: []string{"input_audio"}}}
	f.send(t, "PUT", memberPath+"/"+platformID+"/rule", save, aliceCookie, 404)
	f.send(t, "PUT", ownerPath+"/"+memberID+"/rule", save, f.cookie, 404)
	f.send(t, "GET", ownerPath+"/rules", nil, aliceCookie, 403)
	for _, tc := range []struct{ path, id, cookie string }{
		{ownerPath, platformID, f.cookie}, {memberPath, memberID, aliceCookie},
	} {
		endpoint := tc.path + "/" + tc.id + "/rule"
		f.send(t, "PUT", endpoint, save, tc.cookie, 200)
		f.send(t, "PUT", endpoint, save, tc.cookie, 409)
		list := f.send(t, "GET", tc.path+"/rules", nil, tc.cookie, 200)
		var data struct {
			Suppliers []supplierRuleDTO `json:"suppliers"`
		}
		if err := json.Unmarshal(list.Body.Bytes(), &data); err != nil || len(data.Suppliers) != 1 ||
			data.Suppliers[0].ID != tc.id || data.Suppliers[0].Revision != 2 ||
			!slices.Equal(data.Suppliers[0].Rule.OnlyModels, []string{"gpt-test"}) ||
			!slices.Contains(data.Suppliers[0].Models, "gpt-test") {
			t.Fatalf("invalid OAuth view: %s", list.Body)
		}
		preview := map[string]any{"model": "gpt-test", "features": []string{"input_audio"}, "id": tc.id}
		for _, want := range []bool{false, true} {
			if want {
				preview["rule"] = feature.Rule{}
			}
			result := f.send(t, "POST", tc.path+"/simulate", preview, tc.cookie, 200)
			var sim struct {
				Results []supplierPreview `json:"results"`
			}
			if err := json.Unmarshal(result.Body.Bytes(), &sim); err != nil || len(sim.Results) != 1 ||
				sim.Results[0].ID != tc.id || sim.Results[0].Eligible != want {
				t.Fatalf("invalid OAuth preview: %s", result.Body)
			}
		}
		f.send(t, "PUT", endpoint, map[string]any{"revision": 2, "rule": feature.Rule{}}, tc.cookie, 200)
	}
}
