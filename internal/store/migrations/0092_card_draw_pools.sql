-- Each prize has its own inventory. In particular a prepaid item keeps its
-- original receipt and allocation, even across pool revisions.
ALTER TABLE redemption_batches
    DROP CONSTRAINT redemption_batches_delivery_mode_check,
    DROP CONSTRAINT redemption_batches_check3,
    ADD CONSTRAINT redemption_batches_delivery_check CHECK (
        (delivery_mode='direct' AND cards_per_user BETWEEN 1 AND 100 AND code_expires_at IS NULL)
        OR (delivery_mode='code' AND cards_per_user=0)
        OR (delivery_mode='draw' AND cards_per_user=0 AND code_expires_at IS NULL)
    );

-- The immutable snapshot includes the exact tier order, conditional weights,
-- benefit/expiry terms and inventory batch IDs used to settle this version.
CREATE TABLE card_draw_versions (
    id uuid PRIMARY KEY,
    pool jsonb NOT NULL CHECK (jsonb_typeof(pool->'tiers')='array' AND pool->>'version'=id::text),
    actor_user_id uuid NOT NULL REFERENCES users(id),
    created_at timestamptz NOT NULL
);

-- The singleton serializes stock consumption with publication and pausing.
-- Draft changes do not invalidate quotes for the current public version.
CREATE TABLE card_draw_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL DEFAULT 0,
    draft jsonb,
    live_id uuid REFERENCES card_draw_versions(id),
    paused boolean NOT NULL DEFAULT true,
    CHECK (paused OR live_id IS NOT NULL)
);
INSERT INTO card_draw_settings DEFAULT VALUES;
