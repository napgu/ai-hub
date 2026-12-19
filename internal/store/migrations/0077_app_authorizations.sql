-- Ordinary and previously issued keys have no app ID. Disabled and expired
-- app keys keep their slot until the owner explicitly revokes them.
ALTER TABLE api_keys
    ADD COLUMN app_id TEXT CHECK (char_length(app_id) BETWEEN 1 AND 128);
CREATE UNIQUE INDEX api_keys_user_app_idx ON api_keys (user_id, app_id)
    WHERE app_id IS NOT NULL;

-- A purpose identifies which flow may redeem the code. Store only the
-- digest and a reference to the resource, never the secret being delivered.
CREATE TABLE one_time_codes (
    code_hash BYTEA PRIMARY KEY CHECK (octet_length(code_hash) = 32),
    purpose TEXT NOT NULL CHECK (purpose <> ''),
    user_id UUID REFERENCES users(id) ON DELETE CASCADE,
    resource_id UUID NOT NULL,
    challenge TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > created_at),
    used_at TIMESTAMPTZ,
    -- Revoking an app key drops all its codes, including pending handoffs.
    -- Other purposes can reference unrelated resources.
    app_key_id UUID GENERATED ALWAYS AS (
        CASE WHEN purpose = 'app_authorization' THEN resource_id END
    ) STORED REFERENCES api_keys(id) ON DELETE CASCADE
);
CREATE INDEX one_time_codes_app_key_idx ON one_time_codes (app_key_id);
CREATE INDEX one_time_codes_expiry_idx ON one_time_codes (expires_at);
