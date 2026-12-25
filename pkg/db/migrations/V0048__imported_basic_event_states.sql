CREATE TABLE imported_basic_event_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    object_type integer NOT NULL,
    ordinal integer NOT NULL,
    protocol_object_id bigint NOT NULL,
    event_master_id bigint NOT NULL,
    group_value bigint NOT NULL,
    points bigint NOT NULL,
    rank bigint NOT NULL,
    read_tips boolean NOT NULL,
    login_days integer NOT NULL,
    points_updated_at bigint,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY(user_id, object_type, ordinal)
);
