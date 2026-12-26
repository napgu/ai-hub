package server

import (
	"context"
	"slices"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

// CPA's catalog is global. Narrow it when account-level OAuth rules apply,
// keeping models that an authorized API key supplier can still serve. This
// filter can only remove entries from the user's already filtered catalog.
func (s *Server) filterOAuthCatalog(ctx context.Context, user string, allowed map[string]struct{}, suppliers []string) {
	active, err := s.store.OAuthRoutingProviders(ctx)
	if err == nil && len(active) == 0 {
		return
	}
	byProvider := make(map[string][]string)
	for model := range allowed {
		if slices.Contains(suppliers, model) {
			continue
		}
		if err != nil {
			delete(allowed, model)
			continue
		}
		provider := store.UpstreamProviderCodex
		switch config.ModelFamilyOf(model) {
		case config.ModelFamilyClaude:
			provider = store.UpstreamProviderAnthropic
		case config.ModelFamilyGemini:
			provider = store.UpstreamProviderAntigravity
		}
		if active[provider] {
			byProvider[provider] = append(byProvider[provider], model)
		}
	}
	for provider, models := range byProvider {
		rules, unrestricted := s.catalogOAuthRules(ctx, provider, user)
		if unrestricted {
			continue
		}
		for _, model := range models {
			if !slices.ContainsFunc(rules, func(rule feature.Rule) bool {
				return oauthOffersModel(provider, model, rule)
			}) {
				delete(allowed, model)
			}
		}
	}
}

// An unconfigured eligible account keeps the existing CPA catalog for its
// provider. Otherwise check every eligible account's explicit rule. Do not
// borrow an inaccessible tenant's rule as a source of capabilities.
func (s *Server) catalogOAuthRules(ctx context.Context, provider, user string) ([]feature.Rule, bool) {
	repo := s.store.WithUpstreamProvider(provider)
	reachable, err := repo.TenantReachableAccounts(ctx, user)
	if err != nil {
		return nil, false
	}
	configured, err := repo.RoutableOAuthRules(ctx, reachable)
	if err != nil || len(configured) == 0 {
		return nil, err == nil
	}
	ids := s.officialCandidates(ctx, provider)
	if len(ids) == 0 || len(ids) > store.MaxUpstreamAllocationCandidates {
		return nil, false
	}
	platform, err := repo.EligibleUpstreamAccountLimits(ctx, user, ids)
	if err != nil {
		return nil, false
	}
	usable := make(map[string]bool)
	for _, item := range platform {
		usable[item.ID] = true
	}
	byID := make(map[string]feature.Rule)
	for _, value := range configured {
		byID[value.ID] = value.Rule
	}
	var rules []feature.Rule
	for _, id := range ids {
		if !usable[id] && !slices.Contains(reachable, id) {
			continue
		}
		rule, ok := byID[id]
		if !ok || !rule.Configured() {
			return nil, true
		}
		rules = append(rules, rule)
	}
	return rules, false
}

func oauthOffersModel(provider, model string, rule feature.Rule) bool {
	if !rule.AllowsModel(model) {
		return false
	}
	if config.IsImageModel(model) {
		return rule.AllowsOAuth(feature.ImagesFacts("images.generations", false)) ||
			rule.AllowsOAuth(feature.ImagesFacts("images.edits", false)) ||
			rule.AllowsOAuth(feature.ImagesFacts("images.generations", true)) ||
			rule.AllowsOAuth(feature.ImagesFacts("images.edits", true))
	}
	return rule.OffersGeneration(provider)
}
