-- Existing suppliers use their exact catalog IDs. Do not infer aliases or
-- enable a new protocol from their stored model lists during upgrade.
ALTER TABLE model_suppliers
  ADD COLUMN gemini_models jsonb NOT NULL DEFAULT '{}'::jsonb
  CHECK (jsonb_typeof(gemini_models) = 'object');
