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

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestImagesOAuthPostgresIntegration(t *testing.T) {
	const (
		model      = config.DefaultImageModel
		account    = "1122334455667788"
		pricePath  = "/admin/billing/images-price"
		generate   = gatewayproxy.ImagesGenerationsPath
		edit       = gatewayproxy.ImagesEditsPath
		generation = `{"prompt":"private","n":2}`
		generated  = `{"data":[{"b64_json":"YQ=="},{"b64_json":"Yg=="}],"usage":{"input_tokens":10,"output_tokens":50,"total_tokens":60}}`
		editing    = `{"model":"alias","images":[{"image_url":"data:image/png;base64,YQ=="}],"prompt":"edit","stream":true}`
		edited     = "event: image_edit.completed\ndata: " + `{"type":"image_edit.completed","b64_json":"YQ=="}` + "\n\n"
	)
	f := newImagesHTTPFixture(t)
	s, repo, ctx := f.s, f.s.store, t.Context()
	s.config.SuppliersEnabled = false // Exercise the CPA-only registry, separately from mixed routing.
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth')`, account); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts/capabilities"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.AccountAccessProtocolV1, "group_upstream_account_scope": gatewayproxy.GroupUpstreamAccountScopeV1})
		case pluginPath("upstream-accounts/quota"):
			writeJSON(w, 409, map[string]string{"error": "quota_not_observed"})
		case generate, edit:
			if r.Header.Get("Authorization") != "Bearer internal" || r.Header.Get("X-Codex-Gateway-User") != f.owner.ID ||
				r.Header.Get("X-Codex-Gateway-Affinity") != upstreamAffinityScope(s.config.KeyPepper, f.keyID) || r.Header.Get("Cookie") != "" {
				t.Error("unexpected upstream credentials")
			}
			reportAllocation(t, s, "codex", r, account)
			data, err := io.ReadAll(r.Body)
			if err != nil || int64(len(data)) != r.ContentLength {
				t.Error("invalid forwarded body length")
			}
			if calls.Add(1) == 3 {
				writeJSON(w, 200, map[string]any{"error": "private"})
				return
			}
			if r.URL.Path == generate {
				if string(data) != `{"model":"gpt-image-2","prompt":"private","n":2}` {
					t.Error("missing default model")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, generated)
			} else {
				if string(data) != strings.Replace(editing, "alias", model, 1) {
					t.Error("bad model alias rewrite")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, edited)
			}
		default:
			t.Errorf("unexpected CPA request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))
	useLedger(s, s.upstream)

	send := func(path, body string, status int, want string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+f.token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Codex-Project", "search")
		r.Header.Set("Cookie", "private")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Body.String(), want) || status == 200 && w.Body.String() != want || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%s: got %d %s, want %d %s", path, w.Code, w.Body, status, want)
		}
		return w.Header().Get(httpx.RequestIDHeader)
	}
	check := func(id, endpoint, state, amount string, tokens int) {
		t.Helper()
		var ok bool
		err := repo.DB().QueryRowContext(ctx, `SELECT u.endpoint=$2 AND u.model=$3 AND u.project_id=$4 AND u.api_key_id=$5
			AND u.upstream_account_id=$6 AND u.state=$7 AND u.input_tokens+u.output_tokens=$8 AND u.request_bytes>0
			AND b.state='settled' AND b.billing_mode='images' AND b.charged_usd=$9::numeric AND b.actual_cost_usd=$9::numeric
			AND q.state='settled' AND q.actual_tokens=$8 AND NOT EXISTS(SELECT 1 FROM concurrency_leases WHERE request_id=$1)
			FROM usage_requests u JOIN billing_reservations b USING(request_id) JOIN quota_reservations q USING(request_id)
			WHERE request_id=$1`, id, endpoint, model, f.projectID, f.keyID, account, state, tokens, amount).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("incorrect %s settlement for %s: %v", endpoint, id, err)
		}
		u, err := repo.GetUsageRequest(ctx, id)
		if err != nil || !slices.Contains(u.RouteFeatures, strings.ReplaceAll(endpoint, ".", "_")) || slices.Contains(u.RouteFeatures, "stream") != (endpoint == "images.edits") {
			t.Fatalf("wrong routing facts %+v: %v", u, err)
		}
	}
	send(generate, `{"model":"gpt-image-1.5","prompt":"draw"}`, 403, "model_not_allowed")
	setAccess := func(enabled bool) {
		t.Helper()
		if _, err := repo.SetUserModelAccess(ctx, store.SetUserModelAccessParams{
			ModelAccessWriteParams: store.ModelAccessWriteParams{ActorUserID: f.owner.ID, Reason: "images test"},
			Scope:                  store.ModelAccessScopeSelected, UserIDs: []string{f.owner.ID}, Model: model, Enabled: enabled,
		}); err != nil {
			t.Fatal(err)
		}
	}
	setAccess(false)
	send(edit, editing, 403, "model_not_allowed")
	setAccess(true)
	send(generate, generation, 429, "insufficient_quota")
	if calls.Load() != 0 {
		t.Fatal("rejected request reached upstream")
	}
	if _, err := repo.PutSubscription(ctx, store.PutSubscriptionParams{
		BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "images test"},
		UserID:             f.owner.ID, Name: "Images test", ModelIDs: []string{model}, Tier: store.BillingTierDay, AllowanceUSD: "1",
	}); err != nil {
		t.Fatal(err)
	}
	price := invitationResponse(t, f.send(t, "GET", pricePath, nil, f.cookie, 200))
	if price["usd_per_request"] != "0.05" {
		t.Fatalf("initial price %v", price)
	}
	check(send(generate, generation, 200, generated), "images.generations", "completed", "0.05", 60)
	update := map[string]any{"usd_per_request": "0.017", "revision": price["revision"], "operation_id": uuid.NewString(), "reason": "test image edits"}
	f.send(t, "PUT", pricePath, update, f.cookie, 200)
	update["operation_id"] = uuid.NewString()
	f.send(t, "PUT", pricePath, update, f.cookie, 409)
	check(send(edit, editing, 200, edited), "images.edits", "completed", "0.017", 0)
	check(send(generate, generation, 502, "upstream_invalid_image_response"), "images.generations", "failed", "0", 0)
	send(generate, generation, 429, "quota_daily_requests_exceeded")
	if calls.Load() != 3 {
		t.Fatalf("wrong number of CPA requests: %d", calls.Load())
	}
	var report globalUsageResponse
	w := f.send(t, "GET", "/admin/usage/global?all=true&model="+model, nil, f.cookie, 200)
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.Summary.Usage.Requests != 3 || report.Summary.Usage.ActualCostUSD != "0.067000" {
		t.Fatalf("unexpected images summary: %+v, %v", report.Summary, err)
	}
}
