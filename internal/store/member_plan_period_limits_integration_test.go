//go:build integration

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"
)

func memberPeriodTestPlan(t *testing.T, f *billingPlanFixture, price string, limit int) (User, SellerPlan) {
	t.Helper()
	if _, err := f.s.db.ExecContext(f.ctx, `UPDATE marketplace_settings SET enabled=true, commission_rate=0 WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	seller := globalUsageIntegrationUser(t, f.ctx, f.s, "member-period-seller", UserRoleMember)
	if _, err := f.s.db.ExecContext(f.ctx, `INSERT INTO upstream_accounts(id,provider,status,access_mode,owner_user_id)
		VALUES('8e61b5ac7203bcde','codex','available','shared',$1)`, seller.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := f.s.CreateSellerPlan(f.ctx, SellerPlanParams{
		UseOwnQuota:        new(false),
		BillingWriteParams: billingIntegrationWrite(t, seller.ID, "publish one-period plan", f.now),
		Name:               "Member plan", PriceUSD: price, Tier: BillingTierDay, AllowanceUSD: "5", Active: true,
		ModelIDs: []string{"billing-priced-model"}, MinPeriodCount: 1, PurchaseLimit: &limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	review := PlanReviewWriteParams{PlanID: plan.ID, Version: plan.Version, ActorUserID: seller.ID, At: f.now}
	plan, err = f.s.SubmitSellerPlan(f.ctx, review)
	if err != nil {
		t.Fatal(err)
	}
	review.Version, review.ActorUserID = plan.Version, f.actor.ID
	plan, err = f.s.ReviewSellerPlan(f.ctx, ReviewSellerPlanParams{PlanReviewWriteParams: review, Approve: true})
	if err != nil {
		t.Fatal(err)
	}
	return seller, plan
}

func assertMemberPeriodTestStock(t *testing.T, f *billingPlanFixture, seller User, plan SellerPlan, purchased int64) {
	t.Helper()
	current, err := f.s.SellerPlan(f.ctx, seller.ID, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertPlanPurchases(t, current.BillingPlan, plan.PurchaseLimit, purchased, int64(plan.PurchaseLimit)-purchased)
}

func assertMemberPeriodTestState(t *testing.T, f *billingPlanFixture, id string, canRenew bool, blockReason string, remaining int64) BillingSubscriptionState {
	t.Helper()
	sub, err := readBillingPlanTestState(f, id)
	if err != nil {
		t.Fatal(err)
	}
	plan := sub.Plan
	if sub.CanRenew != canRenew || sub.RenewalBlockReason != blockReason || plan == nil || !plan.MemberPlan ||
		plan.PurchasesRemaining == nil || *plan.PurchasesRemaining != remaining || plan.PurchasedCount != 0 || plan.PurchasesCountedSince != nil {
		t.Fatalf("buyer subscription view: %+v; plan: %+v", sub, plan)
	}
	return sub
}

func TestMemberPlanPeriodLimitsPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.s.now = func() time.Time { return f.now }
	f.fund(t, "6")
	seller, plan := memberPeriodTestPlan(t, f, "2", 4)
	p := plan.BillingPlan

	edit := SellerPlanParams{
		BillingWriteParams: billingIntegrationWrite(t, seller.ID, "change member minimum", f.now),
		PlanID:             p.ID, Version: p.Version, Name: p.Name, PriceUSD: p.PriceUSD, Tier: p.Tier, PeriodDays: p.PeriodDays,
		AllowanceUSD: p.AllowanceUSD, ModelIDs: p.ModelIDs, MinPeriodCount: 2, Active: p.Active,
	}
	if _, err := f.s.UpdateSellerPlan(f.ctx, edit); !errors.Is(err, ErrMemberPlanSinglePeriod) {
		t.Fatalf("seller set a multi-period minimum: %v", err)
	}
	edit.BillingWriteParams = billingIntegrationWrite(t, seller.ID, "create member minimum", f.now)
	if _, err := f.s.CreateSellerPlan(f.ctx, edit); !errors.Is(err, ErrMemberPlanSinglePeriod) {
		t.Fatalf("seller created a multi-period minimum: %v", err)
	}

	if _, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, p, 0, 2)); !errors.Is(err, ErrMemberPlanSinglePeriod) {
		t.Fatalf("multi-period member purchase: %v", err)
	}
	buy := f.purchase(t, p, 0, 1)
	buy.Quantity = 2
	bought, err := f.s.PurchaseBillingPlan(f.ctx, buy)
	if err != nil {
		t.Fatal(err)
	}
	if bought.Quantity != 2 || len(bought.Subscriptions) != 2 || bought.Subscriptions[0].ID == bought.Subscriptions[1].ID ||
		bought.Subscriptions[0].PeriodCount != 1 || bought.Subscriptions[1].PeriodCount != 1 || !equalAllocationDecimal(bought.TotalUSD, "4") {
		t.Fatalf("two independent one-period subscriptions: %+v", bought)
	}
	assertMemberPeriodTestStock(t, f, seller, plan, 2)
	if replay, err := f.s.PurchaseBillingPlan(f.ctx, buy); err != nil {
		t.Fatal(err)
	} else {
		assertBillingPlanReplay(t, bought, replay)
	}
	first := assertMemberPeriodTestState(t, f, bought.Subscription.ID, true, "", 2)
	if _, err := f.s.RenewBillingSubscription(f.ctx, f.renewal(t, p, first, 2)); !errors.Is(err, ErrMemberPlanSinglePeriod) {
		t.Fatalf("multi-period member renewal: %v", err)
	}

	// Race distinct operation IDs carrying the same version. Exactly one
	// extends the subscription and pays the seller.
	type renewalResult struct {
		index   int
		receipt BillingPlanTransaction
		err     error
	}
	start := make(chan struct{})
	results := make(chan renewalResult, 2)
	requests := []RenewBillingSubscriptionParams{f.renewal(t, p, first, 1), f.renewal(t, p, first, 1)}
	for i, request := range requests {
		go func() {
			<-start
			receipt, err := f.s.RenewBillingSubscription(f.ctx, request)
			results <- renewalResult{index: i, receipt: receipt, err: err}
		}()
	}
	close(start)
	var winning renewalResult
	successes := 0
	for range requests {
		result := <-results
		if result.err == nil {
			successes++
			winning = result
		} else if !errors.Is(result.err, ErrBillingPlanChanged) {
			t.Fatalf("concurrent renewal: %v", result.err)
		}
	}
	renewed := winning.receipt.Subscription
	if successes != 1 || renewed.PeriodCount != 2 || renewed.CurrentPeriodNumber != 1 ||
		renewed.CanRenew || renewed.RenewalBlockReason != "next_period_already_paid" ||
		renewed.ExpiresAt == nil || !renewed.ExpiresAt.Equal(first.ExpiresAt.Add(24*time.Hour)) ||
		len(renewed.Entitlements) != 2 || !renewed.Entitlements[1].StartsAt.Equal(*first.PeriodEndsAt) {
		t.Fatalf("renewal must fill exactly the next period: successes %d, state %+v", successes, renewed)
	}
	if replay, err := f.s.RenewBillingSubscription(f.ctx, requests[winning.index]); err != nil {
		t.Fatal(err)
	} else {
		assertBillingPlanReplay(t, winning.receipt, replay)
	}
	current := assertMemberPeriodTestState(t, f, first.ID, false, "next_period_already_paid", 1)
	if _, err := f.s.RenewBillingSubscription(f.ctx, f.renewal(t, p, current, 1)); !errors.Is(err, ErrNextPeriodAlreadyPaid) {
		t.Fatalf("fresh renewal of a prepaid period: %v", err)
	}

	// The other subscription is due for renewal but the buyer spent their
	// last funds. A failed debit must restore the available slot.
	second := assertMemberPeriodTestState(t, f, bought.Subscriptions[1].ID, true, "", 1)
	failed := f.renewal(t, p, second, 1)
	var insufficient *InsufficientFundsError
	if _, err := f.s.RenewBillingSubscription(f.ctx, failed); !errors.As(err, &insufficient) {
		t.Fatalf("renewal with no buyer cash: %v", err)
	}
	assertMemberPeriodTestStock(t, f, seller, plan, 3)
	after := assertMemberPeriodTestState(t, f, second.ID, true, "", 1)
	sales, err := f.s.SellerSales(f.ctx, seller.ID, 10, 0)
	if after.PeriodCount != second.PeriodCount || after.ConfigVersion != second.ConfigVersion || !after.ExpiresAt.Equal(*second.ExpiresAt) ||
		err != nil || sales.Total != 2 || !equalAllocationDecimal(officialDiscountTestBalance(t, f, seller.ID), "6") {
		t.Fatalf("failed attempt changed subscription or sale: %+v, sales %+v, err %v", after, sales, err)
	}

	// At the boundary the paid next period becomes current and a single
	// new future period can be reserved.
	f.now = *first.PeriodEndsAt
	f.fund(t, "4")
	current = assertMemberPeriodTestState(t, f, first.ID, true, "", 1)
	if current.CurrentPeriodNumber != 2 {
		t.Fatalf("paid period did not become current: %+v", current)
	}
	again, err := f.s.RenewBillingSubscription(f.ctx, f.renewal(t, p, current, 1))
	if err != nil || again.Subscription.PeriodCount != 3 {
		t.Fatalf("renewal after rollover: %+v, %v", again, err)
	}
	assertMemberPeriodTestStock(t, f, seller, plan, 4)
	f.now = *current.PeriodEndsAt
	current = assertMemberPeriodTestState(t, f, first.ID, false, "plan_sold_out", 0)
	if _, err := f.s.RenewBillingSubscription(f.ctx, f.renewal(t, p, current, 1)); !errors.Is(err, ErrPlanSoldOut) {
		t.Fatalf("renewal of sold-out member plan: %v", err)
	}
	if _, err := f.s.ResetPlanPurchases(f.ctx, ResetPlanPurchasesParams{
		BillingWriteParams: billingIntegrationWrite(t, seller.ID, "reset member stock", f.now),
		PlanID:             p.ID, SellerUserID: seller.ID,
	}); err != nil {
		t.Fatal(err)
	}
	assertMemberPeriodTestState(t, f, first.ID, true, "", 4)
}

func TestMemberPlanPurchaseAndRenewalCompeteForStockPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	f.fund(t, "10")
	seller, plan := memberPeriodTestPlan(t, f, "2", 2)
	p := plan.BillingPlan
	existing, err := f.s.PurchaseBillingPlan(f.ctx, f.purchase(t, p, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	other := globalUsageIntegrationUser(t, f.ctx, f.s, "other-member-buyer", UserRoleMember)
	if _, err := f.s.AdjustUserBalance(f.ctx, AdjustUserBalanceParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "fund second buyer", f.now),
		UserID:             other.ID, USDAmount: "10",
	}); err != nil {
		t.Fatal(err)
	}

	purchase := PurchaseBillingPlanParams{BillingWriteParams: billingIntegrationWrite(t, other.ID, "compete for stock", f.now),
		UserID: other.ID, PlanID: p.ID, PlanVersion: p.Version, PeriodCount: 1}
	renew := f.renewal(t, p, existing.Subscription, 1)
	start := make(chan struct{})
	buyErr, renewErr := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := f.s.PurchaseBillingPlan(f.ctx, purchase)
		buyErr <- err
	}()
	go func() {
		<-start
		_, err := f.s.RenewBillingSubscription(f.ctx, renew)
		renewErr <- err
	}()
	close(start)
	buy, renewal := <-buyErr, <-renewErr
	switch {
	case buy == nil && errors.Is(renewal, ErrPlanSoldOut):
		sub := assertMemberPeriodTestState(t, f, existing.Subscription.ID, false, "plan_sold_out", 0)
		if sub.PeriodCount != 1 || !equalAllocationDecimal(officialDiscountTestBalance(t, f, f.user.ID), "8") ||
			!equalAllocationDecimal(officialDiscountTestBalance(t, f, other.ID), "8") {
			t.Fatal("failed renewal altered rights or buyer funds")
		}
	case renewal == nil && errors.Is(buy, ErrPlanSoldOut):
		state, err := f.s.GetBillingState(f.ctx, other.ID, 1, 0)
		if err != nil || len(state.Subscriptions) != 0 || !equalAllocationDecimal(state.BalanceUSD, "10") {
			t.Fatalf("failed purchase altered rights or buyer funds: %+v, %v", state, err)
		}
		assertMemberPeriodTestState(t, f, existing.Subscription.ID, false, "next_period_already_paid", 0)
	default:
		t.Fatalf("exactly one transaction should win the last slot: buy %v, renew %v", buy, renewal)
	}
	assertMemberPeriodTestStock(t, f, seller, plan, 2)
	sales, err := f.s.SellerSales(f.ctx, seller.ID, 10, 0)
	if err != nil || sales.Total != 2 || !equalAllocationDecimal(officialDiscountTestBalance(t, f, seller.ID), "4") {
		t.Fatalf("race made unexpected sales: %+v, %v", sales, err)
	}
}

func TestMemberPlanPeriodPolicyMigrationPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := newInformationIntegrationStore(t, ctx)
	migrations, err := EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	var upgrade, trust Migration
	for _, migration := range migrations {
		if migration.Name == "0066_member_plan_period_limits.sql" {
			upgrade = migration
			continue
		}
		if migration.Name == "0067_marketplace_seller_trust.sql" {
			trust = migration
			continue
		}
		if _, err := s.db.ExecContext(ctx, migration.SQL); err != nil {
			t.Fatalf("apply %s: %v", migration.Name, err)
		}
	}
	if upgrade.SQL == "" {
		t.Fatal("one-period policy migration missing")
	}
	if trust.SQL == "" {
		t.Fatal("marketplace seller trust migration missing")
	}
	// Seller plan readers now select the trust field, so include its independent
	// schema migration while this test isolates the period-limit upgrade.
	if _, err := s.db.ExecContext(ctx, trust.SQL); err != nil {
		t.Fatalf("apply %s: %v", trust.Name, err)
	}

	billingIntegrationModelScopes(t, ctx, s, "billing-priced-model")
	buyer, device, key := billingIntegrationPrincipal(t, ctx, s, "member-period-upgrade-buyer")
	actor := globalUsageIntegrationUser(t, ctx, s, "member-period-upgrade-actor", UserRoleMember)
	f := &billingPlanFixture{s: s, ctx: ctx, actor: actor, user: buyer, device: device, key: key, now: time.Now().UTC().Truncate(time.Microsecond)}
	s.now = func() time.Time { return f.now }
	f.fund(t, "20")
	official := f.plan(t, BillingTierWeek, 2)
	seller, plan := memberPeriodTestPlan(t, f, "4", 5)

	order := f.purchase(t, plan.BillingPlan, 0, 1)
	bought, err := s.PurchaseBillingPlan(ctx, order)
	if err != nil {
		t.Fatal(err)
	}
	// Seed a legacy purchase of two one-day periods for the same total. The
	// current writer cannot create this fixture through the purchase API.
	order.PeriodCount = 2
	expiry := f.now.Add(48 * time.Hour)
	sub := bought.Subscription
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE billing_subscriptions SET period_count=2, expires_at=$2 WHERE id=$1`, sub.ID, expiry)
	exec(`UPDATE billing_subscription_periods SET period_count=2 WHERE id=$1`, sub.PeriodID)
	exec(`UPDATE billing_subscription_entitlements SET period_count=2, ends_at=$2, purchase_period_count=2,
		paid_unit_usd=2, seller_net_unit_usd=2, plan_snapshot=jsonb_set(plan_snapshot, '{price_usd}', '"2.000000000000"') WHERE id=$1`,
		sub.Entitlements[0].ID, expiry)
	exec(`UPDATE marketplace_sales SET period_count=2 WHERE operation_id=$1`, order.OperationID)
	fingerprint := billingOperationFingerprint("plan_purchase", order.ActorUserID, order.UserID, order.Reason,
		order.PlanID, "", strconv.FormatInt(order.PlanVersion, 10), "0", "2")
	exec(`UPDATE billing_operations SET request_fingerprint=$2 WHERE operation_id=$1`, order.OperationID, fingerprint)
	var snapshot billingTransactionSnapshot
	if err := json.Unmarshal(bought.Ledger.TransactionSnapshot, &snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot.PeriodCount = 2
	snapshot.Plan.PriceUSD = "2.000000000000"
	snapshot.Subscription.Plan.PriceUSD = snapshot.Plan.PriceUSD
	snapshot.Subscription.PeriodCount, snapshot.Subscription.ExpiresAt = 2, &expiry
	segment := &snapshot.Subscription.Entitlements[0]
	segment.PeriodCount, segment.EndsAt, segment.Plan.PriceUSD = 2, &expiry, snapshot.Plan.PriceUSD
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	// Change only this fixture's immutable receipt inside an isolated schema.
	if err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE billing_ledger_entries DISABLE TRIGGER billing_ledger_entries_immutable`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE billing_ledger_entries SET transaction_snapshot=$2::jsonb WHERE operation_id=$1`, order.OperationID, encoded); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `ALTER TABLE billing_ledger_entries ENABLE TRIGGER billing_ledger_entries_immutable`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	historical, err := s.PurchaseBillingPlan(ctx, order)
	if err != nil || historical.PeriodCount != 2 {
		t.Fatalf("historical operation before migration: %+v, %v", historical, err)
	}

	// Also seed one renewal under the old policy, which did not increment the
	// counter. It starts immediately after the two-period purchase.
	exec(`UPDATE billing_plans SET price_usd=2 WHERE id=$1`, plan.ID)
	f.now = *sub.PeriodEndsAt
	current, err := readBillingPlanTestState(f, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacyRenewal := f.renewal(t, plan.BillingPlan, current, 1)
	previous, err := s.RenewBillingSubscription(ctx, legacyRenewal)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE billing_plan_purchase_limits SET purchased_count=1 WHERE plan_id=$1`, plan.ID)
	exec(`UPDATE billing_plans SET min_period_count=2 WHERE id=$1`, plan.ID)

	if _, err := s.db.ExecContext(ctx, upgrade.SQL); err != nil {
		t.Fatal(err)
	}
	var minPeriods int
	if err := s.db.QueryRowContext(ctx, `SELECT min_period_count FROM billing_plans WHERE id=$1`, official.ID).Scan(&minPeriods); err != nil || minPeriods != 2 {
		t.Fatalf("migration changed official minimum to %d: %v", minPeriods, err)
	}
	updated, err := s.SellerPlan(ctx, seller.ID, plan.ID)
	if err != nil || updated.MinPeriodCount != 1 || updated.Version != plan.Version+1 ||
		updated.Active != plan.Active || updated.ReviewStatus != plan.ReviewStatus {
		t.Fatalf("migration changed member listing/review or failed to update minimum: %+v, %v", updated, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_plans SET min_period_count=2 WHERE id=$1`, plan.ID); !errors.Is(mapDBError("legacy member minimum", err), ErrInvalid) {
		t.Fatalf("database accepted member minimum above one: %v", err)
	}
	assertMemberPeriodTestStock(t, f, seller, plan, 1)
	if replay, err := s.PurchaseBillingPlan(ctx, order); err != nil {
		t.Fatal(err)
	} else {
		assertBillingPlanReplay(t, historical, replay)
	}
	if replay, err := s.RenewBillingSubscription(ctx, legacyRenewal); err != nil {
		t.Fatal(err)
	} else {
		assertBillingPlanReplay(t, previous, replay)
	}
	current = assertMemberPeriodTestState(t, f, sub.ID, false, "next_period_already_paid", 4)
	if current.PeriodCount != 3 || !current.ExpiresAt.Equal(*previous.Subscription.ExpiresAt) ||
		len(current.Entitlements) != 2 || current.Entitlements[0].PeriodCount != 2 {
		t.Fatalf("migration altered paid periods: %+v", current)
	}
	if _, err := s.RenewBillingSubscription(ctx, f.renewal(t, updated.BillingPlan, current, 1)); !errors.Is(err, ErrNextPeriodAlreadyPaid) {
		t.Fatalf("renewal before last prepaid period: %v", err)
	}
	f.now = expiry
	current = assertMemberPeriodTestState(t, f, sub.ID, true, "", 4)
	result, err := s.RenewBillingSubscription(ctx, f.renewal(t, updated.BillingPlan, current, 1))
	if err != nil || result.Subscription.PeriodCount != 4 || result.Subscription.CurrentPeriodNumber != 3 {
		t.Fatalf("renewal during last historical prepaid period: %+v, %v", result, err)
	}
	assertMemberPeriodTestStock(t, f, seller, plan, 2)
}
