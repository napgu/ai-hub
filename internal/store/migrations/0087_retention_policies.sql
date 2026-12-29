-- Existing manual jobs keep their original scope and UTC cutoff. Only one
-- job may hold the worker (the 0013 pending/running index). Queued jobs and
-- retry delays leave it free for other categories.
ALTER TABLE information_cleanup_jobs
    DROP CONSTRAINT information_cleanup_jobs_status_check,
    ADD COLUMN category TEXT NOT NULL DEFAULT 'all'
        CHECK (category IN ('all','runtime','consumption','summaries','finance')),
    ADD COLUMN automatic BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN batch_count INTEGER NOT NULL DEFAULT 0 CHECK (batch_count >= 0),
    ADD COLUMN failure_count INTEGER NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    ADD COLUMN retry_at TIMESTAMPTZ,
    ADD CONSTRAINT information_cleanup_jobs_status_check
        CHECK (status IN ('queued','pending','running','paused','completed','superseded')),
    ADD CONSTRAINT information_cleanup_jobs_retry_check
        CHECK (retry_at IS NULL OR status = 'paused'),
    ADD CONSTRAINT information_cleanup_jobs_queue_check
        CHECK (status <> 'queued' OR (automatic AND batch_count = 0));
CREATE UNIQUE INDEX information_cleanup_unfinished_category
    ON information_cleanup_jobs(category) WHERE status NOT IN ('completed','superseded');

CREATE TABLE information_retention_policies (
    category TEXT PRIMARY KEY CHECK (category IN ('runtime','consumption','summaries','finance')),
    retention_days INTEGER NOT NULL CHECK (retention_days BETWEEN 1 AND 36500),
    enabled BOOLEAN NOT NULL DEFAULT true
);
INSERT INTO information_retention_policies(category, retention_days)
    VALUES ('runtime',30), ('consumption',60), ('summaries',180), ('finance',180);

CREATE TABLE information_retention_settings (
    singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    run_time TEXT NOT NULL CHECK (run_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    next_run_at TIMESTAMPTZ NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0)
);
-- An upgrade never backfills runs. Even when installed after 04:00 Beijing
-- time, the first automatic cleanup waits for the next 04:00.
INSERT INTO information_retention_settings(run_time, next_run_at)
SELECT '04:00', (date_trunc('day', local_now) + interval '4 hours'
    + CASE WHEN local_now::time >= time '04:00' THEN interval '1 day' ELSE interval '0 days' END)
    AT TIME ZONE 'Asia/Shanghai'
FROM (SELECT now() AT TIME ZONE 'Asia/Shanghai' AS local_now) t;
