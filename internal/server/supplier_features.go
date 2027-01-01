package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/store"
)

// A strict rule reserves its matching features even if its account is
// temporarily disabled, excluded on a second feature, busy or cooling down.
// A supplier has to opt in to every reserved feature of a combined request.
type featurePolicy struct {
	required map[string]bool
	strict   bool
}

// Reservations are collected across all applicable rules, even on disabled
// accounts. The executor must satisfy the entire reservation in one rule.
func (p *featurePolicy) includeSupplier(v store.ModelSupplier, model string, f feature.Facts) {
	if !supplierSupportsModel(v, model, f.GeminiFormat) {
		return
	}
	for _, route := range v.Rule.Rules() {
		if !route.AllowsModel(model) {
			continue
		}
		if v.OAuth {
			p.includeOAuth(route, f)
		} else {
			p.include(route, f)
		}
	}
}

// selectRoute returns a single scheduling decision per account and the
// one-based route number for display. A matching primary always outranks
// an OAuth fallback from another alternative on the same account.
func (p featurePolicy) selectRoute(v store.ModelSupplier, model string, f feature.Facts) (string, int) {
	fallback := 0
	for i, route := range v.Rule.Rules() {
		if !route.AllowsModel(model) {
			continue
		}
		var reason string
		if v.OAuth {
			reason = p.oauth(route, f)
		} else {
			reason = p.decision(route, f)
		}
		switch reason {
		case "":
			continue
		case "fallback":
			if fallback == 0 {
				fallback = i + 1
			}
		default:
			return reason, i + 1
		}
	}
	if fallback != 0 {
		return "fallback", fallback
	}
	return "", 0
}

func (p *featurePolicy) include(rule feature.Rule, facts feature.Facts) {
	if rule.Policy == "strict" || rule.Policy == "fallback" {
		p.reserve(rule.Policy, rule.Hits(facts))
	}
}

func (p *featurePolicy) includeOAuth(rule feature.Rule, facts feature.Facts) {
	if rule.Policy == "strict" || rule.Policy == "fallback" {
		p.reserve(rule.Policy, rule.OAuthHits(facts))
	}
}

func (p *featurePolicy) reserve(policy string, hits []string) {
	for _, id := range hits {
		if p.required == nil {
			p.required = make(map[string]bool)
		}
		p.required[id] = true
		p.strict = p.strict || policy == "strict"
	}
}

// decision returns the audit reason, or "" when the supplier cannot serve
// this request. The simulator and live scheduler use the same decision.
func (p featurePolicy) decision(rule feature.Rule, facts feature.Facts) string {
	if !rule.AllowsEndpoint(facts) {
		return ""
	}
	if len(p.required) > 0 {
		return p.protected(rule.Hits(facts))
	}
	if len(rule.Only) > 0 {
		return "matched"
	}
	return "supplier"
}

func (p featurePolicy) protected(hits []string) string {
	for id := range p.required {
		if !slices.Contains(hits, id) {
			return ""
		}
	}
	if p.strict {
		return "strict"
	}
	return "preferred"
}

// An official account may explicitly protect or cover a route. Otherwise
// it can only serve in the official pool, and never against its own rule.
func (p featurePolicy) oauth(rule feature.Rule, facts feature.Facts) string {
	if !rule.AllowsOAuth(facts) {
		return ""
	}
	if len(p.required) > 0 {
		if reason := p.protected(rule.OAuthHits(facts)); reason != "" {
			return reason
		}
	} else if len(rule.Only) > 0 {
		return "matched"
	}
	return p.official()
}

func (p featurePolicy) official() string {
	if p.strict {
		return ""
	}
	if len(p.required) > 0 {
		return "fallback"
	}
	return "official"
}

func featureUnavailable() *gatewayproxy.Failure {
	return &gatewayproxy.Failure{Status: http.StatusServiceUnavailable, Type: "server_error", Code: "upstream_feature_unavailable", Message: "暂无符合功能路由规则的上游账号"}
}

