-- Logical accounts participate in the existing authorization, funding and
-- allocation tables. Physical credentials keep their account IDs forever.
ALTER TABLE upstream_accounts
    DROP CONSTRAINT upstream_accounts_credential_kind_check,
    ADD CONSTRAINT upstream_accounts_credential_kind_check
        CHECK (credential_kind IN ('oauth','supplier','plan_quota','combination')),
    ADD CONSTRAINT supplier_membership CHECK (combination_id IS NULL OR
        (credential_kind='supplier' AND credential_removed_at IS NULL AND id<>combination_id)),
    ADD CONSTRAINT supplier_combination_provider FOREIGN KEY (combination_id,provider)
        REFERENCES upstream_accounts(id,provider);
CREATE INDEX upstream_combination_members ON upstream_accounts(combination_id)
    WHERE combination_id IS NOT NULL;
CREATE INDEX upstream_combination_accounts ON upstream_accounts(provider,id)
    WHERE credential_kind='combination' AND credential_removed_at IS NULL;

-- Also guard stale editors that validated a physical account just before
-- membership changed. Serialize these writes with the membership transaction.
CREATE FUNCTION guard_combination_access() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    target TEXT;
BEGIN
    IF TG_TABLE_NAME='billing_plan_provider_accounts' THEN
        target := NEW.account_id;
    ELSE
        target := NEW.upstream_account_id;
    END IF;
    PERFORM 1 FROM upstream_accounts WHERE id=target AND combination_id IS NULL
        AND (credential_kind<>'combination' OR credential_removed_at IS NULL) FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not a standalone account' USING ERRCODE='check_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER combination_group_access BEFORE INSERT OR UPDATE ON group_upstream_accounts
    FOR EACH ROW EXECUTE FUNCTION guard_combination_access();
CREATE TRIGGER combination_exclusive_access BEFORE INSERT OR UPDATE ON upstream_account_users
    FOR EACH ROW EXECUTE FUNCTION guard_combination_access();
CREATE TRIGGER combination_user_access BEFORE INSERT OR UPDATE ON user_upstream_access_accounts
    FOR EACH ROW EXECUTE FUNCTION guard_combination_access();
CREATE TRIGGER combination_plan_access BEFORE INSERT OR UPDATE ON billing_plan_provider_accounts
    FOR EACH ROW EXECUTE FUNCTION guard_combination_access();

CREATE INDEX billing_ledger_allocation_cost ON billing_ledger_entries
    (COALESCE(combination_id, upstream_account_id), COALESCE(usage_requested_at, created_at))
    WHERE entry_type='usage_charge';
CREATE INDEX upstream_oauth_routes ON upstream_accounts(provider,id)
    WHERE credential_kind='oauth' AND credential_removed_at IS NULL AND oauth_rule <> '{}'::jsonb;
