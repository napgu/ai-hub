package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/store"
)

type gatewayRuntimeRepository interface {
	GatewayRuntimeGroup(context.Context, string) (json.RawMessage, error)
	GatewayRuntimeSettings(context.Context) (store.GatewayRuntimeSettings, error)
	SetGatewayRuntimeSettings(context.Context, store.SetGatewayRuntimeSettingsParams) (store.GatewayRuntimeSettings, error)
}

// Nil inherits the deployment value. Empty lists explicitly allow all
// eligible models/keys, while an empty app map removes all official labels.
type runtimeValues struct {
	KeyConcurrent    *int              `json:"key_concurrent"`
	UserConcurrent   *int              `json:"user_concurrent"`
	GlobalConcurrent *int              `json:"global_concurrent"`
	ConnectApps      map[string]string `json:"connect_apps"`
	GeminiModels     []string          `json:"gemini_models"`
	WSEnabled        *bool             `json:"ws_enabled"`
	WSSuppliers      *bool             `json:"ws_suppliers"`
	WSModels         []string          `json:"ws_models"`
	WSKeyIDs         []string          `json:"ws_key_ids"`
	WSMaxConnections *int              `json:"ws_max_connections"`
	WSMaxPerKey      *int              `json:"ws_max_per_key"`
	WSIdleTimeout    *string           `json:"ws_idle_timeout"`
}

func (v *runtimeValues) fields(group string) map[string]any {
	switch group {
	case "limits":
		return map[string]any{"key_concurrent": &v.KeyConcurrent, "user_concurrent": &v.UserConcurrent, "global_concurrent": &v.GlobalConcurrent}
	case "connect":
		return map[string]any{"connect_apps": &v.ConnectApps}
	case "gemini":
		return map[string]any{"gemini_models": &v.GeminiModels}
	case "websocket":
		return map[string]any{
			"ws_enabled": &v.WSEnabled, "ws_suppliers": &v.WSSuppliers, "ws_models": &v.WSModels,
			"ws_key_ids": &v.WSKeyIDs, "ws_max_connections": &v.WSMaxConnections,
			"ws_max_per_key": &v.WSMaxPerKey, "ws_idle_timeout": &v.WSIdleTimeout,
		}
	}
	return nil
}

func runtimeDefaults(c *config.Config) runtimeValues {
	models := slices.Sorted(maps.Keys(c.AntigravityModelRoutes))
	if len(models) == len(config.AntigravityModels()) {
		models = []string{}
	}
	timeout := c.ResponsesWebSocketIdleTimeout.String()
	apps := c.ConnectApps
	if apps == nil {
		apps = map[string]string{}
	}
	return runtimeValues{
		KeyConcurrent: &c.Limits.KeyConcurrent, UserConcurrent: &c.Limits.UserConcurrent, GlobalConcurrent: &c.Limits.GlobalConcurrent,
		ConnectApps: apps, GeminiModels: append([]string{}, models...),
		WSEnabled: &c.ResponsesWebSockets, WSSuppliers: &c.ResponsesWebSocketSuppliers,
		WSModels: append([]string{}, c.ResponsesWebSocketModels...), WSKeyIDs: append([]string{}, c.ResponsesWebSocketKeyIDs...),
		WSMaxConnections: &c.ResponsesWebSocketMaxConnections, WSMaxPerKey: &c.ResponsesWebSocketMaxPerKey, WSIdleTimeout: &timeout,
	}
}

// Deployments historically allowed repeated entries. Reject duplicates only
// in newly supplied lists, so an unrelated override cannot break an upgrade.
func validRuntimeList(list []string, valid func(string) bool, unique bool) bool {
	var seen map[string]bool
	if unique {
		seen = make(map[string]bool, len(list))
	}
	for _, item := range list {
		if seen[item] || !valid(item) {
			return false
		}
		if unique {
			seen[item] = true
		}
	}
	return true
}

func (v *runtimeValues) validGeminiSelection() bool {
	return validRuntimeList(v.GeminiModels, config.IsAntigravityModel, true)
}

