ALTER TABLE character_links
    ADD COLUMN IF NOT EXISTS protocol_object_id bigint NOT NULL DEFAULT 0;

ALTER TABLE trial_party_events
    ADD COLUMN IF NOT EXISTS protocol_object_id bigint NOT NULL DEFAULT 0;

ALTER TABLE trial_party_event_stages
    ADD COLUMN IF NOT EXISTS protocol_object_id bigint NOT NULL DEFAULT 0;

ALTER TABLE user_flash_sale_stage_states
    ADD COLUMN IF NOT EXISTS protocol_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS is_default boolean NOT NULL DEFAULT false;

ALTER TABLE shop_view_states
    ADD COLUMN IF NOT EXISTS protocol_object_id bigint NOT NULL DEFAULT 0;

ALTER TABLE shop_purchase_limits
    ADD COLUMN IF NOT EXISTS protocol_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS imported_replace_type integer NULL,
    ADD COLUMN IF NOT EXISTS imported_specified_number_of_days_limit integer NULL,
    ADD COLUMN IF NOT EXISTS imported_until bigint NULL;

ALTER TABLE user_profiles
    ADD COLUMN IF NOT EXISTS name_base_color_master_id bigint NULL;
