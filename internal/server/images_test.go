package server

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestImagesRejectBeforeAdmission(t *testing.T) {
	const gen, edit = gatewayproxy.ImagesGenerationsPath, gatewayproxy.ImagesEditsPath
	const valid = `{"model":"gpt-image-2","prompt":"image"}`
	pricing, err := config.DefaultUsagePricing()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, body string
		status           int
		code             string
	}{
		{"missing key", gen, valid, 401, "invalid_api_key"},
		{"edit needs auth", edit, valid, 401, "invalid_api_key"},
		{"GET", edit, "", 405, "method_not_allowed"},
		{"query", gen + "?model=x", valid, 400, "invalid_query"},
		{"wrong content type", gen, valid, 415, "unsupported_media_type"},
		{"duplicate content type", gen, valid, 415, "unsupported_media_type"},
		{"missing boundary", edit, valid, 415, "unsupported_media_type"},
		{"invalid syntax", gen, `{"prompt": "draw",}`, 400, "invalid_images_request"},
		{"ambiguous model", gen, `{"model":"gpt-image-2","MODEL":"gpt-image-1.5","prompt":"test"}`, 400, "invalid_images_request"},
		{"empty model", gen, `{"model":"","prompt":"test"}`, 400, "invalid_images_request"},
		{"empty prompt", gen, `{"prompt":"  "}`, 400, "invalid_images_request"},
		{"missing prompt", gen, `{"model":"gpt-image-2"}`, 400, "invalid_images_request"},
		{"duplicate stream", gen, `{"stream":true,"prompt":"x","stream":false}`, 400, "invalid_images_request"},
		{"nonboolean stream", gen, `{"prompt":"x","stream":"true"}`, 400, "invalid_images_request"},
		{"ambiguous stream", gen, `{"prompt":"x","Stream":true}`, 400, "invalid_images_request"},
		{"no input", edit, `{"prompt":"x","images":[]}`, 400, "invalid_images_request"},
		{"nonarray input", edit, `{"prompt":"x","images":{"image_url":"a"}}`, 400, "invalid_images_request"},
		{"file reference", edit, `{"prompt":"x","images":[{"file_id":"file-secret"}]}`, 400, "invalid_images_request"},
		{"mask file reference", edit, `{"prompt":"x","images":[{"image_url":"a"}],"mask":{"file_id":"file-secret"}}`, 400, "invalid_images_request"},
		{"wrong family", gen, `{"model":"gpt-6-astra","prompt":"x"}`, 400, "model_provider_mismatch"},
		{"image to text", gen, `{"model":"alias","prompt":"x"}`, 400, "model_route_incompatible"},
		{"text to image", "/v1/responses", valid, 400, "model_provider_mismatch"},
		{"search to image", gatewayproxy.AlphaSearchPath, valid, 400, "model_provider_mismatch"},
		{"tier", gen, `{"prompt":"x","service_tier":"fast"}`, 400, "service_tier_not_supported"},
		{"unavailable pricing", gen, valid, 503, "images_pricing_unavailable"},
		{"chunked over limit", gen, valid, 413, "request_too_large"},
		{"routed over limit", gen, `{"prompt":"x"}`, 413, "request_too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newResponsesWebSocketTestHarness(t)
			s := h.server
			s.config.BodyLimit = 64 << 20
			s.config.UsagePricing = pricing
			s.modelRouteRepo = &fakeModelRoutes{routes: map[string]string{"alias": "gpt-6-astra"}}
			db := &geminiAdmissionTestConnector{auth: h.database, model: config.DefaultImageModel}
			s.store = store.New(sql.OpenDB(db))
			t.Cleanup(func() { _ = s.store.Close() })
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+h.apiKey)
			switch tc.name {
			case "missing key", "edit needs auth":
				r.Header.Del("Authorization")
			case "GET":
				r.Method = "GET"
			case "wrong content type":
				r.Header.Set("Content-Type", "text/plain")
			case "duplicate content type":
				r.Header.Add("Content-Type", "application/json")
			case "missing boundary":
				r.Header.Set("Content-Type", "multipart/form-data")
			case "unavailable pricing":
				s.config.UsagePricing.SchemaVersion = config.PricingSchemaV1
			case "chunked over limit":
				s.config.BodyLimit = int64(len(tc.body) - 1)
				r.ContentLength = -1
			case "routed over limit":
				s.config.BodyLimit = int64(len(tc.body))
			}
			w := httptest.NewRecorder()
			h.handler.ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) || db.begins.Load() != 0 || h.upstreamCalls.Load() != 0 || len(s.spoolSlots) != 0 {
				t.Fatalf("status=%d body=%s begins=%d calls=%d spools=%d", w.Code, w.Body, db.begins.Load(), h.upstreamCalls.Load(), len(s.spoolSlots))
			}
		})
	}
}

