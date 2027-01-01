package gatewayplugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const testWSRequestID = "33333333-3333-4333-8333-333333333333"

func (f *fixture) webSocketRequest(generate bool) pluginapi.SchedulerPickRequest {
	for i := range f.host.entries {
		f.host.entries[i].Websockets = true
	}
	pick := f.request(pickOptions{noToken: true, session: "thread"})
	headers := http.Header(pick.Options.Headers)
	headers.Set("Authorization", "Bearer "+testInternalKey)
	headers.Set(HeaderWSConnection, b64(5))
	headers.Set("Upgrade", "websocket")
	pick.Stream = true
	pick.Options.Metadata["request_id"] = testWSRequestID
	pick.Options.Metadata[metadataGenerate] = generate
	for i := range pick.Candidates {
		pick.Candidates[i].Attributes = map[string]string{"auth_kind": "oauth", "websockets": "true"}
	}
	return pick
}

func (f *fixture) webSocketBefore(pick pluginapi.SchedulerPickRequest) pluginapi.RequestInterceptRequest {
	return pluginapi.RequestInterceptRequest{
		RequestID: testWSRequestID, SourceFormat: "openai-response", Model: pick.Model, Stream: true,
		Headers: http.Header(pick.Options.Headers).Clone(), Metadata: pick.Options.Metadata,
	}
}

func TestWebSocketHandshakeAndTurnAuth(t *testing.T) {
	f := newFixture(t, 1)
	frontend := func(method, path string, headers http.Header) pluginapi.FrontendAuthResponse {
		t.Helper()
		raw, _ := json.Marshal(pluginapi.FrontendAuthRequest{Method: method, Path: path, Headers: headers})
		var env envelope
		var response pluginapi.FrontendAuthResponse
		if json.Unmarshal(f.plugin.handleFrontendAuth(raw), &env) != nil || !env.OK || json.Unmarshal(env.Result, &response) != nil {
			t.Fatal("bad frontend envelope")
		}
		return response
	}
	authenticate := func(method, path string, headers http.Header) bool {
		return frontend(method, path, headers).Authenticated
	}
	const path = "/v1/responses"
	headers := http.Header(f.webSocketRequest(true).Options.Headers)
	if !authenticate(http.MethodGet, path, headers) || authenticate(http.MethodPost, path, headers) ||
		authenticate(http.MethodGet, "/v1/chat/completions", headers) {
		t.Fatal("incorrect WebSocket method or path check")
	}
	for _, name := range []string{HeaderWSConnection, HeaderUser, HeaderAffinity, HeaderGroups, HeaderRequest, HeaderAlphaSearch, "Upgrade", "Authorization"} {
		bad := headers.Clone()
		if len(bad.Values(name)) != 0 {
			bad.Del(name)
			if authenticate(http.MethodGet, path, bad) {
				t.Errorf("accepted missing %s", name)
			}
		}
		bad = headers.Clone()
		bad.Add(name, map[string]string{HeaderWSConnection: b64(5), HeaderGroups: "[]", HeaderRequest: b64(6), HeaderAlphaSearch: "1"}[name])
		if authenticate(http.MethodGet, path, bad) {
			t.Errorf("accepted invalid extra %s", name)
		}
	}
	headers.Del("Upgrade")
	if !authenticate(http.MethodPost, path, headers) {
		t.Fatal("CPA turn clone rejected")
	}
	f.host.entries[0].Websockets = false
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		if method == http.MethodGet {
			headers.Set("Upgrade", "websocket")
		}
		if got := frontend(method, path, headers); got.Authenticated || got.DenyStatusCode != 426 || got.DenyMessage != "responses_websocket_unsupported" {
			t.Fatalf("missing WebSocket capability on %s: %+v", method, got)
		}
	}
	if got := frontend(http.MethodGet, "/wrong", headers); got.DenyStatusCode != 503 {
		t.Fatalf("wrong route received %+v", got)
	}
	bad := headers.Clone()
	bad.Del("Authorization")
	if got := frontend(http.MethodGet, path, bad); got.DenyStatusCode != 401 {
		t.Fatalf("missing key received %+v", got)
	}
	f.host.listErr = ErrUnavailable
	if got := frontend(http.MethodGet, path, headers); got.DenyStatusCode != 503 {
		t.Fatalf("host failure received %+v", got)
	}
}

