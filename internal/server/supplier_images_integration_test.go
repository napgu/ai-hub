//go:build integration

package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestImagesSupplierPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, testImagesSupplier)
}

func testImagesSupplier(t *testing.T) {
	const supplier, oauth, model = "aaaabbbbccccdddd", "eeeeffffaaaabbbb", config.DefaultImageModel
	const response = `{"data":[{"b64_json":"YWJj"}]}`
	f := newImagesHTTPFixture(t)
	s, ctx := f.s, t.Context()
	s.config.Limits.KeyRequestsPerDay = 10
	repo := s.store.WithUpstreamProvider("codex")
	if _, err := repo.PutSubscription(ctx, store.PutSubscriptionParams{
		BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "supplier image test"},
		UserID:             f.owner.ID, Name: "Image test", ModelIDs: []string{model}, Tier: store.BillingTierDay, AllowanceUSD: "1",
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.supplierModels(ctx, "codex"), model) || slices.Contains(s.supplierModels(ctx, "anthropic"), model) {
		t.Fatal("image model is not scoped to the Codex catalog")
	}
	key, err := security.EncryptSupplierKey(s.config.APIKeyEncryptionKey, supplier, "sk-image")
	if err != nil {
		t.Fatal(err)
	}
	actor := store.EgressActor{UserID: f.owner.ID}
	if err := repo.CreateModelSupplier(ctx, store.ModelSupplier{
		ID: supplier, Provider: "codex", BaseURL: "https://supplier.example.com/custom/v1",
		Models: []string{model, searchTestModel}, Ciphertext: key,
	}, "", actor); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]struct{}{model: {}, searchTestModel: {}}
	if got := s.responseSupplierCatalog(ctx, f.owner.ID, allowed); !slices.Equal(got, []string{searchTestModel}) {
		t.Fatalf("unconfigured supplier advertised image model: %v", got)
	}
	rule := feature.Rule{Only: []string{"images_generations", "images_edits"}, Policy: "fallback"}
	if err := repo.ReplaceModelSupplierRule(ctx, supplier, 1, rule, actor); err != nil {
		t.Fatal(err)
	}
	if got := s.responseSupplierCatalog(ctx, f.owner.ID, allowed); !slices.Equal(got, []string{model}) {
		t.Fatalf("image supplier advertised wrong models: %v", got)
	}
	for _, id := range rule.Only {
		resp := f.send(t, "POST", "/admin/cpa/api/codex/suppliers/simulate", map[string]any{
			"model": model, "features": []string{id},
		}, f.cookie, 200)
		var body struct {
			Results []supplierPreview `json:"results"`
		}
		if json.Unmarshal(resp.Body.Bytes(), &body) != nil || len(body.Results) != 1 || !body.Results[0].Eligible {
			t.Fatalf("image preview %s rejected: %s", id, resp.Body)
		}
	}
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind)
		VALUES($1,'codex','available','oauth')`, oauth); err != nil {
		t.Fatal(err)
	}
	var officialCalls, supplierCalls, refusal atomic.Int32
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts"):
			writeJSON(w, 200, map[string]any{"accounts": []gatewayproxy.UpstreamAccount{{
				ID: oauth, DisplayName: "official", MaskedEmail: "o***@example.com", Plan: "unknown",
				Status: "available", CliproxyStatus: "active", GatewayManualStatus: "enabled",
				GatewayQuotaStatus: "available", LastSyncedAt: time.Now().UTC(),
			}}})
		case pluginPath("upstream-accounts/capabilities"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.AccountAccessProtocolV1, "group_upstream_account_scope": gatewayproxy.GroupUpstreamAccountScopeV1})
		case pluginPath("upstream-accounts/funding-layers"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.GroupUpstreamAccountLayersV1})
		case gatewayproxy.ImagesGenerationsPath:
			officialCalls.Add(1)
			reportAllocation(t, s, "codex", r, oauth)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, response)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))
	useLedger(s, s.upstream)

	const text = `{"model":"alias","prompt":"draw a mountain"}`
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	var edit bytes.Buffer
	form := multipart.NewWriter(&edit)
	file, err := form.CreateFormFile("image", "input.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(png); err != nil || form.WriteField("prompt", "edit") != nil || form.WriteField("model", model) != nil || form.Close() != nil {
		t.Fatal("build multipart edit")
	}
	testSupplierEgress(t, s, supplier, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		supplierCalls.Add(1)
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer sk-image" ||
			r.Header.Get("Session-Id") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("OpenAI-Beta") != "" ||
			s.supplierRuntime.active(supplier) != 1 {
			t.Error("wrong supplier authorization, header filtering or slot count")
		}
		wantType, wantBody := "application/json", strings.Replace(text, "alias", model, 1)
		switch r.URL.Path {
		case "/custom" + gatewayproxy.ImagesEditsPath:
			wantType, wantBody = form.FormDataContentType(), edit.String()
		case "/custom" + gatewayproxy.ImagesGenerationsPath:
		default:
			t.Errorf("incorrect supplier target %s", r.URL)
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != wantBody || r.Header.Get("Content-Type") != wantType {
			t.Errorf("image request not preserved: %s (%d bytes), %v", r.Header.Get("Content-Type"), len(raw), err)
		}
		if status := refusal.Load(); status != 0 {
			w.WriteHeader(int(status))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
	}))
	send := func(editing bool, status int, account, reason string) {
		t.Helper()
		path, endpoint, id := gatewayproxy.ImagesGenerationsPath, "images.generations", "images_generations"
		body, media := text, "application/json"
		if editing {
			path, endpoint, id = gatewayproxy.ImagesEditsPath, "images.edits", "images_edits"
			body, media = edit.String(), form.FormDataContentType()
		}
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+f.token)
		r.Header.Set("Content-Type", media)
		r.Header.Set("Session-Id", "shared")
		r.Header.Set("Cookie", "private")
		r.Header.Set("OpenAI-Beta", "private")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != status || status == 200 && w.Body.String() != response {
			t.Fatalf("%s: got HTTP %d %s, want %d", path, w.Code, w.Body, status)
		}
		requestID := w.Header().Get(httpx.RequestIDHeader)
		u, err := repo.GetUsageRequest(ctx, requestID)
		if err != nil || u.Endpoint != endpoint || u.Model != model || u.UpstreamAccountID == nil || *u.UpstreamAccountID != account ||
			u.RouteReason != reason || !slices.Contains(u.RouteFeatures, id) || slices.Contains(u.RouteFeatures, "input_image") != editing {
			t.Fatalf("usage %s: unexpected image routing %+v, %v", requestID, u, err)
		}
		var ok bool
		if err := repo.DB().QueryRowContext(ctx, `SELECT state='settled' AND charged_usd=CASE WHEN $2 THEN 0.05 ELSE 0 END
			AND NOT EXISTS (SELECT 1 FROM concurrency_leases WHERE request_id=$1)
			FROM billing_reservations WHERE request_id=$1`, requestID, status == 200).Scan(&ok); err != nil || !ok || s.supplierRuntime.active(supplier) != 0 {
			t.Fatalf("wrong image billing or slot release for %s: %v", requestID, err)
		}
	}
	send(false, 200, supplier, "preferred")
	send(true, 200, supplier, "preferred")
	refusal.Store(500)
	send(false, 502, supplier, "preferred")
	refusal.Store(404)
	send(false, 200, oauth, "fallback")
	if supplierCalls.Load() != 4 || officialCalls.Load() != 1 {
		t.Fatalf("unexpected image retries: supplier %d, official %d", supplierCalls.Load(), officialCalls.Load())
	}
}
