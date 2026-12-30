ALTER TABLE mail_recipients
    ADD COLUMN claimed_at bigint,
    ADD COLUMN read_at bigint,
    ADD COLUMN deleted_at bigint;

CREATE INDEX idx_mail_recipients_claimable
    ON mail_recipients(user_id, protocol_object_id)
    WHERE claimed_at IS NULL AND deleted_at IS NULL;
