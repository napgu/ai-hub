//go:build integration

package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

func combinationRoutingFixture(t *testing.T) alphaSearchHTTPFixture {
	t.Helper()
	f := newAlphaSearchHTTPFixture(t)
	f.s.config.Limits.KeyRequestsPerDay = 100
	if _, err := f.s.store.AdjustUserBalance(t.Context(), store.AdjustUserBalanceParams{
		BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "test routing"},
		UserID:             f.owner.ID, USDAmount: "10",
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func sendRoutedResponse(t *testing.T, f alphaSearchHTTPFixture, body string, status int, want string) string {
	t.Helper()
	r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Session-Id", "same-chat")
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != status || !strings.Contains(w.Body.String(), want) {
		t.Fatalf("response %d %s, want %d %s", w.Code, w.Body.String(), status, want)
	}
	return w.Header().Get(httpx.RequestIDHeader)
}

const (
	combinationPlain = `{"model":"alias","input":"hello"}`
	combinationVideo = `{"model":"alias","input":"hello","tools":[{"type":"video_read","execution":"client"}]}`
)

// Use two distinct encrypted keys in the same chat. Verify logical selection,
// real forwarding, resource isolation, settlement and monitoring end-to-end.
func TestCombinationRoutingPostgresIntegration(t *testing.T) {
	f := combinationRoutingFixture(t)
	s, ctx := f.s, t.Context()
	repo := s.store.WithUpstreamProvider("codex")
	const a, b = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	s.upstream = nil
	actor := store.EgressActor{UserID: f.owner.ID}
	for id, rule := range map[string]feature.Rule{
		a: {Only: []string{"responses"}, Exclude: []string{"video_read"}, OnlyModels: []string{searchTestModel}},
		b: {Only: []string{"video_read"}, ExcludeModels: []string{searchTestDeniedModel}},
	} {
		key, err := security.EncryptSupplierKey(s.config.APIKeyEncryptionKey, id, "sk-"+id)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateModelSupplier(ctx, store.ModelSupplier{ID: id, Provider: "codex", Rule: rule,
			BaseURL: s.localSupplierBase("v1"), Models: []string{searchTestModel, searchTestDeniedModel}, Ciphertext: key}, "", actor); err != nil {
			t.Fatal(err)
		}
	}
	combination, err := repo.SaveSupplierCombination(ctx, store.SupplierCombination{
		Name: "日常对话", AccessMode: "shared", Members: []store.SupplierMember{{ID: a, Revision: 1}, {ID: b, Revision: 1}},
	}, false, false, actor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().ExecContext(ctx, `UPDATE billing_channels SET provider_mode='selected' WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO billing_channel_accounts(channel_id,account_id) SELECT id,$1 FROM billing_channels WHERE is_default`, combination.ID); err != nil {
		t.Fatal(err)
	}
	if got := s.responseSupplierCatalog(ctx, f.owner.ID, map[string]struct{}{searchTestModel: {}, searchTestDeniedModel: {}}); !slices.Equal(got, []string{searchTestModel}) {
		t.Fatalf("wrong combination model catalog: %v", got)
	}
	s.mux.HandleFunc("POST "+s.config.PublicURL.Host+"/v1/responses", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer sk-")
		if id != a && id != b || s.supplierRuntime.active(id) != 1 || s.supplierRuntime.active(combination.ID) != 1 {
			t.Error("unexpected key or active slot count")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(raw), searchTestModel) || strings.Contains(string(raw), "video_read") != (id == b) {
			t.Error("wrong request, model or executor")
		}
		writeJSON(w, 200, map[string]any{"id": "resp_" + id, "model": searchTestModel, "usage": map[string]int{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12}})
	})
	send := func(body, id string) {
		t.Helper()
		requestID := sendRoutedResponse(t, f, body, 200, "resp_"+id)
		var valid bool
		err := repo.DB().QueryRowContext(ctx, `SELECT count(*)=1 AND bool_and(u.upstream_account_id=$2 AND u.combination_id=$3 AND u.combination_name=$4
			AND l.upstream_account_id=$2 AND l.combination_id=$3 AND b.state='settled' AND b.charged_usd>0)
			FROM usage_requests u JOIN billing_ledger_entries l USING(request_id)
			JOIN billing_reservations b USING(request_id)
			WHERE u.request_id=$1 AND l.entry_type='usage_charge'`, requestID, id, combination.ID, combination.Name).Scan(&valid)
		if err != nil || !valid {
			t.Fatalf("member usage or single charge mismatch for %s: %v", requestID, err)
		}
	}
	send(combinationPlain, a)
	send(combinationVideo, b)
	sendRoutedResponse(t, f, strings.TrimSuffix(combinationVideo, "}")+`,"previous_response_id":"resp_`+a+`"}`, 409, "upstream_resource_conflict")
	send(strings.TrimSuffix(combinationPlain, "}")+`,"previous_response_id":"resp_`+a+`"}`, a)
	if err := repo.SetModelSupplierEnabled(ctx, combination.ID, false); err != nil {
		t.Fatal(err)
	}
	sendRoutedResponse(t, f, combinationPlain, 503, "upstream_feature_unavailable")
	if _, err := repo.SaveSupplierCombination(ctx, store.SupplierCombination{ID: combination.ID, Revision: combination.Revision}, false, true, actor); err != nil {
		t.Fatal(err)
	}
	// Dissolving the only authorized combination cannot make its members
	// directly accessible or restore a sticky binding.
	sendRoutedResponse(t, f, combinationPlain, 503, "upstream_account_unavailable")
	monitor, err := repo.Monitoring(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, row := range monitor.Recent {
		if row.State != "completed" {
			continue
		}
		seen++
		if row.UpstreamAccountID == nil || *row.UpstreamAccountID != combination.ID || row.UpstreamAlias == nil || *row.UpstreamAlias != combination.Name {
			t.Fatalf("member leaked in monitoring after dissolution: %+v", row)
		}
	}
	if seen != 3 {
		t.Fatalf("expected three attributed requests, got %d", seen)
	}
}

// With no API key suppliers or feature switch, OAuth constraints still apply
// before CPA sees the request, and the dispatch token guards the final pick.
func TestOAuthOnlyRoutingPostgresIntegration(t *testing.T) {
	f := combinationRoutingFixture(t)
	s, ctx := f.s, t.Context()
	repo := s.store.WithUpstreamProvider("codex")
	s.config.SuppliersEnabled = false
	const a, b = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	actor := store.EgressActor{UserID: f.owner.ID}
	for id, rule := range map[string]feature.Rule{
		a: {Only: []string{"responses"}, Exclude: []string{"video_read"}, OnlyModels: []string{searchTestModel}},
		b: {Only: []string{"video_read"}, Policy: "strict", ExcludeModels: []string{searchTestModel, searchTestDeniedModel}},
	} {
		if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth')`, id); err != nil {
			t.Fatal(err)
		}
		if err := repo.ReplaceOAuthRule(ctx, id, 1, rule, actor); err != nil {
			t.Fatal(err)
		}
	}
	s.config.SidecarToken = "sidecar-test-secret"
	var calls atomic.Int32
	var edit, unrestricted, scoped atomic.Bool
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts"):
			if unrestricted.Load() {
				t.Error("default-only rules triggered unnecessary account discovery")
			}
			var accounts []gatewayproxy.UpstreamAccount
			for _, id := range []string{a, b} {
				accounts = append(accounts, gatewayproxy.UpstreamAccount{ID: id, DisplayName: "official", MaskedEmail: "o***@example.com", Plan: "unknown", Status: "available", CliproxyStatus: "active", GatewayManualStatus: "enabled", GatewayQuotaStatus: "available", LastSyncedAt: time.Now().UTC()})
			}
			writeJSON(w, 200, map[string]any{"accounts": accounts})
		case pluginPath("upstream-accounts/capabilities"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.AccountAccessProtocolV1, "group_upstream_account_scope": gatewayproxy.GroupUpstreamAccountScopeV1})
		case "/v1/responses":
			calls.Add(1)
			var scope []gatewayproxy.AllocationGroup
			if (!unrestricted.Load() || scoped.Load()) && (json.Unmarshal([]byte(r.Header.Get("X-Codex-Gateway-Groups")), &scope) != nil || len(scope) != 1 || !slices.Equal(scope[0].AccountIDs, []string{a})) {
				t.Error("CPA could retry an ineligible account")
			}
			report := func(id string) int {
				result := httptest.NewRecorder()
				body := attemptBody(map[string]string{"request_token": r.Header.Get("X-Codex-Gateway-Request"), "user_id": f.owner.ID, "account_id": id})
				s.recordUpstreamAttempt(result, attemptRequest("/internal/upstream-accounts/attempt", body))
				return result.Code
			}
			if (!unrestricted.Load() || scoped.Load()) && report(b) != 403 {
				t.Error("out-of-scope account accepted")
			}
			if edit.Load() {
				revision := int64(2)
				if unrestricted.Load() {
					revision = 4
				}
				if err := repo.ReplaceOAuthRule(ctx, a, revision, feature.Rule{ExcludeModels: []string{searchTestModel}}, actor); err != nil {
					t.Error(err)
				}
				if got := report(a); got != 503 {
					t.Errorf("stale route accepted, got %d", got)
				}
				writeJSON(w, 503, map[string]any{"error": map[string]string{"code": "gateway_allocation_unavailable"}})
				return
			}
			if got := report(a); got != 204 {
				t.Errorf("permitted official account rejected with %d", got)
			}
			writeJSON(w, 200, map[string]any{"id": "resp_official", "model": searchTestModel, "usage": map[string]int{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))
	useLedger(s, s.upstream)
	allowed := map[string]struct{}{searchTestModel: {}, searchTestDeniedModel: {}}
	s.filterOAuthCatalog(ctx, f.owner.ID, allowed, nil, nil)
	if _, ok := allowed[searchTestModel]; !ok || len(allowed) != 1 {
		t.Fatalf("wrong OAuth catalog %v", allowed)
	}
	sendRoutedResponse(t, f, combinationPlain, 200, "resp_official")
	sendRoutedResponse(t, f, combinationVideo, 503, "upstream_feature_unavailable")
	edit.Store(true)
	sendRoutedResponse(t, f, combinationPlain, 503, "upstream_allocation_unavailable")
	sendRoutedResponse(t, f, combinationPlain, 503, "upstream_feature_unavailable")
	if calls.Load() != 2 {
		t.Fatalf("unexpected CPA calls %d", calls.Load())
	}

	// A default-only configuration takes the original direct CPA path.
	// Setting the first real rule while this request is in flight must
	// still be caught by the final /attempt callback.
	for id, rev := range map[string]int64{a: 3, b: 2} {
		if err := repo.ReplaceOAuthRule(ctx, id, rev, feature.Rule{Match: "declared", Policy: "mixed"}, actor); err != nil {
			t.Fatal(err)
		}
	}
	unrestricted.Store(true)
	edit.Store(false)
	// Direct CPA forwarding must also receive an explicit account pool when
	// there are no OAuth rules, and the dispatch ledger must enforce it.
	scoped.Store(true)
	if _, err := repo.DB().ExecContext(ctx, `UPDATE billing_channels SET provider_mode='selected' WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO billing_channel_accounts(channel_id,account_id) SELECT id,$1 FROM billing_channels WHERE is_default`, a); err != nil {
		t.Fatal(err)
	}
	sendRoutedResponse(t, f, combinationPlain, 200, "resp_official")
	scoped.Store(false)
	if _, err := repo.DB().ExecContext(ctx, `UPDATE billing_channels SET provider_mode='all' WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	sendRoutedResponse(t, f, combinationPlain, 200, "resp_official")
	edit.Store(true)
	sendRoutedResponse(t, f, combinationPlain, 503, "upstream_allocation_unavailable")
	if calls.Load() != 5 {
		t.Fatalf("unexpected direct CPA calls %d", calls.Load())
	}

	// With no OAuth rule and no supplier integration, overlapping group and
	// personal pools still fit CPA's protocol by pinning a single account.
	unrestricted.Store(false)
	edit.Store(false)
	if err := repo.ReplaceOAuthRule(ctx, a, 5, feature.Rule{Match: "declared", Policy: "mixed"}, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().ExecContext(ctx, `UPDATE billing_channels SET provider_mode='selected' WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().ExecContext(ctx, `WITH extra AS (
		INSERT INTO upstream_accounts(id,provider,status,credential_kind)
		SELECT lpad(to_hex(n),16,'0'),'codex','available','oauth' FROM generate_series(1,219) n RETURNING id)
		INSERT INTO billing_channel_accounts(channel_id, account_id)
		SELECT c.id,extra.id FROM billing_channels c CROSS JOIN extra WHERE c.is_default`); err != nil {
		t.Fatal(err)
	}
	write := func() store.BillingWriteParams {
		return store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "large overlapping pools"}
	}
	group, err := s.store.PutGroup(ctx, store.PutGroupParams{BillingWriteParams: write(), Name: "large pool", LimitUSD: "5", Period: "day", ModelIDsSet: true, ModelIDs: []string{searchTestModel}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.SetGroupMembers(ctx, store.SetGroupMembersParams{BillingWriteParams: write(), GroupID: group.ID, Action: "add", UserIDs: []string{f.owner.ID}}); err != nil {
		t.Fatal(err)
	}
	requestID := sendRoutedResponse(t, f, combinationPlain, 200, "resp_official")
	var pools int
	if err := repo.DB().QueryRowContext(ctx, `SELECT count(*) FROM billing_reservation_layers WHERE request_id=$1 AND cardinality(account_ids)=220`, requestID).Scan(&pools); err != nil || pools != 2 {
		t.Fatalf("expected two complete pools after dispatch: %d, %v", pools, err)
	}
}

func TestChannelModelCatalogPostgresIntegration(t *testing.T) {
	f := combinationRoutingFixture(t)
	s, ctx := f.s, t.Context()
	const a, b = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	repo := s.store.WithUpstreamProvider("codex")
	sqlExec := func(query string, args ...any) {
		t.Helper()
		if _, err := repo.DB().ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	sqlExec(`INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth'),($2,'codex','available','oauth')`, a, b)
	sqlExec(`UPDATE billing_channels SET provider_mode='selected' WHERE is_default`)
	if err := repo.ReplaceOAuthRule(ctx, a, 1, feature.Rule{ExcludeModels: []string{searchTestModel}}, store.EgressActor{UserID: f.owner.ID}); err != nil {
		t.Fatal(err)
	}
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts"):
			var accounts []gatewayproxy.UpstreamAccount
			for _, id := range []string{a, b} {
				accounts = append(accounts, gatewayproxy.UpstreamAccount{ID: id, DisplayName: "official", MaskedEmail: "o***@example.com", Plan: "unknown", Status: "available", CliproxyStatus: "active", GatewayManualStatus: "enabled", GatewayQuotaStatus: "available", LastSyncedAt: time.Now().UTC()})
			}
			writeJSON(w, 200, map[string]any{"accounts": accounts})
		case "/v1/models":
			writeJSON(w, 200, map[string]any{"object": "list", "data": []map[string]string{{"id": searchTestModel, "object": "model"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))
	s.antigravity, s.anthropic = nil, nil
	useLedger(s, s.upstream)
	catalog := func(want bool) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		r.Header.Set("Authorization", "Bearer "+f.token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), searchTestModel) != want {
			t.Fatalf("catalog %d %s, want model=%v", w.Code, w.Body, want)
		}
	}
	catalog(false)
	sqlExec(`INSERT INTO billing_channel_accounts(channel_id,account_id) SELECT id,$1 FROM billing_channels WHERE is_default`, a)
	catalog(false) // B is unrestricted, but cannot override A's rule.
	sqlExec(`UPDATE billing_channel_accounts SET account_id=$1 WHERE account_id=$2`, b, a)
	catalog(true)
	sqlExec(`DELETE FROM billing_channel_models WHERE model=$1`, searchTestModel)
	catalog(false)
}
