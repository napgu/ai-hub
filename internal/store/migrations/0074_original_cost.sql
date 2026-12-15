-- This reporting amount can exceed NUMERIC(30,12) when a discount makes
-- an otherwise oversized price payable. Do not rewrite immutable history.
ALTER TABLE billing_ledger_entries ADD COLUMN original_cost_usd NUMERIC(45,12);
-- Every old row has NULL here. Enforce the constraint on writes without
-- holding the ledger's exclusive DDL lock for a full validation scan.
ALTER TABLE billing_ledger_entries ADD CONSTRAINT billing_original_cost_valid
    CHECK (original_cost_usd IS NULL OR
           (entry_type = 'usage_charge' AND original_cost_usd >= 0 AND original_cost_usd <> 'NaN'::numeric)) NOT VALID;

-- Old binaries can still finish requests during a rolling upgrade. Use the
-- exact rates selected at settlement for those rows and pre-upgrade history.
-- No current catalog, model multiplier or funding policy participates.
CREATE FUNCTION billing_historical_cost_usd(l billing_ledger_entries)
RETURNS NUMERIC LANGUAGE plpgsql STABLE STRICT PARALLEL SAFE AS $$
DECLARE
    price NUMERIC;
    writes BIGINT;
    write_cost NUMERIC;
BEGIN
    IF l.entry_type IS DISTINCT FROM 'usage_charge' THEN
        RETURN NULL;
    END IF;

    IF l.pricing_rule_version = 1 THEN
        -- Legacy rates and counts survive ordinary request detail retention.
        SELECT round(((r.actual_input_tokens - r.actual_cached_input_tokens) * r.input_usd_per_million
                       + r.actual_cached_input_tokens * r.cached_input_usd_per_million
                       + r.actual_output_tokens * r.output_usd_per_million) * 0.000001, 12)
          INTO price FROM billing_reservations r
         WHERE r.request_id = l.request_id AND r.state = 'settled';
        IF price IS NOT NULL THEN
            RETURN price;
        END IF;
        -- Imported entries without a reservation have only rounded amounts.
        -- Undo each channel on its own share, leaving cash and groups alone.
        SELECT l.actual_cost_usd + COALESCE(sum(c.amount_usd / c.multiplier - c.amount_usd), 0)
          INTO price
          FROM jsonb_to_recordset(l.transaction_snapshot->'channel_charges')
               AS c(amount_usd numeric, multiplier numeric);
        RETURN round(price / l.pricing_multiplier, 12);
    END IF;

    IF l.transaction_snapshot ? 'alpha_search_usd_per_request' THEN
        -- Failed searches also stored the nonzero configured price. A tiny
        -- successful search may have rounded down to zero after a discount.
        price := (l.transaction_snapshot->>'alpha_search_usd_per_request')::numeric;
        IF l.actual_cost_usd > 0 OR (price > 0 AND l.upstream_account_id IS NOT NULL AND EXISTS (
            SELECT 1 FROM usage_requests u WHERE u.request_id = l.request_id
              AND u.state = 'completed' AND u.http_status BETWEEN 200 AND 299 AND u.error_code IS NULL
        )) THEN
            RETURN round(price, 12);
        END IF;
        RETURN 0;
    END IF;

    writes := CASE WHEN l.cache_write_mode = 'included_in_input' THEN 0 ELSE l.cache_write_tokens END;
    IF l.cache_write_mode = 'separate_by_ttl' THEN
        IF l.cache_write_ttl_present THEN
            write_cost := l.cache_write_5m_tokens * l.applied_cache_write_5m_usd_per_million
                        + l.cache_write_1h_tokens * l.applied_cache_write_1h_usd_per_million;
        ELSE
            write_cost := writes * greatest(l.applied_cache_write_5m_usd_per_million,
                                            l.applied_cache_write_1h_usd_per_million);
        END IF;
    ELSE
        write_cost := writes * l.applied_cache_write_usd_per_million;
    END IF;
    RETURN round(((l.input_tokens - l.cached_input_tokens - writes) * l.applied_input_usd_per_million
                  + l.cached_input_tokens * l.applied_cached_input_usd_per_million
                  + write_cost + l.output_tokens * l.applied_output_usd_per_million) * 0.000001, 12);
END
$$;

-- Keep this scalar SQL expression inlineable. Only older rows should pay
-- the cost of a whole-row function call on each scheduling decision.
CREATE FUNCTION billing_original_cost_usd(l billing_ledger_entries)
RETURNS NUMERIC LANGUAGE sql STABLE PARALLEL SAFE AS $$
    SELECT COALESCE(l.original_cost_usd, billing_historical_cost_usd(l))
$$;
