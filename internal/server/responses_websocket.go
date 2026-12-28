package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wsw/codex-gateway/internal/cpaprotocol"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

const (
	wsClientLimit  = 8 << 20
	wsSidecarLimit = 16 << 20
	wsWriteTimeout = 10 * time.Second
	wsTurnTimeout  = 30 * time.Minute
)

func (s *Server) claimWebSocket(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Values("Authorization")
	if s.config.SidecarToken == "" || len(auth) != 1 || !hmac.Equal([]byte(auth[0]), []byte("Bearer "+s.config.SidecarToken)) {
		httpx.WriteError(w, r, 401, "authentication_error", "invalid_sidecar_token", "内部服务认证失败")
		return
	}
	var c gatewayproxy.WebSocketClaim
	if !strictJSONRequest(r) || decodeExactJSONFields(r, 2048, map[string]any{
		"connection_id": &c.ConnectionID, "user_id": &c.UserID, "affinity": &c.Affinity, "model": &c.Model, "generate": &c.Generate, "request_id": &c.RequestID,
	}) != nil || c.Generate == nil {
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_ws_claim", "无效的调度请求")
		return
	}
	grant, ok := s.allocations.ClaimWebSocket(c)
	if !ok {
		httpx.WriteError(w, r, 409, "invalid_request_error", "unknown_ws_dispatch", "未找到已授权的请求")
		return
	}
	writeJSON(w, http.StatusOK, grant)
}