func TestWebSocketClaimCallback(t *testing.T) {
	claim := WebSocketClaim{ConnectionID: b64(5), RequestID: testWSRequestID, UserID: testUser, Affinity: b64(1), Model: "gpt-6-astra", Generate: false}
	token := b64(7)
	for _, tc := range []struct {
		name   string
		status int
		body   string
		ok     bool
	}{
		{"personal", 200, `{"token":"%s","groups":""}`, true},
		{"restricted", 200, `{"token":"%s","groups":"[]"}`, true},
		{"denied", 409, `{"token":"%s","groups":""}`, false},
		{"missing", 200, `{"token":"%s"}`, false},
		{"null", 200, `{"token":"%s","groups":null}`, false},
		{"scope", 200, `{"token":"%s","groups":"[{}]"}`, false},
		{"duplicate", 200, `{"token":"%s","groups":"","groups":"[]"}`, false},
		{"header_break", 200, `{"token":"%s","groups":"[]\r\n"}`, false},
		{"token", 200, `{"token":"%s!","groups":""}`, false},
		{"unknown", 200, `{"token":"%s","groups":"","other":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var got WebSocketClaim
				if r.Method != http.MethodPost || r.URL.Path != "/internal/upstream-accounts/ws-claim" ||
					!bearerMatches(r.Header, testInternalKey) || json.NewDecoder(r.Body).Decode(&got) != nil || got != claim {
					t.Error("invalid ws-claim call")
				}
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, tc.body, token)
			}))
			defer srv.Close()
			client := NewGatewayClient(srv.URL, testInternalKey, "", time.Second)
			got, groups, err := client.ClaimWebSocket(t.Context(), claim)
			if (err == nil) != tc.ok || tc.ok && (got != token || (groups == "[]") != (tc.name == "restricted")) {
				t.Fatalf("bad claim response, error=%v", err)
			}
		})
	}
}

func TestWebSocketBeforeRejectsNonNativeTurns(t *testing.T) {
	f := newFixture(t, 1)
	pick := f.webSocketRequest(false)
	for _, modify := range []func(*pluginapi.RequestInterceptRequest){
		func(r *pluginapi.RequestInterceptRequest) { r.RequestID = "" },
		func(r *pluginapi.RequestInterceptRequest) { r.Stream = false },
		func(r *pluginapi.RequestInterceptRequest) { r.Model = "" },
		func(r *pluginapi.RequestInterceptRequest) { r.SourceFormat = "openai" },
		func(r *pluginapi.RequestInterceptRequest) { r.Metadata = nil },
		func(r *pluginapi.RequestInterceptRequest) { r.Headers.Del("Upgrade") },
		func(r *pluginapi.RequestInterceptRequest) { r.Headers.Set(HeaderRequest, b64(6)) },
		func(r *pluginapi.RequestInterceptRequest) { r.Headers.Set(HeaderWSConnection, "not-a-token") },
		func(r *pluginapi.RequestInterceptRequest) { r.Headers.Del(HeaderWSConnection) },
	} {
		r := f.webSocketBefore(pick)
		modify(&r)
		f.alloc.claim = func(WebSocketClaim) (string, string, error) {
			t.Fatal("invalid execution reached Gateway")
			return "", "", nil
		}
		if resp := f.plugin.claimWebSocket(r); !resp.Terminate || resp.StatusCode != 503 {
			t.Fatal("invalid WebSocket execution accepted")
		}
	}
	f.alloc.claim = nil
	if !f.plugin.claimWebSocket(f.webSocketBefore(pick)).Terminate {
		t.Fatal("failed claim accepted")
	}
}

func TestWebSocketPickBoundToNativeClaim(t *testing.T) {
	f := newFixture(t, 2)
	pick := f.webSocketRequest(false)
	request := f.webSocketBefore(pick)
	token, groups := b64(7), groupsHeader(groupLayer(testGroupA, f.ids["b"]))
	f.alloc.claim = func(claim WebSocketClaim) (string, string, error) {
		if claim.Generate || claim.RequestID != testWSRequestID || claim.Model != pick.Model || claim.UserID != testUser ||
			claim.ConnectionID != b64(5) || claim.Affinity != b64(1) {
			t.Fatal("claim identity changed")
		}
		return token, groups, nil
	}
	assertRejected := func(name string, attempt pluginapi.SchedulerPickRequest) {
		t.Helper()
		if _, err := f.plugin.Pick(t.Context(), attempt); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	headers := http.Header(pick.Options.Headers)
	headers.Set(HeaderRequest, token)
	headers.Set(HeaderGroups, groups)
	assertRejected("absent claim", pick)
	for range 2 {
		resp := f.plugin.claimWebSocket(request)
		if resp.Terminate || resp.Headers.Get(HeaderRequest) != token || resp.Headers.Get(HeaderGroups) != groups {
			t.Fatal("claim was not idempotent")
		}
	}
	for name, modify := range map[string]func(*pluginapi.SchedulerPickRequest){
		"groups":   func(r *pluginapi.SchedulerPickRequest) { http.Header(r.Options.Headers).Del(HeaderGroups) },
		"identity": func(r *pluginapi.SchedulerPickRequest) { http.Header(r.Options.Headers).Set(HeaderUser, testOtherUser) },
		"affinity": func(r *pluginapi.SchedulerPickRequest) { http.Header(r.Options.Headers).Set(HeaderAffinity, b64(6)) },
		"connection": func(r *pluginapi.SchedulerPickRequest) {
			http.Header(r.Options.Headers).Set(HeaderWSConnection, b64(6))
		},
		"HTTP": func(r *pluginapi.SchedulerPickRequest) {
			h := http.Header(r.Options.Headers)
			h.Del("Upgrade")
			h.Del(HeaderWSConnection)
		},
		"model":    func(r *pluginapi.SchedulerPickRequest) { r.Model = "other" },
		"stream":   func(r *pluginapi.SchedulerPickRequest) { r.Stream = false },
		"request":  func(r *pluginapi.SchedulerPickRequest) { r.Options.Metadata["request_id"] = testOtherUser },
		"generate": func(r *pluginapi.SchedulerPickRequest) { r.Options.Metadata[metadataGenerate] = true },
		"provider": func(r *pluginapi.SchedulerPickRequest) { r.Candidates[0].Provider = ProviderClaude },
		"api_key":  func(r *pluginapi.SchedulerPickRequest) { r.Candidates[0].Attributes["auth_kind"] = "api_key" },
		"base_url": func(r *pluginapi.SchedulerPickRequest) {
			r.Candidates[0].Attributes["base_url"] = "https://example.org"
		},
		"malformed":  func(r *pluginapi.SchedulerPickRequest) { r.Candidates[0].Attributes["websockets"] = "invalid" },
		"conversion": func(r *pluginapi.SchedulerPickRequest) { r.Candidates[0].Attributes["http_to_websockets"] = "true" },
	} {
		trial := f.webSocketRequest(false)
		trial.Options.Headers = headers.Clone()
		modify(&trial)
		assertRejected(name, trial)
	}
	if len(f.alloc.reports) != 0 {
		t.Fatal("invalid claim produced an allocation")
	}
	if authID, err := f.plugin.Pick(t.Context(), pick); err != nil || authID != "b" || f.active("b") != 1 {
		t.Fatalf("funding scope lost: %q %v", authID, err)
	}
	assertRejected("second pick", pick)
	f.plugin.Complete(testWSRequestID, pluginapi.RequestCompletionSucceeded)
	assertRejected("completed pick", pick)
	if f.active("b") != 0 || len(f.alloc.reports) != 1 || f.alloc.reports[0].Token != token {
		t.Fatal("prewarm held a slot or was attributed incorrectly")
	}
}

func TestWebSocketManagement(t *testing.T) {
	const path = managementPrefix + "upstream-accounts/websocket"
	f := newFixture(t, 1)
	query := url.Values{"id": {f.ids["a"]}}
	ok := `{"enabled":true}`
	for _, body := range []string{"{}", `{"enabled":null}`, `{"enabled":"true"}`, `{"enabled":true,"enabled":false}`, `{"enabled":true,"name":"x"}`, strings.Repeat(" ", maxStatusRequestBytes) + ok} {
		if status, _, _ := f.manage(http.MethodPut, path, query, body); status != 400 {
			t.Fatalf("invalid management body answered %d", status)
		}
	}
	if status, _, _ := f.manage(http.MethodPut, path, nil, ok); status != 404 {
		t.Fatal("missing id accepted")
	}
	f.host.entries[0].AccountType = "api_key"
	if status, _, _ := f.manage(http.MethodPut, path, query, ok); status != 409 {
		t.Fatal("API key accepted")
	}
	f.host.entries[0].AccountType = "oauth"
	f.plugin.cpaManagement = func(_ context.Context, method, endpoint string, q url.Values, body []byte) (int, []byte, error) {
		if f.plugin.credentialMu.TryLock() {
			f.plugin.credentialMu.Unlock()
			t.Fatal("the credential can be replaced during a WebSocket patch")
		}
		fields, err := decodeObject(body, "name", "websockets", "http_to_websockets")
		if method != http.MethodPatch || endpoint != "/v0/management/auth-files/fields" || len(q) != 0 || err != nil ||
			string(fields["name"]) != `"a"` || string(fields["websockets"]) != "true" || string(fields["http_to_websockets"]) != "false" {
			t.Fatal("unexpected credential patch")
		}
		return 200, []byte(`{"status":"ok"}`), nil
	}
	if status, _, _ := f.manage(http.MethodPut, path, query, ok); status != 200 {
		t.Fatalf("credential patch status %d", status)
	}
	f.mustPick(pickOptions{})
	if status, _, _ := f.manage(http.MethodPut, path, query, ok); status != 409 {
		t.Fatal("changed an active credential")
	}
}

func TestWebSocketCapabilityProbe(t *testing.T) {
	f := newFixture(t, 1)
	check := func(want int, ready string) {
		t.Helper()
		status, fields, raw := f.manage(http.MethodGet, managementPrefix+"upstream-accounts/websocket", nil, "")
		if status != want || string(fields["ready"]) != ready {
			t.Fatalf("unexpected capability probe: %d %s", status, raw)
		}
	}
	check(200, "false")
	f.host.entries[0].Websockets = true
	check(200, "true")
	f.host.entries[0].AccountType = "api_key"
	check(200, "false")
	f.host.entries = nil
	check(200, "false")
	f.host.listErr = ErrUnavailable
	check(503, "")
	f.host.listErr = nil
	f.plugin.wsCredentialMu.Lock()
	defer f.plugin.wsCredentialMu.Unlock()
	check(503, "")
}

// The scheduler can be working from a candidate list older than the
// management change. A stale selection must not let CPA fall back to POST.
func TestWebSocketRecheckCredentialAfterSelection(t *testing.T) {
	for _, tc := range []struct {
		scenario        string
		status, reports int
	}{
		{"disabled", 426, 0}, {"mixed", 426, 0}, {"candidate_false", 426, 0}, {"candidate_missing", 426, 0},
		{"removed", 503, 1}, {"updating", 503, 1}, {"wrong_claim", 503, 0}, {"denied", 503, 1},
		{"busy", 429, 1}, {"egress_failure", 503, 1},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			f := newFixture(t, 1)
			pick := f.webSocketRequest(true)
			f.alloc.claim = func(WebSocketClaim) (string, string, error) { return b64(8), "", nil }
			resp := f.plugin.claimWebSocket(f.webSocketBefore(pick))
			if resp.Terminate {
				t.Fatal("claim failed")
			}
			http.Header(pick.Options.Headers).Set(HeaderRequest, resp.Headers.Get(HeaderRequest))
			switch tc.scenario {
			case "candidate_false":
				pick.Candidates[0].Attributes["websockets"] = "false"
			case "candidate_missing":
				delete(pick.Candidates[0].Attributes, "websockets")
			case "wrong_claim", "denied", "busy", "egress_failure":
				// These failures must take precedence over transport hints.
				pick.Candidates[0].Attributes["websockets"] = "false"
				switch tc.scenario {
				case "wrong_claim":
					pick.Options.Metadata["request_id"] = testOtherUser
				case "denied":
					f.alloc.permitted = map[string]map[string]bool{testUser: {}}
				case "busy":
					f.alloc.exhausted[f.ids["a"]] = true
				case "egress_failure":
					f.alloc.egressErr = map[string]error{f.ids["a"]: ErrUnavailable}
				}
			}
			f.alloc.beforeSelect = func() {
				switch tc.scenario {
				case "disabled":
					f.host.entries[0].Websockets = false
				case "removed":
					f.host.entries[0].ID = "replacement"
				case "updating":
					f.plugin.wsCredentialMu.Lock()
					t.Cleanup(f.plugin.wsCredentialMu.Unlock)
				case "mixed":
					f.host.addCodex("b", "acct-b", f.clock)
				}
			}
			raw, _ := json.Marshal(pick)
			var env envelope
			if err := json.Unmarshal(f.plugin.handlePick(raw), &env); err != nil {
				t.Fatal(err)
			}
			if tc.status == 426 {
				var got pluginapi.SchedulerPickResponse
				if !env.OK || json.Unmarshal(env.Result, &got) != nil || !got.Handled || !got.Reject ||
					got.RejectHTTPStatus != 426 || got.RejectCode != "responses_websocket_unsupported" || got.AuthID != "" {
					t.Fatalf("expected explicit 426 rejection, got %+v", got)
				}
			} else if env.OK || env.Error == nil || env.Error.HTTPStatus != tc.status {
				t.Fatalf("expected ordinary error %d, got %+v", tc.status, env)
			}
			if f.active("a") != 0 || len(f.alloc.reports) != tc.reports || tc.reports == 1 && f.alloc.reports[0].AccountID != "" {
				t.Fatal("unexpected allocation report or slot leak")
			}
		})
	}
}
