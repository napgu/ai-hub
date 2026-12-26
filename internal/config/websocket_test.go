package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResponsesWebSocketConfig(t *testing.T) {
	setValidLoadEnvironment(t)
	for _, suffix := range []string{"S", "_SUPPLIERS", "_MODELS", "_KEY_IDS", "_MAX_CONNECTIONS", "_MAX_PER_KEY", "_IDLE_TIMEOUT"} {
		t.Setenv("GATEWAY_RESPONSES_WEBSOCKET"+suffix, "")
	}
	cfg, err := Load()
	if err != nil || cfg.ResponsesWebSockets || cfg.ResponsesWebSocketSuppliers || len(cfg.ResponsesWebSocketModels) != 0 ||
		len(cfg.ResponsesWebSocketKeyIDs) != 0 || cfg.ResponsesWebSocketMaxConnections != 64 ||
		cfg.ResponsesWebSocketMaxPerKey != 4 || cfg.ResponsesWebSocketIdleTimeout != 5*time.Minute {
		t.Fatalf("unexpected WebSocket defaults, err=%v", err)
	}
	const keyID = "81f14db1-b748-4399-8b4f-f8a673fab031"
	t.Setenv("GATEWAY_RESPONSES_WEBSOCKETS", "true")
	t.Setenv("GATEWAY_RESPONSES_WEBSOCKET_SUPPLIERS", "true")
	cfg, err = Load()
	if err != nil || !cfg.ResponsesWebSockets || len(cfg.ResponsesWebSocketModels) != 0 {
		t.Fatalf("empty WS model list should allow all eligible models, err=%v", err)
	}
	t.Setenv("GATEWAY_RESPONSES_WEBSOCKET_MODELS", "gpt-5.4, gpt-5.4-mini")
	t.Setenv("GATEWAY_RESPONSES_WEBSOCKET_KEY_IDS", " "+keyID+" ")
	t.Setenv("GATEWAY_RESPONSES_WEBSOCKET_MAX_CONNECTIONS", "12")
	t.Setenv("GATEWAY_RESPONSES_WEBSOCKET_MAX_PER_KEY", "2")
	t.Setenv("GATEWAY_RESPONSES_WEBSOCKET_IDLE_TIMEOUT", "90s")
	cfg, err = Load()
	if err != nil || !cfg.ResponsesWebSockets || !cfg.ResponsesWebSocketSuppliers || !slices.Equal(cfg.ResponsesWebSocketModels, []string{"gpt-5.4", "gpt-5.4-mini"}) ||
		!slices.Equal(cfg.ResponsesWebSocketKeyIDs, []string{keyID}) || cfg.ResponsesWebSocketMaxConnections != 12 ||
		cfg.ResponsesWebSocketMaxPerKey != 2 || cfg.ResponsesWebSocketIdleTimeout != 90*time.Second {
		t.Fatalf("unexpected WebSocket configuration, err=%v", err)
	}
	t.Setenv("GATEWAY_RESPONSES_WEBSOCKET_KEY_IDS", "")
	if cfg, err := Load(); err != nil || len(cfg.ResponsesWebSocketKeyIDs) != 0 {
		t.Fatalf("unrestricted rollout, err=%v", err)
	}

	for _, tt := range []struct{ name, value string }{
		{"GATEWAY_RESPONSES_WEBSOCKETS", "yes"},
		{"GATEWAY_RESPONSES_WEBSOCKET_SUPPLIERS", "yes"},
		{"GATEWAY_RESPONSES_WEBSOCKET_MODELS", "*"},
		{"GATEWAY_RESPONSES_WEBSOCKET_MODELS", " , "},
		{"GATEWAY_RESPONSES_WEBSOCKET_MODELS", "gpt-5.4,"},
		{"GATEWAY_RESPONSES_WEBSOCKET_MODELS", "family:gpt"},
		{"GATEWAY_RESPONSES_WEBSOCKET_MODELS", "gpt-unknown"},
		{"GATEWAY_RESPONSES_WEBSOCKET_MODELS", DefaultImageModel},
		{"GATEWAY_RESPONSES_WEBSOCKET_MODELS", InternalGovernanceModel},
		{"GATEWAY_RESPONSES_WEBSOCKET_MODELS", AntigravityPublicModel},
		{"GATEWAY_RESPONSES_WEBSOCKET_KEY_IDS", " , "},
		{"GATEWAY_RESPONSES_WEBSOCKET_KEY_IDS", "cgk_v1_do_not_log"},
		{"GATEWAY_RESPONSES_WEBSOCKET_MAX_CONNECTIONS", "-1"},
		{"GATEWAY_RESPONSES_WEBSOCKET_MAX_PER_KEY", "0"},
		{"GATEWAY_RESPONSES_WEBSOCKET_IDLE_TIMEOUT", "0s"},
		{"GATEWAY_RESPONSES_WEBSOCKET_IDLE_TIMEOUT", "30"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.name, tt.value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tt.name) || strings.Contains(err.Error(), "cgk_v1") {
				t.Fatalf("expected a redacted configuration error for %s, got %v", tt.name, err)
			}
		})
	}
}
