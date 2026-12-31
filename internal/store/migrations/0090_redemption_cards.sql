-- Batches and their per-copy allocations live independently of the financial
-- ledger. Cleaning an old ledger entry must never make a card usable again.
CREATE TABLE redemption_batches (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    operation_id uuid NOT NULL UNIQUE,
    actor_user_id uuid NOT NULL REFERENCES users(id),
    reason text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 500),
    delivery_mode text NOT NULL CHECK (delivery_mode IN ('code','direct')),
    total integer NOT NULL CHECK (total BETWEEN 1 AND 1000),
    cards_per_user integer NOT NULL DEFAULT 0,
    benefit jsonb NOT NULL CHECK (benefit ? 'kind' AND benefit->>'kind' IN ('GIFT','TOPUP','SUB','RATE')),
    receipt_ref text UNIQUE CHECK (char_length(receipt_ref) BETWEEN 1 AND 128),
    total_cny numeric(30,12) CHECK (total_cny > 0),
    code_expires_at timestamptz,
    card_expires_at timestamptz,
    card_valid_days integer NOT NULL DEFAULT 0 CHECK (card_valid_days BETWEEN 0 AND 3650),
    created_at timestamptz NOT NULL,
    CHECK ((benefit->>'kind'='TOPUP') = (receipt_ref IS NOT NULL)),
    CHECK ((receipt_ref IS NULL) = (total_cny IS NULL)),
    CHECK (card_valid_days=0 OR card_expires_at IS NULL),
    CHECK ((delivery_mode='direct' AND cards_per_user BETWEEN 1 AND 100 AND code_expires_at IS NULL)
        OR (delivery_mode='code' AND cards_per_user=0))
);
CREATE INDEX redemption_batches_created_idx ON redemption_batches(created_at DESC,id);
CREATE INDEX redemption_batches_actor_idx ON redemption_batches(actor_user_id);

-- A reissued code or expired prepaid card keeps the exact same item.
CREATE TABLE redemption_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id uuid NOT NULL REFERENCES redemption_batches(id),
    sequence integer NOT NULL CHECK (sequence > 0),
    user_id uuid REFERENCES users(id),
    ordinal integer,
    status text NOT NULL CHECK (status IN ('pending','issued','failed')),
    attempt integer NOT NULL DEFAULT 1,
    failure text NOT NULL DEFAULT '',
    UNIQUE(batch_id,sequence),
    UNIQUE(batch_id,user_id,ordinal),
    UNIQUE(id,user_id)
);
CREATE INDEX redemption_items_unfinished_idx ON redemption_items(batch_id,user_id) WHERE status='pending';
CREATE INDEX redemption_items_user_idx ON redemption_items(user_id);
CREATE TABLE recharge_allocations (
    item_id uuid PRIMARY KEY REFERENCES redemption_items(id),
    cny_amount numeric(30,12) NOT NULL CHECK (cny_amount>0),
    guga_per_cny numeric(30,12) NOT NULL CHECK (guga_per_cny>0),
    guga_amount numeric(30,12) NOT NULL CHECK (guga_amount>0)
);

CREATE TABLE redemption_codes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    item_id uuid NOT NULL REFERENCES redemption_items(id),
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest)=32),
    hint text NOT NULL,
    created_at timestamptz NOT NULL,
    expires_at timestamptz,
    card_expires_at timestamptz,
    card_valid_days integer NOT NULL CHECK (card_valid_days BETWEEN 0 AND 3650),
    claimed_at timestamptz,
    revoked_at timestamptz,
    replaced_at timestamptz,
    CHECK (claimed_at IS NULL OR (revoked_at IS NULL AND replaced_at IS NULL)),
    CHECK (expires_at IS NULL OR expires_at>created_at),
    CHECK (card_valid_days=0 OR card_expires_at IS NULL),
    CHECK (card_expires_at IS NULL OR (expires_at IS NOT NULL AND card_expires_at>=expires_at)),
    UNIQUE(id,item_id)
);
CREATE UNIQUE INDEX redemption_codes_current_idx ON redemption_codes(item_id) WHERE replaced_at IS NULL;

CREATE TABLE user_cards (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    item_id uuid NOT NULL,
    user_id uuid NOT NULL,
    source text NOT NULL CHECK (source IN ('code','direct')),
    code_id uuid UNIQUE,
    benefit jsonb NOT NULL,
    received_at timestamptz NOT NULL,
    expires_at timestamptz,
    used_at timestamptz,
    replaced_at timestamptz,
    FOREIGN KEY(item_id,user_id) REFERENCES redemption_items(id,user_id),
    FOREIGN KEY(code_id,item_id) REFERENCES redemption_codes(id,item_id),
    CHECK (source='code' OR code_id IS NULL),
    CHECK (expires_at IS NULL OR expires_at>received_at),
    CHECK (used_at IS NULL OR (replaced_at IS NULL AND used_at>=received_at AND (expires_at IS NULL OR used_at<expires_at))),
    UNIQUE(id,item_id,user_id)
);
CREATE UNIQUE INDEX user_cards_current_idx ON user_cards(item_id) WHERE replaced_at IS NULL;
CREATE INDEX user_cards_owner_idx ON user_cards(user_id,expires_at,id) WHERE replaced_at IS NULL;

CREATE TABLE card_uses (
    card_id uuid PRIMARY KEY,
    item_id uuid NOT NULL UNIQUE,
    user_id uuid NOT NULL,
    operation_id uuid NOT NULL UNIQUE,
    quote_token text NOT NULL,
    result jsonb NOT NULL,
    used_at timestamptz NOT NULL,
    FOREIGN KEY(card_id,item_id,user_id) REFERENCES user_cards(id,item_id,user_id)
);

-- Retain request identities without storing redeemable secrets or copies of
-- financial receipts. Successful retries can return the original entity.
CREATE TABLE redemption_operations (
    operation_id uuid PRIMARY KEY,
    actor_user_id uuid NOT NULL REFERENCES users(id),
    action text NOT NULL,
    fingerprint bytea NOT NULL CHECK (octet_length(fingerprint)=32),
    result_id uuid NOT NULL,
    reason text NOT NULL,
    created_at timestamptz NOT NULL
);
CREATE INDEX redemption_operations_actor_idx ON redemption_operations(actor_user_id);
