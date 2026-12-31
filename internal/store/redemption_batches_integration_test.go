//go:build integration

package store

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func newCardBatch(t *testing.T, f *billingPlanFixture, d RedemptionDraft) (RedemptionResult, BillingWriteParams, string) {
	t.Helper()
	p := billingIntegrationWrite(t, f.actor.ID, "test batch", f.now)
	q, err := f.s.PreviewRedemptionBatch(f.ctx, p, d)
	if err != nil || len(q.InvalidUserIDs) > 0 {
		t.Fatalf("preview: %+v %v", q, err)
	}
	v, err := f.s.CreateRedemptionBatch(f.ctx, p, d, q.QuoteToken)
	if err != nil {
		t.Fatal(err)
	}
	return v, p, q.QuoteToken
}

func TestRedemptionDirectRetryPostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	other := globalUsageIntegrationUser(t, f.ctx, f.s, "card-recipient", UserRoleMember)
	// One failing row must roll back every copy for this member only.
	_, err := f.s.db.ExecContext(f.ctx, `CREATE FUNCTION reject_one_card() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
 IF (SELECT username FROM users WHERE id=NEW.user_id)='card-recipient' AND
 (SELECT ordinal FROM redemption_items WHERE id=NEW.item_id)=2 THEN RAISE EXCEPTION 'synthetic failure'; END IF;
 RETURN NEW;
 END $$;
 CREATE TRIGGER reject_copy BEFORE INSERT ON user_cards FOR EACH ROW EXECUTE FUNCTION reject_one_card()`)
	if err != nil {
		t.Fatal(err)
	}
	d := RedemptionDraft{DeliveryMode: "direct", CardsPerUser: 3, UserIDs: []string{f.user.ID, other.ID, f.user.ID}, Benefit: CardBenefit{Kind: "TOPUP", CNYAmount: "20"}, ReceiptRef: "batch-A"}
	created, p, quote := newCardBatch(t, f, d)
	counts := created.Batch.Counts
	if counts["available"] != 3 || counts["failed"] != 3 || created.Batch.Total != 6 || len(created.Codes) != 0 {
		t.Fatalf("unexpected delivery counts: %+v", counts)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM user_cards WHERE user_id=$1`, other.ID)
	retentionCount(t, f, 6, `SELECT count(*) FROM recharge_allocations`)
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_ledger_entries WHERE entry_type='recharge'`)
	d.UserIDs = []string{other.ID, f.user.ID}
	v, err := f.s.CreateRedemptionBatch(f.ctx, p, d, quote)
	if err != nil || !v.Replayed || v.Batch.ID != created.Batch.ID {
		t.Fatal("lost batch receipt", err)
	}
	d.CardsPerUser = 1
	if _, err = f.s.CreateRedemptionBatch(f.ctx, p, d, quote); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed batch replay: %v", err)
	}
	if _, err = f.s.PreviewRedemptionBatch(f.ctx, p, d); !errors.Is(err, ErrReceiptUsed) {
		t.Fatalf("duplicate payment: %v", err)
	}
	if _, err = f.s.db.ExecContext(f.ctx, "DROP TRIGGER reject_copy ON user_cards"); err != nil {
		t.Fatal(err)
	}
	retry := billingIntegrationWrite(t, f.actor.ID, "retry", f.now)
	for range 2 {
		v, err = f.s.ChangeRedemptionBatch(f.ctx, retry, created.Batch.ID, "retry")
		if err != nil || v.Batch.Counts["available"] != 6 || v.Batch.Counts["failed"] != 0 {
			t.Fatalf("retry: %+v %v", v.Batch.Counts, err)
		}
	}
	retentionCount(t, f, 6, `SELECT count(*) FROM user_cards`)
	retentionCount(t, f, 6, `SELECT count(*) FROM recharge_allocations`)
	retentionCount(t, f, 0, `SELECT count(*) FROM redemption_codes`)
	retentionCount(t, f, 2, `SELECT count(*) FROM audit_events WHERE event_type='billing.cards_delivered'`)
}

