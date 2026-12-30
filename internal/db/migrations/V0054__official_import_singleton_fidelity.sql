ALTER TABLE official_user_imports
    ADD COLUMN IF NOT EXISTS restriction_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS notification_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS daily_limit_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS limit_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS user_bonus_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS icon_frame_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS name_base_color_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS name_color_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS stamp_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS stamp_master_ids_message_pack bytea NULL,
    ADD COLUMN IF NOT EXISTS favorite_stamp_master_ids_message_pack bytea NULL,
    ADD COLUMN IF NOT EXISTS official_circle_id text NULL;
