-- Both Images endpoints share the same USD price per successful request,
-- independent of image count and upstream token reporting.
CREATE TABLE images_price_settings (
    singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    usd_per_request NUMERIC(30,12) NOT NULL DEFAULT 0.05
        CHECK (usd_per_request >= 0 AND usd_per_request <> 'NaN'::numeric),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO images_price_settings (singleton) VALUES (true);

ALTER TABLE billing_operations DROP CONSTRAINT billing_operations_type_valid,
    DROP CONSTRAINT billing_operations_target_consistent,
    ADD CONSTRAINT billing_operations_type_valid CHECK (operation_type IN (
        'recharge_rate','recharge','adjustment','subscription_set','subscription_disable',
        'model_multiplier','plan_create','plan_update','plan_delete','plan_purchase',
        'plan_renewal','model_price','subscription_preferences','cash_preferences',
        'cash_models','channel_write','official_discount','plan_refund','alpha_search_price','images_price')),
    ADD CONSTRAINT billing_operations_target_consistent CHECK (
        (operation_type IN ('recharge_rate','model_multiplier','plan_create','plan_update',
          'plan_delete','model_price','cash_models','channel_write','official_discount',
          'alpha_search_price','images_price')) = (target_user_id IS NULL));

ALTER TABLE billing_ledger_entries DROP CONSTRAINT billing_ledger_entry_type_valid,
    ADD CONSTRAINT billing_ledger_entry_type_valid CHECK (entry_type IN (
        'recharge_rate','recharge','adjustment','subscription_set','subscription_disable',
        'subscription_renewal','usage_charge','model_multiplier','plan_create','plan_update',
        'plan_delete','plan_purchase','plan_renewal','model_price','subscription_preferences',
        'cash_preferences','cash_models','plan_sale_income','channel_write','official_discount',
        'plan_refund','plan_sale_refund','alpha_search_price','images_price'));

ALTER TABLE usage_requests DROP CONSTRAINT usage_requests_endpoint_valid,
    ADD CONSTRAINT usage_requests_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','models','alpha.search',
                     'images.generations','images.edits',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));
ALTER TABLE usage_daily DROP CONSTRAINT usage_daily_endpoint_valid,
    ADD CONSTRAINT usage_daily_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','models','alpha.search',
                     'images.generations','images.edits',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));
ALTER TABLE usage_monthly DROP CONSTRAINT usage_monthly_endpoint_valid,
    ADD CONSTRAINT usage_monthly_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','models','alpha.search',
                     'images.generations','images.edits',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));

-- Retain the historical Alpha Search snapshot format and require the
-- corresponding price field for each kind of per-request reservation.
ALTER TABLE billing_reservations
    DROP CONSTRAINT billing_reservations_pricing_version_valid,
    DROP CONSTRAINT billing_reservations_source_required,
    DROP CONSTRAINT billing_reservations_terminal_consistent,
    ADD CONSTRAINT billing_reservations_pricing_version_valid CHECK (
        (pricing_rule_version = 1 AND billing_mode = 'legacy'
         AND input_usd_per_million IS NOT NULL AND cached_input_usd_per_million IS NOT NULL
         AND output_usd_per_million IS NOT NULL
         AND pricing_catalog_as_of IS NULL AND pricing_model IS NULL
         AND pricing_snapshot IS NULL AND cache_write_mode IS NULL)
        OR
        (pricing_rule_version = 2
         AND input_usd_per_million IS NULL AND cached_input_usd_per_million IS NULL
         AND output_usd_per_million IS NULL
         AND pricing_model IS NOT NULL AND char_length(pricing_model) BETWEEN 1 AND 128
         AND pricing_snapshot IS NOT NULL AND jsonb_typeof(pricing_snapshot) = 'object'
         AND (
            (billing_mode IN ('openai_api_token_equivalent','gemini_api_token_equivalent',
                              'anthropic_api_token_equivalent','internal_zero')
             AND pricing_catalog_as_of IS NOT NULL
             AND cache_write_mode IN ('separate','included_in_input','separate_by_ttl'))
            OR
            (billing_mode IN ('alpha_search','images') AND pricing_multiplier = 1 AND cache_write_mode IS NULL
             AND pricing_snapshot ? (billing_mode || '_usd_per_request')
             AND jsonb_typeof(pricing_snapshot->(billing_mode || '_usd_per_request')) = 'string'
             AND pricing_snapshot->>(billing_mode || '_usd_per_request') ~ '^[0-9]{1,18}([.][0-9]{1,12})?$')
         ))
    ),
    ADD CONSTRAINT billing_reservations_source_required CHECK (billing_mode='internal_zero'
        OR (billing_mode IN ('alpha_search','images') AND pricing_snapshot->>(billing_mode || '_usd_per_request') = '0')
        OR day_period_id IS NOT NULL OR week_period_id IS NOT NULL OR month_period_id IS NOT NULL OR cash_lot_cutoff IS NOT NULL
        OR (funding_rule_version>=2 AND group_period_id IS NOT NULL)
        OR (funding_rule_version>=3 AND jsonb_array_length(ordered_funding_sources)>0)
        OR funding_rule_version=5),
    ADD CONSTRAINT billing_reservations_terminal_consistent CHECK (
        (state IN ('reserved','released') AND (state='reserved') = (settled_at IS NULL)
         AND actual_input_tokens IS NULL AND actual_cached_input_tokens IS NULL
         AND actual_cache_write_tokens IS NULL AND actual_output_tokens IS NULL
         AND actual_cost_usd IS NULL AND charged_usd IS NULL AND uncovered_usd IS NULL
         AND actual_service_tier IS NULL AND pricing_service_tier IS NULL
         AND actual_model IS NULL AND context_class IS NULL
         AND applied_input_usd_per_million IS NULL AND applied_cached_input_usd_per_million IS NULL
         AND applied_cache_write_usd_per_million IS NULL AND applied_output_usd_per_million IS NULL
         AND pricing_fallback_reason IS NULL)
        OR (state = 'settled' AND actual_input_tokens IS NOT NULL
            AND actual_cached_input_tokens IS NOT NULL AND actual_output_tokens IS NOT NULL
            AND actual_cost_usd IS NOT NULL AND charged_usd IS NOT NULL
            AND uncovered_usd IS NOT NULL AND settled_at IS NOT NULL
            AND (pricing_rule_version = 1 OR billing_mode IN ('alpha_search','images') OR
                (actual_cache_write_tokens IS NOT NULL
                 AND pricing_service_tier IS NOT NULL AND context_class IS NOT NULL
                 AND applied_input_usd_per_million IS NOT NULL
                 AND applied_cached_input_usd_per_million IS NOT NULL
                 AND applied_cache_write_usd_per_million IS NOT NULL
                 AND applied_output_usd_per_million IS NOT NULL)))
    );

