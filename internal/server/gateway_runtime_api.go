package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

// Only this explicit projection crosses the Owner API. In particular, never
// serialize config.Config or return unvalidated strings from a disabled rollout.
type gatewayRuntimeView struct {
	Defaults         runtimeValues     `json:"defaults"`
	Overrides        runtimeValues     `json:"overrides"`
	Revisions        map[string]int64  `json:"revisions"`
	GeminiModels     []string          `json:"gemini_models"`
	CodexModels      []string          `json:"codex_models"`
	SuppliersEnabled bool              `json:"suppliers_enabled"`
	Errors           map[string]string `json:"errors"`
	InvalidDefaults  []string          `json:"invalid_defaults"`
	HiddenOverrides  map[string]bool   `json:"hidden_overrides"`
}

func (s *Server) gatewayRuntimeView(settings store.GatewayRuntimeSettings) gatewayRuntimeView {
	c := &s.config
	view := gatewayRuntimeView{
		Defaults: runtimeDefaults(c), Revisions: settings.Revisions,
		Errors: make(map[string]string), InvalidDefaults: []string{}, HiddenOverrides: make(map[string]bool),
		GeminiModels: config.AntigravityModels(), CodexModels: []string{}, SuppliersEnabled: c.SuppliersEnabled,
	}
	for _, model := range c.UsagePricing.TokenModelNames() {
		if c.UsagePricing.IsCodexTextModel(model) {
			view.CodexModels = append(view.CodexModels, model)
		}
	}
	sort.Strings(view.GeminiModels)
	if !validRuntimeList(view.Defaults.WSModels, c.UsagePricing.IsCodexTextModel, false) {
		view.InvalidDefaults = append(view.InvalidDefaults, "ws_models")
		view.Defaults.WSModels = []string{}
	}
	if !validRuntimeList(view.Defaults.WSKeyIDs, config.ValidWebSocketKeyID, false) {
		view.InvalidDefaults = append(view.InvalidDefaults, "ws_key_ids")
		view.Defaults.WSKeyIDs = []string{}
	}
	for group, raw := range map[string]json.RawMessage{
		"limits": settings.Limits, "gemini": settings.Gemini, "connect": settings.Connect, "websocket": settings.WebSocket,
	} {
		if emptyOverrides(raw) {
			continue
		}
		// Keep other groups and the switch editable after a catalog change.
		values := view.Overrides
		cfg := s.config
		err := json.Unmarshal(raw, &values)
		// A retired model must not hide a valid Key restriction. Redact only
		// the incompatible lists in the editor. Admission still fails closed.
		if err == nil && group == "websocket" {
			if !validRuntimeList(values.WSModels, c.UsagePricing.IsCodexTextModel, true) {
				view.HiddenOverrides["ws_models"] = true
				values.WSModels = nil
			}
			if !validRuntimeList(values.WSKeyIDs, config.ValidWebSocketKeyID, true) {
				view.HiddenOverrides["ws_key_ids"] = true
				values.WSKeyIDs = nil
			}
			if view.HiddenOverrides["ws_models"] || view.HiddenOverrides["ws_key_ids"] {
				view.Errors[group] = "已隐藏失效的 WebSocket 名单。请重新选择范围或明确恢复继承，其他设置已保留。"
			}
		}
		if err != nil || values.apply(&cfg) != nil {
			for name := range values.fields(group) {
				view.HiddenOverrides[name] = true
			}
			view.Errors[group] = "此组已保存的设置与当前部署不兼容，已隐藏。请重新设置或恢复继承。"
			continue
		}
		view.Overrides = values
		if values.WSIdleTimeout != nil {
			normalized := cfg.ResponsesWebSocketIdleTimeout.String()
			view.Overrides.WSIdleTimeout = &normalized
		}
	}
	for _, field := range view.InvalidDefaults {
		if view.Errors["websocket"] == "" && (field == "ws_models" && view.Overrides.WSModels == nil || field == "ws_key_ids" && view.Overrides.WSKeyIDs == nil) {
			view.Errors["websocket"] = "部分部署名单无效，已隐藏。启用前请修正部署配置或明确指定范围。"
		}
	}
	return view
}

