CREATE TABLE user_roulette_states (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    roulette_master_id bigint NOT NULL,
    roll_count bigint NOT NULL DEFAULT 0 CHECK (roll_count >= 0),
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    PRIMARY KEY (user_id, roulette_master_id)
);

CREATE INDEX idx_user_roulette_states_user ON user_roulette_states(user_id, roulette_master_id);

CREATE TRIGGER trg_user_roulette_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_roulette_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
