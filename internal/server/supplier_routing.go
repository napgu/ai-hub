package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

const supplierStickyTTL = 5 * time.Minute
const mixedDispatchScopeID = "00000000-0000-4000-8000-000000000001"

// mixedDispatchAttempts bounds the attempts of one request that reach an
// upstream. Accounts refused before dispatch do not count: see forwardMixed.
const mixedDispatchAttempts = 4

type supplierSlot struct {
	active int
	until  time.Time
}

type supplierSlotPolicy uint8

const (
	dropSupplierSlot supplierSlotPolicy = iota
	holdSupplierSlot
	keepSupplierSlot
)

type mixedBinding struct {
	account string
	until   time.Time
}

type supplierRuntime struct {
	mu    sync.Mutex
	slots map[string]map[string]supplierSlot
	// A member can leave its combination while a request is streaming.
	// Draining its credential must still wait for these requests.
	memberActive map[string]int
	bindings     map[string]mixedBinding
	cooldown     map[string]time.Time
	resources    resourceBindings
}

func (runtime *supplierRuntime) clearCooldown(id string) {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	delete(runtime.cooldown, id)
}

func (runtime *supplierRuntime) dropIdleLocked(id string) {
	for root, slot := range runtime.slots[id] {
		if slot.active == 0 {
			delete(runtime.slots[id], root)
		} else {
			slot.until = time.Time{}
			runtime.slots[id][root] = slot
		}
	}
	for key, binding := range runtime.bindings {
		if binding.account == id {
			delete(runtime.bindings, key)
		}
	}
}

func (runtime *supplierRuntime) active(id string) int {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	active := runtime.memberActive[id]
	for _, slot := range runtime.slots[id] {
		active += slot.active
	}
	return active
}

func (runtime *supplierRuntime) slotAvailableLocked(id, root string, limit int, now time.Time) bool {
	if runtime.cooldown[id].After(now) {
		return false
	}
	delete(runtime.cooldown, id)
	for key, slot := range runtime.slots[id] {
		if slot.active == 0 && !slot.until.After(now) {
			delete(runtime.slots[id], key)
		}
	}
	_, bound := runtime.slots[id][root]
	return bound || len(runtime.slots[id]) < limit
}

func (runtime *supplierRuntime) supplierAvailableLocked(value store.ModelSupplier, root string, limit int, now time.Time) bool {
	// The conversation cap is shared. A 429 cools down just the credential
	// that received it, so unrelated routes in the combination keep working.
	if value.CombinationID != "" {
		if runtime.cooldown[value.ID].After(now) {
			return false
		}
		delete(runtime.cooldown, value.ID)
	}
	return runtime.slotAvailableLocked(supplierAllocationID(value), root, limit, now)
}

func (runtime *supplierRuntime) binding(key string, now time.Time) string {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if binding := runtime.bindings[key]; binding.until.After(now) {
		return binding.account
	}
	delete(runtime.bindings, key)
	return ""
}