func TestRedemptionCodesRaceAndExpiryPostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	other := globalUsageIntegrationUser(t, f.ctx, f.s, "card-contender", UserRoleMember)
	deadline := f.now.Add(time.Hour)
	d := RedemptionDraft{DeliveryMode: "code", Quantity: 10, CardTerms: CardTerms{CodeExpiresAt: &deadline, CardValidDays: 2}, Benefit: CardBenefit{Kind: "GIFT", GugaAmount: "0.125"}}
	created, _, _ := newCardBatch(t, f, d)
	users := []string{other.ID, f.user.ID}
	answers := make(chan error, 8)
	for n := range cap(answers) {
		p := billingIntegrationWrite(t, users[n%2], "claim", f.now)
		go func() {
			c, err := f.s.RedeemCard(f.ctx, p, created.Codes[0].Code)
			if err == nil && (c.ExpiresAt == nil || !c.ExpiresAt.Equal(f.now.Add(48*time.Hour))) {
				err = ErrInvalid
			}
			answers <- err
		}()
	}
	won := 0
	for range cap(answers) {
		err := <-answers
		if err == nil {
			won++
		} else if !errors.Is(err, ErrCardUnavailable) {
			t.Fatal(err)
		}
	}
	if won != 1 {
		t.Fatalf("%d claims won", won)
	}
	p := billingIntegrationWrite(t, f.user.ID, "claim at deadline", deadline)
	if _, err := f.s.RedeemCard(f.ctx, p, created.Codes[1].Code); !errors.Is(err, ErrCardUnavailable) {
		t.Fatalf("expiry boundary: %v", err)
	}
	var wg sync.WaitGroup
	for _, c := range created.Codes[1:] {
		p := billingIntegrationWrite(t, f.user.ID, "claim", f.now)
		wg.Go(func() {
			_, err := f.s.RedeemCard(f.ctx, p, c.Code)
			if err != nil && !errors.Is(err, ErrCardUnavailable) {
				t.Errorf("claim concurrently: %v", err)
			}
		})
	}
	_, err := f.s.ChangeRedemptionBatch(f.ctx, billingIntegrationWrite(t, f.actor.ID, "revoke", f.now), created.Batch.ID, "revoke")
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.s.ListRedemptionItems(f.ctx, created.Batch.ID, 100, 0)
	if err != nil || v.Batch.Counts["available"]+v.Batch.Counts["revoked"] != 10 || v.Items[0].Status != "available" {
		t.Fatalf("inconsistent claim/revoke: %+v %v", v, err)
	}
	retentionCount(t, f, int64(v.Batch.Counts["available"]), `SELECT count(*) FROM user_cards`)
}

func TestRedemptionResumeAndQuotePostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	unknown, _ := newUUID()
	p := billingIntegrationWrite(t, f.actor.ID, "batch", f.now)
	d := RedemptionDraft{DeliveryMode: "direct", UserIDs: []string{unknown}, CardsPerUser: 2, Benefit: CardBenefit{Kind: "TOPUP", CNYAmount: "20"}, ReceiptRef: "batch-B"}
	q, err := f.s.PreviewRedemptionBatch(f.ctx, p, d)
	if err != nil || len(q.InvalidUserIDs) != 1 {
		t.Fatalf("unknown recipients: %+v %v", q, err)
	}
	if _, err = f.s.CreateRedemptionBatch(f.ctx, p, d, q.QuoteToken); !errors.Is(err, ErrCardQuote) {
		t.Fatal("invalid recipients accepted", err)
	}
	d.UserIDs = []string{f.user.ID}
	q, err = f.s.PreviewRedemptionBatch(f.ctx, p, d)
	if err != nil {
		t.Fatal(err)
	}
	billingIntegrationSetRate(t, f.ctx, f.s, f.actor.ID, "3", f.now)
	if _, err = f.s.CreateRedemptionBatch(f.ctx, p, d, q.QuoteToken); !errors.Is(err, ErrCardQuote) {
		t.Fatal("stale rate accepted", err)
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM redemption_batches`)
	// Simulate an interruption after the durable queue was created.
	_, err = f.s.db.ExecContext(f.ctx, `WITH b AS (INSERT INTO redemption_batches(actor_user_id,operation_id,reason,delivery_mode,total,cards_per_user,
 benefit,created_at) VALUES($1,$2,'resume','direct',2,2,'{"kind":"GIFT","guga_amount":"1"}',$3) RETURNING id)
 INSERT INTO redemption_items(batch_id,user_id,sequence,ordinal,status)
 SELECT b.id,$4,n,n,'pending' FROM b,generate_series(1,2) n`, f.actor.ID, p.OperationID, f.now, f.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := f.s.DeliverPendingCards(f.ctx, ""); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	retentionCount(t, f, 2, `SELECT count(*) FROM user_cards`)
	retentionCount(t, f, 1, `SELECT count(*) FROM audit_events WHERE event_type='billing.cards_delivered'`)
}

func TestRedemptionFailedPrepaidExtensionPostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	expiry := f.now.Add(time.Hour)
	_, err := f.s.db.ExecContext(f.ctx, `ALTER TABLE user_cards ADD CONSTRAINT reject_delivery CHECK (false)`)
	if err != nil {
		t.Fatal(err)
	}
	created, _, _ := newCardBatch(t, f, RedemptionDraft{DeliveryMode: "direct", CardsPerUser: 2, UserIDs: []string{f.user.ID},
		CardTerms: CardTerms{CardExpiresAt: &expiry}, Benefit: CardBenefit{Kind: "TOPUP", CNYAmount: "10"}, ReceiptRef: "payment-with-expired-deadline"})
	if created.Batch.Counts["failed"] != 2 {
		t.Fatalf("expected failed delivery: %+v", created.Batch.Counts)
	}
	if _, err = f.s.db.ExecContext(f.ctx, "ALTER TABLE user_cards DROP CONSTRAINT reject_delivery"); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ListRedemptionItems(f.ctx, created.Batch.ID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	target := list.Items[0].ID
	reissue := func(expected string) (RedemptionResult, error) {
		p := billingIntegrationWrite(t, f.actor.ID, "extend recipient", f.now)
		return f.s.ReissueCard(f.ctx, p, target, false, expected, CardTerms{CardValidDays: 2})
	}
	if _, err = reissue(""); !errors.Is(err, ErrConflict) {
		t.Fatalf("early extension: %v", err)
	}
	f.now = expiry
	v, err := reissue("")
	if err != nil || v.Batch.Counts["available"] != 2 || v.Batch.OutstandingCNY != "20.000000000000" {
		t.Fatalf("extension: %+v %v", v, err)
	}
	list, err = f.s.ListRedemptionItems(f.ctx, created.Batch.ID, 10, 0)
	if err != nil || list.Items[0].CardID == "" {
		t.Fatalf("missing card id: %v", err)
	}
	if _, err = reissue(""); !errors.Is(err, ErrConflict) {
		t.Fatalf("repeat delivery: %v", err)
	}
	first := list.Items[0].CardID
	f.now = f.now.Add(48 * time.Hour)
	if _, err = reissue(first); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(48 * time.Hour)
	if _, err = reissue(first); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}
	retentionCount(t, f, 2, "SELECT count(*) FROM recharge_allocations")
	retentionCount(t, f, 2, "SELECT count(*) FROM user_cards WHERE replaced_at IS NULL")
	retentionCount(t, f, 0, "SELECT count(*) FROM redemption_codes")
}

func TestRedemptionMaximumBatchPostgresIntegration(t *testing.T) {
	f := benefitFixture(t)
	d := RedemptionDraft{DeliveryMode: "code", Quantity: 1000, Benefit: CardBenefit{Kind: "TOPUP", CNYAmount: "0.123456"}, ReceiptRef: "full-batch"}
	created, p, _ := newCardBatch(t, f, d)
	if len(created.Codes) != 1000 || created.Batch.Counts["unclaimed"] != 1000 || created.Batch.OutstandingCNY != "123.456000000000" {
		t.Fatalf("unexpected maximum batch size or total: %d, %+v", len(created.Codes), created.Batch)
	}
	retentionCount(t, f, 1000, "SELECT count(*) FROM recharge_allocations")
	retentionCount(t, f, 1000, "SELECT count(DISTINCT digest) FROM redemption_codes")
	for _, index := range []int{0, 499, 999} {
		code := created.Codes[index]
		card, err := f.s.RedeemCard(f.ctx, billingIntegrationWrite(t, f.user.ID, "check", f.now), code.Code)
		if err != nil {
			t.Fatal(err)
		}
		retentionCount(t, f, 1, `SELECT count(*) FROM redemption_codes k JOIN redemption_items i ON i.id=k.item_id
			WHERE i.sequence=$1 AND i.id=$2 AND k.id=$3`, index+1, card.ItemID, code.ID)
	}
	d.ReceiptRef = "oversize"
	d.Quantity++
	if _, err := f.s.PreviewRedemptionBatch(f.ctx, p, d); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized batch: %v", err)
	}
}
