//go:build integration

package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func benefitFixture(t *testing.T) *billingPlanFixture {
	t.Helper()
	f := newBillingPlanFixture(t)
	f.actor = globalUsageIntegrationUser(t, f.ctx, f.s, "cards-owner", UserRoleOwner)
	f.s.now = func() time.Time { return f.now }
	return f
}

func directBenefitCard(t *testing.T, f *billingPlanFixture, b CardBenefit, days int) UserCard {
	t.Helper()
	p := billingIntegrationWrite(t, f.actor.ID, "issue benefit", f.now)
	d := RedemptionDraft{DeliveryMode: "direct", UserIDs: []string{f.user.ID}, CardsPerUser: 1,
		CardTerms: CardTerms{CardValidDays: days}, Benefit: b}
	if b.Kind == "TOPUP" {
		d.ReceiptRef = p.OperationID
	}
	q, err := f.s.PreviewRedemptionBatch(f.ctx, p, d)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.s.CreateRedemptionBatch(f.ctx, p, d, q.QuoteToken)
	if err != nil {
		t.Fatal(err)
	}
	var itemID string
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT id FROM redemption_items WHERE batch_id=$1 AND status='issued'`, result.Batch.ID).Scan(&itemID); err != nil {
		t.Fatalf("direct delivery %+v: %v", result.Batch, err)
	}
	list, err := f.s.ListUserCards(f.ctx, f.user.ID, "available", 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, card := range list.Cards {
		if card.ItemID == itemID && card.Benefit.Kind == b.Kind {
			return card
		}
	}
	t.Fatalf("missing issued item %s in %+v", itemID, list)
	return UserCard{}
}

func benefitQuote(t *testing.T, f *billingPlanFixture, c UserCard) CardPreview {
	t.Helper()
	q, err := f.s.PreviewCard(f.ctx, f.user.ID, c.ID)
	if err != nil || q.QuoteToken == "" || q.Blocked != "" {
		t.Fatalf("preview %+v: %v", q, err)
	}
	return q
}

func TestCardGiftUseAndHistoryPostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	c := directBenefitCard(t, f, CardBenefit{Kind: "GIFT", GugaAmount: "20"}, 0)
	if c.ExpiresAt != nil {
		t.Fatalf("permanent gift expires at %v", c.ExpiresAt)
	}
	if _, err := f.s.PreviewCard(f.ctx, f.actor.ID, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's card: %v", err)
	}
	_, err := f.s.DeleteInformationUsers(f.ctx, DeleteInformationUsersParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "blocked by pending card", f.now), UserIDs: []string{f.user.ID},
	})
	var blocked *UserDeletionBlockedError
	if !errors.As(err, &blocked) || len(blocked.Blockers) != 1 || !slices.Contains(blocked.Blockers[0].Reasons, "cards") {
		t.Fatalf("expected card deletion blocker: %+v, %v", blocked, err)
	}

	old := benefitQuote(t, f, c)
	f.fund(t, "-5")
	p := billingIntegrationWrite(t, f.user.ID, "ignored", f.now)
	if _, err := f.s.UseCard(f.ctx, p, c.ID, old.QuoteToken); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale preview: %v", err)
	}
	q := benefitQuote(t, f, c)
	if q.BalanceBefore != "-5.000000000000" || q.BalanceAfter != "15.000000000000" {
		t.Fatalf("debt preview: %+v", q)
	}
	bad := p
	bad.RequestID = "short" // Force the last insert (audit) to fail.
	if _, err := f.s.UseCard(f.ctx, bad, c.ID, q.QuoteToken); !errors.Is(err, ErrInvalid) {
		t.Fatalf("audit failure: %v", err)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM card_uses`)
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_operations WHERE operation_id=$1`, p.OperationID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=-5`, f.user.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM user_cards WHERE id=$1 AND used_at IS NULL`, c.ID)

	type outcome struct {
		card UserCard
		err  error
	}
	results := make(chan outcome, 6)
	for range cap(results) {
		go func() {
			card, err := f.s.UseCard(f.ctx, p, c.ID, q.QuoteToken)
			results <- outcome{card, err}
		}()
	}
	var ledgerID int64
	for range cap(results) {
		got := <-results
		if got.err != nil || got.card.UsedAt == nil || got.card.Result == nil || got.card.Result.BalanceAfter != q.BalanceAfter ||
			got.card.Result.LedgerID == 0 || (ledgerID != 0 && ledgerID != got.card.Result.LedgerID) {
			t.Fatalf("concurrent use: %+v, %v", got.card, got.err)
		}
		ledgerID = got.card.Result.LedgerID
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_cash_credit_lots WHERE source_ledger_entry_id=$1
		AND original_usd=20 AND remaining_usd=15`, ledgerID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_ledger_entries WHERE id=$1 AND cny_amount IS NULL
		AND transaction_snapshot->>'card_kind'='GIFT' AND transaction_snapshot->>'card_id'=$2`, ledgerID, c.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM audit_events WHERE event_type='billing.card_used' AND subject_id=$1`, c.ID)
	if _, err := f.s.UseCard(f.ctx, p, c.ID, old.QuoteToken); !errors.Is(err, ErrConflict) {
		t.Fatalf("different quote with same ID: %v", err)
	}
	f.fund(t, "-15")
	f.now = f.now.AddDate(0, 0, 200)
	report := drainUsageArchiveJob(t, f, InformationFinance, 180)
	if report.RetainedReasons["card_history"] != 1 {
		t.Fatalf("retention summary: %+v", report)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_ledger_entries WHERE id=$1`, ledgerID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_operation_tombstones WHERE operation_id=$1`, p.OperationID)
	if got, err := f.s.UseCard(f.ctx, p, c.ID, q.QuoteToken); err != nil || got.Result == nil || got.Result.LedgerID != ledgerID {
		t.Fatalf("replayed after cleanup: %+v, %v", got, err)
	}
	if _, err := f.s.UseCard(f.ctx, billingIntegrationWrite(t, f.user.ID, "new attempt", f.now), c.ID, q.QuoteToken); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused after cleanup: %v", err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=0`, f.user.ID)
}

func TestCardTopupSnapshotPostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	billingIntegrationSetRate(t, f.ctx, f.s, f.actor.ID, "2.000000000001", f.now)
	b := CardBenefit{Kind: "TOPUP", CNYAmount: "20"}
	c := directBenefitCard(t, f, b, 1)
	billingIntegrationSetRate(t, f.ctx, f.s, f.actor.ID, "3", f.now)
	if c.Benefit.GugaAmount != "40.000000000020" || c.ExpiresAt == nil {
		t.Fatalf("prepaid card %+v", c)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=0`, f.user.ID)
	q := benefitQuote(t, f, c)
	p := billingIntegrationWrite(t, f.user.ID, "use prepaid", c.ExpiresAt.Add(-time.Microsecond))
	if _, err := f.s.UseCard(f.ctx, billingIntegrationWrite(t, f.actor.ID, "other member", f.now), c.ID, q.QuoteToken); !errors.Is(err, ErrNotFound) {
		t.Fatalf("used another user's card: %v", err)
	}
	used, err := f.s.UseCard(f.ctx, p, c.ID, q.QuoteToken)
	if err != nil || used.Result == nil || used.Result.BalanceAfter != "40.000000000020" {
		t.Fatalf("fixed conversion: %+v, %v", used, err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_ledger_entries WHERE id=$1 AND cny_amount IS NULL AND usd_per_cny_snapshot IS NULL
		AND transaction_snapshot->>'card_kind'='TOPUP' AND amount_usd=40.000000000020`, used.Result.LedgerID)
	retentionCount(t, f, 1, `SELECT count(*) FROM recharge_allocations a JOIN card_uses u USING(item_id)
		WHERE a.cny_amount=20 AND a.guga_per_cny=2.000000000001 AND u.card_id=$1`, c.ID)

	f.now = *c.ExpiresAt
	p.At = f.now
	if replay, err := f.s.UseCard(f.ctx, p, c.ID, q.QuoteToken); err != nil || replay.Result == nil || replay.Result.LedgerID != used.Result.LedgerID {
		t.Fatalf("expired claim replay: %+v, %v", replay, err)
	}
	next := directBenefitCard(t, f, b, 1)
	nextQuote := benefitQuote(t, f, next)
	if _, err := f.s.UseCard(f.ctx, p, next.ID, nextQuote.QuoteToken); !errors.Is(err, ErrConflict) {
		t.Fatalf("operation ID used for another card: %v", err)
	}
	f.now = *next.ExpiresAt
	if _, err := f.s.UseCard(f.ctx, billingIntegrationWrite(t, f.user.ID, "at expiry", f.now), next.ID, nextQuote.QuoteToken); !errors.Is(err, ErrConflict) {
		t.Fatalf("used card exactly at expiration: %v", err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM card_uses`)
}

func TestCardSubscriptionPostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	b := CardBenefit{Kind: "SUB", Name: " 体验订阅 ", PeriodDays: 28, PeriodCount: 1, AllowanceUSD: "100", ModelIDs: []string{"billing-priced-model"}}
	c := directBenefitCard(t, f, b, 1)
	q := benefitQuote(t, f, c)
	p := billingIntegrationWrite(t, f.user.ID, "activate", f.now)
	if err := f.s.SyncModelAccessCatalog(f.ctx, []string{"different-model"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UseCard(f.ctx, p, c.ID, q.QuoteToken); !errors.Is(err, ErrConflict) {
		t.Fatalf("activated unavailable model: %v", err)
	}
	if q, err := f.s.PreviewCard(f.ctx, f.user.ID, c.ID); err != nil || q.Blocked == "" || q.QuoteToken != "" {
		t.Fatalf("inactive catalog: %+v, %v", q, err)
	}
	if err := f.s.SyncModelAccessCatalog(f.ctx, b.ModelIDs); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(23 * time.Hour)
	p.At = f.now
	first, err := f.s.UseCard(f.ctx, p, c.ID, benefitQuote(t, f, c).QuoteToken)
	if err != nil || first.Result == nil || first.Result.EndsAt == nil || !first.Result.EndsAt.Equal(f.now.AddDate(0, 0, 28)) {
		t.Fatalf("subscription expiry: %+v, %v", first, err)
	}
	if _, err := f.s.QuoteBillingSubscriptionRefund(f.ctx, f.user.ID, first.Result.SubscriptionID, f.now); !errors.Is(err, ErrBillingRefundUnavailable) {
		t.Fatalf("refund gift subscription: %v", err)
	}
	b.PeriodCount = 0
	c = directBenefitCard(t, f, b, 0)
	second, err := f.s.UseCard(f.ctx, billingIntegrationWrite(t, f.user.ID, "second subscription", f.now), c.ID, benefitQuote(t, f, c).QuoteToken)
	if err != nil || second.Result == nil || second.Result.EndsAt != nil || first.Result.SubscriptionID == second.Result.SubscriptionID {
		t.Fatalf("independent infinite subscription: %+v, %v", second, err)
	}
	retentionCount(t, f, 2, `SELECT count(*) FROM billing_subscriptions WHERE enabled AND user_id=$1 AND name='体验订阅'
		AND plan_id IS NULL AND period_days=28 AND allowance_usd=100`, f.user.ID)
	retentionCount(t, f, 2, `SELECT count(*) FROM billing_ledger_entries WHERE entry_type='subscription_set' AND cash_delta_usd=0
		AND transaction_snapshot->>'card_kind'='SUB'`)
	retentionCount(t, f, 0, `SELECT count(*) FROM marketplace_sales`)
	f.now = *first.Result.EndsAt
	state, err := f.s.GetBillingState(f.ctx, f.user.ID, 20, 0)
	if err != nil || state.BalanceUSD != "0.000000000000" || len(state.Subscriptions) != 1 || state.Subscriptions[0].ID != second.Result.SubscriptionID ||
		state.Subscriptions[0].CurrentPeriodNumber != 2 || state.Subscriptions[0].CanRenew {
		t.Fatalf("subscription state after rollover: %+v, %v", state.Subscriptions, err)
	}
}

// A confirmation just before expiry may overlap an Owner replacing the
// expired copy. Whichever obtains the issuance item first, it funds one use.
func TestCardTopupUseAndReissuePostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	billingIntegrationSetRate(t, f.ctx, f.s, f.actor.ID, "2", f.now)
	c := directBenefitCard(t, f, CardBenefit{Kind: "TOPUP", CNYAmount: "10"}, 1)
	q := benefitQuote(t, f, c)
	f.now = *c.ExpiresAt
	buyer := billingIntegrationWrite(t, f.user.ID, "use original", f.now.Add(-time.Microsecond))
	owner := billingIntegrationWrite(t, f.actor.ID, "replace expired prepaid", f.now)
	used, replaced := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := f.s.UseCard(f.ctx, buyer, c.ID, q.QuoteToken)
		used <- err
	}()
	go func() {
		_, err := f.s.ReissueCard(f.ctx, owner, c.ItemID, false, c.ID, CardTerms{})
		replaced <- err
	}()
	useErr, replacementErr := <-used, <-replaced
	switch {
	case useErr == nil && errors.Is(replacementErr, ErrConflict):
	case replacementErr == nil && (errors.Is(useErr, ErrConflict) || errors.Is(useErr, ErrNotFound)):
		list, err := f.s.ListUserCards(f.ctx, f.user.ID, "available", 10, 0)
		if err != nil || len(list.Cards) != 1 || list.Cards[0].ID == c.ID || list.Cards[0].ItemID != c.ItemID {
			t.Fatalf("invalid replacement %+v: %v", list, err)
		}
		copy := list.Cards[0]
		q := benefitQuote(t, f, copy)
		if _, err := f.s.UseCard(f.ctx, billingIntegrationWrite(t, f.user.ID, "use replacement", f.now), copy.ID, q.QuoteToken); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("concurrent use and replacement: %v, %v", useErr, replacementErr)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM card_uses WHERE item_id=$1`, c.ItemID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=20`, f.user.ID)
	batches, err := f.s.ListRedemptionBatches(f.ctx, "", 10, 0)
	if err != nil || len(batches.Batches) != 1 || batches.Batches[0].CreditedCNY != "10.000000000000" || batches.Batches[0].OutstandingCNY != "0.000000000000" {
		t.Fatalf("prepaid reconciliation %+v: %v", batches, err)
	}
}