ALTER TABLE billing_ledger_entries DROP CONSTRAINT billing_ledger_pricing_metadata_valid,
    ADD CONSTRAINT billing_ledger_pricing_metadata_valid CHECK (
        pricing_rule_version IN (1, 2)
        AND (actual_model IS NULL OR char_length(actual_model) BETWEEN 1 AND 128)
        AND (cache_write_mode IS NULL OR cache_write_mode IN ('separate', 'included_in_input', 'separate_by_ttl'))
        AND (requested_service_tier IS NULL OR char_length(requested_service_tier) BETWEEN 1 AND 32)
        AND (actual_service_tier IS NULL OR char_length(actual_service_tier) BETWEEN 1 AND 32)
        AND (pricing_service_tier IS NULL OR pricing_service_tier IN
            ('standard', 'flex', 'fast', 'max_published'))
        AND (context_class IS NULL OR context_class IN ('short', 'long'))
        AND (pricing_fallback_reason IS NULL OR
             (char_length(pricing_fallback_reason) BETWEEN 1 AND 256
              AND pricing_fallback_reason ~ '^[a-z0-9_,.-]+$'))
        AND (applied_input_usd_per_million IS NULL OR applied_input_usd_per_million >= 0)
        AND (applied_cached_input_usd_per_million IS NULL OR applied_cached_input_usd_per_million >= 0)
        AND (applied_cache_write_usd_per_million IS NULL OR applied_cache_write_usd_per_million >= 0)
        AND (applied_output_usd_per_million IS NULL OR applied_output_usd_per_million >= 0)
        AND (pricing_rule_version = 1 OR entry_type <> 'usage_charge' OR
            (usage_requested_at IS NOT NULL AND actual_model IS NOT NULL
             AND pricing_multiplier = 1 AND transaction_snapshot IS NOT NULL
             AND (transaction_snapshot ? 'alpha_search_usd_per_request') <> (transaction_snapshot ? 'images_usd_per_request')
             AND jsonb_typeof(COALESCE(transaction_snapshot->'alpha_search_usd_per_request',
                                       transaction_snapshot->'images_usd_per_request')) = 'string'
             AND COALESCE(transaction_snapshot->>'alpha_search_usd_per_request',
                          transaction_snapshot->>'images_usd_per_request') ~ '^[0-9]{1,18}([.][0-9]{1,12})?$')
            OR (usage_requested_at IS NOT NULL AND actual_model IS NOT NULL
             AND cache_write_tokens IS NOT NULL AND cache_write_mode IS NOT NULL
             AND pricing_service_tier IS NOT NULL AND context_class IS NOT NULL
             AND pricing_catalog_as_of IS NOT NULL
             AND applied_input_usd_per_million IS NOT NULL
             AND applied_cached_input_usd_per_million IS NOT NULL
             AND applied_cache_write_usd_per_million IS NOT NULL
             AND applied_output_usd_per_million IS NOT NULL))
    );

-- Keep the reporting fallback in sync with the settlement success predicate.
CREATE OR REPLACE FUNCTION billing_historical_cost_usd(l billing_ledger_entries)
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

    IF l.transaction_snapshot ?| ARRAY['alpha_search_usd_per_request', 'images_usd_per_request'] THEN
        -- Failed requests retain the configured price. A tiny successful
        -- charge may have rounded down to zero after a channel discount.
        price := COALESCE(l.transaction_snapshot->>'alpha_search_usd_per_request',
                          l.transaction_snapshot->>'images_usd_per_request')::numeric;
        IF l.actual_cost_usd > 0 OR (price > 0 AND l.upstream_account_id IS NOT NULL AND EXISTS (
            SELECT 1 FROM usage_requests u WHERE u.request_id = l.request_id
              AND (u.state = 'completed' OR (u.state = 'degraded' AND u.endpoint IN ('images.generations','images.edits')))
              AND u.http_status BETWEEN 200 AND 299 AND u.error_code IS NULL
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
