CREATE TABLE song_chart_statistics (
    id text PRIMARY KEY,
    resource_key text NOT NULL,
    difficulty integer NOT NULL CHECK (difficulty BETWEEN 1 AND 5),
    resource_version text NOT NULL,
    counter_rules_version text NOT NULL,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'working', 'ready', 'error')),
    combo_count bigint NULL CHECK (combo_count >= 0),
    note_counts_json jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(note_counts_json) = 'array'),
    source_url text NULL,
    content_hash text NULL,
    error_code text NULL,
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease_token uuid NULL,
    lease_until bigint NULL,
    next_attempt_at bigint NOT NULL DEFAULT 0,
    last_requested_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    CHECK (status <> 'ready' OR (combo_count IS NOT NULL AND content_hash ~ '^[0-9a-fA-F]{64}$'
        AND content_hash IS NOT NULL AND source_url IS NOT NULL AND revision > 0 AND error_code IS NULL)),
    CHECK (status = 'ready' OR (combo_count IS NULL AND note_counts_json = '[]'::jsonb)),
    CHECK ((status = 'working' AND lease_token IS NOT NULL AND lease_until IS NOT NULL)
        OR (status <> 'working' AND lease_token IS NULL AND lease_until IS NULL))
);
CREATE INDEX ix_song_chart_statistics_claim ON song_chart_statistics(resource_version, counter_rules_version, next_attempt_at);
CREATE INDEX ix_song_chart_statistics_retention ON song_chart_statistics(last_requested_at);
