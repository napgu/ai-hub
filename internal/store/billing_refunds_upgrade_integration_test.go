//go:build integration

package store

import (
	"context"
	"testing"
	"time"
)

func TestBillingRefundMigrationBackfillsHistoricalSalesPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := newInformationIntegrationStore(t, ctx)
	migrations, err := EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	var upgrade, trust, displayOrder Migration
	for _, migration := range migrations {
		if migration.Name == "0064_negative_balance_and_refunds.sql" {
			upgrade = migration
			break
		}
		if _, err := s.db.ExecContext(ctx, migration.SQL); err != nil {
			t.Fatalf("apply %s: %v", migration.Name, err)
		}
	}
	for _, migration := range migrations {
		if migration.Name == "0067_marketplace_seller_trust.sql" {
			trust = migration
		}
		if migration.Name == "0075_billing_plan_display_order.sql" {
			displayOrder = migration
		}
	}
	if upgrade.SQL == "" {
		t.Fatal("refund migration missing")
	}
	if trust.SQL == "" {
		t.Fatal("marketplace seller trust migration missing")
	}
	if displayOrder.SQL == "" {
		t.Fatal("billing plan display order migration missing")
	}
	// Current seller-plan readers include the trust flag. Apply its independent
	// schema change before creating the historical seller-sale fixture, then
	// apply 0064 below to verify its backfill against that fixture.
	if _, err := s.db.ExecContext(ctx, trust.SQL); err != nil {
		t.Fatalf("apply %s: %v", trust.Name, err)
	}
	// Current plan writers require display_order and cover_level. Apply the
	// independent schema migrations while keeping the refund migration pending.
	if _, err := s.db.ExecContext(ctx, displayOrder.SQL); err != nil {
		t.Fatalf("apply %s: %v", displayOrder.Name, err)
	}
	billingIntegrationHelperMigration(t, ctx, s, "0079_subscription_covers.sql")
	billingIntegrationHelperMigration(t, ctx, s, "0080_supplier_combinations.sql")
	// Current plan writers no longer assign a channel. Keep the historical
	// refund migration pending while preparing its sales with today's schema.
	billingIntegrationHelperMigration(t, ctx, s, "0084_api_key_channels.sql")

	billingIntegrationModelScopes(t, ctx, s, "billing-priced-model")
	now := time.Now().UTC().Truncate(time.Microsecond)
	s.now = func() time.Time { return now }
	buyer, key := legacyBillingPrincipal(t, ctx, s, "refund-upgrade-buyer")
	actor := legacyIntegrationUser(t, ctx, s, "refund-upgrade-actor", UserRoleMember)
	f := &billingPlanFixture{s: s, ctx: ctx, user: buyer, key: key, actor: actor, now: now}
	f.fund(t, "30")
	plan := f.plan(t, BillingTierDay, 1)

	setTestOfficialDiscount(t, f, true, "0.5")
	order := f.purchase(t, plan, 0, 2)
	order.DiscountRatio, order.Quantity = "0.5", 2
	purchase, err := s.PurchaseBillingPlan(ctx, order)
	if err != nil {
		t.Fatal(err)
	}
	edit := f.edit(t, plan)
	edit.PriceUSD = "4"
	plan, err = s.UpdateBillingPlan(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	// The purchase and renewal share a timestamp and count. A renewal's
	// response also includes the original entitlement.
	setTestOfficialDiscount(t, f, true, "0.75")
	renew := f.renewal(t, plan, purchase.Subscriptions[1], 2)
	renew.DiscountRatio = "0.75"
	if _, err := s.RenewBillingSubscription(ctx, renew); err != nil {
		t.Fatal(err)
	}

	if _, err := s.db.ExecContext(ctx, `UPDATE marketplace_settings SET enabled=true,commission_rate=0.2 WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	seller := legacyIntegrationUser(t, ctx, s, "refund-upgrade-seller", UserRoleMember)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,access_mode,owner_user_id)
		VALUES('8e61b5ac7203bcde','codex','available','shared',$1)`, seller.ID); err != nil {
		t.Fatal(err)
	}
	sellerPlan, err := s.CreateSellerPlan(ctx, SellerPlanParams{
		UseOwnQuota:        new(false),
		BillingWriteParams: billingIntegrationWrite(t, seller.ID, "historical seller plan", now),
		Name:               "Historical member plan", Tier: BillingTierDay, PriceUSD: "0.000000000004", AllowanceUSD: "10", Active: true,
		ModelIDs: []string{"billing-priced-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sellerPlan, err = s.SubmitSellerPlan(ctx, PlanReviewWriteParams{PlanID: sellerPlan.ID, Version: sellerPlan.Version, ActorUserID: seller.ID, At: now})
	if err != nil {
		t.Fatal(err)
	}
	sellerPlan, err = s.ReviewSellerPlan(ctx, ReviewSellerPlanParams{Approve: true, PlanReviewWriteParams: PlanReviewWriteParams{
		PlanID: sellerPlan.ID, Version: sellerPlan.Version, ActorUserID: actor.ID, At: now,
	}})
	if err != nil {
		t.Fatal(err)
	}
	sellerOrder := f.purchase(t, sellerPlan.BillingPlan, 0, 1)
	sellerOrder.Quantity = 3
	sellerPurchase, err := s.PurchaseBillingPlan(ctx, sellerOrder)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.db.ExecContext(ctx, upgrade.SQL); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		subscriptionID  string
		expectedTotal   string
		expectedAmounts []string
	}{
		{purchase.Subscriptions[0].ID, "2.000000000000", []string{"1.000000000000", "1.000000000000"}},
		{purchase.Subscriptions[1].ID, "8.000000000000", []string{"1.000000000000", "1.000000000000", "6.000000000000"}},
	} {
		quote := f.refundQuote(t, test.subscriptionID, now)
		if quote.AmountUSD != test.expectedTotal || len(quote.Periods) != len(test.expectedAmounts) {
			t.Fatalf("historical refund quote = %+v", quote)
		}
		for i, period := range quote.Periods {
			if period.AmountUSD != test.expectedAmounts[i] {
				t.Fatalf("historic segment %d amount = %s, want %s", i, period.AmountUSD, test.expectedAmounts[i])
			}
		}
	}

	for i, sub := range sellerPurchase.Subscriptions {
		quote := f.refundQuote(t, sub.ID, now)
		if quote.AmountUSD != "0.000000000004" {
			t.Fatalf("seller copy %d buyer quote = %+v", i, quote)
		}
		if _, err := s.RefundBillingSubscription(ctx, f.refundParams(t, quote, now)); err != nil {
			t.Fatalf("refund historical seller copy %d: %v", i, err)
		}
		var clawback string
		if err := s.db.QueryRowContext(ctx, `SELECT seller_clawback_usd::text FROM billing_subscription_refunds WHERE subscription_id=$1`, sub.ID).Scan(&clawback); err != nil {
			t.Fatal(err)
		}
		if want := []string{"0.000000000004", "0.000000000003", "0.000000000003"}[i]; clawback != want {
			t.Fatalf("seller copy %d clawback = %s, want %s", i, clawback, want)
		}
	}
	if balance := officialDiscountTestBalance(t, f, seller.ID); balance != "0.000000000000" {
		t.Fatalf("seller original proceeds not fully recovered: %s", balance)
	}
	// The seller and purchased subscriptions above predate quota fallback.
	// Upgrading must not opt their seller into funding future buyer requests.
	t.Run("existing seller plan stays opted out", func(t *testing.T) {
		for _, migration := range migrations {
			if migration.Name == "0065_seller_quota_fallback.sql" {
				if _, err := s.db.ExecContext(ctx, migration.SQL); err != nil {
					t.Fatal(err)
				}
				restored, err := s.SellerPlan(ctx, seller.ID, sellerPlan.ID)
				if err != nil || restored.UseOwnQuota || restored.Version != sellerPlan.Version {
					t.Fatalf("historical plan after upgrade: %+v %v", restored, err)
				}
				return
			}
		}
		t.Fatal("seller quota migration missing")
	})
}
