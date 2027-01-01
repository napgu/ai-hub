package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

func socketKeyAllowed(cfg *config.Config, keyID string) bool {
	return cfg.ResponsesWebSockets && (!cfg.SuppliersEnabled || cfg.ResponsesWebSocketSuppliers) &&
		(len(cfg.ResponsesWebSocketKeyIDs) == 0 || slices.Contains(cfg.ResponsesWebSocketKeyIDs, keyID))
}

func socketModelAllowed(cfg *config.Config, model string) bool {
	return cfg.UsagePricing.IsCodexTextModel(model) && modelAllowed(model, cfg.ResponsesWebSocketModels)
}

// The WS list and the caller's key can each narrow the priced catalog.
// This is only a preflight. Each turn still checks the routed model, user
// permissions, funding and executor eligibility before dispatch.
func socketModelsForKey(cfg *config.Config, keyModels []string) map[string]struct{} {
	allowed := make(map[string]struct{})
	for model := range cfg.UsagePricing.Models {
		if socketModelAllowed(cfg, model) && modelAllowed(model, keyModels) {
			allowed[model] = struct{}{}
		}
	}
	return allowed
}

func (x *wsExchange) routeSocket(ctx context.Context, s *Server, p *preparedAPIRequest, options gatewayproxy.ForwardOptions, body []byte) (gatewayproxy.Result, *gatewayproxy.Failure) {
	const provider = store.UpstreamProviderCodex
	repo := s.store.WithUpstreamProvider(provider)
	suppliers, candidates, err := p.routingCandidates(ctx, repo, options, s.config.SuppliersEnabled)
	if err != nil {
		return gatewayproxy.Result{}, mixedUnavailable()
	}
	if !s.config.SuppliersEnabled && len(candidates) == 0 && !p.pinFundingAccount {
		// The last OAuth rule was cleared after admission. The CPA callback
		// still requires the final account to have no configured rule.
		return x.forwardCPA(ctx, s, p, options, body)
	}
	sel, failure := s.resolveMixedSelection(ctx, repo, provider, p, &options, suppliers, candidates)
	if failure != nil {
		return gatewayproxy.Result{}, failure
	}
	if failure = x.restrictSocket(ctx, s, p, sel, options.AffinityScope); failure != nil {
		return gatewayproxy.Result{}, failure
	}

	// Retry only connection setup. Neither relay nor a CPA dispatch can
	// return to this loop once writing a request frame has been attempted.
	failure = mixedUnavailable()
	for attempts := 0; attempts < mixedDispatchAttempts && len(sel.limits) > 0 && ctx.Err() == nil; {
		choice, err := sel.choose(ctx, repo, options, "")
		if err != nil || choice.id == "" {
			break
		}
		delete(sel.limits, choice.id)
		p.routeReason = choice.reason
		snapshot, configured := sel.executors[choice.id]
		var result gatewayproxy.Result
		if !configured || snapshot.OAuth {
			pinned := options
			pinned.Groups = mixedOfficialScope(options.Groups, choice.layer, choice.id)
			revision := snapshot.Revision
			pinned.Groups[0].OAuthRuleRevision = &revision
			result, failure = x.forwardCPA(ctx, s, p, pinned, body)
			// All official accounts use the same sidecar. A failed dial
			// or capability check must not be repeated for each account.
			sel.dropOfficial()
		} else {
			result, failure = x.trySupplierSocket(ctx, s, repo, p, options, choice, snapshot, body)
		}
		// Attaching the peer commits the route before the first write.
		if x.peer != nil || failure == nil {
			return result, failure
		}
		if ctx.Err() != nil {
			return result, wsCancellation(ctx)
		}
		switch failure.Code {
		case "upstream_concurrency_exceeded":
			continue
		case "ws_upstream_unavailable", "ws_dispatch_unavailable", "supplier_egress_unavailable",
			"supplier_rate_limited", "supplier_request_rejected", "supplier_unavailable", "supplier_credentials_rejected":
			attempts++
		default:
			// An authorization/store error is not a failed handshake.
			return result, failure
		}
	}
	return gatewayproxy.Result{}, failure
}

func (sel mixedSelection) dropOfficial() {
	for id := range sel.limits {
		if v, ok := sel.executors[id]; !ok || v.OAuth {
			delete(sel.limits, id)
		}
	}
}

