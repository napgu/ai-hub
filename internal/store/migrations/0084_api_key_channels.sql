-- A default is now a choice of channel, independent of its name or coverage.
-- Pin every existing credential before allowing the Owner to move the default.
LOCK TABLE billing_channels IN SHARE ROW EXCLUSIVE MODE;
ALTER TABLE api_keys
    ADD COLUMN channel_id UUID REFERENCES billing_channels(id) ON DELETE RESTRICT,
    ADD COLUMN allow_member_channel BOOLEAN NOT NULL DEFAULT true;
DO $$
DECLARE
    previous UUID;
    expected BIGINT;
    migrated BIGINT;
BEGIN
    SELECT id INTO STRICT previous FROM billing_channels WHERE is_default;
    SELECT count(*) INTO expected FROM api_keys;
    UPDATE api_keys SET channel_id = previous;
    GET DIAGNOSTICS migrated = ROW_COUNT;
    IF migrated <> expected THEN
        RAISE EXCEPTION 'not all API keys were migrated';
    END IF;
END;
$$;
CREATE FUNCTION default_billing_channel_id() RETURNS UUID LANGUAGE sql STABLE AS $$
    SELECT id FROM billing_channels WHERE is_default
$$;
ALTER TABLE api_keys
    ALTER COLUMN channel_id SET NOT NULL,
    ALTER COLUMN channel_id SET DEFAULT default_billing_channel_id();
CREATE INDEX api_keys_channel_idx ON api_keys(channel_id);

-- Keep plan snapshots, ledger entries, and pre-upgrade reservations intact.
ALTER TABLE billing_plans DROP COLUMN channel_id;
ALTER TABLE billing_channels
    DROP CONSTRAINT billing_channels_check,
    ADD COLUMN provider_mode TEXT NOT NULL DEFAULT 'all' CHECK (provider_mode IN ('all','selected'));

CREATE TABLE billing_channel_models (
    channel_id UUID NOT NULL REFERENCES billing_channels(id) ON DELETE RESTRICT,
    model TEXT NOT NULL REFERENCES model_access_defaults(model) ON DELETE RESTRICT,
    PRIMARY KEY(channel_id, model)
);
CREATE INDEX billing_channel_models_model_idx ON billing_channel_models(model);
-- Match config.ModelFamilyOf at this upgrade. Retired entries keep their grants
-- in case they return to the catalog. No assignment is itself a saved choice.
INSERT INTO billing_channel_models(channel_id, model)
SELECT c.id, d.model FROM billing_channels c CROSS JOIN model_access_defaults d
WHERE d.model <> 'codex-auto-review' AND d.model NOT LIKE 'family:%' AND
    CASE WHEN d.model LIKE 'claude-%' THEN c.claude_enabled
         WHEN d.model LIKE 'gemini-%' THEN c.gemini_enabled
         ELSE c.gpt_enabled END;

-- SyncModelAccessCatalog uses INSERT ... ON CONFLICT DO UPDATE. Only genuine
-- first inserts appear in the transition table; reactivation is an update.
CREATE FUNCTION assign_new_channel_models() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    selected UUID;
BEGIN
    IF EXISTS (SELECT 1 FROM new_models) THEN
        UPDATE billing_channels SET revision=revision+1 WHERE is_default
        RETURNING id INTO STRICT selected;
        INSERT INTO billing_channel_models(channel_id,model)
        SELECT selected,model FROM new_models WHERE model <> 'codex-auto-review' AND model NOT LIKE 'family:%';
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER new_model_channel AFTER INSERT ON model_access_defaults
    REFERENCING NEW TABLE AS new_models FOR EACH STATEMENT EXECUTE FUNCTION assign_new_channel_models();

CREATE TABLE billing_channel_accounts (
    channel_id UUID NOT NULL REFERENCES billing_channels(id) ON DELETE CASCADE,
    account_id TEXT NOT NULL REFERENCES upstream_accounts(id) ON DELETE CASCADE,
    PRIMARY KEY(channel_id, account_id)
);
CREATE INDEX billing_channel_accounts_account_idx ON billing_channel_accounts(account_id);
-- Match the logical account picker and serialize with combination membership.
CREATE FUNCTION guard_channel_account() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM upstream_accounts WHERE id=NEW.account_id AND owner_user_id IS NULL
        AND combination_id IS NULL AND credential_removed_at IS NULL AND credential_kind<>'plan_quota'
        FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'invalid channel account' USING ERRCODE='check_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER valid_channel_account BEFORE INSERT OR UPDATE ON billing_channel_accounts
    FOR EACH ROW EXECUTE FUNCTION guard_channel_account();

-- A personal layer may now be restricted to selected channel accounts. The
-- accounts_valid check still requires a nonempty list for a restricted layer.
ALTER TABLE billing_reservation_layers DROP CONSTRAINT billing_reservation_layers_kind_consistent,
    ADD CONSTRAINT billing_reservation_layers_kind_consistent CHECK (
        (kind = 'group' AND group_id IS NOT NULL AND NOT all_accounts AND subscription_id IS NULL)
        OR (kind = 'personal' AND group_id IS NULL AND subscription_id IS NULL)
        OR (kind = 'self' AND group_id IS NULL AND NOT all_accounts AND subscription_id IS NULL)
        OR (kind = 'subscription' AND group_id IS NULL AND NOT all_accounts AND subscription_id IS NOT NULL));
