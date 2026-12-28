//go:build integration

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/wsw/codex-gateway/internal/egress"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

const (
	wsSupplierID     = "a000000000000001"
	wsOAuthID        = "a000000000000002"
	wsFirstTurn      = `{"type":"response.create","model":"alias","input":"first"}`
	wsOtherModelTurn = `{"type":"response.create","model":"` + searchTestDeniedModel + `","input":"other"}`
)

type wsSupplierFixture struct {
	alphaSearchHTTPFixture
	addr               string
	cpa                *wsIntegrationCPA
	handshakes, frames atomic.Int32
	refuse             atomic.Bool
	delay              atomic.Pointer[wsHandshakeDelay]
	resumeTurn         chan struct{}
}

type wsHandshakeDelay struct {
	started, done chan struct{}
}

// The TLS test process trusts only the local test certificate. The existing
// CONNECT fixture verifies the destination, account and signed route ticket.
func newWSSupplierFixture(t *testing.T) *wsSupplierFixture {
	t.Helper()
	f := &wsSupplierFixture{alphaSearchHTTPFixture: combinationRoutingFixture(t), resumeTurn: make(chan struct{})}
	s := f.s
	s.config.SidecarToken = "internal"
	s.config.ResponsesWebSockets = true
	s.config.ResponsesWebSocketSuppliers = true
	s.config.ResponsesWebSocketModels = []string{searchTestModel}
	s.config.ResponsesWebSocketMaxConnections = 8
	s.config.ResponsesWebSocketMaxPerKey = 4
	s.config.ResponsesWebSocketIdleTimeout = 45 * time.Second
	f.cpa = startWSIntegrationCPA(t, f.alphaSearchHTTPFixture, searchTestModel, wsOAuthID, "")
	f.cpa.routed.Store(true)
	testSupplierEgress(t, s, wsSupplierID, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.serveSupplier(t, w, r)
	}))
	gateway := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		gateway.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.ShutdownWebSockets(ctx, 0); err != nil {
			t.Error(err)
		}
	})
	f.addr = "ws" + strings.TrimPrefix(gateway.URL, "http") + "/v1/responses"
	return f
}