// A supplier reserved exclusively for standalone endpoints must not
// advertise ordinary Responses models.
func offersResponses(rule feature.Rule) bool {
	return rule.OffersGeneration(store.UpstreamProviderCodex)
}

func offersImages(rule feature.Rule) bool {
	return rule.AllowsEndpoint(feature.ImagesFacts("images.generations", false)) ||
		rule.AllowsEndpoint(feature.ImagesFacts("images.edits", false))
}

type supplierDraft struct {
	ID   string        `json:"id"`
	Rule *feature.Rule `json:"rule"`
}

type simulateSupplierInput struct {
	GeminiFormat  string          `json:"gemini_format"`
	WebSocket     bool            `json:"websocket"`
	CombinationID string          `json:"combination_id"`
	MemberIDs     []string        `json:"member_ids"`
	Rules         []supplierDraft `json:"rules"`
	Model         string          `json:"model"`
	Features      []string        `json:"features"`
	Declared      []string        `json:"declared"`
	ID            string          `json:"id"`
	Rule          *feature.Rule   `json:"rule"`
}

type supplierPreview struct {
	Conflict    bool   `json:"conflict,omitempty"`
	MatchedID   string `json:"matched_id,omitempty"`
	MatchedRule int    `json:"matched_rule,omitempty"`
	ID          string `json:"id"`
	Eligible    bool   `json:"eligible"`
	Reason      string `json:"reason"`
}

func (in simulateSupplierInput) facts(provider string) (feature.Facts, bool) {
	f := feature.Facts{GeminiFormat: in.GeminiFormat, Present: map[string]bool{}, Declared: map[string]bool{}}
	if len(in.Features)+len(in.Declared) > 2*feature.MaxRuleIDs {
		return f, false
	}
	for _, id := range in.Features {
		f.Present[id] = true
	}
	for _, id := range in.Declared {
		f.Declared[id] = true
	}
	if in.WebSocket {
		if provider != store.UpstreamProviderCodex || config.ModelFamilyOf(in.Model) != config.ModelFamilyGPT || config.IsImageModel(in.Model) {
			return f, false
		}
		// The transport implies both facts. Validate still rejects a
		// simultaneous Compact, search or Images endpoint.
		f.Present["responses"], f.Present["stream"] = true, true
	}
	f.Expand(provider)
	switch provider {
	case store.UpstreamProviderCodex:
		if !f.Present["alpha_search"] && !f.Present["responses_compact"] && f.ImagesEndpoint() == "" {
			f.Present["responses"] = true
		}
	case store.UpstreamProviderAnthropic:
		if !f.Present["count_tokens"] {
			f.Present["messages"] = true
		}
	case store.UpstreamProviderAntigravity:
		if f.GeminiFormat == "" {
			f.GeminiFormat = feature.GeminiNative
		}
		if f.Present["stream_generate_content"] || f.Present["stream"] {
			f.Present["stream_generate_content"], f.Present["stream"] = true, true
		} else {
			f.Present["generate_content"] = true
		}
	}
	return f, f.Validate(provider) == nil
}

