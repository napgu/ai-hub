package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestGeminiSupplierDiscoveryByFormat(t *testing.T) {
	const provider = store.UpstreamProviderAntigravity
	const carbon, high, neon = "gemini-4-carbon", "gemini-4-carbon-high", "gemini-4-neon-xhigh"
	for _, suffix := range []string{"", "/v1", "/v1beta/"} {
		base, ok := supplierBase("https://vendor.example/api"+suffix, provider)
		if !ok {
			t.Fatal("valid base rejected")
		}
		var paths []string
		client := &http.Client{Transport: quotaRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.RequestURI())
			var payload string
			switch r.URL.RequestURI() {
			case "/api/v1beta/models", "/api/v1beta/models?pageToken=next":
				if r.Header.Get("Authorization") != "" || r.Header.Get("X-Goog-Api-Key") != "test-key" {
					t.Fatal("wrong native credential")
				}
				payload = `{"models":[{"name":"models/gemini-4-carbon"},{"name":"models/gemini-4-neon"}],"nextPageToken":"next"}`
				if r.URL.RawQuery != "" {
					payload = `{"models":[{"name":"models/gemini-4-neon-xhigh"},{"name":"models/gemini-4-carbon-high","supportedGenerationMethods":["embedContent"]}]}`
				}
			case "/api/v1/models":
				if r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("X-Goog-Api-Key") != "" {
					t.Fatal("wrong compatible credential")
				}
				payload = `{"data":[{"id":"gemini-4-neon"},{"id":"gemini-4-carbon-high"},{"id":"gemini-4-hydrogen"},{"id":"gemini-4-neon-unknown"}]}`
			default:
				t.Fatalf("unexpected path %s", r.URL.RequestURI())
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
		})}
		v := store.ModelSupplier{Provider: provider, Rule: feature.Rule{GeminiFormats: []string{feature.GeminiNative, feature.GeminiResponses}}}
		allowed := []string{carbon, high, neon}
		manual, err := discoverSupplierCatalog(t.Context(), client, base, &v, false, "test-key", allowed)
		want := store.GeminiModels{feature.GeminiNative: {carbon: carbon, neon: neon}, feature.GeminiResponses: {high: high, neon: "gemini-4-neon"}}
		if err != nil || manual || !slices.Equal(v.Models, allowed) || !reflect.DeepEqual(v.GeminiModels, want) || !v.GeminiModels.ValidFor(provider, v.Models) || len(paths) != 3 {
			t.Fatalf("%s got %v %v manual=%v requests=%v error=%v", suffix, v.Models, v.GeminiModels, manual, paths, err)
		}
		// No native discovery for a compatible-only key.
		paths = nil
		v.Rule.GeminiFormats = []string{feature.GeminiResponses}
		manual, err = discoverSupplierCatalog(t.Context(), client, base, &v, false, "test-key", []string{carbon})
		if err != nil || !manual || len(v.Models) != 0 || !slices.Equal(paths, []string{"/api/v1/models"}) {
			t.Fatal("Carbon High incorrectly supplied Carbon")
		}
	}
}

func TestGeminiSupplierDiscoveryNeverMasksVerificationFailure(t *testing.T) {
	const provider = store.UpstreamProviderAntigravity
	base, _ := supplierBase("https://vendor.example", provider)
	v := store.ModelSupplier{Provider: provider, Rule: feature.Rule{GeminiFormats: []string{feature.GeminiNative, feature.GeminiResponses}}}
	client := &http.Client{Transport: quotaRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		code := http.StatusNotFound
		if r.URL.Path == "/v1/models" {
			code = http.StatusUnauthorized
		}
		return &http.Response{StatusCode: code, Body: http.NoBody}, nil
	})}
	manual, err := discoverSupplierCatalog(t.Context(), client, base, &v, false, "test-key", []string{"gemini-4-carbon"})
	if err == nil || manual {
		t.Fatal("credential failure permitted manual setup")
	}
}

func TestGeminiSupplierRewritesOnlyAttemptModel(t *testing.T) {
	const id = "gemini-3.1-pro-low"
	const body = `{"input":"gemini-3.1-pro-low","model":"gemini-3.1-pro-low","metadata":{"model":"gemini-3.1-pro-low"},"reasoning":{"effort":"low"}}`
	p := preparedAPIRequest{model: id, upstreamPath: "/v1/responses"}
	for _, actual := range []string{"gemini-3.1-pro-preview", "gemini-3.1-pro", id} {
		req := httptest.NewRequest(http.MethodPost, p.upstreamPath, strings.NewReader(body))
		base, _ := supplierBase("https://vendor.example/custom/v1beta", store.UpstreamProviderAntigravity)
		v := store.ModelSupplier{Rule: feature.Rule{GeminiFormats: []string{feature.GeminiResponses}}, GeminiModels: store.GeminiModels{feature.GeminiResponses: {id: actual}}}
		name, ok := prepareGeminiSupplier(base, req, p, v)
		data, err := io.ReadAll(req.Body)
		want := strings.Replace(body, `"model":"`+id+`"`, `"model":"`+actual+`"`, 1)
		if !ok || name != actual || err != nil || string(data) != want || req.ContentLength != int64(len(want)) || base.Path != "/custom/v1/responses" {
			t.Fatalf("wire request: %v %s %s %v", base, name, data, err)
		}
	}
}
