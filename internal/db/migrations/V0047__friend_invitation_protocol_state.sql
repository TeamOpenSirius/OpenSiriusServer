ALTER TABLE friend_invitation_states
    ADD COLUMN protocol_object_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN has_input_other_invitation_code boolean NOT NULL DEFAULT false;
