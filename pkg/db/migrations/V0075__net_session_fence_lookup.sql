-- Session validation needs the fence flag, not direct access to the ownership table.
-- Keep runtime table privileges unchanged, and bind the lookup to the real schema.
DO $block$
DECLARE schema_name text := current_schema();
BEGIN
    EXECUTE format($sql$
        CREATE OR REPLACE FUNCTION %1$I.net_game_is_fenced(p_account_id bigint)
        RETURNS boolean
        LANGUAGE sql STABLE SECURITY DEFINER
        SET search_path = pg_catalog, %1$I, pg_temp
        AS $fn$
            SELECT EXISTS (
                SELECT 1 FROM %1$I.net_game_ownership
                WHERE account_id = p_account_id AND fence_operation IS NOT NULL
            )
        $fn$
    $sql$, schema_name);
END $block$;
