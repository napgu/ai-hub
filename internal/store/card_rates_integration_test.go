//go:build integration

package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestRateCardAdmissionAndSettlement(t *testing.T) {
	f := benefitFixture(t)
	ctx, s := f.ctx, f.s
	billingIntegrationModelScopes(t, ctx, s, "billing-priced-model", "claude-test", "gemini-test")
	f.fund(t, "20")
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=1.5 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO billing_channel_user_multipliers(channel_id,user_id,gpt,claude)
        VALUES($1,$2,0.8,0.5)`, f.key.ChannelID, f.user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutSubscription(ctx, PutSubscriptionParams{BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "split payment", f.now),
		UserID: f.user.ID, Name: "Split", Tier: BillingTierWeek, AllowanceUSD: "1", ModelIDs: []string{"billing-priced-model"}}); err != nil {
		t.Fatal(err)
	}
	benefit := CardBenefit{Kind: "RATE", ChannelID: f.key.ChannelID, DurationDays: 7, Rates: map[string]string{"gpt": "0.7", "claude": "0.6"}}
	card := directBenefitCard(t, f, benefit, 1)
	q := benefitQuote(t, f, card)
	if q.CurrentRates["gpt"] != "0.800000000000" || q.Rates["gpt"] != "0.7" || q.Rates["claude"] != "0.500000000000" {
		t.Fatalf("partly discounted card %+v", q)
	}
	checkPrice := func(user, expected string, active, applied bool) {
		t.Helper()
		channels, err := s.ListUserBillingChannels(ctx, user)
		if err != nil || len(channels) != 1 {
			t.Fatalf("list user channels %+v: %v", channels, err)
		}
		c := channels[0]
		gpt := c.Families["gpt"]
		if gpt.Multiplier != expected || (gpt.RateCard != nil) != active || active && gpt.RateCard.Applied != applied || c.Families["gemini"].RateCard != nil {
			t.Fatalf("unexpected member price %+v", c)
		}
		promo, err := s.UserBillingPromotions(ctx, user)
		if err != nil || !reflect.DeepEqual(promo.DefaultChannel, &c) {
			t.Fatalf("inconsistent default channel %+v: %v", promo, err)
		}
	}
	checkPrice(f.user.ID, "0.800000000000", false, false)
	f.now = f.now.Add(23 * time.Hour)
	activation := f.now
	write := billingIntegrationWrite(t, f.user.ID, "activate rate", activation)
	used, err := s.UseCard(ctx, write, card.ID, q.QuoteToken)
	if err != nil || used.Result == nil || used.Result.EndsAt == nil || !used.Result.EndsAt.Equal(activation.Add(7*24*time.Hour)) {
		t.Fatalf("activate %+v: %v", used, err)
	}
	// Neither a shorter tie nor a later, more expensive offer should
	// replace the original grant in the price display or admission snapshot.
	for _, rate := range []string{"0.7", "0.75"} {
		extra := directBenefitCard(t, f, CardBenefit{Kind: "RATE", ChannelID: f.key.ChannelID, DurationDays: 2, Rates: map[string]string{"gpt": rate}}, 1)
		extraQuote := benefitQuote(t, f, extra)
		if len(extraQuote.Warnings) == 0 || extraQuote.Rates["gpt"] != "0.700000000000" {
			t.Fatalf("missing overlap warning or lower price %+v", extraQuote)
		}
		if _, err := s.UseCard(ctx, billingIntegrationWrite(t, f.user.ID, "overlap", f.now), extra.ID, extraQuote.QuoteToken); err != nil {
			t.Fatal(err)
		}
	}
	checkPrice(f.user.ID, "0.700000000000", true, true)
	checkPrice(f.actor.ID, "1.500000000000", false, false)
	f.now = activation.Add(-time.Microsecond)
	checkPrice(f.user.ID, "0.800000000000", false, false)
	f.now = activation
	r := billingIntegrationReserveAndComplete(t, ctx, s, f.user, f.key, "admit-with-rate-card", f.now, 2_000_000, "1", "billing-priced-model")
	snapshot, err := readTestBillingChannelSnapshot(f, r.RequestID)
	if err != nil || snapshot["platform"].Multiplier != "0.700000000000" || snapshot["platform"].RateGrantID == "" {
		t.Fatalf("price snapshot %+v: %v", snapshot, err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM channel_rate_grants WHERE id=$1 AND card_id=$2 AND family='gpt'`, snapshot["platform"].RateGrantID, card.ID)
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channel_user_multipliers SET gpt=0.6,claude=1 WHERE user_id=$1`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	checkPrice(f.user.ID, "0.600000000000", true, false)
	if options, err := s.ListUserBillingChannels(ctx, f.user.ID); err != nil || options[0].Families["claude"].Multiplier != "0.600000000000" {
		t.Fatalf("did not restore advertised Claude price: %+v, %v", options, err)
	}
	f.now = used.Result.EndsAt.Add(-time.Microsecond)
	checkPrice(f.user.ID, "0.600000000000", true, false)
	f.now = *used.Result.EndsAt
	checkPrice(f.user.ID, "0.600000000000", false, false)
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE channel_rate_grants RENAME TO offline_rates`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdmitRequest(ctx, billingIntegrationAdmission(f.user, f.key, "missing-grant-table", f.now)); err == nil {
		t.Fatal("admission silently fell back to ordinary price")
	}
	// Recovery needs no live price tables and charges a mixed payment once.
	restarted := modelMultiplierIntegrationReopen(t, ctx, s)
	for range 2 {
		settled, err := restarted.SettleBilling(ctx, r.RequestID, f.now)
		if err != nil {
			t.Fatal(err)
		}
		assertBillingChannelSettlement(t, settled, "1.400000000000", "1.400000000000", "0.000000000000")
	}
	billingIntegrationAssertAllocations(t, ctx, restarted, r.RequestID, []string{"subscription", "cash"}, []string{"1.000000000000", "0.400000000000"})
	retentionCount(t, f, 1, `SELECT count(*) FROM billing_ledger_entries WHERE request_id=$1 AND transaction_snapshot->'channel_charges'->0->>'rate_grant_id'=$2`, r.RequestID, snapshot["platform"].RateGrantID)
}

