//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const webSocketCapability = "/v0/management/gateway/upstream-accounts/websocket"

type webSocketClaim struct {
	ConnectionID string `json:"connection_id"`
	UserID       string `json:"user_id"`
	Affinity     string `json:"affinity"`
	RequestID    string `json:"request_id"`
	Model        string `json:"model"`
	Generate     *bool  `json:"generate"`
}

func (g *fakeGateway) claimWebSocket(w http.ResponseWriter, prefix string, body []byte) {
	var claim webSocketClaim
	if prefix != "/internal/upstream-accounts/" || json.Unmarshal(body, &claim) != nil ||
		claim.ConnectionID != scope(22) || claim.UserID != userAlice || claim.Affinity != scope(1) ||
		claim.RequestID == "" || claim.Model != model || claim.Generate == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	g.wsClaims = append(g.wsClaims, claim)
	if g.denyClaim {
		w.WriteHeader(http.StatusConflict)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{
		"token":  scope(byte(200 + len(g.wsClaims))),
		"groups": `[{"group_id":"00000000-0000-0000-0000-000000000000","all_accounts":true}]`,
	})
}

type webSocketFrame struct {
	Type     string `json:"type"`
	Model    string `json:"model"`
	Previous string `json:"previous_response_id"`
	Generate *bool  `json:"generate"`
}

// This is a real TLS WebSocket behind the harness CONNECT proxy. Record the
// upstream frames separately so CPA's synthetic prewarm cannot pass the test.
func (p *fakeProvider) serveWebSocket(w http.ResponseWriter, r *http.Request, behavior string) {
	if behavior == "denyws" {
		w.WriteHeader(http.StatusUpgradeRequired)
		return
	}
	upgrader := websocket.Upgrader{}
	c, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	for i := 1; ; i++ {
		_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
		var frame webSocketFrame
		if err := c.ReadJSON(&frame); err != nil {
			return
		}
		p.mu.Lock()
		p.wsFrames = append(p.wsFrames, frame)
		p.mu.Unlock()
		id := fmt.Sprintf("resp_%d", i)
		if frame.Generate != nil && !*frame.Generate {
			for _, kind := range []string{"created", "completed"} {
				if err := c.WriteJSON(map[string]any{"type": "response." + kind, "response": map[string]any{
					"id": id, "model": model, "object": "response", "status": kind, "output": []any{}, "usage": nil,
				}}); err != nil {
					return
				}
			}
			continue
		}
		for _, line := range strings.Split(sseBody, "\n") {
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				data = strings.NewReplacer("MODEL", model, "resp_1", id).Replace(data)
				if err := c.WriteMessage(websocket.TextMessage, []byte(data)); err != nil {
					return
				}
			}
		}
	}
}

func (h *harness) dialResponses(allow bool) *websocket.Conn {
	h.t.Helper()
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+internalKey)
	headers.Set("X-Codex-Gateway-User", userAlice)
	headers.Set("X-Codex-Gateway-Affinity", scope(1))
	headers.Set("X-Codex-Gateway-WS-Connection", scope(22))
	headers.Set("Session-Id", "sessionA")
	headers.Set("OpenAI-Beta", "responses_websockets=2026-02-06")
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	c, resp, err := dialer.Dial(strings.Replace(h.base, "http://", "ws://", 1)+"/v1/responses", headers)
	if err != nil {
		if allow || resp == nil || resp.StatusCode != http.StatusUpgradeRequired {
			h.t.Fatalf("unexpected handshake error %v, response %v", err, resp)
		}
		return nil
	}
	h.t.Cleanup(func() { _ = c.Close() })
	if !allow {
		h.t.Fatal("unsafe credential pool admitted")
	}
	return c
}

func writeResponseTurn(t *testing.T, c *websocket.Conn, prev string, generate bool) {
	t.Helper()
	frame := map[string]any{"type": "response.create", "model": model, "input": []any{map[string]string{"role": "user", "content": "hello"}}, "store": false, "stream": true}
	if !generate {
		frame["generate"] = false
	}
	if prev != "" {
		frame["previous_response_id"] = prev
	}
	if err := c.WriteJSON(frame); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(8 * time.Second))
}

func expectWebSocketUnsupported(t *testing.T, c *websocket.Conn, prev string) {
	t.Helper()
	writeResponseTurn(t, c, prev, true)
	var event struct {
		Type   string
		Status int
	}
	if err := c.ReadJSON(&event); err != nil || event.Type != "error" || event.Status != http.StatusUpgradeRequired {
		t.Fatalf("expected an explicit 426 error frame, got %+v (%v)", event, err)
	}
}

