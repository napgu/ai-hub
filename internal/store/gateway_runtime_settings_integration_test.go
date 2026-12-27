//go:build integration

package store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestGatewayRuntimeSettingsPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := informationIntegrationStore(t, ctx)
	owner := globalUsageIntegrationUser(t, ctx, s, "runtime-owner", UserRoleOwner)
	member := globalUsageIntegrationUser(t, ctx, s, "runtime-member", UserRoleMember)
	initial, err := s.GatewayRuntimeSettings(ctx)
	if err != nil || string(initial.Limits) != "{}" || string(initial.Connect) != "{}" ||
		string(initial.Gemini) != "{}" || string(initial.WebSocket) != "{}" ||
		!reflect.DeepEqual(initial.Revisions, map[string]int64{"limits": 1, "connect": 1, "gemini": 1, "websocket": 1}) {
		t.Fatalf("initial overrides = %+v, %v", initial, err)
	}
	// Use maintenance mode while making changes. Saving a group must never
	// enable the gateway or advance the independent maintenance revision.
	disabled, err := s.SetGatewaySettings(ctx, SetGatewaySettingsParams{ActorUserID: owner.ID, Revision: 1})
	if err != nil {
		t.Fatal(err)
	}
	empty := json.RawMessage(`{}`)
	for _, invalid := range []SetGatewayRuntimeSettingsParams{
		{Group: "other", Revision: 1, ActorUserID: owner.ID, Overrides: empty},
		{Group: "limits", ActorUserID: owner.ID, Overrides: empty},
		{Group: "limits", Revision: 1, ActorUserID: member.ID, Overrides: empty},
		{Group: "limits", Revision: 1, ActorUserID: owner.ID, Overrides: json.RawMessage(`{"ws_enabled":true}`)},
		{Group: "limits", Revision: 1, ActorUserID: owner.ID, Overrides: json.RawMessage(`[]`)},
		{Group: "limits", Revision: 1, ActorUserID: owner.ID, Overrides: json.RawMessage(`null`)},
		// Force the audit insert to fail after the group write.
		{Group: "limits", Revision: 1, ActorUserID: owner.ID, Overrides: empty, RequestID: "too-short"},
	} {
		if _, err := s.SetGatewayRuntimeSettings(ctx, invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid write %+v: %v", invalid, err)
		}
	}
	if got, err := s.GatewayRuntimeSettings(ctx); err != nil || !reflect.DeepEqual(got, initial) {
		t.Fatalf("after rejected changes = %+v, %v", got, err)
	}

	// Submit all groups from revision 1 together, plus one stale limits write.
	overrides := map[string]string{
		"limits":    `{"key_concurrent":8}`,
		"connect":   `{"connect_apps":{"app":"Private Label"}}`,
		"gemini":    `{"gemini_models":[]}`,
		"websocket": `{"ws_enabled":false,"ws_key_ids":["00000000-0000-4000-8000-000000000001"]}`,
	}
	groups := []string{"limits", "connect", "gemini", "websocket", "limits"}
	writes := make(chan error, len(groups))
	for _, group := range groups {
		go func() {
			raw := json.RawMessage(overrides[group])
			if group == "limits" {
				raw = json.RawMessage(`{"key_concurrent":8,"user_concurrent":null,"global_concurrent":null}`)
			}
			_, err := s.SetGatewayRuntimeSettings(ctx, SetGatewayRuntimeSettingsParams{
				Group: group, Overrides: raw, Revision: 1,
				ActorUserID: owner.ID, SourceIP: "192.0.2.15", RequestID: "runtime-test-request",
			})
			writes <- err
		}()
	}
	conflicts := 0
	for range groups {
		if err := <-writes; errors.Is(err, ErrConflict) {
			conflicts++
		} else if err != nil {
			t.Errorf("save group: %v", err)
		}
	}
	if conflicts != 1 {
		t.Fatalf("got %d conflicts, want 1", conflicts)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GatewaySettings(ctx); err != nil || !reflect.DeepEqual(got, disabled) {
		t.Fatalf("independent switch = %+v, %v", got, err)
	}
	got, err := s.GatewayRuntimeSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for group, raw := range map[string]json.RawMessage{
		"limits": got.Limits, "connect": got.Connect, "gemini": got.Gemini, "websocket": got.WebSocket,
	} {
		var want, actual any
		if json.Unmarshal([]byte(overrides[group]), &want) != nil || json.Unmarshal(raw, &actual) != nil ||
			!reflect.DeepEqual(want, actual) || got.Revisions[group] != 2 {
			t.Fatalf("wrong group %s at revision %d: %s", group, got.Revisions[group], raw)
		}
	}
	for _, includeSocket := range []bool{false, true} {
		admission, err := s.GatewayAdmission(ctx, includeSocket)
		expected := GatewayRuntimeSettings{Limits: got.Limits, Gemini: got.Gemini}
		if includeSocket {
			expected.WebSocket = got.WebSocket
		}
		if err != nil || admission.Enabled || !reflect.DeepEqual(admission.Runtime, expected) {
			t.Fatalf("admission settings (socket=%v) = %+v, %v", includeSocket, admission, err)
		}
		data, err := json.Marshal(admission)
		var public map[string]any
		if err != nil || json.Unmarshal(data, &public) != nil || len(public) != 3 {
			t.Fatalf("runtime data escaped in the switch response: %s", data)
		}
	}
	for group, expected := range map[string]json.RawMessage{"connect": got.Connect, "gemini": got.Gemini} {
		if raw, err := s.GatewayRuntimeGroup(ctx, group); err != nil || !reflect.DeepEqual(raw, expected) {
			t.Fatalf("dashboard %s = %s, %v", group, raw, err)
		}
	}
	if _, err := s.GatewayRuntimeGroup(ctx, "websocket"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unexpected dashboard group: %v", err)
	}
	events, err := s.ListAuditEvents(ctx, AuditFilter{EventType: "gateway.runtime_settings_changed"})
	if err != nil || len(events) != 4 {
		t.Fatalf("unexpected audit count = %d, %v", len(events), err)
	}
	for _, event := range events {
		if !event.Success || event.Severity != "warning" || event.ActorUserID == nil || *event.ActorUserID != owner.ID ||
			event.RequestID == nil || *event.RequestID != "runtime-test-request" || event.SourceIP == nil || *event.SourceIP != "192.0.2.15" ||
			overrides[event.SubjectID] == "" || len(event.Metadata) != 2 || event.Metadata["group"] != event.SubjectID ||
			event.Metadata["revision"] != float64(2) {
			t.Fatalf("unexpected audit event: %+v", event)
		}
	}
	reset, err := s.SetGatewayRuntimeSettings(ctx, SetGatewayRuntimeSettingsParams{
		Group: "limits", Revision: 2, ActorUserID: owner.ID,
		Overrides: json.RawMessage(`{"key_concurrent":null,"user_concurrent":null,"global_concurrent":null}`),
	})
	if err != nil || string(reset.Limits) != "{}" || reset.Revisions["limits"] != 3 ||
		!reflect.DeepEqual(reset.WebSocket, got.WebSocket) || reset.Revisions["websocket"] != 2 {
		t.Fatalf("reset limits = %+v, %v", reset, err)
	}
	cleared, err := s.SetGatewayRuntimeSettings(ctx, SetGatewayRuntimeSettingsParams{
		Group: "connect", Revision: 2, ActorUserID: owner.ID, Overrides: json.RawMessage(`{"connect_apps":{}}`),
	})
	var apps struct {
		ConnectApps map[string]string `json:"connect_apps"`
	}
	if err != nil || json.Unmarshal(cleared.Connect, &apps) != nil || apps.ConnectApps == nil || len(apps.ConnectApps) != 0 {
		t.Fatalf("cleared application list must remain explicit: %s, %v", cleared.Connect, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET status='disabled',disabled_at=now() WHERE id=$1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGatewayRuntimeSettings(ctx, SetGatewayRuntimeSettingsParams{
		Group: "limits", Revision: 3, ActorUserID: owner.ID, Overrides: empty,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("disabled Owner change = %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM gateway_runtime_settings`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GatewayAdmission(ctx, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing overrides must fail admission: %v", err)
	}
	if got, err := s.GatewaySettings(ctx); err != nil || !reflect.DeepEqual(got, disabled) {
		t.Fatalf("missing overrides changed switch availability: %+v, %v", got, err)
	}
}

func TestGatewayRuntimeUpgradePreservesMaintenancePostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := newInformationIntegrationStore(t, ctx)
	migrations, err := EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	// Both singleton tables are independent of other application data.
	for _, migration := range migrations {
		switch migration.Name {
		case "0073_gateway_settings.sql":
			if _, err := s.db.ExecContext(ctx, migration.SQL); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE gateway_settings SET enabled=false, revision=9`); err != nil {
				t.Fatal(err)
			}
		case "0083_gateway_runtime_settings.sql":
			if _, err := s.db.ExecContext(ctx, migration.SQL); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := s.GatewaySettings(ctx)
	if err != nil || got.Enabled || got.Revision != 9 {
		t.Fatalf("upgraded gateway settings = %+v, %v", got, err)
	}
	if admission, err := s.GatewayAdmission(ctx, false); err != nil || admission.Enabled || string(admission.Runtime.Limits) != "{}" {
		t.Fatalf("upgraded admission = %+v, %v", admission, err)
	}
}
