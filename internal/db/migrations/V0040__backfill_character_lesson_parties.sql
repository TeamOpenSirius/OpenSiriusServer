WITH representative_characters AS (
    SELECT
        user_id,
        character_base_master_id,
        MIN(id) AS character_instance_id
    FROM character_instances
    WHERE character_base_master_id IS NOT NULL
    GROUP BY user_id, character_base_master_id
), migration_time AS (
    SELECT (extract(epoch FROM clock_timestamp()) * 1000)::bigint AS now_ms
)
INSERT INTO user_character_lessons (
    user_id,
    character_base_master_id,
    best_score,
    leader_position,
    reward_received_high_score,
    created_at,
    updated_at,
    revision
)
SELECT
    representative.user_id,
    representative.character_base_master_id,
    0,
    0,
    0,
    migration_time.now_ms,
    migration_time.now_ms,
    1
FROM representative_characters AS representative
CROSS JOIN migration_time
ON CONFLICT (user_id, character_base_master_id) DO NOTHING;

WITH representative_characters AS (
    SELECT
        user_id,
        character_base_master_id,
        MIN(id) AS character_instance_id
    FROM character_instances
    WHERE character_base_master_id IS NOT NULL
    GROUP BY user_id, character_base_master_id
), migration_time AS (
    SELECT (extract(epoch FROM clock_timestamp()) * 1000)::bigint AS now_ms
)
INSERT INTO user_character_lesson_slots (
    user_id,
    character_base_master_id,
    position,
    character_instance_id,
    updated_at
)
SELECT
    lesson.user_id,
    lesson.character_base_master_id,
    position.value,
    CASE
        WHEN position.value = 1 THEN representative.character_instance_id
        ELSE NULL
    END,
    migration_time.now_ms
FROM user_character_lessons AS lesson
CROSS JOIN generate_series(1, 5) AS position(value)
CROSS JOIN migration_time
LEFT JOIN representative_characters AS representative
    ON representative.user_id = lesson.user_id
   AND representative.character_base_master_id = lesson.character_base_master_id
ON CONFLICT (user_id, character_base_master_id, position) DO NOTHING;
