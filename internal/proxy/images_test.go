package proxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/wsw/codex-gateway/internal/config"
)

const (
	imageGenerationBody = `{"model":"gpt-image-2","prompt":"draw a boat"}`
	imageEditType       = `multipart/form-data; boundary="photo-boundary"`
	imageEditBody       = "--photo-boundary\r\nContent-Disposition: form-data; name=\"image\"; filename=\"source.png\"\r\nContent-Type: image/png\r\n\r\n\x00\xff\x00\r\n--photo-boundary--\r\n"
	imageResult         = `{"model":"gpt-image-2-version","data":[{"b64_json":"aW1n"},{"url":"https://images.invalid/out.png"}],"usage":{"input_tokens":8,"output_tokens":12,"input_tokens_details":{"cached_tokens":2},"total_tokens":20}}`
	imagePartial        = "event: image_edit.partial_image\ndata: {\"type\":\"image_edit.partial_image\",\"b64_json\":\"aW1n\",\"partial_image_index\":0}\n\n"
	imageComplete       = "event: image_edit.completed\r\ndata: {\"type\":\"image_edit.completed\",\"model\":\"gpt-image-2-version\",\"url\":\"data:image/png;base64,aW1n\",\"usage\":{\"input_tokens\":2,\"output_tokens\":4}}\r\n\r\n"
	imageDone           = "data: [DONE]\n\n"
)

func imageRequest(t *testing.T, path, contentType, body string) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://supplier.invalid/prefix"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer supplier-key")
	r.Header.Set("Content-Type", contentType)
	for _, name := range []string{"Cookie", "X-Api-Key", "X-Session-ID", "Session_id", "Chatgpt-Account-Id", "OpenAI-Beta", "Idempotency-Key", alphaSearchHeader, gatewayUserHeader, gatewayGroupsHeader, dispatchHeader, affinityHeader} {
		r.Header.Set(name, "forged")
	}
	return r
}

func TestImagesDispatch(t *testing.T) {
	for _, spec := range []struct {
		path, contentType, input, media, output string
		tokens                                  int64
	}{
		{ImagesGenerationsPath, "application/json", imageGenerationBody, "application/json", imageResult, 20},
		{ImagesEditsPath, imageEditType, imageEditBody, "text/event-stream", imagePartial + imageComplete + imageDone, 6},
	} {
		for _, supplier := range []bool{false, true} {
			name := "CPA"
			if supplier {
				name = "supplier"
			}
			t.Run(name+spec.path, func(t *testing.T) {
				ledger := NewAllocationLedger()
				calls := 0
				serve := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if !supplier && r.URL.Path == pluginPath("upstream-accounts/capabilities") {
						return routerTestResponse(200, `{"protocol":"upstream_account_access_v1","group_upstream_account_scope":"group_upstream_account_scope_v1"}`), nil
					}
					calls++
					wantPath, auth := spec.path, "Bearer codex-secret"
					if supplier {
						wantPath, auth = "/prefix"+spec.path, "Bearer supplier-key"
						if len(r.Header) != 3 {
							t.Fatal("supplier received extra headers")
						}
					} else {
						if !strings.Contains(r.Header.Get(gatewayGroupsHeader), ledgerAccount) || r.Header.Get(affinityHeader) != strings.Repeat("A", 43) {
							t.Fatal("missing account scope")
						}
						reportAllocation(t, ledger, "codex", r, ledgerAccount, ledgerHash)
					}
					data, err := io.ReadAll(r.Body)
					if err != nil || string(data) != spec.input || r.Method != http.MethodPost || r.URL.RequestURI() != wantPath || r.Header.Get("Content-Type") != spec.contentType || r.Header.Get("Authorization") != auth {
						t.Fatal("unstable route, auth, or payload")
					}
					for header := range r.Header {
						if r.Header.Get(header) == "forged" {
							t.Errorf("untrusted header %s", header)
						}
					}
					res := routerTestResponse(200, spec.output)
					res.Header.Set("Content-Type", spec.media)
					res.Header.Set("Set-Cookie", "private")
					res.Header.Set(retiredAccountHeader, ledgerOther)
					res.Header.Set("X-Request-Id", "upstream-id")
					return res, nil
				})
				r := imageRequest(t, spec.path, spec.contentType, spec.input)
				w := httptest.NewRecorder()
				var got Result
				var failure *Failure
				if supplier {
					got, failure = ForwardSupplier(t.Context(), w, r, &http.Client{Transport: serve}, "codex", spec.path, config.DefaultImageModel, ledgerAccount, ledgerHash)
				} else {
					r.URL.RawQuery = "discard=1"
					c := testRouterClient(false, serve)
					c.UseAllocationLedger(ledger)
					opts := searchOptions()
					opts.Groups = []AllocationGroup{{GroupID: "11111111-1111-4111-8111-111111111111", AccountIDs: []string{ledgerAccount}}}
					got, failure = NewRouter(c, nil, nil).ForwardWithOptions(t.Context(), w, r, config.DefaultImageModel, spec.path, opts)
				}
				if calls != 1 || len(ledger.entries) != 0 || failure != nil || got.StatusCode != 200 ||
					got.Usage.Total() != spec.tokens || got.Model != "gpt-image-2-version" || got.UpstreamAccountID != ledgerAccount ||
					got.ConversationHash != ledgerHash || got.UpstreamRequestID != "upstream-id" || got.AbortStream ||
					got.FirstByteAt.IsZero() || got.CompletedAt.IsZero() || got.BytesOut != int64(len(spec.output)) {
					t.Fatalf("calls=%d result=%+v failure=%v", calls, got, failure)
				}
				if w.Body.String() != spec.output || w.Header().Get("Content-Type") != spec.media || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" || w.Header().Get(retiredAccountHeader) != "" {
					t.Fatal("response changed or untrusted header leaked")
				}
			})
		}
	}
}

func TestImagesRejectInvalidSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, body      string
		stream, started bool
	}{
		{"missing attribution", imageResult, false, false},
		{"oversize", imageResult, false, false},
		{"wrong media", imageResult, false, false},
		{"body read failed", imageResult, false, false},
		{"error", `{"data":[{"b64_json":"aW1n"}],"error":{"message":"private"}}`, false, false},
		{"empty", `{"data":[]}`, false, false},
		{"duplicate", `{"data":[{"url":"https://images.invalid/a"}],"data":[]}`, false, false},
		{"trailing", imageResult + "{}", false, false},
		{"duplicate output", `{"data":[{"b64_json":"aW1n","b64_json":"Yg=="}]}`, false, false},
		{"failed status", `{"status":"failed","data":[{"b64_json":"aW1n"}]}`, false, false},
		{"conflicting image", `{"data":[{"url":"https://images.invalid/a","b64_json":"Yg=="}]}`, false, false},
		{"invalid image", `{"data":[{"b64_json":"!!!"}]}`, false, false},
		{"missing image", `{"data":[{"revised_prompt":"private"}]}`, false, false},
		{"bad url", `{"data":[{"url":"file:///private"}]}`, false, false},
		{"bad usage", `{"data":[{"b64_json":"aW1n"}],"usage":{"output_tokens":-2}}`, false, false},
		{"done only", imageDone, true, false},
		{"failed", "event: error\ndata: {\"type\":\"error\",\"message\":\"private\"}\n\n", true, false},
		{"missing final", imagePartial, true, true},
		{"partial then done", imagePartial + imageDone, true, true},
		{"missing frame end", strings.TrimSpace(imageComplete), true, false},
		{"wrong event", strings.Replace(imageComplete, "image_edit", "image_generation", 1), true, false},
		{"missing image event", "data: {\"type\":\"image_edit.completed\"}\n\n", true, false},
		{"late error", imagePartial + "data: {\"error\":\"private\"}\n\n", true, true},
		{"trailing error", imageComplete + "event: error\ndata: {\"type\":\"error\",\"message\":\"private\"}\n\n", true, true},
		{"truncated stream", imageComplete, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initial := Result{StatusCode: 200, ContentType: "application/json", UpstreamAccountID: ledgerAccount}
			if tc.stream {
				initial.ContentType = "text/event-stream"
			}
			res := routerTestResponse(200, tc.body)
			switch tc.name {
			case "missing attribution":
				initial.UpstreamAccountID = ""
			case "oversize":
				res.ContentLength = maxImagesResponseBytes + 1
			case "wrong media":
				initial.ContentType = "text/html"
			case "body read failed", "truncated stream":
				res.Body = io.NopCloser(io.MultiReader(res.Body, iotest.ErrReader(errors.New("private response error"))))
			}
			res.Header.Set("Content-Type", initial.ContentType)
			w := httptest.NewRecorder()
			got, failure := forwardImagesResponse(t.Context(), w, res, initial, ImagesEditsPath, nil)
			if failure == nil || failure.Status != 502 || strings.Contains(failure.Error()+failure.Message+w.Body.String(), "private") || got.AbortStream != tc.started || (w.Body.Len() != 0) != tc.started || got.CompletedAt.IsZero() {
				t.Fatalf("result=%+v failure=%v", got, failure)
			}
		})
	}
}

