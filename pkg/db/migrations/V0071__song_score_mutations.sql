-- Existing V0068/V0069 song migrations retain their full basenames and checksums.
ALTER TABLE song_explorer_coverage ADD COLUMN local_history_partial boolean NOT NULL DEFAULT false;
-- An explicit best edit establishes a durable history boundary: maintenance must
-- never resurrect a pre-edit maximum. Official re-import remains independent.
CREATE TABLE song_chart_local_boundaries (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    chart_id bigint NOT NULL CHECK (chart_id > 0),
    after_result_id bigint NOT NULL CHECK (after_result_id >= 0),
    achievement double precision NULL CHECK (achievement >= 0 AND achievement <= 101),
    rate double precision NULL CHECK (rate >= 0 AND rate < 'Infinity'::float8),
    clear_lamp integer NULL CHECK (clear_lamp BETWEEN 0 AND 9),
    updated_at bigint NOT NULL,
    PRIMARY KEY(user_id, chart_id)
);

-- A per-chart generation invalidates distribution snapshots across instances,
-- including snapshots created concurrently with an administrative correction.
CREATE TABLE song_chart_revisions (
    kind text NOT NULL CHECK (kind IN ('live', 'another')),
    chart_id bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(kind, chart_id)
);

CREATE FUNCTION bump_song_chart_revision() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE chart_kind text; chart bigint;
BEGIN
    IF TG_TABLE_NAME = 'sp_rate_states' THEN
        chart_kind := 'live'; chart := COALESCE(NEW.live_master_id, OLD.live_master_id);
    ELSE
        chart_kind := COALESCE(NEW.kind, OLD.kind); chart := COALESCE(NEW.chart_id, OLD.chart_id);
    END IF;
    INSERT INTO song_chart_revisions(kind, chart_id, revision) VALUES (chart_kind, chart, 1)
    ON CONFLICT(kind, chart_id) DO UPDATE SET revision = song_chart_revisions.revision + 1;
    RETURN NULL;
END;
$$;
CREATE TRIGGER song_chart_distribution_revision AFTER INSERT OR UPDATE OR DELETE ON song_chart_progress
    FOR EACH ROW EXECUTE FUNCTION bump_song_chart_revision();
CREATE TRIGGER song_star_distribution_revision AFTER INSERT OR UPDATE OR DELETE ON sp_rate_states
    FOR EACH ROW EXECUTE FUNCTION bump_song_chart_revision();