func TestRateCardPrivateChannelAndDeletion(t *testing.T) {
	f := benefitFixture(t)
	ctx, s := f.ctx, f.s
	channel := selectedUserChannel(t, f)
	write := func(user string) BillingWriteParams {
		return billingIntegrationWrite(t, user, "test rate cards", f.now)
	}
	b := CardBenefit{Kind: "RATE", ChannelID: channel.ID, DurationDays: 1, Rates: map[string]string{"gpt": "0.5"}}
	denied, err := s.PreviewRedemptionBatch(ctx, write(f.actor.ID), RedemptionDraft{DeliveryMode: "direct", UserIDs: []string{f.actor.ID}, CardsPerUser: 1, Benefit: b})
	if err != nil || len(denied.InvalidUserIDs) != 1 {
		t.Fatalf("missing unauthorized recipient %+v: %v", denied, err)
	}
	issue := write(f.actor.ID)
	d := RedemptionDraft{DeliveryMode: "code", Quantity: 1, Benefit: b}
	q, err := s.PreviewRedemptionBatch(ctx, issue, d)
	if err != nil || q.Benefit.ChannelName != channel.Name {
		t.Fatalf("rate preview %+v: %v", q, err)
	}
	issued, err := s.CreateRedemptionBatch(ctx, issue, d, q.QuoteToken)
	if err != nil || len(issued.Codes) != 1 {
		t.Fatalf("create rate codes: %v", err)
	}
	code := issued.Codes[0].Code
	if _, err := s.RedeemCard(ctx, write(f.actor.ID), code); !errors.Is(err, ErrCardUnavailable) {
		t.Fatalf("code unlocked private channel: %v", err)
	}
	checkBlock := func(want ChannelCardUsage) {
		t.Helper()
		list, err := s.ListBillingChannels(ctx)
		if err != nil || len(list) != 2 || list[1].CardUsage == nil || *list[1].CardUsage != want {
			t.Fatalf("channel usage %+v, want %+v: %v", list, want, err)
		}
		err = s.DeleteBillingChannel(ctx, DeleteBillingChannelParams{BillingWriteParams: write(f.actor.ID), ChannelID: channel.ID, Revision: channel.Revision})
		if !errors.Is(err, ErrChannelCardsInUse) {
			t.Fatalf("missing card deletion guard: %v", err)
		}
	}
	checkBlock(ChannelCardUsage{Codes: 1})
	card, err := s.RedeemCard(ctx, write(f.user.ID), code)
	if err != nil {
		t.Fatal(err)
	}
	checkBlock(ChannelCardUsage{Cards: 1})
	preview := benefitQuote(t, f, card)
	edit := func(members, models []string) {
		t.Helper()
		channel, err = s.UpdateBillingChannel(ctx, BillingChannelWriteParams{BillingWriteParams: write(f.actor.ID), ChannelID: channel.ID, Revision: channel.Revision, Name: channel.Name, Families: channel.Families,
			ModelIDs: models, Access: &BillingChannelAccess{Visibility: "selected", MemberIDs: members}})
		if err != nil {
			t.Fatal(err)
		}
	}
	members := []string{f.user.ID}
	models := []string{"billing-priced-model"}
	for _, change := range []struct{ members, models []string }{{nil, models}, {members, []string{}}} {
		edit(change.members, change.models)
		if _, err := s.UseCard(ctx, write(f.user.ID), card.ID, preview.QuoteToken); !errors.Is(err, ErrConflict) {
			t.Fatalf("used unavailable card: %v", err)
		}
	}
	edit(members, models)
	preview = benefitQuote(t, f, card)
	used, err := s.UseCard(ctx, write(f.user.ID), card.ID, preview.QuoteToken)
	if err != nil {
		t.Fatal(err)
	}
	edit(nil, models)
	if list, err := s.ListUserBillingChannels(ctx, f.user.ID); err != nil || len(list) != 1 {
		t.Fatalf("grant bypassed revocation %+v: %v", list, err)
	}
	edit(members, models)
	if list, err := s.ListUserBillingChannels(ctx, f.user.ID); err != nil || len(list) != 2 || list[0].Families["gpt"].Multiplier != "0.500000000000" {
		t.Fatalf("price not restored %+v: %v", list, err)
	}
	edit(members, []string{})
	checkBlock(ChannelCardUsage{Active: 1})
	f.now = *used.Result.EndsAt
	if err := s.DeleteBillingChannel(ctx, DeleteBillingChannelParams{BillingWriteParams: write(f.actor.ID), ChannelID: channel.ID, Revision: channel.Revision}); err != nil {
		t.Fatal(err)
	}
	retentionCount(t, f, 1, `SELECT count(*) FROM channel_rate_grants WHERE card_id=$1 AND channel_id IS NULL`, card.ID)
}

