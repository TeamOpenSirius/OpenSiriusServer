CREATE TABLE character_links (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    character_base_master_id bigint NOT NULL,
    linked_character_base_master_id bigint,
    company_master_id bigint NOT NULL DEFAULT 0,
    reward_received_max_rank integer NOT NULL DEFAULT 0 CHECK (reward_received_max_rank >= 0),
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (user_id, character_base_master_id)
);

CREATE TABLE character_experience_operations (
    account_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    operation_id text NOT NULL,
    character_id bigint NOT NULL,
    request_hash text NOT NULL,
    response_snapshot bytea NOT NULL,
    created_at bigint NOT NULL,
    PRIMARY KEY (account_id, operation_id)
);
CREATE INDEX idx_character_experience_operations_character
    ON character_experience_operations(account_id, character_id, created_at);

CREATE TABLE character_bulk_level_up_operations (
    account_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    operation_id text NOT NULL,
    request_hash text NOT NULL,
    response_snapshot bytea NOT NULL,
    created_at bigint NOT NULL,
    PRIMARY KEY (account_id, operation_id)
);
CREATE INDEX idx_character_bulk_level_up_operations_created
    ON character_bulk_level_up_operations(account_id, created_at);

CREATE TABLE character_sense_enhance_operations (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    character_id bigint NOT NULL,
    priority integer NOT NULL CHECK (priority IN (1, 2)),
    level_from integer NOT NULL CHECK (level_from BETWEEN 1 AND 5),
    level_to integer NOT NULL CHECK (level_to BETWEEN 1 AND 5),
    consumed_items_json jsonb NOT NULL,
    created_at bigint NOT NULL,
    PRIMARY KEY (user_id, character_id, priority, level_from, level_to)
);
CREATE INDEX idx_character_sense_enhance_operations_replay
    ON character_sense_enhance_operations(user_id, character_id, priority, level_to, created_at DESC);