func (f *wsSupplierFixture) addSupplier(t *testing.T, id, owner string, rule feature.Rule, enabled bool) {
	t.Helper()
	ctx := t.Context()
	repo := f.s.store.WithUpstreamProvider("codex").WithUpstreamOwner(owner)
	if owner == "" {
		owner = f.owner.ID
	}
	actor := store.EgressActor{UserID: owner}
	key, err := security.EncryptSupplierKey(f.s.config.APIKeyEncryptionKey, id, "sk-"+id)
	if err != nil {
		t.Fatal(err)
	}
	err = repo.CreateModelSupplier(ctx, store.ModelSupplier{
		ID: id, BaseURL: "https://supplier.example.com/custom/v1", Ciphertext: key, Models: []string{searchTestModel}, Rule: rule,
	}, "", actor)
	if err != nil {
		t.Fatal(err)
	}
	if enabled {
		if err := repo.UpdateSupplierWebSocket(ctx, id, 1, true, actor); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *wsSupplierFixture) serveSupplier(t *testing.T, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.Host != "supplier.example.com" || r.RequestURI != "/custom/v1/responses" ||
		!websocket.IsWebSocketUpgrade(r) || len(r.Header.Values("Authorization")) != 1 || r.Header.Get("Authorization") != "Bearer sk-"+wsSupplierID {
		t.Error("expected a native WSS upgrade authenticated with the selected supplier key")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for name := range r.Header {
		if strings.HasPrefix(name, "X-Codex-Gateway-") || name == "Cookie" || name == "Proxy-Authorization" ||
			name == "Session-Id" || name == "Thread-Id" || strings.Contains(r.Header.Get(name), "untrusted") {
			t.Errorf("supplier received private header %s", name)
		}
	}
	f.handshakes.Add(1)
	if f.refuse.Load() {
		http.Error(w, "private-supplier-error", http.StatusNotFound)
		return
	}
	delay := f.delay.Swap(nil)
	if delay != nil {
		defer close(delay.done)
		close(delay.started)
		// Hold the 101 until the Gateway has cancelled the pending dial.
		// A late upgrade may fail or find the other side already closed.
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
			t.Error("supplier upgrade remained pending after client disconnect")
		}
	}
	c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		// A cancelled dial can close the connection before the delayed 101.
		if delay == nil {
			t.Error(err)
		}
		return
	}
	defer c.Close()
	for n := 1; ; n++ {
		var frame map[string]json.RawMessage
		if err := c.ReadJSON(&frame); err != nil {
			return
		}
		f.frames.Add(1)
		if wsString(frame["type"]) != "response.create" || wsString(frame["model"]) != searchTestModel ||
			frame["stream"] != nil || frame["background"] != nil || frame["client_metadata"] != nil || string(frame["store"]) != "false" {
			t.Error("incorrect supplier frame type, model or streaming/storage options")
		}
		if n > 1 && wsString(frame["previous_response_id"]) != fmt.Sprintf("resp_supplier_%d", n-1) {
			t.Error("continuation did not reference the previous response on this connection")
		}
		if f.s.supplierRuntime.active(wsSupplierID) != 1 {
			t.Error("executing supplier was not reserved for this turn")
		}
		id := fmt.Sprintf("resp_supplier_%d", n)
		response := map[string]any{"id": id, "model": searchTestModel, "status": "completed"}
		kind := "response.completed"
		input := wsString(frame["input"])
		if input == "pause" {
			if err := c.WriteJSON(map[string]any{"type": "response.created", "response": map[string]string{
				"id": id, "model": searchTestModel, "status": "in_progress",
			}}); err != nil {
				return
			}
			select {
			case <-f.resumeTurn:
			case <-t.Context().Done():
				return
			}
		}
		switch input {
		case "warm":
			if string(frame["generate"]) != "false" {
				t.Error("supplier prewarm did not preserve generate:false")
			}
		case "eof":
			return
		case "limit":
			_ = c.WriteJSON(map[string]any{"type": "error", "status": 429, "error": map[string]string{"message": "private-supplier-error"}})
			return
		case "nested-limit":
			kind, response["status"] = "response.failed", "failed"
			response["error"] = map[string]string{"code": "rate_limit_exceeded", "message": "private-supplier-error"}
		case "missing":
			// Real generations without usage must fail.
		case "stall":
			kind, response["status"] = "response.created", "in_progress"
		default:
			if input == "cancel" {
				kind, response["status"] = "response.cancelled", "cancelled"
			}
			if n == 3 && !bytes.Contains(frame["input"], []byte("function_call_output")) {
				t.Error("append dropped its tool result")
			}
			response["usage"] = map[string]int{"input_tokens": 100, "output_tokens": 5, "total_tokens": 105}
		}
		if err := c.WriteJSON(map[string]any{"type": kind, "response": response}); err != nil {
			return
		}
	}
}

func wsSupplierHeaders(token string) http.Header {
	return http.Header{
		"Authorization": {"Bearer " + token}, "Cookie": {"untrusted=cookie"}, "Session-Id": {"untrusted-session"},
		"X-Codex-Gateway-Request": {"untrusted-request"}, "X-Client-Request-Id": {"untrusted-id"}, "Thread-Id": {"untrusted-thread"},
	}
}

func (f *wsSupplierFixture) dial(t *testing.T, token string) *websocket.Conn {
	t.Helper()
	c, resp, err := websocket.DefaultDialer.Dial(f.addr, wsSupplierHeaders(token))
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
			t.Fatalf("WebSocket upgrade: %s", resp.Status)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func supplierTurn(t *testing.T, c *websocket.Conn, body, want string) {
	t.Helper()
	if err := c.WriteMessage(websocket.TextMessage, []byte(body)); err != nil {
		t.Fatal(err)
	}
	supplierEvent(t, c, want)
}

func supplierEvent(t *testing.T, c *websocket.Conn, want string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(45 * time.Second))
	_, data, err := c.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("private-supplier-error")) || bytes.Contains(data, []byte("sk-"+wsSupplierID)) {
		t.Fatal("raw supplier error or credential leaked")
	}
	var event struct {
		Type     string
		Response struct{ ID string }
		Error    struct{ Code string }
	}
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatal(err)
	}
	got := event.Type
	if event.Type == "response.completed" {
		got = event.Response.ID
	} else if event.Type == "error" && want != "error" {
		got = event.Error.Code
	}
	if got != want {
		t.Fatalf("got %s (%s), want %s", event.Type, got, want)
	}
}

