-- API keys belong to users directly. Device attribution was redundant with
-- API key identity and is removed from retained usage and key history.

-- Preserve the effective revocation of keys attached to disabled devices.
UPDATE api_keys k SET status = 'disabled'
FROM devices d
WHERE d.id = k.device_id AND d.user_id = k.user_id
  AND d.status = 'disabled' AND k.status = 'active';

DROP INDEX api_keys_user_device_idx;

ALTER TABLE api_keys
    DROP CONSTRAINT api_keys_device_owner_fk,
    DROP CONSTRAINT api_keys_history_owner_fk,
    DROP CONSTRAINT api_keys_id_user_id_device_id_key,
    DROP CONSTRAINT api_keys_expiry_valid,
    ALTER COLUMN expires_at DROP NOT NULL,
    DROP COLUMN device_id,
    ADD CONSTRAINT api_keys_expiry_valid CHECK (
        expires_at IS NULL OR expires_at > created_at
    ),
    ADD CONSTRAINT api_keys_history_owner_fk
        FOREIGN KEY (id, user_id)
        REFERENCES api_key_history(id, user_id) ON DELETE RESTRICT;

-- Remove child references before dropping the old three-column unique key.
ALTER TABLE usage_requests DROP CONSTRAINT usage_requests_key_owner_fk;
ALTER TABLE usage_daily DROP CONSTRAINT usage_daily_key_owner_fk;

DROP INDEX api_key_history_user_device_idx;

ALTER TABLE api_key_history
    DROP CONSTRAINT api_key_history_device_owner_fk,
    DROP CONSTRAINT api_key_history_id_user_id_device_id_key,
    DROP COLUMN device_id;

DROP INDEX usage_requests_device_time_idx;

ALTER TABLE usage_requests
    DROP COLUMN device_id,
    ADD CONSTRAINT usage_requests_key_owner_fk
        FOREIGN KEY (api_key_id, user_id)
        REFERENCES api_key_history(id, user_id) ON DELETE RESTRICT;

ALTER TABLE usage_daily
    DROP CONSTRAINT usage_daily_dimensions_key,
    DROP COLUMN device_id,
    ADD CONSTRAINT usage_daily_key_owner_fk
        FOREIGN KEY (api_key_id, user_id)
        REFERENCES api_key_history(id, user_id) ON DELETE RESTRICT,
    ADD CONSTRAINT usage_daily_dimensions_key UNIQUE NULLS NOT DISTINCT
        (usage_day, user_id, api_key_id, project_id, upstream_account_id,
         model, endpoint, status_class, error_code);

ALTER TABLE usage_monthly
    DROP CONSTRAINT usage_monthly_device_owner_fk,
    DROP CONSTRAINT usage_monthly_dimensions_key,
    DROP COLUMN device_id,
    ADD CONSTRAINT usage_monthly_dimensions_key UNIQUE NULLS NOT DISTINCT
        (usage_month, user_id, api_key_id, project_id, upstream_account_id,
         model, endpoint, status_class, error_code);

DROP TABLE devices;