func (s *Server) responsesWebSocket(w http.ResponseWriter, r *http.Request) {
	key := apiKeyFrom(r.Context())
	cfg := s.runtimeConfig(r.Context())
	if !socketKeyAllowed(cfg, key.ID) || r.Method != http.MethodGet || !websocket.IsWebSocketUpgrade(r) {
		s.responsesWebSocketUnsupported(w, r)
		return
	}
	allowed := socketModelsForKey(cfg, key.ModelAllowlist)
	if len(allowed) == 0 {
		s.responsesWebSocketUnsupported(w, r)
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.Header.Values("Origin")) > 1 {
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_ws_handshake", "无效的 WebSocket 握手")
		return
	}
	if s.wsConnections.takeHTTPFallback(key.ID, r.Header, time.Now()) {
		s.responsesWebSocketUnsupported(w, r)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	unregister, ok := s.registerWebSocket(ctx, key.ID, cancel)
	if !ok {
		httpx.WriteError(w, r, 429, "rate_limit_error", "ws_connection_limit", "WebSocket 连接已达上限或正在停止服务")
		return
	}
	defer unregister()
	session := wsSession{ctx: ctx, cancel: cancel, headers: r.Header}
	defer func() {
		if session.peer != nil {
			_ = session.peer.Close()
		}
		if session.supplier != nil {
			s.unwatchSupplierSocket(session.supplier.watch)
		}
	}()
	// Mixed pools cannot select the executor until the first admitted frame.
	access, err := s.store.CatalogAccessForKey(ctx, key.UserID, key.ID)
	if errors.Is(err, store.ErrChannelRevoked) {
		writeChannelRevoked(w, r)
		return
	}
	if err != nil {
		internalError(s, w, r, "read WebSocket channel", err)
		return
	}
	hasSupplier := cfg.SuppliersEnabled && len(s.supplierCatalog(ctx, key.UserID, allowed, true, access)) > 0
	if !hasSupplier && s.upstream.CheckWebSocket(ctx) != nil {
		s.responsesWebSocketUnsupported(w, r)
		return
	}
	if !cfg.SuppliersEnabled {
		cpa, err := s.upstream.DialResponsesWebSocket(ctx, r.Header, key.UserID, upstreamAffinityScope(cfg.KeyPepper, key.ID))
		if errors.Is(err, gatewayproxy.ErrWebSocketUnsupported) {
			s.responsesWebSocketUnsupported(w, r)
			return
		}
		if err != nil {
			httpx.WriteError(w, r, 502, "upstream_error", "ws_upstream_unavailable", "上游 WebSocket 暂时不可用")
			return
		}
		session.cpa = cpa
		session.attach(cpa.Conn)
	}
	upgrader := websocket.Upgrader{HandshakeTimeout: wsWriteTimeout, CheckOrigin: func(req *http.Request) bool {
		origin := req.Header.Get("Origin")
		return origin == "" || origin == s.browserClientOrigin()
	}}
	client, err := upgrader.Upgrade(w, r, http.Header{httpx.RequestIDHeader: {httpx.RequestID(ctx)}})
	if err != nil {
		return
	}
	defer client.Close()
	// Force blocked reads and writes to unblock during shutdown, leaving the
	// remaining grace period for the detached terminal usage transaction.
	context.AfterFunc(ctx, func() { _ = client.Close() })
	session.client = client
	// After HTTP hijacking the request context cannot reliably detect EOF.
	// Cancel pending admission and upstream handshakes on client disconnect.
	session.in = readSocket(ctx, client, min(cfg.BodyLimit, wsClientLimit), cancel)
	go pingSockets(ctx, cancel, client)
	s.serveSocket(ctx, r, &session)
}

type wsSession struct {
	ctx            context.Context
	cancel         context.CancelFunc
	headers        http.Header
	client, peer   *websocket.Conn
	cpa            *gatewayproxy.ResponseSocket
	supplier       *supplierSocket
	retired        <-chan struct{}
	in, out        <-chan socketRead
	history        wsHistory
	account, model string
	turns          int
}

// Use connection lifetime, not the first turn's context. No background
// goroutine needs to access mutable session state during shutdown.
func (session *wsSession) attach(peer *websocket.Conn) {
	session.peer = peer
	context.AfterFunc(session.ctx, func() { _ = peer.Close() })
	session.out = readSocket(session.ctx, peer, wsSidecarLimit, nil)
	go pingSockets(session.ctx, session.cancel, peer)
}

type socketRead struct {
	body []byte
	err  error
}

// Even before attribution, CPA can explicitly refuse WS. Only return
// gateway-owned errors. A generic 1012 close is just a service restart.
func (msg socketRead) cpaRefusal() *wsEventError {
	if msg.err != nil {
		var closed *websocket.CloseError
		if errors.As(msg.err, &closed) && closed.Code == websocket.CloseServiceRestart && closed.Text == "upstream requires HTTP replay" {
			return &wsEventError{wsUnsupported.status, wsUnsupported.code, "原生 WebSocket 无法续接，请先核对本轮执行状态，再改用 HTTPS/SSE 并提供完整上下文"}
		}
	} else if o, err := cpaprotocol.Object(msg.body); err == nil && wsTransportRefused(o) {
		return wsUnsupported
	}
	return nil
}

// One reader per peer and no unbounded queues. Only the handler writes data
// frames. Gorilla permits concurrent control frames and Close.
func readSocket(ctx context.Context, conn *websocket.Conn, limit int64, onDisconnect context.CancelFunc) <-chan socketRead {
	messages := make(chan socketRead)
	conn.SetReadLimit(limit)
	extend := func(string) error { return conn.SetReadDeadline(time.Now().Add(75 * time.Second)) }
	conn.SetPongHandler(extend)
	go func() {
		defer close(messages)
		if onDisconnect != nil {
			defer onDisconnect()
		}
		for {
			if extend("") != nil {
				return
			}
			kind, body, err := conn.ReadMessage()
			// Client disconnects must cancel admission immediately. For an
			// upstream close, preserve CPA's explicit HTTP replay signal.
			if err != nil && onDisconnect != nil {
				return
			}
			if err == nil && kind != websocket.TextMessage {
				closeSocket(conn, websocket.CloseUnsupportedData)
				return
			}
			select {
			case messages <- socketRead{body: body, err: err}:
				if err != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return messages
}

func pingSockets(ctx context.Context, cancel context.CancelFunc, peers ...*websocket.Conn) {
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, peer := range peers {
				if peer.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteTimeout)) != nil {
					cancel()
					return
				}
			}
		}
	}
}

func writeSocket(c *websocket.Conn, b []byte) error {
	if err := c.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	return c.WriteMessage(websocket.TextMessage, b)
}
func closeSocket(c *websocket.Conn, code int) {
	_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
}

