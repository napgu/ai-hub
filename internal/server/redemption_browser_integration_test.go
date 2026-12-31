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
func runCardBrowser(t *testing.T, script string, funded bool) (invitationHTTPFixture, string) {
	t.Helper()
	if os.Getenv("CARD_BROWSER_TEST") != "1" {
		t.Skip("set CARD_BROWSER_TEST=1 with Playwright and Chromium installed")
	}
	f := newInvitationHTTPFixture(t)
	// The Owner dashboard also fetches global reports, which require a configured exchange rate.
	f.s.config.UsagePricing.USDCNYRate = "7.20"
	member, _, cookie := profileHTTPMember(t, f, "smoke-recipient")
	if funded {
		fundDrawMember(t, f, member.ID)
	}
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
	cmd := exec.CommandContext(ctx, "node", script, server.URL, member.ID)
	data, err := cmd.CombinedOutput()
	t.Log(string(data))
	if err != nil {
		t.Fatal(err)
	}
	return f, member.ID
}

func TestRedemptionBrowser(t *testing.T) {
	f, id := runCardBrowser(t, "testdata/cards_live_browser.cjs", false)
	var cards, uses, subscriptions, rates, lots int
	var balance string
	err := f.s.store.DB().QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM user_cards WHERE user_id=$1),
 (SELECT count(*) FROM card_uses WHERE user_id=$1),
 (SELECT count(*) FROM billing_subscriptions WHERE user_id=$1 AND enabled),
 (SELECT count(*) FROM channel_rate_grants WHERE user_id=$1),
 (SELECT count(*) FROM billing_cash_credit_lots WHERE user_id=$1),
 (SELECT balance_usd::text FROM billing_accounts WHERE user_id=$1)`, id).Scan(&cards, &uses, &subscriptions, &rates, &lots, &balance)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Persisted cards=%d uses=%d subscriptions=%d rate_grants=%d cash_lots=%d balance=%s", cards, uses, subscriptions, rates, lots, balance)
	if cards != 4 || uses != 4 || subscriptions != 1 || rates != 1 || lots != 2 || balance != "30.000000000000" {
		t.Fatal("entitlement counts differ")
	}
}

func TestCardDrawBrowser(t *testing.T) {
	f, id := runCardBrowser(t, "testdata/card_draw_live_browser.cjs", true)
	var orders, cards, charges int
	var balance string
	err := f.s.store.DB().QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM card_draw_orders WHERE user_id=$1),
 (SELECT count(*) FROM user_cards WHERE user_id=$1 AND source='draw'),
 (SELECT count(*) FROM billing_ledger_entries WHERE user_id=$1 AND entry_type='card_draw'),
 balance_usd::text FROM billing_accounts WHERE user_id=$1`, id).Scan(&orders, &cards, &charges, &balance)
	if err != nil {
		t.Fatal(err)
	}
	if orders != 2 || cards != 11 || charges != 2 || balance != "28.000000000000" {
		t.Fatalf("orders=%d cards=%d charges=%d balance=%s", orders, cards, charges, balance)
	}
}