// Preview is limited to one owner's configured accounts. It deliberately
// consults neither the upstream nor live funding, capacity or usage data.
func (h ruleHandler) simulate(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if !h.available(r) {
		http.NotFound(w, r)
		return
	}
	var in simulateSupplierInput
	if !cpaJSON(w, r, &in, 1<<20, "model", "features", "declared", "id", "rule", "rules", "combination_id", "member_ids", "websocket", "gemini_format") {
		return
	}
	f, ok := in.facts(provider)
	if !ok || !validModel(in.Model) || (f.ImagesEndpoint() != "") != config.IsImageModel(in.Model) ||
		in.ID != "" && !validUpstreamAccountID(in.ID) || in.Rule != nil && in.Rule.Validate(provider) != nil {
		invalidSupplierRule(w, r)
		return
	}
	models, err := h.dashboardSupplierModels(r)
	if err != nil {
		runtimeUnavailable(w, r)
		return
	}
	if provider == store.UpstreamProviderAntigravity && !slices.Contains(models, in.Model) {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_supplier_rule", "此 Gemini 模型当前不可用，请刷新模型目录后重新选择")
		return
	}
	values, err := h.accounts(r, models)
	if err != nil {
		internalError(h.Server, w, r, "preview upstream routing rules", err)
		return
	}
	values, err = in.drafts(provider, h.oauth, values)
	switch err {
	case store.ErrNotFound:
		httpx.WriteError(w, r, 404, "invalid_request_error", "supplier_not_found", "找不到上游账号或组合")
		return
	case nil:
	default:
		invalidSupplierRule(w, r)
		return
	}
	// Drafts can only address accounts of the selected credential type.
	// Include the other pool only when this operator can manage it too.
	other := ruleHandler{h.Server, !h.oauth}
	if other.available(r) {
		accounts, err := other.accounts(r, models)
		if err != nil {
			internalError(h.Server, w, r, "preview upstream routing rules", err)
			return
		}
		values = append(values, accounts...)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": h.previewSuppliers(in.Model, f, values, in.WebSocket)})
}

// This marker is internal and cannot collide with a persisted account ID.
// The blank result ID denotes a new, unsaved supplier or combination.
const previewCombinationID = "draft-combination"

func (in simulateSupplierInput) drafts(provider string, oauth bool, values []store.ModelSupplier) ([]store.ModelSupplier, error) {
	if oauth && (len(in.MemberIDs) > 0 || in.CombinationID != "" || in.ID == "" && in.Rule != nil) {
		return nil, store.ErrInvalid
	}
	byID := make(map[string]*store.ModelSupplier, len(values))
	for i := range values {
		byID[values[i].ID] = &values[i]
	}
	seen := make(map[string]bool)
	for _, draft := range in.Rules {
		if !validUpstreamAccountID(draft.ID) || seen[draft.ID] || draft.Rule == nil || draft.Rule.Validate(provider) != nil {
			return nil, store.ErrInvalid
		}
		if byID[draft.ID] == nil {
			return nil, store.ErrNotFound
		}
		seen[draft.ID] = true
		byID[draft.ID].Rule = *draft.Rule
	}
	if in.ID != "" {
		if byID[in.ID] == nil {
			return nil, store.ErrNotFound
		}
		if in.Rule != nil {
			byID[in.ID].Rule = *in.Rule
		}
	}
	if len(in.MemberIDs) > 0 {
		if len(in.MemberIDs) < 2 || in.ID == "" && in.Rule != nil {
			return nil, store.ErrInvalid
		}
		id, enabled := in.CombinationID, true
		if id == "" {
			id = previewCombinationID
		} else {
			found := false
			for i := range values {
				if values[i].CombinationID == id {
					enabled, found = values[i].CombinationEnabled, true
					// Removed members leave the combination disabled.
					values[i].CombinationID = ""
					if !slices.Contains(in.MemberIDs, values[i].ID) {
						values[i].Enabled = false
					}
				}
			}
			if !found {
				return nil, store.ErrNotFound
			}
		}
		for _, member := range in.MemberIDs {
			v := byID[member]
			if v == nil {
				return nil, store.ErrNotFound
			}
			if v.CombinationID != "" {
				return nil, store.ErrInvalid
			}
			v.CombinationID, v.CombinationEnabled = id, enabled
		}
	} else if in.CombinationID != "" {
		return nil, store.ErrInvalid
	}
	if in.ID == "" && in.Rule != nil {
		values = append(values, store.ModelSupplier{Provider: provider, Models: []string{in.Model}, Enabled: true, Rule: *in.Rule})
	}
	return values, nil
}

func (s *Server) previewSuppliers(model string, f feature.Facts, values []store.ModelSupplier, websocket bool) []supplierPreview {
	var policy featurePolicy
	var order []string
	accounts := make(supplierMembers)
	for _, v := range values {
		id := supplierAllocationID(v)
		if len(accounts[id]) == 0 {
			order = append(order, id)
		}
		accounts[id] = append(accounts[id], v)
		if slices.Contains(v.Models, model) {
			policy.includeSupplier(v, model, f)
		}
	}
	results := make([]supplierPreview, 0, len(order))
	p := preparedAPIRequest{model: model, features: f}
	for _, id := range order {
		members := accounts[id]
		v := members[0]
		entry := supplierPreview{ID: id}
		if v.CombinationID != "" {
			if id == previewCombinationID {
				entry.ID = ""
			}
			match, _, conflict := p.matchSupplier(members)
			switch {
			case conflict:
				entry.Conflict = true
				entry.Reason = "组合中有多个成员匹配，请调整规则"
			case !v.CombinationEnabled:
				entry.Reason = "组合已停用"
			case match.ID == "":
				entry.Reason = "组合中没有同时支持该模型和请求功能的成员"
			default:
				entry.MatchedID = match.ID
				v = match
			}
		}
		if entry.Reason == "" {
			entry.Eligible, entry.Reason, entry.MatchedRule = policy.preview(v, model, f)
		}
		// An unavailable transport cannot erase strict reservations or
		// resolve an ambiguous combination by eliminating a member early.
		if websocket && entry.Eligible && !v.OAuth {
			switch {
			case v.ID != "" && !s.supplierWebSocketAvailable(v):
				entry.Eligible, entry.Reason = false, "仅外部 Codex API Key 供应商支持 WebSocket"
			case !v.ResponsesWSEnabled:
				entry.Eligible, entry.Reason = false, "供应商未启用 Responses WebSocket"
			}
		}
		results = append(results, entry)
	}
	return results
}

func (p featurePolicy) preview(v store.ModelSupplier, model string, f feature.Facts) (bool, string, int) {
	switch {
	case !v.Enabled:
		return false, "账号已停用", 0
	case v.OAuth && config.IsGeminiSupplierOnly(model):
		return false, "此模型仅支持 API Key 供应商", 0
	case !slices.Contains(v.Models, model):
		return false, "模型不在账号范围内", 0
	case !supplierSupportsModel(v, model, f.GeminiFormat):
		return false, "所选 Gemini 请求格式不支持该模型", 0
	}
	reason, index := p.selectRoute(v, model, f)
	switch reason {
	case "strict":
		return true, "符合严格分流规则", index
	case "preferred":
		return true, "优先使用，官方账号可兜底", index
	case "fallback":
		return true, "仅在优先账号不可用时兜底", index
	case "matched":
		return true, "命中仅接受的功能", index
	case "supplier", "official":
		return true, "符合规则，可参与常规调度", index
	}
	routes := v.Rule.Rules()
	if len(routes) == 1 {
		return false, routeRejection(routes[0], v.OAuth, model, f), 0
	}
	reasons := make([]string, len(routes))
	for i, route := range routes {
		reasons[i] = fmt.Sprintf("规则 %d %s", i+1, routeRejection(route, v.OAuth, model, f))
	}
	return false, strings.Join(reasons, "；"), 0
}

func routeRejection(route feature.Rule, oauth bool, model string, f feature.Facts) string {
	switch {
	case f.GeminiFormat != "" && !route.AllowsGeminiFormat(f.GeminiFormat, oauth):
		return "未开启所选 Gemini 请求格式"
	case !route.AllowsModel(model):
		return "模型不符合路由规则"
	case route.Excludes(f):
		return "命中排除功能"
	case !oauth && f.ImagesEndpoint() != "" && !slices.Contains(route.Only, f.ImagesEndpoint()):
		return "未在仅接受中选择该 Images 接口"
	case !oauth && f.Present["responses_compact"] && !slices.Contains(route.Only, "responses_compact"):
		return "未在仅接受中选择上下文压缩"
	case !route.AllowsOAuth(f):
		return "未命中仅接受的功能"
	default:
		return "未明确接受全部指定功能"
	}
}
