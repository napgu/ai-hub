-- A single exact USD price per successful Codex search. The immutable
-- admission snapshot stays in billing_reservations, including for zero.
CREATE TABLE alpha_search_price_settings (
    singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    usd_per_request NUMERIC(30,12) NOT NULL DEFAULT 0
        CHECK (usd_per_request >= 0 AND usd_per_request <> 'NaN'::numeric),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO alpha_search_price_settings (singleton) VALUES (true);

ALTER TABLE billing_operations DROP CONSTRAINT billing_operations_type_valid,
    DROP CONSTRAINT billing_operations_target_consistent,
    ADD CONSTRAINT billing_operations_type_valid CHECK (operation_type IN (
        'recharge_rate','recharge','adjustment','subscription_set','subscription_disable',
        'model_multiplier','plan_create','plan_update','plan_delete','plan_purchase',
        'plan_renewal','model_price','subscription_preferences','cash_preferences',
        'cash_models','channel_write','official_discount','plan_refund','alpha_search_price')),
    ADD CONSTRAINT billing_operations_target_consistent CHECK (
        (operation_type IN ('recharge_rate','model_multiplier','plan_create','plan_update',
          'plan_delete','model_price','cash_models','channel_write','official_discount',
          'alpha_search_price')) = (target_user_id IS NULL));

ALTER TABLE billing_ledger_entries DROP CONSTRAINT billing_ledger_entry_type_valid,
    ADD CONSTRAINT billing_ledger_entry_type_valid CHECK (entry_type IN (
        'recharge_rate','recharge','adjustment','subscription_set','subscription_disable',
        'subscription_renewal','usage_charge','model_multiplier','plan_create','plan_update',
        'plan_delete','plan_purchase','plan_renewal','model_price','subscription_preferences',
        'cash_preferences','cash_models','plan_sale_income','channel_write','official_discount',
        'plan_refund','plan_sale_refund','alpha_search_price'));

ALTER TABLE usage_requests DROP CONSTRAINT usage_requests_endpoint_valid,
    ADD CONSTRAINT usage_requests_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','models','alpha.search',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));
ALTER TABLE usage_daily DROP CONSTRAINT usage_daily_endpoint_valid,
    ADD CONSTRAINT usage_daily_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','models','alpha.search',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));
ALTER TABLE usage_monthly DROP CONSTRAINT usage_monthly_endpoint_valid,
    ADD CONSTRAINT usage_monthly_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','models','alpha.search',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));

-- Keep generation pricing checks intact. Search snapshots carry only the
-- per-request price, with no synthetic token rates or context tier.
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
            (billing_mode = 'alpha_search' AND pricing_multiplier = 1 AND cache_write_mode IS NULL
             AND pricing_snapshot ? 'alpha_search_usd_per_request'
             AND jsonb_typeof(pricing_snapshot->'alpha_search_usd_per_request') = 'string'
             AND pricing_snapshot->>'alpha_search_usd_per_request' ~ '^[0-9]{1,18}([.][0-9]{1,12})?$')
         ))
    ),
    ADD CONSTRAINT billing_reservations_source_required CHECK (billing_mode='internal_zero'
        OR (billing_mode='alpha_search' AND pricing_snapshot->>'alpha_search_usd_per_request' = '0')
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
            AND (pricing_rule_version = 1 OR billing_mode='alpha_search' OR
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
             AND transaction_snapshot ? 'alpha_search_usd_per_request'
             AND jsonb_typeof(transaction_snapshot->'alpha_search_usd_per_request') = 'string'
             AND transaction_snapshot->>'alpha_search_usd_per_request' ~ '^[0-9]{1,18}([.][0-9]{1,12})?$')
            OR (usage_requested_at IS NOT NULL AND actual_model IS NOT NULL
             AND cache_write_tokens IS NOT NULL AND cache_write_mode IS NOT NULL
             AND pricing_service_tier IS NOT NULL AND context_class IS NOT NULL
             AND pricing_catalog_as_of IS NOT NULL
             AND applied_input_usd_per_million IS NOT NULL
             AND applied_cached_input_usd_per_million IS NOT NULL
             AND applied_cache_write_usd_per_million IS NOT NULL
             AND applied_output_usd_per_million IS NOT NULL))
    );
