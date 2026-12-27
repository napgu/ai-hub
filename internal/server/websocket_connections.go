package server

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"
)

// Connections are counted separately from the per-generation quota leases.
// Their registrations live through the final usage write, including on cancel.
type websocketConnections struct {
	mu        sync.Mutex
	active    map[*websocketRegistration]struct{}
	suppliers map[*supplierSocketWatch]struct{}
	perKey    map[string]int
	drain     chan struct{}
	drained   chan struct{} // non-nil once shutdown starts
}

type websocketRegistration struct {
	cancel context.CancelFunc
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
