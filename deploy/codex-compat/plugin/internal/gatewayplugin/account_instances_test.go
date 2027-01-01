package gatewayplugin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func deleteInstance(t *testing.T, f *fixture, provider, id string) {
	t.Helper()
	if err := f.plugin.control.SetEnabled(id, false); err != nil {
		t.Fatal(err)
	}
	if status, _, body := f.manage(http.MethodDelete, facadePath(gatewayProvider(provider), "accounts"), url.Values{"id": {id}}, "{}"); status != http.StatusOK {
		t.Fatalf("delete %s: %d %s", id, status, body)
	}
}

func TestDeleteAndReimportCreatesIndependentCodexAccount(t *testing.T) {
	f := newFixture(t, 2)
	previous := f.ids["a"]
	f.host.addCodex("duplicate", "acct-a", f.clock.Add(-time.Hour))
	cpa := newFakeCPAManagement(f)
	deleteInstance(t, f, ProviderCodex, previous)
	if calls := cpa.seen("DELETE /v0/management/auth-files"); len(calls) != 2 || !strings.HasSuffix(calls[0], "name=duplicate") ||
		f.host.has("a") || f.host.has("duplicate") || !f.host.has("b") {
		t.Fatalf("wrong credential set after deletion: %v", calls)
	}

	// A late snapshot or a restored old credential cannot revive the account,
	// even if CPA ranks that duplicate ahead of the next import.
	f.host.addCodex("duplicate", "acct-a", f.clock.Add(time.Hour))
	f.build()
	if accounts, err := f.plugin.inventory.All(); err != nil || len(accounts) != 1 || accounts[0].ID != f.ids["b"] {
		t.Fatalf("unregistered copy after restart: %+v %v", accounts, err)
	}
	cpa = newFakeCPAManagement(f)
	cpa.onRefresh = func(_ string, document map[string]any) {
		document["id_token"] = fakeIDToken("acct-a")
	}
	status, fields, body := f.manage(http.MethodPost, facadePath("codex", "credentials"), nil,
		`{"refresh_token":"test-refresh","registration_id":"`+testRegistration+`"}`)
	var id string
	if status != http.StatusOK || json.Unmarshal(fields["account_id"], &id) != nil || !validAccountID(id) || id == previous ||
		len(f.alloc.registered) != 1 || f.alloc.registered[0] != testRegistration+"="+id {
		t.Fatalf("reimport %d %s, registration %v", status, body, f.alloc.registered)
	}
	f.build()
	newFakeCPAManagement(f)
	account, found, err := f.plugin.inventory.Find(ProviderCodex, id)
	if err != nil || !found || !strings.HasPrefix(account.Name, "codex-import-") || f.plugin.control.Blocked(id) || !f.plugin.control.Blocked(previous) {
		t.Fatalf("new identity after restart: %+v %v", account, err)
	}
	if name := f.mustPick(pickOptions{only: []string{"duplicate", account.Name}}); name != account.Name || f.alloc.lastReport(t).AccountID != id {
		t.Fatalf("the new account was not used for attribution: %s", name)
	}
	query := url.Values{"id": {id}}
	f.plugin.observeCredential = func(_ context.Context, account Account) (credentialObservation, error) {
		return credentialObservation{Quota: signalSnapshot{ObservedAt: f.clock, Signals: codexSignals()}}, nil
	}
	if _, status, reason := f.plugin.observeCodexQuota(query, []byte(rpcBody)); status != 0 {
		t.Fatalf("replacement quota: %d %s", status, reason)
	}
	if status, _, body := f.manage(http.MethodGet, managementPrefix+"upstream-accounts/error-identity", query, ""); status != http.StatusOK {
		t.Fatalf("replacement error identity: %d %s", status, body)
	}
	if status, _, _ := f.manage(http.MethodPut, managementPrefix+"upstream-accounts/status", url.Values{"id": {previous}}, `{"enabled":true}`); status != http.StatusNotFound {
		t.Fatalf("old ID could be enabled: %d", status)
	}
}

