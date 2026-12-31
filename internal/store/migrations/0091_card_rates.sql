-- Time-bound prices never rewrite the Owner's regular per-family settings.
-- User and channel deletion are blocked by the application while rights
-- remain open. Historical charge snapshots do not depend on these rows.
CREATE TABLE channel_rate_grants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    card_id UUID NOT NULL REFERENCES user_cards(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel_id UUID REFERENCES billing_channels(id) ON DELETE SET NULL,
    family TEXT NOT NULL CHECK (family IN ('gpt','gemini','claude')),
    multiplier NUMERIC(30,12) NOT NULL CHECK (multiplier > 0 AND multiplier <> 'NaN'::numeric),
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,
    CHECK (ends_at > starts_at),
    UNIQUE (card_id, family)
);
-- Activations serialize on the recipient's billing account before checking
-- overlap. Admission reads all active families for a single user + channel.
CREATE INDEX channel_rate_grants_user_idx ON channel_rate_grants(user_id,channel_id,ends_at,family);
CREATE INDEX channel_rate_grants_channel_idx ON channel_rate_grants(channel_id,ends_at);
CREATE INDEX redemption_batches_rate_channel_idx ON redemption_batches((benefit->>'channel_id'))
    WHERE benefit->>'kind'='RATE';
