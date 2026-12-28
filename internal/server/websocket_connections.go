package server

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Connections are counted separately from the per-generation quota leases.
// Their registrations live through the final usage write, including on cancel.
type websocketConnections struct {
	mu           sync.Mutex
	active       map[*websocketRegistration]struct{}
	suppliers    map[*supplierSocketWatch]struct{}
	perKey       map[string]int
	httpFallback map[string]time.Time
	drain        chan struct{}
	drained      chan struct{} // non-nil once shutdown starts
}

type websocketRegistration struct {
	cancel context.CancelFunc
}

const (
	wsFallbackTTL   = 30 * time.Second
	wsFallbackLimit = 4096
)

// A 426 event on an upgraded connection can make Codex reconnect over WS.
// Only an HTTP 426 on its next handshake selects the HTTPS/SSE transport.
// Never remember a fallback for an entire key or a shared parent session.
func wsFallbackScope(keyID string, h http.Header) string {
	for _, name := range []string{"Session-Id", "Session_id", "Thread-Id", "Thread_id"} {
		values := h.Values(name)
		if len(values) == 0 {
			continue
		}
		id := strings.TrimSpace(values[0])
		if len(values) != 1 || len(id) > 512 {
			return ""
		}
		return mixedConversationHash(keyID, id)
	}
	return ""
}

func (ws *websocketConnections) requestHTTPFallback(keyID string, h http.Header, now time.Time) {
	scope := wsFallbackScope(keyID, h)
	if scope == "" {
		return
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.httpFallback == nil {
		ws.httpFallback = make(map[string]time.Time)
	}
	if len(ws.httpFallback) >= wsFallbackLimit {
		maps.DeleteFunc(ws.httpFallback, func(_ string, until time.Time) bool { return !now.Before(until) })
		if len(ws.httpFallback) >= wsFallbackLimit {
			return
		}
	}
	ws.httpFallback[scope] = now.Add(wsFallbackTTL)
}

// A client that switches directly to POST has already followed the hint.
// In either case it cannot affect a later independent WS connection.
func (ws *websocketConnections) takeHTTPFallback(keyID string, h http.Header, now time.Time) bool {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if len(ws.httpFallback) == 0 {
		return false
	}
	scope := wsFallbackScope(keyID, h)
	until, ok := ws.httpFallback[scope]
	delete(ws.httpFallback, scope)
	return ok && now.Before(until)
}

func (s *Server) registerWebSocket(ctx context.Context, keyID string, cancel context.CancelFunc) (unregister func(), ok bool) {
	cfg := s.runtimeConfig(ctx)
	ws := &s.wsConnections
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if keyID == "" || cancel == nil || ws.drained != nil ||
		len(ws.active) >= cfg.ResponsesWebSocketMaxConnections ||
		ws.perKey[keyID] >= cfg.ResponsesWebSocketMaxPerKey {
		return nil, false
	}
	if ws.active == nil {
		ws.active = make(map[*websocketRegistration]struct{})
		ws.perKey = make(map[string]int)
	}
	conn := &websocketRegistration{cancel: cancel}
	ws.active[conn] = struct{}{}
	ws.perKey[keyID]++
	return func() {
		ws.mu.Lock()
		defer ws.mu.Unlock()
		if _, registered := ws.active[conn]; !registered {
			return
		}
		delete(ws.active, conn)
		ws.perKey[keyID]--
		if ws.perKey[keyID] == 0 {
			delete(ws.perKey, keyID)
		}
		if ws.drained != nil && len(ws.active) == 0 {
			close(ws.drained)
		}
	}, true
}

func (ws *websocketConnections) drainSignalLocked() chan struct{} {
	if ws.drain == nil {
		ws.drain = make(chan struct{})
	}
	return ws.drain
}

func (s *Server) webSocketDrainSignal() <-chan struct{} {
	ws := &s.wsConnections
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return ws.drainSignalLocked()
}

func (s *Server) drainingWebSockets() bool {
	select {
	case <-s.webSocketDrainSignal():
		return true
	default:
		return false
	}
}

// ShutdownWebSockets stops new connections and turns. After grace expires,
// cancel remaining work and give the handlers the rest of ctx to settle.
// http.Server.Shutdown does not wait for hijacked connections.
func (s *Server) ShutdownWebSockets(ctx context.Context, grace time.Duration) error {
	ws := &s.wsConnections
	ws.mu.Lock()
	if ws.drained == nil {
		ws.drained = make(chan struct{})
		close(ws.drainSignalLocked())
		if len(ws.active) == 0 {
			close(ws.drained)
		}
	}
	done := ws.drained
	ws.mu.Unlock()

	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
	case <-ctx.Done():
	}
	// A cancellation may immediately unregister the connection.
	ws.mu.Lock()
	remaining := slices.Collect(maps.Keys(ws.active))
	ws.mu.Unlock()
	for _, conn := range remaining {
		conn.cancel()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A supplier credential can be replaced between turns, while its authenticated
// WSS connection is idle. Retire both standalone and combination connections
// on edits, allowing an already dispatched turn to settle before closing.
type supplierSocketWatch struct {
	member, combination string
	retired             chan struct{}
}

func (s *Server) watchSupplierSocket(member, combination string) *supplierSocketWatch {
	ws := &s.wsConnections
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.suppliers == nil {
		ws.suppliers = make(map[*supplierSocketWatch]struct{})
	}
	watch := &supplierSocketWatch{member, combination, make(chan struct{})}
	ws.suppliers[watch] = struct{}{}
	return watch
}

func (s *Server) unwatchSupplierSocket(watch *supplierSocketWatch) {
	ws := &s.wsConnections
	ws.mu.Lock()
	defer ws.mu.Unlock()
	delete(ws.suppliers, watch)
}

func (s *Server) invalidateSupplierSockets(id string) {
	if id == "" {
		return
	}
	ws := &s.wsConnections
	ws.mu.Lock()
	defer ws.mu.Unlock()
	for watch := range ws.suppliers {
		if watch.member == id || watch.combination == id {
			close(watch.retired)
			delete(ws.suppliers, watch)
		}
	}
}
