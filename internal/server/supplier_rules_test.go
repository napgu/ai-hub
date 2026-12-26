package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wsw/codex-gateway/internal/config"
)

func TestSupplierRulesRouteAuthorization(t *testing.T) {
	s := &Server{config: config.Config{RPOrigins: []string{"https://gateway.example"}}, mux: http.NewServeMux()}
	s.routes()
	for _, base := range []string{"/admin/cpa/api/codex/suppliers", "/admin/me/providers/codex/suppliers"} {
		for _, test := range []struct {
			method, suffix string
		}{
			{"GET", "/rules"},
			{"PUT", "/0123456789abcdef/rule"},
			{"PUT", "/0123456789abcdef/websocket"},
			{"POST", "/simulate"},
		} {
			path := base + test.suffix
			for _, origin := range []string{"https://gateway.example", "https://attacker.example"} {
				r := httptest.NewRequest(test.method, path, nil)
				r.Header.Set("Origin", origin)
				w := httptest.NewRecorder()
				s.mux.ServeHTTP(w, r)
				want := http.StatusUnauthorized
				if test.method != "GET" && origin != "https://gateway.example" {
					want = http.StatusForbidden
				}
				if w.Code != want {
					t.Errorf("%s %s origin %s: status=%d want=%d", test.method, path, origin, w.Code, want)
				}
			}
		}
	}
}
