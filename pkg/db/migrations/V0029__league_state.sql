CREATE TABLE league_user_basics (
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    current_class_type integer NOT NULL DEFAULT 1,
    best_class_type integer NOT NULL DEFAULT 0,
    star_enroll_count integer NOT NULL DEFAULT 0,
    dai_star_enroll_count integer NOT NULL DEFAULT 0,
    last_joined_league_season_master_id bigint,
    created_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1
);

CREATE TABLE league_groups (
    id bigint PRIMARY KEY,
    league_master_id bigint NOT NULL,
    season_key text NOT NULL,
    class_type integer NOT NULL,
    group_number integer NOT NULL,
    capacity integer NOT NULL CHECK (capacity > 0),
    created_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    UNIQUE (league_master_id, season_key, class_type, group_number)
);

CREATE TABLE league_states (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    league_master_id bigint NOT NULL,
    league_season_master_id bigint NOT NULL,
    season_key text NOT NULL,
    class_type integer NOT NULL,
    group_id bigint NOT NULL REFERENCES league_groups(id),
    group_number integer NOT NULL,
    score bigint NOT NULL DEFAULT 0,
    play_count integer NOT NULL DEFAULT 0,
    best_score bigint,
    participated_at bigint,
    rank integer,
    state_json jsonb,
    enrolled_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (user_id, league_master_id)
);
CREATE INDEX idx_league_states_group_ranking
    ON league_states(league_master_id, group_id, best_score DESC NULLS LAST, participated_at, user_id);

CREATE TABLE league_history_states (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    league_master_id bigint NOT NULL,
    league_season_master_id bigint NOT NULL,
    class_type integer NOT NULL,
    history_count integer NOT NULL,
    is_played boolean NOT NULL,
    class_change_type integer NOT NULL,
    group_rank integer NOT NULL,
    global_rank integer NOT NULL,
    all_class_global_rank integer NOT NULL,
    is_first_time_enrolled_class boolean NOT NULL,
    reward_received_at bigint,
    finalized_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (user_id, league_master_id)
);
