-- Existing keys, model grants and price snapshots are unchanged. The global
-- default is also used for keyless platform requests and newly synced models.
ALTER TABLE billing_channels
    ADD COLUMN visibility TEXT NOT NULL DEFAULT 'public' CHECK (visibility IN ('public', 'selected')),
    ADD CONSTRAINT billing_channels_public_default CHECK (NOT is_default OR visibility = 'public');

CREATE TABLE billing_channel_members (
    channel_id UUID NOT NULL REFERENCES billing_channels(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (channel_id, user_id)
);
CREATE INDEX billing_channel_members_user_idx ON billing_channel_members(user_id);

-- A default is a preference for new keys only. Removing a grant leaves
-- existing api_keys.channel_id pinned and subject to a new access check.
CREATE TABLE billing_channel_user_defaults (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    channel_id UUID NOT NULL REFERENCES billing_channels(id) ON DELETE CASCADE
);
CREATE INDEX billing_channel_user_defaults_channel_idx ON billing_channel_user_defaults(channel_id);

-- NULL means follow the current public price for just this model family.
CREATE TABLE billing_channel_user_multipliers (
    channel_id UUID NOT NULL REFERENCES billing_channels(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    gpt NUMERIC(30,12) CHECK (gpt > 0),
    gemini NUMERIC(30,12) CHECK (gemini > 0),
    claude NUMERIC(30,12) CHECK (claude > 0),
    CHECK (num_nonnulls(gpt, gemini, claude) > 0),
    PRIMARY KEY (channel_id, user_id)
);
CREATE INDEX billing_channel_user_multipliers_user_idx ON billing_channel_user_multipliers(user_id);
