CREATE TABLE user_tutorial_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    tutorial_key text NOT NULL,
    step integer NOT NULL DEFAULT 1 CHECK(step >= 0),
    completed boolean NOT NULL DEFAULT false,
    updated_at bigint NOT NULL,
    PRIMARY KEY(user_id, tutorial_key)
);
CREATE TRIGGER trg_user_tutorial_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_tutorial_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
