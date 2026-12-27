package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

type gatewaySettingsRepository interface {
	GatewayAdmission(context.Context, bool) (store.GatewaySettings, error)
	GatewaySettings(context.Context) (store.GatewaySettings, error)
	SetGatewaySettings(context.Context, store.SetGatewaySettingsParams) (store.GatewaySettings, error)
}

// Read the shared switch for every new request. Site content is cached and
// cannot be used for admission. In-flight requests retain their normal
// lifecycle, including CPA callbacks and settlement.
func (s *Server) admitGatewayRequest(w http.ResponseWriter, r *http.Request) *http.Request {
	socket := r.Method == http.MethodGet && r.URL.Path == "/v1/responses"
	settings, err := s.gatewaySettingsRepo.GatewayAdmission(r.Context(), socket)
	if err != nil {
		s.logger.Error("read gateway settings", "request_id", httpx.RequestID(r.Context()), "error", fmt.Sprintf("%T", err))
		httpx.WriteError(w, r, http.StatusServiceUnavailable, "server_error", "gateway_settings_unavailable", "网关服务状态暂不可用，请稍后重试")
		return nil
	}
	if !settings.Enabled {
		httpx.WriteError(w, r, http.StatusServiceUnavailable, "server_error", "gateway_maintenance", "网关维护中，停止服务")
		return nil
	}
	// A WebSocket turn re-enters admission with the handshake context.
	// Always replace its snapshot, even when all overrides have been reset.
	rt := settings.Runtime
	cfg, err := s.gatewayRuntimeSnapshot(rt.Limits, rt.Gemini, rt.WebSocket)
	if err != nil {
		runtimeUnavailable(w, r)
		return nil
	}
	return r.WithContext(context.WithValue(r.Context(), runtimeConfigKey{}, cfg))
}

func (s *Server) publicGatewayStatus(w http.ResponseWriter, r *http.Request) {
	settings, err := s.gatewaySettingsRepo.GatewaySettings(r.Context())
	if err != nil {
		internalError(s, w, r, "read public gateway status", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": settings.Enabled})
}

func (s *Server) gatewaySettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.gatewaySettingsRepo.GatewaySettings(r.Context())
	if err != nil {
		internalError(s, w, r, "read gateway settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) setGatewaySettings(w http.ResponseWriter, r *http.Request) {
	if !strictJSONRequest(r) {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_gateway_request", "网关设置请求必须为 JSON，且不能包含查询参数")
		return
	}
	var enabled *bool
	var revision *int64
	if err := decodeExactJSONFields(r, 1<<10, map[string]any{
		"enabled": &enabled, "revision": &revision,
	}); err != nil {
		badJSON(w, r, err)
		return
	}
	if enabled == nil || revision == nil || *revision < 1 {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_gateway_settings", "请提供开关状态和当前设置版本")
		return
	}
	settings, err := s.gatewaySettingsRepo.SetGatewaySettings(r.Context(), store.SetGatewaySettingsParams{
		Enabled: *enabled, Revision: *revision, At: time.Now().UTC(),
		ActorUserID: userFrom(r.Context()).ID, ActorSessionID: sessionFrom(r.Context()).ID,
		RequestID: httpx.RequestID(r.Context()), SourceIP: safeIP(r.Context()),
	})
	if errors.Is(err, store.ErrConflict) {
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "gateway_settings_conflict", "网关开关已被修改，请刷新后重试")
		return
	}
	if err != nil {
		s.storeWriteError(w, r, "set gateway settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}
