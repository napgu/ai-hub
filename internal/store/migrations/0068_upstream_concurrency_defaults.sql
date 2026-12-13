-- New OAuth accounts use a modest parallel conversation limit. API key
-- suppliers receive their own explicit limit when their account row is made.
ALTER TABLE upstream_accounts
    ALTER COLUMN concurrent_limit SET DEFAULT 3;
