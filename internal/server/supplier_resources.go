package server

import (
	"net/http"
	"sync"
	"time"

	"github.com/wsw/codex-gateway/internal/feature"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
)

// Resource affinity is stronger than a conversation preference. Only retain
// scoped hashes, in memory, with the same TTL as other mixed bindings. Model
// aliases and an unrelated Alpha Search must not change a response's owner.
func resourceKey(provider, scope, reference string) string {
	return "resource:" + provider + ":" + mixedConversationHash(scope, reference)
}

// Keep references separate from evictable conversation preferences. A
// disabled account must remain the known owner of its files until expiry.
// An empty account on a live binding marks an ambiguous upstream identifier.
type resourceBindings struct {
	mu        sync.Mutex
	entries   map[string]mixedBinding
	nextSweep time.Time
}

const maxResourceBindings = 8192

func (b *resourceBindings) remember(key, account string, now time.Time) bool {
	if b.entries == nil {
		b.entries = make(map[string]mixedBinding)
	}
	old, exists := b.entries[key]
	if exists && old.until.After(now) && old.account != account {
		account = ""
	}
	if !exists && len(b.entries) >= maxResourceBindings {
		if !now.Before(b.nextSweep) {
			for key, value := range b.entries {
				if !value.until.After(now) {
					delete(b.entries, key)
				}
			}
			b.nextSweep = now.Add(time.Second)
		}
		if len(b.entries) >= maxResourceBindings {
			return false
		}
	}
	b.entries[key] = mixedBinding{account, now.Add(supplierStickyTTL)}
	return true
}

// Keep checking stateful continuations until the last resource expires,
// even if the configured supplier was just removed or lost authorization.
func (b *resourceBindings) active(provider, scope string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.entries[resourceKey(provider, scope, "scope")].until.After(now)
}

// Resource ownership follows a credential across combination changes.
// A logical account may serve two turns with different credentials only
// when neither turn references resources owned by the other.
func (sel mixedSelection) pinResources(runtime *supplierRuntime, f feature.Facts, provider, scope string, now time.Time) bool {
	if !f.Stateful {
		return true
	}
	actual := make(map[string]int, len(sel.limits))
	for id, limit := range sel.limits {
		actual[sel.executionID(id)] = limit
	}
	if !runtime.pinResources(f, provider, scope, actual, now) {
		return false
	}
	for id := range sel.limits {
		if actual[sel.executionID(id)] == 0 {
			delete(sel.limits, id)
		}
	}
	return true
}

func (runtime *supplierRuntime) pinResources(f feature.Facts, provider, scope string, limits map[string]int, now time.Time) bool {
	if !f.Stateful {
		return true
	}
	if scope == "" {
		return false
	}
	b := &runtime.resources
	b.mu.Lock()
	defer b.mu.Unlock()
	owner := ""
	if f.PreviousResponseID != "" {
		binding := b.entries[resourceKey(provider, scope, "response:"+f.PreviousResponseID)]
		owner = binding.account
		// A missing or expired response binding cannot be reconstructed from
		// the last account in the thread: intervening turns may have moved.
		if owner == "" || !binding.until.After(now) {
			return false
		}
	}
	for _, ref := range f.Resources {
		binding := b.entries[resourceKey(provider, scope, ref)]
		if binding.until.After(now) {
			if binding.account == "" || owner != "" && binding.account != owner {
				return false
			}
			owner = binding.account
		}
	}
	if owner == "" {
		// An external file or vector store can be used for the first time
		// only with one unambiguous destination. Do not probe other accounts.
		if len(limits) != 1 {
			return false
		}
		for id := range limits {
			owner = id
		}
	}
	if limits[owner] == 0 {
		return false
	}
	// Reserve new file and container references before dispatch. Two
	// concurrent first uses must not reach different suppliers. Retain the
	// reservation even on failure because the upstream may have seen it.
	if len(f.Resources) > 0 {
		if !b.remember(resourceKey(provider, scope, "scope"), "active", now) {
			return false
		}
		for _, ref := range f.Resources {
			if !b.remember(resourceKey(provider, scope, ref), owner, now) {
				return false
			}
		}
	}
	for id := range limits {
		if id != owner {
			delete(limits, id)
		}
	}
	return true
}

func (runtime *supplierRuntime) rememberResources(f feature.Facts, provider, scope, id, responseID string, now time.Time) {
	if scope == "" || len(f.Resources) == 0 && responseID == "" {
		return
	}
	b := &runtime.resources
	b.mu.Lock()
	defer b.mu.Unlock()
	b.remember(resourceKey(provider, scope, "scope"), "active", now)
	for _, ref := range f.Resources {
		b.remember(resourceKey(provider, scope, ref), id, now)
	}
	if responseID != "" {
		b.remember(resourceKey(provider, scope, "response:"+responseID), id, now)
	}
}

func resourceConflict() *gatewayproxy.Failure {
	return &gatewayproxy.Failure{Status: http.StatusConflict, Type: "invalid_request_error", Code: "upstream_resource_conflict", Message: "无法确认上游资源归属或原账号已不符合路由规则，请重新提供完整上下文或指定唯一可用账号"}
}
