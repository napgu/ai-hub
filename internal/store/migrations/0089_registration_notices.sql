-- One receipt per new account. No consent is inferred for existing users.
-- Unlike a security audit event this must disappear with a rejected applicant.
CREATE TABLE registration_notices (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    accepted_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    method TEXT NOT NULL CHECK (method IN ('password','passkey','oidc')),
    version TEXT NOT NULL CHECK (char_length(version) BETWEEN 1 AND 64),
    documents TEXT[] NOT NULL CHECK (cardinality(documents) > 0),
    region_confirmed BOOLEAN NOT NULL CHECK (region_confirmed),
    terms_accepted BOOLEAN NOT NULL CHECK (terms_accepted),
    privacy_acknowledged BOOLEAN NOT NULL CHECK (privacy_acknowledged)
);
