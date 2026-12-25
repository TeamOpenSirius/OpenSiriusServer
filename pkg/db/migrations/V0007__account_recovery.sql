CREATE TABLE account_confirmation_code_secrets(
    id smallint PRIMARY KEY CHECK(id = 1),
    protected_key bytea NOT NULL,
    created_at bigint NOT NULL
);

CREATE TABLE account_confirmation_codes(
    account_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protected_code bytea NOT NULL,
    code_hash bytea NOT NULL,
    issued_at bigint NOT NULL,
    expires_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0)
);

CREATE INDEX idx_account_confirmation_codes_expiry
    ON account_confirmation_codes(expires_at);

CREATE TABLE account_takeover_credentials(
    account_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    linkage_code text NOT NULL UNIQUE,
    password_hash bytea NOT NULL,
    password_salt bytea NOT NULL,
    password_iterations integer NOT NULL CHECK(password_iterations BETWEEN 100000 AND 10000000),
    created_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0)
);
