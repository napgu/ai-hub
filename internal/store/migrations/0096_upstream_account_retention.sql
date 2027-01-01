-- Identity reuse must remain impossible after the last history row is gone.
-- Keep only the opaque index, never ownership, provider or credential data.
CREATE TABLE upstream_retired_ids (
    id TEXT PRIMARY KEY CHECK (id ~ '^[a-f0-9]{16}$')
);

CREATE INDEX upstream_removed_physical_idx ON upstream_accounts(id)
    WHERE credential_removed_at IS NOT NULL AND credential_kind IN ('oauth','supplier');
CREATE INDEX retention_account_usage_upstream_idx ON retention_account_usage_daily(upstream_account_id);
CREATE INDEX retention_seller_usage_upstream_idx ON retention_seller_usage_daily(upstream_account_id);
CREATE INDEX ledger_upstream_history_idx ON billing_ledger_entries(upstream_account_id)
    WHERE upstream_account_id IS NOT NULL;
CREATE INDEX ledger_combination_history_idx ON billing_ledger_entries(combination_id)
    WHERE combination_id IS NOT NULL;
CREATE INDEX requests_combination_history_idx ON usage_requests(combination_id)
    WHERE combination_id IS NOT NULL;
CREATE INDEX egress_registrations_account_idx ON egress_registrations(account_id)
    WHERE account_id IS NOT NULL;

-- The daily archives have no foreign keys. Their rows represent settled
-- charges after the ledger has gone. Admission pool snapshots are candidates,
-- not attribution, and are never rewritten when a member is removed.
CREATE FUNCTION upstream_account_has_history(target TEXT) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT EXISTS (SELECT FROM usage_requests WHERE upstream_account_id=target OR combination_id=target)
        OR EXISTS (SELECT FROM billing_ledger_entries WHERE upstream_account_id=target OR combination_id=target)
        OR EXISTS (SELECT FROM usage_daily WHERE upstream_account_id=target)
        OR EXISTS (SELECT FROM usage_monthly WHERE upstream_account_id=target)
        OR EXISTS (SELECT FROM retention_account_usage_daily WHERE upstream_account_id=target)
        OR EXISTS (SELECT FROM retention_seller_usage_daily WHERE upstream_account_id=target)
$$;

-- Use the same operation at upgrade, on credential deletion and after a
-- retention job. Recheck under row locks in a fresh statement, so a concurrent
-- request finishing before the lock is observed. Egress always locks first.
CREATE FUNCTION retire_upstream_accounts(targets TEXT[], purge boolean DEFAULT true) RETURNS bigint
LANGUAGE plpgsql AS $$
DECLARE
    ids TEXT[];
    removed bigint := 0;
    changed boolean;
BEGIN
    IF cardinality(targets)=0 THEN
        RETURN 0;
    END IF;
    PERFORM 1 FROM egress_state WHERE singleton FOR UPDATE;
    ids := ARRAY(SELECT a.id FROM upstream_accounts a
        WHERE a.id=ANY(targets) AND a.credential_removed_at IS NOT NULL
          AND a.credential_kind IN ('oauth','supplier')
          AND NOT EXISTS (SELECT FROM model_suppliers WHERE account_id=a.id)
        ORDER BY a.id FOR UPDATE);
    IF cardinality(ids)=0 THEN
        RETURN 0;
    END IF;

    INSERT INTO upstream_retired_ids(id) SELECT unnest(ids) ON CONFLICT DO NOTHING;
    -- Keep selected scopes selected even when removing their last account.
    DELETE FROM upstream_account_users WHERE upstream_account_id=ANY(ids);
    DELETE FROM group_upstream_accounts WHERE upstream_account_id=ANY(ids);
    DELETE FROM user_upstream_access_accounts WHERE upstream_account_id=ANY(ids);
    WITH affected AS (DELETE FROM billing_channel_accounts WHERE account_id=ANY(ids) RETURNING channel_id)
    UPDATE billing_channels SET revision=revision+1 WHERE id IN (SELECT channel_id FROM affected);
    WITH affected AS (DELETE FROM billing_plan_provider_accounts WHERE account_id=ANY(ids) RETURNING plan_id)
    UPDATE billing_plan_provider_scopes SET revision=revision+1,updated_at=now()
        WHERE plan_id IN (SELECT plan_id FROM affected);

    DELETE FROM model_identifications WHERE account_id=ANY(ids);
    DELETE FROM upstream_quota_guard_states WHERE account_id=ANY(ids);
    DELETE FROM upstream_account_egress WHERE account_id=ANY(ids);
    changed := FOUND;
    DELETE FROM egress_registrations WHERE account_id=ANY(ids);
    IF changed OR FOUND THEN
        UPDATE egress_state SET version=version+1 WHERE singleton;
    END IF;
    IF purge THEN
        DELETE FROM upstream_accounts WHERE id=ANY(ids) AND NOT upstream_account_has_history(id);
        GET DIAGNOSTICS removed = ROW_COUNT;
    END IF;
    UPDATE upstream_accounts SET status='unavailable',oauth_rule='{}',routing_revision=routing_revision+1
        WHERE id=ANY(ids);
    RETURN removed;
END;
$$;

-- Reject stale inserts even if the writer began before the deletion committed.
-- An AFTER trigger checks the ID after unique-index conflict resolution.
CREATE FUNCTION guard_retired_upstream_id() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT FROM upstream_retired_ids WHERE id=NEW.id) THEN
        RAISE EXCEPTION 'retired upstream account' USING ERRCODE='check_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER upstream_retired_id_guard AFTER INSERT OR UPDATE OF id,credential_removed_at ON upstream_accounts
    FOR EACH ROW WHEN (NEW.credential_removed_at IS NULL) EXECUTE FUNCTION guard_retired_upstream_id();

-- An editor that read the old account before deletion cannot recreate its
-- grants after waiting for the deletion transaction.
CREATE OR REPLACE FUNCTION guard_combination_access() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    target TEXT;
BEGIN
    IF TG_TABLE_NAME='billing_plan_provider_accounts' THEN
        target := NEW.account_id;
    ELSE
        target := NEW.upstream_account_id;
    END IF;
    PERFORM 1 FROM upstream_accounts WHERE id=target AND combination_id IS NULL
        AND credential_removed_at IS NULL FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not a standalone account' USING ERRCODE='check_violation';
    END IF;
    RETURN NEW;
END;
$$;

-- Revoke and fence existing identities on upgrade. Leave permanent deletion
-- to bounded maintenance transactions even when automatic retention is off.
SELECT retire_upstream_accounts(ARRAY(SELECT id FROM upstream_accounts
    WHERE credential_removed_at IS NOT NULL AND credential_kind IN ('oauth','supplier')), false);
ALTER TABLE information_retention_settings ADD COLUMN upstream_reclaim_after TEXT;
UPDATE information_retention_settings SET upstream_reclaim_after=''
    WHERE singleton AND EXISTS (SELECT FROM upstream_retired_ids);

COMMENT ON COLUMN upstream_accounts.credential_removed_at IS
    'Physical credential removal is final. Account metadata lasts only while attributed usage or billing history remains.';
COMMENT ON COLUMN upstream_accounts.owner_deleted_at IS
    'A removed account whose owner was deleted is outside every account management scope.';
COMMENT ON TABLE billing_plan_provider_accounts IS
    'Selected accounts of a plan. Removing an account revokes its grant without widening the plan scope.';