func TestImagesMultipartSpool(t *testing.T) {
	for _, mode := range []string{"default", "alias", "duplicate", "no file", "missing prompt", "mixed fields", "truncated", "limit", "mask as text", "duplicate stream"} {
		t.Run(mode, func(t *testing.T) {
			var buf bytes.Buffer
			form := multipart.NewWriter(&buf)
			file := func(key string) {
				part, err := form.CreateFormFile(key, "original.png")
				if err != nil {
					t.Fatal(err)
				}
				if _, err = part.Write([]byte("\x00\xffalias\r\n")); err != nil {
					t.Fatal(err)
				}
			}
			field := func(k, v string) {
				if err := form.WriteField(k, v); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "no file" {
				file("image[]")
				file("image[]")
			}
			if mode != "mask as text" {
				file("mask")
			} else {
				field("mask", "invalid")
			}
			if mode != "missing prompt" {
				field("prompt", "edit alias")
			}
			if mode != "default" {
				field("model", "alias")
			}
			field("stream", "true")
			switch mode {
			case "duplicate":
				field("model", "gpt-image-2")
			case "mixed fields":
				file("image")
			case "duplicate stream":
				field("stream", "false")
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			if mode == "truncated" {
				buf.Truncate(buf.Len() - 10)
			}
			r := httptest.NewRequest("POST", gatewayproxy.ImagesEditsPath, &buf)
			r.Header.Set("Content-Type", form.FormDataContentType())
			r.ContentLength = -1
			size := int64(64 << 20)
			if mode == "limit" {
				size = int64(buf.Len() / 2)
			}
			s := &Server{}
			routing, body, err := s.prepareModelBody(httptest.NewRecorder(), r, size)
			if body != nil {
				defer body.Close()
			}
			if mode != "alias" && mode != "default" {
				var tooLarge *http.MaxBytesError
				if (mode == "limit" && !errors.As(err, &tooLarge)) || (mode != "limit" && !errors.Is(err, errInvalidImages)) || len(s.spoolSlots) != 0 {
					t.Fatalf("err=%v, slots=%d", err, len(s.spoolSlots))
				}
				return
			}
			if err != nil || !routing.imageStream || mode == "alias" && routing.Model != "alias" || mode == "default" && routing.Model != config.DefaultImageModel {
				t.Fatalf("routing=%+v err=%v", routing, err)
			}
			length, err := rewriteTopLevelModel(body, routing, "gpt-image-1.5")
			if err != nil {
				t.Fatal(err)
			}
			for _, reader := range []io.Reader{body, body.replay()} {
				raw, err := io.ReadAll(reader)
				if err != nil || int64(len(raw)) != length || !bytes.Contains(raw, []byte("gpt-image-1.5")) || bytes.Count(raw, []byte("\x00\xffalias\r\n")) != 3 || !bytes.Contains(raw, []byte("edit alias")) {
					t.Fatalf("invalid replay of %d bytes: %v", len(raw), err)
				}
			}
		})
	}
}

func TestImagesPriceAuthorization(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		method, role string
		verified     *time.Time
		status       int
	}{
		{"GET", "", nil, 401}, {"GET", "member", &now, 403}, {"PUT", "member", &now, 403}, {"PUT", "owner", nil, 403},
	} {
		s, _ := newBillingSourceTestServer(t, tc.role, tc.verified)
		r := billingPlanTestRequest(tc.method, "/admin/billing/images-price", alphaSearchPriceBody)
		if tc.role != "" {
			addBillingSourceTestSession(t, r)
		}
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%+v got %d", tc, w.Code)
		}
	}
}
