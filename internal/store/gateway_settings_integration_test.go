//go:build integration

package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestGatewaySettingsPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Toggling the gateway must never affect other tests using the same database.
	s := informationIntegrationStore(t, ctx)
	owner := globalUsageIntegrationUser(t, ctx, s, "gateway-owner", UserRoleOwner)
	member := globalUsageIntegrationUser(t, ctx, s, "gateway-member", UserRoleMember)
	initial, err := s.GatewaySettings(ctx)
	if err != nil || !initial.Enabled || initial.Revision != 1 || initial.UpdatedAt.IsZero() {
		t.Fatalf("initial gateway settings = %+v, %v", initial, err)
	}
	for _, invalid := range []SetGatewaySettingsParams{
		{ActorUserID: owner.ID},
		{Revision: 1},
		{Revision: 1, ActorUserID: member.ID},
		// A rejected audit insert must roll back the settings change.
		{Revision: 1, ActorUserID: owner.ID, RequestID: "too-short"},
	} {
		if _, err := s.SetGatewaySettings(ctx, invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid write %+v: %v", invalid, err)
		}
	}
	if got, err := s.GatewaySettings(ctx); err != nil || !reflect.DeepEqual(got, initial) {
		t.Fatalf("after rejected changes = %+v, %v", got, err)
	}

	write := SetGatewaySettingsParams{
		Enabled: false, Revision: initial.Revision, ActorUserID: owner.ID,
		At: time.Now().UTC().Truncate(time.Microsecond), SourceIP: "192.0.2.15", RequestID: "gateway-test-request",
	}
	disabled, err := s.SetGatewaySettings(ctx, write)
	if err != nil || disabled.Enabled || disabled.Revision != 2 || !disabled.UpdatedAt.Equal(write.At) {
		t.Fatalf("disable = %+v, %v", disabled, err)
	}
	if _, err := s.SetGatewaySettings(ctx, SetGatewaySettingsParams{
		Enabled: true, Revision: initial.Revision, ActorUserID: owner.ID,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale enable = %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GatewaySettings(ctx); err != nil || !reflect.DeepEqual(got, disabled) {
		t.Fatalf("after reapplying migrations = %+v, %v", got, err)
	}
	events, err := s.ListAuditEvents(ctx, AuditFilter{EventType: "gateway.requests_enabled_changed"})
	if err != nil || len(events) != 1 {
		t.Fatalf("audit events = %+v, %v", events, err)
	}
	event := events[0]
	if !event.Success || event.Severity != "warning" || event.ActorUserID == nil || *event.ActorUserID != owner.ID ||
		event.SourceIP == nil || *event.SourceIP != write.SourceIP || event.RequestID == nil || *event.RequestID != write.RequestID ||
		event.Metadata["previous_enabled"] != true || event.Metadata["enabled"] != false || event.Metadata["revision"] != float64(disabled.Revision) {
		t.Fatalf("unexpected gateway audit = %+v", event)
	}
	restored, err := s.SetGatewaySettings(ctx, SetGatewaySettingsParams{
		Enabled: true, Revision: disabled.Revision, ActorUserID: owner.ID,
	})
	if err != nil || !restored.Enabled || restored.Revision != 3 {
		t.Fatalf("restore = %+v, %v", restored, err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM gateway_settings`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GatewaySettings(ctx); !errors.Is(err, ErrNotFound) || got.Enabled {
		t.Fatalf("missing setting = %+v, %v", got, err)
	}
}
