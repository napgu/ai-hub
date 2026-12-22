package server

import (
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

func (p *featurePolicy) include(rule feature.Rule, facts feature.Facts) {
	if rule.Policy != "strict" && rule.Policy != "fallback" {
		return
	}
	for _, id := range rule.Hits(facts) {
		if p.required == nil {
			p.required = make(map[string]bool)
		}
		p.required[id] = true
		p.strict = p.strict || rule.Policy == "strict"
	}
}

// decision returns the audit reason, or "" when the supplier cannot serve
// this request. The simulator and live scheduler use the same decision.
func (p featurePolicy) decision(rule feature.Rule, facts feature.Facts) string {
	if !rule.Allows(facts) {
		return ""
	}
	if len(p.required) > 0 {
		hits := rule.Hits(facts)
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
	if len(rule.Only) > 0 {
		return "matched"
	}
	return "supplier"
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
	if slices.Contains(rule.Exclude, "responses") {
		return false
	}
	for _, id := range rule.Only {
		if id != "responses_compact" && id != "images_generations" && id != "images_edits" && !strings.HasPrefix(id, "alpha_") {
			return true
		}
	}
	return len(rule.Only) == 0
}

func offersImages(rule feature.Rule) bool {
	return rule.Allows(feature.ImagesFacts("images.generations", false)) ||
		rule.Allows(feature.ImagesFacts("images.edits", false))
}

type simulateSupplierInput struct {
	Model    string        `json:"model"`
	Features []string      `json:"features"`
	Declared []string      `json:"declared"`
	ID       string        `json:"id"`
	Rule     *feature.Rule `json:"rule"`
}

type supplierPreview struct {
	ID       string `json:"id"`
	Eligible bool   `json:"eligible"`
	Reason   string `json:"reason"`
}

func (in simulateSupplierInput) facts(provider string) (feature.Facts, bool) {
	f := feature.Facts{Present: map[string]bool{}, Declared: map[string]bool{}}
	if len(in.Features)+len(in.Declared) > 2*feature.MaxRuleIDs {
		return f, false
	}
	for _, id := range in.Features {
		f.Present[id] = true
	}
	for _, id := range in.Declared {
		f.Declared[id] = true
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
func (s *Server) simulateSupplierRules(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if !s.config.SuppliersEnabled || s.store == nil || !cpaProvider(provider) {
		http.NotFound(w, r)
		return
	}
	var in simulateSupplierInput
	if !cpaJSON(w, r, &in, 96<<10, "model", "features", "declared", "id", "rule") {
		return
	}
	f, ok := in.facts(provider)
	if !ok || !validModel(in.Model) || (f.ImagesEndpoint() != "") != config.IsImageModel(in.Model) ||
		in.ID != "" && !validUpstreamAccountID(in.ID) || in.Rule != nil && in.Rule.Validate(provider) != nil {
		invalidSupplierRule(w, r)
		return
	}
	values, err := s.store.WithUpstreamProvider(provider).WithUpstreamOwner(requestTenant(r)).ModelSuppliers(r.Context())
	if err != nil {
		internalError(s, w, r, "preview supplier rules", err)
		return
	}
	found := in.ID == ""
	for i := range values {
		if values[i].ID == in.ID {
			found = true
			if in.Rule != nil {
				values[i].Rule = *in.Rule
			}
		}
	}
	if !found {
		httpx.WriteError(w, r, 404, "invalid_request_error", "supplier_not_found", "找不到供应商")
		return
	}
	if in.ID == "" && in.Rule != nil {
		values = append(values, store.ModelSupplier{Models: []string{in.Model}, Enabled: true, Rule: *in.Rule})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": previewSuppliers(in.Model, f, values)})
}

func previewSuppliers(model string, f feature.Facts, values []store.ModelSupplier) []supplierPreview {
	var policy featurePolicy
	for _, v := range values {
		if slices.Contains(v.Models, model) {
			policy.include(v.Rule, f)
		}
	}
	results := make([]supplierPreview, 0, len(values))
	for _, v := range values {
		entry := supplierPreview{ID: v.ID}
		switch {
		case !v.Enabled:
			entry.Reason = "供应商已停用"
		case !slices.Contains(v.Models, model):
			entry.Reason = "模型不在供应商范围内"
		case v.Rule.Excludes(f):
			entry.Reason = "命中排除功能"
		case f.ImagesEndpoint() != "" && !slices.Contains(v.Rule.Only, f.ImagesEndpoint()):
			entry.Reason = "未在仅接受中选择该 Images 接口"
		case !v.Rule.Allows(f):
			entry.Reason = "未命中仅接受的功能"
		default:
			reason := policy.decision(v.Rule, f)
			entry.Eligible = reason != ""
			switch reason {
			case "strict":
				entry.Reason = "符合严格分流规则"
			case "preferred":
				entry.Reason = "优先使用，官方账号可兜底"
			case "matched":
				entry.Reason = "命中仅接受的功能"
			case "supplier":
				entry.Reason = "符合规则，可参与常规调度"
			default:
				entry.Reason = "未明确接受全部指定功能"
			}
		}
		results = append(results, entry)
	}
	return results
}
