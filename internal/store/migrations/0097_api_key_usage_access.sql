-- Existing keys, including Connect grants, start with the same access as new keys.
ALTER TABLE api_keys
    ADD COLUMN allow_account_usage BOOLEAN NOT NULL DEFAULT true;
