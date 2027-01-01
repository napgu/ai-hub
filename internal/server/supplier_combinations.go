package server

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

func writeSupplierOverlap(w http.ResponseWriter, r *http.Request, err error) bool {
	var clash *store.SupplierOverlapError
	if !errors.As(err, &clash) {
		return false
	}
	details := slices.Sorted(maps.Keys(clash.Facts.Present))
	if clash.Facts.GeminiFormat != "" {
		details = append(details, "Gemini 格式 "+clash.Facts.GeminiFormat)
	}
	if len(clash.Facts.Declared) > 0 {
		details = append(details, "声明 "+strings.Join(slices.Sorted(maps.Keys(clash.Facts.Declared)), "、"))
	}
	if clash.Model != "" {
		details = append(details, "模型 "+clash.Model)
	}
	message := fmt.Sprintf("供应商 %s 的规则 %d 和 %s 的规则 %d 可同时接收同一请求（%s），请调整功能路由", clash.First, clash.FirstRule, clash.Second, clash.SecondRule, strings.Join(details, "、"))
	httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "supplier_overlap", message)
	return true
}

func (s *Server) supplierCombination(w http.ResponseWriter, r *http.Request) {
	provider, id := r.PathValue("provider"), r.PathValue("id")
	if !s.config.SuppliersEnabled || s.store == nil || !cpaProvider(provider) || id != "" && !validUpstreamAccountID(id) {
		http.NotFound(w, r)
		return
	}
	preview := strings.HasSuffix(r.URL.Path, "/preview")
	dissolve := r.Method == http.MethodDelete
	var in store.SupplierCombination
	allowed := []string{"name", "members", "revision", "access_mode"}
	if dissolve {
		allowed = []string{"revision"}
	}
	if preview {
		allowed = append(allowed, "id")
	}
	if !cpaJSON(w, r, &in, 1<<20, allowed...) {
		return
	}
	if !preview {
		in.ID = id
	}
	repo := s.store.WithUpstreamProvider(provider).WithUpstreamOwner(requestTenant(r))
	out, err := repo.SaveSupplierCombination(r.Context(), in, preview, dissolve, egressActor(r))
	if writeSupplierOverlap(w, r, err) {
		return
	}
	switch {
	case errors.Is(err, store.ErrCombinationMemberUnavailable):
		httpx.WriteError(w, r, 409, "invalid_request_error", "supplier_disabled", "组合成员必须已启用，且未被管理员停用")
	case errors.Is(err, store.ErrConflict):
		httpx.WriteError(w, r, 409, "invalid_request_error", "supplier_changed", "组合或供应商已变化，或账号已加入其他组合，请刷新后重试")
	case errors.Is(err, store.ErrInvalid):
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_combination", "请检查组合名称、成员、功能路由和可用范围，至少选择两个不同的供应商")
	case err != nil:
		s.storeWriteError(w, r, "save supplier combination", err)
	case preview:
		writeJSON(w, 200, map[string]bool{"valid": true})
	default:
		s.supplierRuntime.mu.Lock()
		if dissolve {
			s.supplierRuntime.dropIdleLocked(out.ID)
		}
		for _, m := range in.Members {
			s.supplierRuntime.dropIdleLocked(m.ID)
		}
		s.supplierRuntime.mu.Unlock()
		s.invalidateSupplierSockets(out.ID)
		for _, m := range in.Members {
			s.invalidateSupplierSockets(m.ID)
		}
		writeJSON(w, 200, map[string]any{"id": out.ID, "revision": out.Revision})
	}
}