// Apply transport capability after layer-wide feature protection and unique
// combination matching. An HTTP-only strict rule must still block other keys.
func (x *wsExchange) restrictSocket(ctx context.Context, s *Server, p *preparedAPIRequest, sel mixedSelection, scope string) *gatewayproxy.Failure {
	official := false
	for id := range sel.limits {
		value, configured := sel.executors[id]
		if !configured || value.OAuth {
			official = true
		} else if !value.ResponsesWSEnabled || !s.supplierWebSocketAvailable(value) {
			delete(sel.limits, id)
		}
	}
	if x.account != "" {
		logical := x.account
		if x.supplier != nil {
			logical = x.supplier.logical
		}
		v, configured := sel.executors[logical]
		isSupplier := configured && !v.OAuth
		if sel.limits[logical] == 0 || sel.executionID(logical) != x.account || isSupplier != (x.supplier != nil) {
			p.routeReason = "state_conflict"
			return resourceConflict()
		}
		for id := range sel.limits {
			if id != logical {
				delete(sel.limits, id)
			}
		}
	} else if x.cpa == nil && official {
		if err := s.upstream.CheckWebSocket(ctx); err != nil {
			sel.dropOfficial()
			if len(sel.limits) == 0 && errors.Is(err, gatewayproxy.ErrWebSocketUnsupported) {
				return wsUnsupported.failure()
			}
		}
	}
	if len(sel.limits) == 0 {
		return featureUnavailable()
	}
	// wsHistory verifies the previous response on this connection. Only
	// independent file/container references use the shared resource cache.
	if len(p.features.Resources) > 0 {
		files := p.features
		files.PreviousResponseID = ""
		if !sel.pinResources(&s.supplierRuntime, files, store.UpstreamProviderCodex, scope, time.Now()) {
			p.routeReason = "state_conflict"
			return resourceConflict()
		}
	}
	return nil
}

// One slot is acquired per admitted turn. Never keep a decrypted credential
// or a copy of a supplier record in the connection between turns.
type supplierSocket struct {
	logical, root, conversation, egressRevision string
	revision, combinationRevision               int64
	watch                                       *supplierSocketWatch
}

func (x *wsExchange) trySupplierSocket(ctx context.Context, s *Server, repo *store.Store, p *preparedAPIRequest, options gatewayproxy.ForwardOptions, choice mixedChoice, snapshot store.ModelSupplier, body []byte) (result gatewayproxy.Result, failure *gatewayproxy.Failure) {
	binding := x.supplier
	if binding == nil {
		conv := mixedConversation(x.headers, p.body, options.AffinityScope)
		root := conv
		if root == "" {
			root = httpx.RequestID(x.ctx)
		}
		binding = &supplierSocket{
			logical: choice.id, root: root, conversation: conv,
			revision: snapshot.Revision, combinationRevision: snapshot.CombinationRevision,
			watch: s.watchSupplierSocket(snapshot.ID, snapshot.CombinationID),
		}
		defer func() {
			if x.supplier == nil {
				s.unwatchSupplierSocket(binding.watch)
			}
		}()
	} else if snapshot.Revision != binding.revision || snapshot.CombinationRevision != binding.combinationRevision {
		p.routeReason = "state_conflict"
		return result, resourceConflict()
	}
	value, acquired, err := s.acquireSupplier(ctx, repo, snapshot, *p, binding.root, options.UserID, options.Groups[choice.layer])
	if err != nil {
		return result, mixedUnavailable()
	}
	if !acquired {
		return result, wsFailure(http.StatusTooManyRequests, "upstream_concurrency_exceeded", "暂无可用的上游账号，请稍后重试")
	}
	defer func() {
		policy := dropSupplierSlot
		if failure == nil && binding.conversation != "" {
			policy = holdSupplierSlot
		}
		s.supplierRuntime.releaseSupplier(value, binding.root, policy, failure)
	}()
	route, err := s.resolveAccountEgress(ctx, value.Provider, value.ID, "")
	if err != nil {
		return result, supplierSocketUnavailable()
	}
	frame, err := supplierSocketFrame(body)
	if err != nil {
		return result, wsFailure(400, "invalid_request", "无效的 Responses WebSocket 请求")
	}
	if x.supplier == nil {
		conn, rejected := s.dialSupplierSocket(ctx, value, route)
		if rejected != nil {
			return result, rejected
		}
		binding.egressRevision = route.Revision
		x.supplier = binding
		x.retired = binding.watch.retired
		x.attach(conn)
	} else if route.Revision != binding.egressRevision {
		p.routeReason = "state_conflict"
		return result, resourceConflict()
	}
	select {
	case <-x.retired:
		p.routeReason = "state_conflict"
		return result, resourceConflict()
	default:
	}
	result.UpstreamAccountID, result.ConversationHash = value.ID, binding.conversation
	p.combinationID, p.combinationName = value.CombinationID, value.CombinationName
	s.rememberActiveAccount(httpx.RequestID(ctx), choice.id, value.ID, value.CombinationName)
	result, failure = x.relay(ctx, p, options, frame, nil, result)
	if failure == nil && len(p.features.Resources) > 0 {
		s.supplierRuntime.rememberResources(p.features, value.Provider, options.AffinityScope, value.ID, "", time.Now())
	}
	return result, failure
}
