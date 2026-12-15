//go:build integration

package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestUsageFeatureRoutingPostgresIntegration(t *testing.T) {
	ctx := t.Context()
	s := informationIntegrationStore(t, ctx)
	user, device, key := billingIntegrationPrincipal(t, ctx, s, "usage-features")
	now := time.Now().UTC().Truncate(time.Microsecond)
	initial, err := s.BeginUsageRequest(ctx, BeginUsageRequestParams{
		RequestID: "route-audio-video", UserID: user.ID, DeviceID: device.ID, APIKeyID: key.ID,
		Model: "gpt-5-codex", Endpoint: "responses", RequestedAt: now,
	})
	if err != nil || initial.RouteFeatures == nil || len(initial.RouteFeatures) > 0 || initial.RouteReason != "" {
		t.Fatalf("initial route = %v %q, %v", initial.RouteFeatures, initial.RouteReason, err)
	}
	completion := CompleteUsageRequestParams{
		RequestID: initial.RequestID, State: "completed", HTTPStatus: 200, CompletedAt: now.Add(time.Second),
		RouteReason:   "strict",
		RouteFeatures: []string{"video_read", "function:private_tool", "input_audio", "mcp:private", "input_audio"},
	}
	want := []string{"input_audio", "video_read"}
	for range 2 {
		got, err := s.CompleteUsageRequest(ctx, completion)
		if err != nil || got.RouteReason != "strict" || !slices.Equal(got.RouteFeatures, want) {
			t.Fatalf("completed route = %v %q, %v", got.RouteFeatures, got.RouteReason, err)
		}
		// Retry a completion after the original SQL statement may have committed.
		completion.RouteFeatures = want
	}
	for _, change := range []func(*CompleteUsageRequestParams){
		func(p *CompleteUsageRequestParams) { p.RouteFeatures = []string{"input_audio"} },
		func(p *CompleteUsageRequestParams) { p.RouteReason = "fallback" },
	} {
		changed := completion
		change(&changed)
		if _, err := s.CompleteUsageRequest(ctx, changed); !errors.Is(err, ErrConflict) {
			t.Fatalf("different route accepted on completion replay: %v", err)
		}
	}
	rows, err := s.ListUsageRequests(ctx, UsageFilter{UserID: user.ID})
	if err != nil || len(rows) != 1 || rows[0].RouteReason != "strict" || !slices.Equal(rows[0].RouteFeatures, want) {
		t.Fatalf("persisted route = %+v, %v", rows, err)
	}
}
