-- Both existing and new accounts opt in to verification for sensitive actions.
ALTER TABLE users
    ADD COLUMN recent_verification_enabled BOOLEAN NOT NULL DEFAULT FALSE;
