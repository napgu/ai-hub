package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	searchBody     = `{"model":"gpt-6-astra","id":"web-1","commands":{"search_query":[{"q":"test"}]}}`
	searchResponse = `{"output":"found","encrypted_output":"cipher","results":[{"future":true}],"model":"ignore","usage":{"input_tokens":123}}`
)

func searchOptions() ForwardOptions {
	return ForwardOptions{UserID: ledgerUser, AffinityScope: strings.Repeat("A", 43)}
}

// Play the plugin's capability and completion routes, keeping the management
// key off the data plane and the trusted search marker off management calls.
type searchSidecar struct {
	protocol    string
	serve       roundTripFunc
	retry       bool
	token       string
	completions int
}

func (s *searchSidecar) client(t *testing.T, ledger *AllocationLedger) *Client {
	t.Helper()
	client := testRouterClient(false, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == AlphaSearchPath {
			if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.Header.Get(alphaSearchHeader) != "1" || r.Header.Get("Authorization") != "Bearer codex-secret" {
				t.Fatal("incorrect search dispatch or credentials")
			}
			if s.token != "" {
				t.Fatal("repeated the search request")
			}
			s.token = r.Header.Get(dispatchHeader)
			if !requestTokenPattern.MatchString(s.token) {
				t.Fatal("missing dispatch token")
			}
			return s.serve(r)
		}
		if r.Header.Get("Authorization") != "Bearer "+testManagementKey || r.Header.Get(alphaSearchHeader) != "" {
			t.Fatal("invalid management credentials or header")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + pluginPath("upstream-accounts/capabilities"):
			return routerTestResponse(200, `{"protocol":"upstream_account_access_v1","group_upstream_account_scope":"group_upstream_account_scope_v1"}`), nil
		case "GET " + pluginPath("upstream-accounts/alpha-search"):
			return routerTestResponse(200, `{"protocol":"`+s.protocol+`"}`), nil
		case "POST " + pluginPath("upstream-accounts/alpha-search/complete"):
			s.completions++
			var input map[string]string
			if r.Context().Err() != nil || json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 || s.token == "" || input["token"] != s.token {
				t.Fatal("invalid search completion")
			}
			if s.retry && s.completions == 1 {
				return nil, errors.New("lost acknowledgement")
			}
			return routerTestResponse(200, `{"status":"ok"}`), nil
		default:
			t.Fatalf("unexpected management call %s %s", r.Method, r.URL.Path)
			return nil, nil
		}
	})
	client.UseAllocationLedger(ledger)
	return client
}

func TestAlphaSearchNativeDispatchAndAttribution(t *testing.T) {
	ledger := NewAllocationLedger()
	options := searchOptions()
	options.Groups = []AllocationGroup{{GroupID: "11111111-1111-4111-8111-111111111111", AccountIDs: []string{ledgerAccount}}}
	sidecar := searchSidecar{protocol: "alpha_search_v1", serve: func(r *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != searchBody {
			t.Fatal("search body changed")
		}
		for name, want := range map[string]string{
			affinityHeader: options.AffinityScope, gatewayUserHeader: ledgerUser, "Content-Type": "application/json", "Accept": "application/json",
			"Session-Id": "session", "X-Client-Request-Id": "request", "Version": "0.1",
			"Thread-Id": "thread", "X-Codex-Parent-Thread-Id": "parent",
		} {
			if r.Header.Get(name) != want {
				t.Errorf("incorrect %s", name)
			}
		}
		if !strings.Contains(r.Header.Get(gatewayGroupsHeader), ledgerAccount) {
			t.Fatal("lost admission pool")
		}
		for _, name := range []string{"Cookie", "X-Api-Key", "Session_id", "X-Session-ID", "X_Session_ID", "Chatgpt-Account-Id", "User-Agent"} {
			if r.Header.Get(name) != "" {
				t.Errorf("forwarded untrusted %s", name)
			}
		}
		reportAllocation(t, ledger, "codex", r, ledgerAccount, ledgerHash)
		response := routerTestResponse(200, searchResponse)
		response.Header.Set("Set-Cookie", "secret")
		response.Header.Set(retiredAccountHeader, ledgerOther)
		return response, nil
	}}
	router := NewRouter(sidecar.client(t, ledger), nil, nil)
	req := httptest.NewRequest(http.MethodPost, AlphaSearchPath+"?discard=1", strings.NewReader(searchBody))
	for _, name := range []string{alphaSearchHeader, dispatchHeader, gatewayUserHeader, gatewayGroupsHeader, affinityHeader, "Authorization", "Cookie", "X-Api-Key", "X-Session-ID", "X_Session_ID", "Chatgpt-Account-Id", "Accept"} {
		req.Header.Set(name, "forged")
	}
	req.Header.Set("Session_id", "session")
	req.Header.Set("Thread-Id", "thread")
	req.Header.Set("X-Codex-Parent-Thread-Id", "parent")
	req.Header.Set("X-Client-Request-Id", "request")
	req.Header.Set("Version", "0.1")
	req.Header.Set("User-Agent", "bad\nheader")
	w := httptest.NewRecorder()
	result, failure := router.ForwardWithOptions(t.Context(), w, req, "gpt-6-astra", AlphaSearchPath, options)
	if failure != nil || result.StatusCode != 200 || result.UpstreamAccountID != ledgerAccount || result.ConversationHash != ledgerHash ||
		result.Usage != (Usage{}) || result.Model != "" || result.FirstByteAt.IsZero() || !result.FirstTokenAt.IsZero() || result.BytesOut != int64(len(searchResponse)) {
		t.Fatalf("result = %+v, failure = %v", result, failure)
	}
	if w.Body.String() != searchResponse || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" || w.Header().Get(retiredAccountHeader) != "" {
		t.Fatal("response body changed or untrusted headers leaked")
	}
	if sidecar.completions != 1 || len(ledger.entries) != 0 {
		t.Fatal("search did not close its dispatch")
	}
}

