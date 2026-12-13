//go:build integration

package store

import (
	"testing"
	"time"
)

func settleUnboundSubscriptionPeriod(t *testing.T, f *billingPlanFixture, requestID string, at time.Time, amountUSD string) BillingReservation {
	t.Helper()
	inputTokens := int64(2_000_000)
	if amountUSD == "10" {
		inputTokens = 10_000_000
	}
	if _, err := f.s.ReserveBilling(f.ctx, BillingReservationParams{
		RequestID: requestID, UserID: f.user.ID, APIKeyID: f.key.ID, Model: "billing-priced-model",
		InputUSDPerMillion: "1", CachedInputUSDPerMillion: "0", OutputUSDPerMillion: "0", Now: at,
	}); err != nil {
		t.Fatalf("ReserveBilling(%s): %v", requestID, err)
	}
	billingIntegrationComplete(t, f.ctx, f.s, f.user, f.device, f.key, requestID, at, inputTokens, "billing-priced-model")
	settled, err := f.s.SettleBilling(f.ctx, requestID, at.Add(2*time.Second))
	if err != nil {
		t.Fatalf("SettleBilling(%s): %v", requestID, err)
	}
	return settled
}

func TestUnboundSubscriptionEndsWhenFinalPeriodIsExhaustedPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	created, err := f.s.PutSubscription(f.ctx, PutSubscriptionParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "finite unbound subscription", f.now),
		UserID:             f.user.ID, Name: "Unbound finite", Tier: BillingTierDay,
		PeriodDays: 1, ModelIDs: []string{"billing-priced-model"}, AllowanceUSD: "2", PeriodCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	settled := settleUnboundSubscriptionPeriod(t, f, billingIntegrationRequestID("unbound-final", "charge", 1), f.now, "2")
	if settled.ChargedUSD == nil || *settled.ChargedUSD != "2.000000000000" {
		t.Fatalf("final-period settlement=%+v", settled)
	}
	state, err := f.s.GetBillingState(f.ctx, f.user.ID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Subscriptions) != 0 {
		t.Fatalf("exhausted subscription remains active: %+v", state.Subscriptions)
	}
	var enabled bool
	var disabledAt, expiresAt, closedAt time.Time
	var closeReason string
	var remaining string
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT s.enabled,s.disabled_at,s.expires_at,p.closed_at,p.close_reason,p.remaining_usd::text
		FROM billing_subscriptions s JOIN billing_subscription_periods p ON p.id=s.current_period_id WHERE s.id=$1`, created.ID).
		Scan(&enabled, &disabledAt, &expiresAt, &closedAt, &closeReason, &remaining); err != nil {
		t.Fatal(err)
	}
	if enabled || !disabledAt.Equal(f.now.Add(2*time.Second)) || created.ExpiresAt == nil || !expiresAt.Equal(*created.ExpiresAt) ||
		closedAt.IsZero() || closeReason != "exhausted" || remaining != "0.000000000000" {
		t.Fatalf("exhausted subscription state enabled=%v disabled=%s expires=%s closed=%s reason=%s remaining=%s",
			enabled, disabledAt, expiresAt, closedAt, closeReason, remaining)
	}
}

func TestUnboundSubscriptionKeepsPrepaidPeriodsAndBoundSubscriptionsWhenExhaustedPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	base := f.now
	secondPeriod := base.Add(24 * time.Hour)
	unbound, err := f.s.PutSubscription(f.ctx, PutSubscriptionParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "two unbound periods", base),
		UserID:             f.user.ID, Name: "Two-period unbound", Tier: BillingTierDay,
		PeriodDays: 1, ModelIDs: []string{"billing-priced-model"}, AllowanceUSD: "2", PeriodCount: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	settleUnboundSubscriptionPeriod(t, f, billingIntegrationRequestID("unbound-first", "charge", 1), base, "2")
	var enabled bool
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT enabled FROM billing_subscriptions WHERE id=$1`, unbound.ID).Scan(&enabled); err != nil || !enabled {
		t.Fatalf("subscription ended before its prepaid final period: enabled=%v err=%v", enabled, err)
	}
	currentNow := secondPeriod.Add(time.Second)
	f.now = currentNow
	f.s.now = func() time.Time { return currentNow }
	state, err := f.s.GetBillingState(f.ctx, f.user.ID, 10, 0)
	if err != nil || len(state.Subscriptions) != 1 || state.Subscriptions[0].ID != unbound.ID || state.Subscriptions[0].CurrentPeriodNumber != 2 {
		t.Fatalf("second prepaid period state=%+v err=%v", state.Subscriptions, err)
	}
	settleUnboundSubscriptionPeriod(t, f, billingIntegrationRequestID("unbound-second", "charge", 1), currentNow, "2")
	state, err = f.s.GetBillingState(f.ctx, f.user.ID, 10, 0)
	if err != nil || len(state.Subscriptions) != 0 {
		t.Fatalf("subscription after final prepaid period=%+v err=%v", state.Subscriptions, err)
	}

	f.fund(t, "10")
	plan := f.plan(t, BillingTierWeek, 1)
	purchase, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, plan, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	settleUnboundSubscriptionPeriod(t, f, billingIntegrationRequestID("bound-final", "charge", 1), currentNow, "10")
	state, err = f.s.GetBillingState(f.ctx, f.user.ID, 10, 0)
	if err != nil || len(state.Subscriptions) != 1 || state.Subscriptions[0].ID != purchase.Subscription.ID || !state.Subscriptions[0].Enabled {
		t.Fatalf("bound exhausted subscription was ended: %+v err=%v", state.Subscriptions, err)
	}
}
