package server

import (
	"context"
	"slices"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func modelProvider(model string) string {
	switch config.ModelFamilyOf(model) {
	case config.ModelFamilyClaude:
		return store.UpstreamProviderAnthropic
	case config.ModelFamilyGemini:
		return store.UpstreamProviderAntigravity
	default:
		return store.UpstreamProviderCodex
	}
}

// CPA's catalog is global. Once a channel restricts accounts or members can
// serve requests, each model needs at least one accessible account offering it.
// Supplier models were separately checked against the same channel snapshot.
func (s *Server) filterOAuthCatalog(ctx context.Context, user string, allowed map[string]struct{}, suppliers []string, access *store.ModelCatalogAccess) {
	active, err := s.store.OAuthRoutingProviders(ctx)
	scoped := access != nil && (access.Marketplace || (access.Channel != nil && access.Channel.ProviderMode != "all"))
	byProvider := make(map[string][]string)
	for model := range allowed {
		if slices.Contains(suppliers, model) {
			continue
		}
		if config.IsGeminiSupplierOnly(model) || err != nil || (access != nil && !access.Channel.AllowsModel(model) && len(access.TenantIDs) == 0) {
			delete(allowed, model)
			continue
		}
		provider := modelProvider(model)
		if scoped || active[provider] {
			byProvider[provider] = append(byProvider[provider], model)
		}
	}
	for provider, models := range byProvider {
		rules := s.catalogOAuthRules(ctx, provider, user, access, s.officialCandidates(ctx, provider))
		for _, model := range models {
			available := false
			for id, rule := range rules {
				if access.Allows(id, model) && oauthOffersModel(provider, model, rule) {
					available = true
					break
				}
			}
			if !available {
				delete(allowed, model)
			}
		}
	}
}

// Keep rules tied to their accounts. An unconfigured OAuth account only
// contributes models for which its own layer is authorized.
func (s *Server) catalogOAuthRules(ctx context.Context, provider, user string, access *store.ModelCatalogAccess, candidates []string) map[string]feature.Rule {
	repo := s.store.WithUpstreamProvider(provider)
	var reachable []string
	if access != nil {
		reachable = access.TenantIDs
	} else {
		reachable, _ = repo.TenantReachableAccounts(ctx, user)
	}
	configured, err := repo.RoutableOAuthRules(ctx, reachable)
	if err != nil {
		return nil
	}
	ids := candidates
	if access != nil && access.Channel != nil && access.Channel.ProviderMode == "selected" {
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
			return !slices.Contains(reachable, id) && !slices.Contains(access.Channel.AccountIDs, id)
		})
	}
	if len(ids) == 0 || len(ids) > store.MaxUpstreamAllocationCandidates {
		return nil
	}
	platform, err := repo.EligibleUpstreamAccountLimits(ctx, user, ids)
	if err != nil {
		return nil
	}
	byID := make(map[string]feature.Rule)
	for _, value := range configured {
		byID[value.ID] = value.Rule
	}
	rules := make(map[string]feature.Rule)
	for _, item := range platform {
		rules[item.ID] = byID[item.ID]
	}
	for _, id := range ids {
		if slices.Contains(reachable, id) {
			rules[id] = byID[id]
		}
	}
	return rules
}

func oauthOffersModel(provider, model string, rule feature.Rule) bool {
	return oauthOffersFormat(provider, model, rule, "")
}

func oauthOffersFormat(provider, model string, rule feature.Rule, format string) bool {
	if config.IsGeminiSupplierOnly(model) {
		return false
	}
	for _, route := range rule.Rules() {
		if !route.AllowsModel(model) || format != "" && !route.AllowsGeminiFormat(format, true) {
			continue
		}
		if config.IsImageModel(model) {
			if route.AllowsOAuth(feature.ImagesFacts("images.generations", false)) ||
				route.AllowsOAuth(feature.ImagesFacts("images.edits", false)) ||
				route.AllowsOAuth(feature.ImagesFacts("images.generations", true)) ||
				route.AllowsOAuth(feature.ImagesFacts("images.edits", true)) {
				return true
			}
		} else if route.OffersGeneration(provider) {
			return true
		}
	}
	return false
}
