//go:build integration

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func queryUsage(t *testing.T, s *Server, token, path string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if (status != 0 && w.Code != status) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || (token != "" && strings.Contains(w.Body.String(), token)) {
		t.Fatalf("usage %s: status %d, expected %d, cache %q", path, w.Code, status, w.Header().Get("Cache-Control"))
	}
	return w
}

func seedUsageCharge(t *testing.T, f alphaSearchHTTPFixture, keyID string, at time.Time, amount string, tokens int) {
	t.Helper()
	db := f.s.store.DB()
	requestID := uuid.NewString()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO usage_requests
		(request_id,user_id,api_key_id,key_prefix,model,endpoint,state,http_status,requested_at,completed_at,input_tokens,cached_input_tokens,output_tokens,reasoning_tokens)
		SELECT $1,user_id,id,key_prefix,'usage-model','responses','completed',200,$3,$3,$4,1,5,1 FROM api_keys WHERE id=$2`,
		requestID, keyID, at, tokens); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO billing_ledger_entries
		(user_id,entry_type,amount_usd,cash_delta_usd,request_id,model,actual_cost_usd,charged_usd,group_charged_usd,personal_charged_usd,uncovered_usd,reason,usage_requested_at)
		VALUES ($1,'usage_charge',$2::numeric,0,$3,'usage-model',$2::numeric,$2::numeric,0,$2::numeric,0,'usage test',$4)`, f.owner.ID, amount, requestID, at); err != nil {
		t.Fatal(err)
	}
}

func TestKeyUsageHTTP(t *testing.T) {
	f := newAlphaSearchHTTPFixture(t)
	f.s.config.Limits.UserRequestsPerDay = 5
	other := invitationResponse(t, f.send(t, "POST", "/admin/api-keys", map[string]string{"name": "second-private"}, f.cookie, 201))
	second := other["api_key"].(string)
	day := time.Now().UTC().Truncate(24 * time.Hour)
	db := f.s.store.DB()
	seedUsageCharge(t, f, f.keyID, day, "1.25", 20)
	seedUsageCharge(t, f, other["id"].(string), day, "0.25", 100)
	seedUsageCharge(t, f, f.keyID, day.Add(-time.Second), "10", 900)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO quota_counters (quota_day,scope_type,scope_id,requests_reserved)
		VALUES ($1,'key',$2,3),($1,'user',$3,4)`, day.Format(time.DateOnly), f.keyID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var counts string
		if err := db.QueryRowContext(t.Context(), `SELECT json_build_array(
			(SELECT count(*) FROM usage_requests),(SELECT count(*) FROM billing_ledger_entries),
			(SELECT sum(requests_reserved) FROM quota_counters),(SELECT count(*) FROM quota_counters))::text`).Scan(&counts); err != nil {
			t.Fatal(err)
		}
		return counts
	}
	before := state()
	read := func(token string) keyUsageResponse {
		t.Helper()
		w := queryUsage(t, f.s, token, "/v1/usage", http.StatusOK)
		var result keyUsageResponse
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{f.owner.ID, f.keyID, "second-private", second, "usage-model", "user_id", "key_prefix"} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatal("private field in usage response")
			}
		}
		if result.Scope == "key" && strings.Contains(w.Body.String(), `"account"`) {
			t.Fatal("account field in key-only response")
		}
		return result
	}
	window := time.Now().Truncate(time.Minute)
	a, b := read(f.token), read(second)
	if a.Object != "watermiao.usage" || a.Scope != "account" || a.Key.ExpiresAt == nil || a.Account == nil || b.Account == nil ||
		a.Account.Today != b.Account.Today || a.Account.Today.Requests != 2 || a.Account.Today.InputTokens != 120 || a.Account.Today.OutputTokens != 10 ||
		a.Account.Today.ChargedUSD != "1.500000000000" || a.Key.Today.ChargedUSD != "1.250000000000" || b.Key.Today.InputTokens != 100 ||
		a.Remaining != b.Remaining || a.Remaining.String() != a.Account.ReferenceRemainingUSD || !a.IsValid ||
		a.Key.DailyRequests.Used != 3 || a.Account.DailyRequests.Used != 4 || a.Account.EffectiveRemaining == nil || *a.Account.EffectiveRemaining != 0 ||
		b.Account.EffectiveRemaining == nil || *b.Account.EffectiveRemaining != 1 {
		t.Fatalf("unexpected daily usage: key=%+v, account=%+v, second=%+v", a.Key, a.Account, b.Account)
	}
	f.send(t, "PUT", "/admin/api-keys/"+f.keyID+"/usage-access", map[string]bool{"allow_account_usage": false}, f.cookie, 200)
	restricted := read(f.token)
	if restricted.Scope != "key" || restricted.Account != nil || restricted.Remaining != "" || restricted.Unit != "" || restricted.Key.Today != a.Key.Today || read(second).Scope != "account" {
		t.Fatalf("opt-out: %+v", restricted)
	}
	for range 10 {
		read(f.token)
	}
	limited := queryUsage(t, f.s, f.token, "/v1/usage", 0)
	// This limiter uses aligned wall-clock minutes. A new minute can
	// start after the first read but before the thirteenth.
	if !time.Now().Truncate(time.Minute).Equal(window) {
		for i := 0; i < 12 && limited.Code == http.StatusOK; i++ {
			limited = queryUsage(t, f.s, f.token, "/v1/usage", 0)
		}
	}
	if limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") == "" || !strings.Contains(limited.Body.String(), "usage_rate_limited") {
		t.Fatal("missing retry information")
	}
	if after := state(); before != after {
		t.Fatalf("query wrote billing or admission data: %s -> %s", before, after)
	}
	f.send(t, "PUT", "/admin/api-keys/"+f.keyID+"/status", map[string]string{"status": "disabled"}, f.cookie, 200)
	queryUsage(t, f.s, f.token, "/v1/usage", 403)
}
