-- Level 0 keeps existing plans in the ordinary catalog. Only platform plans
-- can have a cover and be featured in the official subscription carousel.
ALTER TABLE billing_plans
    ADD COLUMN cover_level SMALLINT NOT NULL DEFAULT 0,
    ADD CONSTRAINT billing_plans_cover_level CHECK (
        cover_level BETWEEN 0 AND 6
        AND (seller_user_id IS NULL OR cover_level = 0)
    );
