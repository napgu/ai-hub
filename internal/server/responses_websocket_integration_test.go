//go:build integration

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/wsw/codex-gateway/internal/feature"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

type wsIntegrationCPA struct {
	calls, upgrades atomic.Int32
	ready, routed   atomic.Bool
	expectPost      atomic.Bool
}

func startWSIntegrationCPA(t *testing.T, f alphaSearchHTTPFixture, model, account, other string) *wsIntegrationCPA {
	t.Helper()
	s := f.s
	stub := &wsIntegrationCPA{}
	callback := func(path string, body any, want int) []byte {
		data, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, "/internal/upstream-accounts/"+path, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer internal")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("callback %s: status=%d, want=%d body=%s", path, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pluginPath("upstream-accounts"):
			if !stub.routed.Load() {
				t.Error("unrestricted WS performed account discovery")
			}
			var accounts []gatewayproxy.UpstreamAccount
			for _, id := range []string{account, other} {
				if id == "" {
					continue
				}
				accounts = append(accounts, gatewayproxy.UpstreamAccount{ID: id, DisplayName: "official", MaskedEmail: "o***@example.com", Plan: "unknown", Status: "available", CliproxyStatus: "active", GatewayManualStatus: "enabled", GatewayQuotaStatus: "available", LastSyncedAt: time.Now().UTC()})
			}
			writeJSON(w, 200, map[string]any{"accounts": accounts})
		case pluginPath("upstream-accounts/websocket"):
			writeJSON(w, 200, map[string]any{"protocol": "responses_websocket_v1", "ready": stub.ready.Load()})
		case pluginPath("upstream-accounts/capabilities"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.AccountAccessProtocolV1, "group_upstream_account_scope": gatewayproxy.GroupUpstreamAccountScopeV1})
		case pluginPath("upstream-accounts/funding-layers"):
			writeJSON(w, 200, map[string]string{"protocol": gatewayproxy.GroupUpstreamAccountLayersV1})
		case pluginPath("upstream-accounts/quota"):
			writeJSON(w, 409, map[string]string{"error": "quota_not_observed"})
		case "/v1/responses":
			if r.Method == http.MethodPost && stub.expectPost.CompareAndSwap(true, false) {
				var body struct {
					Model, Input string
					Stream       bool
					Previous     string `json:"previous_response_id"`
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != model || body.Input != "full context" || !body.Stream ||
					body.Previous != "" || r.Header.Get("X-Codex-Gateway-WS-Connection") != "" {
					t.Error("unexpected fallback POST")
				}
				reportAllocation(t, s, store.UpstreamProviderCodex, r, account)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_http\",\"model\":%q,\"status\":\"completed\",\"usage\":{\"input_tokens\":100,\"output_tokens\":5,\"total_tokens\":105}}}\n\n", model)
				return
			}
			if r.Method != "GET" || !websocket.IsWebSocketUpgrade(r) {
				t.Error("unexpected HTTP generation")
				http.Error(w, "not a websocket", 400)
				return
			}
			id := r.Header.Get("X-Codex-Gateway-WS-Connection")
			if len(id) != 43 || r.Header.Get("Authorization") != "Bearer internal" || r.Header.Get("X-Codex-Gateway-Request") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Client-Request-Id") == "untrusted" {
				t.Error("invalid handshake headers")
			}
			c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			stub.upgrades.Add(1)
			var lastToken string
			var n int
			for {
				var msg struct {
					Type, Model, Input string
					Generate           *bool
					Previous           string `json:"previous_response_id"`
				}
				if err := c.ReadJSON(&msg); err != nil {
					return
				}
				stub.calls.Add(1)
				n++
				if msg.Model != model || msg.Type != "response.create" {
					t.Error("wrong WS model or type")
				}
				if msg.Input == "second" && msg.Previous != "resp_1" {
					t.Error("continuation lost")
				}
				switch msg.Input {
				case "refuse":
					// The plugin can reject a turn before a dispatch is claimed.
					_ = c.WriteJSON(map[string]any{"type": "error", "status": 426, "error": map[string]string{"message": "private"}})
					return
				case "replay", "restart":
					reason := "upstream requires HTTP replay"
					if msg.Input == "restart" {
						reason = "service restart"
					}
					_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseServiceRestart, reason), time.Now().Add(time.Second))
					return
				}
				generate := msg.Generate == nil || *msg.Generate
				claim := gatewayproxy.WebSocketClaim{ConnectionID: id, RequestID: uuid.NewString(), Model: model, Generate: &generate, UserID: f.owner.ID, Affinity: upstreamAffinityScope(s.config.KeyPepper, f.keyID)}
				var grant gatewayproxy.WebSocketGrant
				if json.Unmarshal(callback("ws-claim", claim, 200), &grant) != nil || grant.Token == "" || grant.Token == lastToken {
					t.Error("invalid dispatch")
					return
				}
				lastToken = grant.Token
				want, denied := account, other
				if msg.Input == "video" {
					want, denied = other, account
				}
				if stub.routed.Load() {
					var scope []gatewayproxy.AllocationGroup
					if json.Unmarshal([]byte(grant.Groups), &scope) != nil || len(scope) != 1 || len(scope[0].AccountIDs) != 1 || scope[0].AccountIDs[0] != want {
						t.Errorf("unexpected WS account grant: %s", grant.Groups)
					}
					if denied != "" {
						callback("attempt", map[string]any{"request_token": grant.Token, "user_id": f.owner.ID, "account_id": denied}, 403)
					}
				}
				callback("attempt", map[string]any{"request_token": grant.Token, "user_id": f.owner.ID, "account_id": want}, 204)
				if msg.Input == "eof" {
					return
				}
				rid := fmt.Sprintf("resp_%d", n)
				response := map[string]any{"id": rid, "model": model, "status": "completed"}
				if msg.Input == "first" {
					// Successful CPA events stay on the client socket regardless
					// of how CPA obtained the response.
					response["metadata"] = map[string]string{"upstream_transport": "https"}
				}
				if generate && msg.Input != "missing" {
					response["usage"] = map[string]int{"input_tokens": 100, "output_tokens": 5, "total_tokens": 105}
				}
				if err := c.WriteJSON(map[string]any{"type": "response.completed", "response": response}); err != nil {
					return
				}
			}
		default:
			t.Errorf("unexpected CPA request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(cpa.Close)
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))
	useLedger(s, s.upstream)
	return stub
}

