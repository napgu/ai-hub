-- Existing suppliers remain unrestricted. Key and model refreshes share the
-- same revision with the rule to protect against stale dashboard edits.
ALTER TABLE model_suppliers
    ADD COLUMN feature_rule JSONB NOT NULL DEFAULT '{}'
        CHECK (jsonb_typeof(feature_rule) = 'object');
