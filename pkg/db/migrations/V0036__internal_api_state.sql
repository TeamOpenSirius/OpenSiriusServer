CREATE TABLE game_master_user_sessions (
    token_hash bytea PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    client_name text NOT NULL,
    issued_at bigint NOT NULL,
    expires_at bigint NOT NULL,
    last_used_at bigint,
    revoked_at bigint
);

CREATE INDEX ix_game_master_user_sessions_account_id_client_name_expires_at
    ON game_master_user_sessions(account_id, client_name, expires_at);

CREATE TABLE game_master_mail_operations (
    client_name text NOT NULL,
    operation_id text NOT NULL,
    account_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    request_hash bytea NOT NULL,
    message_ids_json jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at bigint NOT NULL,
    PRIMARY KEY (client_name, operation_id)
);

CREATE INDEX ix_game_master_mail_operations_account_id_created_at
    ON game_master_mail_operations(account_id, created_at);