func TestInstanceRotationAcrossProviders(t *testing.T) {
	for provider, doc := range map[string]map[string]any{
		ProviderCodex:       seatDocument("team", "alice", "alice@example.com"),
		ProviderClaude:      {"account_uuid": testGroupA, "organization_uuid": testGroupB},
		ProviderAntigravity: {"email": "alice@example.com"},
	} {
		t.Run(provider, func(t *testing.T) {
			f := newFixture(t, 0)
			seen := map[string]bool{}
			for i := 0; i < 3; i++ {
				f.build()
				newFakeCPAManagement(f)
				file := "login.json"
				f.host.addEntry(file, provider, doc, f.clock)
				// Legacy registration without a Gateway callback still rotates.
				id, err := f.plugin.completeCredential(t.Context(), provider, file, "", nil)
				if err != nil || !validAccountID(id) || seen[id] || f.plugin.control.Blocked(id) {
					t.Fatalf("cycle %d, new account %s, %v", i, id, err)
				}
				seen[id] = true
				again, err := f.plugin.completeCredential(t.Context(), provider, file, testRegistration, map[string]bool{file: true})
				if err != nil || again != id {
					t.Fatalf("live reauthorization changed %s to %s: %v", id, again, err)
				}
				deleteInstance(t, f, provider, id)
			}
		})
	}
}

type instanceAllocator struct {
	Allocator
	calls []string
	next  error
}

func (a *instanceAllocator) RegisterEgress(_ context.Context, _, registration, id string) error {
	a.calls = append(a.calls, registration+"="+id)
	if len(a.calls) == 1 {
		return &RegistrationRefusedError{Code: retiredAccountCode}
	}
	return a.next
}

func TestLegacyRetiredIDRetriesOnlyOnce(t *testing.T) {
	for name, next := range map[string]error{
		"success":       nil,
		"unavailable":   ErrUnavailable,
		"limit":         &RegistrationRefusedError{Code: "provider_limit_reached"},
		"retired again": &RegistrationRefusedError{Code: retiredAccountCode},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, 0)
			newFakeCPAManagement(f)
			old := f.host.addCodex("new-login", "legacy", f.clock)
			if err := f.plugin.control.SetEnabled(old, false); err != nil {
				t.Fatal(err)
			}
			alloc := &instanceAllocator{Allocator: f.alloc, next: next}
			f.plugin.alloc = alloc
			got, err := f.plugin.completeCredential(t.Context(), ProviderCodex, "new-login", testRegistration, nil)
			if len(alloc.calls) != 2 || alloc.calls[0] != testRegistration+"="+old {
				t.Fatalf("registration attempts %v", alloc.calls)
			}
			replacement := strings.TrimPrefix(alloc.calls[1], testRegistration+"=")
			if replacement == old || !validAccountID(replacement) {
				t.Fatalf("invalid replacement %v", alloc.calls)
			}
			f.build()
			if next == nil {
				if err != nil || got != replacement || f.plugin.control.Blocked(got) {
					t.Fatalf("replacement %s, %v", got, err)
				}
				if _, found, err := f.plugin.inventory.Find(ProviderCodex, replacement); err != nil || !found {
					t.Fatalf("replacement lost on restart: %v", err)
				}
				return
			}
			if got != "" || err == nil {
				t.Fatalf("failed registration was accepted: %s %v", got, err)
			}
			if list, err := f.plugin.inventory.All(); err != nil || len(list) != 0 {
				t.Fatalf("failed registration became routable: %+v %v", list, err)
			}
			if next == ErrUnavailable {
				if again, err := f.plugin.completeCredential(t.Context(), ProviderCodex, "new-login", testRegistration, nil); err != nil || again != replacement {
					t.Fatalf("lost pending ID on retry: %s %v", again, err)
				}
			} else if f.host.has("new-login") {
				t.Fatal("a refused credential survived")
			}
		})
	}
}

