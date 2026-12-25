package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/store"
)

func TestUsageRequestJSONHidesUpstreamAccountAttribution(t *testing.T) {
	accountID := "0123456789abcdef"
	raw, err := json.Marshal(store.UsageRequest{RequestID: "request-1", UpstreamAccountID: &accountID})
	if err != nil {
		t.Fatal(err)
	}
	if text := string(raw); strings.Contains(text, "UpstreamAccount") || strings.Contains(text, accountID) {
		t.Fatalf("personal usage JSON leaked upstream account attribution: %s", text)
	}
}

func TestSummarizeUsageDoesNotDoubleCountCachedOrReasoning(t *testing.T) {
	status := 200
	ttft := int64(10)
	duration := int64(100)
	summary := summarizeUsage([]store.UsageRequest{
		{HTTPStatus: &status, State: "completed", InputTokens: 100, CachedInputTokens: 80, OutputTokens: 50, ReasoningTokens: 25, TTFTMillis: &ttft, DurationMillis: &duration},
	})
	if summary.Tokens != 150 {
		t.Fatalf("tokens were double-counted: %+v", summary)
	}
	if summary.CacheRate != .8 || summary.ErrorRate != 0 {
		t.Fatalf("unexpected rates: %+v", summary)
	}
}

func TestSummaryFromStorePreservesExactUsageAmounts(t *testing.T) {
	summary := summaryFromStore(store.UsageSummary{
		RequestCount: 2, InputTokens: 100, CachedInputTokens: 80,
		OutputTokens: 50, ReasoningTokens: 25,
		OriginalCostUSD: "111111111.000000000001", ChargedUSD: "123456789.000001",
	})
	if summary.Tokens != 150 {
		t.Fatalf("tokens = %d, want input + output only", summary.Tokens)
	}
	if summary.OriginalCostUSD != "111111111.000000000001" || summary.ChargedUSD != "123456789.000001" {
		t.Fatalf("usage amounts lost precision: %+v", summary)
	}
}

func TestPercentile95NearestRank(t *testing.T) {
	values := make([]int64, 100)
	for i := range values {
		values[i] = int64(i + 1)
	}
	if got := percentile95(values); got != 95 {
		t.Fatalf("p95 = %d", got)
	}
}

func TestSummarizeUsageExcludesDegradedFromErrorRate(t *testing.T) {
	statusOK := 200
	statusBad := 503
	code := "upstream_error"
	summary := summarizeUsage([]store.UsageRequest{
		{State: "completed", HTTPStatus: &statusOK},
		{State: "degraded", HTTPStatus: &statusOK},
		{State: "failed", HTTPStatus: &statusOK},
		{State: "cancelled", HTTPStatus: &statusOK},
		{State: "completed", HTTPStatus: &statusBad},
		{State: "completed", HTTPStatus: &statusOK, ErrorCode: &code},
	})
	if summary.Requests != 6 || summary.ErrorRate != float64(4)/6 {
		t.Fatalf("summary = %+v, want four errors out of six", summary)
	}
}

func TestUsageWorkspaceScope(t *testing.T) {
	for _, tc := range []struct {
		role, scope, expectedUser string
		includeUpstream           bool
	}{
		{store.UserRoleOwner, "&scope=manage", "other", true},
		{store.UserRoleOwner, "", "me", false},
		{store.UserRoleOwner, "&scope=self", "me", false},
		{store.UserRoleOwner, "&scope=unknown", "me", false},
		{store.UserRoleOwner, "&scope=manage&scope=self", "me", false},
		{store.UserRoleOwner, "&scope=manage&scope=manage", "me", false},
		{store.UserRoleOwner, "&scope=manage&scope=%ZZ", "me", false},
		{store.UserRoleMember, "&scope=self", "me", false},
		{store.UserRoleMember, "&scope=manage", "me", false},
	} {
		r := httptest.NewRequest("GET", "/admin/usage.csv?user_id=other"+tc.scope, nil)
		r = r.WithContext(context.WithValue(r.Context(), userContextKey, store.User{ID: "me", Role: tc.role}))
		filter, err := (&Server{}).usageFilter(r)
		if err != nil || filter.UserID != tc.expectedUser || managementUsage(r) != tc.includeUpstream {
			t.Fatalf("role %s scope %s: filter=%+v upstream=%v err=%v", tc.role, tc.scope, filter, managementUsage(r), err)
		}
		w := httptest.NewRecorder()
		writeUsageCSV(w, nil, managementUsage(r), nil)
		if strings.Contains(w.Body.String(), "upstream_account_id") != tc.includeUpstream {
			t.Fatalf("unexpected CSV columns for %s scope %s", tc.role, tc.scope)
		}
	}
}