func TestImagesLargeStreamAndClientDisconnect(t *testing.T) {
	body := "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"" + strings.Repeat("aW1n", maxSSEEventBytes/4+1) + "\"}\n\n"
	initial := Result{StatusCode: 200, ContentType: "text/event-stream", UpstreamAccountID: ledgerAccount}
	for _, disconnect := range []bool{false, true} {
		res := routerTestResponse(200, body)
		res.Header.Set("Content-Type", initial.ContentType)
		var w http.ResponseWriter = httptest.NewRecorder()
		if disconnect {
			w = interruptedSearchWriter{httptest.NewRecorder()}
		}
		got, failure := forwardImagesResponse(t.Context(), w, res, initial, ImagesGenerationsPath, nil)
		if disconnect {
			if failure == nil || failure.Code != "client_disconnected" || !got.AbortStream || got.BytesOut != 1 {
				t.Fatalf("disconnect: result=%+v failure=%v", got, failure)
			}
		} else if failure != nil || got.BytesOut != int64(len(body)) || got.AbortStream || got.Usage != (Usage{}) {
			t.Fatalf("result=%+v failure=%v", got, failure)
		}
	}
}

func TestImagesSupplierRoutingAndNoReplay(t *testing.T) {
	for _, name := range []string{"provider", "model", "path", "media", "target", "method", "bearer", "redirect", "partial write", "error"} {
		t.Run(name, func(t *testing.T) {
			r := imageRequest(t, ImagesGenerationsPath, "application/json", imageGenerationBody)
			provider, model, path := "codex", config.DefaultImageModel, ImagesGenerationsPath
			wantCalls := 0
			switch name {
			case "provider":
				provider = "anthropic"
			case "model":
				model = "gpt-6-astra"
			case "path":
				path = "/v1/responses"
			case "media":
				r.Header.Set("Content-Type", imageEditType)
			case "target":
				r.URL.RawQuery = "unexpected=1"
			case "method":
				r.Method = http.MethodGet
			case "bearer":
				r.Header.Del("Authorization")
			default:
				wantCalls = 1
			}
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if name == "partial write" {
					httptrace.ContextClientTrace(r.Context()).WroteRequest(httptrace.WroteRequestInfo{Err: io.ErrShortWrite})
					return nil, errors.New("private transport error")
				}
				status := 500
				if name == "redirect" {
					status = 307
				}
				res := routerTestResponse(status, `{"error":{"message":"private supplier detail"}}`)
				res.Header.Set("Location", "/retry")
				return res, nil
			})}
			w := httptest.NewRecorder()
			got, failure := ForwardSupplier(t.Context(), w, r, client, provider, path, model, ledgerAccount, "")
			if failure == nil || calls != wantCalls || w.Body.Len() != 0 || strings.Contains(failure.Error()+failure.Message, "private") || failure.Code == "supplier_egress_unavailable" || got.BytesOut != 0 {
				t.Fatalf("calls=%d result=%+v failure=%v", calls, got, failure)
			}
		})
	}
}

type imageResponseReader struct {
	io.Reader
	beforeRead func()
}

func (r *imageResponseReader) Read(p []byte) (int, error) {
	if r.beforeRead != nil {
		r.beforeRead()
		r.beforeRead = nil
	}
	return r.Reader.Read(p)
}

