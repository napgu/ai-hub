package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

type trendReader struct {
	user       string
	boundaries []time.Time
	err        error
}

func (f *trendReader) UsageTrend(_ context.Context, user string, boundaries []time.Time) ([]store.UsageInterval, error) {
	f.user = user
	f.boundaries = boundaries
	return []store.UsageInterval{{Requests: 2, InputTokens: 100, OutputTokens: 4, ChargedUSD: "0.000000000012"}, {ChargedUSD: "0"}}, f.err
}

func TestUsageTrendIsSessionScoped(t *testing.T) {
	const path = "/admin/usage/trend?"
	params := url.Values{"scope": {"self"}, "boundary": {"2026-03-08T00:00:00-05:00", "2026-03-09T00:00:00-04:00", "2026-03-10T00:00:00-04:00"}}
	for _, role := range []string{store.UserRoleOwner, store.UserRoleMember} {
		s, _ := newBillingSourceTestServer(t, role, nil)
		reader := &trendReader{}
		s.usageTrendRepo = reader
		request := func(q string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, usageModelsRequest(t, path+q))
			return w
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+params.Encode(), nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated response %d", w.Code)
		}
		for _, q := range []string{"scope=self", "scope=self&boundary=no&boundary=dates", params.Encode() + "&user_id=someone", strings.Replace(params.Encode(), "scope=self", "scope=manage", 1), "scope=self&boundary=2026-01-02T01:00:00Z&boundary=2026-01-02T00:00:00Z", "scope=self&boundary=2026-01-01T00:00:00Z&boundary=2026-01-04T00:00:00Z"} {
			if w := request(q); w.Code != http.StatusBadRequest {
				t.Fatalf("%s: got %d", q, w.Code)
			}
		}
		if reader.user != "" {
			t.Fatal("invalid request reached store")
		}
		w = request(params.Encode())
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || reader.user != "self-1" || len(reader.boundaries) != 3 || reader.boundaries[1].Sub(reader.boundaries[0]) != 23*time.Hour {
			t.Fatalf("status=%d reader=%+v body=%s", w.Code, reader, w.Body)
		}
		var body struct {
			Daily []usageTrendDay `json:"daily"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body.Daily) != 2 || body.Daily[0].Tokens != 104 || body.Daily[0].ChargedUSD != "0.000000000012" || body.Daily[1].Requests != 0 {
			t.Fatalf("unexpected trend %s", w.Body)
		}
		reader.err = errors.New("private database detail")
		if w := request(params.Encode()); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), reader.err.Error()) {
			t.Fatalf("read failed: %d %s", w.Code, w.Body)
		}
	}
}

func TestUsageTrendLimitsRange(t *testing.T) {
	var values []string
	for i := 0; i < 32; i++ {
		values = append(values, time.Date(2026, 10, i+1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339))
	}
	if usageDayBoundaries(values[:31]) == nil || usageDayBoundaries(values) != nil {
		t.Fatal("expected a 30 day maximum")
	}
}
