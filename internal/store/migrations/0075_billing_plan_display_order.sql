-- One shared catalog order lets platform and marketplace plans be interleaved.
CREATE SEQUENCE billing_plan_display_order_seq AS BIGINT;

ALTER TABLE billing_plans ADD COLUMN display_order BIGINT;

WITH ordered AS (
    SELECT id, row_number() OVER (ORDER BY created_at, id) AS position
    FROM billing_plans
)
UPDATE billing_plans p
SET display_order = ordered.position
FROM ordered
WHERE p.id = ordered.id;

SELECT setval(
    'billing_plan_display_order_seq',
    GREATEST(COALESCE((SELECT max(display_order) FROM billing_plans), 1), 1),
    EXISTS (SELECT 1 FROM billing_plans)
);

ALTER TABLE billing_plans
    ALTER COLUMN display_order SET DEFAULT nextval('billing_plan_display_order_seq'),
    ALTER COLUMN display_order SET NOT NULL;