func (s *Server) serveSocket(ctx context.Context, r *http.Request, session *wsSession) {
	// Capacity and idle timeout belong to the handshake. Each turn refreshes
	// access policy without changing the lifetime of an admitted connection.
	idleTimeout := s.runtimeConfig(ctx).ResponsesWebSocketIdleTimeout
	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()
	for {
		select {
		case <-session.retired:
			closeSocket(session.client, websocket.CloseGoingAway)
			return
		case <-s.webSocketDrainSignal():
			closeSocket(session.client, websocket.CloseGoingAway)
			return
		case <-ctx.Done():
			closeSocket(session.client, websocket.CloseGoingAway)
			return
		case <-idle.C:
			closeSocket(session.client, websocket.CloseNormalClosure)
			return
		case msg, ok := <-session.out:
			if ok && session.cpa != nil {
				if refusal := msg.cpaRefusal(); refusal != nil {
					s.wsConnections.requestHTTPFallback(apiKeyFrom(ctx).ID, r.Header, time.Now())
					_ = writeSocket(session.client, wsErrorEvent(refusal))
					closeSocket(session.client, websocket.ClosePolicyViolation)
					return
				}
			}
			// Unsolicited data or a lost upstream connection invalidates incremental state.
			closeSocket(session.client, websocket.CloseInternalServerErr)
			return
		case msg, ok := <-session.in:
			if !ok {
				return
			}
			if s.drainingWebSockets() {
				closeSocket(session.client, websocket.CloseGoingAway)
				return
			}
			if !s.runSocketTurn(ctx, r, session, msg.body) {
				return
			}
			idle.Reset(idleTimeout)
		}
	}
}

// socketAdmission receives only shared policy errors. It can never write an
// HTTP response after the upgrade, or serve as a streaming adapter.
type socketAdmission struct {
	header http.Header
	status int
	bytes.Buffer
}

func (w *socketAdmission) Header() http.Header    { return w.header }
func (w *socketAdmission) WriteHeader(status int) { w.status = status }

func (s *Server) runSocketTurn(ctx context.Context, r *http.Request, session *wsSession, raw []byte) bool {
	turn, err := session.history.prepare(raw)
	if err != nil {
		_ = writeSocket(session.client, wsErrorEvent(err))
		closeSocket(session.client, websocket.ClosePolicyViolation)
		return false
	}
	turnCtx, cancel := context.WithTimeout(httpx.NewRequestID(ctx), wsTurnTimeout)
	defer cancel()
	started := time.Now()
	exchange := &wsExchange{wsSession: session, turn: turn}
	w := &socketAdmission{header: make(http.Header)}
	req := r.WithContext(turnCtx)
	req.Body = io.NopCloser(bytes.NewReader(turn.body))
	req.ContentLength = int64(len(turn.body))
	// Re-read the caller, key status and gateway settings on every execution.
	s.requireAPIKey(http.HandlerFunc(func(w http.ResponseWriter, verified *http.Request) {
		initial, current := apiKeyFrom(ctx), apiKeyFrom(verified.Context())
		if initial.ID != current.ID || initial.UserID != current.UserID {
			httpx.WriteError(w, verified, 403, "permission_error", "ws_identity_changed", "连接身份已变更")
			return
		}
		if !socketKeyAllowed(s.runtimeConfig(verified.Context()), current.ID) {
			s.responsesWebSocketUnsupported(w, verified)
			return
		}
		s.processCodex(w, verified, preparedAPIRequest{upstreamPath: "/v1/responses", endpoint: "responses", socket: exchange})
	})).ServeHTTP(w, req)

	code := "completed"
	if w.status != 0 {
		var b httpx.ErrorBody
		if json.Unmarshal(w.Bytes(), &b) != nil || b.Error.Code == "" {
			return false
		}
		code = b.Error.Code
		payload, _ := json.Marshal(map[string]any{"type": "error", "status": w.status, "error": b.Error})
		_ = writeSocket(session.client, payload)
	} else if exchange.failure != nil {
		code = exchange.failure.Code
		if code == wsUnsupported.code {
			// Publish before the error frame: the client can immediately redial.
			s.wsConnections.requestHTTPFallback(apiKeyFrom(ctx).ID, r.Header, time.Now())
		}
		_ = writeSocket(session.client, wsErrorEvent(&wsEventError{status: exchange.failure.Status, code: code, message: exchange.failure.Message}))
	} else if len(exchange.terminal) == 0 {
		code = "ws_missing_terminal"
	} else {
		session.history.commit(exchange.turn)
		if writeSocket(session.client, exchange.terminal) != nil {
			code = "client_disconnected"
		}
	}
	s.logger.Info("responses websocket turn", "connection_request_id", httpx.RequestID(ctx), "request_id", httpx.RequestID(turnCtx),
		"result", code, "generate", turn.generate, "duration_ms", time.Since(started).Milliseconds(), "settlement_failed", exchange.settlementFailed)
	if code == "completed" && !exchange.settlementFailed && session.turns >= gatewayproxy.MaxSocketTurns {
		closeSocket(session.client, websocket.CloseNormalClosure)
		return false
	}
	if code != "completed" || exchange.settlementFailed {
		closeCode := websocket.CloseInternalServerErr
		if (w.status >= 400 && w.status < 500) || code == wsUnsupported.code {
			closeCode = websocket.ClosePolicyViolation
		}
		closeSocket(session.client, closeCode)
		return false
	}
	return true
}

