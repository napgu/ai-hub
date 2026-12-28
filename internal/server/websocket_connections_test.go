package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
)

func TestWebSocketHTTPFallbackScope(t *testing.T) {
	var ws websocketConnections
	now := time.Now()
	h := http.Header{"Session-Id": {"a"}, "X-Codex-Parent-Thread-Id": {"root"}}
	ws.requestHTTPFallback("key", h, now)
	if ws.takeHTTPFallback("other-key", h, now) ||
		ws.takeHTTPFallback("key", http.Header{"Session-Id": {"b"}, "X-Codex-Parent-Thread-Id": {"root"}}, now) {
		t.Fatal("one session forced another to use HTTP")
	}
	if !ws.takeHTTPFallback("key", http.Header{"Session_id": {"a"}}, now) || ws.takeHTTPFallback("key", h, now) {
		t.Fatal("a single refusal must affect exactly one reconnect")
	}
	for _, invalid := range []http.Header{
		nil, {"X-Codex-Parent-Thread-Id": {"root"}}, {"Session-Id": {" "}},
		{"Session-Id": {"a", "b"}}, {"Session-Id": {strings.Repeat("a", 513)}},
	} {
		ws.requestHTTPFallback("key", invalid, now)
	}
	if len(ws.httpFallback) != 0 {
		t.Fatal("saved a fallback without an unambiguous session")
	}
	thread := http.Header{"Thread-Id": {"thread"}}
	ws.requestHTTPFallback("key", thread, now)
	if !ws.takeHTTPFallback("key", thread, now.Add(time.Second)) {
		t.Fatal("missing thread fallback")
	}
	ws.requestHTTPFallback("key", thread, now)
	if ws.takeHTTPFallback("key", thread, now.Add(wsFallbackTTL)) {
		t.Fatal("stale hint affected a new connection")
	}
}

func TestWebSocketHTTPFallbackBounded(t *testing.T) {
	var ws websocketConnections
	now := time.Now()
	for i := 0; i <= wsFallbackLimit; i++ {
		ws.requestHTTPFallback("key", http.Header{"Session-Id": {fmt.Sprint(i)}}, now)
	}
	if len(ws.httpFallback) != wsFallbackLimit {
		t.Fatal("fallback table exceeded its limit")
	}
	h := http.Header{"Session-Id": {"new"}}
	now = now.Add(wsFallbackTTL)
	ws.requestHTTPFallback("key", h, now)
	if len(ws.httpFallback) != 1 || !ws.takeHTTPFallback("key", h, now) {
		t.Fatal("expired hints blocked a new fallback")
	}
}

func TestWebSocketConnectionLimits(t *testing.T) {
	s := &Server{config: config.Config{ResponsesWebSocketMaxConnections: 2, ResponsesWebSocketMaxPerKey: 1}}
	noop := func() {}
	first, ok := s.registerWebSocket(t.Context(), "a", noop)
	if !ok {
		t.Fatal("first connection refused")
	}
	if _, ok := s.registerWebSocket(t.Context(), "a", noop); ok {
		t.Fatal("per-key limit exceeded")
	}
	second, ok := s.registerWebSocket(t.Context(), "b", noop)
	if !ok {
		t.Fatal("another key should have a free slot")
	}
	if _, ok := s.registerWebSocket(t.Context(), "c", noop); ok {
		t.Fatal("global limit exceeded")
	}
	first()
	third, ok := s.registerWebSocket(t.Context(), "a", noop)
	if !ok {
		t.Fatal("released slot unavailable")
	}
	first()
	if _, ok := s.registerWebSocket(t.Context(), "a", noop); ok {
		t.Fatal("double unregister released a new connection")
	}
	second()
	third()
	if len(s.wsConnections.active) != 0 || len(s.wsConnections.perKey) != 0 {
		t.Fatal("closed connections still tracked")
	}
}

