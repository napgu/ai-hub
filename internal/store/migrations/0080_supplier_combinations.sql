-- Nullable membership and attribution are independent of grant policies.
ALTER TABLE upstream_accounts
    ADD COLUMN combination_id TEXT,
    ADD COLUMN routing_revision BIGINT NOT NULL DEFAULT 1 CHECK (routing_revision > 0),
    ADD COLUMN oauth_rule JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(oauth_rule)='object');

-- The serving account owns usage. The immutable second identity is used for
-- funding and weighted allocation, even after the membership has changed.
ALTER TABLE usage_requests
    ADD COLUMN combination_id TEXT REFERENCES upstream_accounts(id),
    ADD COLUMN combination_name TEXT;
ALTER TABLE billing_ledger_entries ADD COLUMN combination_id TEXT REFERENCES upstream_accounts(id);
