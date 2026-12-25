CREATE TABLE imported_trophy_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL,
    trophy_master_id bigint NOT NULL,
    trophy_group_master_id bigint NOT NULL,
    current_order integer NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, protocol_object_id)
);
