//go:build integration

package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func drawOrderPool(prize DrawPrize) DrawPool {
	return DrawPool{Name: "映月", Price: "1.000000000001", DailyLimit: 20,
		Tiers: []DrawTier{{Name: "星河", Weight: 10000, Equal: true, Prizes: []DrawPrize{prize}}}}
}

func publishOrderPool(t *testing.T, f *billingPlanFixture, pool DrawPool) DrawAdmin {
	t.Helper()
	admin, err := f.s.DrawPoolAdmin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := billingIntegrationWrite(t, f.actor.ID, "publish test inventory", f.now)
	in := DrawPoolChange{Revision: admin.Revision, Pool: &pool}
	preview, err := f.s.PreviewDrawPool(f.ctx, p, in)
	if err != nil {
		t.Fatal(err)
	}
	in.QuoteToken = preview.QuoteToken
	result, err := f.s.ChangeDrawPool(f.ctx, p, "publish", in)
	if err != nil || result.Live == nil || result.Paused {
		t.Fatalf("publish: %+v, %v", result, err)
	}
	return result
}

func TestDrawCardsAtomicAndDurable(t *testing.T) {
	f := benefitFixture(t)
	s, ctx := f.s, f.ctx
	f.fund(t, "20")
	prize := DrawPrize{Benefit: CardBenefit{Kind: "GIFT", GugaAmount: "3"}, Expiry: "days", CardTerms: CardTerms{CardValidDays: 2}, Stock: 10}
	published := publishOrderPool(t, f, drawOrderPool(prize))
	p := billingIntegrationWrite(t, f.user.ID, "ten cards", f.now)
	in := DrawRequest{Version: published.Live.Version, Count: 10, Total: published.Live.TenPrice}
	if err := s.DeliverPendingCards(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE card_draw_items ADD CONSTRAINT fail_last CHECK (position<>10)`); err != nil {
		t.Fatal(err)
	}
	if o, err := s.DrawCards(ctx, p, in); !errors.Is(err, ErrInvalid) || len(o.Results) != 0 {
		t.Fatalf("expected last card insert failure, got %+v %v", o, err)
	}
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE card_draw_items DROP CONSTRAINT fail_last`); err != nil {
		t.Fatal(err)
	}
	bad := p
	bad.RequestID = "short"
	if _, err := s.DrawCards(ctx, bad, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected audit failure, got %v", err)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM card_draw_orders`)
	retentionCount(t, f, 0, `SELECT count(*) FROM user_cards`)
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_operations WHERE operation_id=$1`, p.OperationID)
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_ledger_entries WHERE entry_type='card_draw'`)
	retentionCount(t, f, 10, `SELECT count(*) FROM redemption_items WHERE user_id IS NULL AND status='pending'`)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=20`, f.user.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_cash_credit_lots WHERE user_id=$1 AND remaining_usd=20`, f.user.ID)

	type result struct {
		order DrawOrder
		err   error
	}
	ch := make(chan result, 100)
	for range cap(ch) {
		go func() {
			o, err := s.DrawCards(ctx, p, in)
			ch <- result{o, err}
		}()
	}
	var receipt string
	var order DrawOrder
	for range cap(ch) {
		got := <-ch
		if got.err != nil {
			t.Errorf("draw: %v", got.err)
			continue
		}
		order = got.order
		body, err := json.Marshal(order)
		if err != nil || receipt != "" && receipt != string(body) {
			t.Errorf("replay differs: %+v, %v", order, err)
		}
		receipt = string(body)
	}
	if order.Count != 10 || order.Guaranteed || order.Highlight != 1 || order.BalanceAfter != "9.999999999990" || len(order.Results) != 10 {
		t.Fatalf("unexpected ten draw %+v", order)
	}
	for i, r := range order.Results {
		if r.Position != i+1 || r.Tier != 0 || r.TierName != "星河" || r.Card.Source != "draw" || r.Card.UsedAt != nil ||
			r.Card.ExpiresAt == nil || !r.Card.ExpiresAt.Equal(f.now.AddDate(0, 0, 2)) {
			t.Fatalf("incorrect card: %+v", r)
		}
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM card_draw_orders`)
	retentionCount(t, f, 10, `SELECT count(*) FROM card_draw_items`)
	retentionCount(t, f, 10, `SELECT count(*) FROM user_cards WHERE user_id=$1 AND source='draw'`, f.user.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_ledger_entries WHERE entry_type='card_draw' AND operation_id=$1 AND
        amount_usd=10.00000000001 AND cash_delta_usd=-10.00000000001 AND balance_after_usd=9.999999999990
        AND cny_amount IS NULL AND transaction_snapshot->>'draw_order_id'=$2`, p.OperationID, order.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_cash_credit_lots WHERE user_id=$1 AND remaining_usd=9.999999999990`, f.user.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM audit_events WHERE event_type='billing.card_draw' AND subject_id=$1`, order.ID)
	offer, err := s.MemberDrawPool(ctx, f.user.ID)
	if err != nil || !offer.HasHistory || offer.Remaining != 10 || offer.SingleBlocked == "" || offer.TenBlocked == "" {
		t.Fatalf("exhausted inventory %+v: %v", offer, err)
	}
	card := order.Results[0].Card
	use := billingIntegrationWrite(t, f.user.ID, "use gift", f.now)
	used, err := s.UseCard(ctx, use, card.ID, benefitQuote(t, f, card).QuoteToken)
	if err != nil || used.Result == nil || used.Result.BalanceAfter != "12.999999999990" {
		t.Fatalf("use drawn card: %+v, %v", used, err)
	}
	changed := in
	changed.Total = "10"
	if _, err := s.DrawCards(ctx, p, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed replay: %v", err)
	}
	if list, err := s.ListDrawOrders(ctx, DrawOrderFilter{UserID: f.actor.ID, OperationID: p.OperationID}, 10, 0); err != nil || list.Total != 0 || len(list.Orders) != 0 {
		t.Fatalf("other user's receipt: %+v, %v", list, err)
	}
	if list, err := s.ListDrawOrders(ctx, DrawOrderFilter{OperationID: p.OperationID}, 1, 0); err != nil || list.Total != 1 || len(list.Orders) != 1 || list.Orders[0].Username != f.user.Username || len(list.Orders[0].Results) != 10 {
		t.Fatalf("Owner history: %+v, %v", list, err)
	}
	pause := billingIntegrationWrite(t, f.actor.ID, "pause", f.now)
	if _, err := s.ChangeDrawPool(ctx, pause, "pause", DrawPoolChange{Revision: published.Revision}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.AddDate(0, 0, 200)
	remove := billingIntegrationWrite(t, f.user.ID, "delete expired draw card", f.now)
	if err := s.DeleteExpiredCard(ctx, remove, order.Results[1].Card.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ListUserCards(ctx, f.user.ID, "expired", 10, 0); err != nil || list.Total != 8 {
		t.Fatalf("removed draw card still present %+v: %v", list, err)
	}
	drainUsageArchiveJob(t, f, InformationFinance, 180)
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_ledger_entries WHERE entry_type='card_draw'`)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_operation_tombstones WHERE operation_id=$1`, p.OperationID)
	p.At = f.now
	replay, err := s.DrawCards(ctx, p, in)
	body, _ := json.Marshal(replay)
	if err != nil || string(body) != receipt {
		t.Fatalf("replay after use/cleanup/pause: %s, %v", body, err)
	}
	if offer, err := s.MemberDrawPool(ctx, f.user.ID); err != nil || offer.Pool != nil || !offer.HasHistory {
		t.Fatalf("history while paused: %+v %v", offer, err)
	}
}

