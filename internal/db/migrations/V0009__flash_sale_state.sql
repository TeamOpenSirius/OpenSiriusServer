CREATE TABLE user_flash_sale_stage_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    flash_sale_stage_master_id bigint NOT NULL,
    is_completed boolean NOT NULL DEFAULT false,
    read_at bigint,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0),
    PRIMARY KEY(user_id, flash_sale_stage_master_id)
);

CREATE TRIGGER trg_user_flash_sale_stage_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_flash_sale_stage_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
