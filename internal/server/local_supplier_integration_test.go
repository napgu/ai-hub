//go:build integration

package server

import (
	"errors"
	"fmt"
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
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

// Exercise both passes through the real mux, key verification, funding layers
// and settlement. Only the final official provider is a fixture.
func TestLocalSupplierGatewayIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	s, ctx := f.s, t.Context()
	member, _, cookie := profileHTTPMember(t, f, "local-supplier")
	const model, localID, officialID = "gpt-6.1-sol", "1111111111111111", "2222222222222222"
	pepper := []byte(strings.Repeat("k", 32))
	s.config.KeyPepper, s.config.APIKeyEncryptionKey = pepper, pepper
	s.config.BodyLimit = 1 << 20
	s.config.SuppliersEnabled = true
	s.config.EgressControlKey = strings.Repeat("e", 32)
	s.config.Limits = config.Limits{KeyRPM: 100, UserRPM: 100, KeyConcurrent: 8, UserConcurrent: 8, GlobalConcurrent: 16, KeyRequestsPerDay: 100}
	var err error
	s.config.UsagePricing, err = config.DefaultUsagePricing()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SyncModelAccessCatalog(ctx, s.config.UsagePricing.ManageableModelNames()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.DB().ExecContext(ctx, "UPDATE marketplace_settings SET enabled=true, allow_member_suppliers=true"); err != nil {
		t.Fatal(err)
	}
	makeKey := func(userID, name string) (string, string) {
		t.Helper()
		key, err := security.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		hash, err := security.HashAPIKey(pepper, key.Token)
		if err != nil {
			t.Fatal(err)
		}
		cipher, err := security.EncryptAPIKeySecret(pepper, userID, key.PublicID, key.Token)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := s.store.CreateAPIKey(ctx, store.CreateAPIKeyParams{UserID: userID, Name: name,
			PublicID: key.PublicID, KeyPrefix: key.Prefix, KeyHash: hash[:], SecretCiphertext: cipher, ExpiresAt: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return key.Token, saved.ID
	}
	caller, callerID := makeKey(member.ID, "caller")
	supplierKey, keyID := makeKey(member.ID, "supplier")
	cipher, err := security.EncryptSupplierKey(pepper, localID, supplierKey)
	if err != nil {
		t.Fatal(err)
	}
	err = s.store.WithUpstreamOwner(member.ID).CreateModelSupplier(ctx, store.ModelSupplier{ID: localID, Provider: "codex",
		BaseURL: s.config.PublicURL.String() + "/v1", Models: []string{model}, Ciphertext: cipher}, "", store.EgressActor{UserID: member.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Leave spare slots so only the per-request chain excludes the supplier.
	if _, err := s.store.DB().ExecContext(ctx, `UPDATE upstream_accounts SET concurrent_limit=8 WHERE id=$1`, localID); err != nil {
		t.Fatal(err)
	}
	// Marketplace mode only routes previously registered official accounts.
	if _, err := s.store.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth')`, officialID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.AdjustUserBalance(ctx, store.AdjustUserBalanceParams{BillingWriteParams: store.BillingWriteParams{
		OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "test credit"}, UserID: member.ID, USDAmount: "10"}); err != nil {
		t.Fatal(err)
	}

	var calls, searchCalls, heldDuringStream atomic.Int32
	var noOfficial atomic.Bool
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts"):
			if noOfficial.Load() {
				writeJSON(w, 200, map[string]any{"accounts": []gatewayproxy.UpstreamAccount{}})
				return
			}
			writeJSON(w, 200, map[string]any{"accounts": []gatewayproxy.UpstreamAccount{{ID: officialID, DisplayName: "official", MaskedEmail: "o***@example.com", Plan: "unknown", Status: "available", CliproxyStatus: "active", GatewayManualStatus: "enabled", GatewayQuotaStatus: "available", LastSyncedAt: time.Now().UTC()}}})
		case pluginPath("upstream-accounts/capabilities"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.AccountAccessProtocolV1, "group_upstream_account_scope": gatewayproxy.GroupUpstreamAccountScopeV1})
		case pluginPath("upstream-accounts/funding-layers"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.GroupUpstreamAccountLayersV1})
		case pluginPath("upstream-accounts/alpha-search"):
			writeJSON(w, 200, map[string]string{"protocol": "alpha_search_v1"})
		case pluginPath("upstream-accounts/alpha-search/complete"):
			writeJSON(w, 200, map[string]string{"status": "ok"})
		case gatewayproxy.AlphaSearchPath:
			searchCalls.Add(1)
			reportAllocation(t, s, "codex", r, officialID)
			writeJSON(w, 200, map[string]string{"output": "search result"})
		case "/v1/models":
			writeJSON(w, 200, map[string]any{"object": "list", "data": []map[string]string{{"id": model, "object": "model"}}})
		case "/v1/responses":
			calls.Add(1)
			reportAllocation(t, s, "codex", r, officialID)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"model\":%q,\"status\":\"in_progress\"}}\n\n", model)
			w.(http.Flusher).Flush()
			// Every hop has sent its body and started its response. None may
			// keep a request spool permit for the rest of the stream.
			deadline := time.Now().Add(5 * time.Second)
			for len(s.spoolSlots) != 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if held := len(s.spoolSlots); held != 0 {
				heldDuringStream.Store(int32(held))
			}
			fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"model\":%q,\"status\":\"completed\",\"usage\":{\"input_tokens\":100,\"output_tokens\":10,\"total_tokens\":110}}}\n\n", model)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()
	u, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(u, "fixture"))
	useLedger(s, s.upstream)
	s.anthropic, s.antigravity = nil, nil
	const ownerSupplierID = "3333333333333333"
	ownerSupplierKey, _ := makeKey(f.owner.ID, "owner supplier")
	ownerSupplierCipher, err := security.EncryptSupplierKey(pepper, ownerSupplierID, ownerSupplierKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.WithUpstreamProvider("codex").CreateModelSupplier(ctx, store.ModelSupplier{ID: ownerSupplierID, Provider: "codex",
		BaseURL: s.config.PublicURL.String() + "/v1", Models: []string{model}, Ciphertext: ownerSupplierCipher}, "", store.EgressActor{UserID: f.owner.ID}); err != nil {
		t.Fatal(err)
	}
	memberRefresh := "/admin/me/providers/codex/suppliers/" + localID + "/models/refresh"
	ownerRefresh := "/admin/cpa/api/codex/suppliers/" + ownerSupplierID + "/models/refresh"
	catalogModels := func(result map[string]any) []string {
		raw, _ := result["models"].([]any)
		models := make([]string, 0, len(raw))
		for _, item := range raw {
			if model, ok := item.(string); ok {
				models = append(models, model)
			}
		}
		return models
	}
	memberCatalog := invitationResponse(t, f.send(t, http.MethodPost, memberRefresh, map[string]any{}, cookie, http.StatusOK))
	if !slices.Equal(catalogModels(memberCatalog), []string{model}) {
		t.Fatalf("member supplier catalog %v", memberCatalog)
	}
	ownerCatalog := invitationResponse(t, f.send(t, http.MethodPost, ownerRefresh, map[string]any{}, f.cookie, http.StatusOK))
	if !slices.Equal(catalogModels(ownerCatalog), []string{model}) {
		t.Fatalf("Owner supplier catalog %v", ownerCatalog)
	}
	memberSuppliers, err := s.store.WithUpstreamProvider("codex").WithUpstreamOwner(member.ID).ModelSuppliers(ctx)
	if err != nil || len(memberSuppliers) != 1 || memberSuppliers[0].Revision != 2 || !slices.Equal(memberSuppliers[0].Models, []string{model}) {
		t.Fatalf("member refresh did not update the saved catalog: %+v %v", memberSuppliers, err)
	}
	ownerSuppliers, err := s.store.WithUpstreamProvider("codex").ModelSuppliers(ctx)
	if err != nil || len(ownerSuppliers) != 1 || ownerSuppliers[0].Revision != 2 || !slices.Equal(ownerSuppliers[0].Models, []string{model}) {
		t.Fatalf("Owner refresh did not update the saved catalog: %+v %v", ownerSuppliers, err)
	}
	sendWith := func(token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"`+model+`","input":"hello","prompt_cache_key":"same-chat"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if held := heldDuringStream.Swap(0); held != 0 {
			t.Fatalf("%d request spool permits held while the response streamed", held)
		}
		if held := len(s.spoolSlots); held != 0 {
			t.Fatalf("%d request spool permits held after the request", held)
		}
		return w
	}
	send := func() *httptest.ResponseRecorder { return sendWith(caller) }
	for i := int32(1); i <= 2; i++ {
		w := send()
		if w.Code != 200 || calls.Load() != i {
			var details string
			_ = s.store.DB().QueryRowContext(ctx, `SELECT coalesce(string_agg(coalesce(error_code,'') || '/' || state, ', '),'') FROM usage_requests`).Scan(&details)
			t.Log(details)
			t.Fatalf("request %d: %d %s, calls %d", i, w.Code, w.Body, calls.Load())
		}
		var outer, inner, settled int32
		err := s.store.DB().QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE u.api_key_id=$1 AND u.upstream_account_id=$2 AND b.charged_usd=0),
			count(*) FILTER(WHERE u.api_key_id=$3 AND u.upstream_account_id=$4 AND b.charged_usd>0), count(DISTINCT u.request_id)
			FROM usage_requests u JOIN billing_reservations b USING(request_id) WHERE b.state='settled' AND u.state='completed'`,
			callerID, localID, keyID, officialID).Scan(&outer, &inner, &settled)
		if err != nil || outer != i || inner != i || settled != 2*i {
			t.Fatalf("settled outer=%d inner=%d total=%d: %v", outer, inner, settled, err)
		}
	}
	// Key replacement uses the real catalog and normal authentication even
	// though this test has no usable account-egress transport.
	route := "/admin/me/providers/codex/suppliers/" + localID
	f.send(t, "PUT", route, map[string]any{"api_key": "invalid"}, cookie, http.StatusBadGateway)
	f.send(t, "PUT", route, map[string]any{"api_key": supplierKey}, cookie, http.StatusOK)
	// A now calls the second member's B. B calls back as the first member:
	// A remains excluded even though it was two hops ago and has spare slots.
	other, _, _ := profileHTTPMember(t, f, "other-supplier")
	otherToken, otherKeyID := makeKey(other.ID, "other")
	backToken, backKeyID := makeKey(member.ID, "return")
	const secondID = "4444444444444444"
	backCipher, err := security.EncryptSupplierKey(pepper, secondID, backToken)
	if err != nil {
		t.Fatal(err)
	}
	err = s.store.WithUpstreamOwner(other.ID).CreateModelSupplier(ctx, store.ModelSupplier{ID: secondID,
		Provider: "codex", BaseURL: s.localSupplierBase("v1"), Models: []string{model}, Ciphertext: backCipher}, "", store.EgressActor{UserID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, "PUT", route, map[string]any{"api_key": otherToken}, cookie, http.StatusOK)
	w := send()
	if w.Code != http.StatusOK || calls.Load() != 3 {
		t.Fatalf("two hops: %d %s, calls=%d", w.Code, w.Body, calls.Load())
	}
	var middle, terminal int
	err = s.store.DB().QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE u.api_key_id=$1 AND u.upstream_account_id=$2 AND b.charged_usd=0),
		count(*) FILTER(WHERE u.api_key_id=$3 AND u.upstream_account_id=$4 AND b.charged_usd>0)
		FROM usage_requests u JOIN billing_reservations b USING(request_id) WHERE b.state='settled' AND u.state='completed'`,
		otherKeyID, secondID, backKeyID, officialID).Scan(&middle, &terminal)
	if err != nil || middle != 1 || terminal != 1 {
		t.Fatalf("middle=%d terminal=%d: %v", middle, terminal, err)
	}

	noOfficial.Store(true)
	w = send()
	if w.Code < 400 || calls.Load() != 3 {
		t.Fatalf("exhausted chain: %d %s, calls=%d", w.Code, w.Body, calls.Load())
	}
	var leases int
	if err := s.store.DB().QueryRowContext(ctx, "SELECT count(*) FROM concurrency_leases").Scan(&leases); err != nil || leases != 0 {
		t.Fatalf("leases after exhausted chain=%d: %v", leases, err)
	}

	t.Run("seller plan falls back to the seller's group with zero personal balance", func(t *testing.T) {
		noOfficial.Store(false)
		buyer, _, _ := profileHTTPMember(t, f, "quota-buyer")
		seller, _, _ := profileHTTPMember(t, f, "quota-seller")
		buyerToken, buyerKeyID := makeKey(buyer.ID, "plan buyer")
		write := func(user string) store.BillingWriteParams {
			return store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: user, Reason: "test seller quota", At: time.Now().UTC()}
		}
		group, err := s.store.PutGroup(ctx, store.PutGroupParams{BillingWriteParams: write(f.owner.ID), Name: "seller group", LimitUSD: "10", Period: "day", ModelIDs: []string{model}, ModelIDsSet: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.store.SetGroupMembers(ctx, store.SetGroupMembersParams{BillingWriteParams: write(f.owner.ID), GroupID: group.ID, Action: "add", UserIDs: []string{seller.ID}}); err != nil {
			t.Fatal(err)
		}
		if _, err = s.store.SetGroupUpstreamAccounts(ctx, store.SetGroupUpstreamAccountsParams{BillingWriteParams: write(f.owner.ID), GroupID: group.ID, Provider: "codex", Strategy: "selected", AccountIDs: []string{officialID}}); err != nil {
			t.Fatal(err)
		}
		publish := func(owner string) store.SellerPlan {
			t.Helper()
			plan, err := s.store.CreateSellerPlan(ctx, store.SellerPlanParams{BillingWriteParams: write(owner), Name: "own quota", PriceUSD: "1", Tier: "day", AllowanceUSD: "10", ModelIDs: []string{model}, Active: true})
			if err != nil || !plan.UseOwnQuota {
				t.Fatalf("default quota setting: %+v %v", plan, err)
			}
			review := store.PlanReviewWriteParams{PlanID: plan.ID, Version: plan.Version, ActorUserID: owner, At: time.Now()}
			if _, err = s.store.SubmitSellerPlan(ctx, review); err != nil {
				t.Fatal(err)
			}
			review.ActorUserID = f.owner.ID
			if _, err = s.store.ReviewSellerPlan(ctx, store.ReviewSellerPlanParams{PlanReviewWriteParams: review, Approve: true}); err != nil {
				t.Fatal(err)
			}
			return plan
		}
		plan := publish(seller.ID)
		if _, err = s.store.AdjustUserBalance(ctx, store.AdjustUserBalanceParams{BillingWriteParams: write(f.owner.ID), UserID: buyer.ID, USDAmount: "1"}); err != nil {
			t.Fatal(err)
		}
		purchase := store.PurchaseBillingPlanParams{BillingWriteParams: write(buyer.ID), UserID: buyer.ID, PlanID: plan.ID, PlanVersion: plan.Version, PeriodCount: 1}
		if _, err = s.store.PurchaseBillingPlan(ctx, purchase); !errors.Is(err, store.ErrThirdPartyAcknowledgement) {
			t.Fatalf("missing buyer consent: %v", err)
		}
		purchase.AcknowledgeThirdParty = true
		tx, err := s.store.PurchaseBillingPlan(ctx, purchase)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.store.AdjustUserBalance(ctx, store.AdjustUserBalanceParams{BillingWriteParams: write(f.owner.ID), UserID: seller.ID, USDAmount: "-1"}); err != nil {
			t.Fatal(err)
		}
		// The buyer cannot route to a platform account. Seller hops have no
		// API Key: use the current default for official funding, including
		// groups and cash, without intersecting the buyer's blocked channel.
		if _, err := s.store.DB().ExecContext(ctx, `WITH blocked AS (
			INSERT INTO billing_channels(name,gpt_enabled,gpt_multiplier,gemini_enabled,gemini_multiplier,
				claude_enabled,claude_multiplier,provider_mode)
			VALUES ('No platform suppliers',false,7,false,1,false,1,'selected') RETURNING id)
			UPDATE api_keys SET channel_id=(SELECT id FROM blocked) WHERE id=$1`, buyerKeyID); err != nil {
			t.Fatal(err)
		}
		setRate := func(rate string) {
			t.Helper()
			if _, err := s.store.DB().ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=$1::numeric WHERE is_default`, rate); err != nil {
				t.Fatal(err)
			}
		}
		setRate("2")
		before := calls.Load()
		expectSellerCatalog := func(want bool) {
			t.Helper()
			r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			r.Header.Set("Authorization", "Bearer "+buyerToken)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != 200 || strings.Contains(w.Body.String(), `"`+model+`"`) != want {
				t.Fatalf("expected seller model availability %v, got %d %s", want, w.Code, w.Body)
			}
		}
		// Even a funded group cannot bypass the default channel's empty
		// provider list on a Key-less hop. Adding its account restores it.
		if _, err := s.store.DB().ExecContext(ctx, `UPDATE billing_channels SET provider_mode='selected' WHERE is_default`); err != nil {
			t.Fatal(err)
		}
		expectSellerCatalog(false)
		if w := sendWith(buyerToken); w.Code < 400 || calls.Load() != before {
			t.Fatalf("seller group escaped empty default channel: %d, calls %d", w.Code, calls.Load()-before)
		}
		if _, err := s.store.DB().ExecContext(ctx, `INSERT INTO billing_channel_accounts(channel_id,account_id)
			SELECT id,$1 FROM billing_channels WHERE is_default`, officialID); err != nil {
			t.Fatal(err)
		}
		expectSellerCatalog(true)
		if w := sendWith(buyerToken); w.Code != 200 || calls.Load() != before+1 {
			t.Fatalf("group fallback: %d %s, calls %d", w.Code, w.Body, calls.Load()-before)
		}
		var matched int
		err = s.store.DB().QueryRowContext(ctx, `SELECT count(*) FROM usage_requests outer_req
            JOIN usage_requests inner_req ON inner_req.request_id=outer_req.upstream_request_id
            JOIN billing_charge_allocations buyer_charge ON buyer_charge.request_id=outer_req.request_id
            JOIN billing_charge_allocations seller_charge ON seller_charge.request_id=inner_req.request_id
            WHERE outer_req.api_key_id=$1 AND inner_req.user_id=$2 AND inner_req.key_prefix='plan-quota'
              AND inner_req.upstream_account_id=$3 AND buyer_charge.source_type='subscription' AND seller_charge.source_type='group'
              AND seller_charge.amount_usd=2*buyer_charge.amount_usd`,
			buyerKeyID, seller.ID, officialID).Scan(&matched)
		if err != nil || matched != 1 {
			t.Fatalf("linked subscription and group charges=%d: %v", matched, err)
		}
		setRate("1")
		search := func(token, session string) *httptest.ResponseRecorder {
			t.Helper()
			r := httptest.NewRequest(http.MethodPost, gatewayproxy.AlphaSearchPath, strings.NewReader(`{"id":"`+session+`","model":"`+model+`","commands":{"search_query":[{"q":"test"}]}}`))
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			return w
		}
		if _, err := s.store.SetAlphaSearchPrice(ctx, store.AlphaSearchPriceWriteParams{
			BillingWriteParams: write(f.owner.ID), USDPerRequest: "0.0123", Revision: 1,
		}); err != nil {
			t.Fatal(err)
		}
		// A virtual seller quota route has no supplier key.
		if w := search(buyerToken, "buyer-search"); w.Code < 400 || searchCalls.Load() != 0 {
			t.Fatalf("search used virtual seller quota: %d %s", w.Code, w.Body)
		}
		// A sticky fallback must yield to a newly available normal supplier.
		sellerToken, sellerKeyID := makeKey(seller.ID, "normal loopback")
		const normalID = "5555555555555555"
		encrypted, err := security.EncryptSupplierKey(pepper, normalID, sellerToken)
		if err != nil {
			t.Fatal(err)
		}
		repo := s.store.WithUpstreamOwner(seller.ID)
		if err = repo.CreateModelSupplier(ctx, store.ModelSupplier{ID: normalID, Provider: "codex", BaseURL: s.localSupplierBase("v1"), Models: []string{model}, Ciphertext: encrypted}, "", store.EgressActor{UserID: seller.ID}); err != nil {
			t.Fatal(err)
		}
		scope, err := s.store.SetPlanProviderScope(ctx, store.SetPlanProviderScopeParams{PlanID: plan.ID, SellerUserID: seller.ID, Mode: "selected", AccountIDs: []string{normalID}, ActorUserID: seller.ID})
		if err != nil {
			t.Fatal(err)
		}
		if w := sendWith(buyerToken); w.Code != 200 || calls.Load() != before+2 {
			t.Fatalf("normal loopback: %d %s", w.Code, w.Body)
		}
		err = s.store.DB().QueryRowContext(ctx, `SELECT count(*) FROM usage_requests WHERE api_key_id=$1 AND upstream_account_id=$2 AND state='completed'`, buyerKeyID, normalID).Scan(&matched)
		if err != nil || matched != 1 {
			t.Fatalf("normal supplier was not preferred: %d %v", matched, err)
		}
		// Both the buyer's consented plan and the seller's self-use can use
		// the real supplier key. Each inner hop skips that same supplier
		// and charges the seller's authorized group exactly once.
		for _, tc := range []struct{ token, session string }{{buyerToken, "buyer-search"}, {sellerToken, "seller-search"}} {
			if w := search(tc.token, tc.session); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "search result") {
				t.Fatalf("local supplier search: %d %s", w.Code, w.Body)
			}
		}
		var paid, free, groupCharges int
		err = s.store.DB().QueryRowContext(ctx, `SELECT
			count(*) FILTER(WHERE u.api_key_id=$1 AND u.upstream_account_id=$2 AND b.charged_usd=0.0123),
			count(*) FILTER(WHERE u.api_key_id=$3 AND u.upstream_account_id=$2 AND b.charged_usd=0),
			count(*) FILTER(WHERE u.api_key_id=$3 AND u.upstream_account_id=$4 AND b.charged_usd=0.0123 AND b.group_id=$5)
			FROM usage_requests u JOIN billing_reservations b USING(request_id)
			WHERE u.endpoint='alpha.search' AND u.state='completed' AND b.state='settled'`,
			buyerKeyID, normalID, sellerKeyID, officialID, group.ID).Scan(&paid, &free, &groupCharges)
		if err != nil || paid != 1 || free != 1 || groupCharges != 2 || searchCalls.Load() != 2 {
			t.Fatalf("search paid=%d self=%d group=%d calls=%d: %v", paid, free, groupCharges, searchCalls.Load(), err)
		}
		if _, err = s.store.SetThirdPartyConsent(ctx, store.SetThirdPartyConsentParams{UserID: buyer.ID, SubscriptionID: tx.Subscription.ID, Acknowledged: false}); err != nil {
			t.Fatal(err)
		}
		if w := sendWith(buyerToken); w.Code < 400 || calls.Load() != before+2 {
			t.Fatalf("withdrawn consent: %d %s", w.Code, w.Body)
		}
		if w := search(buyerToken, "buyer-search"); w.Code < 400 || searchCalls.Load() != 2 {
			t.Fatalf("withdrawn search consent: %d %s", w.Code, w.Body)
		}
		if err = repo.SetModelSupplierEnabled(ctx, normalID, false); err != nil {
			t.Fatal(err)
		}
		if _, err = s.store.SetThirdPartyConsent(ctx, store.SetThirdPartyConsentParams{UserID: buyer.ID, SubscriptionID: tx.Subscription.ID, Acknowledged: true}); err != nil {
			t.Fatal(err)
		}
		edit := store.SellerPlanParams{BillingWriteParams: write(seller.ID), PlanID: plan.ID, Version: plan.Version, Name: plan.Name,
			PriceUSD: plan.PriceUSD, Tier: plan.Tier, PeriodDays: plan.PeriodDays, AllowanceUSD: plan.AllowanceUSD, ModelIDs: plan.ModelIDs,
			MinPeriodCount: plan.MinPeriodCount, Active: plan.Active, UseOwnQuota: new(false)}
		off, err := s.store.UpdateSellerPlan(ctx, edit)
		if err != nil || off.UseOwnQuota || off.Version != plan.Version+1 {
			t.Fatalf("opt out: %+v %v", off, err)
		}
		if w := sendWith(buyerToken); w.Code < 400 || calls.Load() != before+2 {
			t.Fatalf("disabled fallback: %d %s", w.Code, w.Body)
		}
		edit.BillingWriteParams, edit.Version, edit.UseOwnQuota = write(seller.ID), off.Version, new(true)
		if _, err = s.store.UpdateSellerPlan(ctx, edit); err != nil {
			t.Fatal(err)
		}

		// With reciprocal subscriptions, the two built-in suppliers can
		// each serve once. On return to the buyer only personal cash remains.
		setRate("3")
		reverse := publish(buyer.ID)
		if _, err = s.store.SetGroupMembers(ctx, store.SetGroupMembersParams{BillingWriteParams: write(f.owner.ID), GroupID: group.ID, Action: "remove", UserIDs: []string{seller.ID}}); err != nil {
			t.Fatal(err)
		}
		if _, err = s.store.AdjustUserBalance(ctx, store.AdjustUserBalanceParams{BillingWriteParams: write(f.owner.ID), UserID: seller.ID, USDAmount: "1"}); err != nil {
			t.Fatal(err)
		}
		if _, err = s.store.PurchaseBillingPlan(ctx, store.PurchaseBillingPlanParams{BillingWriteParams: write(seller.ID), UserID: seller.ID,
			PlanID: reverse.ID, PlanVersion: reverse.Version, PeriodCount: 1, AcknowledgeThirdParty: true}); err != nil {
			t.Fatal(err)
		}
		if w := sendWith(buyerToken); w.Code != 200 || calls.Load() != before+3 {
			t.Fatalf("reciprocal plans: %d %s", w.Code, w.Body)
		}
		err = s.store.DB().QueryRowContext(ctx, `SELECT count(*) FROM usage_requests a
            JOIN usage_requests b ON b.request_id=a.upstream_request_id JOIN usage_requests c ON c.request_id=b.upstream_request_id
            JOIN billing_charge_allocations first_charge ON first_charge.request_id=a.request_id
            JOIN billing_charge_allocations middle_charge ON middle_charge.request_id=b.request_id
            JOIN billing_charge_allocations last_charge ON last_charge.request_id=c.request_id
            WHERE a.api_key_id=$1 AND b.user_id=$2 AND c.user_id=$3 AND last_charge.source_type='cash'
              AND first_charge.source_type='subscription' AND middle_charge.source_type='subscription'
              AND first_charge.amount_usd=middle_charge.amount_usd AND last_charge.amount_usd=3*first_charge.amount_usd
              AND b.key_prefix='plan-quota' AND c.key_prefix='plan-quota' AND c.upstream_account_id=$4`,
			buyerKeyID, seller.ID, buyer.ID, officialID).Scan(&matched)
		if err != nil || matched != 1 {
			t.Fatalf("reciprocal loopbacks ending in cash=%d: %v", matched, err)
		}
		// Neither side may advertise the other as a provider indefinitely
		// when a cycle has no reachable account to serve the request.
		noOfficial.Store(true)
		expectSellerCatalog(false)
		noOfficial.Store(false)
		expectSellerCatalog(true)
		// A full selected pool can still use the built-in route when CPA
		// has no eligible official account in that pool.
		ids := make([]string, store.MaxUpstreamAllocationCandidates)
		for i := range ids {
			ids[i] = fmt.Sprintf("%016x", i+1)
		}
		if _, err = s.store.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,owner_user_id,credential_kind,status)
            SELECT id,'codex',$1,'oauth','available' FROM unnest($2::text[]) id`, seller.ID, ids); err != nil {
			t.Fatal(err)
		}
		if _, err = s.store.SetPlanProviderScope(ctx, store.SetPlanProviderScopeParams{PlanID: plan.ID, SellerUserID: seller.ID, Mode: "selected",
			ExpectedRevision: scope.Revision, AccountIDs: ids, ActorUserID: seller.ID}); err != nil {
			t.Fatal(err)
		}
		if w := sendWith(buyerToken); w.Code != 200 || calls.Load() != before+4 {
			t.Fatalf("full selected pool with fallback: %d %s", w.Code, w.Body)
		}

	})
}