type wsExchange struct {
	*wsSession
	turn             wsTurn
	terminal         []byte
	failure          *gatewayproxy.Failure
	settlementFailed bool
}

func (s *Server) allowSocketModel(w http.ResponseWriter, r *http.Request, p preparedAPIRequest) bool {
	if !socketModelAllowed(s.runtimeConfig(r.Context()), p.model) {
		httpx.WriteError(w, r, 400, "invalid_request_error", "ws_model_unsupported", "此模型不支持原生 WebSocket，请使用 HTTPS/SSE")
		return false
	}
	if p.socket.model != "" && p.socket.model != p.model || p.socket.turn.previousID != "" && p.socket.account == "" {
		httpx.WriteError(w, r, 400, "invalid_request_error", "previous_response_not_found", "原会话已不可用，请重新发送完整上下文")
		return false
	}
	return true
}

func wsFailure(status int, code, message string) *gatewayproxy.Failure {
	return &gatewayproxy.Failure{Status: status, Type: "upstream_error", Code: code, Message: message}
}

func (e *wsEventError) failure() *gatewayproxy.Failure {
	return wsFailure(e.status, e.code, e.message)
}

// forward is the only execution path after WS admission. Neither the client
// event nor upstream data enters the HTTP supplier/router code.
func (x *wsExchange) forward(ctx context.Context, s *Server, p *preparedAPIRequest, options gatewayproxy.ForwardOptions) (result gatewayproxy.Result, failure *gatewayproxy.Failure) {
	defer func() { x.failure = failure }()
	body, err := io.ReadAll(io.LimitReader(p.body, wsClientLimit+1))
	if err != nil || len(body) > wsClientLimit {
		return result, wsFailure(413, "request_too_large", "请求过大或读取失败")
	}
	if s.config.SuppliersEnabled || p.oauthRouting || p.pinFundingAccount {
		return x.routeSocket(ctx, s, p, options, body)
	}
	return x.forwardCPA(ctx, s, p, options, body)
}

func (x *wsExchange) forwardCPA(ctx context.Context, s *Server, p *preparedAPIRequest, options gatewayproxy.ForwardOptions, body []byte) (result gatewayproxy.Result, failure *gatewayproxy.Failure) {
	cpa := x.cpa
	if cpa == nil {
		var err error
		cpa, err = s.upstream.DialResponsesWebSocket(ctx, x.headers, options.UserID, options.AffinityScope)
		if errors.Is(err, gatewayproxy.ErrWebSocketUnsupported) {
			return result, wsUnsupported.failure()
		}
		if err != nil {
			return result, wsFailure(502, "ws_upstream_unavailable", "上游 WebSocket 暂时不可用")
		}
	}
	d, err := cpa.Begin(ctx, options, p.model, x.turn.generate, x.account)
	if err != nil {
		if x.cpa == nil {
			_ = cpa.Conn.Close()
		}
		if errors.Is(err, gatewayproxy.ErrWebSocketUnsupported) {
			return result, wsUnsupported.failure()
		}
		return result, wsFailure(503, "ws_dispatch_unavailable", "无法为本轮分配原生 WebSocket 账号")
	}
	if x.cpa == nil {
		x.cpa = cpa
		x.attach(cpa.Conn)
	}
	defer func() { failure = d.Finish(&result, failure) }()
	return x.relay(ctx, p, options, body, d, result)
}

