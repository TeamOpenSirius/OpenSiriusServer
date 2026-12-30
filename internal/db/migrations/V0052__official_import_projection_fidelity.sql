ALTER TABLE asset_item_stacks
    ADD COLUMN IF NOT EXISTS protocol_object_id bigint NOT NULL DEFAULT 0;

ALTER TABLE music_states
    ADD COLUMN IF NOT EXISTS has_bookmark_object boolean NOT NULL DEFAULT false;

ALTER TABLE audition_clear_states
    ADD COLUMN IF NOT EXISTS protocol_object_id bigint NOT NULL DEFAULT 0;

ALTER TABLE live_stage_states
    ADD COLUMN IF NOT EXISTS status integer NOT NULL DEFAULT 2;

ALTER TABLE mission_pass_states
    ADD COLUMN IF NOT EXISTS imported_free_reward_received_phase integer NULL,
    ADD COLUMN IF NOT EXISTS imported_sp_reward_received_phase integer NULL,
    ADD COLUMN IF NOT EXISTS imported_terminated boolean NULL,
    ADD COLUMN IF NOT EXISTS imported_free_reward_loop_count integer NULL,
    ADD COLUMN IF NOT EXISTS imported_free_reward_loop_received_phase integer NULL,
    ADD COLUMN IF NOT EXISTS imported_paid_reward_loop_count integer NULL,
    ADD COLUMN IF NOT EXISTS imported_paid_reward_loop_received_phase integer NULL;

ALTER TABLE official_user_imports
    ADD COLUMN IF NOT EXISTS has_daily_lesson_object boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS daily_lesson_times_left integer NULL;
