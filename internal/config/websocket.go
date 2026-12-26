package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (c *Config) loadResponsesWebSockets() error {
	enabled, err := strconv.ParseBool(envDefault("GATEWAY_RESPONSES_WEBSOCKETS", "false"))
	if err != nil {
		return errors.New("GATEWAY_RESPONSES_WEBSOCKETS must be a boolean")
	}
	c.ResponsesWebSockets = enabled
	c.ResponsesWebSocketSuppliers, err = strconv.ParseBool(envDefault("GATEWAY_RESPONSES_WEBSOCKET_SUPPLIERS", "false"))
	if err != nil {
		return errors.New("GATEWAY_RESPONSES_WEBSOCKET_SUPPLIERS must be a boolean")
	}
	c.ResponsesWebSocketModels = webSocketList("GATEWAY_RESPONSES_WEBSOCKET_MODELS")
	c.ResponsesWebSocketKeyIDs = webSocketList("GATEWAY_RESPONSES_WEBSOCKET_KEY_IDS")
	c.ResponsesWebSocketMaxConnections = 64
	c.ResponsesWebSocketMaxPerKey = 4
	if err := envPositiveInt("GATEWAY_RESPONSES_WEBSOCKET_MAX_CONNECTIONS", &c.ResponsesWebSocketMaxConnections); err != nil {
		return err
	}
	if err := envPositiveInt("GATEWAY_RESPONSES_WEBSOCKET_MAX_PER_KEY", &c.ResponsesWebSocketMaxPerKey); err != nil {
		return err
	}
	idle, err := time.ParseDuration(envDefault("GATEWAY_RESPONSES_WEBSOCKET_IDLE_TIMEOUT", "5m"))
	if err != nil || idle <= 0 {
		return errors.New("GATEWAY_RESPONSES_WEBSOCKET_IDLE_TIMEOUT must be a positive duration")
	}
	c.ResponsesWebSocketIdleTimeout = idle
	return nil
}

// Preserve empty entries for validation. In particular, a malformed key list
// such as "," must never be interpreted as permission for every key.
func webSocketList(name string) []string {
	raw := os.Getenv(name)
	if raw == "" {
		return nil
	}
	items := strings.Split(raw, ",")
	for i := range items {
		items[i] = strings.TrimSpace(items[i])
	}
	return items
}

func (c Config) validateResponsesWebSockets() error {
	if !c.ResponsesWebSockets {
		return nil
	}
	if len(c.ResponsesWebSocketModels) == 0 {
		return errors.New("GATEWAY_RESPONSES_WEBSOCKET_MODELS is required when WebSockets are enabled")
	}
	for _, model := range c.ResponsesWebSocketModels {
		if ModelFamilyOf(model) != ModelFamilyGPT || IsImageModel(model) || !c.UsagePricing.IsManageableModel(model) {
			return errors.New("GATEWAY_RESPONSES_WEBSOCKET_MODELS requires exact priced Codex text model IDs")
		}
	}
	for _, key := range c.ResponsesWebSocketKeyIDs {
		id, err := uuid.Parse(key)
		if err != nil || id == uuid.Nil || id.String() != key {
			return errors.New("GATEWAY_RESPONSES_WEBSOCKET_KEY_IDS requires lowercase API key UUIDs")
		}
	}
	if c.ResponsesWebSocketMaxConnections < 1 || c.ResponsesWebSocketMaxPerKey < 1 || c.ResponsesWebSocketIdleTimeout <= 0 {
		return errors.New("Responses WebSocket connection limits and idle timeout must be positive")
	}
	return nil
}