func TestImagesCPAIdentityAndErrors(t *testing.T) {
	for _, test := range []struct{ name, code string }{
		{"no user", "upstream_unavailable"},
		{"no ledger", "upstream_unavailable"},
		{"no report", "upstream_invalid_image_response"},
		{"delayed report", ""},
		{"allocation rejected", "upstream_concurrency_exceeded"},
		{"provider rejected", "upstream_image_request_failed"},
		{"transport error", "upstream_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ledger := NewAllocationLedger()
			calls := 0
			c := testRouterClient(false, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == pluginPath("upstream-accounts/capabilities") {
					return routerTestResponse(200, `{"protocol":"upstream_account_access_v1"}`), nil
				}
				calls++
				switch test.name {
				case "no user", "no ledger":
					t.Fatal("dispatched without trusted identity")
				case "allocation rejected":
					if err := ledger.Record("codex", AllocationReport{UserID: ledgerUser, Token: r.Header.Get(dispatchHeader), Rejected: allocationRejectedConcurrency}); err != nil {
						t.Fatal(err)
					}
					return routerTestResponse(503, `{"error":{"message":"private"}}`), nil
				case "provider rejected":
					return routerTestResponse(400, `{"error":{"message":"private prompt","code":"private"}}`), nil
				case "transport error":
					reportAllocation(t, ledger, "codex", r, ledgerAccount, ledgerHash)
					return nil, errors.New("private transport error")
				}
				res := routerTestResponse(200, "")
				res.Header.Set(retiredAccountHeader, ledgerOther)
				res.Header.Set("Content-Type", "text/event-stream")
				res.Body = io.NopCloser(io.MultiReader(strings.NewReader(": keep-alive\n\n"), &imageResponseReader{
					Reader: strings.NewReader(imageComplete),
					beforeRead: func() {
						if test.name == "delayed report" {
							reportAllocation(t, ledger, "codex", r, ledgerAccount, ledgerHash)
						}
					},
				}))
				return res, nil
			})
			if test.name != "no ledger" {
				c.UseAllocationLedger(ledger)
			}
			options := searchOptions()
			if test.name == "no user" {
				options.UserID = ""
			}
			var account, conversation string
			options.OnUpstreamAccount = func(id string) { account = id }
			options.OnConversation = func(hash string) { conversation = hash }
			w := httptest.NewRecorder()
			got, failure := c.ForwardWithOptions(t.Context(), w, imageRequest(t, ImagesEditsPath, imageEditType, imageEditBody), ImagesEditsPath, options)
			if len(ledger.entries) != 0 || calls > 1 || got.UpstreamAccountID == ledgerOther {
				t.Fatal("bad dispatch or attribution")
			}
			if test.code == "" {
				if failure != nil || account != ledgerAccount || conversation != ledgerHash || got.UpstreamAccountID != ledgerAccount || w.Body.String() != imageComplete {
					t.Fatalf("delayed result=%+v failure=%v", got, failure)
				}
			} else if failure == nil || failure.Code != test.code || strings.Contains(failure.Error()+failure.Message, "private") || w.Body.Len() != 0 {
				t.Fatalf("result=%+v failure=%v", got, failure)
			}
		})
	}
}

// A long data line ending on the reader's chunk boundary is not a blank
// delimiter. Joining data lines must leave the forwarded bytes untouched.
func TestImageEventReadBoundaries(t *testing.T) {
	line := strings.Repeat("A", (32<<10)-len("data: "))
	frame := "data: " + line + "\r\ndata: second\r\n\r\n"
	for _, limit := range []int{len(frame) - 1, len(frame)} {
		calls := 0
		err := readBoundedEvents(strings.NewReader(frame), limit, func(raw, data []byte) error {
			calls++
			if string(raw) != frame || string(data) != line+"\nsecond" {
				t.Fatal("changed raw frame or joined data")
			}
			return nil
		})
		if limit == len(frame) && (err != nil || calls != 1) || limit < len(frame) && (err == nil || calls != 0) {
			t.Fatalf("limit=%d calls=%d err=%v", limit, calls, err)
		}
	}
}
