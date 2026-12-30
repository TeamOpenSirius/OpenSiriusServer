CREATE TABLE user_trophies (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL,
    trophy_master_id bigint NOT NULL,
    trophy_group_master_id bigint NOT NULL,
    current_order integer NOT NULL DEFAULT 0,
    acquired_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    PRIMARY KEY (user_id, trophy_master_id),
    UNIQUE (user_id, protocol_object_id)
);

CREATE INDEX idx_user_trophies_user ON user_trophies(user_id, trophy_master_id);

CREATE TRIGGER trg_user_trophies_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_trophies
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
