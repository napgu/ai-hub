package server

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

// Preserve the original per-rule allowance when saving the whole set.
const supplierRuleBodyLimit int64 = (64 << 10) * feature.MaxRoutes

// The credential type is fixed at route registration, never supplied by the
// browser. OAuth management stays available with API Key suppliers disabled.
type ruleHandler struct {
	*Server
	oauth bool
}

func (h ruleHandler) available(r *http.Request) bool {
	return h.store != nil && cpaProvider(r.PathValue("provider")) && (h.oauth ||
		h.config.SuppliersEnabled && (requestTenant(r) == "" || marketplaceFrom(r.Context()).AllowMemberSuppliers))
}

// Manual model selection, rule editing and both pools in a simulation
// use the same protocol catalog, including live Gemini restrictions.
func (s *Server) dashboardSupplierModels(r *http.Request) ([]string, error) {
	ctx, provider := r.Context(), r.PathValue("provider")
	if provider == store.UpstreamProviderAntigravity {
		cfg, err := s.dashboardRuntime(ctx, "gemini")
		if err != nil {
			return nil, err
		}
		ctx = context.WithValue(ctx, runtimeConfigKey{}, cfg)
	}
	return s.supplierModels(ctx, provider), nil
}

func (h ruleHandler) accounts(r *http.Request, models []string) ([]store.ModelSupplier, error) {
	provider := r.PathValue("provider")
	repo := h.store.WithUpstreamProvider(provider).WithUpstreamOwner(requestTenant(r))
	if !h.oauth {
		values, err := repo.ModelSuppliers(r.Context())
		if err == nil && provider == store.UpstreamProviderAntigravity {
			// Discovery may predate a gateway restriction. Filter this view
			// without rewriting stored capabilities or widening saved rules.
			for i := range values {
				for _, names := range values[i].GeminiModels {
					for id := range names {
						if !slices.Contains(models, id) {
							delete(names, id)
						}
					}
				}
				values[i].Models = slices.DeleteFunc(values[i].Models, func(model string) bool {
					return !slices.Contains(models, model)
				})
			}
		}
		return values, err
	}
	values, err := repo.OAuthRules(r.Context())
	// CPA validates real-time availability. The offline editor may only
	// offer models configured for this protocol.
	for i := range values {
		values[i].Models = models
	}
	return values, err
}

// Keep the management response explicit. The underlying supplier also holds
// its base URL and encrypted key, neither of which belongs in the rule editor.
type supplierRuleDTO struct {
	supplierWebSocketDTO
	ID            string             `json:"id"`
	Models        []string           `json:"models"`
	GeminiModels  store.GeminiModels `json:"gemini_models,omitempty"`
	Enabled       bool               `json:"enabled"`
	Revision      int64              `json:"revision"`
	Rule          feature.Rule       `json:"rule"`
	CombinationID string             `json:"combination_id,omitempty"`
}

func (h ruleHandler) list(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if !h.available(r) || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	models, err := h.dashboardSupplierModels(r)
	if err != nil {
		runtimeUnavailable(w, r)
		return
	}
	values, err := h.accounts(r, models)
	if err != nil {
		internalError(h.Server, w, r, "read upstream routing rules", err)
		return
	}
	suppliers := make([]supplierRuleDTO, 0, len(values))
	for _, v := range values {
		suppliers = append(suppliers, supplierRuleDTO{
			supplierWebSocketDTO: h.supplierWebSocketView(v),
			ID:                   v.ID, Models: v.Models, GeminiModels: v.GeminiModels, Enabled: v.Enabled, Revision: v.Revision, Rule: v.Rule, CombinationID: v.CombinationID,
		})
	}
	result := map[string]any{"catalog": feature.Catalog(provider), "models": models, "suppliers": suppliers}
	if provider == store.UpstreamProviderAntigravity && !h.oauth {
		result["gemini_aliases"] = geminiAliasOptions(models)
	}
	writeJSON(w, http.StatusOK, result)
}

func invalidSupplierRule(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_supplier_rule", "功能路由无效，请检查模型、功能、匹配方式和调度策略")
}

func (h ruleHandler) save(w http.ResponseWriter, r *http.Request) {
	provider, id := r.PathValue("provider"), r.PathValue("id")
	if !h.available(r) || !validUpstreamAccountID(id) {
		http.NotFound(w, r)
		return
	}
	var input struct {
		Rule     *feature.Rule `json:"rule"`
		Revision int64         `json:"revision"`
	}
	if !cpaJSON(w, r, &input, supplierRuleBodyLimit, "revision", "rule") {
		return
	}
	// Clearing a rule requires an explicit {}. A partial or malformed request
	// must never open a previously restricted supplier to all traffic.
	if input.Revision <= 0 || input.Rule == nil || input.Rule.Validate(provider) != nil {
		invalidSupplierRule(w, r)
		return
	}
	repo := h.store.WithUpstreamProvider(provider).WithUpstreamOwner(requestTenant(r))
	save := repo.ReplaceModelSupplierRule
	if h.oauth {
		save = repo.ReplaceOAuthRule
	}
	err := save(r.Context(), id, input.Revision, *input.Rule, egressActor(r))
	if writeSupplierOverlap(w, r, err) {
		return
	}
	if errors.Is(err, store.ErrConflict) {
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "supplier_changed", "账号配置已变化，请刷新页面后重试")
		return
	}
	if err != nil {
		h.storeWriteError(w, r, "save upstream routing rule", err)
		return
	}
	if !h.oauth {
		h.invalidateSupplierSockets(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "account_id": id, "revision": input.Revision + 1, "rule": input.Rule,
	})
}