func TestAlphaSearchRejectsInvalidSuccessBeforeWriting(t *testing.T) {
	for _, test := range []struct {
		name, body, media string
	}{
		{"no report", searchResponse, "application/json"},
		{"oversize", searchResponse, "application/json"},
		{"stream", searchResponse, "text/event-stream"},
		{"missing output", `{"results":[]}`, "application/json"},
		{"output null", `{"output":null}`, "application/json"},
		{"bad results", `{"output":"text","results":"not an array"}`, "application/json"},
		{"bad cipher", `{"output":"text","encrypted_output":false}`, "application/json"},
		{"duplicate", `{"output":"a","output":"b"}`, "application/json"},
		{"trailing", `{"output":"a"}{}`, "application/json"},
		{"error", `{"output":"a","error":{"message":"sensitive"}}`, "application/json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ledger := NewAllocationLedger()
			sidecar := searchSidecar{protocol: alphaSearchProtocol, serve: func(r *http.Request) (*http.Response, error) {
				if test.name != "no report" {
					reportAllocation(t, ledger, "codex", r, ledgerAccount, "")
				}
				response := routerTestResponse(200, test.body)
				response.Header.Set("Content-Type", test.media)
				response.Header.Set(retiredAccountHeader, ledgerAccount)
				if test.name == "oversize" {
					response.ContentLength = maxAlphaSearchResponseBytes + 1
				}
				return response, nil
			}}
			req := httptest.NewRequest(http.MethodPost, AlphaSearchPath, strings.NewReader(searchBody))
			w := httptest.NewRecorder()
			result, failure := sidecar.client(t, ledger).ForwardWithOptions(t.Context(), w, req, AlphaSearchPath, searchOptions())
			if failure == nil || failure.Status != 502 || !result.FirstByteAt.IsZero() || w.Body.Len() != 0 || sidecar.completions != 1 || len(ledger.entries) != 0 {
				t.Fatalf("result = %+v, failure = %v", result, failure)
			}
		})
	}
}

func TestAlphaSearchCleanupSurvivesCancellationAndRejection(t *testing.T) {
	for _, name := range []string{"cancel", "rejected", "login"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ledger := NewAllocationLedger()
			sidecar := searchSidecar{protocol: alphaSearchProtocol, retry: true, serve: func(r *http.Request) (*http.Response, error) {
				if name == "rejected" {
					if err := ledger.Record("codex", AllocationReport{Token: r.Header.Get(dispatchHeader), UserID: ledgerUser, Rejected: allocationRejectedConcurrency}); err != nil {
						t.Fatal(err)
					}
					return routerTestResponse(500, `{"error":"secret"}`), nil
				}
				reportAllocation(t, ledger, "codex", r, ledgerAccount, "")
				if name == "cancel" {
					cancel()
					return nil, ctx.Err()
				}
				return routerTestResponse(401, `{"error":{"message":"secret"}}`), nil
			}}
			req := httptest.NewRequest(http.MethodPost, AlphaSearchPath, strings.NewReader(searchBody))
			w := httptest.NewRecorder()
			result, failure := sidecar.client(t, ledger).ForwardWithOptions(ctx, w, req, AlphaSearchPath, searchOptions())
			want := map[string]string{"cancel": "client_disconnected", "rejected": "upstream_concurrency_exceeded", "login": "upstream_reauthentication_required"}[name]
			if failure == nil || failure.Code != want || strings.Contains(failure.Message, "secret") || w.Body.Len() != 0 || sidecar.completions != 2 || len(ledger.entries) != 0 {
				t.Fatalf("result = %+v failure = %v completions = %d", result, failure, sidecar.completions)
			}
		})
	}
}

