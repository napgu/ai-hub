package server

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

func TestRelayUsageQueryDates(t *testing.T) {
	for _, path := range []string{"/dashboard/billing/usage", "/v1/dashboard/billing/usage"} {
		for raw, want := range map[string]bool{
			"": true, "?": false,
			"?start_date=2024-02-29&end_date=2024-02-29":                       true,
			"?end_date=2027-01-02&start_date=2026-12-31":                       true,
			"?start_date=2027-02-29&end_date=2027-03-01":                       false,
			"?start_date=2027-01-03&end_date=2027-01-02":                       false,
			"?start_date=2027-01-02":                                           false,
			"?start_date=2027-01-01&end_date=2027-01-02&key=x":                 false,
			"?start_date=2027-01-01&end_date=2027-01-02&start_date=2027-01-01": false,
			"?start_date=%&end_date=2027-01-02":                                false,
		} {
			u, err := url.Parse(path + raw)
			if err != nil || validUsageQuery(u) != want {
				t.Errorf("date query %q: want %v, err=%v", raw, want, err)
			}
		}
	}
	for _, path := range []string{"/v1/usage", "/v1/usage/me", "/dashboard/billing/subscription", "/api/status", "/api/usage/token/"} {
		u := &url.URL{Path: path, RawQuery: "start_date=2027-01-01&end_date=2027-01-02"}
		if validUsageQuery(u) {
			t.Fatalf("%s accepted a date filter", path)
		}
	}
}

func TestRelayUsageAmounts(t *testing.T) {
	for _, tc := range []struct {
		reference string
		want      int64
	}{
		{"0", 0}, {"21.50", 10750000}, {"0.000001999999", 0}, {"0.000002000001", 1}, {"1.999999999999", 999999},
		{"18014398509.481982", maxExactUnits}, {"18014398509.481984", -1}, {"-0.000001", -1}, {"NaN", -1}, {"999999999999999999", -1},
	} {
		got, err := relayQuota(tc.reference)
		if (tc.want < 0) != (err != nil) || err == nil && tc.want != got {
			t.Fatalf("%s -> %d, %v", tc.reference, got, err)
		}
	}
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	m := store.UsageMonth{AsOf: start, PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0), ChargedUSD: "0.000000000001"}
	r := "0.099999999999"
	sub, err := legacyAmounts(m, &r)
	if err != nil || sub.HardLimitUSD != "0.100000000000" || sub.TotalUsage != "" {
		t.Fatalf("dollar basis: %+v, %v", sub, err)
	}
	cost, err := legacyAmounts(m, nil)
	if err != nil || cost.TotalUsage != "0.0000000001" || cost.HardLimitUSD != "" {
		t.Fatalf("fractional cents: %+v, %v", cost, err)
	}
	m.ChargedUSD = "0"
	zero, _ := legacyAmounts(m, nil)
	body, err := json.Marshal(zero)
	if err != nil || !strings.Contains(string(body), `"total_usage":0.`) || strings.Contains(string(body), "hard_limit_usd") {
		t.Fatalf("zero usage: %s %v", body, err)
	}
	for _, invalid := range []string{"-1", "NaN", "999999999999999999"} {
		if _, err := legacyAmounts(m, &invalid); err == nil {
			t.Errorf("accepted bad reference %q", invalid)
		}
		if _, err := legacyAmounts(store.UsageMonth{ChargedUSD: invalid}, nil); err == nil {
			t.Errorf("accepted bad charge %q", invalid)
		}
	}
	m.PeriodStart, m.PeriodEnd = m.PeriodEnd, m.PeriodEnd.AddDate(0, 1, 0)
	next, _ := legacyAmounts(m, nil)
	if next.PeriodStart != sub.PeriodEnd || next.PeriodStart == sub.PeriodStart {
		t.Fatal("could not detect month change between two reads")
	}
}

func TestRelayUsageGuards(t *testing.T) {
	h := newResponsesWebSocketTestHarness(t)
	for _, path := range []string{"/api/usage/token", "/api/usage/token/", "/api/status", "/dashboard/billing/subscription", "/v1/dashboard/billing/usage"} {
		for _, disabled := range []bool{false, true} {
			h.server.config.UsageAPIDisabled = disabled
			w := httptest.NewRecorder()
			h.handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			want := 401
			if disabled {
				want = 503
			} else if path == "/api/status" {
				want = 200
				if strings.TrimSpace(w.Body.String()) != `{"data":{"quota_per_unit":500000},"success":true}` {
					t.Fatalf("public status response: %s", w.Body)
				}
			}
			if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("path %q disabled %t: %d", path, disabled, w.Code)
			}
		}
	}
	if h.upstreamCalls.Load() != 0 {
		t.Fatal("relay billing contacted an upstream")
	}
}
