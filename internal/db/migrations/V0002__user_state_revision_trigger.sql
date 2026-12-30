CREATE FUNCTION bump_user_state_revision() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    target_user_id bigint;
BEGIN
    target_user_id := CASE WHEN TG_OP = 'DELETE' THEN OLD.user_id ELSE NEW.user_id END;
    UPDATE user_state_revisions
    SET revision = revision + 1,
        updated_at = floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint
    WHERE user_id = target_user_id;
    RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END;
$$;

CREATE TRIGGER trg_user_profiles_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_profiles
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
