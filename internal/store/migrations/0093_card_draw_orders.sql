-- A draw spends existing wallet credit. It is neither a recharge nor a plan
-- purchase and never changes the CNY paid for a prepaid prize.
ALTER TABLE billing_operations DROP CONSTRAINT billing_operations_type_valid,
    ADD CONSTRAINT billing_operations_type_valid CHECK (operation_type IN (
        'recharge_rate','recharge','adjustment','subscription_set','subscription_disable',
        'model_multiplier','plan_create','plan_update','plan_delete','plan_purchase',
        'plan_renewal','model_price','subscription_preferences','cash_preferences',
        'cash_models','channel_write','official_discount','plan_refund','alpha_search_price','images_price','card_draw'));

ALTER TABLE billing_ledger_entries DROP CONSTRAINT billing_ledger_entry_type_valid,
    ADD CONSTRAINT billing_ledger_entry_type_valid CHECK (entry_type IN (
        'recharge_rate','recharge','adjustment','subscription_set','subscription_disable',
        'subscription_renewal','usage_charge','model_multiplier','plan_create','plan_update',
        'plan_delete','plan_purchase','plan_renewal','model_price','subscription_preferences',
        'cash_preferences','cash_models','plan_sale_income','channel_write','official_discount',
        'plan_refund','plan_sale_refund','alpha_search_price','images_price','card_draw'));

ALTER TABLE user_cards DROP CONSTRAINT user_cards_source_check,
    ADD CONSTRAINT user_cards_source_check CHECK (source IN ('code','direct','draw'));

-- Historical order identities and original card references survive finance
-- cleanup, card use and prepaid card replacement. They are never rerolled.
CREATE TABLE card_draw_orders (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    operation_id uuid NOT NULL UNIQUE,
    user_id uuid NOT NULL REFERENCES users(id),
    version_id uuid NOT NULL REFERENCES card_draw_versions(id),
    pool_name text NOT NULL,
    draw_count integer NOT NULL CHECK (draw_count IN (1,10)),
    total numeric(30,12) NOT NULL CHECK (total > 0 AND total <> 'NaN'::numeric),
    balance_after numeric(30,12) NOT NULL CHECK (balance_after >= 0 AND balance_after <> 'NaN'::numeric),
    created_at timestamptz NOT NULL,
    guaranteed boolean NOT NULL,
    highlight integer NOT NULL CHECK (highlight BETWEEN 1 AND draw_count),
    CHECK (NOT guaranteed OR (draw_count=10 AND highlight=10)),
    UNIQUE(id,user_id)
);
CREATE INDEX card_draw_orders_user_time_idx ON card_draw_orders(user_id,created_at DESC,id DESC);
CREATE INDEX card_draw_orders_time_idx ON card_draw_orders(created_at DESC,id DESC);
CREATE INDEX card_draw_orders_version_idx ON card_draw_orders(version_id);

CREATE TABLE card_draw_items (
    order_id uuid NOT NULL,
    user_id uuid NOT NULL,
    position integer NOT NULL CHECK (position BETWEEN 1 AND 10),
    tier integer NOT NULL CHECK (tier >= 0),
    tier_name text NOT NULL,
    prize integer NOT NULL CHECK (prize >= 0),
    item_id uuid NOT NULL UNIQUE,
    card_id uuid NOT NULL UNIQUE,
    PRIMARY KEY(order_id,position),
    FOREIGN KEY(order_id,user_id) REFERENCES card_draw_orders(id,user_id),
    FOREIGN KEY(card_id,item_id,user_id) REFERENCES user_cards(id,item_id,user_id)
);