func (f *wsSupplierFixture) assertSettled(t *testing.T, wantCharges int) {
	t.Helper()
	var leases, pending, charges, distinct int
	err := f.s.store.DB().QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM concurrency_leases),
		(SELECT count(*) FROM billing_reservations WHERE state<>'settled') +
		(SELECT count(*) FROM quota_reservations WHERE state<>'settled'),
		count(*), count(DISTINCT request_id)
		FROM billing_ledger_entries WHERE entry_type='usage_charge' AND amount_usd<>0`).Scan(&leases, &pending, &charges, &distinct)
	if err != nil || leases != 0 || pending != 0 || charges != wantCharges || distinct != charges || f.s.supplierRuntime.active(wsSupplierID) != 0 {
		t.Fatalf("leases=%d pending=%d charges=%d distinct=%d want=%d: %v", leases, pending, charges, distinct, wantCharges, err)
	}
}

func TestResponsesWebSocketRuntimeSettingsPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		f.addSupplier(t, wsSupplierID, "", feature.Rule{}, true)
		revision := 1
		save := func(changes map[string]any) {
			t.Helper()
			fields := map[string]any{
				"ws_enabled": nil, "ws_suppliers": nil, "ws_models": nil, "ws_key_ids": nil,
				"ws_max_connections": nil, "ws_max_per_key": nil, "ws_idle_timeout": nil,
			}
			maps.Copy(fields, changes)
			f.send(t, "PUT", "/admin/gateway-runtime/websocket", map[string]any{
				"revision": revision, "overrides": fields,
			}, f.cookie, 200)
			revision++
		}
		rejectDial := func(status int) {
			t.Helper()
			c, resp, err := websocket.DefaultDialer.Dial(f.addr, http.Header{"Authorization": {"Bearer " + f.token}})
			if c != nil {
				_ = c.Close()
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			if err == nil || resp == nil || resp.StatusCode != status {
				t.Fatalf("expected upgrade status %d, got %v (%v)", status, resp, err)
			}
		}

		// Disable WS between the first and last events of one paid turn. Only
		// the next turn and new handshakes should be denied.
		c := f.dial(t, f.token)
		supplierTurn(t, c, `{"type":"response.create","model":"alias","input":"pause"}`, "response.created")
		save(map[string]any{"ws_enabled": false})
		rejectDial(426)
		close(f.resumeTurn)
		supplierEvent(t, c, "resp_supplier_1")
		supplierTurn(t, c, `{"type":"response.append","input":"denied"}`, "responses_websocket_unsupported")
		f.assertSettled(t, 1)

		for _, tc := range []struct {
			field string
			value any
			want  string
		}{
			{"ws_suppliers", false, "responses_websocket_unsupported"},
			{"ws_key_ids", []string{uuid.NewString()}, "responses_websocket_unsupported"},
			{"ws_models", []string{searchTestDeniedModel}, "ws_model_unsupported"},
		} {
			save(nil)
			c = f.dial(t, f.token)
			save(map[string]any{tc.field: tc.value})
			rejectDial(426)
			supplierTurn(t, c, wsFirstTurn, tc.want)
		}
		// Restoring inheritance must replace the handshake's "all models"
		// override with the deployment's restricted list.
		save(map[string]any{"ws_models": []string{}})
		c = f.dial(t, f.token)
		save(nil)
		supplierTurn(t, c, wsOtherModelTurn, "ws_model_unsupported")
		if f.frames.Load() != 1 {
			t.Fatal("a restricted turn reached the supplier")
		}

		// Shrinking connection limits blocks new dials. A shorter timeout
		// only applies to the new connection, even after an old turn resets its timer.
		c = f.dial(t, f.token)
		save(map[string]any{"ws_max_connections": 1})
		rejectDial(429)
		save(map[string]any{"ws_max_per_key": 1})
		rejectDial(429)
		save(map[string]any{"ws_idle_timeout": "1s"})
		supplierTurn(t, c, wsFirstTurn, "resp_supplier_1")
		short := f.dial(t, f.token)
		_ = short.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := short.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
			t.Fatalf("new connection did not honor idle timeout: %v", err)
		}
		supplierTurn(t, c, `{"type":"response.append","input":"still active"}`, "resp_supplier_2")
		f.assertSettled(t, 3)
	})
}

func TestResponsesWebSocketSupplierCombinationPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		f.s.config.ResponsesWebSocketModels = nil
		ctx, repo := t.Context(), f.s.store.WithUpstreamProvider("codex")
		const video = "a000000000000003"
		f.addSupplier(t, wsSupplierID, "", feature.Rule{Only: []string{"stream"}, Exclude: []string{"video_read"}}, true)
		f.addSupplier(t, video, "", feature.Rule{Only: []string{"video_read"}}, true)
		combo, err := repo.SaveSupplierCombination(ctx, store.SupplierCombination{
			Name: "WS pair", AccessMode: "shared", Members: []store.SupplierMember{{ID: wsSupplierID, Revision: 2}, {ID: video, Revision: 2}},
		}, false, false, store.EgressActor{UserID: f.owner.ID})
		if err != nil {
			t.Fatal(err)
		}

		// With CPA unavailable, an empty WS list must admit the supplier
		// while preserving the API key's own model restrictions.
		supplierTurn(t, f.dial(t, f.token), wsOtherModelTurn, "model_not_allowed")
		c := f.dial(t, f.token)
		if f.handshakes.Load() != 0 {
			t.Fatal("upstream dialed before admission")
		}
		supplierTurn(t, c, `{"type":"response.create","model":"alias","input":"warm","generate":false,"stream":true,"background":false,"client_metadata":{"ws_request_header_traceparent":"untrusted"}}`, "resp_supplier_1")
		supplierTurn(t, c, `{"type":"response.create","previous_response_id":"resp_supplier_1","input":"first"}`, "resp_supplier_2")
		supplierTurn(t, c, `{"type":"response.append","input":[{"type":"function_call_output","call_id":"call_a","output":"ok"}]}`, "resp_supplier_3")
		other := invitationResponse(t, f.send(t, "POST", "/admin/api-keys", map[string]any{"name": "Other WS key"}, f.cookie, 201))
		for _, token := range []string{f.token, other["api_key"].(string)} {
			supplierTurn(t, f.dial(t, token), `{"type":"response.create","model":"alias","previous_response_id":"resp_supplier_3","input":"foreign"}`, "previous_response_not_found")
		}
		supplierTurn(t, c, `{"type":"response.append","input":"video","tools":[{"type":"video_read"}]}`, "upstream_resource_conflict")
		if f.handshakes.Load() != 1 || f.frames.Load() != 3 || f.cpa.upgrades.Load() != 0 || f.s.supplierRuntime.active(combo.ID) != 0 {
			t.Fatalf("handshakes=%d frames=%d CPA upgrades=%d", f.handshakes.Load(), f.frames.Load(), f.cpa.upgrades.Load())
		}
		var attributed, charged int
		err = repo.DB().QueryRowContext(ctx, `SELECT count(*),
			count(*) FILTER (WHERE u.input_tokens=100 AND u.output_tokens=5 AND b.charged_usd>0 AND
				EXISTS (SELECT 1 FROM billing_ledger_entries l WHERE l.request_id=u.request_id AND l.entry_type='usage_charge'
					AND l.upstream_account_id=$1 AND l.combination_id=$2))
			FROM usage_requests u JOIN billing_reservations b USING(request_id)
			WHERE u.state='completed' AND u.upstream_account_id=$1 AND u.combination_id=$2 AND u.combination_name=$3
			  AND u.model=$4 AND u.requested_model='alias' AND 'stream'=ANY(u.route_features)`,
			wsSupplierID, combo.ID, combo.Name, searchTestModel).Scan(&attributed, &charged)
		if err != nil || attributed != 3 || charged != 2 {
			t.Fatalf("attributed=%d charged=%d: %v", attributed, charged, err)
		}
		f.assertSettled(t, 2)
	})
}

func TestResponsesWebSocketSupplierPolicyPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		ctx, repo := t.Context(), f.s.store.WithUpstreamProvider("codex")
		actor := store.EgressActor{UserID: f.owner.ID}
		rule := feature.Rule{Only: []string{"stream"}, Policy: "strict"}
		f.addSupplier(t, wsSupplierID, "", rule, false)
		expectFallback := func() {
			t.Helper()
			c, resp, err := websocket.DefaultDialer.Dial(f.addr, wsSupplierHeaders(f.token))
			if c != nil {
				_ = c.Close()
			}
			if err == nil || resp == nil || resp.StatusCode != 426 {
				t.Fatalf("expected 426, got %v (%v)", resp, err)
			}
			_ = resp.Body.Close()
		}
		expectFallback()
		if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth')`, wsOAuthID); err != nil {
			t.Fatal(err)
		}
		f.cpa.ready.Store(true)
		// An explicit WS list still excludes other eligible models even
		// when the client key itself is unrestricted.
		other := invitationResponse(t, f.send(t, "POST", "/admin/api-keys", map[string]any{"name": "Unrestricted WS key"}, f.cookie, 201))
		supplierTurn(t, f.dial(t, other["api_key"].(string)), wsOtherModelTurn, "ws_model_unsupported")
		// No opt-in means the supplier cannot execute, but its authorized
		// strict policy must still prevent a disclosure to an ordinary OAuth account.
		turn := func(body, want string) {
			t.Helper()
			c := f.dial(t, f.token)
			defer c.Close()
			supplierTurn(t, c, body, want)
		}
		turn(wsFirstTurn, "upstream_feature_unavailable")
		if f.cpa.upgrades.Load() != 0 || f.handshakes.Load() != 0 {
			t.Fatal("strict protection bypassed before dispatch")
		}
		rule.Policy = "fallback"
		if err := repo.ReplaceModelSupplierRule(ctx, wsSupplierID, 1, rule, actor); err != nil {
			t.Fatal(err)
		}
		// The only native route can disappear between the mixed-pool
		// handshake and the first turn. Never dispatch to the HTTP supplier.
		c := f.dial(t, f.token)
		f.cpa.ready.Store(false)
		supplierTurn(t, c, wsFirstTurn, "responses_websocket_unsupported")
		_ = c.Close()
		f.cpa.ready.Store(true)
		expectFallback() // One handshake for the same client, then native WS is available again.
		turn(wsFirstTurn, "resp_1")
		if err := repo.UpdateSupplierWebSocket(ctx, wsSupplierID, 2, true, actor); err != nil {
			t.Fatal(err)
		}

		// An HTTP refusal of the upgrade is safe to retry. After attempting
		// the first business frame, even an immediate EOF is not safe.
		f.refuse.Store(true)
		turn(wsFirstTurn, "resp_1")
		f.refuse.Store(false)
		for _, tc := range []struct{ input, want string }{
			{"eof", "ws_upstream_disconnected"},
			{"missing", "upstream_usage_missing"},
			{"cancel", "response_cancelled"},
			{"limit", "supplier_rate_limited"},
			{"nested-limit", "supplier_rate_limited"},
		} {
			started := time.Now()
			turn(fmt.Sprintf(`{"type":"response.create","model":"alias","input":%q}`, tc.input), tc.want)
			if tc.want == "supplier_rate_limited" {
				runtime := &f.s.supplierRuntime
				runtime.mu.Lock()
				cooled := runtime.cooldown[wsSupplierID].After(started)
				runtime.mu.Unlock()
				if !cooled {
					t.Fatalf("%s did not cool down the selected credential", tc.input)
				}
				runtime.clearCooldown(wsSupplierID)
			}
		}
		if f.cpa.calls.Load() != 2 || f.cpa.upgrades.Load() != 2 || f.handshakes.Load() != 6 || f.frames.Load() != 5 {
			t.Fatalf("CPA calls=%d upgrades=%d supplier handshakes=%d frames=%d", f.cpa.calls.Load(), f.cpa.upgrades.Load(), f.handshakes.Load(), f.frames.Load())
		}
		var fallback, cancelled int
		err := repo.DB().QueryRowContext(ctx, `SELECT
			count(*) FILTER (WHERE upstream_account_id=$1 AND route_reason='fallback' AND state='completed'),
			count(*) FILTER (WHERE upstream_account_id=$2 AND error_code='response_cancelled' AND input_tokens=100 AND output_tokens=5)
			FROM usage_requests`, wsOAuthID, wsSupplierID).Scan(&fallback, &cancelled)
		if err != nil || fallback != 2 || cancelled != 1 {
			t.Fatalf("fallback=%d cancelled with usage=%d: %v", fallback, cancelled, err)
		}
		f.assertSettled(t, 3) // Two OAuth calls and a cancelled turn with valid usage.
	})
}

func TestResponsesWebSocketSupplierConsentPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		ctx, repo := t.Context(), f.s.store
		if _, err := repo.DB().ExecContext(ctx, `UPDATE marketplace_settings SET enabled=true, allow_member_suppliers=true`); err != nil {
			t.Fatal(err)
		}
		seller, _, _ := profileHTTPMember(t, f.invitationHTTPFixture, "ws-seller")
		f.addSupplier(t, wsSupplierID, seller.ID, feature.Rule{}, true)
		write := func(actor string) store.BillingWriteParams {
			return store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: actor, Reason: "WS subscription test", At: time.Now().UTC()}
		}
		plan, err := repo.CreateSellerPlan(ctx, store.SellerPlanParams{BillingWriteParams: write(seller.ID),
			Name: "Supplier WS", PriceUSD: "1", Tier: "day", AllowanceUSD: "10", ModelIDs: []string{searchTestModel}, Active: true, UseOwnQuota: new(true)})
		if err != nil {
			t.Fatal(err)
		}
		review := store.PlanReviewWriteParams{PlanID: plan.ID, Version: plan.Version, ActorUserID: seller.ID, At: time.Now()}
		if _, err = repo.SubmitSellerPlan(ctx, review); err != nil {
			t.Fatal(err)
		}
		review.ActorUserID = f.owner.ID
		if _, err = repo.ReviewSellerPlan(ctx, store.ReviewSellerPlanParams{PlanReviewWriteParams: review, Approve: true}); err != nil {
			t.Fatal(err)
		}
		purchase, err := repo.PurchaseBillingPlan(ctx, store.PurchaseBillingPlanParams{BillingWriteParams: write(f.owner.ID), UserID: f.owner.ID,
			PlanID: plan.ID, PlanVersion: plan.Version, PeriodCount: 1, AcknowledgeThirdParty: true})
		if err != nil {
			t.Fatal(err)
		}
		// This key has no platform path. The member supplier remains usable
		// only by the key's opt-in, the purchased scope and the buyer's consent.
		if _, err := repo.DB().ExecContext(ctx, `UPDATE billing_channels SET provider_mode='selected',gpt_enabled=false WHERE is_default`); err != nil {
			t.Fatal(err)
		}
		catalog := func(want bool) {
			t.Helper()
			access, err := repo.CatalogAccessForKey(ctx, f.owner.ID, f.keyID)
			if err != nil {
				t.Fatal(err)
			}
			allowed := map[string]struct{}{searchTestModel: {}}
			models := f.s.supplierCatalog(ctx, f.owner.ID, allowed, true, access)
			if (len(models) > 0) != want {
				t.Fatalf("member supplier available=%v, want %v", models, want)
			}
		}
		catalog(true)
		for _, enabled := range []bool{false, true} {
			if _, err := repo.DB().ExecContext(ctx, `UPDATE api_keys SET allow_member_channel=$1 WHERE id=$2`, enabled, f.keyID); err != nil {
				t.Fatal(err)
			}
			catalog(enabled)
		}
		c := f.dial(t, f.token)
		supplierTurn(t, c, wsFirstTurn, "resp_supplier_1")
		var paid int
		err = repo.DB().QueryRowContext(ctx, `SELECT count(*) FROM usage_requests u
			JOIN billing_reservation_layers l USING(request_id)
			JOIN billing_charge_allocations a USING(request_id)
			WHERE u.upstream_account_id=$1 AND l.subscription_id=$2 AND l.account_ids=ARRAY[$1]::text[]
			  AND a.source_type='subscription'`, wsSupplierID, purchase.Subscription.ID).Scan(&paid)
		if err != nil || paid != 1 {
			t.Fatalf("expected seller subscription to pay for only the physical supplier, got %d: %v", paid, err)
		}
		if _, err = repo.SetThirdPartyConsent(ctx, store.SetThirdPartyConsentParams{
			UserID: f.owner.ID, SubscriptionID: purchase.Subscription.ID, Acknowledged: false,
		}); err != nil {
			t.Fatal(err)
		}
		catalog(false)
		supplierTurn(t, c, `{"type":"response.append","input":"revoked"}`, "error")
		if f.frames.Load() != 1 || f.handshakes.Load() != 1 || f.cpa.upgrades.Load() != 0 {
			t.Fatal("revoked turn reached an upstream")
		}
		f.assertSettled(t, 1)
	})
}

func TestResponsesWebSocketSupplierRevocationPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		ctx, repo := t.Context(), f.s.store.WithUpstreamProvider("codex")
		f.addSupplier(t, wsSupplierID, "", feature.Rule{}, true)
		const next = `{"type":"response.append","input":"revoked"}`
		open := func() *websocket.Conn {
			t.Helper()
			c := f.dial(t, f.token)
			supplierTurn(t, c, wsFirstTurn, "resp_supplier_1")
			return c
		}

		// The management path actively retires idle authenticated sockets.
		c := open()
		path := "/admin/cpa/api/codex/suppliers/" + wsSupplierID + "/websocket"
		f.send(t, "PUT", path, map[string]any{"revision": 2, "enabled": false}, f.cookie, 200)
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseGoingAway) {
			t.Fatalf("expected idle connection to retire after disabling supplier WS, got %v", err)
		}
		f.send(t, "PUT", path, map[string]any{"revision": 3, "enabled": true}, f.cookie, 200)

		// Mutate storage without a management notification to exercise the
		// per-turn checks against the already authenticated connection.
		c = open()
		if _, err := repo.SetEgressBinding(ctx, wsSupplierID, "", store.EgressActor{UserID: f.owner.ID}); err != nil {
			t.Fatal(err)
		}
		supplierTurn(t, c, next, "upstream_resource_conflict")

		c = open()
		ciphertext, err := security.EncryptSupplierKey(f.s.config.APIKeyEncryptionKey, wsSupplierID, "sk-rotated")
		if err != nil {
			t.Fatal(err)
		}
		if err = repo.ReplaceModelSupplierKey(ctx, store.ModelSupplier{ID: wsSupplierID, Revision: 4,
			Models: []string{searchTestModel}, Ciphertext: ciphertext}); err != nil {
			t.Fatal(err)
		}
		supplierTurn(t, c, next, "upstream_resource_conflict")
		if f.frames.Load() != 3 || f.handshakes.Load() != 3 {
			t.Fatal("stale supplier connection accepted another turn")
		}
		f.assertSettled(t, 3)
	})
}

func TestResponsesWebSocketSupplierSettlementPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		ctx, repo := t.Context(), f.s.store
		f.addSupplier(t, wsSupplierID, "", feature.Rule{}, true)
		// Fail both foreground settlement attempts after terminal usage has
		// committed. The client must not start another turn on this socket.
		_, err := repo.DB().ExecContext(ctx, `CREATE FUNCTION reject_ws_settlement() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'injected WS settlement error'; END $$;
		CREATE TRIGGER reject_ws_settlement BEFORE UPDATE OF state ON billing_reservations
		FOR EACH ROW WHEN (NEW.state='settled') EXECUTE FUNCTION reject_ws_settlement()`)
		if err != nil {
			t.Fatal(err)
		}
		c := f.dial(t, f.token)
		supplierTurn(t, c, wsFirstTurn, "resp_supplier_1")
		if _, _, err = c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseInternalServerErr) {
			t.Fatalf("expected close after settlement failure, got %v", err)
		}
		if _, err = repo.DB().ExecContext(ctx, `DROP TRIGGER reject_ws_settlement ON billing_reservations`); err != nil {
			t.Fatal(err)
		}
		for _, want := range []int{1, 0} {
			if n, err := repo.RetryUnsettledRequests(ctx, 10); err != nil || n != want {
				t.Fatalf("settlement recovery count=%d want=%d: %v", n, want, err)
			}
		}
		f.assertSettled(t, 1)

		// A supplier that does not implement the CPA interrupt extension
		// receives no extra frames, and both interrupt and shutdown release
		// the reservation even when the upstream never sends a terminal.
		const stall = `{"type":"response.create","model":"alias","input":"stall"}`
		c = f.dial(t, f.token)
		supplierTurn(t, c, stall, "response.created")
		supplierTurn(t, c, `{"type":"response.interrupt","response_id":"resp_supplier_1"}`, "response_cancelled")
		f.assertSettled(t, 1)
		c = f.dial(t, f.token)
		supplierTurn(t, c, stall, "response.created")
		drain, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := f.s.ShutdownWebSockets(drain, 0); err != nil {
			t.Fatal(err)
		}
		if f.frames.Load() != 3 || f.handshakes.Load() != 3 {
			t.Fatalf("handshakes=%d frames=%d", f.handshakes.Load(), f.frames.Load())
		}
		f.assertSettled(t, 1)
	})
}

