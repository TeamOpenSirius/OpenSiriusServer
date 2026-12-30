CREATE TABLE event_reward_claims (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    event_master_id bigint NOT NULL,
    reward_type integer NOT NULL,
    reward_master_id bigint NOT NULL,
    claimed_at bigint NOT NULL,
    PRIMARY KEY (user_id, event_master_id, reward_type, reward_master_id)
);

CREATE TABLE event_box_gacha_states (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    event_master_id bigint NOT NULL,
    box_index integer NOT NULL DEFAULT 1,
    draw_count integer NOT NULL DEFAULT 0,
    remaining_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at bigint NOT NULL,
    PRIMARY KEY (user_id, event_master_id)
);

CREATE TABLE trial_party_event_stage_parties (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL,
    trial_party_event_stage_master_id bigint NOT NULL,
    leader_position integer NOT NULL,
    created_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (user_id, trial_party_event_stage_master_id)
);

CREATE TABLE trial_party_event_stage_party_slots (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    party_protocol_object_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    position integer NOT NULL,
    trial_party_character_master_id bigint NOT NULL,
    trial_party_poster_master_id bigint,
    trial_party_accessory_master_id bigint,
    created_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (user_id, party_protocol_object_id, position)
);
