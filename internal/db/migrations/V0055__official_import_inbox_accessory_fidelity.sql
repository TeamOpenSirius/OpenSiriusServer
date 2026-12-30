ALTER TABLE mail_messages
    ADD COLUMN IF NOT EXISTS protocol_is_time_limited boolean NULL;

ALTER TABLE accessory_instances
    ADD COLUMN IF NOT EXISTS imported_reference_counting integer NULL;
