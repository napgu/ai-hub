package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func TestWebSocketTransportRefusal(t *testing.T) {
	for _, tc := range []struct {
		name              string
		status            int
		body              string
		dial, unsupported bool
	}{
		{"pool declined", 200, `{"protocol":"responses_websocket_v1","ready":false}`, false, true},
		{"missing readiness", 200, `{"protocol":"responses_websocket_v1"}`, false, false},
		{"other protocol", 200, `{"protocol":"unknown","ready":false}`, false, false},
		{"probe failed", 503, `{"error":"unavailable"}`, false, false},
		{"upgrade declined", 426, "", true, true},
		{"bad gateway", 502, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer sidecar.Close()
			base, _ := url.Parse(sidecar.URL)
			client := withManagement(New(base, "sidecar"))
			client.UseAllocationLedger(NewAllocationLedger())
			var err error
			if tc.dial {
				_, err = client.DialResponsesWebSocket(t.Context(), nil, ledgerUser, strings.Repeat("A", 43))
			} else {
				err = client.CheckWebSocket(t.Context())
			}
			if err == nil || errors.Is(err, ErrWebSocketUnsupported) != tc.unsupported {
				t.Fatalf("unexpected WS refusal classification: %v", err)
			}
		})
	}
}

func TestWebSocketClaimScopesAndReplays(t *testing.T) {
	ledger := NewAllocationLedger()
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+testManagementKey {
			t.Error("incorrect capability probe")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case pluginPath("upstream-accounts/websocket"):
			_, _ = io.WriteString(w, `{"protocol":"responses_websocket_v1","ready":true}`)
		case pluginPath("upstream-accounts/capabilities"):
			_, _ = io.WriteString(w, `{"protocol":"`+AccountAccessProtocolV1+`","group_upstream_account_scope":"`+GroupUpstreamAccountScopeV1+`"}`)
		default:
			t.Error("unrecognized request")
			http.NotFound(w, r)
		}
	}))
	defer sidecar.Close()
	base, _ := url.Parse(sidecar.URL)
	client := withManagement(New(base, "sidecar"))
	client.UseAllocationLedger(ledger)
	socket := &ResponseSocket{client: client, id: strings.Repeat("K", 43), user: ledgerUser, affinity: strings.Repeat("A", 43), used: make(map[string]bool)}
	opts := ForwardOptions{UserID: ledgerUser, AffinityScope: socket.affinity, Groups: []AllocationGroup{{GroupID: uuid.NewString(), AccountIDs: []string{ledgerAccount, ledgerOther}}}}
	gen := true
	claim := WebSocketClaim{ConnectionID: socket.id, RequestID: uuid.NewString(), UserID: ledgerUser, Affinity: socket.affinity, Model: "gpt-test", Generate: &gen}
	deny := func(c WebSocketClaim) {
		t.Helper()
		if _, ok := ledger.ClaimWebSocket(c); ok {
			t.Fatal("accepted invalid claim")
		}
	}
	begin := func() *SocketDispatch {
		t.Helper()
		d, err := socket.Begin(context.Background(), opts, claim.Model, true, ledgerAccount)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	deny(claim)
	d := begin()
	if _, err := socket.Begin(t.Context(), opts, claim.Model, true, ""); err == nil {
		t.Fatal("overlapping executions")
	}
	off := false
	for _, change := range []func(*WebSocketClaim){
		func(c *WebSocketClaim) { c.UserID = uuid.NewString() },
		func(c *WebSocketClaim) { c.Affinity = "other" },
		func(c *WebSocketClaim) { c.ConnectionID = "other" },
		func(c *WebSocketClaim) { c.Generate = nil },
		func(c *WebSocketClaim) { c.Generate = &off },
		func(c *WebSocketClaim) { c.Model = "other" },
		func(c *WebSocketClaim) { c.RequestID = "" }} {
		bad := claim
		change(&bad)
		deny(bad)
	}
	grant, ok := ledger.ClaimWebSocket(claim)
	if !ok || grant.Token == "" || !strings.Contains(grant.Groups, ledgerAccount) {
		t.Fatal("missing scoped grant")
	}
	retry, ok := ledger.ClaimWebSocket(claim)
	if !ok || retry != grant {
		t.Fatal("non-idempotent grant")
	}
	conflict := claim
	conflict.RequestID = uuid.NewString()
	deny(conflict)
	if d.Attribute(&Result{}) {
		t.Fatal("unattributed frame accepted")
	}
	report := AllocationReport{Token: grant.Token, UserID: ledgerUser, AccountID: ledgerOther}
	if err := ledger.Record("codex", report); !errors.Is(err, ErrAccountOutsideScope) {
		t.Fatal("switched incremental account")
	}
	report.AccountID = ledgerAccount
	if err := ledger.Record("codex", report); err != nil {
		t.Fatal(err)
	}
	var result Result
	if !d.Attribute(&result) || d.Finish(&result, nil) != nil || result.UpstreamAccountID != ledgerAccount {
		t.Fatal("missing attribution")
	}
	deny(claim)
	if err := ledger.Record("codex", report); !errors.Is(err, ErrUnknownDispatch) {
		t.Fatal("late report accepted")
	}
	d = begin()
	deny(claim)
	var wg sync.WaitGroup
	winners := make(chan string, 16)
	for range 16 {
		wg.Go(func() {
			req := claim
			req.RequestID = uuid.NewString()
			if g, ok := ledger.ClaimWebSocket(req); ok {
				winners <- g.Token
			}
		})
	}
	wg.Wait()
	close(winners)
	if len(winners) != 1 || <-winners == grant.Token {
		t.Fatal("concurrent callbacks granted more than one execution or reused the previous token")
	}
	d.Finish(&result, nil)
	if len(ledger.entries) != 0 || len(ledger.sockets) != 0 {
		t.Fatal("leaked dispatch")
	}
}