func TestResponsesWebSocketSupplierDisconnectDuringUpgradePostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		f.addSupplier(t, wsSupplierID, "", feature.Rule{}, true)
		delay := &wsHandshakeDelay{make(chan struct{}), make(chan struct{})}
		f.delay.Store(delay)
		c := f.dial(t, f.token)
		if err := c.WriteMessage(websocket.TextMessage, []byte(wsFirstTurn)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-delay.started:
		case <-time.After(15 * time.Second):
			t.Fatal("supplier handshake never started")
		}
		// Await the Gateway's close acknowledgement before letting the
		// supplier reply 101. A bare TCP close would race its reader.
		if err := c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(5*time.Second)); err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
			t.Fatalf("gateway did not acknowledge client closure: %v", err)
		}
		_ = c.Close()
		select {
		case <-delay.done:
		case <-time.After(15 * time.Second):
			t.Fatal("supplier socket still open after client disconnect")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		if err := f.s.ShutdownWebSockets(ctx, 15*time.Second); err != nil {
			t.Fatal(err)
		}
		if f.handshakes.Load() != 1 || f.frames.Load() != 0 || f.cpa.upgrades.Load() != 0 {
			t.Fatalf("disconnected client caused dispatch: upgrades=%d frames=%d CPA upgrades=%d", f.handshakes.Load(), f.frames.Load(), f.cpa.upgrades.Load())
		}
		var cancelled int
		if err := f.s.store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM usage_requests WHERE state='cancelled' AND http_status=499`).Scan(&cancelled); err != nil || cancelled != 1 {
			t.Fatalf("cancelled turns=%d: %v", cancelled, err)
		}
		f.assertSettled(t, 0)
	})
}

func TestSupplierSocketHandshakeLimits(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		s := &Server{}
		s.config.APIKeyEncryptionKey = make([]byte, security.APIKeyEncryptionKeyBytes)
		key, err := security.EncryptSupplierKey(s.config.APIKeyEncryptionKey, wsSupplierID, "sk-test")
		if err != nil {
			t.Fatal(err)
		}
		v := store.ModelSupplier{ID: wsSupplierID, Provider: "codex", Ciphertext: key, ResponsesWSEnabled: true}
		large := strings.Repeat("x", 300<<10)
		var attempts atomic.Int32
		testSupplierEgress(t, s, v.ID, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			header := http.Header{}
			switch r.URL.Path {
			case "/redirect/v1/responses":
				http.Redirect(w, r, "/normal/v1/responses", http.StatusTemporaryRedirect)
				return
			case "/oversize/v1/responses":
				header.Set("X-Padding", large)
			}
			conn, err := (&websocket.Upgrader{}).Upgrade(w, r, header)
			if err == nil {
				defer conn.Close()
				_ = conn.WriteMessage(websocket.TextMessage, []byte(large))
			}
		}))
		for _, path := range []string{"redirect", "oversize", "normal"} {
			v.BaseURL = "https://supplier.example.com/" + path + "/v1"
			conn, failure := s.dialSupplierSocket(t.Context(), v, egress.Resolution{Mode: "global"})
			if path != "normal" {
				if conn != nil {
					_ = conn.Close()
					t.Fatalf("unexpected successful %s upgrade", path)
				}
				if failure == nil || failure.Status != http.StatusBadGateway {
					t.Fatalf("unexpected %s failure: %v", path, failure)
				}
				continue
			}
			if failure != nil {
				t.Fatalf("normal handshake failed: %v", failure)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, body, err := conn.ReadMessage(); err != nil || string(body) != large {
				t.Fatal("handshake limit persisted into the data stream")
			}
		}
		if attempts.Load() != 3 {
			t.Fatalf("unexpected upgrade attempts: %d", attempts.Load())
		}
	})
}

func TestWebSocketTurnRespectsChannelEditPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		f.addSupplier(t, wsSupplierID, "", feature.Rule{}, true)
		c := f.dial(t, f.token)
		supplierTurn(t, c, wsFirstTurn, "resp_supplier_1")
		if _, err := f.s.store.DB().ExecContext(t.Context(), `UPDATE billing_channels SET provider_mode='selected' WHERE is_default`); err != nil {
			t.Fatal(err)
		}
		supplierTurn(t, c, `{"type":"response.append","input":"denied"}`, "upstream_account_unavailable")
		if f.frames.Load() != 1 || f.cpa.upgrades.Load() != 0 {
			t.Fatal("a disallowed turn reached an upstream")
		}
		f.assertSettled(t, 1)
	})
}

func TestWebSocketTurnRejectsRevokedChannel(t *testing.T) {
	runSupplierTLSTest(t, func(t *testing.T) {
		f := newWSSupplierFixture(t)
		f.addSupplier(t, wsSupplierID, "", feature.Rule{}, true)
		c := f.dial(t, f.token)
		supplierTurn(t, c, wsFirstTurn, "resp_supplier_1")
		if _, err := f.s.store.DB().ExecContext(t.Context(), `
            INSERT INTO billing_channels(name,gpt_enabled,gpt_multiplier,gemini_enabled,gemini_multiplier,claude_enabled,claude_multiplier)
            VALUES('replacement',true,1,true,1,true,1);
            UPDATE billing_channels SET is_default=false,visibility='selected' WHERE is_default;
            UPDATE billing_channels SET is_default=true WHERE name='replacement'`); err != nil {
			t.Fatal(err)
		}
		supplierTurn(t, c, `{"type":"response.append","input":"denied"}`, "api_key_channel_revoked")
		if f.frames.Load() != 1 || f.cpa.upgrades.Load() != 0 {
			t.Fatal("revoked turn reached upstream")
		}
		f.assertSettled(t, 1)
		next, resp, err := websocket.DefaultDialer.Dial(f.addr, wsSupplierHeaders(f.token))
		if next != nil {
			_ = next.Close()
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("revoked socket handshake: %v %v", resp, err)
		}
	})
}
