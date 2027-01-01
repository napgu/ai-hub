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
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

// Exercise the HTTP mux, routed model, OAuth attribution, real quota and
// ledger. Only the CPA side of the request is simulated.
func TestChatCompletionsBillingPostgresIntegration(t *testing.T) {
	const (
		model     = "gpt-5.4-mini"
		account   = "1122334455667788"
		path      = "/v1/chat/completions"
		body      = `{"model":"alias","messages":[{"role":"user","content":"hi"}]`
		stream    = body + `,"stream":true`
		include   = stream + `,"stream_options":{"include_usage":true}}`
		priority  = stream + `,"service_tier":"priority"}`
		metadata  = `"id":"chatcmpl-example","created":123456,"model":"gpt-5.4-mini","service_tier":"default"`
		usage     = `,"usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":40},"completion_tokens":25,"completion_tokens_details":{"reasoning_tokens":10},"total_tokens":125}`
		message   = `{"object":"chat.completion",` + metadata + `,"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]`
		chunk     = `data: {"object":"chat.completion.chunk",` + metadata
		delta     = chunk + `,"choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}` + "\n\n"
		finish    = chunk + `,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]`
		done      = "data: [DONE]\n\n"
		inline    = delta + finish + usage + "}\n\n"
		separate  = delta + finish + "}\n\n" + chunk + `,"choices":[]` + usage + "}\n\n"
		responses = `{"object":"response","model":"gpt-5.4-mini","status":"completed","service_tier":"default","output":[],"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":40},"output_tokens":25,"output_tokens_details":{"reasoning_tokens":10},"total_tokens":125}}`
		// (60 uncached × $0.75 + 40 cached × $0.075 + 25 output × $4.50) / 1M.
		// The ten reasoning tokens are already part of the 25 output tokens.
		cost = "0.000160500000"
	)
	f := newPerRequestHTTPFixture(t, model)
	s, repo, ctx := f.s, f.s.store, t.Context()
	s.config.Limits.KeyRequestsPerDay = 100
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth')`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.PutSubscription(ctx, store.PutSubscriptionParams{
		BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "Chat billing"},
		UserID:             f.owner.ID, Name: "Chat", ModelIDs: []string{model}, Tier: store.BillingTierDay, AllowanceUSD: "1",
	}); err != nil {
		t.Fatal(err)
	}

	type scenario struct {
		name, path, request, reply string
		status                     int // zero means the stream must be aborted after the first delta
		charge                     string
	}
	var current atomic.Pointer[scenario]
	var calls atomic.Int32
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts"):
			writeJSON(w, 200, map[string]any{"accounts": []gatewayproxy.UpstreamAccount{{
				ID: account, DisplayName: "official", MaskedEmail: "o***@example.com", Plan: "unknown",
				Status: "available", CliproxyStatus: "active", GatewayManualStatus: "enabled",
				GatewayQuotaStatus: "available", LastSyncedAt: time.Now().UTC(),
			}}})
			return
		case pluginPath("upstream-accounts/funding-layers"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.GroupUpstreamAccountLayersV1})
			return
		case pluginPath("upstream-accounts/capabilities"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.AccountAccessProtocolV1, "group_upstream_account_scope": gatewayproxy.GroupUpstreamAccountScopeV1})
			return
		case pluginPath("upstream-accounts/quota"):
			writeJSON(w, 409, map[string]string{"error": "quota_not_observed"})
			return
		}
		tc := current.Load()
		calls.Add(1)
		wantPath := tc.path
		if wantPath == "/v1" {
			wantPath = path
		}
		if r.Method != http.MethodPost || r.URL.RequestURI() != wantPath || r.Header.Get("Authorization") != "Bearer internal" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("X-Codex-Gateway-User") != f.owner.ID ||
			r.Header.Get("X-Codex-Gateway-Affinity") != upstreamAffinityScope(s.config.KeyPepper, f.keyID) {
			t.Errorf("unexpected CPA request or missing trusted identity on %s", r.URL.Path)
		}
		got, err := io.ReadAll(r.Body)
		if err != nil || string(got) != strings.Replace(tc.request, "alias", model, 1) {
			t.Errorf("unexpected CPA payload: %s (%v)", got, err)
		}
		reportAllocation(t, s, store.UpstreamProviderCodex, r, account)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(tc.reply, "data:") {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		_, _ = io.WriteString(w, tc.reply)
	}))
	defer cpa.Close()
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))
	useLedger(s, s.upstream)

	var rollupDay time.Time
	for _, tc := range []scenario{
		{"Responses baseline", "/v1/responses", `{"model":"alias","input":"hi"}`, responses, 200, cost},
		{"Chat JSON", path, body + "}", message + usage + "}", 200, cost},
		{"stream default", path, stream + "}", inline + done, 200, cost},
		{"alias stream usage off", "/v1", stream + `,"stream_options":{"include_usage":false}}`, inline + done, 200, cost},
		{"stream usage on", path, include, inline + done, 200, cost},
		{"separate usage block", path, include, separate + done, 200, cost},
		{"missing JSON usage", path, body + "}", message + "}", 502, "0"},
		{"missing SSE usage", path, include, delta + finish + "}\n\n" + done, 0, "0"},
		{"truncated after usage", path, include, inline, 0, cost},
		{"priority stream with OAuth rule", path, priority, strings.ReplaceAll(inline, "default", "priority") + done, 200, "0.000321000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.request == priority {
				// Exercise the policy-driven, pinned OAuth dispatch as well as
				// the unconstrained CPA path used above.
				rule := feature.Rule{Only: []string{"service_tier_priority"}, Policy: "strict"}
				if err := repo.ReplaceOAuthRule(ctx, account, 1, rule, store.EgressActor{UserID: f.owner.ID}); err != nil {
					t.Fatal(err)
				}
			}
			current.Store(&tc)
			before := calls.Load()
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.request))
			r.Header.Set("Authorization", "Bearer "+f.token)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Cookie", "private")
			w := httptest.NewRecorder()
			func() {
				if tc.status == 0 {
					defer func() {
						if got := recover(); got != http.ErrAbortHandler {
							t.Fatalf("expected stream abort, got %v", got)
						}
					}()
				}
				s.Handler().ServeHTTP(w, r)
			}()
			if calls.Load() != before+1 || tc.status != 0 && w.Code != tc.status {
				t.Fatalf("CPA attempts=%d response=%d %s", calls.Load()-before, w.Code, w.Body)
			}
			if strings.HasPrefix(tc.reply, "data:") {
				if tc.status == 0 && strings.Contains(w.Body.String(), "[DONE]") {
					t.Fatal("truncated stream reported success")
				}
				if tc.status == 200 && (!strings.HasSuffix(w.Body.String(), done) ||
					strings.Contains(w.Body.String(), `"prompt_tokens"`) != (tc.request == include)) {
					t.Fatalf("bad client-visible usage: %s", w.Body)
				}
			}

			id := w.Header().Get(httpx.RequestIDHeader)
			endpoint, state := "chat.completions", "completed"
			if tc.path == "/v1/responses" {
				endpoint = "responses"
			}
			if tc.status != 200 {
				state = "failed"
			}
			u, err := repo.GetUsageRequest(ctx, id)
			if err != nil || u.State != state || u.Endpoint != endpoint || u.Model != model || u.RequestedModel == nil ||
				*u.RequestedModel != "alias" || u.UpstreamAccountID == nil || *u.UpstreamAccountID != account || u.APIKeyID != f.keyID {
				t.Fatalf("wrong usage attribution: %+v, %v", u, err)
			}
			if tc.request == priority && (u.RouteReason != "strict" || u.ActualServiceTier == nil || *u.ActualServiceTier != "priority") {
				t.Fatalf("priority route not applied: %+v", u)
			}
			if tc.charge != "0" && (u.InputTokens != 100 || u.CachedInputTokens != 40 || u.OutputTokens != 25 ||
				u.ReasoningTokens != 10 || u.FirstTokenAt == nil || u.PricingFallbackReason != nil) {
				t.Fatalf("wrong token counts or price selection: %+v", u)
			}
			if tc.charge == "0" && u.TotalTokens() != 0 {
				t.Fatalf("missing usage counted %d tokens", u.TotalTokens())
			}
			var ok bool
			err = repo.DB().QueryRowContext(ctx, `SELECT b.state='settled' AND b.billing_mode=$2
				AND b.actual_cost_usd=$3::numeric AND b.charged_usd=$3::numeric
				AND q.state='settled' AND q.actual_tokens=$4
				AND NOT EXISTS(SELECT 1 FROM concurrency_leases WHERE request_id=$1)
				AND (SELECT count(*)=1 AND sum(amount_usd)=$3::numeric
					FROM billing_ledger_entries WHERE request_id=$1 AND entry_type='usage_charge')
				FROM billing_reservations b JOIN quota_reservations q USING(request_id)
				WHERE request_id=$1`, id, store.BillingModeOpenAIAPIEquivalent, tc.charge, u.TotalTokens()).Scan(&ok)
			if err != nil || !ok {
				t.Fatalf("request %s did not settle once for %s USD: %v", id, tc.charge, err)
			}
			if err := repo.SettleRequest(ctx, id, time.Now().UTC()); err != nil {
				t.Fatalf("settlement replay: %v", err)
			}
			if endpoint == "chat.completions" && state == "completed" {
				rollupDay = u.RequestedAt.UTC()
			}
		})
	}

	t.Run("daily limit applies to both paths", func(t *testing.T) {
		s.config.Limits.KeyRequestsPerDay = 1
		before := calls.Load()
		for _, target := range []string{path, "/v1"} {
			r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body+"}"))
			r.Header.Set("Authorization", "Bearer "+f.token)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != http.StatusTooManyRequests || calls.Load() != before {
				t.Fatalf("request to %s escaped daily quota: %d %s", target, w.Code, w.Body)
			}
		}
	})

	// Both summary tables enforce their own endpoint constraints.
	if !rollupDay.IsZero() {
		if err := repo.AggregateUsageDay(ctx, rollupDay, "UTC"); err != nil {
			t.Fatal(err)
		}
		if err := repo.AggregateUsageMonth(ctx, rollupDay, "UTC"); err != nil {
			t.Fatal(err)
		}
		var ok bool
		err := repo.DB().QueryRowContext(ctx, `SELECT
			EXISTS (SELECT 1 FROM usage_daily WHERE endpoint='chat.completions' AND error_count=0
				AND input_tokens+output_tokens=125*request_count)
			AND EXISTS (SELECT 1 FROM usage_monthly WHERE endpoint='chat.completions' AND error_count=0
				AND input_tokens+output_tokens=125*request_count)`).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("missing or invalid Chat rollups: %v", err)
		}
	}
}
