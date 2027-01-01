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
	"sync"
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

// Use a single key, model alias and session throughout. Account bindings must
// never override the next request's features, even after an OAuth fallback.
func TestSupplierFeatureRoutingPostgresIntegration(t *testing.T) {
	f := newAlphaSearchHTTPFixture(t)
	s, ctx := f.s, t.Context()
	repo := s.store.WithUpstreamProvider("codex")
	s.config.Limits.KeyRequestsPerDay = 100
	if _, err := repo.AdjustUserBalance(ctx, store.AdjustUserBalanceParams{
		BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "test credit"},
		UserID:             f.owner.ID, USDAmount: "10",
	}); err != nil {
		t.Fatal(err)
	}

	const basic, special, compact, oauth = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "eeeeeeeeeeeeeeee", "cccccccccccccccc"
	actor := store.EgressActor{UserID: f.owner.ID}
	features := []string{"input_audio", "video_read", "alpha_search"}
	rule := feature.Rule{Only: features, Policy: "strict"}
	create := func(id string, policy feature.Rule) {
		t.Helper()
		key, err := security.EncryptSupplierKey(s.config.APIKeyEncryptionKey, id, "sk-"+id)
		if err != nil {
			t.Fatal(err)
		}
		if err = repo.CreateModelSupplier(ctx, store.ModelSupplier{
			ID: id, Provider: "codex", BaseURL: s.localSupplierBase("v1"),
			Models: []string{searchTestModel}, Ciphertext: key, Rule: policy,
		}, "", actor); err != nil {
			t.Fatal(err)
		}
	}

	create(basic, feature.Rule{Exclude: features})
	create(special, rule)
	create(compact, feature.Rule{Only: []string{"responses_compact"}, Policy: "fallback"})

	// Only the internally dispatched supplier requests have the public host.
	// This keeps the real mux, body replay, supplier transport and accounting.
	var mu sync.Mutex
	var attempts []string
	var specialStatus atomic.Int32
	var compactStatus atomic.Int32
	serve := func(w http.ResponseWriter, r *http.Request, id string) {
		mu.Lock()
		attempts = append(attempts, id)
		mu.Unlock()
		body, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(body), `"model":"`+searchTestModel+`"`) {
			t.Errorf("missing routed model on %s: %s, %v", id, body, err)
		}
		if code := specialStatus.Load(); id == special && code != 0 {
			w.WriteHeader(int(code))
			return
		}
		if code := compactStatus.Load(); id == compact && code != 0 {
			w.WriteHeader(int(code))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == gatewayproxy.AlphaSearchPath {
			_, _ = io.WriteString(w, searchTestResult)
		} else if r.URL.Path == "/v1/responses/compact" {
			_, _ = io.WriteString(w, `{"type":"response.compaction","response":{"id":"compact-`+id+`","model":"`+searchTestModel+`","service_tier":"default","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":0},"output_tokens":3,"output_tokens_details":{"reasoning_tokens":1}}},"output":[{"type":"compaction","encrypted_content":"opaque"}]}`)
		} else {
			_, _ = io.WriteString(w, `{"id":"resp_`+id+`","model":"`+searchTestModel+`","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`)
		}
	}
	s.mux.HandleFunc("POST "+s.config.PublicURL.Host+"/v1/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer sk-")
		if id != basic && id != special && id != compact {
			t.Error("wrong supplier credential")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		serve(w, r, id)
	})

	var official atomic.Bool
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts"):
			accounts := []gatewayproxy.UpstreamAccount{}
			if official.Load() {
				accounts = append(accounts, gatewayproxy.UpstreamAccount{
					ID: oauth, DisplayName: "official", MaskedEmail: "o***@example.com", Plan: "unknown",
					Status: "available", CliproxyStatus: "active", GatewayManualStatus: "enabled",
					GatewayQuotaStatus: "available", LastSyncedAt: time.Now().UTC(),
				})
			}
			writeJSON(w, 200, map[string]any{"accounts": accounts})
		case pluginPath("upstream-accounts/capabilities"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.AccountAccessProtocolV1, "group_upstream_account_scope": gatewayproxy.GroupUpstreamAccountScopeV1})
		case pluginPath("upstream-accounts/funding-layers"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.GroupUpstreamAccountLayersV1})
		case pluginPath("upstream-accounts/alpha-search"):
			writeJSON(w, 200, map[string]string{"protocol": "alpha_search_v1"})
		case pluginPath("upstream-accounts/alpha-search/complete"):
			writeJSON(w, 200, map[string]string{"status": "ok"})
		case "/v1/responses", "/v1/responses/compact", gatewayproxy.AlphaSearchPath:
			reportAllocation(t, s, "codex", r, oauth)
			serve(w, r, oauth)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))
	useLedger(s, s.upstream)

	t.Run("preview uses draft rules without dispatching or persisting them", func(t *testing.T) {
		const path = "/admin/cpa/api/codex/suppliers/simulate"
		preview := func(input map[string]any, want ...string) {
			t.Helper()
			input["model"] = searchTestModel
			w := f.send(t, http.MethodPost, path, input, f.cookie, http.StatusOK)
			var response struct {
				Results []supplierPreview `json:"results"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Results) < 2 {
				t.Fatalf("invalid preview: %s, %v", w.Body, err)
			}
			var eligible []string
			for _, result := range response.Results {
				if result.Reason == "" {
					t.Error("missing preview reason")
				}
				if result.Eligible {
					eligible = append(eligible, result.ID)
				}
			}
			slices.Sort(eligible)
			if !slices.Equal(eligible, want) {
				t.Fatalf("preview %+v, want %v eligible", response.Results, want)
			}
		}
		preview(map[string]any{}, basic)
		preview(map[string]any{"features": []string{"responses_compact"}}, compact)
		preview(map[string]any{"features": []string{"input_audio"}}, special)
		preview(map[string]any{"features": []string{"alpha_search_query"}}, special)
		draft := feature.Rule{Match: "used", Exclude: []string{"web_search"}}
		preview(map[string]any{"id": basic, "rule": draft, "declared": []string{"web_search"}}, basic)
		preview(map[string]any{"id": basic, "rule": draft, "features": []string{"web_search"}})
		preview(map[string]any{"features": []string{"video_read"}, "rule": feature.Rule{Only: []string{"video_read"}}}, "", special)
		f.send(t, http.MethodPost, path, map[string]any{"model": searchTestModel, "id": "ffffffffffffffff"}, f.cookie, 404)
		f.send(t, http.MethodPost, path, map[string]any{"model": searchTestModel, "features": []string{"responses", "alpha_search_query"}}, f.cookie, 400)
		var unchanged bool
		if err := repo.DB().QueryRowContext(ctx, `SELECT count(*)=3 AND bool_and(revision=1)
			AND NOT EXISTS(SELECT 1 FROM usage_requests) FROM model_suppliers`).Scan(&unchanged); err != nil || !unchanged {
			t.Fatalf("preview changed supplier configuration or usage: %v", err)
		}
	})

	t.Run("dispatch and fallback", func(t *testing.T) {
		send := func(body, featureID, reason string, status int, want ...string) {
			t.Helper()
			path := "/v1/responses"
			if featureID == "responses_compact" {
				path = "/v1/responses/compact"
			} else if featureID == "alpha_search" {
				path = gatewayproxy.AlphaSearchPath
			}
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+f.token)
			r.Header.Set("Content-Type", "application/json")
			sessionID := "same-session"
			if featureID == "responses_compact" {
				sessionID = "compact-session"
			}
			r.Header.Set("Session-Id", sessionID)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			mu.Lock()
			got := attempts
			attempts = nil
			mu.Unlock()
			if w.Code != status || !slices.Equal(got, want) {
				t.Fatalf("status %d, attempted %v, want %d %v: %s", w.Code, got, status, want, w.Body)
			}
			if len(want) == 0 {
				code := "upstream_feature_unavailable"
				if status == http.StatusConflict {
					code = "upstream_resource_conflict"
				}
				if !strings.Contains(w.Body.String(), code) {
					t.Fatalf("expected %s, got %s", code, w.Body)
				}
			}
			requestID := w.Header().Get(httpx.RequestIDHeader)
			u, err := repo.GetUsageRequest(ctx, requestID)
			if err != nil || u.Model != searchTestModel || u.RequestedModel == nil || *u.RequestedModel != "alias" ||
				!slices.Contains(u.RouteFeatures, featureID) || u.RouteReason != reason {
				t.Fatalf("usage %s: model=%q features=%v reason=%q, want %q %q: %v", requestID, u.Model, u.RouteFeatures, u.RouteReason, featureID, reason, err)
			}
			if status == 200 && (u.UpstreamAccountID == nil || *u.UpstreamAccountID != want[len(want)-1]) {
				t.Fatalf("wrong attribution for request %s", requestID)
			}
			if featureID == "responses_compact" && status == http.StatusOK {
				if u.InputTokens != 10 || u.CachedInputTokens != 2 || u.CacheWriteTokens != 0 || !u.CacheWriteTokensPresent ||
					u.OutputTokens != 3 || u.ReasoningTokens != 1 || !strings.Contains(w.Body.String(), `"encrypted_content":"opaque"`) {
					t.Fatalf("compact response or usage was not preserved: body=%s usage=%+v", w.Body, u)
				}
				var charged bool
				if err := repo.DB().QueryRowContext(ctx, `SELECT actual_cost_usd > 0 AND charged_usd > 0
					FROM billing_reservations WHERE request_id=$1`, requestID).Scan(&charged); err != nil || !charged {
					t.Fatalf("compact request was not billed: %v", err)
				}
			}
			var settled bool
			err = repo.DB().QueryRowContext(ctx, `SELECT state='settled' AND ($2 OR charged_usd=0)
			AND NOT EXISTS (SELECT 1 FROM concurrency_leases WHERE request_id=$1)
			FROM billing_reservations WHERE request_id=$1`, requestID, status == 200).Scan(&settled)
			if err != nil || !settled {
				t.Fatalf("wrong settlement or lease for %s: %v", requestID, err)
			}
		}
		const (
			plain = `{"model":"alias","input":"explain video_read and input_audio"}`
			web   = `{"model":"alias","input":"hello","tools":[{"type":"namespace","name":"web","tools":[{"type":"function","name":"run"}]}]}`
			audio = `{"model":"alias","input":[{"role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,QQ=="}]}]}`
			video = `{"model":"alias","input":"hello","tools":[{"type":"video_read","execution":"client"}]}`
		)
		const compactRequest = `{"model":"alias","input":[{"role":"user","content":"context"}]}`
		// The alias resolves to searchTestModel. The second alternative must
		// neither permit nor reserve dialogue for that target. The third
		// alternative still supports audio and video on the same credential.
		alternatives := feature.Rule{Routes: []feature.Rule{
			{Only: []string{"alpha_search"}, Policy: "strict"},
			{Only: []string{"responses"}, ExcludeModels: []string{searchTestModel}, Policy: "strict"},
			{Only: []string{"video_read", "input_audio"}, Policy: "strict"},
		}}
		if err := repo.ReplaceModelSupplierRule(ctx, special, 1, alternatives, actor); err != nil {
			t.Fatal(err)
		}
		send(compactRequest, "responses_compact", "preferred", 200, compact)
		send(plain, "responses", "supplier", 200, basic)
		send(audio, "input_audio", "strict", 200, special)
		send(plain, "responses", "supplier", 200, basic)
		send(video, "video_read", "strict", 200, special)
		send(searchTestRequest, "alpha_search", "strict", 200, special)
		send(web, "responses", "supplier", 200, basic)

		if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind)
		VALUES($1,'codex','available','oauth')`, oauth); err != nil {
			t.Fatal(err)
		}
		official.Store(true)
		// The response's owner takes precedence over session affinity, but
		// cannot override a feature rule. Unknown IDs must never be probed.
		resume := func(owner, body string) string {
			return strings.TrimSuffix(body, "}") + `,"previous_response_id":"resp_` + owner + `"}`
		}
		send(resume(basic, audio), "previous_response_id", "state_conflict", 409)
		send(resume(special, plain), "previous_response_id", "state_conflict", 409)
		send(resume("unknown", audio), "previous_response_id", "state_conflict", 409)
		send(resume(special, audio), "previous_response_id", "strict", 200, special)
		send(resume(basic, plain), "previous_response_id", "supplier", 200, basic)

		// Disjoint claims require one supplier that can take all requested
		// features. Neither a partial match nor OAuth may receive the body.
		const images = "dddddddddddddddd"
		create(images, feature.Rule{Only: []string{"input_image"}, Policy: "strict"})
		const combined = `{"model":"alias","tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,QQ=="}]}]}`
		send(combined, "input_image", "unavailable", 503)
		send(audio, "input_audio", "strict", 200, special)
		if err := repo.SetModelSupplierEnabled(ctx, special, false); err != nil {
			t.Fatal(err)
		}
		send(audio, "input_audio", "unavailable", 503)
		send(searchTestRequest, "alpha_search", "unavailable", 503)

		rule.Policy = "fallback"
		if err := repo.ReplaceModelSupplierRule(ctx, special, 2, rule, actor); err != nil {
			t.Fatal(err)
		}
		send(audio, "input_audio", "fallback", 200, oauth)
		if err := repo.SetModelSupplierEnabled(ctx, special, true); err != nil {
			t.Fatal(err)
		}
		send(audio, "input_audio", "preferred", 200, special)
		send(resume(oauth, audio), "previous_response_id", "fallback", 200, oauth)

		// A retryable search rejection can fall back. A possibly paid search
		// must never be replayed, even with an available official account.
		specialStatus.Store(http.StatusNotFound)
		send(searchTestRequest, "alpha_search", "fallback", 200, special, oauth)
		specialStatus.Store(http.StatusInternalServerError)
		send(searchTestRequest, "alpha_search", "preferred", 502, special)

		// An explicitly unsupported Compact endpoint may fall back to the next
		// eligible account. Strict Compact routing keeps the error on the opted-in
		// supplier and does not open the official account pool.
		compactStatus.Store(http.StatusNotFound)
		send(compactRequest, "responses_compact", "fallback", 200, compact, oauth)
		compactRule := feature.Rule{Only: []string{"responses_compact"}, Policy: "strict"}
		if err := repo.ReplaceModelSupplierRule(ctx, compact, 1, compactRule, actor); err != nil {
			t.Fatal(err)
		}
		send(compactRequest, "responses_compact", "strict", 502, compact)
		compactStatus.Store(0)

		// Turning off all supplier rules must not send a supplier's old
		// response ID to the remaining OAuth account.
		for id, revision := range map[string]int64{basic: 1, special: 3, compact: 2, images: 1} {
			if err := repo.ReplaceModelSupplierRule(ctx, id, revision, feature.Rule{}, actor); err != nil {
				t.Fatal(err)
			}
			if err := repo.SetModelSupplierEnabled(ctx, id, false); err != nil {
				t.Fatal(err)
			}
		}
		send(resume(basic, plain), "previous_response_id", "state_conflict", 409)
	})
}
