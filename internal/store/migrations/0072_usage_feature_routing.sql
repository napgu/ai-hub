-- Store only predefined feature identifiers and the gateway's decision code.
ALTER TABLE usage_requests
    ADD COLUMN route_features TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN route_reason TEXT NOT NULL DEFAULT '';