func TestConcurrentRegistrationsShareOneNewInstance(t *testing.T) {
	f := newFixture(t, 1)
	newFakeCPAManagement(f)
	deleteInstance(t, f, ProviderCodex, f.ids["a"])
	f.host.addCodex("new-login", "acct-a", f.clock)
	var group sync.WaitGroup
	for range 6 {
		group.Go(func() {
			if _, err := f.plugin.completeCredential(t.Context(), ProviderCodex, "new-login", testRegistration, nil); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if len(f.alloc.registered) != 6 {
		t.Fatalf("not all attempts were registered: %v", f.alloc.registered)
	}
	for _, result := range f.alloc.registered {
		if result != f.alloc.registered[0] || result == testRegistration+"="+f.ids["a"] {
			t.Fatalf("different instances for one login: %v", f.alloc.registered)
		}
	}
}

func TestRefusalUsesCurrentInstanceInsteadOfLoginSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		confirmed, duplicate bool
	}{
		{"pending replacement after login started", false, false},
		{"another login already confirmed the same file", true, false},
		{"confirmed file is no longer canonical", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, 1)
			newFakeCPAManagement(f)
			deleteInstance(t, f, ProviderCodex, f.ids["a"])
			f.host.addCodex("a", "acct-a", f.clock)
			replacement := f.plugin.inventory.instance(ProviderCodex, f.ids["a"]).ID
			// A login started before deletion saw the old file. Two logins
			// started after deletion both saw no file, but one finished first.
			existing := map[string]bool{"a": !tc.confirmed}
			if tc.confirmed {
				id, err := f.plugin.completeCredential(t.Context(), ProviderCodex, "a", testRegistration, nil)
				if err != nil || id != replacement {
					t.Fatalf("first login: %s %v", id, err)
				}
			}
			if tc.duplicate {
				f.host.addCodex("newer", "acct-a", f.clock.Add(time.Minute))
				if id, err := f.plugin.completeCredential(t.Context(), ProviderCodex, "newer", testRegistration, nil); err != nil || id != replacement {
					t.Fatalf("second credential: %s %v", id, err)
				}
			}
			f.host.setProxy("idx-a", testRouteA, f.clock)
			f.alloc.registerErr = &RegistrationRefusedError{Code: "account_owned_elsewhere"}
			f.alloc.routes = map[string]Egress{replacement: {ProxyURL: testRouteA2, Revision: "r2"}}
			_, err := f.plugin.completeCredential(t.Context(), ProviderCodex, "a", testGroupA, existing)
			var refused *credentialRefusal
			if !errors.As(err, &refused) || refused.code != "account_owned_elsewhere" {
				t.Fatalf("expected ownership refusal: %v", err)
			}
			if f.host.has("a") != tc.confirmed {
				t.Fatalf("credential retained=%v, confirmed=%v", f.host.has("a"), tc.confirmed)
			}
			if tc.confirmed && (f.host.proxyOf("idx-a") != testRouteA2 || f.plugin.control.Blocked(replacement)) {
				t.Fatal("the successful login's route and availability were not restored")
			}
		})
	}
}

type replacingAllocator struct {
	Allocator
	oldID   string
	replace func()
}

func (a replacingAllocator) ResolveEgress(ctx context.Context, provider, id string) (Egress, error) {
	route, err := a.Allocator.ResolveEgress(ctx, provider, id)
	if id == a.oldID {
		a.replace()
	}
	return route, err
}

