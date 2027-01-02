//go:build integration

package store

import "testing"

func TestUsageBalanceComposition(t *testing.T) {
	f := newBillingPlanFixture(t)
	check := func(want string) {
		t.Helper()
		for _, includeMonth := range []bool{false, true} {
			b, err := f.s.UsageBalance(f.ctx, f.user.ID, f.key.ID, includeMonth)
			if err != nil || b.ReferenceRemainingUSD != want || (b.Month.ChargedUSD != "") != includeMonth || includeMonth && b.Month.ChargedUSD != "0.000000000000" {
				t.Fatalf("balance expected %s, include month %t, got %+v %v", want, includeMonth, b, err)
			}
		}
	}
	check("0.000000000000")
	f.fund(t, "4")
	check("4.000000000000")
	order := f.purchase(t, f.plan(t, BillingTierWeek, 1), 0, 1)
	order.Quantity = 2
	if _, err := f.s.PurchaseBillingPlan(f.ctx, order); err != nil {
		t.Fatal(err)
	}
	check("20.000000000000")
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_accounts SET balance_usd=-5 WHERE user_id=$1`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	check("20.000000000000")
	f.usageGroup(t, "Pool", new("3"), nil, 3, 1)
	check("23.000000000000")
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE billing_subscriptions SET charge_enabled=false WHERE user_id=$1`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	check("3.000000000000")
}
