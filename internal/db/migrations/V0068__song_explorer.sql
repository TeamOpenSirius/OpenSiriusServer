-- No historical stage best is a trusted official baseline. Old account coverage stays unknown.
CREATE TABLE song_explorer_epoch (
    id integer PRIMARY KEY CHECK (id = 1),
    started_at bigint NOT NULL
);
INSERT INTO song_explorer_epoch VALUES (1, (extract(epoch FROM clock_timestamp()) * 1000)::bigint);

CREATE TABLE song_chart_progress (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('live', 'another')),
    chart_id bigint NOT NULL CHECK (chart_id > 0),
    source text NOT NULL CHECK (source IN ('local', 'official')),
    achievement double precision NULL CHECK (achievement >= 0 AND achievement < 'Infinity'::float8),
    rate double precision NULL CHECK (rate >= 0 AND rate < 'Infinity'::float8),
    clear_lamp integer NULL CHECK (clear_lamp BETWEEN 0 AND 9),
    seen_ineligible boolean NOT NULL DEFAULT false,
    updated_at bigint NOT NULL,
    PRIMARY KEY (user_id, kind, chart_id, source)
);
CREATE INDEX ix_song_chart_progress_chart ON song_chart_progress(kind, chart_id, user_id);

CREATE TABLE song_explorer_coverage (
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    official_complete boolean NOT NULL DEFAULT false,
    official_sha256 text NULL,
    revision bigint NOT NULL DEFAULT 1
);

-- A transactional revision, not a timestamp, invalidates list continuations.
CREATE FUNCTION bump_song_explorer_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM auth_accounts WHERE id = COALESCE(NEW.user_id, OLD.user_id)) THEN
        RETURN NULL; -- account cascade deletion
    END IF;
    INSERT INTO song_explorer_coverage(user_id, revision)
    VALUES (COALESCE(NEW.user_id, OLD.user_id), 1)
    ON CONFLICT(user_id) DO UPDATE SET revision = song_explorer_coverage.revision + 1;
    RETURN NULL;
END;
$$;
CREATE TRIGGER song_chart_progress_revision AFTER INSERT OR UPDATE OR DELETE ON song_chart_progress
    FOR EACH ROW EXECUTE FUNCTION bump_song_explorer_revision();
-- Counts and stars come from their existing authoritative stores; version those too.
CREATE TRIGGER song_explorer_count_revision AFTER INSERT OR UPDATE OR DELETE ON live_stage_states
    FOR EACH ROW EXECUTE FUNCTION bump_song_explorer_revision();
CREATE TRIGGER song_explorer_star_revision AFTER INSERT OR UPDATE OR DELETE ON sp_rate_states
    FOR EACH ROW EXECUTE FUNCTION bump_song_explorer_revision();

CREATE TABLE song_explorer_snapshots (
    id uuid PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    chart_key text NOT NULL,
    catalog_version text NOT NULL,
    score_version text NOT NULL,
    created_at bigint NOT NULL,
    expires_at bigint NOT NULL,
    payload jsonb NOT NULL CHECK (octet_length(payload::text) <= 2097152)
);
CREATE INDEX ix_song_explorer_snapshots_expiry ON song_explorer_snapshots(expires_at);
