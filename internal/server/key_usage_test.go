package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

func TestKeyUsageDailyLimits(t *testing.T) {
	at := time.Date(2027, 1, 3, 1, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	for _, tc := range []struct{ key, user, want int64 }{
		{1000, 2000, 100}, {1000, 0, 880}, {0, 2000, 100}, {100, 2000, 0}, {0, 0, -1},
	} {
		k, a := usageDailyRequests(tc.key, 120, at), usageDailyRequests(tc.user, 1900, at)
		if !k.ResetsAt.Equal(time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)) || k.Unlimited != (tc.key == 0) || (k.Limit == nil) != k.Unlimited || (k.Remaining == nil) != k.Unlimited {
			t.Fatalf("key limit: %+v", k)
		}
		got := effectiveDailyRemaining(k, a)
		if (got == nil) != (tc.want < 0) || got != nil && *got != tc.want {
			t.Fatalf("limits %+v, remaining %v", tc, got)
		}
	}
	for _, amount := range []string{"0", "0.000000000001", "999999999999999999.123456789012"} {
		result := formatKeyUsage(store.KeyUsageSnapshot{AsOf: at, Funding: &store.UsageFundingSnapshot{ReferenceRemainingUSD: amount}}, store.QuotaLimits{})
		body, err := json.Marshal(result)
		if err != nil || !strings.Contains(string(body), `"remaining":`+amount+`,`) || result.Scope != "account" || !result.IsValid {
			t.Fatalf("reference %s: %s, %v", amount, body, err)
		}
	}
}

func TestKeyUsageRequestGuards(t *testing.T) {
	h := newResponsesWebSocketTestHarness(t)
	for _, tc := range []struct {
		path   string
		status int
		reason string
	}{
		{"/v1/usage?user_id=other", 400, "invalid_usage_query"},
		{"/v1/usage?api_key=secret", 400, "invalid_usage_query"},
		{"/v1/usage", 401, "invalid_api_key"},
		{"/v1/usage", 403, "usage_requires_key"},
		{"/v1/usage", 503, "usage_api_disabled"},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "owner"})
		if tc.status == 403 {
			r = r.WithContext(context.WithValue(r.Context(), sellerQuotaHopKey{}, sellerQuotaHop{}))
		}
		h.server.config.UsageAPIDisabled = tc.status == 503
		w := httptest.NewRecorder()
		h.handler.ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.reason) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("guard %s: %d %s", tc.reason, w.Code, w.Body)
		}
	}
	if h.upstreamCalls.Load() != 0 {
		t.Fatal("usage guards contacted an upstream")
	}
}
