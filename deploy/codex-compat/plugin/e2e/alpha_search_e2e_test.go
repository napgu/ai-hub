//go:build e2e

package e2e

import (
	"net/http"
	"strings"
	"testing"
)

// Standalone Alpha Search uses CPA's credential-policy selector directly.
// Verify the real host delivers the authenticated headers to the plugin and
// that each allocation ends with the Gateway's management acknowledgement.
func TestAlphaSearch(t *testing.T) {
	h := newHarness(t)
	a := h.addAccount("a", nil)
	h.gateway.limits[a.id] = 1
	h.gateway.routes[a.id] = h.route("search", "secret")
	h.start()

	const base = "/v0/management/gateway/upstream-accounts/alpha-search"
	if status, body := h.management(http.MethodGet, base, managementKey, ""); status != http.StatusOK || !strings.Contains(body, "alpha_search_v1") {
		t.Fatalf("capability: %d %s", status, body)
	}
	search := call{path: "/v1/alpha/search", body: `{"id":"search-id","model":"` + model + `","commands":{"search_query":[{"q":"test"}]}}`}
	if r := h.do(search); r.status < 400 || len(h.provider.seen()) != 0 {
		t.Fatalf("unmarked search: %d", r.status)
	}
	search.headers = map[string]string{"X-Codex-Gateway-Alpha-Search": "1", "Session-Id": "search-session"}
	search.groups = groups(groupLayer(groupA, a.id))
	first := h.do(search)
	if first.status != http.StatusOK || !strings.Contains(first.body, "search result") {
		t.Fatalf("search: %d %s", first.status, first.body)
	}
	calls := h.provider.seen()
	if len(calls) != 1 || calls[0].Via != "account-egress" || calls[0].Path != "/backend-api/codex/alpha/search" || calls[0].Bearer != a.token {
		t.Fatal("search was not executed through the selected account's egress")
	}
	for header := range calls[0].Headers {
		if strings.HasPrefix(strings.ToLower(header), "x-codex-gateway-") {
			t.Fatalf("search leaked internal header %s", header)
		}
	}
	reports := h.gateway.reportsFor(first.token)
	if len(reports) != 1 || reports[0].AccountID != a.id || reports[0].ConversationHash == "" {
		t.Fatalf("missing attribution: %+v", reports)
	}
	complete := func(r result, key string) int {
		status, _ := h.management(http.MethodPost, base+"/complete", key, `{"token":"`+r.token+`"}`)
		return status
	}
	if status := complete(first, internalKey); status != http.StatusUnauthorized {
		t.Fatalf("data plane could release a dispatch: %d", status)
	}
	search.affinity = 2
	blocked := h.do(search)
	if blocked.status < 400 || len(h.provider.seen()) != 1 {
		t.Fatalf("another key shared the search slot: %d", blocked.status)
	}
	for _, r := range []result{blocked, first, first} {
		if status := complete(r, managementKey); status != http.StatusOK {
			t.Fatalf("complete: %d", status)
		}
	}
	next := h.do(search)
	other := h.gateway.reportsFor(next.token)
	if next.status != http.StatusOK || len(other) != 1 || other[0].ConversationHash == reports[0].ConversationHash {
		t.Fatalf("different caller after release: %d %+v", next.status, other)
	}
	if status := complete(next, managementKey); status != http.StatusOK {
		t.Fatalf("complete: %d", status)
	}
	// The search session should share the same caller-scoped slot with
	// Responses, including a hold the model request established earlier.
	turn := h.do(call{session: "search-session"})
	turnReports := h.gateway.reportsFor(turn.token)
	if turn.status != http.StatusOK || len(turnReports) != 1 || turnReports[0].ConversationHash != reports[0].ConversationHash {
		t.Fatalf("search scope differs from Responses: %d %+v", turn.status, turnReports)
	}
	search.affinity = 1
	current := h.do(search)
	if current.status != http.StatusOK || complete(current, managementKey) != http.StatusOK {
		t.Fatalf("search failed within a held conversation: %d", current.status)
	}
}