// A real network upgrade through the production middleware, PostgreSQL and
// both authenticated allocation callbacks. CPA is the only test double.
func TestResponsesWebSocketPostgresIntegration(t *testing.T) {
	const model = "gpt-5.4-mini"
	const account, other = "1122334455667788", "2233445566778899"
	f := newPerRequestHTTPFixture(t, model)
	s, repo, ctx := f.s, f.s.store, t.Context()
	s.config.SidecarToken = "internal"
	s.config.SuppliersEnabled = false
	s.config.ResponsesWebSockets = true
	// An empty WS list must admit the key's eligible model, including
	// requests that reach it through a model alias.
	s.config.ResponsesWebSocketModels = nil
	s.config.ResponsesWebSocketKeyIDs = []string{f.keyID}
	s.config.ResponsesWebSocketMaxConnections = 8
	s.config.ResponsesWebSocketMaxPerKey = 4
	s.config.ResponsesWebSocketIdleTimeout = 45 * time.Second
	s.config.Limits.KeyRequestsPerDay = 20
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth')`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.PutSubscription(ctx, store.PutSubscriptionParams{BillingWriteParams: store.BillingWriteParams{OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "test"}, UserID: f.owner.ID, Name: "Test", ModelIDs: []string{model}, Tier: store.BillingTierDay, AllowanceUSD: "1"}); err != nil {
		t.Fatal(err)
	}

	stub := startWSIntegrationCPA(t, f, model, account, other)
	gateway := httptest.NewServer(s.Handler())
	defer gateway.Close()
	addr := "ws" + strings.TrimPrefix(gateway.URL, "http") + "/v1/responses"
	header := http.Header{"Authorization": {"Bearer " + f.token}, "Cookie": {"secret=value"}, "X-Codex-Gateway-Request": {"fake"}, "X-Client-Request-Id": {"untrusted"}}
	header.Set("Session-Id", uuid.NewString())
	expectFallback := func() {
		t.Helper()
		conn, resp, err := websocket.DefaultDialer.Dial(addr, header)
		if conn != nil {
			_ = conn.Close()
		}
		if err == nil || resp == nil || resp.StatusCode != http.StatusUpgradeRequired {
			t.Fatalf("expected HTTP 426, got %v, %v", resp, err)
		}
		defer resp.Body.Close()
		var body struct {
			Error struct{ Code, Message string }
		}
		if json.NewDecoder(resp.Body).Decode(&body) != nil || body.Error.Code != "responses_websocket_unsupported" ||
			!strings.Contains(body.Error.Message, "HTTPS/SSE") {
			t.Fatalf("invalid fallback response: %+v", body)
		}
	}
	expectFallback()
	stub.ready.Store(true)
	dial := func() *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial(addr, header)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		_ = c.SetReadDeadline(time.Now().Add(45 * time.Second))
		return c
	}
	send := func(c *websocket.Conn, body, want string) []byte {
		t.Helper()
		if err := c.WriteMessage(websocket.TextMessage, []byte(body)); err != nil {
			t.Fatal(err)
		}
		_, data, err := c.ReadMessage()
		if err != nil || !strings.Contains(string(data), want) {
			t.Fatalf("want %q got %s, %v", want, data, err)
		}
		return data
	}
	for _, mode := range []string{"missing", "eof", "restart"} {
		c := dial()
		want := "ws_upstream_disconnected"
		if mode == "missing" {
			want = "upstream_usage_missing"
		}
		send(c, fmt.Sprintf(`{"type":"response.create","model":"alias","input":%q}`, mode), want)
		_ = c.Close()
	}
	unsupported := func(c *websocket.Conn, body string) {
		t.Helper()
		data := send(c, body, "responses_websocket_unsupported")
		var event struct {
			Type   string
			Status int
			Error  struct{ Code, Message string }
		}
		if json.Unmarshal(data, &event) != nil || event.Type != "error" || event.Status != 426 ||
			event.Error.Code != "responses_websocket_unsupported" || !strings.Contains(event.Error.Message, "HTTPS/SSE") || bytes.Contains(data, []byte("private")) {
			t.Fatalf("unexpected transport error: %s", data)
		}
		if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
			t.Fatalf("expected policy close, got %v", err)
		}
	}
	// Codex redials WS after an error frame. Its next handshake must see
	// the same HTTP refusal even though CPA still advertises WS support.
	unsupported(dial(), `{"type":"response.create","model":"alias","input":"replay"}`)
	expectFallback()
	// A client that follows the error frame directly can POST immediately.
	// No HTTP request is authorized in this stub until the client sends it.
	unsupported(dial(), `{"type":"response.create","model":"alias","input":"refuse"}`)
	stub.expectPost.Store(true)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"alias","stream":true,"input":"full context"}`))
	req.Header = header.Clone()
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "resp_http") || stub.expectPost.Load() {
		t.Fatalf("explicit SSE fallback: %d %s", w.Code, w.Body)
	}
	c := dial()
	send(c, `{"type":"response.create","model":"alias","input":"warm","generate":false}`, "response.completed")
	stub.ready.Store(false)
	unsupported(c, `{"type":"response.create","previous_response_id":"resp_1","input":"lost capability"}`)
	stub.ready.Store(true)
	expectFallback()
	c = dial()
	send(c, `{"type":"response.create","model":"alias","input":"first"}`, "resp_1")
	send(c, `{"type":"response.create","previous_response_id":"resp_1","input":"second"}`, "resp_2")
	if _, _, err := repo.SetAPIKeyStatus(ctx, f.owner.ID, f.keyID, store.StatusDisabled, time.Now()); err != nil {
		t.Fatal(err)
	}
	send(c, `{"type":"response.create","previous_response_id":"resp_2","input":"revoked"}`, "key_disabled")
	if stub.calls.Load() != 8 || stub.upgrades.Load() != 7 {
		t.Fatalf("calls=%d upgrades=%d", stub.calls.Load(), stub.upgrades.Load())
	}
	var total, settled, failed, refused, billed, leases int
	err := repo.DB().QueryRowContext(ctx, `SELECT count(*),
 count(*) FILTER(WHERE u.state='completed' AND b.state='settled' AND u.input_tokens=100 AND u.output_tokens=5 AND u.model=$1 AND u.requested_model='alias' AND u.upstream_account_id=$2),
 count(*) FILTER(WHERE u.state='failed' AND u.error_code IN ('upstream_usage_missing','ws_upstream_disconnected')),
 count(*) FILTER(WHERE u.state='failed' AND u.error_code='responses_websocket_unsupported' AND b.state='settled'),
 (SELECT count(*) FROM billing_ledger_entries WHERE entry_type='usage_charge' AND amount_usd<>0),
 (SELECT count(*) FROM concurrency_leases)
 FROM usage_requests u JOIN billing_reservations b USING(request_id)`, model, account).Scan(&total, &settled, &failed, &refused, &billed, &leases)
	if err != nil || total != 10 || settled != 3 || failed != 3 || refused != 3 || billed != 3 || leases != 0 {
		t.Fatalf("total=%d settled=%d failed=%d refused=%d charged=%d leases=%d err=%v", total, settled, failed, refused, billed, leases, err)
	}

	// Once OAuth rules exist, check the effective model and the normalized
	// stream event on every turn. A connection cannot move to the account
	// protecting a newly requested feature, even if that account is ready.
	if _, _, err := repo.SetAPIKeyStatus(ctx, f.owner.ID, f.keyID, store.StatusActive, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,credential_kind) VALUES($1,'codex','available','oauth')`, other); err != nil {
		t.Fatal(err)
	}
	actor := store.EgressActor{UserID: f.owner.ID}
	if err := repo.ReplaceOAuthRule(ctx, account, 1, feature.Rule{Only: []string{"stream"}, OnlyModels: []string{model}}, actor); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReplaceOAuthRule(ctx, other, 1, feature.Rule{Only: []string{"video_read"}, Policy: "strict"}, actor); err != nil {
		t.Fatal(err)
	}
	stub.routed.Store(true)
	c = dial()
	send(c, `{"type":"response.create","model":"alias","input":"warm","generate":false}`, "resp_1")
	send(c, `{"type":"response.create","previous_response_id":"resp_1","input":"second"}`, "resp_2")
	send(c, `{"type":"response.append","tools":[{"type":"video_read"}],"input":"video"}`, "upstream_resource_conflict")
	_ = c.Close()
	c = dial()
	send(c, `{"type":"response.create","model":"alias","tools":[{"type":"video_read"}],"input":"video"}`, "resp_1")
	if err := repo.ReplaceOAuthRule(ctx, other, 2, feature.Rule{ExcludeModels: []string{model}}, actor); err != nil {
		t.Fatal(err)
	}
	send(c, `{"type":"response.append","input":"now denied"}`, "upstream_resource_conflict")
	_ = c.Close()
	if err := repo.ReplaceOAuthRule(ctx, account, 2, feature.Rule{ExcludeModels: []string{model}}, actor); err != nil {
		t.Fatal(err)
	}
	c = dial()
	send(c, `{"type":"response.create","model":"alias","input":"warm","generate":false}`, "upstream_feature_unavailable")
	_ = c.Close()
	var matched, protected, blocked int
	err = repo.DB().QueryRowContext(ctx, `SELECT
		count(*) FILTER (WHERE upstream_account_id=$1 AND route_reason='matched' AND 'stream'=ANY(route_features)),
		count(*) FILTER (WHERE upstream_account_id=$2 AND route_reason='strict' AND 'video_read'=ANY(route_features)),
		count(*) FILTER (WHERE state='failed' AND error_code IN ('upstream_resource_conflict','upstream_feature_unavailable')),
		(SELECT count(*) FROM concurrency_leases)
		FROM usage_requests`, account, other).Scan(&matched, &protected, &blocked, &leases)
	if err != nil || matched != 2 || protected != 1 || blocked != 3 || leases != 0 || stub.calls.Load() != 11 {
		t.Fatalf("routed WS matched=%d protected=%d blocked=%d leases=%d forwarded=%d err=%v", matched, protected, blocked, leases, stub.calls.Load(), err)
	}
}
