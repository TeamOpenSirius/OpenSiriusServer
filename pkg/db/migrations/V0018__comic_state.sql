CREATE TABLE comic_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    comic_episode_master_id bigint NOT NULL,
    unlocked_at bigint NOT NULL,
    read_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, comic_episode_master_id)
);

CREATE TRIGGER trg_comic_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON comic_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
