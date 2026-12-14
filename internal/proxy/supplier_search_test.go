package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func supplierSearchRequest(t *testing.T, target string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://supplier.invalid"+target, strings.NewReader(searchBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer supplier-key")
	return req
}

func TestSupplierAlphaSearchNativeRequest(t *testing.T) {
	type chainKey struct{}
	for _, base := range []string{"", "/compatible/api"} {
		t.Run("mount"+base, func(t *testing.T) {
			target := base + AlphaSearchPath
			req := supplierSearchRequest(t, target)
			req = req.WithContext(context.WithValue(req.Context(), chainKey{}, ledgerOther))
			for _, name := range []string{"Accept", "Cookie", "X-Api-Key", "Session-Id", "X-Client-Request-Id", "OpenAI-Beta", alphaSearchHeader, dispatchHeader, gatewayUserHeader, gatewayGroupsHeader, affinityHeader} {
				req.Header.Set(name, "private")
			}
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost || r.URL.RequestURI() != target || r.Context().Value(chainKey{}) != ledgerOther {
					t.Fatal("search changed the supplier route or lost the local call chain")
				}
				if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > AlphaSearchTimeout {
					t.Fatal("missing search deadline")
				}
				if len(r.Header) != 3 || r.Header.Get("Authorization") != "Bearer supplier-key" ||
					r.Header.Get("Accept") != "application/json" || r.Header.Get("Content-Type") != "application/json" {
					t.Fatal("search leaked headers or used incorrect credentials")
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil || string(raw) != searchBody {
					t.Fatal("search body changed")
				}
				res := routerTestResponse(http.StatusOK, searchResponse)
				res.Header.Set("Request-Id", "supplier-id")
				res.Header.Set(retiredAccountHeader, ledgerOther)
				res.Header.Set("Set-Cookie", "private")
				return res, nil
			})}
			w := httptest.NewRecorder()
			got, failure := ForwardSupplier(t.Context(), w, req, client, "codex", AlphaSearchPath, "gpt-6-astra", ledgerAccount, ledgerHash)
			if failure != nil || got.StatusCode != 200 || got.UpstreamAccountID != ledgerAccount || got.ConversationHash != ledgerHash ||
				got.UpstreamRequestID != "supplier-id" || got.Usage != (Usage{}) || got.Model != "" || !got.FirstTokenAt.IsZero() ||
				got.BytesOut != int64(len(searchResponse)) || got.FirstByteAt.IsZero() || got.CompletedAt.IsZero() {
				t.Fatalf("result=%+v failure=%v", got, failure)
			}
			if w.Body.String() != searchResponse || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" || w.Header().Get(retiredAccountHeader) != "" {
				t.Fatal("supplier changed the output or leaked headers")
			}
		})
	}
}

func TestSupplierAlphaSearchRouteChecks(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid supplier route reached transport")
		return nil, nil
	})}
	for _, tc := range []struct{ name, target string }{
		{"wrong method", AlphaSearchPath}, {"wrong logical route", AlphaSearchPath},
		{"wrong target", "/v1/responses"}, {"extra suffix", AlphaSearchPath + "/other"},
		{"dot segment", "/prefix/.." + AlphaSearchPath}, {"escaped", "/v1/alpha%2Fsearch"},
		{"query", AlphaSearchPath + "?bad=1"}, {"fragment", AlphaSearchPath + "#bad"},
		{"wrong provider", AlphaSearchPath}, {"wrong model", AlphaSearchPath},
		{"missing account", AlphaSearchPath}, {"missing key", AlphaSearchPath}, {"duplicate key", AlphaSearchPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := supplierSearchRequest(t, tc.target)
			provider, path, model, account := "codex", AlphaSearchPath, "gpt-6-astra", ledgerAccount
			switch tc.name {
			case "wrong method":
				req.Method = http.MethodGet
			case "wrong logical route":
				path = "/v1/responses"
			case "wrong provider":
				provider = "anthropic"
			case "wrong model":
				model = "gemini-3.8-flash-high"
			case "missing account":
				account = ""
			case "missing key":
				req.Header.Del("Authorization")
			case "duplicate key":
				req.Header.Add("Authorization", "Bearer another")
			}
			_, failure := ForwardSupplier(t.Context(), httptest.NewRecorder(), req, client, provider, path, model, account, "")
			if failure == nil || failure.Code != "unsupported_endpoint" {
				t.Fatalf("invalid request accepted: %v", failure)
			}
		})
	}
}

func TestSupplierAlphaSearchFailureDoesNotWriteOrReplay(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
	}{
		{"before dispatch", 0, "supplier_egress_unavailable"},
		{"partial write", 0, "upstream_unavailable"},
		{"after dispatch", 0, "upstream_unavailable"},
		{"invalid body", 200, "upstream_invalid_search_response"},
		{"truncated", 200, "upstream_invalid_search_response"},
		{"stream", 200, "upstream_invalid_search_response"},
		{"too large", 200, "upstream_invalid_search_response"},
		{"redirect", 307, "supplier_unavailable"},
		{"auth", 401, "supplier_credentials_rejected"},
		{"unsupported", 404, "supplier_request_rejected"},
		{"rate limited", 429, "supplier_rate_limited"},
		{"server error", 500, "supplier_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := supplierSearchRequest(t, AlphaSearchPath)
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if tc.status == 0 {
					if tc.name == "after dispatch" {
						httptrace.ContextClientTrace(r.Context()).WroteRequest(httptrace.WroteRequestInfo{})
					} else if tc.name == "partial write" {
						httptrace.ContextClientTrace(r.Context()).WroteRequest(httptrace.WroteRequestInfo{Err: io.ErrShortWrite})
					}
					return nil, errors.New("private transport detail")
				}
				body := `{"error":{"message":"private supplier detail"}}`
				if tc.name == "stream" || tc.name == "too large" {
					body = searchResponse
				}
				res := routerTestResponse(tc.status, body)
				switch tc.name {
				case "truncated":
					res.Body = io.NopCloser(iotest.ErrReader(errors.New("private supplier detail")))
				case "stream":
					res.Header.Set("Content-Type", "text/event-stream")
				case "too large":
					res.ContentLength = maxAlphaSearchResponseBytes + 1
				case "redirect":
					res.Header.Set("Location", "/other")
				}
				return res, nil
			})}
			w := httptest.NewRecorder()
			got, failure := ForwardSupplier(t.Context(), w, req, client, "codex", AlphaSearchPath, "gpt-6-astra", ledgerAccount, "")
			if calls != 1 || failure == nil || failure.Code != tc.code || strings.Contains(failure.Error()+failure.Message, "private") ||
				got.StatusCode != tc.status || got.UpstreamAccountID != ledgerAccount || !got.FirstByteAt.IsZero() || got.BytesOut != 0 || w.Body.Len() != 0 {
				t.Fatalf("calls=%d result=%+v failure=%v", calls, got, failure)
			}
		})
	}
}
