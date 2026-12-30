ALTER TABLE official_user_imports
    ADD COLUMN IF NOT EXISTS home_skin_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS icon_frame_master_ids_message_pack bytea NULL,
    ADD COLUMN IF NOT EXISTS name_base_color_master_ids_message_pack bytea NULL,
    ADD COLUMN IF NOT EXISTS name_color_master_ids_message_pack bytea NULL,
    ADD COLUMN IF NOT EXISTS home_skin_master_ids_message_pack bytea NULL;

ALTER TABLE user_profiles
    ADD COLUMN IF NOT EXISTS total_sp_count integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS is_public_activity_log boolean NOT NULL DEFAULT false;

ALTER TABLE music_course_states
    ADD COLUMN IF NOT EXISTS total_achievement_rate_message_pack bytea NULL;

ALTER TABLE music_course_states
    DROP CONSTRAINT IF EXISTS "PK_music_course_states";

ALTER TABLE music_course_states
    ADD CONSTRAINT "PK_music_course_states"
        PRIMARY KEY (user_id, course_master_id, course_type);

ALTER TABLE triple_cast_party_slots
    ADD COLUMN IF NOT EXISTS imported_accessory_protocol_object_id bigint NULL;
