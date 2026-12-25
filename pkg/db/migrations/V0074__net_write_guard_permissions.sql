-- V0073 attached this guard to ordinary account writes, including account erasure.
-- Those writers need not have direct access to the ownership projection. Run the
-- fixed trigger as its owner, with a pinned path that cannot resolve caller-owned
-- temporary tables. Keep the original V0073 migration and its checksum unchanged.
DO $block$
DECLARE schema_name text := current_schema();
BEGIN
    EXECUTE format(
        'ALTER FUNCTION %I.net_game_write_guard() SECURITY DEFINER', schema_name);
    EXECUTE format(
        'ALTER FUNCTION %I.net_game_write_guard() SET search_path = pg_catalog, %I, pg_temp',
        schema_name, schema_name);
END $block$;
