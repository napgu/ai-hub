package server

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wsw/codex-gateway/internal/store"
)

func TestEmbeddedSubscriptionCovers(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /static/covers/{cover}", (&Server{}).subscriptionCover)
	const prefix = "/static/covers/"
	for level := 1; level <= store.MaxPlanCoverLevel; level++ {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest("GET", fmt.Sprintf("%s%d.webp", prefix, level), nil))
		image := response.Body.Bytes()
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/webp" ||
			!bytes.HasPrefix(image, []byte("RIFF")) || len(image) < 12 || string(image[8:12]) != "WEBP" {
			t.Errorf("level %d is missing a valid WebP response", level)
		}
	}
	for _, name := range []string{"0.webp", "7.webp", "app.js", "1.png", "%2e%2e%2fapp.js"} {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest("GET", prefix+name, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("GET %s returned %d", name, response.Code)
		}
	}
}
