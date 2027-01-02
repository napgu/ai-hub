//go:build integration

package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCodexUsageHTTP(t *testing.T) {
	f := newAlphaSearchHTTPFixture(t)
	const path = "/v1/usage/me"
	other := invitationResponse(t, f.send(t, "POST", "/admin/api-keys", map[string]string{"name": "second"}, f.cookie, 201))
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	seedUsageCharge(t, f, f.keyID, start.Add(-time.Second), "970", 5)
	seedUsageCharge(t, f, f.keyID, start, "1.24999999955", 10)
	seedUsageCharge(t, f, other["id"].(string), start, "11.09999999995", 100)
	w := queryUsage(t, f.s, f.token, path, 200)
	var result codexUsageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Reached || len(result.UsagePeriods) != 1 {
		t.Fatalf("monthly usage %s: %v", w.Body, err)
	}
	p := result.UsagePeriods[0]
	if p.Current.Amount != "12.35" || p.Current.Unit != "usd" || p.Period != "month" || p.PeriodStart != start.Unix() || p.PeriodEnd != start.AddDate(0, 1, 0).Unix() || p.Limit != nil || w.Body.Len() >= 65536 {
		t.Fatalf("wrong usage period: %+v", p)
	}
	queryUsage(t, f.s, f.token, path+"?user=other", 400)
	f.send(t, "PUT", "/admin/api-keys/"+f.keyID+"/usage-access", map[string]bool{"allow_account_usage": false}, f.cookie, 200)
	denied := queryUsage(t, f.s, f.token, path, 403)
	if !strings.Contains(denied.Body.String(), "account_usage_disabled") || strings.Contains(denied.Body.String(), "12.35") {
		t.Fatal("account query exposed via restricted key")
	}
	queryUsage(t, f.s, other["api_key"].(string), path, 200)
}
