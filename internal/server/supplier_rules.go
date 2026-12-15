package server

import (
	"errors"
	"net/http"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

// Keep the management response explicit. The underlying supplier also holds
// its base URL and encrypted key, neither of which belongs in the rule editor.
type supplierRuleDTO struct {
	ID       string       `json:"id"`
	Models   []string     `json:"models"`
	Enabled  bool         `json:"enabled"`
	Revision int64        `json:"revision"`
	Rule     feature.Rule `json:"rule"`
}

func (s *Server) listSupplierRules(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if !s.config.SuppliersEnabled || s.store == nil || !cpaProvider(provider) || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	values, err := s.store.WithUpstreamProvider(provider).WithUpstreamOwner(requestTenant(r)).ModelSuppliers(r.Context())
	if err != nil {
		internalError(s, w, r, "read API key supplier rules", err)
		return
	}
	suppliers := make([]supplierRuleDTO, 0, len(values))
	for _, v := range values {
		suppliers = append(suppliers, supplierRuleDTO{
			ID: v.ID, Models: v.Models, Enabled: v.Enabled, Revision: v.Revision, Rule: v.Rule,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"catalog": feature.Catalog(provider), "suppliers": suppliers})
}

func invalidSupplierRule(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_supplier_rule", "供应商功能路由无效，请检查功能、匹配方式和调度策略")
}

func (s *Server) saveSupplierRule(w http.ResponseWriter, r *http.Request) {
	provider, id := r.PathValue("provider"), r.PathValue("id")
	if !s.config.SuppliersEnabled || s.store == nil || !cpaProvider(provider) || !validUpstreamAccountID(id) {
		http.NotFound(w, r)
		return
	}
	var input struct {
		Rule     *feature.Rule `json:"rule"`
		Revision int64         `json:"revision"`
	}
	if !cpaJSON(w, r, &input, 64<<10, "revision", "rule") {
		return
	}
	// Clearing a rule requires an explicit {}. A partial or malformed request
	// must never open a previously restricted supplier to all traffic.
	if input.Revision <= 0 || input.Rule == nil || input.Rule.Validate(provider) != nil {
		invalidSupplierRule(w, r)
		return
	}
	repo := s.store.WithUpstreamProvider(provider).WithUpstreamOwner(requestTenant(r))
	err := repo.ReplaceModelSupplierRule(r.Context(), id, input.Revision, *input.Rule, egressActor(r))
	if errors.Is(err, store.ErrConflict) {
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "supplier_changed", "供应商配置已变化，请刷新页面后重试")
		return
	}
	if err != nil {
		s.storeWriteError(w, r, "save API key supplier rule", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "account_id": id, "revision": input.Revision + 1, "rule": input.Rule,
	})
}
