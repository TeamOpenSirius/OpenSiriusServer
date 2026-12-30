CREATE TABLE IF NOT EXISTS net_game_ownership (
    account_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    net_user_id bigint NOT NULL,
    epoch bigint NOT NULL CHECK (epoch >= 0),
    fence_operation uuid NULL,
    last_operation uuid NULL
);

-- All account-scoped database writes share the same transaction lock as a migration fence.
-- This includes background imports/mail and realtime writes, not only authenticated HTTP.
CREATE OR REPLACE FUNCTION net_game_write_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
DECLARE account_value bigint; old_account_value bigint; document jsonb; column_name text;
BEGIN
    IF NOT pg_try_advisory_xact_lock_shared(hashtextextended('net-game-writes', 0))
    THEN RAISE EXCEPTION 'net_migration_barrier_busy' USING ERRCODE = '55000'; END IF;
    document := CASE WHEN TG_OP = 'DELETE' THEN to_jsonb(OLD) ELSE to_jsonb(NEW) END;
    FOREACH column_name IN ARRAY TG_ARGV LOOP
        account_value := (document ->> column_name)::bigint;
        old_account_value := CASE WHEN TG_OP = 'UPDATE' THEN (to_jsonb(OLD) ->> column_name)::bigint ELSE NULL END;
        IF EXISTS (SELECT 1 FROM net_game_ownership WHERE account_id IN (account_value, old_account_value) AND fence_operation IS NOT NULL)
           AND NOT (TG_TABLE_NAME = 'auth_sessions' AND TG_OP = 'UPDATE' AND document->>'revoked_at' IS NOT NULL)
        THEN RAISE EXCEPTION 'net_account_migrating' USING ERRCODE = '55000'; END IF;
    END LOOP;
    IF TG_TABLE_NAME = 'auth_sessions' AND TG_OP = 'INSERT' AND EXISTS (
        SELECT 1 FROM net_game_ownership o WHERE o.account_id = (document->>'account_id')::bigint AND o.epoch > 0
        AND ((document->'metadata_json'->'NetIdentity'->>'NetId')::bigint IS DISTINCT FROM o.net_user_id
             OR (document->'metadata_json'->'NetIdentity'->>'OwnershipEpoch')::bigint IS DISTINCT FROM o.epoch)
        AND COALESCE((document->'metadata_json'->'NetIdentity'->>'Admin')::boolean, false) = false)
    THEN RAISE EXCEPTION 'net_identity_stale' USING ERRCODE = '55000'; END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $fn$;

DO $block$
DECLARE target record;
BEGIN
    FOR target IN
        SELECT c.conrelid::regclass AS tab, string_agg(DISTINCT quote_literal(a.attname), ', ' ORDER BY quote_literal(a.attname)) AS args
        FROM pg_constraint c JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
        WHERE c.contype = 'f' AND c.confrelid = 'auth_accounts'::regclass AND cardinality(c.conkey) = 1
          AND c.conrelid <> 'net_game_ownership'::regclass
        GROUP BY c.conrelid
    LOOP
        EXECUTE format('DROP TRIGGER IF EXISTS net_game_write_guard ON %s', target.tab);
        EXECUTE format('CREATE TRIGGER net_game_write_guard BEFORE INSERT OR UPDATE OR DELETE ON %s FOR EACH ROW EXECUTE FUNCTION net_game_write_guard(%s)', target.tab, target.args);
    END LOOP;
END $block$;

CREATE TRIGGER net_game_write_guard BEFORE INSERT OR UPDATE OR DELETE ON auth_accounts
FOR EACH ROW EXECUTE FUNCTION net_game_write_guard('id');

-- These realtime tables intentionally do not use auth_accounts foreign keys.
DROP TRIGGER IF EXISTS net_game_write_guard ON realtime_multi_live_invitations;
CREATE TRIGGER net_game_write_guard BEFORE INSERT OR UPDATE OR DELETE ON realtime_multi_live_invitations
FOR EACH ROW EXECUTE FUNCTION net_game_write_guard('recipient_account_id', 'sender_account_id');
DROP TRIGGER IF EXISTS net_game_write_guard ON realtime_multi_live_restrictions;
CREATE TRIGGER net_game_write_guard BEFORE INSERT OR UPDATE OR DELETE ON realtime_multi_live_restrictions
FOR EACH ROW EXECUTE FUNCTION net_game_write_guard('account_id');
DROP TRIGGER IF EXISTS net_game_write_guard ON realtime_multi_live_match_members;
CREATE TRIGGER net_game_write_guard BEFORE INSERT OR UPDATE OR DELETE ON realtime_multi_live_match_members
FOR EACH ROW EXECUTE FUNCTION net_game_write_guard('account_id');
DROP TRIGGER IF EXISTS net_game_write_guard ON realtime_multi_live_matches;
CREATE TRIGGER net_game_write_guard BEFORE INSERT OR UPDATE OR DELETE ON realtime_multi_live_matches
FOR EACH ROW EXECUTE FUNCTION net_game_write_guard('host_account_id');
DROP TRIGGER IF EXISTS net_game_write_guard ON realtime_presence_connections;
CREATE TRIGGER net_game_write_guard BEFORE INSERT OR UPDATE ON realtime_presence_connections
FOR EACH ROW EXECUTE FUNCTION net_game_write_guard('account_id');
