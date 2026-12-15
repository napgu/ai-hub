package store

import (
	"slices"
	"testing"
)

func TestUsageRouteDropsPrivateAndUnknownValues(t *testing.T) {
	got, reason := usageRoute([]string{"tool:secret", "mcp:secret", "input_audio", "function:secret", "secret", "input_audio"}, "unexpected secret")
	if reason != "" || !slices.Equal(got, []string{"input_audio"}) {
		t.Fatalf("unexpected route %v %q", got, reason)
	}
	for _, code := range []string{"supplier", "matched", "strict", "preferred", "official", "fallback", "unavailable", "state_conflict"} {
		got, reason := usageRoute(nil, code)
		if got == nil || len(got) != 0 || reason != code {
			t.Fatalf("unexpected route for %s: %v %q", code, got, reason)
		}
	}
}
