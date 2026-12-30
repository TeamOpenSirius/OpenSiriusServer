CREATE TABLE event_user_states (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    event_master_id bigint NOT NULL,
    event_type integer NOT NULL,
    phase integer NOT NULL DEFAULT 0,
    points bigint NOT NULL DEFAULT 0,
    rank_score bigint NOT NULL DEFAULT 0,
    read_tips boolean NOT NULL DEFAULT false,
    login_days integer NOT NULL DEFAULT 0 CHECK (login_days >= 0),
    points_updated_at bigint,
    state_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    started_at bigint,
    completed_at bigint,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    camp_type integer NOT NULL DEFAULT 0 CHECK (camp_type BETWEEN 0 AND 2),
    camp_support_point bigint NOT NULL DEFAULT 0 CHECK (camp_support_point >= 0),
    PRIMARY KEY (user_id, event_type, event_master_id)
);

CREATE INDEX idx_event_user_states_event
    ON event_user_states(event_type, event_master_id, rank_score DESC);
CREATE INDEX idx_event_user_states_camp_ranking
    ON event_user_states(event_type, event_master_id, camp_support_point DESC, updated_at, user_id);
CREATE INDEX idx_event_user_states_near_ranking
    ON event_user_states(event_type, event_master_id, points DESC, updated_at, user_id);

CREATE TABLE event_progress_entries (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    event_master_id bigint NOT NULL,
    progress_type integer NOT NULL,
    progress_master_id bigint NOT NULL DEFAULT 0,
    value bigint NOT NULL DEFAULT 0,
    status integer NOT NULL DEFAULT 0,
    state_json jsonb,
    updated_at bigint NOT NULL,
    PRIMARY KEY (user_id, event_master_id, progress_type, progress_master_id)
);

CREATE TABLE event_final_settlements (
    event_master_id bigint NOT NULL,
    reward_kind text NOT NULL,
    event_ended_at bigint NOT NULL,
    settled_at bigint NOT NULL,
    participant_count integer NOT NULL CHECK (participant_count >= 0),
    reward_recipient_count integer NOT NULL CHECK (reward_recipient_count >= 0),
    inbox_count integer NOT NULL CHECK (inbox_count >= 0),
    metadata_json jsonb,
    PRIMARY KEY (event_master_id, reward_kind)
);

CREATE TABLE event_final_reward_grants (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    event_master_id bigint NOT NULL,
    reward_kind text NOT NULL,
    reward_master_id bigint NOT NULL,
    rank integer NOT NULL CHECK (rank > 0),
    score bigint NOT NULL CHECK (score >= 0),
    context_value bigint NOT NULL DEFAULT 0,
    inbox_count integer NOT NULL CHECK (inbox_count > 0),
    granted_at bigint NOT NULL,
    PRIMARY KEY (user_id, event_master_id, reward_kind, reward_master_id)
);
CREATE INDEX idx_event_final_reward_grants_event
    ON event_final_reward_grants(event_master_id, reward_kind, rank, user_id);

CREATE TABLE event_camp_total_snapshots (
    event_master_id bigint PRIMARY KEY,
    camp1_total_point bigint NOT NULL CHECK (camp1_total_point >= 0),
    camp2_total_point bigint NOT NULL CHECK (camp2_total_point >= 0),
    observed_at bigint NOT NULL,
    source text NOT NULL
);