// Daily usage is tied to the account, not a specific pool revision. Both
// the daily reset and absolute prize expiry have exact, distinct boundaries.
func TestDrawCardsDailyLimitAndExpiry(t *testing.T) {
	f := benefitFixture(t)
	ctx, s := f.ctx, f.s
	midnight := f.now.Truncate(24 * time.Hour).Add(40 * time.Hour) // 16:00 UTC, 00:00 Beijing
	f.now = midnight.Add(-time.Microsecond)
	until := midnight.Add(time.Second)
	pool := drawOrderPool(DrawPrize{Benefit: CardBenefit{Kind: "GIFT", GugaAmount: "5"}, Stock: 30, Expiry: "fixed", CardTerms: CardTerms{CardExpiresAt: &until}})
	pool.Price, pool.DailyLimit = "10", 10
	state := publishOrderPool(t, f, pool)
	write := func() BillingWriteParams {
		return billingIntegrationWrite(t, f.user.ID, "draw", f.now)
	}
	in := DrawRequest{Version: state.Live.Version, Count: 10, Total: "100"}
	var poor *InsufficientFundsError
	if _, err := s.DrawCards(ctx, write(), in); !errors.As(err, &poor) {
		t.Fatalf("unfunded: %v", err)
	}
	f.fund(t, "200")
	wrong := in
	wrong.Total = "99.999999999999"
	if _, err := s.DrawCards(ctx, write(), wrong); !errors.Is(err, ErrCardQuote) {
		t.Fatalf("wrong price: %v", err)
	}
	p := write()
	// A concurrent channel writer can hold an audit FK key share before
	// attempting to edit the catalogs. Draws must not wait on that share.
	guard, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Rollback() }()
	if _, err := guard.ExecContext(ctx, `SELECT id FROM users WHERE id=$1 FOR KEY SHARE`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	first, err := s.DrawCards(deadline, p, in)
	if err := guard.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err != nil || first.BalanceAfter != "100.000000000000" {
		t.Fatalf("first ten: %v %+v", err, first)
	}
	pool.Tiers[0].Name = "天阙"
	state = publishOrderPool(t, f, pool)
	if _, err := s.DrawCards(ctx, write(), in); !errors.Is(err, ErrCardQuote) {
		t.Fatalf("stale version: %v", err)
	}
	next := DrawRequest{Version: state.Live.Version, Count: 1, Total: "10"}
	if _, err := s.DrawCards(ctx, p, next); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed retry: %v", err)
	}
	if _, err := s.DrawCards(ctx, write(), next); !errors.Is(err, ErrDrawUnavailable) {
		t.Fatalf("daily limit bypass by publishing: %v", err)
	}
	f.now = midnight
	if offer, err := s.MemberDrawPool(ctx, f.user.ID); err != nil || offer.Remaining != 10 || offer.TenBlocked != "" {
		t.Fatalf("reset at Beijing midnight: %+v, %v", offer, err)
	}
	f.now = until.Add(-time.Microsecond)
	o, err := s.DrawCards(ctx, write(), next)
	if err != nil || len(o.Results) != 1 || o.Results[0].TierName != "天阙" || o.Results[0].Card.ExpiresAt == nil ||
		!o.Results[0].Card.ExpiresAt.Equal(until) || o.BalanceAfter != "90.000000000000" {
		t.Fatalf("single before expiry: %+v, %v", o, err)
	}
	f.now = until
	if offer, err := s.MemberDrawPool(ctx, f.user.ID); err != nil || offer.Remaining != 9 || offer.SingleBlocked == "" {
		t.Fatalf("expired pool: %+v %v", offer, err)
	}
	if _, err := s.DrawCards(ctx, write(), next); !errors.Is(err, ErrDrawUnavailable) {
		t.Fatalf("draw exactly at expiry: %v", err)
	}
	if list, err := s.ListDrawOrders(ctx, DrawOrderFilter{UserID: f.user.ID}, 1, 1); err != nil || list.Total != 2 || len(list.Orders) != 1 ||
		list.Orders[0].ID != first.ID || len(list.Orders[0].Results) != 10 || list.Orders[0].Results[0].TierName != "星河" {
		t.Fatalf("snapshot after tier change: %+v, %v", list, err)
	}
	if got, err := s.DrawCards(ctx, p, in); err != nil || got.ID != first.ID || got.BalanceAfter != first.BalanceAfter || got.Results[0].TierName != "星河" {
		t.Fatalf("replay under another version: %+v, %v", got, err)
	}
	retentionCount(t, f, 2, `SELECT count(*) FROM billing_operations WHERE operation_type='card_draw'`)
}

