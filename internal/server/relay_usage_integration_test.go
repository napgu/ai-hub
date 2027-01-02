//go:build integration

package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Decode only the fields actually consumed by the two relay clients.
func TestRelayUsageBalanceHTTP(t *testing.T) {
	f := newAlphaSearchHTTPFixture(t)
	db := f.s.store.DB()
	now := time.Now().UTC()
	if _, err := db.ExecContext(t.Context(), `UPDATE billing_accounts SET balance_usd=21.5,cash_source_disabled=false WHERE user_id=$1`, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	seedUsageCharge(t, f, f.keyID, now, "12.35", 12)
	seedUsageCharge(t, f, f.keyID, time.Date(now.Year(), now.Month(), 1, 0, 0, -1, 0, time.UTC), "99", 20)
	decode := func(token, path string, v any) {
		t.Helper()
		w := queryUsage(t, f.s, token, path, 200)
		if w.Header().Get("Location") != "" {
			t.Fatal("unexpected redirect")
		}
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			t.Fatal(err)
		}
	}
	var source keyUsageResponse
	decode(f.token, "/v1/usage", &source)
	reference, err := source.Remaining.Float64()
	if err != nil || reference != 21.5 {
		t.Fatalf("reference: %v %v", source.Remaining, err)
	}
	var status struct {
		Success bool
		Data    struct {
			QuotaPerUnit int64 `json:"quota_per_unit"`
		}
	}
	decode("", "/api/status", &status)
	if !status.Success || status.Data.QuotaPerUnit != 500000 {
		t.Fatal("invalid public conversion")
	}
	for _, path := range []string{"/api/usage/token", "/api/usage/token/"} {
		var token struct {
			Code    bool
			Message string
			Data    struct {
				Object         string
				UnlimitedQuota bool  `json:"unlimited_quota"`
				Expires        int64 `json:"expires_at"`
				User           struct {
					Available int64 `json:"total_available"`
				} `json:"user_quota"`
			}
		}
		decode(f.token, path, &token)
		if !token.Code || token.Message != "ok" || !token.Data.UnlimitedQuota || token.Data.Object != "token_usage" ||
			token.Data.Expires != source.Key.ExpiresAt.Unix() || token.Data.User.Available != 10750000 ||
			float64(token.Data.User.Available)/float64(status.Data.QuotaPerUnit) != reference {
			t.Fatalf("New API lookup: %+v", token)
		}
	}
	for _, prefix := range []string{"", "/v1"} {
		var sub, usage legacyBilling
		decode(f.token, prefix+"/dashboard/billing/subscription", &sub)
		decode(f.token, prefix+"/dashboard/billing/usage?start_date=2000-01-01&end_date=2000-02-01", &usage)
		dollars, err1 := sub.HardLimitUSD.Float64()
		cents, err2 := usage.TotalUsage.Float64()
		if err1 != nil || err2 != nil || dollars != 33.85 || cents != 1235 || dollars-cents/100 != reference ||
			sub.Object != "billing_subscription" || usage.Object != "list" || usage.DateFilterApplied ||
			sub.PeriodStart != usage.PeriodStart || sub.PeriodEnd != usage.PeriodEnd || sub.AsOf.IsZero() ||
			sub.BalanceBasis != "account_reference" || sub.BalanceBasis != usage.BalanceBasis {
			t.Fatalf("legacy lookup: %+v, %+v", sub, usage)
		}
	}
	queryUsage(t, f.s, f.token, "/dashboard/billing/usage?start_date=2027-01-01", 400)
	queryUsage(t, f.s, f.token, "/v1/dashboard/billing/subscription?key=other", 400)
	f.send(t, "PUT", "/admin/api-keys/"+f.keyID+"/usage-access", map[string]bool{"allow_account_usage": false}, f.cookie, 200)
	for _, path := range []string{"/api/usage/token/", "/dashboard/billing/usage", "/v1/dashboard/billing/subscription"} {
		w := queryUsage(t, f.s, f.token, path, 403)
		if !strings.Contains(w.Body.String(), "account_usage_disabled") {
			t.Fatalf("restricted Key at %s: %s", path, w.Body)
		}
	}
}

func TestRelayUsageIncompleteHistoryHTTP(t *testing.T) {
	f := newAlphaSearchHTTPFixture(t)
	db := f.s.store.DB()
	// The cutoff has affected this account, even if cleanup was interrupted.
	now := time.Now().UTC()
	if _, err := db.ExecContext(t.Context(), `UPDATE users SET created_at=$2 WHERE id=$1`, f.owner.ID, now.AddDate(0, -2, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO information_cleanup_jobs
		(id,category,retention_days,cutoff,status,batch_count,report)
		VALUES ($1,'summaries',1,$2,'paused',1,'{"delete_counts":{"archived_usage":1}}')`, uuid.NewString(), now.Truncate(24*time.Hour).Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/usage/me", "/dashboard/billing/subscription", "/v1/dashboard/billing/usage"} {
		w := queryUsage(t, f.s, f.token, path, 503)
		if !strings.Contains(w.Body.String(), "usage_history_incomplete") {
			t.Fatalf("%s gave wrong error %s", path, w.Body)
		}
	}
	queryUsage(t, f.s, f.token, "/v1/usage", 200)
	queryUsage(t, f.s, f.token, "/api/usage/token/", 200)
}
