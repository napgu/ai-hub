package server

import (
	"context"
	"slices"
	"time"

	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

// A socket turn cannot be replayed after sending the frame to CPA. Resolve
// the OAuth rules before issuing its grant. Never include API key suppliers,
// virtual quotas or combinations, even when they share a funding layer.
func (s *Server) routeSocketOAuth(ctx context.Context, p *preparedAPIRequest, options *gatewayproxy.ForwardOptions, pinned string) *gatewayproxy.Failure {
	const provider = store.UpstreamProviderCodex
	repo := s.store.WithUpstreamProvider(provider)
	rules, err := repo.RoutableOAuthRules(ctx, memberLayerAccounts(options.Groups))
	if err != nil {
		return mixedUnavailable()
	}
	if len(rules) == 0 {
		// A rule was cleared after admission. The normal CPA callback
		// still requires the final account to have no configured rule.
		return nil
	}
	candidates := s.officialCandidates(ctx, provider)
	configured := make(map[string]store.ModelSupplier, len(rules))
	for _, value := range rules {
		value.Enabled = slices.Contains(candidates, value.ID)
		if !value.Enabled {
			// A temporarily unavailable account can still reserve a strict
			// feature in a layer that is authorized to use it.
			candidates = append(candidates, value.ID)
		}
		configured[value.ID] = value
	}
	if len(candidates) > store.MaxUpstreamAllocationCandidates {
		return mixedUnavailable()
	}
	if len(options.Groups) == 0 {
		options.Groups = []gatewayproxy.AllocationGroup{{GroupID: gatewayproxy.PersonalLayerID, AllAccounts: true}}
	}
	asked := make([]store.UpstreamAllocationGroup, 0, len(options.Groups))
	for _, group := range options.Groups {
		layer := store.UpstreamAllocationGroup{GroupID: group.GroupID}
		for _, id := range candidates {
			if group.AllAccounts || slices.Contains(group.AccountIDs, id) {
				layer.AccountIDs = append(layer.AccountIDs, id)
			}
		}
		asked = append(asked, layer)
	}
	eligible, err := repo.LayerEligibleAccounts(ctx, options.UserID, asked)
	if err != nil {
		return mixedUnavailable()
	}
	selection, failure := p.mixedSelection(eligible, configured, nil)
	if failure != nil {
		return failure
	}
	// Apply protection over the full layer before narrowing to the owner.
	// A new strict rule on a different account must still constrain a turn.
	if pinned != "" {
		if selection.limits[pinned] == 0 {
			p.routeReason = "state_conflict"
			return resourceConflict()
		}
		selection.limits = map[string]int{pinned: selection.limits[pinned]}
	}
	// wsHistory already verified the immediate response ID against this
	// connection. Keep it out of the expiring HTTP response binding cache.
	if len(p.features.Resources) > 0 {
		files := p.features
		files.PreviousResponseID = ""
		if !selection.pinResources(&s.supplierRuntime, files, provider, options.AffinityScope, time.Now()) {
			p.routeReason = "state_conflict"
			return resourceConflict()
		}
	}
	choice, err := selection.choose(ctx, repo, *options, pinned)
	if err != nil || choice.id == "" {
		return mixedUnavailable()
	}
	options.Groups = mixedOfficialScope(options.Groups, choice.layer, choice.id)
	revision := selection.executors[choice.id].Revision
	options.Groups[0].OAuthRuleRevision = &revision
	p.routeReason = choice.reason
	return nil
}