type interruptedSearchWriter struct{ *httptest.ResponseRecorder }

func (w interruptedSearchWriter) Write(data []byte) (int, error) {
	n, _ := w.ResponseRecorder.Write(data[:1])
	return n, io.ErrClosedPipe
}

func TestAlphaSearchDisconnectAfterPartialWriteIsNotSuccessful(t *testing.T) {
	ledger := NewAllocationLedger()
	sidecar := searchSidecar{protocol: alphaSearchProtocol, serve: func(r *http.Request) (*http.Response, error) {
		reportAllocation(t, ledger, "codex", r, ledgerAccount, "")
		return routerTestResponse(200, searchResponse), nil
	}}
	req := httptest.NewRequest(http.MethodPost, AlphaSearchPath, strings.NewReader(searchBody))
	w := interruptedSearchWriter{httptest.NewRecorder()}
	result, failure := sidecar.client(t, ledger).ForwardWithOptions(t.Context(), w, req, AlphaSearchPath, searchOptions())
	if failure == nil || failure.Code != "client_disconnected" || !result.AbortStream || result.BytesOut != 1 || sidecar.completions != 1 || len(ledger.entries) != 0 {
		t.Fatalf("result = %+v failure = %v", result, failure)
	}
}

func TestAlphaSearchRequiresSupportedRouteAndPlugin(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, AlphaSearchPath, strings.NewReader(searchBody))
	ledger := NewAllocationLedger()
	sidecar := searchSidecar{protocol: "old", serve: func(*http.Request) (*http.Response, error) {
		t.Fatal("unsupported plugin received search body")
		return nil, nil
	}}
	if _, failure := sidecar.client(t, ledger).ForwardWithOptions(t.Context(), httptest.NewRecorder(), req, AlphaSearchPath, searchOptions()); failure == nil || failure.Status != 503 || len(ledger.entries) != 0 || sidecar.completions != 0 {
		t.Fatalf("did not fail closed for old plugin: %v", failure)
	}
	primary := testRouterClient(false, func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected dispatch")
		return nil, nil
	})
	for _, model := range []string{"gemini-3.8-flash-high", "claude-test", "codex-auto-review", "routed"} {
		router := NewRouter(primary, nil, map[string]string{"routed": "gemini"})
		if _, failure := router.ForwardWithOptions(t.Context(), httptest.NewRecorder(), req, model, AlphaSearchPath, searchOptions()); failure == nil || failure.Code != "endpoint_not_supported" {
			t.Errorf("accepted model %q", model)
		}
	}
	if _, failure := ForwardSupplier(t.Context(), httptest.NewRecorder(), req, primary.http, "codex", AlphaSearchPath, "gpt-6-astra", "", ""); failure == nil {
		t.Fatal("supplier accepted search request")
	}
	if _, failure := primary.ForwardWithOptions(t.Context(), httptest.NewRecorder(), req, AlphaSearchPath, searchOptions()); failure == nil {
		t.Fatal("missing ledger accepted")
	}
	primary.UseAllocationLedger(ledger)
	if _, failure := primary.Forward(t.Context(), httptest.NewRecorder(), req, AlphaSearchPath); failure == nil {
		t.Fatal("missing identity accepted")
	}
	if allowedPath(http.MethodGet, AlphaSearchPath) || allowedPath(http.MethodPost, AlphaSearchPath+"/") || allowedPath(http.MethodPost, "/v1/alpha") {
		t.Fatal("search allowed extra paths or methods")
	}
	out := http.Header{}
	primary.copyAllowedHeaders(out, http.Header{alphaSearchHeader: {"1"}})
	if out.Get(alphaSearchHeader) != "" {
		t.Fatal("a non-search request can spoof the search marker")
	}
}