func TestRateCardConcurrentWindows(t *testing.T) {
	f := benefitFixture(t)
	ctx, s := f.ctx, f.s
	billingIntegrationModelScopes(t, ctx, s, "billing-priced-model", "gemini-test")
	b := CardBenefit{Kind: "RATE", ChannelID: f.key.ChannelID, DurationDays: 3, Rates: map[string]string{"gpt": "0.8"}}
	p := billingIntegrationWrite(t, f.actor.ID, "issue overlapping cards", f.now)
	d := RedemptionDraft{DeliveryMode: "direct", UserIDs: []string{f.user.ID}, CardsPerUser: 2, Benefit: b}
	q, err := s.PreviewRedemptionBatch(ctx, p, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateRedemptionBatch(ctx, p, d, q.QuoteToken); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListUserCards(ctx, f.user.ID, "available", 20, 0)
	if err != nil || len(list.Cards) != 2 {
		t.Fatalf("issue 2 cards %+v: %v", list, err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, card := range list.Cards {
		preview := benefitQuote(t, f, card)
		write := billingIntegrationWrite(t, f.user.ID, "activate", f.now)
		go func() {
			<-start
			_, err := s.UseCard(ctx, write, card.ID, preview.QuoteToken)
			results <- err
		}()
	}
	close(start)
	succeeded, conflict := 0, 0
	for range 2 {
		if err := <-results; err == nil {
			succeeded++
		} else if errors.Is(err, ErrConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if succeeded != 1 || conflict != 1 {
		t.Fatalf("overlap: success=%d conflict=%d", succeeded, conflict)
	}
	list, err = s.ListUserCards(ctx, f.user.ID, "available", 20, 0)
	if err != nil || len(list.Cards) != 1 {
		t.Fatalf("lost other card %+v: %v", list, err)
	}
	// A different family can overlap. Its longer lifetime must neither
	// delay a subsequent GPT card nor be overwritten by that activation.
	gemini := directBenefitCard(t, f, CardBenefit{Kind: "RATE", ChannelID: f.key.ChannelID, DurationDays: 5, Rates: map[string]string{"gemini": "0.4"}}, 0)
	quote := benefitQuote(t, f, gemini)
	if _, err := s.UseCard(ctx, billingIntegrationWrite(t, f.user.ID, "parallel Gemini", f.now), gemini.ID, quote.QuoteToken); err != nil {
		t.Fatal(err)
	}
	card := list.Cards[0]
	// A concurrent activation changed the original quote. Confirming the
	// new overlap warning must allow immediate use of the remaining card.
	overlap := benefitQuote(t, f, card)
	if len(overlap.Warnings) == 0 || overlap.ConflictUntil == nil || !overlap.ConflictUntil.Equal(f.now.Add(72*time.Hour)) {
		t.Fatalf("missing overlap warning %+v", overlap)
	}
	if _, err := s.UseCard(ctx, billingIntegrationWrite(t, f.user.ID, "confirm overlap", f.now), card.ID, overlap.QuoteToken); err != nil {
		t.Fatal(err)
	}
	retentionCount(t, f, 2, `SELECT count(*) FROM channel_rate_grants WHERE user_id=$1 AND family='gpt' AND starts_at=$2`, f.user.ID, f.now)
	f.now = *overlap.ConflictUntil
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=0.7 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	card = directBenefitCard(t, f, b, 0)
	next := benefitQuote(t, f, card)
	if len(next.Warnings) == 0 || next.ConflictUntil != nil || next.Rates["gpt"] != "0.700000000000" {
		t.Fatalf("expected confirmation without immediate savings %+v", next)
	}
	if _, err := s.UseCard(ctx, billingIntegrationWrite(t, f.user.ID, "no immediate savings", f.now), card.ID, next.QuoteToken); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=1 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	channels, err := s.ListUserBillingChannels(ctx, f.user.ID)
	if err != nil || len(channels) != 1 || channels[0].Families["gpt"].Multiplier != "0.800000000000" {
		t.Fatalf("grant missing after base price increase %+v: %v", channels, err)
	}
	retentionCount(t, f, 2, `SELECT count(*) FROM channel_rate_grants WHERE user_id=$1 AND starts_at<=$2 AND ends_at>$2`, f.user.ID, f.now)
}
