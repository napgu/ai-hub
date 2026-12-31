//go:build integration

package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDrawAdminVersionAndPausedState(t *testing.T) {
	f := benefitFixture(t)
	s, ctx := f.s, f.ctx
	f.fund(t, "50")
	owner := func() BillingWriteParams { return billingIntegrationWrite(t, f.actor.ID, "update pool", f.now) }
	member := func() BillingWriteParams { return billingIntegrationWrite(t, f.user.ID, "draw", f.now) }
	pool := exampleDrawPool()
	deadline := f.now.Add(time.Hour)
	pool.Tiers[0].Prizes[0].Expiry = "fixed"
	pool.Tiers[0].Prizes[0].CardExpiresAt = &deadline
	in := DrawPoolChange{Pool: &pool}
	if _, err := s.ChangeDrawPool(ctx, member(), "save", in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("member saved draft: %v", err)
	}
	p := owner()
	for range 2 {
		state, err := s.ChangeDrawPool(ctx, p, "save", in)
		if err != nil || state.Live != nil || !state.Paused || state.Draft == nil || state.Revision != 1 {
			t.Fatalf("draft %+v: %v", state, err)
		}
	}
	offer, err := s.MemberDrawPool(ctx, f.user.ID)
	if err != nil || offer.Pool != nil || offer.HasHistory {
		t.Fatalf("draft leaked %+v: %v", offer, err)
	}
	if _, err := s.PreviewDrawPool(ctx, owner(), in); !errors.Is(err, ErrCardQuote) {
		t.Fatalf("stale revision: %v", err)
	}
	in.Revision = 1
	preview, err := s.PreviewDrawPool(ctx, owner(), in)
	if err != nil {
		t.Fatal(err)
	}
	in.QuoteToken = preview.QuoteToken
	pool.Guarantee = 1
	if _, err = s.ChangeDrawPool(ctx, owner(), "publish", in); !errors.Is(err, ErrCardQuote) {
		t.Fatalf("stale quote: %v", err)
	}
	pool.Guarantee = 2
	op := owner()
	state, err := s.ChangeDrawPool(ctx, op, "publish", in)
	if err != nil || state.Draft != nil || state.Paused || state.Live == nil {
		t.Fatalf("publish %+v %v", state, err)
	}
	replay, err := s.ChangeDrawPool(ctx, op, "publish", in)
	if err != nil || replay.Live.Version != state.Live.Version || replay.Revision != 2 {
		t.Fatalf("duplicate publish %+v %v", replay, err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM card_draw_versions`)
	retentionCount(t, f, 7, `SELECT count(*) FROM redemption_batches WHERE delivery_mode='draw'`)
	batches, err := s.ListRedemptionBatches(ctx, "", 50, 0)
	if err != nil || batches.Total != 0 || len(batches.Batches) != 0 {
		t.Fatal("draw inventory in bulk issuance queue", err)
	}
	req := DrawRequest{Count: 1, Version: state.Live.Version, Total: pool.Price}
	state, err = s.ChangeDrawPool(ctx, owner(), "pause", DrawPoolChange{Revision: 2})
	if err != nil || !state.Paused {
		t.Fatal("not paused", err)
	}
	if _, err = s.DrawCards(ctx, member(), req); !errors.Is(err, ErrDrawUnavailable) {
		t.Fatalf("draw after pause: %v", err)
	}
	state, err = s.ChangeDrawPool(ctx, owner(), "resume", DrawPoolChange{Revision: 3})
	if err != nil || state.Paused || state.Live.Version != req.Version {
		t.Fatal("wrong resumed version", err)
	}
	f.now = deadline
	offer, err = s.MemberDrawPool(ctx, f.user.ID)
	if err != nil || offer.SingleBlocked == "" || offer.TenBlocked == "" {
		t.Fatal("deadline not enforced", err)
	}
	if _, err = s.DrawCards(ctx, member(), req); !errors.Is(err, ErrDrawUnavailable) {
		t.Fatalf("expired draw: %v", err)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM card_draw_orders`)
}

func TestDrawStockReusesOriginalReceipt(t *testing.T) {
	f := benefitFixture(t)
	s, ctx := f.s, f.ctx
	f.fund(t, "10")
	card := DrawPrize{Benefit: CardBenefit{Kind: "TOPUP", CNYAmount: "0.01"}, Stock: 10, Expiry: "forever", ReceiptRef: "funded-reference"}
	pool := drawOrderPool(card)
	state := publishOrderPool(t, f, pool)
	orig := state.Live.Tiers[0].Prizes[0]
	p := billingIntegrationWrite(t, f.user.ID, "draw", f.now)
	order, err := s.DrawCards(ctx, p, DrawRequest{Version: state.Live.Version, Count: 1, Total: pool.Price})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.MemberDrawPool(ctx, f.user.ID)
	if err != nil || v.SingleBlocked != "" || v.TenBlocked == "" || !v.HasHistory {
		t.Fatalf("availability %+v %v", v, err)
	}
	public, err := json.Marshal([]any{v, order})
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"stock", "receipt_ref", "batch_id", "cny_amount", "guga_per_cny", orig.BatchID, card.ReceiptRef} {
		if strings.Contains(string(public), secret) {
			t.Fatalf("leaked funding detail %s", secret)
		}
	}
	// Repricing this amount at the new rate would round it down to zero.
	// The original inventory must still be available at its funded value.
	billingIntegrationSetRate(t, ctx, s, f.actor.ID, "0.000000000001", f.now)
	pool.Tiers[0].Prizes[0].Benefit.CNYAmount = "0.010"
	next := publishOrderPool(t, f, pool)
	reused := next.Live.Tiers[0].Prizes[0]
	if next.Live.Version == state.Live.Version || reused.BatchID != orig.BatchID || reused.Remaining != 9 || reused.Benefit.GugaAmount != orig.Benefit.GugaAmount {
		t.Fatalf("receipt changed %+v -> %+v", orig, reused)
	}
	retentionCount(t, f, 10, `SELECT count(*) FROM recharge_allocations`)
	owner := billingIntegrationWrite(t, f.actor.ID, "new stock", f.now)
	pool.Tiers[0].Prizes[0].Benefit.GugaAmount = "999"
	if _, err := s.PreviewDrawPool(ctx, owner, DrawPoolChange{Revision: next.Revision, Pool: &pool}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted computed amount: %v", err)
	}
	pool.Tiers[0].Prizes[0].Benefit = card.Benefit
	pool.Tiers[0].Prizes[0].Stock++
	if _, err := s.PreviewDrawPool(ctx, owner, DrawPoolChange{Revision: next.Revision, Pool: &pool}); !errors.Is(err, ErrReceiptUsed) {
		t.Fatalf("receipt reused for more copies: %v", err)
	}
	billingIntegrationSetRate(t, ctx, s, f.actor.ID, "2", f.now)
	if _, err := s.PreviewRedemptionBatch(ctx, owner, RedemptionDraft{DeliveryMode: "code", Quantity: 1, ReceiptRef: card.ReceiptRef, Benefit: card.Benefit}); !errors.Is(err, ErrReceiptUsed) {
		t.Fatalf("receipt used for codes: %v", err)
	}
}
