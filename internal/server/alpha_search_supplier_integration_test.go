//go:build integration

package server

import (
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/egress"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

func runSupplierTLSTest(t *testing.T, test func(*testing.T)) {
	t.Helper()
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	// The production CONNECT transport uses system roots. Trust the httptest
	// certificate in one isolated process only, without disabling TLS checks.
	if os.Getenv("TEST_TLS_SUPPLIER_CHILD") == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), "TEST_TLS_SUPPLIER_CHILD=1", "GODEBUG="+os.Getenv("GODEBUG")+",x509usefallbackroots=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("supplier integration: %v\n%s", err, out)
		}
		return
	}

	test(t)
}

func TestAlphaSearchSupplierPostgresIntegration(t *testing.T) {
	runSupplierTLSTest(t, testAlphaSearchSupplier)
}

func testAlphaSearchSupplier(t *testing.T) {
	const account, key = "8877665544332211", "sk-test-supplier"
	f := newAlphaSearchHTTPFixture(t)
	s := f.s
	cipher, err := security.EncryptSupplierKey(s.config.APIKeyEncryptionKey, account, key)
	if err != nil {
		t.Fatal(err)
	}
	err = s.store.WithUpstreamProvider("codex").CreateModelSupplier(t.Context(), store.ModelSupplier{
		ID: account, Provider: "codex", BaseURL: "https://supplier.example.com/custom/v1",
		Models: []string{searchTestModel, searchTestDeniedModel}, Ciphertext: cipher,
	}, "", store.EgressActor{UserID: f.owner.ID})
	if err != nil {
		t.Fatal(err)
	}

	// No OAuth accounts exist and CPA discovery is offline. A supplier must
	// not require a CPA capability, allocation callback or completion token.
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != pluginPath("upstream-accounts") {
			t.Errorf("unexpected CPA request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer cpa.Close()
	base, _ := url.Parse(cpa.URL)
	s.upstream = withManagement(gatewayproxy.New(base, "internal"))

	var calls atomic.Int32
	testSupplierEgress(t, s, account, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Host != "supplier.example.com" || r.RequestURI != "/custom/v1/alpha/search" {
			t.Errorf("unexpected supplier request: %s %s %s", r.Method, r.Host, r.RequestURI)
		}
		if len(r.Header.Values("Authorization")) != 1 || r.Header.Get("Authorization") != "Bearer "+key ||
			r.Header.Get("Accept") != "application/json" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("missing supplier authorization or JSON headers")
		}
		for name := range r.Header {
			if strings.HasPrefix(name, "X-") || name == "Proxy-Authorization" || name == "Cookie" ||
				name == "Session_id" || name == "Session-Id" || name == "Openai-Beta" {
				t.Errorf("supplier received private header %q", name)
			}
		}
		if s.supplierRuntime.active(account) != 1 {
			t.Error("supplier slot was not reserved")
		}
		w.Header().Set("Request-Id", "supplier-request")
		writeSearchTestResponse(t, w, r, &calls)
	}))
	f.checkSearchAccounting(t, account)
	var attributed int
	scope := upstreamAffinityScope(s.config.KeyPepper, f.keyID)
	err = s.store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM usage_requests
		WHERE upstream_account_id=$1 AND upstream_request_id='supplier-request' AND conversation_hash=$2`,
		account, mixedConversationHash(scope, "private-session")).Scan(&attributed)
	if err != nil || attributed != 3 || calls.Load() != 3 || s.supplierRuntime.active(account) != 0 {
		t.Fatalf("supplier calls=%d attributed=%d active=%d: %v", calls.Load(), attributed, s.supplierRuntime.active(account), err)
	}
}

// Route only an authenticated CONNECT for this supplier to the local TLS peer.
func testSupplierEgress(t *testing.T, s *Server, account string, handler http.Handler) {
	t.Helper()
	const host, secret = "supplier.example.com", "supplier-control-key-is-at-least-32-bytes"
	remote := httptest.NewTLSServer(handler)
	t.Cleanup(remote.Close)
	roots := x509.NewCertPool()
	roots.AddCert(remote.Certificate())
	x509.SetFallbackRoots(roots)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != host+":443" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected supplier CONNECT")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		r.Header.Set("Authorization", r.Header.Get("Proxy-Authorization"))
		user, ticket, ok := r.BasicAuth()
		id, route, valid := egress.VerifySupplierTicket(secret, ticket, host, time.Now())
		if !ok || !valid || user != egress.SupplierProxyUser || id != account || route != "global" {
			t.Error("invalid supplier CONNECT ticket")
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		upstream, err := net.DialTimeout("tcp", remote.Listener.Addr().String(), time.Second)
		if err != nil {
			t.Error(err)
			return
		}
		defer upstream.Close()
		client, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			t.Error(err)
			return
		}
		go func() {
			_, _ = io.Copy(upstream, client)
			// Propagate a cancelled CONNECT tunnel while the TLS peer is
			// still waiting to send its response (e.g. a delayed WS 101).
			_ = upstream.(*net.TCPConn).CloseWrite()
		}()
		_, _ = io.Copy(client, upstream)
	}))
	t.Cleanup(proxy.Close)
	s.config.EgressControlURL, _ = url.Parse(proxy.URL)
	s.config.EgressControlKey = secret
}
