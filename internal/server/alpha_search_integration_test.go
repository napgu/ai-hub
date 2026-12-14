//go:build integration

package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

// Use the real mux, model route, authorization, funding and quota tables.
// Only the CPA plugin and its upstream search response are simulated.
func TestAlphaSearchPostgresIntegration(t *testing.T) {
	const model, account = "gpt-6-astra", "1122334455667788"
	const request = `{"model":"alias","id":"session","commands":{"search_query":[{"q":"test"}]},"settings":{"model":"alias"},"stream":false}`
	const result = `{"output":"ok","encrypted_output":"opaque","results":[{"future":true}]}`
	f := newInvitationHTTPFixture(t)
	s, repo, ctx := f.s, f.s.store, t.Context()
	h := newResponsesWebSocketTestHarness(t)
	s.config.KeyPepper = h.server.config.KeyPepper
	s.config.BodyLimit = 64 << 20
	s.config.SuppliersEnabled = true
	s.config.Limits = config.Limits{KeyRPM: 100, UserRPM: 100, KeyConcurrent: 1, UserConcurrent: 1, GlobalConcurrent: 10, KeyRequestsPerDay: 3}
	pricing, err := config.DefaultUsagePricing()
	if err != nil {
		t.Fatal(err)
	}
	s.config.UsagePricing = pricing
	if err := repo.SyncModelAccessCatalog(ctx, pricing.ManageableModelNames()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth')`, account); err != nil {
		t.Fatal(err)
	}
	device, err := repo.CreateDevice(ctx, store.CreateDeviceParams{UserID: f.owner.ID, Name: "Codex"})
	if err != nil {
		t.Fatal(err)
	}
	key, err := repo.CreateAPIKey(ctx, store.CreateAPIKeyParams{
		UserID: f.owner.ID, DeviceID: device.ID, Name: "Codex", ModelAllowlist: []string{model},
		PublicID: h.database.publicID, KeyPrefix: h.database.keyPrefix, KeyHash: h.database.keyHash,
		SecretCiphertext: h.database.secretCiphertext, ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	project, err := repo.CreateProject(ctx, store.CreateProjectParams{UserID: f.owner.ID, Slug: "search", Name: "Search"})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, "PUT", "/admin/model-routes", map[string]any{"routes": []map[string]string{{"source_model": "alias", "target_model": model}}}, f.cookie, 200)

	var calls, releases atomic.Int32
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts/capabilities"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.AccountAccessProtocolV1, "group_upstream_account_scope": gatewayproxy.GroupUpstreamAccountScopeV1})
		case pluginPath("upstream-accounts/quota"):
			// The background quota guard may run after allocation.
			writeJSON(w, 409, map[string]string{"error": "quota_not_observed"})
		case pluginPath("upstream-accounts/alpha-search"):
			writeJSON(w, 200, map[string]string{"protocol": "alpha_search_v1"})
		case pluginPath("upstream-accounts/alpha-search/complete"):
			releases.Add(1)
			writeJSON(w, 200, map[string]string{"status": "ok"})
		case "/v1/alpha/search":
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer internal" || r.Header.Get("X-Codex-Gateway-User") != f.owner.ID ||
				r.Header.Get("X-Codex-Gateway-Affinity") != upstreamAffinityScope(s.config.KeyPepper, key.ID) {
				t.Error("missing search credentials or caller identity")
			}
			got, err := io.ReadAll(r.Body)
			if err != nil || string(got) != strings.Replace(request, "alias", model, 1) {
				t.Errorf("wrong routed search payload: %s %v", got, err)
			}
			reportAllocation(t, s, store.UpstreamProviderCodex, r, account)
			w.Header().Set("Content-Type", "application/json")
			if calls.Add(1) == 3 {
				// A 200 with an invalid result is not a billable success.
				_, _ = io.WriteString(w, `{"error":"failed"}`)
				return
			}
			_, _ = io.WriteString(w, result)
		default:
			t.Errorf("unexpected CPA route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))
	useLedger(s, s.upstream)

	send := func(status int, want string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/alpha/search", strings.NewReader(request))
		r.Header.Set("Authorization", "Bearer "+h.apiKey)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Codex-Project", project.Slug)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, status, want)
		}
		return w.Header().Get(httpx.RequestIDHeader)
	}
	check := func(requestID, state, cost string) {
		t.Helper()
		var ok bool
		err := repo.DB().QueryRowContext(ctx, `SELECT u.endpoint='alpha.search' AND u.requested_model='alias' AND u.model=$2
			AND u.project_id=$3 AND u.upstream_account_id=$4 AND u.api_key_id=$5 AND u.state=$6
			AND u.input_tokens=0 AND u.output_tokens=0 AND u.first_token_at IS NULL
			AND b.state='settled' AND b.billing_mode='alpha_search'
			AND b.actual_cost_usd=$7::numeric AND b.charged_usd=$7::numeric
			AND q.state='settled' AND q.actual_tokens=0
			AND NOT EXISTS(SELECT 1 FROM concurrency_leases WHERE request_id=$1)
			FROM usage_requests u JOIN billing_reservations b USING(request_id)
			JOIN quota_reservations q USING(request_id) WHERE request_id=$1`,
			requestID, model, project.ID, account, key.ID, state, cost).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("search %s did not settle as %s for %s USD: %v", requestID, state, cost, err)
		}
	}
	// A zero price still exercises permission, allocation, usage and quota.
	check(send(200, result), "completed", "0")
	price := invitationResponse(t, f.send(t, "GET", alphaSearchPricePath, nil, f.cookie, 200))
	f.send(t, "PUT", alphaSearchPricePath, map[string]any{"usd_per_request": "0.0123", "revision": price["revision"], "operation_id": uuid.NewString(), "reason": "search integration test"}, f.cookie, 200)
	send(429, "insufficient_quota")
	if _, err := repo.PutSubscription(ctx, store.PutSubscriptionParams{
		BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "test searches"},
		UserID:             f.owner.ID, Name: "Search test", ModelIDs: []string{model}, Tier: store.BillingTierDay, AllowanceUSD: "1",
	}); err != nil {
		t.Fatal(err)
	}
	check(send(200, result), "completed", "0.0123")
	check(send(502, "upstream_invalid_search_response"), "failed", "0")
	send(429, "quota_daily_requests_exceeded")
	if calls.Load() != 3 || releases.Load() != 3 {
		t.Fatalf("CPA calls=%d releases=%d", calls.Load(), releases.Load())
	}
}
