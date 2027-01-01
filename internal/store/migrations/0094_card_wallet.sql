-- Removing an expired card from a wallet must preserve the original issuance,
-- draw receipt and prepaid allocation, including the option to reissue it.
ALTER TABLE user_cards ADD COLUMN wallet_deleted_at timestamptz,
    ADD CONSTRAINT user_cards_wallet_deletion_valid CHECK (
        wallet_deleted_at IS NULL OR (
            used_at IS NULL AND expires_at IS NOT NULL AND expires_at <= wallet_deleted_at
        )
    );

-- Every card still owns its individual ledger operation and use receipt. The
-- shared operation commits last, in the same transaction as those receipts.
ALTER TABLE card_uses ADD COLUMN batch_operation_id uuid
    REFERENCES redemption_operations(operation_id) DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX card_uses_batch_idx ON card_uses(batch_operation_id)
    WHERE batch_operation_id IS NOT NULL;
