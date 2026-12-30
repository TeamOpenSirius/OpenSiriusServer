CREATE TABLE costume_favorites(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    costume_master_id bigint NOT NULL,
    character_base_master_id bigint NOT NULL,
    updated_at bigint NOT NULL,
    PRIMARY KEY(user_id, costume_master_id, character_base_master_id)
);

CREATE TABLE favorite_stamps(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    stamp_master_id bigint NOT NULL,
    ordinal integer NOT NULL CHECK(ordinal > 0),
    updated_at bigint NOT NULL,
    PRIMARY KEY(user_id, stamp_master_id),
    UNIQUE(user_id, ordinal)
);

CREATE TRIGGER trg_costume_favorites_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON costume_favorites
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();

CREATE TRIGGER trg_favorite_stamps_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON favorite_stamps
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
