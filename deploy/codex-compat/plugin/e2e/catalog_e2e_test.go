//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

// The Gateway's reviewed catalog combines models embedded in CPA with models
// that CPA registers after querying the account's provider catalog.
var embeddedReviewedAntigravityModels = []string{
	"gemini-3-flash", "gemini-3.1-flash-lite", "gemini-3.5-flash-lite",
	"gemini-3.8-flash-high", "gemini-3.8-flash-tiered", "gemini-4-argon-high",
	"gemini-4-carbon-high", "gemini-4-hydrogen-xhigh", "gemini-4-neon-xhigh",
}

var discoveredReviewedAntigravityModels = []string{
	"gemini-3.1-pro-low", "gemini-3.6-flash-high", "gemini-3.7-flash", "gemini-4-argon", "gemini-pro-agent",
}

// TestAntigravityModelCatalog checks that the oauth-excluded-models rule of
// the deployment confines an Antigravity account to the reviewed models. The
// catalog is the one shipped in the image, so a CPA upgrade that adds an
// Antigravity model fails here until the model is reviewed or excluded.
func TestAntigravityModelCatalog(t *testing.T) {
	h := newHarness(t)
	h.addAccount("a", nil)
	c := h.addClaudeAccount("c", "0c1a0de000000001")
	h.start()
	reviewed := append(append([]string{}, embeddedReviewedAntigravityModels...), discoveredReviewedAntigravityModels...)
	sort.Strings(reviewed)

	// The local catalog supplies the initial model definitions.
	status, body := h.management(http.MethodGet, "/v0/management/model-definitions/antigravity", managementKey, "")
	catalog := modelIDs(t, body)
	if status != http.StatusOK || len(catalog) == 0 {
		t.Fatalf("static catalog: %d %s", status, body)
	}
	for _, id := range embeddedReviewedAntigravityModels {
		if !contains(catalog, id) {
			t.Fatalf("CPA no longer embeds the reviewed model %s: %v", id, catalog)
		}
	}
	// Without another provider's model in the catalog the rule would be
	// untested; the shared one is also in CPA's Claude catalog.
	const shared = "claude-sonnet-4-6"
	if !contains(catalog, shared) || len(catalog) <= len(embeddedReviewedAntigravityModels) {
		t.Fatalf("the catalog has nothing to exclude: %v", catalog)
	}

	// Google reports the local catalog, the discovered models, and
	// additional models routed through other providers.
	h.stop()
	g := h.addAntigravityAccount("g", "0a71a61a00000001")
	const opus, sonnet = "claude-opus-5-6", "claude-sonnet-5-6"
	reported := append(append([]string{}, catalog...), discoveredReviewedAntigravityModels...)
	reported = append(reported, "claude-opus-5-5", opus, sonnet, model)
	h.provider.mu.Lock()
	h.provider.discovered = reported
	h.provider.mu.Unlock()
	h.start()

	listing := "/v0/management/auth-files/models?name=" + h.files["g"]
	var registered []string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if status, body = h.management(http.MethodGet, listing, managementKey, ""); status == http.StatusOK {
			if registered = modelIDs(t, body); len(registered) >= len(reviewed) {
				break
			}
		}
	}
	sort.Strings(registered)
	if strings.Join(registered, ",") != strings.Join(reviewed, ",") {
		t.Fatalf("the Antigravity account registered %v, want %v", registered, reviewed)
	}

	// CPA discovered the models itself, with the account's token, through the
	// route written into the credential.
	discoveries := 0
	for _, seen := range h.provider.seen() {
		if seen.Host != antigravityHost {
			continue
		}
		discoveries++
		if seen.Via != "global" || seen.Bearer != g.token || seen.Path != "/v1internal:fetchAvailableModels" {
			t.Fatalf("model discovery: %+v", seen)
		}
	}
	if discoveries == 0 {
		t.Fatal("CPA did not discover the account's models")
	}

	// Verify the embedded Claude IDs on both the account and the data plane.
	claudeModels := []string{shared, opus, sonnet}
	var listed, claude []string
	h.eventually("Claude models on the account and /v1/models", func() bool {
		status, body := h.management(http.MethodGet, "/v0/management/auth-files/models?name="+h.files["c"], managementKey, "")
		if status != http.StatusOK {
			return false
		}
		claude = modelIDs(t, body)
		status, body = h.management(http.MethodGet, "/v1/models", internalKey, "")
		listed = modelIDs(t, body)
		for _, id := range claudeModels {
			if !contains(claude, id) || !contains(listed, id) {
				return false
			}
		}
		return status == http.StatusOK
	})
	for _, id := range reviewed {
		if !contains(listed, id) {
			t.Fatalf("%s is not listed: %v", id, listed)
		}
	}
	status, body = h.management(http.MethodGet, "/v0/management/auth-files/models?name="+h.files["a"], managementKey, "")
	codex := modelIDs(t, body)
	if status != http.StatusOK || !contains(codex, model) {
		t.Fatalf("the Codex account's models: %d %s", status, body)
	}
	// CPA can synthesize family IDs that the provider never reported.
	for _, id := range listed {
		if !contains(reviewed, id) && !contains(claude, id) && !contains(codex, id) {
			t.Fatalf("unexpected model %s in /v1/models", id)
		}
	}

	// Even when Google reports these IDs, only the Claude account should
	// serve them, with the requested ID intact on the upstream request.
	for _, id := range claudeModels {
		h.resetObservations()
		r := h.do(call{path: "/v1/messages", body: `{"model":"` + id + `","max_tokens":16,"stream":false,"messages":[{"role":"user","content":"hi"}]}`})
		if r.status != http.StatusOK {
			t.Fatalf("%s returned HTTP %d", id, r.status)
		}
		served := false
		for _, seen := range h.provider.seen() {
			if seen.Host == antigravityHost && seen.Path == "/v1internal:fetchAvailableModels" {
				continue
			}
			if seen.Host != "api.anthropic.com" || seen.Path != "/v1/messages" || seen.Bearer != c.token || seen.Model != id {
				t.Fatalf("%s reached the wrong account, endpoint or model (%s%s, %q)", id, seen.Host, seen.Path, seen.Model)
			}
			served = true
		}
		if !served {
			t.Fatalf("%s never reached the Claude provider", id)
		}
		h.gateway.mu.Lock()
		actions, namespaces := append([]string(nil), h.gateway.calls...), append([]string(nil), h.gateway.namespaces...)
		h.gateway.mu.Unlock()
		for i, namespace := range namespaces {
			// Routes are resolved through one endpoint for every provider.
			if actions[i] != "resolve-egress" && namespace != "anthropic-accounts" {
				t.Fatalf("%s allocation used the %s callbacks", id, namespace)
			}
		}
		if reports := h.gateway.reportsFor(r.token); len(reports) == 0 || reports[len(reports)-1].AccountID != c.id {
			t.Fatalf("%s was not attributed to the Claude account", id)
		}
	}
}

// modelIDs decodes the identifiers of a model listing: {"models":[{"id":..}]}
// from the management API or {"data":[{"id":..}]} from the data plane.
func modelIDs(t *testing.T, body string) []string {
	t.Helper()
	var listing struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(body), &listing) != nil {
		return nil
	}
	ids := make([]string, 0, len(listing.Models)+len(listing.Data))
	for _, entry := range append(listing.Models, listing.Data...) {
		ids = append(ids, entry.ID)
	}
	return ids
}
