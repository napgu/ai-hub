//go:build integration

package store

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// PostgreSQL itself rejects any attempt to roll a period, record a ledger
// entry or take a FOR UPDATE lock while serving a snapshot.
func (f *billingPlanFixture) usageFunding(t *testing.T, at time.Time) UsageFundingSnapshot {
	t.Helper()
	var result UsageFundingSnapshot
	err := f.s.withTx(f.ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(tx *sql.Tx) error {
		var err error
		result, err = readUsageFundingTx(f.ctx, tx, f.user.ID, at)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *billingPlanFixture) usageGroup(t *testing.T, name string, limit *string, starts *time.Time, count, priority int) Group {
	t.Helper()
	write := func() BillingWriteParams { return billingIntegrationWrite(t, f.user.ID, "usage group", f.now) }
	g, err := f.s.PutGroup(f.ctx, PutGroupParams{BillingWriteParams: write(), Name: name, LimitUSD: "10",
		MemberLimitUSD: limit, Period: "day", StartsAt: starts, PeriodCount: &count})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetGroupMembers(f.ctx, SetGroupMembersParams{BillingWriteParams: write(),
		GroupID: g.ID, Action: "add", UserIDs: []string{f.user.ID, f.actor.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetGroupMembershipPriority(f.ctx, SetGroupMembershipPreferenceParams{BillingWriteParams: write(),
		UserID: f.user.ID, GroupID: g.ID, Priority: priority}); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestUsageFundingSnapshotMixedAndIdleRenewal(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "16.50")
	plan := f.plan(t, BillingTierWeek, 1)
	order := f.purchase(t, plan, 0, 1)
	order.Quantity = 2
	bought, err := f.s.PurchaseBillingPlan(f.ctx, order)
	if err != nil {
		t.Fatal(err)
	}
	first, second := bought.Subscriptions[0], bought.Subscriptions[1]
	if err := f.s.SyncModelAccessCatalog(f.ctx, []string{"billing-priced-model", "next-model"}); err != nil {
		t.Fatal(err)
	}
	edit := f.edit(t, plan)
	edit.Tier, edit.PeriodDays, edit.ModelIDs, edit.AllowanceUSD = BillingTierCustom, 3, []string{"next-model"}, "17"
	next, err := f.s.UpdateBillingPlan(f.ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RenewBillingSubscription(f.ctx, f.renewal(t, next, first, 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_subscription_periods
		SET remaining_usd=CASE WHEN id=$1 THEN 6 ELSE 4 END WHERE id IN ($1,$2)`, first.PeriodID, second.PeriodID); err != nil {
		t.Fatal(err)
	}
	manual, err := f.s.PutSubscription(f.ctx, PutSubscriptionParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "manual grant", f.now),
		UserID:             f.user.ID, Name: "Manual", ModelIDs: plan.ModelIDs, Tier: BillingTierMonth, AllowanceUSD: "20"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetBillingSubscriptionPreferences(f.ctx, SetBillingSubscriptionPreferencesParams{
		BillingWriteParams: billingIntegrationWrite(t, f.user.ID, "pause payment", f.now),
		UserID:             f.user.ID, SubscriptionID: manual.ID, Priority: 2, ChargeEnabled: false}); err != nil {
		t.Fatal(err)
	}
	group := f.usageGroup(t, "Shared", new("5"), nil, 11, 3)
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE group_usage_periods SET used_usd=3 WHERE id=$1`, group.PeriodID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO group_member_usage(period_id,user_id,used_usd)
		VALUES ($1,$2,2),($1,$3,1)`, group.PeriodID, f.user.ID, f.actor.ID); err != nil {
		t.Fatal(err)
	}
	got := f.usageFunding(t, f.now)
	if got.Wallet.BalanceGuga != "8.500000000000" || got.Wallet.AvailableUSD != got.Wallet.BalanceGuga ||
		got.PersonalRemainingUSD != "18.500000000000" || got.SharedReferenceUSD != "3.000000000000" ||
		got.ReferenceRemainingUSD != "21.500000000000" || len(got.Subscriptions) != 3 || len(got.Groups) != 1 {
		t.Fatalf("wrong account totals: %+v", got)
	}
	a, b, c := got.Subscriptions[0], got.Subscriptions[1], got.Subscriptions[2]
	if a.ID != first.ID || b.ID != second.ID || c.ID != manual.ID || a.Source != "platform" || c.Source != "manual" ||
		a.UsedUSD != "4.000000000000" || a.ResetsAt == nil || !a.ResetsAt.Equal(a.PeriodEndsAt) ||
		a.ExpiresAt == nil || !a.ExpiresAt.Equal(f.now.AddDate(0, 0, 13)) || b.ResetsAt != nil || c.ChargeEnabled ||
		c.RemainingUSD != manual.RemainingUSD || c.ResetsAt == nil || c.ExpiresAt != nil {
		t.Fatalf("subscription instances or periods: %+v", got.Subscriptions)
	}
	g := got.Groups[0]
	if g.ID != group.ID || g.UsageGroupPeriod == nil || g.MemberUsedUSD != "2.000000000000" ||
		g.MemberRemainingUSD == nil || *g.MemberRemainingUSD != got.SharedReferenceUSD || g.ResetsAt == nil {
		t.Fatalf("member view: %+v", g.UsageGroupPeriod)
	}
	// The first subscription moves to the renewal's second period, the
	// second expires, and the group enters its last period at this instant.
	at := f.now.AddDate(0, 0, 10)
	idle := f.usageFunding(t, at)
	if len(idle.Subscriptions) != 2 || len(idle.Groups) != 1 || idle.ReferenceRemainingUSD != "30.500000000000" {
		t.Fatalf("projected totals: %+v", idle)
	}
	last := idle.Subscriptions[0]
	if last.ID != first.ID || last.PeriodDays != 3 || last.PeriodNumber != 3 || last.ResetsAt != nil ||
		!last.PeriodStartsAt.Equal(at) || !last.PeriodEndsAt.Equal(*a.ExpiresAt) || last.UsedUSD != usageFundingZero ||
		!reflect.DeepEqual(last.ModelIDs, edit.ModelIDs) || idle.Groups[0].PeriodNumber != 11 ||
		idle.Groups[0].MemberUsedUSD != usageFundingZero || idle.Groups[0].ResetsAt != nil {
		t.Fatalf("projected periods: %+v, %+v", last, idle.Groups[0].UsageGroupPeriod)
	}
	f.s.now = func() time.Time { return at }
	if _, err := f.s.GetBillingState(f.ctx, f.user.ID, 1, 0); err != nil {
		t.Fatal(err)
	}
	if rolled := f.usageFunding(t, at); !reflect.DeepEqual(rolled, idle) {
		t.Fatalf("projection differed after persisted rolls: got %+v, want %+v", rolled, idle)
	}
}

func TestUsageFundingSnapshotMemberPlanAndDebt(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "6")
	seller, plan := memberPeriodTestPlan(t, f, "2", 3)
	if _, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan.BillingPlan, 0, 1)); err != nil {
		t.Fatal(err)
	}
	f.fund(t, "-5")
	got := f.usageFunding(t, f.now)
	if got.Wallet.BalanceGuga != "-1.000000000000" || got.Wallet.AvailableUSD != usageFundingZero ||
		got.ReferenceRemainingUSD != "5.000000000000" || len(got.Subscriptions) != 1 || got.Subscriptions[0].Source != "member" {
		t.Fatalf("debt reduced a purchased allowance: %+v", got)
	}
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE marketplace_settings SET enabled=false WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	off := f.usageFunding(t, f.now)
	if off.ReferenceRemainingUSD != usageFundingZero || len(off.Subscriptions) != 1 ||
		off.Subscriptions[0].UnavailableReason != "marketplace_disabled" ||
		off.Subscriptions[0].RemainingUSD != got.Subscriptions[0].RemainingUSD || !off.Subscriptions[0].ChargeEnabled {
		t.Fatalf("disabled marketplace: %+v", off)
	}
	body, err := json.Marshal(off)
	if err != nil || bytes.Contains(body, []byte(seller.ID)) || bytes.Contains(body, []byte(plan.ID)) ||
		bytes.Contains(body, []byte(f.user.ID)) || bytes.Contains(body, []byte("seller")) {
		t.Fatalf("unexpected account metadata: %s, err=%v", body, err)
	}
}

func TestUsageFundingSnapshotSharedLimits(t *testing.T) {
	f := newBillingPlanFixture(t)
	start := f.now.AddDate(0, 0, 1)
	limited := f.usageGroup(t, "Pool constrained", new("9"), nil, 1, 2)
	f.usageGroup(t, "No personal cap", nil, nil, 0, 1)
	f.usageGroup(t, "No group spending", new("0"), nil, 1, 3)
	f.usageGroup(t, "Not started", nil, &start, 1, 4)
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE group_usage_periods SET used_usd=8.999999999999 WHERE id=$1`, limited.PeriodID); err != nil {
		t.Fatal(err)
	}
	got := f.usageFunding(t, f.now)
	if len(got.Groups) != 4 || got.ReferenceRemainingUSD != "11.000000000001" || got.PersonalRemainingUSD != usageFundingZero {
		t.Fatalf("group sum or precision: %+v", got)
	}
	a, b, c, d := got.Groups[0], got.Groups[1], got.Groups[2], got.Groups[3]
	if a.MemberLimitUSD != nil || a.MemberRemainingUSD != nil || a.MemberAvailableUSD != "10.000000000000" ||
		b.ID != limited.ID || b.MemberAvailableUSD != "1.000000000001" || c.MemberLimitUSD == nil ||
		c.MemberAvailableUSD != usageFundingZero || d.UsageGroupPeriod != nil || !d.PeriodStartsAt.Equal(start) {
		t.Fatalf("group order or member caps: %+v", got.Groups)
	}
	body, err := json.Marshal(got.Groups)
	if err != nil || bytes.Contains(body, []byte(f.actor.ID)) || bytes.Contains(body, []byte("8.999")) ||
		bytes.Contains(body, []byte("Pool constrained")) || bytes.Count(body, []byte("member_available_usd")) != 3 {
		t.Fatalf("group details disclosed: %s, err=%v", body, err)
	}
	active := f.usageFunding(t, start)
	if len(active.Groups) != 2 || active.ReferenceRemainingUSD != "20.000000000000" || active.Groups[1].ID != d.ID {
		t.Fatalf("expired or future group handling: %+v", active)
	}
}

func TestUsageFundingSnapshotReopenRefundAndDepletion(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "10")
	plan := f.plan(t, BillingTierDay, 1)
	order := f.purchase(t, plan, 0, 1)
	order.Quantity = 2
	bought, err := f.s.PurchaseBillingPlan(f.ctx, order)
	if err != nil {
		t.Fatal(err)
	}
	live, refunded := bought.Subscriptions[0], bought.Subscriptions[1]
	now := f.now.Add(time.Hour)
	quote := f.refundQuote(t, refunded.ID, now)
	if _, err := f.s.RefundBillingSubscription(f.ctx, f.refundParams(t, quote, now)); err != nil {
		t.Fatal(err)
	}
	write := func() BillingWriteParams { return billingIntegrationWrite(t, f.user.ID, "usage lifecycle", now) }
	if _, err := f.s.SetBillingCashPreferences(f.ctx, SetBillingCashPreferencesParams{BillingWriteParams: write(),
		UserID: f.user.ID, Priority: 9, ChargeEnabled: false}); err != nil {
		t.Fatal(err)
	}
	grant := PutSubscriptionParams{BillingWriteParams: write(), UserID: f.user.ID, Name: "Gift",
		PeriodCount: 1, ModelIDs: plan.ModelIDs, Tier: BillingTierWeek, AllowanceUSD: "8"}
	gift, err := f.s.PutSubscription(f.ctx, grant)
	if err != nil {
		t.Fatal(err)
	}
	grant.BillingWriteParams, grant.SubscriptionID, grant.AllowanceUSD = write(), gift.ID, "12"
	replacement, err := f.s.PutSubscription(f.ctx, grant)
	if err != nil {
		t.Fatal(err)
	}
	got := f.usageFunding(t, now)
	if got.Wallet.ChargeEnabled || got.Wallet.Priority != 9 || got.Wallet.AvailableUSD != usageFundingZero ||
		got.ReferenceRemainingUSD != "22.000000000000" || len(got.Subscriptions) != 2 || got.Subscriptions[0].ID != gift.ID {
		t.Fatalf("refund, replacement or disabled wallet: %+v", got)
	}
	// The unbound grant ends as soon as the last period is fully used.
	// A still-bound plan remains visible at zero pending renewal or expiry.
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_subscription_periods SET remaining_usd=0 WHERE id IN ($1,$2)`,
		replacement.PeriodID, live.PeriodID); err != nil {
		t.Fatal(err)
	}
	empty := f.usageFunding(t, now)
	if len(empty.Subscriptions) != 1 || empty.Subscriptions[0].ID != live.ID ||
		empty.Subscriptions[0].RemainingUSD != usageFundingZero || empty.ReferenceRemainingUSD != usageFundingZero {
		t.Fatalf("wrong final period visibility: %+v", empty)
	}
}
