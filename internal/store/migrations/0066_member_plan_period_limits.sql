-- New member sales cover one period per subscription. Keep listing and review
-- state, paid entitlements, transaction snapshots and purchase counters.
UPDATE billing_plans
SET min_period_count = 1, version = version + 1, updated_at = now()
WHERE seller_user_id IS NOT NULL AND min_period_count <> 1;

ALTER TABLE billing_plans ADD CONSTRAINT billing_plans_member_single_period
    CHECK (seller_user_id IS NULL OR min_period_count = 1);

COMMENT ON COLUMN billing_plan_purchase_limits.purchased_count IS
    'Subscriptions bought since counted_since, plus member plan renewals recorded under migration 0066. The merchant may reset it to 0.';
