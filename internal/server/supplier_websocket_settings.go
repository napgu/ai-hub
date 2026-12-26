package server

import (
	"errors"
	"net/http"

	"github.com/wsw/codex-gateway/internal/egress"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

// Available means this credential can be configured for native WS. It does
// not claim the upstream has been probed or the global rollout is enabled.
type supplierWebSocketDTO struct {
	ResponsesWSEnabled   bool `json:"responses_ws_enabled"`
	ResponsesWSAvailable bool `json:"responses_ws_available"`
}

func (s *Server) supplierWebSocketAvailable(v store.ModelSupplier) bool {
	if v.Provider != store.UpstreamProviderCodex || v.OAuth || v.OwnQuota {
		return false
	}
	version := supplierVersion(v.Provider)
	base, ok := egress.SupplierBaseURL(v.BaseURL, version)
	return ok && base.String() != s.localSupplierBase(version)
}

func (s *Server) supplierWebSocketView(v store.ModelSupplier) supplierWebSocketDTO {
	available := s.supplierWebSocketAvailable(v)
	return supplierWebSocketDTO{ResponsesWSAvailable: available, ResponsesWSEnabled: available && v.ResponsesWSEnabled}
}

func (s *Server) setSupplierWebSocket(w http.ResponseWriter, r *http.Request) {
	provider, id := r.PathValue("provider"), r.PathValue("id")
	if !s.config.SuppliersEnabled || s.store == nil || provider != store.UpstreamProviderCodex || !validUpstreamAccountID(id) {
		http.NotFound(w, r)
		return
	}
	var input struct {
		Revision int64 `json:"revision"`
		Enabled  *bool `json:"enabled"`
	}
	if !cpaJSON(w, r, &input, 1024, "revision", "enabled") {
		return
	}
	if input.Revision < 1 || input.Enabled == nil {
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_supplier_websocket", "请提交供应商版本和 WebSocket 开关状态")
		return
	}
	v, err := s.findScopedModelSupplier(r, provider, id)
	if err != nil {
		s.storeWriteError(w, r, "find supplier for WebSocket setting", err)
		return
	}
	if *input.Enabled && !s.supplierWebSocketAvailable(v) {
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_supplier_websocket", "只有外部 Codex API Key 供应商可以启用 WebSocket")
		return
	}
	repo := s.store.WithUpstreamProvider(provider).WithUpstreamOwner(requestTenant(r))
	err = repo.UpdateSupplierWebSocket(r.Context(), id, input.Revision, *input.Enabled, egressActor(r))
	if errors.Is(err, store.ErrConflict) {
		httpx.WriteError(w, r, 409, "invalid_request_error", "supplier_changed", "供应商配置已变化，请刷新页面后重试")
		return
	}
	if err != nil {
		s.storeWriteError(w, r, "set supplier WebSocket capability", err)
		return
	}
	s.invalidateSupplierSockets(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "account_id": id, "revision": input.Revision + 1, "responses_ws_enabled": *input.Enabled,
	})
}