func (s *Server) getGatewayRuntime(w http.ResponseWriter, r *http.Request) {
	settings, err := s.gatewayRuntimeRepo.GatewayRuntimeSettings(r.Context())
	if err != nil {
		internalError(s, w, r, "read gateway runtime", err)
		return
	}
	writeJSON(w, http.StatusOK, s.gatewayRuntimeView(settings))
}

func (s *Server) setGatewayRuntime(w http.ResponseWriter, r *http.Request) {
	group := r.PathValue("group")
	var values runtimeValues
	fields := values.fields(group)
	if fields == nil {
		http.NotFound(w, r)
		return
	}
	if !strictJSONRequest(r) {
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_gateway_request", "网关设置请求必须为 JSON，且不能包含查询参数")
		return
	}
	var revision int64
	var raw json.RawMessage
	if err := decodeExactJSONFields(r, 64<<10, map[string]any{"revision": &revision, "overrides": &raw}); err != nil {
		badJSON(w, r, err)
		return
	}
	if err := decodeExactJSONObject(json.NewDecoder(bytes.NewReader(raw)), fields); err != nil {
		badJSON(w, r, err)
		return
	}
	// The app ID is itself a JSON key. Do not silently accept duplicate IDs.
	if group == "connect" && values.ConnectApps != nil {
		var app struct {
			Apps json.RawMessage `json:"connect_apps"`
		}
		if json.Unmarshal(raw, &app) != nil || rejectDuplicateJSON(app.Apps) != nil {
			httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_gateway_runtime", "官方应用 ID 不能重复")
			return
		}
	}
	if revision < 1 {
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_gateway_runtime", "请提供当前设置版本")
		return
	}
	cfg := s.config
	if err := values.apply(&cfg); err != nil {
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_gateway_runtime", err.Error())
		return
	}
	settings, err := s.gatewayRuntimeRepo.SetGatewayRuntimeSettings(r.Context(), store.SetGatewayRuntimeSettingsParams{
		Group: group, Overrides: raw, Revision: revision, At: time.Now().UTC(),
		ActorUserID: userFrom(r.Context()).ID, ActorSessionID: sessionFrom(r.Context()).ID,
		RequestID: httpx.RequestID(r.Context()), SourceIP: safeIP(r.Context()),
	})
	if errors.Is(err, store.ErrConflict) {
		httpx.WriteError(w, r, 409, "invalid_request_error", "gateway_runtime_conflict", "该组设置已被其他页面修改，请核对后重试")
		return
	}
	if err != nil {
		s.storeWriteError(w, r, "save gateway runtime", err)
		return
	}
	writeJSON(w, http.StatusOK, s.gatewayRuntimeView(settings))
}

// Dashboard reads do not go through API admission. Load only the group they
// depend on, so maintenance and unrelated invalid overrides never lock out an Owner.
func (s *Server) dashboardRuntime(ctx context.Context, group string) (*config.Config, error) {
	if s.gatewayRuntimeRepo == nil {
		return &s.config, nil
	}
	raw, err := s.gatewayRuntimeRepo.GatewayRuntimeGroup(ctx, group)
	if err != nil {
		return nil, err
	}
	return s.gatewayRuntimeSnapshot(raw)
}

func (s *Server) withDashboardRuntime(group string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := s.dashboardRuntime(r.Context(), group)
		if err != nil {
			runtimeUnavailable(w, r)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), runtimeConfigKey{}, c)))
	}
}

func runtimeUnavailable(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusServiceUnavailable, "server_error", "gateway_runtime_unavailable", "网关运行设置暂不可用，请联系管理员检查配置")
}
