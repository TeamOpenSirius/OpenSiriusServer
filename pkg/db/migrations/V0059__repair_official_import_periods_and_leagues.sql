-- Older official-import builds stored every mission under the permanent period.
-- Rebuild only the categories whose private-server behavior is period-sensitive.
CREATE TEMP TABLE official_import_mission_period_repairs ON COMMIT DROP AS
SELECT
    progress.user_id,
    progress.mission_master_id,
    progress.period_key AS source_key,
    CASE document.payload::jsonb->>'MissionCategory'
        WHEN 'Daily' THEN 'daily:' || to_char(
            (to_timestamp(imported.last_imported_at / 1000.0) AT TIME ZONE 'Asia/Tokyo' - interval '5 hours')::date,
            'YYYY-MM-DD')
        WHEN 'Weekly' THEN 'weekly:' || to_char(
            date_trunc(
                'week',
                to_timestamp(imported.last_imported_at / 1000.0) AT TIME ZONE 'Asia/Tokyo' - interval '5 hours')::date,
            'YYYY-MM-DD')
        WHEN 'Limit' THEN CASE
            WHEN nullif(document.payload::jsonb->>'ComebackCampaignMasterId', '')::bigint > 0
                THEN 'comeback:' || (document.payload::jsonb->>'ComebackCampaignMasterId')
            ELSE 'limit:' || progress.mission_master_id::text || ':' || coalesce(
                to_char(
                    (document.payload::jsonb->>'StartDate')::timestamptz AT TIME ZONE 'UTC',
                    'YYYYMMDDHH24MISS'),
                'unknown')
        END
    END AS target_key
FROM mission_progress AS progress
INNER JOIN official_user_imports AS imported
    ON imported.account_id = progress.user_id
INNER JOIN master_data_documents AS document
    ON document.entity_type = 'Sirius.MasterIndexer.Models.Entities.MissionMasterEntity'
   AND document.master_id = progress.mission_master_id
WHERE progress.period_key = 'permanent'
  AND document.payload::jsonb->>'MissionCategory' IN ('Daily', 'Weekly', 'Limit');

-- Prefer an already-correct row if one exists, then move all remaining legacy rows.
DELETE FROM mission_progress AS progress
USING official_import_mission_period_repairs AS repair
WHERE progress.user_id = repair.user_id
  AND progress.mission_master_id = repair.mission_master_id
  AND progress.period_key = repair.source_key
  AND EXISTS (
      SELECT 1
      FROM mission_progress AS existing
      WHERE existing.user_id = repair.user_id
        AND existing.mission_master_id = repair.mission_master_id
        AND existing.period_key = repair.target_key
  );

UPDATE mission_progress AS progress
SET period_key = repair.target_key
FROM official_import_mission_period_repairs AS repair
WHERE progress.user_id = repair.user_id
  AND progress.mission_master_id = repair.mission_master_id
  AND progress.period_key = repair.source_key;

-- Official Live objects are keyed by LiveMasterId; older imports discarded the
-- corresponding master difficulty and wrote zero. Restore it so a later Finish
-- updates the imported row instead of creating a duplicate performance row.
CREATE TEMP TABLE official_import_live_difficulty_repairs ON COMMIT DROP AS
SELECT
    source.user_id,
    source.live_master_id,
    CASE lower(document.payload::jsonb->>'Difficulty')
        WHEN 'normal' THEN 1
        WHEN 'hard' THEN 2
        WHEN 'extra' THEN 3
        WHEN 'stella' THEN 4
        WHEN 'olivier' THEN 5
        ELSE 0
    END AS target_difficulty
FROM live_stage_states AS source
INNER JOIN official_user_imports AS imported
    ON imported.account_id = source.user_id
INNER JOIN master_data_documents AS document
    ON document.entity_type = 'Sirius.MasterIndexer.Models.Entities.LiveMasterEntity'
   AND document.master_id = source.live_master_id
WHERE source.difficulty = 0;

-- This merge makes the repair safe even if the account managed to persist a
-- private play for the same chart before this migration was deployed.
UPDATE live_stage_states AS target
SET
    clear_count = target.clear_count + source.clear_count,
    best_score = greatest(target.best_score, source.best_score),
    best_combo = greatest(target.best_combo, source.best_combo),
    full_combo = target.full_combo OR source.full_combo,
    all_perfect = target.all_perfect OR source.all_perfect,
    first_cleared_at = CASE
        WHEN target.first_cleared_at IS NULL THEN source.first_cleared_at
        WHEN source.first_cleared_at IS NULL THEN target.first_cleared_at
        ELSE least(target.first_cleared_at, source.first_cleared_at)
    END,
    last_played_at = greatest(target.last_played_at, source.last_played_at),
    play_count = target.play_count + source.play_count,
    best_achievement_rate = greatest(target.best_achievement_rate, source.best_achievement_rate),
    best_notation_rate = greatest(target.best_notation_rate, source.best_notation_rate),
    best_live_rate = greatest(target.best_live_rate, source.best_live_rate, source.best_notation_rate),
    rate_grade = greatest(target.rate_grade, source.rate_grade),
    clear_lamp = greatest(target.clear_lamp, source.clear_lamp),
    status = greatest(target.status, source.status),
    protocol_object_id = CASE
        WHEN source.protocol_object_id > 0 THEN source.protocol_object_id
        ELSE target.protocol_object_id
    END,
    updated_at = greatest(target.updated_at, source.updated_at),
    revision = target.revision + 1
FROM official_import_live_difficulty_repairs AS repair
INNER JOIN live_stage_states AS source
    ON source.user_id = repair.user_id
   AND source.live_master_id = repair.live_master_id
   AND source.difficulty = 0
WHERE repair.target_difficulty > 0
  AND target.user_id = repair.user_id
  AND target.live_master_id = repair.live_master_id
  AND target.difficulty = repair.target_difficulty;

DELETE FROM live_stage_states AS source
USING official_import_live_difficulty_repairs AS repair
WHERE repair.target_difficulty > 0
  AND source.user_id = repair.user_id
  AND source.live_master_id = repair.live_master_id
  AND source.difficulty = 0
  AND EXISTS (
      SELECT 1
      FROM live_stage_states AS target
      WHERE target.user_id = repair.user_id
        AND target.live_master_id = repair.live_master_id
        AND target.difficulty = repair.target_difficulty
  );

UPDATE live_stage_states AS source
SET
    difficulty = repair.target_difficulty,
    best_live_rate = greatest(source.best_live_rate, source.best_notation_rate)
FROM official_import_live_difficulty_repairs AS repair
WHERE repair.target_difficulty > 0
  AND source.user_id = repair.user_id
  AND source.live_master_id = repair.live_master_id
  AND source.difficulty = 0;

-- Isolate official groups by their protocol group id. The old constant season key
-- made unrelated imported groups compete for the same relational unique key.
UPDATE league_groups
SET season_key = 'official-import:' || id::text
WHERE season_key = 'official-import';

UPDATE league_states
SET season_key = 'official-import:' || group_id::text
WHERE season_key = 'official-import';
