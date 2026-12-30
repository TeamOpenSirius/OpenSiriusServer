CREATE TABLE social_friendships(
    lower_user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    higher_user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    status integer NOT NULL,
    requested_by_user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    created_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    PRIMARY KEY(lower_user_id, higher_user_id),
    CHECK(lower_user_id < higher_user_id),
    CHECK(requested_by_user_id IN (lower_user_id, higher_user_id))
);

CREATE INDEX idx_social_friendships_high
    ON social_friendships(higher_user_id, status);

CREATE TABLE social_blocks(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    blocked_user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    created_at bigint NOT NULL,
    PRIMARY KEY(user_id, blocked_user_id),
    CHECK(user_id <> blocked_user_id)
);

CREATE TABLE social_friend_favorites(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    friend_user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    created_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    PRIMARY KEY(user_id, friend_user_id),
    CHECK(user_id <> friend_user_id)
);

CREATE INDEX idx_social_friend_favorites_friend
    ON social_friend_favorites(friend_user_id, user_id);

CREATE FUNCTION bump_social_pair_state_revision() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    first_user_id bigint;
    second_user_id bigint;
BEGIN
    IF TG_TABLE_NAME = 'social_friendships' THEN
        first_user_id := CASE WHEN TG_OP = 'DELETE' THEN OLD.lower_user_id ELSE NEW.lower_user_id END;
        second_user_id := CASE WHEN TG_OP = 'DELETE' THEN OLD.higher_user_id ELSE NEW.higher_user_id END;
    ELSE
        first_user_id := CASE WHEN TG_OP = 'DELETE' THEN OLD.user_id ELSE NEW.user_id END;
        second_user_id := CASE WHEN TG_OP = 'DELETE' THEN OLD.blocked_user_id ELSE NEW.blocked_user_id END;
    END IF;

    UPDATE user_state_revisions
    SET revision = revision + 1,
        updated_at = floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint
    WHERE user_id IN (first_user_id, second_user_id);
    RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END;
$$;

CREATE TRIGGER trg_social_friendships_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON social_friendships
FOR EACH ROW EXECUTE FUNCTION bump_social_pair_state_revision();

CREATE TRIGGER trg_social_blocks_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON social_blocks
FOR EACH ROW EXECUTE FUNCTION bump_social_pair_state_revision();

CREATE TRIGGER trg_social_friend_favorites_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON social_friend_favorites
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
