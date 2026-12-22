package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/wsw/codex-gateway/internal/feature"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

// Each choice belongs to exactly one funding layer. A seller's rules never
// authorize an account or affect the buyer's unrelated accounts.
type mixedChoice struct {
	id     string
	layer  int
	reason string
}

type mixedSelection struct {
	limits map[string]int
	// In funding order, with official fallbacks after each primary pool.
	pools [][]mixedChoice
}

func (p *preparedAPIRequest) readFeatures() *gatewayproxy.Failure {
	if p.features.Present != nil {
		return nil
	}
	facts, err := feature.Extract(p.endpoint, p.body.replay())
	if err != nil {
		return &gatewayproxy.Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_feature_request", Message: "无法识别请求功能，请检查 JSON 结构和重复字段"}
	}
	p.features = facts
	return nil
}

func hasSupplierRules(eligible []store.UpstreamLayerEligibility, suppliers map[string]store.ModelSupplier) bool {
	for _, layer := range eligible {
		for _, item := range layer.Accounts {
			rule := suppliers[item.ID].Rule
			if len(rule.Only)+len(rule.Exclude) > 0 {
				return true
			}
		}
	}
	return false
}

func (p *preparedAPIRequest) mixedSelection(eligible []store.UpstreamLayerEligibility, suppliers map[string]store.ModelSupplier, chain []string) (mixedSelection, *gatewayproxy.Failure) {
	out := mixedSelection{limits: make(map[string]int)}
	// Keep unconfigured installations on the existing path. In particular,
	// an inaccessible account must not impose new request validation.
	if hasSupplierRules(eligible, suppliers) || p.features.Stateful || gatewayproxy.IsImagesPath(p.upstreamPath) {
		if failure := p.readFeatures(); failure != nil {
			return out, failure
		}
		p.routeReason = "unavailable"
	} else {
		p.features = feature.Facts{}
	}
	for i, layer := range eligible {
		var policy featurePolicy
		for _, item := range layer.Accounts {
			policy.include(suppliers[item.ID].Rule, p.features)
		}
		var primary, fallback []mixedChoice
		for _, item := range layer.Accounts {
			if slices.Contains(chain, item.ID) {
				continue
			}
			reason := policy.official()
			if value, ok := suppliers[item.ID]; ok {
				if !p.acceptsSupplier(value) {
					continue
				}
				reason = policy.decision(value.Rule, p.features)
			}
			if reason == "" {
				continue
			}
			c := mixedChoice{item.ID, i, reason}
			out.limits[item.ID] = item.ConcurrentLimit
			if reason == "fallback" {
				fallback = append(fallback, c)
			} else {
				primary = append(primary, c)
			}
		}
		if len(primary) > 0 {
			out.pools = append(out.pools, primary)
		}
		if len(fallback) > 0 {
			out.pools = append(out.pools, fallback)
		}
	}
	if len(out.limits) == 0 && p.features.Present != nil {
		return out, featureUnavailable()
	}
	return out, nil
}

// Prefer a still-authorized conversation binding, except that an official
// fallback or virtual seller route cannot hold off a recovered primary.
func (sel mixedSelection) choose(ctx context.Context, repo *store.Store, opts gatewayproxy.ForwardOptions, bound string, suppliers map[string]store.ModelSupplier) (mixedChoice, error) {
	if sel.limits[bound] > 0 && !suppliers[bound].OwnQuota {
	lookup:
		for _, pool := range sel.pools {
			for _, c := range pool {
				if c.id == bound {
					if c.reason == "fallback" {
						break lookup
					}
					return c, nil
				}
			}
		}
	}
	for _, pool := range sel.pools {
		var ids []string
		var quota mixedChoice
		for _, c := range pool {
			if sel.limits[c.id] <= 0 {
				continue
			}
			if suppliers[c.id].OwnQuota {
				quota = c
			} else {
				ids = append(ids, c.id)
			}
		}
		if len(ids) > 0 {
			group := store.UpstreamAllocationGroup{GroupID: opts.Groups[pool[0].layer].GroupID, AccountIDs: ids}
			id, err := repo.SelectLayerUpstreamAccount(ctx, opts.UserID, group, time.Now())
			if err != nil && !errors.Is(err, store.ErrNoUpstreamAccount) {
				return mixedChoice{}, err
			}
			for _, c := range pool {
				if c.id == id {
					return c, nil
				}
			}
		}
		if quota.id != "" {
			return quota, nil
		}
	}
	return mixedChoice{}, nil
}