func TestEgressLookupCannotModifySameNameReplacement(t *testing.T) {
	for _, operation := range []string{"refresh", "sync", "reconcile"} {
		t.Run(operation, func(t *testing.T) {
			f := newFixture(t, 1)
			cpa := newFakeCPAManagement(f)
			oldID := f.ids["a"]
			f.alloc.routes = map[string]Egress{oldID: {ProxyURL: testRouteA, Revision: "r1"}}
			// Change the credential while the Gateway callback is in flight.
			f.plugin.alloc = replacingAllocator{Allocator: f.alloc, oldID: oldID, replace: func() {
				if !f.plugin.credentialMu.TryLock() {
					t.Fatal("credential lock held across the Gateway lookup")
				}
				f.plugin.credentialMu.Unlock()
				deleteInstance(t, f, ProviderCodex, oldID)
				f.host.addCodex("a", "acct-a", f.clock)
				if id, err := f.plugin.completeCredential(t.Context(), ProviderCodex, "a", testRegistration, nil); err != nil || id == oldID {
					t.Fatalf("replacement login: %s %v", id, err)
				}
			}}
			query := url.Values{"id": {oldID}}
			switch operation {
			case "refresh":
				if status, _, _ := f.manage(http.MethodPost, facadePath("codex", "accounts/refresh"), query, "{}"); status == http.StatusOK {
					t.Error("stale refresh accepted")
				}
			case "sync":
				if status, _, _ := f.manage(http.MethodPut, managementPrefix+"upstream-accounts/egress", query, "{}"); status == http.StatusOK {
					t.Error("stale egress change accepted")
				}
			case "reconcile":
				if accounts, failed := f.plugin.ReconcileEgress(t.Context()); accounts != 1 || failed != 1 {
					t.Errorf("reconciled %d credentials with %d failures", accounts, failed)
				}
			}
			if !f.plugin.control.Blocked(oldID) || f.host.proxyOf("idx-a") != testGlobalProxy ||
				len(cpa.seen("POST /v0/management/auth-files/refresh")) != 0 {
				t.Fatal("the stale request affected the replacement credential")
			}
		})
	}
}

func TestDeletionDuringAllocationExcludesTheStaleCandidate(t *testing.T) {
	f := newFixture(t, 2)
	newFakeCPAManagement(f)
	f.alloc.prefer = []string{f.ids["a"]}
	f.alloc.beforeSelect = sync.OnceFunc(func() {
		deleteInstance(t, f, ProviderCodex, f.ids["a"])
	})
	if chosen := f.mustPick(pickOptions{}); chosen != "b" || f.alloc.lastReport(t).AccountID != f.ids["b"] {
		t.Fatalf("stale selection reached dispatch: %s", chosen)
	}
}

func TestDeleteFailureDoesNotRotateOrRemoveAnUnrelatedCredential(t *testing.T) {
	f := newFixture(t, 1)
	cpa := newFakeCPAManagement(f)
	id := f.ids["a"]
	if err := f.plugin.control.SetEnabled(id, false); err != nil {
		t.Fatal(err)
	}
	if _, found, err := f.plugin.inventory.Find(ProviderCodex, id); err != nil || !found {
		t.Fatalf("missing original account: %v", err)
	}
	// Simulate a credential being replaced without a fingerprint change.
	f.host.setDocField("idx-a", "account_id", "another")
	if status, _, _ := f.manage(http.MethodDelete, facadePath("codex", "accounts"), url.Values{"id": {id}}, "{}"); status != http.StatusConflict {
		t.Fatalf("replaced file deletion: %d", status)
	}
	if len(cpa.seen("DELETE /v0/management/auth-files")) != 0 || !f.host.has("a") ||
		f.plugin.inventory.instance(ProviderCodex, id).ID != id {
		t.Fatal("failed deletion removed or rotated the account")
	}
}

func TestCorruptAccountInstancesFailClosed(t *testing.T) {
	f := newFixture(t, 1)
	for _, data := range []string{
		`{"version":2,"accounts":{}}`,
		`{"version":1,"accounts":{"codex:0123456789abcdef":{"id":"1234567890abcdef","files":null}}}`,
		`{"version":1,"accounts":{"codex:0123456789abcdef":{"id":"0123456789abcdef","files":[]}}}`,
		`{"version":1,"accounts":{"codex:0123456789abcdef":{"id":"1234567890abcdef","files":["filename"]}}}`,
	} {
		if err := os.WriteFile(filepath.Join(f.dir, accountInstancesFile), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewInventory(f.host, f.dir); !errors.Is(err, ErrStateUnavailable) {
			t.Fatalf("accepted invalid registry %s: %v", data, err)
		}
	}
}
