package gatewayplugin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const searchManagement = managementPrefix + "upstream-accounts/alpha-search"

func TestAlphaSearchSession(t *testing.T) {
	headers := http.Header{"Session-Id": {"parent"}, "Thread-Id": {"child"}, "X-Session-Id": {"search-id"}}
	scope, session, parent := searchIdentity(b64(1), headers)
	if scope == "" || session != "codex:child" || parent != "codex:parent" {
		t.Fatalf("wrong search hierarchy: %q, %q", session, parent)
	}
	headers = http.Header{"X-Session-Id": {strings.Repeat("s", maxSessionIDLength)}}
	_, first, _ := searchIdentity(b64(1), headers)
	headers.Set("X-Session-Id", strings.Repeat("t", maxSessionIDLength))
	_, second, _ := searchIdentity(b64(1), headers)
	if !validSessionID(first) || !validSessionID(second) || first == second {
		t.Fatal("distinct maximum-length ids must remain distinct, bounded sessions")
	}
}

func (f *fixture) authenticateSearch(path string, headers http.Header) bool {
	f.t.Helper()
	raw, err := json.Marshal(pluginapi.FrontendAuthRequest{Method: http.MethodPost, Path: path, Headers: headers})
	if err != nil {
		f.t.Fatal(err)
	}
	var env envelope
	var response pluginapi.FrontendAuthResponse
	if json.Unmarshal(f.plugin.handleFrontendAuth(raw), &env) != nil || !env.OK || json.Unmarshal(env.Result, &response) != nil {
		f.t.Fatal("malformed frontend authentication response")
	}
	return response.Authenticated
}

func (f *fixture) searchRequest(o pickOptions) pluginapi.SchedulerPickRequest {
	f.t.Helper()
	request := f.request(o)
	request.Options.Metadata = nil // CPA's standalone selection lacks execution metadata.
	headers := http.Header(request.Options.Headers)
	headers.Set("Authorization", "Bearer "+testInternalKey)
	headers.Set(HeaderAlphaSearch, "1")
	if !f.authenticateSearch("/v1/alpha/search", headers) {
		f.t.Fatal("Gateway search rejected")
	}
	headers.Set("X-Session-Id", "same-search-id")
	return request
}

func (f *fixture) finishSearch(token string) {
	f.t.Helper()
	status, _, body := f.manage(http.MethodPost, searchManagement+"/complete", nil, `{"token":"`+token+`"}`)
	if status != http.StatusOK || body != `{"status":"ok"}` {
		f.t.Fatalf("unexpected completion: %d %s", status, body)
	}
}

func TestAlphaSearchRequiresAuthenticatedDispatch(t *testing.T) {
	f := newFixture(t, 1)
	request := f.request(pickOptions{})
	headers := http.Header(request.Options.Headers)
	headers.Set("Authorization", "Bearer "+testInternalKey)
	if f.authenticateSearch("/v1/alpha/search", headers) {
		t.Fatal("accepted search without its marker")
	}
	headers.Set(HeaderAlphaSearch, "1")
	if f.authenticateSearch("/v1/responses", headers) {
		t.Fatal("accepted search marker on a generation")
	}
	badMarker := headers.Clone()
	badMarker.Set(HeaderAlphaSearch, "2")
	if f.authenticateSearch("/v1/alpha/search", badMarker) {
		t.Fatal("accepted an unknown search marker")
	}
	for _, name := range []string{HeaderAlphaSearch, HeaderUser, HeaderRequest, HeaderAffinity, "Authorization"} {
		bad := headers.Clone()
		bad.Add(name, bad.Get(name))
		if f.authenticateSearch("/v1/alpha/search", bad) {
			t.Fatalf("accepted duplicate %s", name)
		}
		bad.Del(name)
		if f.authenticateSearch("/v1/alpha/search", bad) {
			t.Fatalf("accepted missing %s", name)
		}
	}
	if !f.authenticateSearch("/v1/alpha/search", headers) || f.authenticateSearch("/v1/alpha/search", headers) {
		t.Fatal("search dispatch was not unique")
	}
	ordinary := f.request(pickOptions{})
	delete(ordinary.Options.Metadata, metadataCallerScope)
	if _, err := f.plugin.Pick(context.Background(), ordinary); !errors.Is(err, ErrUnavailable) {
		t.Fatal("a generation without a caller scope was admitted")
	}
}

func TestAlphaSearchManagementAndIsolation(t *testing.T) {
	f := newFixture(t, 2)
	if status, _, body := f.manage(http.MethodGet, searchManagement, nil, ""); status != http.StatusOK || body != `{"protocol":"alpha_search_v1"}` {
		t.Fatalf("capability: %d %s", status, body)
	}
	if status, _, _ := f.manage(http.MethodGet, managementPrefix+"anthropic-accounts/alpha-search", nil, ""); status != http.StatusNotFound {
		t.Fatal("search advertised for another provider")
	}
	for _, raw := range []string{`{}`, `{"token":"bad"}`, `{"token":"` + b64(1) + `","token":"` + b64(1) + `"}`, `{"token":"` + b64(1) + `","other":null}`} {
		if status, _, _ := f.manage(http.MethodPost, searchManagement+"/complete", nil, raw); status != http.StatusBadRequest {
			t.Fatalf("invalid completion %s returned %d", raw, status)
		}
	}

	// Even with no CPA caller metadata, sharing the search id across keys
	// must not merge bindings, holds or attribution.
	f.alloc.prefer = []string{f.ids["a"]}
	first := f.searchRequest(pickOptions{token: b64(1), affinity: 1, groups: groupsHeader(groupLayer(testGroupA, f.ids["b"]))})
	if name, err := f.plugin.Pick(context.Background(), first); name != "b" || err != nil {
		t.Fatalf("scoped search: %q %v", name, err)
	}
	next := f.searchRequest(pickOptions{token: b64(2), affinity: 2})
	if name, err := f.plugin.Pick(context.Background(), next); name != "a" || err != nil {
		t.Fatalf("other search: %q %v", name, err)
	}
	if got := f.alloc.reports; len(got) != 2 || got[0].ConversationHash == "" || got[0].ConversationHash == got[1].ConversationHash {
		t.Fatal("search hashes were not caller scoped")
	}
	f.finishSearch(b64(1))
	f.finishSearch(b64(1))
	if f.active("b") != 0 || f.active("a") != 1 {
		t.Fatal("duplicate completion released another dispatch or kept a hold")
	}
	f.finishSearch(b64(2))
	f.mustPick(pickOptions{token: b64(3), only: []string{"a"}})
	f.finishSearch(b64(3))
	if f.active("a") != 1 {
		t.Fatal("search completion released a generation")
	}
}

func TestAlphaSearchReleaseOnCancellationAndLostCompletion(t *testing.T) {
	f := newFixture(t, 1)
	request := f.searchRequest(pickOptions{token: b64(1)})
	f.alloc.beforeSelect = func() { f.finishSearch(b64(1)) }
	if _, err := f.plugin.Pick(context.Background(), request); !errors.Is(err, ErrUnavailable) || f.active("a") != 0 {
		t.Fatalf("late selection survived cancellation: %v", err)
	}
	f.alloc.beforeSelect = nil
	if _, err := f.plugin.Pick(context.Background(), f.searchRequest(pickOptions{token: b64(2)})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pick(pickOptions{}); !errors.Is(err, ErrConcurrency) {
		t.Fatalf("in-flight search let another conversation in: %v", err)
	}
	f.advance(searchLeaseTTL + time.Second)
	f.mustPick(pickOptions{})
}
