-- Both Chat HTTP paths share the same token-billed usage endpoint.
ALTER TABLE usage_requests DROP CONSTRAINT usage_requests_endpoint_valid,
    ADD CONSTRAINT usage_requests_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','chat.completions',
                     'models','alpha.search',
                     'images.generations','images.edits',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));
ALTER TABLE usage_daily DROP CONSTRAINT usage_daily_endpoint_valid,
    ADD CONSTRAINT usage_daily_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','chat.completions',
                     'models','alpha.search',
                     'images.generations','images.edits',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));
ALTER TABLE usage_monthly DROP CONSTRAINT usage_monthly_endpoint_valid,
    ADD CONSTRAINT usage_monthly_endpoint_valid CHECK (
        endpoint IN ('responses','responses.compact','chat.completions',
                     'models','alpha.search',
                     'images.generations','images.edits',
                     'gemini.generateContent','gemini.streamGenerateContent',
                     'messages','messages.count_tokens'));
