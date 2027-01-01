//go:build integration

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/feature"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestCombinationManagementPostgresIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	s, ctx := f.s, t.Context()
	alice, _, cookie := profileHTTPMember(t, f, "combo-alice")
	cpa := &fakeTenantCPA{ownership: "credential_ownership_v1"}
	sidecar := httptest.NewServer(http.HandlerFunc(cpa.serve))
	t.Cleanup(sidecar.Close)
	base, _ := url.Parse(sidecar.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "sidecar-secret"))
	s.antigravity, s.anthropic = nil, nil
	s.config.EgressControlKey = strings.Repeat("k", 32)
	s.config.SuppliersEnabled = true
	if _, err := s.store.DB().ExecContext(ctx, `UPDATE marketplace_settings SET enabled=true,allow_member_suppliers=true,max_accounts_per_user=2`); err != nil {
		t.Fatal(err)
	}
	const admin = "/admin/cpa/api/codex/supplier-combinations"
	const tenant = "/admin/me/providers/codex/supplier-combinations"
	for _, tc := range []struct{ prefix, owner, session, path, list string }{
		{"a", "", f.cookie, admin, "/admin/upstream-accounts"},
		{"b", alice.ID, cookie, tenant, "/admin/me/providers"},
	} {
		repo := s.store.WithUpstreamOwner(tc.owner)
		actor := tc.owner
		if actor == "" {
			actor = f.owner.ID
		}
		members := []store.SupplierMember{{ID: tc.prefix + "000000000000001", Revision: 1}, {ID: tc.prefix + "000000000000002", Revision: 1}}
		for _, m := range members {
			if err := repo.CreateModelSupplier(ctx, store.ModelSupplier{ID: m.ID, BaseURL: "https://private.example/v1", Ciphertext: []byte("private"), Models: []string{"gpt-test"}}, "", store.EgressActor{UserID: actor}); err != nil {
				t.Fatal(err)
			}
		}
		create := map[string]any{"name": "日常对话", "members": members}
		coverage := map[string]any{"member_ids": []string{members[0].ID, members[1].ID}}
		if tc.owner == "" {
			f.send(t, "POST", tenant+"/coverage", coverage, cookie, 404)
			f.send(t, "POST", admin+"/coverage", coverage, cookie, 403)
		}
		checkCoverage := func() coverageReport {
			t.Helper()
			res := f.send(t, "POST", tc.path+"/coverage", coverage, tc.session, 200)
			var report coverageReport
			if err := json.Unmarshal(res.Body.Bytes(), &report); err != nil || len(report.Rows) == 0 || strings.Contains(res.Body.String(), "private") {
				t.Fatalf("invalid coverage report: %v", err)
			}
			return report
		}
		initial := checkCoverage()
		if initial.Model != "gpt-test" {
			t.Fatalf("wrong default model: %q", initial.Model)
		}
		coverage["model"] = initial.Model
		if got := initial.Rows[0]; !got.Conflict || len(got.Details) != 2 {
			t.Fatalf("missing conflicting members: %+v", got)
		}
		coverage["rules"] = []supplierDraft{
			{members[0].ID, &feature.Rule{Routes: []feature.Rule{{Only: []string{"alpha_search"}}, {Only: []string{"responses"}, Exclude: []string{"input_audio"}}}}},
			{members[1].ID, &feature.Rule{Only: []string{"input_audio"}, Exclude: []string{"video_read"}}},
		}
		if got := checkCoverage().Rows[0]; !got.Eligible || got.MatchedID != members[0].ID || got.MatchedRule != 2 {
			t.Fatalf("draft rules not applied: %+v", got)
		}
		delete(coverage, "rules")
		for _, field := range []string{"access_mode", "rule"} {
			invalid := map[string]any{"id": members[0].ID, "revision": 1, field: nil}
			f.send(t, "POST", tc.path+"/preview", map[string]any{"name": "无效配置", "members": []any{invalid, members[1]}}, tc.session, 400)
		}
		bad := f.send(t, "POST", tc.path+"/preview", create, tc.session, 409)
		if !strings.Contains(bad.Body.String(), "supplier_overlap") {
			t.Fatal(bad.Body)
		}
		f.send(t, "POST", tc.path, create, tc.session, 409)
		members[0].Rule = &feature.Rule{Only: []string{"responses"}, Exclude: []string{"input_audio"}}
		members[1].Rule = &feature.Rule{Only: []string{"input_audio"}}
		if tc.owner == "" {
			f.send(t, "POST", tenant, create, cookie, 404)
			f.send(t, "POST", admin, create, cookie, 403)
		}
		f.send(t, "POST", tc.path+"/preview", create, tc.session, 200)
		response := invitationResponse(t, f.send(t, "POST", tc.path, create, tc.session, 200))
		id := response["id"].(string)
		coverage["combination_id"] = id
		if got := checkCoverage().Rows[0]; !got.Eligible || got.MatchedID != members[0].ID {
			t.Fatalf("saved coverage: %+v", got)
		}
		path := tc.path + "/" + id
		list := f.send(t, "GET", tc.list, nil, tc.session, 200)
		if strings.Contains(list.Body.String(), "private.example") {
			t.Fatal("exposed supplier URL")
		}
		var result struct {
			Accounts []struct {
				ID        string
				Alias     string
				CanManage bool  `json:"can_manage"`
				Revision  int64 `json:"combination_revision"`
				Members   []struct {
					ID          string
					Revision    int64 `json:"supplier_revision"`
					WSAvailable bool  `json:"responses_ws_available"`
					WSEnabled   *bool `json:"responses_ws_enabled"`
				}
			}
		}
		if err := json.Unmarshal(list.Body.Bytes(), &result); err != nil || len(result.Accounts) != 1 {
			t.Fatalf("expected a single logical account: %s %v", list.Body, err)
		}
		item := result.Accounts[0]
		if item.ID != id || item.Alias != "日常对话" || !item.CanManage || item.Revision != 1 || len(item.Members) != 2 || item.Members[0].Revision != 2 {
			t.Fatalf("incomplete management response: %+v", item)
		}
		for _, m := range item.Members {
			if !m.WSAvailable || m.WSEnabled == nil || *m.WSEnabled {
				t.Fatalf("missing or unsafe WebSocket default for %s", m.ID)
			}
		}
		if tc.owner == "" {
			if accounts, err := repo.EligibleUpstreamAccounts(ctx, alice.ID, []string{id}); err != nil || len(accounts) != 0 {
				t.Fatalf("exclusive access leaked: %v %v", accounts, err)
			}
			f.send(t, "PUT", "/admin/upstream-accounts/"+id+"/status", map[string]bool{"enabled": false}, tc.session, 200)
			f.send(t, "PUT", "/admin/upstream-accounts/"+id+"/status", map[string]bool{"enabled": true}, tc.session, 200)
			f.send(t, "PUT", "/admin/upstream-accounts/"+members[0].ID+"/status", map[string]bool{"enabled": false}, tc.session, 404)
			f.send(t, "PUT", "/admin/cpa/api/codex/suppliers/"+members[0].ID+"/rule", map[string]any{"revision": 2, "rule": feature.Rule{}}, tc.session, 409)
		} else if count, err := repo.CountTenantAccounts(ctx, tc.owner); err != nil || count != 2 {
			t.Fatalf("tenant count %d, %v", count, err)
		}
		members[0].Rule, members[1].Rule = members[1].Rule, members[0].Rule
		members[0].Revision, members[1].Revision = 2, 2
		edit := map[string]any{"name": "已更名", "revision": 1, "members": members}
		f.send(t, "PUT", path, edit, tc.session, 200)
		f.send(t, "PUT", path, edit, tc.session, 409)
		f.send(t, "DELETE", path, map[string]int{"revision": 2}, tc.session, 200)
		standalone, err := repo.ModelSuppliers(ctx)
		if err != nil || len(standalone) != 2 {
			t.Fatalf("detached suppliers: %v", err)
		}
		if tc.owner == "" {
			ids := []string{members[0].ID, members[1].ID}
			for uid, want := range map[string]int{alice.ID: 0, f.owner.ID: 2} {
				if eligible, err := repo.EligibleUpstreamAccounts(ctx, uid, ids); err != nil || len(eligible) != want {
					t.Fatalf("unexpected detached account access for %s: %v %v", uid, eligible, err)
				}
			}
		}
		for _, m := range standalone {
			if m.CombinationID != "" || m.Enabled {
				t.Fatalf("unexpected access after dissolution for %s", m.ID)
			}
		}
	}
}
