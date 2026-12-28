//go:build integration

package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestSupplierModelsHTTPPostgresIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	s, ctx := f.s, t.Context()
	alice, _, aliceCookie := profileHTTPMember(t, f, "models-alice")
	_, _, bobCookie := profileHTTPMember(t, f, "models-bob")
	s.config.SuppliersEnabled = true
	if _, err := s.store.DB().ExecContext(ctx, "UPDATE marketplace_settings SET enabled=true, allow_member_suppliers=true"); err != nil {
		t.Fatal(err)
	}
	// A manual edit must work even when discovery and generation are offline.
	egress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("manual model edit contacted supplier egress")
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer egress.Close()
	s.config.EgressControlURL, _ = url.Parse(egress.URL)
	s.config.EgressControlKey = strings.Repeat("e", 32)
	s.config.APIKeyEncryptionKey = []byte(strings.Repeat("k", 32))

	const old, first, second = "gemini-3-flash", "gemini-3.1-flash-lite", "gemini-4-carbon-high"
	const disabled = "gemini-4-neon-xhigh"
	s.config.UsagePricing.Models = map[string]config.ModelPricing{old: {}, first: {}, second: {}, disabled: {}, "gpt-test": {}}
	s.config.AntigravityModelRoutes = map[string]string{old: old, first: first, second: second, disabled: disabled}
	f.send(t, "PUT", "/admin/gateway-runtime/gemini", map[string]any{
		"revision": 1, "overrides": map[string]any{"gemini_models": []string{old, first, second}},
	}, f.cookie, 200)

	const admin, member = "/admin/cpa/api/antigravity/suppliers/", "/admin/me/providers/antigravity/suppliers/"
	const platformID, aliceID = "a000000000000001", "b000000000000002"
	repo := s.store.WithUpstreamProvider(store.UpstreamProviderAntigravity)
	save := map[string]any{"revision": 1, "models": []string{second, first}}
	for _, tc := range []struct{ id, owner, actor, path, session string }{
		{platformID, "", f.owner.ID, admin + platformID + "/models", f.cookie},
		{aliceID, alice.ID, alice.ID, member + aliceID + "/models", aliceCookie},
	} {
		cipher, err := security.EncryptSupplierKey(s.config.APIKeyEncryptionKey, tc.id, "sk-synthetic")
		if err != nil {
			t.Fatal(err)
		}
		scoped := repo.WithUpstreamOwner(tc.owner)
		value := store.ModelSupplier{ID: tc.id, Provider: store.UpstreamProviderAntigravity, BaseURL: "https://supplier.example.com/v1beta",
			Ciphertext: cipher, Models: []string{old}, Rule: feature.Rule{Only: []string{"stream"}, Policy: "strict"}}
		if err := scoped.CreateModelSupplier(ctx, value, "", store.EgressActor{UserID: tc.actor}); err != nil {
			t.Fatal(err)
		}
		check := func(revision int64, models []string) {
			t.Helper()
			want := value
			want.Enabled, want.Revision, want.Models = true, revision, models
			saved, err := scoped.ModelSuppliers(ctx)
			if err != nil || len(saved) != 1 || !reflect.DeepEqual(saved[0], want) {
				t.Fatalf("unexpected saved catalog, credentials or rule for %s at revision %d: %v", tc.id, revision, err)
			}
		}
		if tc.id == platformID {
			f.send(t, "PUT", tc.path, save, aliceCookie, 403)
			f.send(t, "PUT", member+tc.id+"/models", save, aliceCookie, 404)
			f.send(t, "PUT", strings.Replace(tc.path, "antigravity", "codex", 1),
				map[string]any{"revision": 1, "models": []string{"gpt-test"}}, f.cookie, 404)
			f.send(t, "PUT", tc.path, map[string]any{"revision": 1, "models": []string{first}, "api_key": "sk-other"}, f.cookie, 400)
		} else {
			f.send(t, "PUT", tc.path, save, bobCookie, 404)
			f.send(t, "PUT", admin+tc.id+"/models", save, f.cookie, 404)
		}
		for _, bad := range []struct {
			revision int
			models   []string
		}{
			{0, []string{first}}, {1, []string{}}, {1, []string{first, first}},
			{1, []string{first, "gpt-test"}}, {1, []string{first, disabled}}, {1, []string{"gemini-unpriced"}},
		} {
			body := map[string]any{"revision": bad.revision, "models": bad.models}
			result := invitationResponse(t, f.send(t, "PUT", tc.path, body, tc.session, 400))
			if result["error"].(map[string]any)["code"] != "invalid_supplier_models" {
				t.Fatalf("unexpected validation error for %v: %v", bad, result)
			}
		}
		check(1, []string{old})
		result := invitationResponse(t, f.send(t, "PUT", tc.path, save, tc.session, 200))
		if !reflect.DeepEqual(result, map[string]any{"status": "ok", "account_id": tc.id, "revision": float64(2), "models": []any{first, second}}) {
			t.Fatalf("invalid model update response for %s", tc.id)
		}
		stale := map[string]any{"revision": 1, "models": []string{old}}
		conflict := invitationResponse(t, f.send(t, "PUT", tc.path, stale, tc.session, 409))
		if conflict["error"].(map[string]any)["code"] != "supplier_changed" {
			t.Fatalf("unexpected conflict: %v", conflict)
		}
		check(2, []string{first, second})
	}
}
