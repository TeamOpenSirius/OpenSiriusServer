CREATE TABLE IF NOT EXISTS story_episode_states (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    episode_master_id bigint NOT NULL,
    status integer NOT NULL DEFAULT 0 CHECK (status BETWEEN 0 AND 2),
    last_section integer NOT NULL DEFAULT 0 CHECK (last_section >= 0),
    has_read_all boolean NOT NULL DEFAULT false,
    first_read_at bigint,
    completed_at bigint,
    reward_claimed_at bigint,
    read_all_at bigint,
    read_all_reward_claimed_at bigint,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    PRIMARY KEY (user_id, episode_master_id)
);

CREATE INDEX IF NOT EXISTS ix_story_episode_states_user_status
    ON story_episode_states(user_id, status);