// No caller may retry after entering relay, even if the first write fails.
// CPA must authenticate the attempt via its ledger. A supplier has already
// been acquired and attributed locally before the write.
func (x *wsExchange) relay(ctx context.Context, p *preparedAPIRequest, options gatewayproxy.ForwardOptions, body []byte, d *gatewayproxy.SocketDispatch, result gatewayproxy.Result) (gatewayproxy.Result, *gatewayproxy.Failure) {
	x.turns++
	x.turn.supplier = x.supplier != nil
	if ctx.Err() != nil {
		return result, wsCancellation(ctx)
	}
	if writeSocket(x.peer, body) != nil {
		return result, wsFailure(502, "ws_upstream_disconnected", "上游连接已断开")
	}
	result.StatusCode = http.StatusOK
	for {
		select {
		case <-ctx.Done():
			_ = x.peer.Close()
			return result, wsCancellation(ctx)
		case msg, ok := <-x.in:
			if !ok {
				_ = x.peer.Close()
				return result, wsFailure(499, "client_disconnected", "客户端已断开")
			}
			// Never forward another create on the current grant. Only an interrupt
			// aimed at this execution may bypass generation admission.
			control := x.interrupt(msg.body)
			if control == nil {
				if writeSocket(x.client, wsErrorEvent(&wsEventError{status: 409, code: "response_in_progress", message: "当前连接仍有请求正在生成"})) != nil {
					return result, wsFailure(499, "client_disconnected", "客户端已断开")
				}
				continue
			}
			// The public Responses API has no portable interrupt event.
			// Close instead of sending a CPA-specific control to a supplier.
			if x.supplier != nil {
				_ = x.peer.Close()
				return result, wsFailure(499, "response_cancelled", "上游响应已取消")
			}
			if writeSocket(x.peer, control) != nil {
				return result, wsFailure(502, "ws_upstream_disconnected", "上游连接已断开")
			}
		case msg, ok := <-x.out:
			// A refusal is the sole event accepted before attribution. An
			// ordinary response, including one CPA got over HTTPS, goes
			// through the same WS validation and billing as every other turn.
			unattributed := ok && msg.err == nil && result.FirstByteAt.IsZero() && d != nil && !d.Attribute(&result)
			if ok && d != nil && (msg.err != nil || unattributed) {
				if refusal := msg.cpaRefusal(); refusal != nil {
					return result, refusal.failure()
				}
			}
			if !ok || msg.err != nil {
				return result, wsFailure(502, "ws_upstream_disconnected", "上游响应未完整结束")
			}
			raw := msg.body
			if result.FirstByteAt.IsZero() {
				if unattributed || result.UpstreamAccountID == "" {
					return result, wsFailure(502, "ws_attribution_missing", "上游未确认本次调度")
				}
				result.FirstByteAt = time.Now().UTC()
				if d != nil {
					options.OnUpstreamAccount(result.UpstreamAccountID)
				}
				if result.ConversationHash != "" {
					options.OnConversation(result.ConversationHash)
				}
			}
			send, done, observeErr := x.turn.observe(raw, &result)
			if observeErr != nil {
				var event *wsEventError
				if errors.As(observeErr, &event) {
					if x.supplier != nil && event.status == http.StatusTooManyRequests {
						return result, wsFailure(429, "supplier_rate_limited", event.message)
					}
					return result, event.failure()
				}
				return result, wsFailure(502, "invalid_ws_response", "上游响应无效")
			}
			result.BytesOut += int64(len(send))
			if done {
				if len(send) == 0 {
					return result, wsFailure(502, "ws_missing_terminal", "上游响应未完整结束")
				}
				x.account = result.UpstreamAccountID
				x.model = p.model
				x.terminal = send
				return result, nil
			}
			if len(send) > 0 && writeSocket(x.client, send) != nil {
				return result, wsFailure(499, "client_disconnected", "客户端已断开")
			}
		}
	}
}

func wsCancellation(ctx context.Context) *gatewayproxy.Failure {
	if errors.Is(ctx.Err(), context.Canceled) {
		return wsFailure(499, "client_disconnected", "客户端已断开")
	}
	return wsFailure(504, "ws_turn_timeout", "请求已中止或超时")
}

func (x *wsExchange) interrupt(raw []byte) []byte {
	if len(raw) > 4096 {
		return nil
	}
	o, err := cpaprotocol.Object(raw)
	if err != nil || wsString(o["type"]) != "response.interrupt" {
		return nil
	}
	// Rebuild the control frame with exact field names. In particular a
	// second, differently cased type cannot smuggle a create past admission.
	safe := map[string]string{"type": "response.interrupt"}
	for key, v := range o {
		switch key {
		case "type":
		case "response_id":
			if x.turn.responseID == "" || wsString(v) != x.turn.responseID {
				return nil
			}
			safe[key] = x.turn.responseID
		case "mode":
			if wsString(v) != "discard_partial_items" {
				return nil
			}
			safe[key] = "discard_partial_items"
		default:
			return nil
		}
	}
	data, _ := json.Marshal(safe)
	return data
}