func TestDrawCardsPrepaidAccountingAndLastStockRace(t *testing.T) {
	f := benefitFixture(t)
	ctx, s := f.ctx, f.s
	f.fund(t, "20")
	other := globalUsageIntegrationUser(t, ctx, s, "second-drawer", UserRoleMember)
	if _, err := s.AdjustUserBalance(ctx, AdjustUserBalanceParams{BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "fund second account", f.now),
		UserID: other.ID, USDAmount: "1"}); err != nil {
		t.Fatal(err)
	}
	billingIntegrationSetRate(t, ctx, s, f.actor.ID, "2.000000000001", f.now)
	pool := drawOrderPool(DrawPrize{Benefit: CardBenefit{Kind: "TOPUP", CNYAmount: "20"}, Expiry: "forever", Stock: 11, ReceiptRef: "prepaid-inventory"})
	pool.Price = "1"
	state := publishOrderPool(t, f, pool)
	billingIntegrationSetRate(t, ctx, s, f.actor.ID, "3", f.now)
	in := DrawRequest{Version: state.Live.Version, Count: 10, Total: "10"}
	p := billingIntegrationWrite(t, f.user.ID, "draw ten prepaid", f.now)
	o, err := s.DrawCards(ctx, p, in)
	if err != nil || len(o.Results) != 10 || o.BalanceAfter != "10.000000000000" {
		t.Fatalf("prepaid draw: %+v, %v", o, err)
	}
	for _, r := range o.Results {
		if r.Card.Benefit.GugaAmount != "40.000000000020" || r.Card.ExpiresAt != nil {
			t.Fatalf("prepaid snapshot: %+v", r)
		}
	}
	c := o.Results[0].Card
	used, err := s.UseCard(ctx, billingIntegrationWrite(t, f.user.ID, "use prepaid", f.now), c.ID, benefitQuote(t, f, c).QuoteToken)
	if err != nil || used.Result == nil || used.Result.BalanceAfter != "50.000000000020" {
		t.Fatalf("use drawn prepaid: %+v, %v", used, err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM recharge_allocations a JOIN card_uses u USING(item_id)
        WHERE a.cny_amount=20 AND a.guga_per_cny=2.000000000001 AND u.card_id=$1`, c.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_ledger_entries WHERE id=$1 AND cny_amount IS NULL AND usd_per_cny_snapshot IS NULL
        AND transaction_snapshot->>'card_kind'='TOPUP' AND amount_usd=40.000000000020`, used.Result.LedgerID)
	if v, err := s.MemberDrawPool(ctx, f.user.ID); err != nil || v.SingleBlocked != "" || v.TenBlocked == "" {
		t.Fatalf("one prepaid copy left: %+v, %v", v, err)
	}
	if _, err := s.DrawCards(ctx, billingIntegrationWrite(t, f.user.ID, "not enough inventory", f.now), in); !errors.Is(err, ErrDrawUnavailable) {
		t.Fatalf("insufficient inventory: %v", err)
	}
	single := DrawRequest{Version: in.Version, Count: 1, Total: "1"}
	outcomes := make(chan error, 2)
	for _, id := range []string{f.user.ID, other.ID} {
		q := billingIntegrationWrite(t, id, "last prepaid", f.now)
		go func() {
			_, err := s.DrawCards(ctx, q, single)
			outcomes <- err
		}()
	}
	wins := 0
	for range 2 {
		err := <-outcomes
		if err == nil {
			wins++
		} else if !errors.Is(err, ErrDrawUnavailable) {
			t.Fatalf("unexpected last-copy result: %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("sold last copy %d times", wins)
	}
	retentionCount(t, f, 11, `SELECT count(*) FROM user_cards c JOIN recharge_allocations a ON a.item_id=c.item_id WHERE c.source='draw'`)
	retentionCount(t, f, 2, `SELECT count(*) FROM billing_ledger_entries WHERE entry_type='card_draw' AND cny_amount IS NULL`)
	retentionCount(t, f, 1, `SELECT count(*) FROM redemption_batches WHERE delivery_mode='draw' AND total_cny=220 AND receipt_ref='prepaid-inventory'`)
}

func TestDrawCardsEligibilityAndActivation(t *testing.T) {
	f := benefitFixture(t)
	s, ctx := f.s, f.ctx
	private := selectedUserChannel(t, f)
	f.fund(t, "100")
	write := func(id string) BillingWriteParams {
		return billingIntegrationWrite(t, id, "draw awards", f.now)
	}
	pool := drawOrderPool(DrawPrize{Benefit: CardBenefit{Kind: "RATE", ChannelID: private.ID, DurationDays: 3,
		Rates: map[string]string{"gpt": "0.5"}}, Stock: 20, Expiry: "forever"})
	state := publishOrderPool(t, f, pool)
	in := DrawRequest{Version: state.Live.Version, Count: 10, Total: state.Live.TenPrice}
	if v, err := s.MemberDrawPool(ctx, f.actor.ID); err != nil || v.Pool != nil {
		t.Fatalf("private channel leaked: %+v, %v", v, err)
	}
	if _, err := s.DrawCards(ctx, write(f.actor.ID), in); !errors.Is(err, ErrDrawUnavailable) {
		t.Fatalf("private channel available to nonmember: %v", err)
	}
	order, err := s.DrawCards(ctx, write(f.user.ID), in)
	if err != nil || len(order.Results) != 10 {
		t.Fatalf("rate draw: %+v, %v", order, err)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM channel_rate_grants`)
	c := order.Results[0].Card
	if _, err := s.UseCard(ctx, write(f.user.ID), c.ID, benefitQuote(t, f, c).QuoteToken); err != nil {
		t.Fatal(err)
	}
	second := order.Results[1].Card
	q := benefitQuote(t, f, second)
	if q.ConflictUntil == nil || len(q.Warnings) == 0 {
		t.Fatalf("missing overlap warning: %+v", q)
	}
	if _, err := s.UseCard(ctx, write(f.user.ID), second.ID, q.QuoteToken); err != nil {
		t.Fatalf("confirm overlapping draw reward: %v", err)
	}
	retentionCount(t, f, 2, `SELECT count(*) FROM channel_rate_grants WHERE user_id=$1 AND channel_id=$2`, f.user.ID, private.ID)

	pool = drawOrderPool(DrawPrize{Benefit: CardBenefit{Kind: "SUB", Name: "体验订阅", ModelIDs: []string{"billing-priced-model"}, PeriodDays: 7, PeriodCount: 1, AllowanceUSD: "5"},
		Stock: 10, Expiry: "forever"})
	state = publishOrderPool(t, f, pool)
	in.Version = state.Live.Version
	if err := s.SyncModelAccessCatalog(ctx, []string{"changed-model"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DrawCards(ctx, write(f.user.ID), in); !errors.Is(err, ErrDrawUnavailable) {
		t.Fatalf("inactive subscription model: %v", err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM card_draw_orders`)
	paused, err := s.ChangeDrawPool(ctx, write(f.actor.ID), "pause", DrawPoolChange{Revision: state.Revision})
	if err != nil {
		t.Fatal(err)
	}
	change := DrawPoolChange{Revision: paused.Revision}
	if _, err := s.ChangeDrawPool(ctx, write(f.actor.ID), "resume", change); !errors.Is(err, ErrDrawUnavailable) {
		t.Fatalf("resumed with missing model: %v", err)
	}
	if err := s.SyncModelAccessCatalog(ctx, []string{"billing-priced-model"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeDrawPool(ctx, write(f.actor.ID), "resume", change); err != nil {
		t.Fatal(err)
	}
	order, err = s.DrawCards(ctx, write(f.user.ID), in)
	if err != nil || len(order.Results) != 10 {
		t.Fatalf("subscription draw: %+v, %v", order, err)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_subscriptions WHERE user_id=$1`, f.user.ID)
	for _, r := range order.Results[:2] {
		if _, err := s.UseCard(ctx, write(f.user.ID), r.Card.ID, benefitQuote(t, f, r.Card).QuoteToken); err != nil {
			t.Fatal(err)
		}
	}
	retentionCount(t, f, 2, `SELECT count(*) FROM billing_subscriptions WHERE user_id=$1 AND enabled AND name='体验订阅'`, f.user.ID)
	retentionCount(t, f, 2, `SELECT count(*) FROM billing_ledger_entries WHERE user_id=$1 AND entry_type='card_draw'`, f.user.ID)
}