func responseTurn(t *testing.T, c *websocket.Conn, prev string, generate, success bool) string {
	t.Helper()
	writeResponseTurn(t, c, prev, generate)
	for {
		var event struct {
			Type     string
			Response struct {
				ID    string
				Usage any
			}
		}
		if err := c.ReadJSON(&event); err != nil {
			var closed *websocket.CloseError
			if success || !errors.As(err, &closed) {
				t.Fatal(err)
			}
			return ""
		}
		switch event.Type {
		case "response.completed":
			if !success || event.Response.ID == "" || (event.Response.Usage != nil) != generate {
				t.Fatalf("unexpected completion %+v", event)
			}
			return event.Response.ID
		case "response.failed", "error":
			if success {
				t.Fatalf("unexpected %s", event.Type)
			}
			return ""
		}
	}
}

func (h *harness) checkWebSocketReady(want bool) {
	h.t.Helper()
	status, body := h.management(http.MethodGet, webSocketCapability, managementKey, "")
	var resp struct {
		Protocol string
		Ready    *bool
	}
	if status != 200 || json.Unmarshal([]byte(body), &resp) != nil || resp.Protocol != "responses_websocket_v1" || resp.Ready == nil || *resp.Ready != want {
		h.t.Fatalf("WebSocket capability %d %s, want ready=%v", status, body, want)
	}
}

func (h *harness) postResponsesSSE(want account) {
	h.t.Helper()
	before := len(h.provider.seen())
	res := h.do(call{})
	if res.status != http.StatusOK || !strings.HasPrefix(res.headers.Get("Content-Type"), "text/event-stream") ||
		!strings.Contains(res.body, "response.completed") {
		h.t.Fatalf("expected completed HTTP/SSE response, got %d", res.status)
	}
	calls := h.provider.seen()
	if len(calls) != before+1 || calls[before].Method != http.MethodPost || calls[before].Bearer != want.token {
		h.t.Fatal("expected exactly one upstream POST on the WebSocket account")
	}
	if reports := h.gateway.reportsFor(res.token); len(reports) != 1 || reports[0].AccountID != want.id {
		h.t.Fatal("missing independent POST attribution")
	}
}

