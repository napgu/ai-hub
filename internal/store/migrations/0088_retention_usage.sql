-- Historical reports outlive the individual usage charges. Keep only reporting
-- dimensions and additive totals. No request, credential, or ledger references
-- survive. Removing an expired subscription must not erase a plan's totals.
CREATE TABLE retention_account_usage_daily (
    usage_at TIMESTAMPTZ NOT NULL,
    usage_until TIMESTAMPTZ NOT NULL CHECK (usage_until > usage_at),
    user_id UUID,
    upstream_account_id TEXT,
    group_period_id UUID,
    model TEXT NOT NULL,
    pricing_rule_version INTEGER NOT NULL,
    pricing_service_tier TEXT,
    context_class TEXT,
    pricing_fallback_reason TEXT,
    request_count BIGINT NOT NULL,
    ledger_tokens BIGINT NOT NULL,
    cache_write_tokens BIGINT NOT NULL,
    cache_write_5m_tokens BIGINT NOT NULL,
    cache_write_1h_tokens BIGINT NOT NULL,
    original_cost_usd NUMERIC NOT NULL,
    actual_cost_usd NUMERIC NOT NULL,
    charged_usd NUMERIC NOT NULL,
    group_charged_usd NUMERIC NOT NULL,
    uncovered_usd NUMERIC NOT NULL,
    self_use_usd NUMERIC NOT NULL,
    CONSTRAINT retention_account_usage_key UNIQUE NULLS NOT DISTINCT
        (usage_at, usage_until, user_id, upstream_account_id, group_period_id, model,
         pricing_rule_version, pricing_service_tier, context_class, pricing_fallback_reason)
);
CREATE INDEX retention_account_user_idx ON retention_account_usage_daily(user_id);
CREATE INDEX retention_account_period_idx ON retention_account_usage_daily(group_period_id)
    WHERE group_period_id IS NOT NULL;

-- A UTC day can cross multiple groups' quota windows. Split the day at their
-- boundaries so the costs of all accounts (including non-members) remain exact.
CREATE INDEX group_usage_starts_idx ON group_usage_periods(starts_at);
CREATE INDEX group_usage_ends_idx ON group_usage_periods(ends_at);

CREATE TABLE retention_seller_usage_daily (
    usage_at TIMESTAMPTZ NOT NULL,
    seller_user_id UUID NOT NULL,
    user_id UUID NOT NULL,
    plan_id UUID NOT NULL,
    subscription_id UUID,
    model TEXT NOT NULL,
    upstream_account_id TEXT,
    request_count BIGINT NOT NULL,
    input_tokens BIGINT NOT NULL,
    output_tokens BIGINT NOT NULL,
    charged_usd NUMERIC NOT NULL,
    CONSTRAINT retention_seller_usage_key UNIQUE NULLS NOT DISTINCT
        (usage_at, seller_user_id, user_id, plan_id, subscription_id, model, upstream_account_id)
);
COMMENT ON COLUMN retention_seller_usage_daily.subscription_id IS
    'NULL denotes the plan total, counting each request once even when paid by several subscriptions.';
CREATE INDEX retention_seller_user_idx ON retention_seller_usage_daily(user_id);
CREATE INDEX retention_seller_plan_idx ON retention_seller_usage_daily(seller_user_id, plan_id);
CREATE INDEX retention_seller_subscription_idx ON retention_seller_usage_daily(subscription_id)
    WHERE subscription_id IS NOT NULL;
