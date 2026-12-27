//go:build integration

package server

import (
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
)

// Run the embedded dashboard against real HTTP handlers and an isolated
// PostgreSQL schema. Only the synthetic Owner login is supplied by the fixture.
func TestGatewayRuntimeBrowser(t *testing.T) {
	if os.Getenv("RUN_GATEWAY_RUNTIME_BROWSER") != "1" {
		t.Skip("set RUN_GATEWAY_RUNTIME_BROWSER=1 with Playwright installed")
	}
	f := newAlphaSearchHTTPFixture(t)
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	origin := "https://" + srv.Listener.Addr().String()
	cfg := f.s.config
	cfg.PublicURL, _ = url.Parse(origin)
	cfg.RPID, cfg.RPOrigins = cfg.PublicURL.Hostname(), []string{origin}
	cfg.Limits.KeyConcurrent, cfg.Limits.UserConcurrent, cfg.Limits.GlobalConcurrent = 16, 16, 32
	cfg.ResponsesWebSocketMaxConnections, cfg.ResponsesWebSocketMaxPerKey = 64, 4
	cfg.ResponsesWebSocketIdleTimeout = 5 * time.Minute
	cfg.AntigravityModelRoutes = make(map[string]string)
	for _, model := range config.AntigravityModels() {
		cfg.AntigravityModelRoutes[model] = model
	}
	s, err := New(cfg, f.s.store, f.s.logger)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = s.Handler()
	srv.StartTLS()
	cmd := exec.CommandContext(t.Context(), "node", "testdata/gateway_runtime_browser.cjs", origin)
	cmd.Stdin = strings.NewReader(f.cookie)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gateway settings browser: %v\n%s", err, out)
	}
}
