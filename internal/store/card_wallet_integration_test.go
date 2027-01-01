//go:build integration

package store

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestCardBatchMixedActivationAndReplay(t *testing.T) {
	f := benefitFixture(t)
	ctx, s := f.ctx, f.s
	billingIntegrationModelScopes(t, ctx, s, "billing-priced-model", "gemini-test")
	billingIntegrationSetRate(t, ctx, s, f.actor.ID, "2", f.now)
	gift := directBenefitCard(t, f, CardBenefit{Kind: "GIFT", GugaAmount: "3"}, 1)
	topup := directBenefitCard(t, f, CardBenefit{Kind: "TOPUP", CNYAmount: "10"}, 1)
	sub := CardBenefit{Kind: "SUB", Name: "Independent", PeriodDays: 7, PeriodCount: 2, AllowanceUSD: "50", ModelIDs: []string{"billing-priced-model"}}
	sub1 := directBenefitCard(t, f, sub, 1)
	sub2 := directBenefitCard(t, f, sub, 1)
	short := directBenefitCard(t, f, CardBenefit{Kind: "RATE", ChannelID: f.key.ChannelID, DurationDays: 7, Rates: map[string]string{"gpt": "0.6"}}, 1)
	long := directBenefitCard(t, f, CardBenefit{Kind: "RATE", ChannelID: f.key.ChannelID, DurationDays: 30, Rates: map[string]string{"gpt": "0.8", "gemini": "0.9"}}, 1)
	ids := []string{gift.ID, sub1.ID, long.ID, sub2.ID, topup.ID, short.ID}
	q, err := s.PreviewCards(ctx, f.user.ID, ids)
	if err != nil || q.QuoteToken == "" || len(q.Previews) != len(ids) || q.BalanceAfter != "23.000000000000" || q.Previews[4].BalanceBefore != "3.000000000000" {
		t.Fatalf("mixed quote %+v: %v", q, err)
	}
	for _, i := range []int{2, 5} {
		if len(q.Previews[i].Warnings) == 0 || q.Previews[i].Rates["gpt"] != "0.6" || q.Previews[i].CurrentRates["gpt"] != "1.000000000000" {
			t.Fatalf("incorrect combined rate %+v", q.Previews[i])
		}
	}
	f.now = f.now.Add(2 * time.Hour)
	write := billingIntegrationWrite(t, f.user.ID, "batch", f.now)
	// Failure on the last card must roll back all effects, including receipts.
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE channel_rate_grants ADD CONSTRAINT fail_short CHECK (multiplier <> 0.6)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseCards(ctx, write, ids, q.QuoteToken); err == nil {
		t.Fatal("expected last grant to fail")
	}
	retentionCount(t, f, 0, `SELECT count(*) FROM card_uses WHERE user_id=$1`, f.user.ID)
	retentionCount(t, f, 0, `SELECT count(*) FROM billing_subscriptions WHERE user_id=$1`, f.user.ID)
	retentionCount(t, f, 0, `SELECT count(*) FROM channel_rate_grants WHERE user_id=$1`, f.user.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=0`, f.user.ID)
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE channel_rate_grants DROP CONSTRAINT fail_short`); err != nil {
		t.Fatal(err)
	}

	type reply struct {
		cards []UserCard
		err   error
	}
	ch := make(chan reply, 5)
	for range cap(ch) {
		go func() {
			cards, err := s.UseCards(ctx, write, ids, q.QuoteToken)
			ch <- reply{cards, err}
		}()
	}
	var used []UserCard
	for range cap(ch) {
		r := <-ch
		if r.err != nil || len(r.cards) != len(ids) || used != nil && !reflect.DeepEqual(used, r.cards) {
			t.Fatalf("concurrent activation result %+v: %v", r.cards, r.err)
		}
		used = r.cards
	}
	for i, c := range used {
		if c.ID != ids[i] || c.UsedAt == nil || !c.UsedAt.Equal(f.now) || c.Result == nil {
			t.Fatalf("wrong receipt %d: %+v", i, c)
		}
	}
	if used[1].Result.SubscriptionID == used[3].Result.SubscriptionID || !used[1].Result.EndsAt.Equal(f.now.AddDate(0, 0, 14)) || !used[3].Result.EndsAt.Equal(*used[1].Result.EndsAt) {
		t.Fatalf("independent subscriptions %+v %+v", used[1].Result, used[3].Result)
	}
	retentionCount(t, f, 6, `SELECT count(DISTINCT operation_id) FROM card_uses WHERE batch_operation_id=$1 AND used_at=$2`, write.OperationID, f.now)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=23`, f.user.ID)
	retentionCount(t, f, 3, `SELECT count(*) FROM channel_rate_grants WHERE user_id=$1 AND starts_at=$2`, f.user.ID, f.now)
	if _, err := s.UseCards(ctx, write, ids[1:], q.QuoteToken); !errors.Is(err, ErrConflict) {
		t.Fatalf("modified replay: %v", err)
	}
	list, err := s.FilterUserCards(ctx, f.user.ID, CardFilter{Status: "used", Sort: "expiry", Order: "desc"}, 10, 0)
	if err != nil || len(list.Cards) != 6 || list.Cards[0].ID != long.ID || list.Cards[3].ID != short.ID {
		t.Fatalf("used benefits not sorted by expiry %+v: %v", list, err)
	}
	check := func(gpt, gemini string) {
		t.Helper()
		channels, err := s.ListUserBillingChannels(ctx, f.user.ID)
		if err != nil || len(channels) != 1 || channels[0].Families["gpt"].Multiplier != gpt || channels[0].Families["gemini"].Multiplier != gemini {
			t.Fatalf("price at %s, expected GPT=%s Gemini=%s, got %+v: %v", f.now, gpt, gemini, channels, err)
		}
	}
	check("0.600000000000", "0.900000000000")
	if _, err := s.db.ExecContext(ctx, `INSERT INTO billing_channel_user_multipliers(channel_id,user_id,gpt) VALUES($1,$2,0.5)`, f.key.ChannelID, f.user.ID); err != nil {
		t.Fatal(err)
	}
	check("0.500000000000", "0.900000000000")
	if _, err := s.db.ExecContext(ctx, `DELETE FROM billing_channel_user_multipliers WHERE user_id=$1`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	f.now = *used[5].Result.EndsAt
	check("0.800000000000", "0.900000000000")
	f.now = *used[2].Result.EndsAt
	check("1.000000000000", "1.000000000000")
	write.At = f.now
	if replay, err := s.UseCards(ctx, write, ids, q.QuoteToken); err != nil || !reflect.DeepEqual(used, replay) {
		t.Fatalf("replay after expiry %+v: %v", replay, err)
	}
}

func TestCardBatchOwnershipStaleAndConcurrentUse(t *testing.T) {
	f := benefitFixture(t)
	ctx, s := f.ctx, f.s
	gift := CardBenefit{Kind: "GIFT", GugaAmount: "4"}
	a, b, c := directBenefitCard(t, f, gift, 1), directBenefitCard(t, f, gift, 2), directBenefitCard(t, f, gift, 0)
	ids := []string{b.ID, a.ID}
	if q, err := s.PreviewCards(ctx, f.actor.ID, ids); err != nil || q.QuoteToken != "" || len(q.Previews) != 2 || q.Previews[0].Card.Benefit.Kind != "" || q.Previews[0].Blocked == "" {
		t.Fatalf("other user's cards exposed %+v: %v", q, err)
	}
	stale, err := s.PreviewCards(ctx, f.user.ID, ids)
	if err != nil || stale.QuoteToken == "" {
		t.Fatalf("stale preview %+v %v", stale, err)
	}
	f.now = *a.ExpiresAt
	write := func() BillingWriteParams { return billingIntegrationWrite(t, f.user.ID, "batch", f.now) }
	if _, err := s.UseCards(ctx, write(), ids, stale.QuoteToken); !errors.Is(err, ErrCardQuote) {
		t.Fatalf("expired card accepted: %v", err)
	}
	if q, err := s.PreviewCards(ctx, f.user.ID, ids); err != nil || q.QuoteToken != "" || q.Previews[1].Blocked == "" || q.Previews[0].Blocked != "" {
		t.Fatalf("missing expired card detail %+v: %v", q, err)
	}
	ids = []string{b.ID, c.ID}
	q, err := s.PreviewCards(ctx, f.user.ID, ids)
	if err != nil || q.QuoteToken == "" {
		t.Fatalf("valid batch %+v: %v", q, err)
	}
	one := benefitQuote(t, f, c)
	oneWrite, batchWrite := write(), write()
	finished := make(chan error, 2)
	go func() { _, err := s.UseCards(ctx, batchWrite, ids, q.QuoteToken); finished <- err }()
	go func() { _, err := s.UseCard(ctx, oneWrite, c.ID, one.QuoteToken); finished <- err }()
	var successes int
	for range 2 {
		if err := <-finished; err == nil {
			successes++
		} else if !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("successes=%d", successes)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM card_uses WHERE card_id=$1`, c.ID)
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=4*(SELECT count(*) FROM card_uses WHERE user_id=$1)`, f.user.ID)
}

func TestWalletFilteringAndExpiredDeletion(t *testing.T) {
	f := benefitFixture(t)
	ctx, s := f.ctx, f.s
	billingIntegrationSetRate(t, ctx, s, f.actor.ID, "2", f.now)
	topup := directBenefitCard(t, f, CardBenefit{Kind: "TOPUP", CNYAmount: "5"}, 1)
	f.now = f.now.Add(time.Hour)
	gift := directBenefitCard(t, f, CardBenefit{Kind: "GIFT", GugaAmount: "2"}, 0)
	f.now = f.now.Add(time.Hour)
	sub := directBenefitCard(t, f, CardBenefit{Kind: "SUB", Name: "Day", PeriodDays: 1, PeriodCount: 1, AllowanceUSD: "100", ModelIDs: []string{"billing-priced-model"}}, 2)
	f.now = f.now.Add(time.Hour)
	rate := directBenefitCard(t, f, CardBenefit{Kind: "RATE", ChannelID: f.key.ChannelID, DurationDays: 9, Rates: map[string]string{"gpt": "0.9"}}, 4)
	check := func(filter CardFilter, want ...string) {
		t.Helper()
		var got []string
		for i := range want {
			page, err := s.FilterUserCards(ctx, f.user.ID, filter, 1, i)
			if err != nil || len(page.Cards) != 1 || page.Total != len(want) || page.Counts["available"] != len(want) {
				t.Fatalf("page %+v %d: %+v, %v", filter, i, page, err)
			}
			got = append(got, page.Cards[0].ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%+v got %v want %v", filter, got, want)
		}
	}
	check(CardFilter{}, topup.ID, sub.ID, rate.ID, gift.ID)
	check(CardFilter{Kind: "SUB"}, sub.ID)
	check(CardFilter{Sort: "received", Order: "asc"}, topup.ID, gift.ID, sub.ID, rate.ID)
	check(CardFilter{Sort: "amount", Order: "asc"}, gift.ID, topup.ID, sub.ID, rate.ID)
	check(CardFilter{Sort: "amount", Order: "desc"}, topup.ID, gift.ID, sub.ID, rate.ID)
	check(CardFilter{Sort: "duration", Order: "desc"}, rate.ID, sub.ID, min(gift.ID, topup.ID), max(gift.ID, topup.ID))
	check(CardFilter{Sort: "expiry", Order: "desc"}, rate.ID, sub.ID, topup.ID, gift.ID)
	write := func(user string) BillingWriteParams { return billingIntegrationWrite(t, user, "wallet", f.now) }
	if err := s.DeleteExpiredCard(ctx, write(f.user.ID), topup.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("removed live card %v", err)
	}
	if _, err := s.UseCard(ctx, write(f.user.ID), sub.ID, benefitQuote(t, f, sub).QuoteToken); err != nil {
		t.Fatal(err)
	}
	f.now = *topup.ExpiresAt
	if err := s.DeleteExpiredCard(ctx, write(f.actor.ID), topup.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed another user's card: %v", err)
	}
	remove := write(f.user.ID)
	for range 2 {
		if err := s.DeleteExpiredCard(ctx, remove, topup.ID); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := s.ListUserCards(ctx, f.user.ID, "expired", 10, 0); err != nil || list.Total != 0 || list.Counts["expired"] != 0 {
		t.Fatalf("removed card visible %+v: %v", list, err)
	}
	if _, err := s.PreviewCard(ctx, f.user.ID, topup.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed card still accessible %v", err)
	}
	if _, err := s.ReissueCard(ctx, write(f.actor.ID), topup.ItemID, false, topup.ID, CardTerms{}); err != nil {
		t.Fatal(err)
	}
	list, err := s.FilterUserCards(ctx, f.user.ID, CardFilter{Kind: "TOPUP"}, 10, 0)
	if err != nil || list.Total != 1 || list.Cards[0].ID == topup.ID || list.Cards[0].ItemID != topup.ItemID {
		t.Fatalf("missing replacement %+v: %v", list, err)
	}
	replacement := list.Cards[0]
	if _, err := s.UseCard(ctx, write(f.user.ID), replacement.ID, benefitQuote(t, f, replacement).QuoteToken); err != nil {
		t.Fatal(err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_accounts WHERE user_id=$1 AND balance_usd=10`, f.user.ID)
	f.now = *sub.ExpiresAt
	if err := s.DeleteExpiredCard(ctx, write(f.user.ID), sub.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("removed a used card: %v", err)
	}
}