func (runtime *supplierRuntime) bind(key, id string, now time.Time) {
	if key == "" {
		return
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if runtime.bindings == nil {
		runtime.bindings = make(map[string]mixedBinding)
	}
	if len(runtime.bindings) >= 8192 {
		for key, binding := range runtime.bindings {
			if !binding.until.After(now) {
				delete(runtime.bindings, key)
			}
		}
		if len(runtime.bindings) >= 8192 {
			return
		}
	}
	runtime.bindings[key] = mixedBinding{id, now.Add(supplierStickyTTL)}
}

func (p preparedAPIRequest) acceptsSupplier(value store.ModelSupplier) bool {
	// Direct API-key suppliers have no declared Chat capability. They
	// participate in feature protection but can never receive the body.
	if p.upstreamPath == gatewayproxy.ChatCompletionsPath {
		return false
	}
	p.features.GeminiFormat = p.geminiRequestFormat()
	if !value.Enabled || value.OAuth || (value.CombinationID != "" && !value.CombinationEnabled) ||
		!value.Rule.AllowsRequest(p.model, p.features, false) {
		return false
	}
	if p.socket != nil && (!value.ResponsesWSEnabled || value.OwnQuota || value.Provider != store.UpstreamProviderCodex) {
		return false
	}
	// Compact requests carry the full conversation and are supported only by
	// Codex API Key suppliers that explicitly opt in through their feature rule.
	// A seller-quota loopback is not an external supplier capability.
	if p.upstreamPath == "/v1/responses/compact" &&
		(value.OwnQuota || value.Provider != store.UpstreamProviderCodex || !p.features.Present["responses_compact"]) {
		return false
	}
	if gatewayproxy.IsImagesPath(p.upstreamPath) &&
		(value.OwnQuota || value.Provider != store.UpstreamProviderCodex || p.features.ImagesEndpoint() == "") {
		return false
	}
	// Seller-quota loopbacks have no API key and are excluded from
	// the search funding snapshot. Recheck at acquisition as well.
	if p.upstreamPath == gatewayproxy.AlphaSearchPath && (value.OwnQuota || value.Provider != store.UpstreamProviderCodex) {
		return false
	}
	return supplierSupportsModel(value, p.model, p.features.GeminiFormat)
}

func (s *Server) acquireSupplier(ctx context.Context, repo *store.Store, snapshot store.ModelSupplier, prepared preparedAPIRequest, root, userID string, layer gatewayproxy.AllocationGroup) (store.ModelSupplier, bool, error) {
	id := supplierAllocationID(snapshot)
	// Authorization can change while waiting for another attempt. Recheck
	// the selected logical account under the exact funding layer, including
	// on sticky reuse where the weighted selector was deliberately skipped.
	if !layer.AllAccounts && !slices.Contains(layer.AccountIDs, id) {
		return store.ModelSupplier{}, false, nil
	}
	eligible, err := repo.LayerEligibleAccounts(ctx, userID, []store.UpstreamAllocationGroup{
		{GroupID: layer.GroupID, AccountIDs: []string{id}},
	})
	if err != nil {
		return store.ModelSupplier{}, false, err
	}
	if len(eligible) != 1 || len(eligible[0].Accounts) != 1 || eligible[0].Accounts[0].ID != id {
		return store.ModelSupplier{}, false, nil
	}
	limit := eligible[0].Accounts[0].ConcurrentLimit
	runtime := &s.supplierRuntime
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	now := time.Now()
	if !runtime.supplierAvailableLocked(snapshot, root, limit, now) {
		return store.ModelSupplier{}, false, nil
	}
	// Re-read the logical account, not just the winning key. An edit to a
	// sibling or a concurrent move must not turn this into a different route.
	values, err := repo.RoutableModelSuppliers(ctx, []string{id})
	if err != nil {
		return store.ModelSupplier{}, false, err
	}
	var members []store.ModelSupplier
	for _, value := range values {
		if supplierAllocationID(value) == id && !value.OAuth {
			members = append(members, value)
		}
	}
	value, matched, conflict := prepared.matchSupplier(members)
	if conflict {
		s.logCombinationConflict(ctx, id)
	}
	if !matched || value.ID != snapshot.ID || value.Revision != snapshot.Revision ||
		value.CombinationID != snapshot.CombinationID || value.CombinationRevision != snapshot.CombinationRevision {
		return store.ModelSupplier{}, false, nil
	}
	if value.CombinationID != "" {
		if runtime.memberActive == nil {
			runtime.memberActive = make(map[string]int)
		}
		runtime.memberActive[value.ID]++
	}
	if runtime.slots == nil {
		runtime.slots = make(map[string]map[string]supplierSlot)
	}
	if runtime.slots[id] == nil {
		runtime.slots[id] = make(map[string]supplierSlot)
	}
	slot := runtime.slots[id][root]
	slot.active++
	if prepared.upstreamPath != gatewayproxy.AlphaSearchPath && !gatewayproxy.IsImagesPath(prepared.upstreamPath) {
		slot.until = now.Add(supplierStickyTTL)
	}
	runtime.slots[id][root] = slot
	return value, true, nil
}

func (runtime *supplierRuntime) release(id, root string, policy supplierSlotPolicy, failure *gatewayproxy.Failure) {
	runtime.releaseSupplier(store.ModelSupplier{ID: id}, root, policy, failure)
}

func (runtime *supplierRuntime) releaseSupplier(value store.ModelSupplier, root string, policy supplierSlotPolicy, failure *gatewayproxy.Failure) {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	id := supplierAllocationID(value)
	if value.CombinationID != "" {
		runtime.memberActive[value.ID]--
		if runtime.memberActive[value.ID] == 0 {
			delete(runtime.memberActive, value.ID)
		}
	}
	slot := runtime.slots[id][root]
	slot.active--
	if failure != nil && failure.Code == "supplier_rate_limited" {
		if runtime.cooldown == nil {
			runtime.cooldown = make(map[string]time.Time)
		}
		runtime.cooldown[value.ID] = time.Now().Add(time.Duration(min(max(failure.RetryAfter, 5), 300)) * time.Second)
	}
	// Standalone requests may borrow an existing slot. Preserve its original
	// expiry without creating a new hold.
	drop := policy == dropSupplierSlot || failure != nil || slot.until.IsZero()
	if policy == keepSupplierSlot {
		drop = !slot.until.After(time.Now())
	}
	if slot.active == 0 && drop {
		delete(runtime.slots[id], root)
	} else {
		if policy != keepSupplierSlot && failure == nil && !slot.until.IsZero() {
			slot.until = time.Now().Add(supplierStickyTTL)
		}
		runtime.slots[id][root] = slot
	}
}

func mixedConversationHash(scope, value string) string {
	if scope == "" || value == "" {
		return ""
	}
	fingerprint := sha256.Sum256([]byte("gateway-mixed-root\x00" + scope + "\x00" + value))
	return "conv-" + hex.EncodeToString(fingerprint[:16])
}

func mixedConversation(header http.Header, body *countingBody, scope string) string {
	if scope == "" {
		return ""
	}
	digest := func(value string) string {
		if value == "" || len(value) > 512 {
			return ""
		}
		return mixedConversationHash(scope, value)
	}
	for _, names := range [][]string{
		{"X-Claude-Code-Session-Id"}, {"X-Codex-Parent-Thread-Id", "Thread-Id", "Thread_id", "Session-Id", "Session_id"},
		{"X-Parent-Session-Id", "X-Http-Session-Id", "X-Session-Id", "X-Session-Affinity", "X-Slot-Session-Id"},
		{"X-Parent-Conversation-Id", "X-Conversation-Id", "X-Parent-Thread-Id", "X-Thread-Id"},
	} {
		for _, name := range names {
			if hash := digest(strings.TrimSpace(header.Get(name))); hash != "" {
				return hash
			}
		}
	}
	if body != nil && body.replay != nil && body.replayBytes <= 64<<10 {
		var input struct {
			ThreadID       string `json:"thread_id"`
			SessionID      string `json:"session_id"`
			PromptCacheKey string `json:"prompt_cache_key"`
			ConversationID string `json:"conversation_id"`
			Metadata       struct {
				UserID string `json:"user_id"`
			} `json:"metadata"`
		}
		if json.NewDecoder(io.LimitReader(body.replay(), 64<<10)).Decode(&input) == nil {
			var claude struct {
				SessionID string `json:"session_id"`
			}
			_ = json.Unmarshal([]byte(input.Metadata.UserID), &claude)
			if claude.SessionID == "" {
				_, claude.SessionID, _ = strings.Cut(input.Metadata.UserID, "_session_")
			}
			for _, value := range []string{claude.SessionID, input.ThreadID, input.SessionID, input.PromptCacheKey, input.ConversationID} {
				if hash := digest(strings.TrimSpace(value)); hash != "" {
					return hash
				}
			}
		}
	}
	return ""
}

func (s *Server) mixedClient(provider string) *gatewayproxy.Client {
	switch provider {
	case store.UpstreamProviderAnthropic:
		return s.anthropic
	case store.UpstreamProviderAntigravity:
		return s.antigravity
	default:
		return s.upstream
	}
}

// mixedOfficialScope pins an official account to the layer it was selected
// in, so CPA checks it under that layer's rules again.
func mixedOfficialScope(groups []gatewayproxy.AllocationGroup, layer int, account string) []gatewayproxy.AllocationGroup {
	if layer >= 0 && layer < len(groups) && !groups[layer].AllAccounts {
		return []gatewayproxy.AllocationGroup{{GroupID: groups[layer].GroupID, AccountIDs: []string{account}, Tenant: groups[layer].Tenant}}
	}
	return []gatewayproxy.AllocationGroup{{GroupID: mixedDispatchScopeID, AccountIDs: []string{account}}}
}

func (s *Server) logCombinationConflict(ctx context.Context, id string) {
	if s.logger != nil {
		s.logger.Warn("multiple matching members of supplier combination", "combination_id", id, "request_id", httpx.RequestID(ctx))
	}
}

// memberLayerAccounts lists the accounts of the layers that hold members'
// accounts (self-use and seller plans).
func memberLayerAccounts(groups []gatewayproxy.AllocationGroup) []string {
	var ids []string
	for _, group := range groups {
		if group.Tenant {
			for _, id := range group.AccountIDs {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}

func (s *Server) officialCandidates(ctx context.Context, provider string) []string {
	client := s.mixedClient(provider)
	if client == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	accounts, err := client.ListUpstreamAccounts(ctx)
	if err != nil {
		return nil
	}
	var ids []string
	for _, account := range accounts {
		if account.Status == "available" && upstreamAccountSourceStatusKnown(account) {
			ids = append(ids, account.ID)
		}
	}
	return ids
}

func (s *Server) responseSupplierCatalog(ctx context.Context, user string, allowed map[string]struct{}) []string {
	return s.supplierCatalog(ctx, user, allowed, false, nil)
}

func (s *Server) supplierCatalog(ctx context.Context, user string, allowed map[string]struct{}, socket bool, access *store.ModelCatalogAccess) []string {
	if !s.config.SuppliersEnabled || s.store == nil {
		return nil
	}
	providers := map[string]bool{}
	for model := range allowed {
		providers[modelProvider(model)] = true
	}
	var models []string
	for provider := range providers {
		models = append(models, s.providerSupplierCatalog(ctx, user, provider, allowed, socket, access)...)
	}
	slices.Sort(models)
	return models
}

// Walk only opted-in seller routes. A seller can use the default channel
// or another member plan. Visit each seller/model pair once so reciprocal
// plans terminate, and fetch CPA's inventory at most once for the walk.
func (s *Server) providerSupplierCatalog(ctx context.Context, user, provider string, allowed map[string]struct{}, socket bool, access *store.ModelCatalogAccess) []string {
	models, ids := s.directSupplierCatalog(ctx, user, provider, allowed, socket, access, "")
	if len(ids) == 0 {
		return models
	}
	type hop struct {
		buyer  string
		ids    []string
		models map[string]struct{}
	}
	type visit struct{ seller, model string }
	seen := make(map[visit]bool)
	repo := s.store.WithUpstreamProvider(provider)
	official := sync.OnceValue(func() []string { return s.officialCandidates(ctx, provider) })
	// A seller-quota loopback only forwards native Gemini requests.
	var hopFormat string
	if provider == store.UpstreamProviderAntigravity {
		hopFormat = feature.GeminiNative
	}
	queue := []hop{{user, ids, allowed}}
	for len(queue) > 0 && ctx.Err() == nil {
		current := queue[0]
		queue = queue[1:]
		sellers, err := repo.SellerQuotaCatalog(ctx, current.buyer, current.ids)
		if err != nil {
			continue
		}
		for seller, scope := range sellers {
			wanted := make(map[string]struct{})
			for _, model := range scope {
				step := visit{seller.UserID, model}
				if _, ok := current.models[model]; !ok || seen[step] || modelProvider(model) != provider ||
					config.IsImageModel(model) || slices.Contains(models, model) {
					continue
				}
				seen[step] = true
				wanted[model] = struct{}{}
			}
			if len(wanted) == 0 {
				continue
			}
			next, err := repo.CatalogAccessForKey(ctx, seller.UserID, seller.KeyID)
			if err != nil {
				continue
			}
			direct, nested := s.directSupplierCatalog(ctx, seller.UserID, provider, wanted, socket, next, hopFormat)
			models = append(models, direct...)
			for _, model := range direct {
				delete(wanted, model)
			}
			if len(wanted) > 0 {
				for id, rule := range s.catalogOAuthRules(ctx, provider, seller.UserID, next, official()) {
					for model := range wanted {
						if next.Allows(id, model) && oauthOffersFormat(provider, model, rule, hopFormat) {
							models = append(models, model)
							delete(wanted, model)
						}
					}
				}
			}
			if len(wanted) > 0 && len(nested) > 0 {
				queue = append(queue, hop{seller.UserID, nested, wanted})
			}
		}
	}
	return models
}

func (s *Server) directSupplierCatalog(ctx context.Context, user, provider string, allowed map[string]struct{}, socket bool, access *store.ModelCatalogAccess, geminiFormat string) ([]string, []string) {
	repo := s.store.WithUpstreamProvider(provider)
	// Members' suppliers count only when one of the user's member layers
	// (self-use or a seller plan) reaches them now; any failure hides them.
	var reachable []string
	if access != nil {
		reachable = access.TenantIDs
	} else {
		reachable, _ = repo.TenantReachableAccounts(ctx, user)
	}
	values, err := repo.RoutableModelSuppliers(ctx, reachable)
	if err != nil {
		return nil, nil
	}
	var platform []string
	var quotaIDs []string
	byID := make(map[string][]string)
	usable := make(map[string]bool)
	for _, value := range values {
		if value.OAuth || !value.Enabled || value.CombinationID != "" && !value.CombinationEnabled {
			continue
		}
		if socket && (!value.ResponsesWSEnabled || !s.supplierWebSocketAvailable(value)) {
			continue
		}
		id := supplierAllocationID(value)
		if value.OwnQuota {
			if value.Rule.OffersGeneration(provider) && slices.Contains(reachable, value.ID) {
				quotaIDs = append(quotaIDs, value.ID)
			}
			continue
		}
		// Test generation eligibility once per alternative, not once per
		// supplier. A search-only model cannot borrow another route's chat.
		for _, route := range value.Rule.Rules() {
			if socket && slices.Contains(route.Exclude, "stream") {
				continue
			}
			responses, images := route.OffersGeneration(provider), offersImages(route)
			for _, model := range value.Models {
				if modelProvider(model) != provider || !access.Allows(id, model) || !route.AllowsModel(model) {
					continue
				}
				if config.IsImageModel(model) {
					if !images {
						continue
					}
				} else if !responses || provider == store.UpstreamProviderAntigravity && !geminiRouteSupports(value, route, model, geminiFormat) {
					continue
				}
				if !slices.Contains(byID[id], model) {
					byID[id] = append(byID[id], model)
				}
			}
		}
	}
	for id := range byID {
		if slices.Contains(reachable, id) {
			usable[id] = true
		} else {
			platform = append(platform, id)
		}
	}
	if len(platform) > store.MaxUpstreamAllocationCandidates {
		return nil, nil
	}
	if len(platform) > 0 {
		eligible, err := repo.EligibleUpstreamAccountLimits(ctx, user, platform)
		if err != nil {
			return nil, nil
		}
		for _, item := range eligible {
			usable[item.ID] = true
		}
	}
	var models []string
	for id := range usable {
		for _, model := range byID[id] {
			if _, ok := allowed[model]; ok && !slices.Contains(models, model) {
				models = append(models, model)
			}
		}
	}
	return models, quotaIDs
}

// The shared model directory includes both Gemini interfaces. An alias
// found only on a disabled interface cannot make its canonical ID available.
func offersGeminiModel(value store.ModelSupplier, model, requiredFormat string) bool {
	for _, route := range value.Rule.Rules() {
		if route.AllowsModel(model) && route.OffersGeneration(store.UpstreamProviderAntigravity) && geminiRouteSupports(value, route, model, requiredFormat) {
			return true
		}
	}
	return false
}

func geminiRouteSupports(value store.ModelSupplier, route feature.Rule, model, requiredFormat string) bool {
	for _, format := range []string{feature.GeminiNative, feature.GeminiResponses} {
		if (requiredFormat == "" || requiredFormat == format) && route.AllowsGeminiFormat(format, false) && supplierSupportsModel(value, model, format) {
			return true
		}
	}
	return false
}

func mixedUnavailable() *gatewayproxy.Failure {
	return &gatewayproxy.Failure{Status: 503, Code: "upstream_allocation_unavailable", Type: "server_error", Message: "暂无可用的上游账号"}
}

func (s *Server) supportsMixedRequest(prepared preparedAPIRequest, provider string) bool {
	if !s.config.SuppliersEnabled || prepared.body == nil || prepared.body.replay == nil {
		return false
	}
	if prepared.upstreamPath == gatewayproxy.ChatCompletionsPath || prepared.upstreamPath == gatewayproxy.AlphaSearchPath || gatewayproxy.IsImagesPath(prepared.upstreamPath) {
		return provider == store.UpstreamProviderCodex
	}
	if provider == store.UpstreamProviderAntigravity {
		return prepared.gemini || prepared.socket == nil && prepared.upstreamPath == "/v1/responses"
	}
	return prepared.anthropic || provider == store.UpstreamProviderCodex &&
		(prepared.upstreamPath == "/v1/responses" || prepared.upstreamPath == "/v1/responses/compact")
}

// Keep every authorized policy in the candidate set until protection has
// been computed. Transport support is checked only on matching executors.
func (prepared *preparedAPIRequest) routingCandidates(ctx context.Context, repo *store.Store, options gatewayproxy.ForwardOptions, includeSuppliers bool) (map[string]store.ModelSupplier, []string, error) {
	// OAuth routing is independent of the API key feature switch.
	load := repo.RoutableOAuthRules
	if includeSuppliers {
		load = repo.RoutableModelSuppliers
	}
	values, err := load(ctx, memberLayerAccounts(options.Groups))
	if err != nil {
		return nil, nil, err
	}
	suppliers := make(map[string]store.ModelSupplier)
	var candidates []string
	format := prepared.geminiRequestFormat()
	for _, value := range values {
		switch {
		case value.OAuth:
			// Keep excluded OAuth rules represented, or CPA discovery would
			// add the account back as unrestricted. Supplier-only models
			// suppress official discovery altogether.
			if config.IsGeminiSupplierOnly(prepared.model) {
				continue
			}
		case value.OwnQuota:
			if format == feature.GeminiResponses || prepared.socket != nil || prepared.upstreamPath == gatewayproxy.ChatCompletionsPath ||
				prepared.upstreamPath == gatewayproxy.AlphaSearchPath || gatewayproxy.IsImagesPath(prepared.upstreamPath) || prepared.upstreamPath == "/v1/responses/compact" {
				continue
			}
		default:
			// Legacy keys never entered the Responses pool. Keep explicit
			// format restrictions for the authorized layer to evaluate, so a
			// coverage gap fails there instead of falling through to CPA.
			routes := value.Rule.Rules()
			if format == feature.GeminiResponses && !slices.ContainsFunc(routes, func(route feature.Rule) bool { return route.GeminiFormats != nil }) {
				continue
			}
			if !slices.Contains(value.Models, prepared.model) ||
				(!value.Enabled && value.CombinationID == "" && !slices.ContainsFunc(routes, func(route feature.Rule) bool {
					return route.Policy == "strict" || route.Policy == "fallback"
				})) {
				continue
			}
		}
		suppliers[value.ID] = value
		if id := supplierAllocationID(value); !slices.Contains(candidates, id) {
			candidates = append(candidates, id)
		}
	}
	return suppliers, candidates, nil
}

// Both HTTP and native WebSocket turns use exactly the same funding order,
// permissions, feature protection and combination resolution.
func (s *Server) resolveMixedSelection(ctx context.Context, repo *store.Store, provider string, prepared *preparedAPIRequest, options *gatewayproxy.ForwardOptions, suppliers map[string]store.ModelSupplier, candidates []string) (mixedSelection, *gatewayproxy.Failure) {
	var officialIDs []string
	if !config.IsGeminiSupplierOnly(prepared.model) {
		officialIDs = s.officialCandidates(ctx, provider)
	}
	for id, value := range suppliers {
		if value.OAuth {
			value.Enabled = slices.Contains(officialIDs, id)
			suppliers[id] = value
		}
	}
	for _, id := range officialIDs {
		if !slices.Contains(candidates, id) {
			candidates = append(candidates, id)
		}
	}
	chain := supplierChain(ctx)

	// An empty admission scope cannot mean all platform accounts, including
	// on a retry. Apply the candidate limit in LayerEligibleAccounts after
	// intersecting each pool, not to unrelated channels' global inventory.
	if len(candidates) == 0 || len(options.Groups) == 0 {
		return mixedSelection{}, mixedUnavailable()
	}
	// Eligibility is judged per funding layer, exactly as for CPA's own
	// accounts: a member's supplier or account only in the layer that pays.
	groups := options.Groups
	asked := make([]store.UpstreamAllocationGroup, 0, len(groups))
	for _, group := range groups {
		var ids []string
		for _, candidate := range candidates {
			if group.AllAccounts && !suppliers[candidate].OwnQuota || slices.Contains(group.AccountIDs, candidate) {
				ids = append(ids, candidate)
			}
		}
		asked = append(asked, store.UpstreamAllocationGroup{GroupID: group.GroupID, AccountIDs: ids})
	}
	eligible, err := repo.LayerEligibleAccounts(ctx, options.UserID, asked)
	if err != nil {
		return mixedSelection{}, mixedUnavailable()
	}
	selection, rejected := prepared.mixedSelection(eligible, suppliers, chain)
	for _, id := range selection.conflicts {
		s.logCombinationConflict(ctx, id)
	}
	return selection, rejected
}

func (s *Server) forwardMixed(w http.ResponseWriter, r *http.Request, prepared *preparedAPIRequest, provider string, options gatewayproxy.ForwardOptions, official func(http.ResponseWriter, *http.Request, gatewayproxy.ForwardOptions) (gatewayproxy.Result, *gatewayproxy.Failure)) (gatewayproxy.Result, *gatewayproxy.Failure, bool) {
	if r.Method != http.MethodPost {
		return gatewayproxy.Result{}, nil, false
	}
	ctx := r.Context()
	includeSuppliers := s.supportsMixedRequest(*prepared, provider)
	supplierOnly := config.IsGeminiSupplierOnly(prepared.model)
	if supplierOnly && !includeSuppliers {
		return gatewayproxy.Result{}, featureUnavailable(), true
	}
	checkResources := s.supplierRuntime.resources.active(provider, options.AffinityScope, time.Now())
	if !includeSuppliers && !prepared.oauthRouting && !checkResources && !prepared.pinFundingAccount {
		return gatewayproxy.Result{}, nil, false
	}
	search := prepared.upstreamPath == gatewayproxy.AlphaSearchPath
	images := gatewayproxy.IsImagesPath(prepared.upstreamPath)
	if search {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, gatewayproxy.AlphaSearchTimeout)
		defer cancel()
	}
	repo := s.store.WithUpstreamProvider(provider)
	suppliers, candidates, err := prepared.routingCandidates(ctx, repo, options, includeSuppliers)
	if err != nil {
		return gatewayproxy.Result{}, mixedUnavailable(), true
	}
	if prepared.body == nil || prepared.body.replay == nil {
		if len(candidates) > 0 || checkResources || prepared.pinFundingAccount {
			return gatewayproxy.Result{}, featureUnavailable(), true
		}
		return gatewayproxy.Result{}, nil, false
	}
	if checkResources {
		if failure := prepared.readFeatures(); failure != nil {
			return gatewayproxy.Result{}, failure, true
		}
	}
	if len(candidates) == 0 && !prepared.features.Stateful && !prepared.pinFundingAccount {
		if supplierOnly {
			return gatewayproxy.Result{}, featureUnavailable(), true
		}
		if !images && prepared.upstreamPath != gatewayproxy.ChatCompletionsPath {
			prepared.features = feature.Facts{}
		}
		return gatewayproxy.Result{}, nil, false
	}
	// From here on this routing serves the request and no other path reads
	// the body: close it, and return its spool permit, as soon as no attempt
	// can need it, rather than when the streamed response ends.
	replay := newMixedReplay(prepared.body)
	defer replay.finish()
	selection, rejected := s.resolveMixedSelection(ctx, repo, provider, prepared, &options, suppliers, candidates)
	groups := options.Groups
	if rejected != nil {
		return gatewayproxy.Result{}, rejected, true
	}
	limits := selection.limits
	var conversation string
	if search {
		conversation = alphaSearchConversation(r.Header, prepared.searchID, options.AffinityScope)
	} else if images {
		// Images carries no conversation state. Keep explicit session hints
		// for accounting, but never inspect uploaded bytes for affinity.
		conversation = mixedConversation(r.Header, nil, options.AffinityScope)
	} else {
		conversation = mixedConversation(r.Header, prepared.body, options.AffinityScope)
	}
	root := conversation
	bindKey := ""
	if root == "" {
		root = httpx.RequestID(ctx)
	} else if !images {
		bindKey = provider + ":" + prepared.model + ":" + root
		if search && prepared.features.Present != nil {
			bindKey = "search:" + bindKey
		}
	}
	now := time.Now()
	bound := s.supplierRuntime.binding(bindKey, now)
	if !selection.pinResources(&s.supplierRuntime, prepared.features, provider, options.AffinityScope, now) {
		prepared.routeReason = "state_conflict"
		return gatewayproxy.Result{}, resourceConflict(), true
	}
	var result gatewayproxy.Result
	failure := mixedUnavailable()
	// Selection prefers the accounts with the least recent spend, which are
	// often the official accounts CPA reports full. Refusing one of them, or a
	// supplier whose slot was taken, costs no upstream call, so it does not
	// use up an attempt: otherwise a few full accounts would hide a supplier
	// with free slots. Every iteration removes its account from limits, so the
	// loop still ends once each candidate has been offered.
	for dispatched := 0; dispatched < mixedDispatchAttempts && len(limits) > 0 && ctx.Err() == nil; {
		s.supplierRuntime.mu.Lock()
		for candidate, limit := range limits {
			if value, ok := selection.executors[candidate]; ok && !value.OAuth && !s.supplierRuntime.supplierAvailableLocked(value, root, limit, time.Now()) {
				delete(limits, candidate)
				if failure.Code == "upstream_allocation_unavailable" {
					failure = &gatewayproxy.Failure{Status: 429, Code: "upstream_concurrency_exceeded", Type: "rate_limit_error", Message: "暂无可用的上游账号，请稍后重试", RetryAfter: 5}
				}
			}
		}
		s.supplierRuntime.mu.Unlock()
		choice, err := selection.choose(ctx, repo, options, bound)
		if err != nil {
			return result, mixedUnavailable(), true
		}
		id, layerOf := choice.id, choice.layer
		_, offered := limits[id]
		if id == "" || !offered {
			// Removing the chosen account is what bounds this loop.
			break
		}
		delete(limits, id)
		incoming := r.Clone(ctx)
		incoming.ContentLength = prepared.body.replayBytes
		body, writer := replay.reader(), replay.writer(w)
		incoming.Body = body
		snapshot, configured := selection.executors[id]
		isSupplier := configured && !snapshot.OAuth
		if isSupplier {
			value, acquired, err := s.acquireSupplier(ctx, repo, snapshot, *prepared, root, options.UserID, groups[layerOf])
			if err != nil {
				_ = body.Close()
				return result, mixedUnavailable(), true
			}
			if !acquired {
				_ = body.Close()
				continue
			}
			result, failure = func() (result gatewayproxy.Result, failure *gatewayproxy.Failure) {
				defer func() {
					policy := dropSupplierSlot
					if search || images {
						policy = keepSupplierSlot
					} else if conversation != "" && !prepared.countTokens && !result.CompletedAt.IsZero() {
						policy = holdSupplierSlot
					}
					s.supplierRuntime.releaseSupplier(value, root, policy, failure)
				}()
				return s.dispatchSupplier(writer, incoming, *prepared, value, conversation, groups[layerOf].GroupID)
			}()
		} else {
			pinned := options
			pinned.Groups = mixedOfficialScope(groups, layerOf, id)
			revision := snapshot.Revision
			pinned.Groups[0].OAuthRuleRevision = &revision
			result, failure = official(writer, incoming, pinned)
		}
		prepared.combinationID, prepared.combinationName = "", ""
		if isSupplier && result.UpstreamAccountID == snapshot.ID {
			prepared.combinationID, prepared.combinationName = snapshot.CombinationID, snapshot.CombinationName
		}
		if prepared.features.Present != nil {
			prepared.routeReason = choice.reason
		}
		// The attempt has returned. Whatever its transport may still do with
		// this reader in the background, no later attempt shares it.
		_ = body.Close()
		if failure == nil {
			if !prepared.countTokens && !images {
				now := time.Now()
				s.supplierRuntime.bind(bindKey, id, now)
				if prepared.features.Present != nil {
					s.supplierRuntime.rememberResources(prepared.features, provider, options.AffinityScope, selection.executionID(id), result.ResponseID, now)
				}
			}
			return result, nil, true
		}
		// Once the client response has started, another attempt would write
		// a second response, and the body may already be closed.
		if writer.responseStarted() || !result.FirstByteAt.IsZero() || result.BytesOut != 0 || result.AbortStream || !mixedRetryable(prepared.upstreamPath, result, failure) {
			return result, failure, true
		}
		if search && !isSupplier && result.StatusCode == 0 &&
			(failure.Code == "upstream_search_protocol_unavailable" || failure.Code == "upstream_access_protocol_unavailable") {
			// Every official account uses the same CPA host. A failed capability
			// check must not consume the attempt budget on identical probes.
			for candidate := range limits {
				if value, ok := selection.executors[candidate]; !ok || value.OAuth {
					delete(limits, candidate)
				}
			}
			continue
		}
		if !isSupplier && failure.Code == "upstream_concurrency_exceeded" && ((!search && !images) || result.UpstreamAccountID == "") {
			// CPA refused the pinned account before contacting the upstream.
			continue
		}
		dispatched++
	}
	if prepared.routeReason == "unavailable" && failure.Code == "upstream_allocation_unavailable" {
		failure = featureUnavailable()
	}
	return result, failure, true
}

// Only retry a paid search or Images request after a confirmed rejection.
// A broken connection, malformed 200 or ambiguous 5xx may follow a billable
// request. Never send a second copy in those cases.
func perRequestRetryable(result gatewayproxy.Result, failure *gatewayproxy.Failure) bool {
	switch result.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusTooManyRequests, http.StatusNotImplemented:
		return true
	case 0:
		switch failure.Code {
		case "supplier_egress_unavailable", "upstream_access_protocol_unavailable", "upstream_search_protocol_unavailable":
			return true
		}
	}
	return result.UpstreamAccountID == "" && (failure.Code == "upstream_allocation_unavailable" || failure.Code == "upstream_concurrency_exceeded")
}

func mixedRetryable(path string, result gatewayproxy.Result, failure *gatewayproxy.Failure) bool {
	if path == gatewayproxy.ChatCompletionsPath {
		// Retry only a confirmed pre-execution refusal. A malformed 200,
		// missing usage, timeout or unknown 5xx may already be billable.
		return result.UpstreamAccountID == "" && result.FirstByteAt.IsZero() && result.BytesOut == 0 &&
			!result.AbortStream && (failure.Code == "upstream_allocation_unavailable" ||
			failure.Code == "upstream_concurrency_exceeded" || failure.Code == "upstream_access_protocol_unavailable")
	}
	if path == gatewayproxy.AlphaSearchPath || gatewayproxy.IsImagesPath(path) {
		return perRequestRetryable(result, failure)
	}
	if path == "/v1/responses/compact" {
		switch failure.Code {
		case "supplier_endpoint_unsupported", "supplier_egress_unavailable", "supplier_credentials_rejected", "supplier_rate_limited",
			"upstream_allocation_unavailable", "upstream_concurrency_exceeded", "upstream_access_protocol_unavailable":
			return true
		default:
			// Ambiguous server errors and timeouts may have reached a paid
			// supplier, so a compact request must not be replayed for them.
			return false
		}
	}
	switch failure.Code {
	case "supplier_rate_limited", "supplier_egress_unavailable", "supplier_unavailable", "supplier_credentials_rejected",
		"upstream_allocation_unavailable", "upstream_concurrency_exceeded", "upstream_access_protocol_unavailable":
		return true
	}
	return failure.Status == 429 || failure.Status >= 500 && failure.Code != "upstream_unavailable" && failure.Code != "upstream_timeout"
}

func (s *Server) dispatchSupplier(w http.ResponseWriter, incoming *http.Request, prepared preparedAPIRequest, value store.ModelSupplier, conversation, subscription string) (gatewayproxy.Result, *gatewayproxy.Failure) {
	ctx := incoming.Context()
	failure := mixedUnavailable()
	failure.Code = "supplier_egress_unavailable"
	var base *url.URL
	var client *http.Client
	var key string
	if value.OwnQuota {
		version := supplierVersion(value.Provider)
		base = &url.URL{Scheme: "https", Host: "localhost", Path: "/" + version}
		hop := sellerQuotaHop{buyer: apiKeyFrom(ctx).UserID, subscription: subscription, account: value.ID, provider: value.Provider}
		client = supplierHTTP(localSupplierTransport{handler: s.Handler(), account: value.ID, quotaHop: &hop})
	} else {
		var valid bool
		base, valid = supplierBase(value.BaseURL, value.Provider)
		if !valid {
			return gatewayproxy.Result{}, failure
		}
		var err error
		key, err = security.DecryptSupplierKey(s.config.APIKeyEncryptionKey, value.ID, value.Ciphertext)
		if err != nil {
			return gatewayproxy.Result{}, failure
		}
		var local bool
		client, local = s.localSupplierClient(value.ID, base, supplierVersion(value.Provider))
		if !local {
			route, err := s.resolveAccountEgress(ctx, value.Provider, value.ID, "")
			if err != nil {
				return gatewayproxy.Result{}, failure
			}
			transport, err := s.supplierTransport(value.ID, base.Hostname(), route)
			if err != nil {
				return gatewayproxy.Result{}, failure
			}
			client = supplierHTTP(transport)
		}
	}
	defer client.CloseIdleConnections()
	wireModel := prepared.model
	authProvider := value.Provider
	if value.Provider == store.UpstreamProviderAntigravity && !value.OwnQuota {
		var ok bool
		wireModel, ok = prepareGeminiSupplier(base, incoming, prepared, value)
		if !ok {
			return gatewayproxy.Result{}, featureUnavailable()
		}
		if prepared.geminiRequestFormat() == feature.GeminiResponses {
			authProvider = store.UpstreamProviderCodex
		}
	} else {
		base.Path += strings.TrimPrefix(prepared.upstreamPath, "/"+supplierVersion(value.Provider))
	}
	if prepared.anthropic {
		base.RawQuery = incoming.URL.RawQuery
	} else if prepared.gemini && strings.HasSuffix(prepared.upstreamPath, ":streamGenerateContent") {
		base.RawQuery = "alt=sse"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String(), incoming.Body)
	if err != nil {
		return gatewayproxy.Result{}, failure
	}
	request.ContentLength = incoming.ContentLength
	contentType := "application/json"
	if gatewayproxy.IsImagesPath(prepared.upstreamPath) {
		// The original multipart boundary belongs to the validated body.
		contentType = incoming.Header.Get("Content-Type")
	}
	request.Header.Set("Content-Type", contentType)
	for _, name := range []string{"Accept", "Anthropic-Version", "Anthropic-Beta", "OpenAI-Beta"} {
		if strings.HasPrefix(name, "Anthropic-") && !prepared.anthropic || name == "OpenAI-Beta" && value.Provider != store.UpstreamProviderCodex {
			continue
		}
		for _, value := range incoming.Header.Values(name) {
			request.Header.Add(name, value)
		}
	}
	if !value.OwnQuota {
		supplierHeaders(request.Header, authProvider, key)
	}
	s.rememberActiveAccount(httpx.RequestID(ctx), supplierAllocationID(value), value.ID, value.CombinationName)
	s.rememberActiveConversation(httpx.RequestID(ctx), conversation)
	result, rejected := gatewayproxy.ForwardSupplier(ctx, w, request, client, value.Provider, prepared.upstreamPath, wireModel, value.ID, conversation)
	// Only normalize this executor's selected name. Other upstream IDs
	// must still surface as mismatches.
	if result.Model == wireModel {
		result.Model = prepared.model
	}
	return result, rejected
}