// Apply only to a request-local copy. All lists and maps replace rather than
// mutate shared startup values, so an in-flight request keeps one policy.
func (v *runtimeValues) apply(c *config.Config) error {
	for _, field := range []struct{ value, target *int }{
		{v.KeyConcurrent, &c.Limits.KeyConcurrent}, {v.UserConcurrent, &c.Limits.UserConcurrent},
		{v.GlobalConcurrent, &c.Limits.GlobalConcurrent}, {v.WSMaxConnections, &c.ResponsesWebSocketMaxConnections},
		{v.WSMaxPerKey, &c.ResponsesWebSocketMaxPerKey},
	} {
		if field.value != nil {
			if *field.value < 1 || *field.value > math.MaxInt32 {
				return errors.New("并发和连接上限须为 1 到 2147483647 的整数")
			}
			*field.target = *field.value
		}
	}
	if v.ConnectApps != nil {
		for id, name := range v.ConnectApps {
			if strings.HasPrefix(id, config.ThirdPartyAppPrefix) || !config.ValidConnectApp(id, name) {
				return errors.New("请检查官方应用 ID 和名称，官方应用不能使用 thirdparty_ 前缀")
			}
		}
		c.ConnectApps = v.ConnectApps
	}
	if v.GeminiModels != nil {
		if !v.validGeminiSelection() {
			return errors.New("请选择已审核的 Gemini 原生模型，且不能重复")
		}
		models := v.GeminiModels
		if len(models) == 0 {
			models = config.AntigravityModels()
		}
		c.AntigravityModelRoutes = make(map[string]string, len(models))
		for _, model := range models {
			c.AntigravityModelRoutes[model] = model
		}
	}
	if v.WSEnabled != nil {
		c.ResponsesWebSockets = *v.WSEnabled
	}
	if v.WSSuppliers != nil {
		c.ResponsesWebSocketSuppliers = *v.WSSuppliers
	}
	if v.WSModels != nil {
		c.ResponsesWebSocketModels = v.WSModels
	}
	if v.WSKeyIDs != nil {
		c.ResponsesWebSocketKeyIDs = v.WSKeyIDs
	}
	if v.WSIdleTimeout != nil {
		idle, err := time.ParseDuration(*v.WSIdleTimeout)
		if err != nil || idle <= 0 {
			return errors.New("空闲超时须为正时长，例如 90s 或 5m")
		}
		c.ResponsesWebSocketIdleTimeout = idle
	}
	// A disabled legacy deployment may have unvalidated lists. Validate
	// explicit selections even when disabled, and inherited lists on enable.
	if (v.WSModels != nil || (v.WSEnabled != nil && c.ResponsesWebSockets)) && !validRuntimeList(c.ResponsesWebSocketModels, c.UsagePricing.IsCodexTextModel, v.WSModels != nil) {
		return errors.New("WebSocket 模型必须为已定价的 Codex 文本模型，且不能重复")
	}
	if (v.WSKeyIDs != nil || (v.WSEnabled != nil && c.ResponsesWebSockets)) && !validRuntimeList(c.ResponsesWebSocketKeyIDs, config.ValidWebSocketKeyID, v.WSKeyIDs != nil) {
		return errors.New("请使用不重复的小写 API Key UUID，不能填写密钥原文")
	}
	return nil
}

type runtimeConfigKey struct{}

func (s *Server) runtimeConfig(ctx context.Context) *config.Config {
	if c, ok := ctx.Value(runtimeConfigKey{}).(*config.Config); ok {
		return c
	}
	return &s.config
}

func emptyOverrides(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(raw, []byte("{}"))
}

func (s *Server) gatewayRuntimeSnapshot(groups ...json.RawMessage) (*config.Config, error) {
	var values runtimeValues
	changed := false
	for _, raw := range groups {
		if emptyOverrides(raw) {
			continue
		}
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		changed = true
	}
	if !changed {
		return &s.config, nil
	}
	c := s.config
	// A model retirement must not turn an explicit list into "all", or
	// disable other protocols. Hide Gemini until the Owner repairs the group.
	if len(values.GeminiModels) > 0 && !values.validGeminiSelection() {
		c.AntigravityModelRoutes = nil
		values.GeminiModels = nil
	}
	if err := values.apply(&c); err != nil {
		return nil, err
	}
	return &c, nil
}
