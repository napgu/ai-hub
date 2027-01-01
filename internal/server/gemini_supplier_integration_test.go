//go:build integration

package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

// A real gateway with only the two upstream generation endpoints stubbed.
// Both clients use the same key and session. Changing formats must change
// the executing credential, without changing the model or billing identity.
func TestGeminiSupplierFormatsPostgresIntegration(t *testing.T) {
	const model, short = "gemini-4-neon-xhigh", "gemini-4-neon"
	const native, compatible = "aa00000000000001", "bb00000000000002"
	f := newPerRequestHTTPFixture(t, model)
	ctx, s := t.Context(), f.s
	s.config.Limits.KeyRequestsPerDay = 100
	s.antigravity = nil
	repo := s.store.WithUpstreamProvider(store.UpstreamProviderAntigravity)
	if _, err := repo.PutSubscription(ctx, store.PutSubscriptionParams{
		BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "test Gemini settlement"},
		UserID:             f.owner.ID, Name: "Gemini", ModelIDs: []string{model}, Tier: store.BillingTierDay, AllowanceUSD: "1",
	}); err != nil {
		t.Fatal(err)
	}
	for id, format := range map[string]string{native: feature.GeminiNative, compatible: feature.GeminiResponses} {
		cipher, err := security.EncryptSupplierKey(s.config.APIKeyEncryptionKey, id, "sk-"+id)
		if err != nil {
			t.Fatal(err)
		}
		value := store.ModelSupplier{ID: id, Provider: store.UpstreamProviderAntigravity, BaseURL: s.localSupplierBase("v1beta"),
			Models: []string{model}, Ciphertext: cipher, Rule: feature.Rule{GeminiFormats: []string{format}}}
		if err := repo.CreateModelSupplier(ctx, value, "", store.EgressActor{UserID: f.owner.ID}); err != nil {
			t.Fatal(err)
		}
		path := "/admin/cpa/api/antigravity/suppliers/" + id + "/models"
		// The alias and standard ID must describe exactly the same model.
		edit := func(alias string, status int) {
			f.send(t, http.MethodPut, path, map[string]any{"revision": 1, "models": []string{model}, "gemini_models": store.GeminiModels{format: {model: alias}}}, f.cookie, status)
		}
		edit("gemini-4-hydrogen", 400)
		edit(short, 200)
		edit(model, 409)
		// A legacy client with the current revision still cannot silently
		// replace a per-format map with its union of IDs.
		f.send(t, http.MethodPut, path, map[string]any{"revision": 2, "models": []string{model}}, f.cookie, 409)
	}
	var calls atomic.Int32
	s.mux.HandleFunc("POST "+s.config.PublicURL.Host+"/v1beta/models/", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-Goog-Api-Key") != "sk-"+native || r.Header.Get("Authorization") != "" || !strings.HasPrefix(r.URL.Path, "/v1beta/models/"+short+":") {
			t.Error("wrong native supplier credentials or model")
		}
		data := `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":30,"thoughtsTokenCount":7,"cachedContentTokenCount":20,"totalTokenCount":137}}`
		if strings.HasSuffix(r.URL.Path, ":streamGenerateContent") {
			if r.URL.RawQuery != "alt=sse" {
				t.Error("missing SSE query")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		} else {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, data)
		}
	})
	s.mux.HandleFunc("POST "+s.config.PublicURL.Host+"/v1/responses", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("Authorization") != "Bearer sk-"+compatible || r.Header.Get("X-Goog-Api-Key") != "" || !strings.Contains(string(data), `"model":"`+short+`"`) || int64(len(data)) != r.ContentLength {
			t.Errorf("incorrect Responses request, body=%s err=%v", data, err)
		}
		result := `{"model":"gemini-4-neon","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":100,"output_tokens":37,"total_tokens":137,"input_tokens_details":{"cached_tokens":20},"output_tokens_details":{"reasoning_tokens":7}}}`
		if strings.Contains(string(data), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\ndata: [DONE]\n\n", result)
		} else {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, result)
		}
	})
	for _, tc := range []struct{ path, body, requested, account string }{
		{"/v1beta/models/" + model + ":generateContent", nativeGeminiText, model, native},
		{"/v1/responses", `{"model":"gemini-4-neon","input":"hello"}`, short, compatible},
		{"/v1beta/models/" + short + ":streamGenerateContent?alt=sse", nativeGeminiText, short, native},
		{"/v1/responses", `{"model":"alias","input":"hello","stream":true}`, "alias", compatible},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+f.token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Session-Id", "both-formats")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok"`) {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body)
		}
		id := w.Header().Get(httpx.RequestIDHeader)
		u, err := repo.GetUsageRequest(ctx, id)
		if err != nil || u.State != "completed" || u.Model != model || u.RequestedModel == nil || *u.RequestedModel != tc.requested || u.UpstreamAccountID == nil || *u.UpstreamAccountID != tc.account || u.InputTokens != 100 || u.OutputTokens != 37 || u.ReasoningTokens != 7 || u.CachedInputTokens != 20 {
			t.Fatalf("incorrect Gemini settlement %s: %+v, %v", tc.path, u, err)
		}
		var entries int
		if err := repo.DB().QueryRowContext(ctx, `SELECT count(*) FROM billing_ledger_entries WHERE request_id=$1`, id).Scan(&entries); err != nil || entries != 1 {
			t.Fatalf("ledger count %d: %v", entries, err)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("unexpected calls %d", calls.Load())
	}
}

// Carbon has its own price, key permission and catalog entry. Exercise
// creation from a /v1 base, rotation and refresh through the admin API.
func TestGeminiSupplierCarbonPostgresIntegration(t *testing.T) {
	const model, high = "gemini-4-carbon", "gemini-4-carbon-high"
	const path = "/admin/cpa/api/antigravity/suppliers"
	f := newPerRequestHTTPFixture(t, model)
	s, ctx := f.s, t.Context()
	s.config.AntigravityModelRoutes[high] = high
	repo := s.store.WithUpstreamProvider(store.UpstreamProviderAntigravity)
	if _, err := repo.PutSubscription(ctx, store.PutSubscriptionParams{
		BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "Carbon test"},
		UserID:             f.owner.ID, Name: "Carbon", ModelIDs: []string{model}, Tier: store.BillingTierDay, AllowanceUSD: "1",
	}); err != nil {
		t.Fatal(err)
	}
	var called atomic.Int32
	s.mux.HandleFunc("GET "+s.config.PublicURL.Host+"/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" && r.Header.Get("Authorization") != "Bearer sk-updated" {
			t.Error("unexpected discovery key")
		}
		writeJSON(w, 200, map[string]any{"data": []map[string]string{{"id": model}}})
	})
	s.mux.HandleFunc("POST "+s.config.PublicURL.Host+"/v1/responses", func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("Authorization") != "Bearer sk-updated" || !strings.Contains(string(data), `"model":"gemini-4-carbon"`) {
			t.Error("wrong Carbon dispatch")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"gemini-4-carbon","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":2}}`)
	})
	rule := feature.Rule{GeminiFormats: []string{feature.GeminiResponses}}
	f.send(t, "POST", path, map[string]any{"url": s.localSupplierBase("v1"), "api_key": "sk-test", "alias": "invalid@name"}, f.cookie, 400)
	created := invitationResponse(t, f.send(t, "POST", path, map[string]any{"url": s.localSupplierBase("v1"), "api_key": "sk-test", "rule": rule, "alias": "  主供应商  "}, f.cookie, 200))
	id, ok := created["account_id"].(string)
	if !ok {
		t.Fatalf("create: %v", created)
	}
	f.send(t, "PUT", path+"/"+id, map[string]any{"api_key": "sk-updated", "alias": "不可改名"}, f.cookie, 400)
	f.send(t, "PUT", path+"/"+id, map[string]any{"api_key": "sk-updated"}, f.cookie, 200)
	f.send(t, "POST", path+"/"+id+"/models/refresh", map[string]any{}, f.cookie, 200)
	var alias string
	if err := repo.DB().QueryRowContext(ctx, `SELECT alias FROM upstream_accounts WHERE id=$1`, id).Scan(&alias); err != nil || alias != "主供应商" {
		t.Fatalf("supplier name after rotation: %q, %v", alias, err)
	}
	values, err := repo.ModelSuppliers(ctx)
	if err != nil || len(values) != 1 || values[0].Revision != 3 || len(values[0].Models) != 1 || values[0].GeminiModels[feature.GeminiResponses][model] != model {
		t.Fatalf("Carbon catalog after refresh: %v", err)
	}
	allowed := map[string]struct{}{model: {}, high: {}}
	if got := s.responseSupplierCatalog(ctx, f.owner.ID, allowed); len(got) != 1 || got[0] != model {
		t.Fatalf("advertised %v", got)
	}
	for _, tc := range []struct {
		id     string
		status int
	}{{high, 403}, {model, 200}} {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"`+tc.id+`","input":"ok"}`))
		req.Header.Set("Authorization", "Bearer "+f.token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.id, w.Code, w.Body)
		}
		if tc.status == 200 {
			var priceID, amount string
			if err := repo.DB().QueryRowContext(ctx, `SELECT b.pricing_model,l.amount_usd::text FROM billing_reservations b JOIN billing_ledger_entries l USING(request_id) WHERE request_id=$1`, w.Header().Get(httpx.RequestIDHeader)).Scan(&priceID, &amount); err != nil || priceID != model || amount != "0.000080000000" {
				t.Fatalf("Carbon settlement %s %s %v", priceID, amount, err)
			}
		}
	}
	if called.Load() != 1 {
		t.Fatalf("Carbon calls: %d", called.Load())
	}
}
