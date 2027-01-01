//go:build integration

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestRetiredIDsInStaleSidecarSnapshots(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	const retained, purged, live, fresh = "a000000000000001", "a000000000000002", "b000000000000001", "b000000000000002"
	for _, id := range []string{retained, purged, live} {
		if err := f.s.store.EnsureUpstreamAccount(t.Context(), id, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.store.DB().ExecContext(t.Context(), `INSERT INTO retention_seller_usage_daily
		(usage_at,seller_user_id,user_id,plan_id,model,upstream_account_id,request_count,input_tokens,output_tokens,charged_usd)
		VALUES(now(),gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),'model',$1,1,10,20,1)`, retained); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{retained, purged} {
		if err := f.s.store.ReleaseUpstreamAccount(t.Context(), id, store.EgressActor{UserID: f.owner.ID}); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate a replica still advertising both retired credentials alongside
	// a current account and a fresh credential the gateway has not synced.
	cpa := &fakeTenantCPA{accounts: []string{retained, live, purged, fresh}}
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == pluginPath("model-identification/capabilities") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"protocol": gatewayproxy.ModelIdentificationCPAProtocol})
			return
		}
		cpa.serve(w, r)
	}))
	t.Cleanup(sidecar.Close)
	base, _ := url.Parse(sidecar.URL)
	f.s.upstream = withManagement(gatewayproxy.New(base, "sidecar-secret"))
	for _, path := range []string{"/admin/upstream-accounts/concurrency", "/admin/model-identifications/options"} {
		response := f.send(t, http.MethodGet, path, nil, f.cookie, http.StatusOK)
		var result struct{ Accounts []struct{ ID string } }
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Accounts) != 2 || result.Accounts[0].ID != live || result.Accounts[1].ID != fresh {
			t.Fatalf("%s returned %+v", path, result.Accounts)
		}
	}
	for _, id := range []string{retained, purged} {
		options := f.send(t, http.MethodGet, "/admin/model-identifications/options?account_id="+id, nil, f.cookie, http.StatusConflict)
		run := f.send(t, http.MethodPost, "/admin/model-identifications/runs", map[string]string{"account_id": id, "model": "gpt-test"}, f.cookie, http.StatusConflict)
		for _, response := range []*httptest.ResponseRecorder{options, run} {
			if !strings.Contains(response.Body.String(), "model_identification_account_not_found") {
				t.Fatalf("unexpected retired selection error: %s", response.Body)
			}
		}
	}
}
