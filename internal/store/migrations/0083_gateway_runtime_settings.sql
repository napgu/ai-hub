-- Store only Owner overrides. Empty objects inherit the deployment configuration.
-- Independent revisions let one form save without overwriting another form.
CREATE TABLE gateway_runtime_settings (
    singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    limits_overrides JSONB NOT NULL DEFAULT '{}' CHECK (
        jsonb_typeof(limits_overrides) = 'object' AND
        limits_overrides - ARRAY['key_concurrent','user_concurrent','global_concurrent'] = '{}'
    ),
    limits_revision BIGINT NOT NULL DEFAULT 1 CHECK (limits_revision > 0),
    connect_overrides JSONB NOT NULL DEFAULT '{}' CHECK (
        jsonb_typeof(connect_overrides) = 'object' AND
        connect_overrides - 'connect_apps' = '{}'
    ),
    connect_revision BIGINT NOT NULL DEFAULT 1 CHECK (connect_revision > 0),
    gemini_overrides JSONB NOT NULL DEFAULT '{}' CHECK (
        jsonb_typeof(gemini_overrides) = 'object' AND
        gemini_overrides - 'gemini_models' = '{}'
    ),
    gemini_revision BIGINT NOT NULL DEFAULT 1 CHECK (gemini_revision > 0),
    websocket_overrides JSONB NOT NULL DEFAULT '{}' CHECK (
        jsonb_typeof(websocket_overrides) = 'object' AND
        websocket_overrides - ARRAY['ws_enabled','ws_suppliers','ws_models','ws_key_ids',
                                    'ws_max_connections','ws_max_per_key','ws_idle_timeout'] = '{}'
    ),
    websocket_revision BIGINT NOT NULL DEFAULT 1 CHECK (websocket_revision > 0)
);

INSERT INTO gateway_runtime_settings(singleton) VALUES (true);