func TestResponsesWebSocket(t *testing.T) {
	t.Run("native_prewarm_and_incremental_turns", func(t *testing.T) {
		h := newHarness(t)
		// Start with the bound route already persisted. Otherwise the first
		// pick can race the startup reconciliation and correctly fail closed.
		route := h.route("route-a", "secret-a")
		account := h.addAccount("a", map[string]any{"websockets": true, "proxy_url": route})
		h.gateway.routes[account.id] = route
		h.start()
		h.checkWebSocketReady(true)
		c := h.dialResponses(true)
		prev := ""
		for i := 0; i < 3; i++ {
			prev = responseTurn(t, c, prev, i > 0, true)
			if want := fmt.Sprintf("resp_%d", i+1); prev != want {
				t.Fatalf("response %d = %q, want %q", i, prev, want)
			}
			if i == 1 {
				// A client POST between generations must leave the live WSS session intact.
				h.postResponsesSSE(account)
			}
		}
		calls := h.provider.seen()
		if len(calls) != 2 || calls[0].Method != http.MethodGet || calls[0].Via != "account-egress" || calls[0].Bearer != account.token ||
			calls[1].Via != "account-egress" {
			t.Fatalf("expected one WSS upgrade and one client POST on the bound route, got %v", h.served())
		}
		if u, p, ok := parseProxyBasic(calls[0].ProxyAuth); !ok || u != "route-a" || p != "secret-a" {
			t.Fatal("wrong CONNECT credentials")
		}
		for name := range calls[0].Headers {
			if strings.HasPrefix(strings.ToLower(name), "x-codex-gateway-") {
				t.Fatalf("leaked internal header: %s", name)
			}
		}
		h.gateway.mu.Lock()
		claims := append([]webSocketClaim(nil), h.gateway.wsClaims...)
		h.gateway.mu.Unlock()
		h.provider.mu.Lock()
		frames := append([]webSocketFrame(nil), h.provider.wsFrames...)
		h.provider.mu.Unlock()
		if len(claims) != 3 || len(frames) != 3 {
			t.Fatalf("got %d claims and %d native frames", len(claims), len(frames))
		}
		seen := map[string]bool{}
		for i, claim := range claims {
			if seen[claim.RequestID] || *claim.Generate != (i > 0) {
				t.Fatalf("bad claim for turn %d", i)
			}
			seen[claim.RequestID] = true
			reports := h.gateway.reportsFor(scope(byte(201 + i)))
			if len(reports) != 1 || reports[0].AccountID != account.id || reports[0].UserID != userAlice {
				t.Fatalf("missing per-turn attribution at %d", i)
			}
			frame := frames[i]
			if frame.Type != "response.create" || frame.Model != model || (frame.Generate != nil && !*frame.Generate) != (i == 0) ||
				i > 0 && frame.Previous != fmt.Sprintf("resp_%d", i) {
				t.Fatalf("unexpected frame %d: %+v", i, frame)
			}
		}
		// A long-lived socket does not retain account permissions.
		h.gateway.mu.Lock()
		h.gateway.permitted[userAlice] = map[string]bool{}
		h.gateway.mu.Unlock()
		responseTurn(t, c, prev, true, false)
		h.provider.mu.Lock()
		count := len(h.provider.wsFrames)
		h.provider.mu.Unlock()
		if count != 3 || len(h.provider.seen()) != len(calls) {
			t.Fatal("revoked turn reached provider")
		}
	})
	t.Run("credential_opt_in_does_not_convert_http", func(t *testing.T) {
		h := newHarness(t)
		account := h.addAccount("a", map[string]any{"proxy_url": h.proxy})
		h.addAccount("b", map[string]any{"websockets": true, "proxy_url": h.proxy})
		h.gateway.prefer = []string{account.id}
		h.start()
		h.checkWebSocketReady(false)
		h.dialResponses(false)
		setEnabled := func(enabled bool) {
			// CPA may deliver the completion hook just after the last frame.
			h.eventually("credential slot to drain", func() bool {
				status, body := h.management(http.MethodPut, webSocketCapability+"?id="+account.id, managementKey, fmt.Sprintf(`{"enabled":%t}`, enabled))
				if status == http.StatusConflict && strings.Contains(body, "upstream_account_draining") {
					return false
				}
				if status != 200 {
					t.Fatalf("credential update %d: %s", status, body)
				}
				return true
			})
			h.checkWebSocketReady(enabled)
		}
		setEnabled(true)
		h.postResponsesSSE(account)
		c := h.dialResponses(true)
		prev := responseTurn(t, c, "", false, true)
		if calls := h.provider.seen(); len(calls) != 2 || calls[1].Method != http.MethodGet || calls[1].Bearer != account.token {
			t.Fatal("expected HTTP POST and WSS upgrade on the opted-in account")
		}
		setEnabled(false)
		expectWebSocketUnsupported(t, c, prev)
		if len(h.provider.seen()) != 2 {
			t.Fatal("WebSocket refusal triggered an automatic upstream request")
		}
		h.postResponsesSSE(account)
		h.provider.mu.Lock()
		defer h.provider.mu.Unlock()
		if len(h.provider.wsFrames) != 1 || len(h.provider.calls) != 3 {
			t.Fatal("expected only the explicit client POST after disabling WebSockets")
		}
	})
	t.Run("capability_changed_during_pick", func(t *testing.T) {
		h := newHarness(t)
		h.addAccount("a", map[string]any{"websockets": true, "proxy_url": h.proxy})
		// Change the live credential after frontend auth and before the
		// scheduler's final readiness check. Only a scheduler rejection can
		// produce the required frame at this point.
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/internal/upstream-accounts/select" {
				status, _ := h.management(http.MethodPatch, "/v0/management/auth-files/fields", managementKey, `{"name":"codex-a.json","websockets":false}`)
				if status != http.StatusOK {
					t.Errorf("updating capability during selection returned %d", status)
				}
			}
			h.gateway.serve(w, r)
		}))
		t.Cleanup(gateway.Close)
		h.gatewayURL = gateway.URL
		h.start()
		expectWebSocketUnsupported(t, h.dialResponses(true), "")
		h.checkWebSocketReady(false)
		if len(h.provider.seen()) != 0 || len(h.gateway.reportsFor(scope(201))) != 0 {
			t.Fatal("transport rejection issued an upstream request or allocation report")
		}
	})
	for _, mode := range []string{"denyws", "denyclaim", "deadroute"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			route := h.proxy
			if mode == "deadroute" {
				route = h.route(deadRouteUser, "secret-a")
			}
			account := h.addAccount("a", map[string]any{"websockets": true, "proxy_url": route})
			if route != h.proxy {
				h.gateway.routes[account.id] = route
			}
			h.provider.set(account.token, mode)
			h.gateway.denyClaim = mode == "denyclaim"
			h.start()
			responseTurn(t, h.dialResponses(true), "", true, false)
			if !h.alive() {
				t.Fatal("CPA exited during refusal")
			}
			h.gateway.mu.Lock()
			claims := len(h.gateway.wsClaims)
			h.gateway.mu.Unlock()
			if claims != 1 {
				t.Fatalf("got %d claims", claims)
			}
			calls := h.provider.seen()
			if mode == "denyws" {
				if len(calls) == 0 {
					t.Fatal("no WebSocket upgrade attempted")
				}
				for _, call := range calls {
					if call.Method != http.MethodGet {
						t.Fatal("fallback to HTTP after 426")
					}
				}
			} else if len(calls) != 0 {
				t.Fatalf("%s reached provider", mode)
			}
			if mode == "deadroute" && len(h.provider.refusedConnects()) == 0 {
				t.Fatal("account CONNECT was not attempted")
			}
			if mode == "denyclaim" && len(h.gateway.reportsFor(scope(201))) != 0 {
				t.Fatal("unclaimed turn allocated")
			}
		})
	}
}
