package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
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
	// Selection, reservations and soft affinity use logical IDs. A member
	// appears only as the uniquely matched executor of a logical account.
	limits    map[string]int
	executors map[string]store.ModelSupplier
	conflicts []string
	// In funding order, with official fallbacks after each primary pool.
	pools [][]mixedChoice
}

// Gemini's format is known before body parsing, including on the fast path
// for accounts with no feature rules. The simulator supplies it in Facts.
func (p preparedAPIRequest) geminiRequestFormat() string {
	switch {
	case p.gemini || p.endpoint == "gemini.generateContent" || p.endpoint == "gemini.streamGenerateContent":
		return feature.GeminiNative
	case (p.endpoint == "responses" || p.upstreamPath == "/v1/responses") && config.IsAntigravityModel(p.model):
		return feature.GeminiResponses
	default:
		return p.features.GeminiFormat
	}
}

// The catalog is a union across formats. Only a credential with a mapping
// for this exact pair can execute a request or reserve a strict route.
func supplierSupportsModel(v store.ModelSupplier, model, format string) bool {
	if v.OAuth {
		return !config.IsGeminiSupplierOnly(model)
	}
	if v.OwnQuota {
		return format == "" || format == feature.GeminiNative
	}
	if format == "" {
		return slices.Contains(v.Models, model)
	}
	_, ok := v.GeminiModel(format, model)
	return ok
}

func (p *preparedAPIRequest) readFeatures() *gatewayproxy.Failure {
	if p.features.Present != nil {
		p.features.GeminiFormat = p.geminiRequestFormat()
		return nil
	}
	facts, err := feature.Extract(p.endpoint, p.body.replay())
	if err != nil {
		return &gatewayproxy.Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_feature_request", Message: "无法识别请求功能，请检查 JSON 结构和重复字段"}
	}
	// Keep existing feature rules working on the normalized endpoint while
	// gating the original wire format separately.
	if facts.Present["responses"] {
		switch {
		case p.claude:
			delete(facts.Present, "responses")
			facts.Present["messages"] = true
		case config.IsAntigravityModel(p.model):
			facts.GeminiFormat = feature.GeminiResponses
			delete(facts.Present, "responses")
			if facts.Present["stream"] {
				facts.Present["stream_generate_content"] = true
			} else {
				facts.Present["generate_content"] = true
			}
		}
		if facts.Present["reasoning"] && !facts.Present["responses"] {
			facts.Present["thinking"] = true
		}
	}
	p.features = facts
	return nil
}

func supplierAllocationID(s store.ModelSupplier) string {
	if s.CombinationID != "" {
		return s.CombinationID
	}
	return s.ID
}

// Only rules within the authorized layer may affect parsing or protection.
// Keep every member's rule intact: unioning only/exclude lists would create
// capabilities that no single member has.
type supplierMembers map[string][]store.ModelSupplier

func (members supplierMembers) configured(eligible []store.UpstreamLayerEligibility) bool {
	for _, layer := range eligible {
		for _, item := range layer.Accounts {
			for _, value := range members[item.ID] {
				if value.Rule.Configured() || value.CombinationID != "" {
					return true
				}
			}
		}
	}
	return false
}

func (p *preparedAPIRequest) mixedSelection(eligible []store.UpstreamLayerEligibility, suppliers map[string]store.ModelSupplier, chain []string) (mixedSelection, *gatewayproxy.Failure) {
	out := mixedSelection{limits: make(map[string]int), executors: make(map[string]store.ModelSupplier)}
	members := make(supplierMembers)
	for id, supplier := range suppliers {
		supplier.ID = id
		key := supplierAllocationID(supplier)
		members[key] = append(members[key], supplier)
	}
	// Keep unconfigured installations on the existing path. In particular,
	// an inaccessible account must not impose new request validation.
	if p.socket != nil || p.upstreamPath == gatewayproxy.ChatCompletionsPath || members.configured(eligible) || p.features.Stateful || gatewayproxy.IsImagesPath(p.upstreamPath) {
		if failure := p.readFeatures(); failure != nil {
			return out, failure
		}
		p.routeReason = "unavailable"
	} else {
		p.features = feature.Facts{GeminiFormat: p.geminiRequestFormat()}
	}
	supplierOnly := config.IsGeminiSupplierOnly(p.model)
	for i, layer := range eligible {
		var policy featurePolicy
		for _, item := range layer.Accounts {
			for _, value := range members[item.ID] {
				if !value.Rule.AllowsModel(p.model) || !supplierSupportsModel(value, p.model, p.features.GeminiFormat) {
					continue
				}
				if value.OAuth {
					policy.includeOAuth(value.Rule, p.features)
				} else {
					policy.include(value.Rule, p.features)
				}
			}
		}
		var primary, fallback []mixedChoice
		for _, item := range layer.Accounts {
			// Never reinterpret a physical member from a stale pool as an
			// unconfigured CPA account.
			if suppliers[item.ID].CombinationID != "" || slices.Contains(chain, item.ID) {
				continue
			}
			reason := policy.official()
			if values := members[item.ID]; len(values) > 0 {
				value, ok, conflict := p.matchSupplier(values)
				if conflict && !slices.Contains(out.conflicts, item.ID) {
					out.conflicts = append(out.conflicts, item.ID)
				}
				if !ok || slices.Contains(chain, value.ID) {
					continue
				}
				if value.OAuth {
					reason = policy.oauth(value.Rule, p.features)
				} else {
					reason = policy.decision(value.Rule, p.features)
				}
				if reason != "" {
					out.executors[item.ID] = value
				}
			} else if supplierOnly {
				continue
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
	if len(out.limits) == 0 && (p.features.Present != nil || supplierOnly) {
		if p.features.Stateful {
			p.routeReason = "state_conflict"
			return out, resourceConflict()
		}
		return out, featureUnavailable()
	}
	return out, nil
}

// Never use member order or temporary availability to break a rule conflict.
// A stale combination must be re-admitted under its new membership.
func (p *preparedAPIRequest) matchSupplier(values []store.ModelSupplier) (match store.ModelSupplier, ok, conflict bool) {
	for _, value := range values {
		if !value.Rule.AllowsModel(p.model) || !supplierSupportsModel(value, p.model, p.features.GeminiFormat) {
			continue
		}
		if value.OAuth {
			return value, value.Enabled && value.Rule.AllowsOAuth(p.features), false
		}
		if !value.Rule.AllowsEndpoint(p.features) {
			continue
		}
		if match.ID != "" {
			return store.ModelSupplier{}, false, true
		}
		match = value
	}
	if match.ID == "" {
		return match, false, false
	}
	if match.CombinationID != "" && p.combinationRevisions != nil {
		revision, admitted := p.combinationRevisions[match.CombinationID]
		if !admitted || revision != match.CombinationRevision {
			return match, false, false
		}
	}
	return match, p.acceptsSupplier(match), false
}

func (sel mixedSelection) executionID(logical string) string {
	if value, ok := sel.executors[logical]; ok {
		return value.ID
	}
	return logical
}

// Prefer a still-authorized conversation binding, except that an official
// fallback or virtual seller route cannot hold off a recovered primary.
func (sel mixedSelection) choose(ctx context.Context, repo *store.Store, opts gatewayproxy.ForwardOptions, bound string) (mixedChoice, error) {
	if sel.limits[bound] > 0 && !sel.executors[bound].OwnQuota {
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
			if sel.executors[c.id].OwnQuota {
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
