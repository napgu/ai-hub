package config

import (
	"strings"
	"testing"
)

func TestConnectApps(t *testing.T) {
	setValidLoadEnvironment(t)
	t.Setenv("GATEWAY_CONNECT_APPS", `{"baichuan_writer":"写作助手"}`)
	cfg, err := Load()
	if err != nil || cfg.ConnectApps["baichuan_writer"] != "写作助手" {
		t.Fatalf("load official app names: %v", err)
	}
	if apps, err := parseConnectApps(""); err != nil || len(apps) != 0 {
		t.Fatal("expected no default official IDs")
	}
	for _, raw := range []string{`null`, `[]`, `{"thirdparty_test":"test"}`, `{"bad id":"test"}`, `{"writer":" "}`, `{"writer":"x\u202ey"}`} {
		if _, err := parseConnectApps(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if ValidConnectApp("thirdparty_", "测试") || ValidConnectApp("reader", strings.Repeat("书", 81)) ||
		!ValidConnectApp("thirdparty_writer", strings.Repeat("书", 80)) {
		t.Fatal("incorrect Connect ID or name bounds")
	}
}
