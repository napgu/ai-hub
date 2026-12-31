//go:build integration

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"
)

// The loopback test server supplies the two pre-authenticated test sessions.
// Keep origin checks enabled and translate only the local same-origin header.
func TestRedemptionBrowser(t *testing.T) {
	if os.Getenv("CARD_BROWSER_TEST") != "1" {
		t.Skip("set CARD_BROWSER_TEST=1 with Playwright and Chromium installed")
	}
	f := newInvitationHTTPFixture(t)
	// The Owner dashboard also fetches global reports, which require a configured exchange rate.
	f.s.config.UsagePricing.USDCNYRate = "7.20"
	member, _, cookie := profileHTTPMember(t, f, "smoke-recipient")
	handler := f.s.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity := r.Header.Get("X-Card-Test")
		r.Header.Del("X-Card-Test")
		token := cookie
		if identity == "owner" {
			token = f.cookie
		} else if identity != "member" {
			http.Error(w, "test audience only", http.StatusForbidden)
			return
		}
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		if r.Header.Get("Origin") == "http://"+r.Host {
			r.Header.Set("Origin", "https://gateway.example")
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/cards_live_browser.cjs", server.URL, member.ID)
	data, err := cmd.CombinedOutput()
	t.Log(string(data))
	if err != nil {
		t.Fatal(err)
	}
	var cards, uses, subscriptions, rates, lots int
	var balance string
	err = f.s.store.DB().QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM user_cards WHERE user_id=$1),
 (SELECT count(*) FROM card_uses WHERE user_id=$1),
 (SELECT count(*) FROM billing_subscriptions WHERE user_id=$1 AND enabled),
 (SELECT count(*) FROM channel_rate_grants WHERE user_id=$1),
 (SELECT count(*) FROM billing_cash_credit_lots WHERE user_id=$1),
 (SELECT balance_usd::text FROM billing_accounts WHERE user_id=$1)`, member.ID).Scan(&cards, &uses, &subscriptions, &rates, &lots, &balance)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Persisted cards=%d uses=%d subscriptions=%d rate_grants=%d cash_lots=%d balance=%s", cards, uses, subscriptions, rates, lots, balance)
	if cards != 4 || uses != 4 || subscriptions != 1 || rates != 1 || lots != 2 || balance != "30.000000000000" {
		t.Fatal("entitlement counts differ")
	}
}
