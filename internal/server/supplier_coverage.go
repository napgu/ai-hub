package server

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

type coverageRow struct {
	supplierPreview
	Endpoint string            `json:"endpoint"`
	Features []string          `json:"features"`
	Declared []string          `json:"declared,omitempty"`
	Details  []supplierPreview `json:"details,omitempty"`
}

type coverageReport struct {
	Model   string            `json:"model"`
	Models  []string          `json:"models"`
	Labels  map[string]string `json:"labels"`
	Rows    []coverageRow     `json:"rows"`
	Limited bool              `json:"limited"`
}

// coverage inspects only the chosen combination, including unsaved edits.
// Use the same ownership checks and request matching as the simulator, but
// do not make coverage depend on unrelated suppliers in this user's pool.
func (h ruleHandler) coverage(w http.ResponseWriter, r *http.Request) {
	if !h.available(r) {
		http.NotFound(w, r)
		return
	}
	var in simulateSupplierInput
	if !cpaJSON(w, r, &in, supplierRuleBodyLimit, "member_ids", "combination_id", "rules", "model", "gemini_format") {
		return
	}
	provider := r.PathValue("provider")
	if in.Model != "" && !validModel(in.Model) || len(in.MemberIDs) < 2 || len(in.MemberIDs) > store.MaxUpstreamAllocationCandidates ||
		len(in.Rules) > len(in.MemberIDs) || in.GeminiFormat != "" && (provider != store.UpstreamProviderAntigravity ||
		in.GeminiFormat != feature.GeminiNative && in.GeminiFormat != feature.GeminiResponses) {
		invalidSupplierRule(w, r)
		return
	}
	for _, draft := range in.Rules {
		if !slices.Contains(in.MemberIDs, draft.ID) {
			invalidSupplierRule(w, r)
			return
		}
	}
	models, err := h.dashboardSupplierModels(r)
	if err != nil {
		runtimeUnavailable(w, r)
		return
	}
	values, err := h.accounts(r, models)
	if err != nil {
		internalError(h.Server, w, r, "read combination coverage", err)
		return
	}
	values, err = in.drafts(provider, false, values)
	if err == store.ErrNotFound {
		httpx.WriteError(w, r, http.StatusNotFound, "invalid_request_error", "supplier_not_found", "找不到上游账号或组合")
		return
	}
	if err != nil {
		invalidSupplierRule(w, r)
		return
	}
	id := in.CombinationID
	if id == "" {
		id = previewCombinationID
	}
	var members []store.ModelSupplier
	for _, v := range values {
		if v.CombinationID == id {
			members = append(members, v)
			for _, name := range v.Models {
				if !slices.Contains(models, name) {
					models = append(models, name)
				}
			}
		}
	}
	// On first open the dashboard's saved Gemini mappings may still
	// mention disabled models. Choose from the current, filtered catalog.
	if in.Model == "" {
		for _, v := range members {
			if len(v.Models) > 0 {
				in.Model = v.Models[0]
				break
			}
		}
		if in.Model == "" && len(models) > 0 {
			in.Model = models[0]
		}
	}
	if len(members) != len(in.MemberIDs) || !slices.Contains(models, in.Model) {
		invalidSupplierRule(w, r)
		return
	}
	if provider == store.UpstreamProviderAntigravity && in.GeminiFormat == "" {
		in.GeminiFormat = feature.GeminiNative
	}
	report := h.combinationCoverage(provider, in.Model, in.GeminiFormat, members)
	report.Model, report.Models = in.Model, models
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) combinationCoverage(provider, model, format string, members []store.ModelSupplier) coverageReport {
	report := coverageReport{Labels: make(map[string]string)}
	keys := make(map[string]bool)
	cost := 0
	for _, v := range members {
		for _, rule := range v.Rule.Rules() {
			cost += 1 + len(rule.Only) + len(rule.Exclude) + len(rule.OnlyModels) + len(rule.ExcludeModels)
			if !rule.AllowsModel(model) || !supplierSupportsModel(v, model, format) || format != "" && !rule.AllowsGeminiFormat(format, false) {
				continue
			}
			for _, ids := range [][]string{rule.Only, rule.Exclude} {
				for _, key := range ids {
					keys[key] = true
				}
			}
		}
	}
	selectors := slices.Sorted(maps.Keys(keys))
	// Bound both CPU and response size for large combinations. Every
	// compatible endpoint gets a separate budget, even after truncation.
	limit := max(1, min(128, 65536/max(cost, 1)))
	for _, def := range feature.Catalog(provider) {
		report.Labels[def.ID] = def.Label
	}
	endpoints := feature.Endpoints(provider)
	if provider == store.UpstreamProviderCodex && config.ModelFamilyOf(model) == config.ModelFamilyGPT {
		endpoints = append(endpoints, "responses_ws")
		report.Labels["responses_ws"] = "Responses WebSocket"
	}
	for _, endpoint := range endpoints {
		if config.IsImageModel(model) != strings.HasPrefix(endpoint, "images_") {
			continue
		}
		cases, limited := feature.CoverageCases(provider, endpoint, format, selectors, limit)
		report.Limited = report.Limited || limited
		for _, f := range cases {
			row := coverageRow{supplierPreview: s.previewSuppliers(model, f, members, endpoint == "responses_ws")[0], Endpoint: endpoint,
				Features: slices.Sorted(maps.Keys(f.Present)), Declared: slices.Sorted(maps.Keys(f.Declared))}
			if !row.Eligible && row.MatchedID == "" {
				// Explain both sides of a conflict or why no member matches.
				// Cap diagnostic text even for combinations of hundreds of keys.
				var policy featurePolicy
				for _, m := range members {
					policy.includeSupplier(m, model, f)
				}
				for _, m := range members {
					if row.Conflict && (!supplierSupportsModel(m, model, format) || !m.Rule.AllowsRequest(model, f, false)) {
						continue
					}
					eligible, reason, rule := policy.preview(m, model, f)
					row.Details = append(row.Details, supplierPreview{ID: m.ID, Eligible: eligible, Reason: reason, MatchedRule: rule})
					if len(row.Details) == 4 {
						break
					}
				}
			}
			report.Rows = append(report.Rows, row)
		}
	}
	return report
}
