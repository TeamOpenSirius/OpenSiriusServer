CREATE TABLE another_notation_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    another_notation_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    clear_lamp integer NOT NULL,
    rate_grade integer NOT NULL,
    achievement_rate numeric NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, another_notation_master_id)
);
CREATE TABLE bonus_live_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    bonus_live_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    cleared_stage_order integer NOT NULL,
    read_tips boolean NOT NULL,
    daily_clear_times integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, bonus_live_master_id)
);
CREATE TABLE bonus_live_stage_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    bonus_live_stage_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    clear_times integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, bonus_live_stage_master_id)
);
CREATE TABLE concert_stage_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    concert_stage_master_id bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, concert_stage_master_id)
);
CREATE TABLE live_achievement_summaries(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL,
    olivier_released_count integer NOT NULL,
    olivier_cleared_level integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1
);
CREATE TABLE sp_rate_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    live_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    point integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, live_master_id)
);
CREATE TABLE friend_invitation_mission_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    mission_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    mission_stage_master_id bigint NOT NULL,
    current_count integer NOT NULL,
    is_cleared boolean NOT NULL,
    is_reward_received boolean NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, mission_master_id)
);
CREATE TABLE lottery_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    lottery_master_id bigint NOT NULL,
    results_message_pack bytea NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, lottery_master_id)
);
CREATE TABLE multi_room_basic_states(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL,
    owner_multi_room_id text NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1
);
CREATE TABLE subscription_pass_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    pass_kind integer NOT NULL,
    protocol_object_id bigint NOT NULL,
    star_pass_type integer NOT NULL,
    total_purchased_count integer NOT NULL,
    valid_until bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, pass_kind, protocol_object_id)
);
CREATE TABLE triple_cast_history_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    triple_cast_master_id bigint NOT NULL,
    class_type integer NOT NULL,
    history_count integer NOT NULL,
    is_sended_reward boolean NOT NULL,
    is_played boolean NOT NULL,
    class_change_type integer NOT NULL,
    group_rank integer NOT NULL,
    global_rank integer NOT NULL,
    all_class_global_rank integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, triple_cast_master_id)
);
CREATE TABLE circle_event_mission_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    mission_master_id bigint NOT NULL,
    current_count bigint NOT NULL,
    is_active boolean NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, mission_master_id)
);
CREATE TABLE dugong_run_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    course_group_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    cleared_course_ids_message_pack bytea NOT NULL,
    no_mistake_course_ids_message_pack bytea NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, course_group_id)
);
CREATE TABLE imported_event_camp_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL,
    event_master_id bigint NOT NULL,
    camp_type integer NOT NULL,
    total_support_point integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, protocol_object_id)
);
CREATE TABLE roulette_event_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    roulette_event_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    total_acquired_point integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, roulette_event_master_id)
);
CREATE TABLE special_event_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    special_event_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    read_tips boolean NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, special_event_master_id)
);
CREATE TABLE story_event_circle_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    story_event_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    current_point integer NOT NULL,
    high_score bigint NOT NULL,
    circle_id bigint,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, story_event_master_id)
);
CREATE TABLE story_event_high_score_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    story_event_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    current_enhancement_point integer NOT NULL,
    total_acquired_enhancement_point integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, story_event_master_id)
);
CREATE TABLE story_event_high_score_buff_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    buff_setting_master_id bigint NOT NULL,
    current_level integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, buff_setting_master_id)
);
CREATE TABLE total_point_event_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    total_point_event_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL,
    total_acquired_point bigint NOT NULL,
    received_reward_order integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, total_point_event_master_id)
);