func TestWebSocketDrainWaitsForCleanup(t *testing.T) {
	s := &Server{config: config.Config{ResponsesWebSocketMaxConnections: 2, ResponsesWebSocketMaxPerKey: 1}}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	conn, cancel := context.WithCancel(t.Context())
	defer cancel()
	unregister, ok := s.registerWebSocket(conn, "a", cancel)
	if !ok || s.drainingWebSockets() {
		t.Fatal("unexpected initial state")
	}
	signal := s.webSocketDrainSignal()
	result := make(chan error, 1)
	go func() { result <- s.ShutdownWebSockets(ctx, time.Minute) }()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatal("drain signal missing")
	}
	if !s.drainingWebSockets() || conn.Err() != nil {
		t.Fatal("drain did not preserve the in-flight turn")
	}
	if _, ok := s.registerWebSocket(t.Context(), "b", cancel); ok {
		t.Fatal("accepted new connection during drain")
	}
	select {
	case <-result:
		t.Fatal("shutdown completed before cleanup")
	default:
	}
	unregister()
	if err := <-result; err != nil || conn.Err() != nil {
		t.Fatalf("graceful drain: err=%v connection=%v", err, conn.Err())
	}
	if err := s.ShutdownWebSockets(ctx, 0); err != nil {
		t.Fatal(err)
	}
}

func TestWebSocketDrainForcesCancellation(t *testing.T) {
	s := &Server{config: config.Config{ResponsesWebSocketMaxConnections: 8, ResponsesWebSocketMaxPerKey: 8}}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	var wg sync.WaitGroup
	for range 8 {
		conn, cancel := context.WithCancel(ctx)
		unregister, ok := s.registerWebSocket(conn, "a", cancel)
		if !ok {
			cancel()
			t.Fatal("registration refused")
		}
		wg.Go(func() {
			defer cancel()
			<-conn.Done()
			unregister()
		})
	}
	if err := s.ShutdownWebSockets(ctx, 0); err != nil || ctx.Err() != nil {
		t.Fatalf("forced cancellation did not complete: %v", err)
	}
	wg.Wait()

	s = &Server{config: config.Config{ResponsesWebSocketMaxConnections: 1, ResponsesWebSocketMaxPerKey: 1}}
	unregister, ok := s.registerWebSocket(t.Context(), "b", func() {})
	if !ok {
		t.Fatal("registration refused")
	}
	stop()
	if err := s.ShutdownWebSockets(ctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("stuck connection ignored deadline: %v", err)
	}
	unregister()
}

type websocketHijackWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w *websocketHijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

func TestWebSocketAccessLogAndPanic(t *testing.T) {
	for _, name := range []string{"success", "panic after hijack", "panic before hijack"} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			s := &Server{logger: slog.New(slog.NewTextHandler(&log, nil))}
			local, remote := net.Pipe()
			defer local.Close()
			defer remote.Close()
			w := &websocketHijackWriter{httptest.NewRecorder(), local}
			handler := s.accessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if name == "panic before hijack" {
					panic("sensitive")
				}
				if _, _, err := http.NewResponseController(w).Hijack(); err != nil {
					t.Fatal(err)
				}
				if name == "panic after hijack" {
					panic("sensitive")
				}
			}))
			httpx.Recover(s.logger, handler).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
			if strings.Contains(log.String(), "sensitive") {
				t.Fatal("panic details leaked")
			}
			if name == "panic before hijack" {
				if w.Code != http.StatusInternalServerError {
					t.Fatalf("HTTP recovery status = %d", w.Code)
				}
				return
			}
			if w.Body.Len() != 0 {
				t.Fatal("HTTP response written after hijack")
			}
			if name == "success" {
				if !strings.Contains(log.String(), "status=101") {
					t.Fatal("upgrade missing from access log")
				}
				return
			}
			_ = remote.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := remote.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
				t.Fatalf("hijacked connection still open: %v", err)
			}
		})
	}
}
