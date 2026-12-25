CREATE TABLE official_user_import_jobs(
    id uuid PRIMARY KEY,
    linkage_fingerprint varchar(64) NOT NULL,
    protected_official_linkage_id bytea NOT NULL,
    protected_official_password bytea NOT NULL,
    status integer NOT NULL,
    stage integer NOT NULL,
    progress integer NOT NULL,
    error_code varchar(64),
    error_detail varchar(512),
    account_id bigint REFERENCES auth_accounts(id) ON DELETE SET NULL,
    official_public_user_id bigint,
    display_name varchar(128),
    player_rank integer,
    private_linkage_id varchar(32),
    protected_private_password bytea,
    raw_cache_path text,
    raw_sha256 varchar(64),
    raw_length bigint,
    response_content_type varchar(128),
    object_count integer,
    private_response_cache_path text,
    private_response_sha256 varchar(64),
    binary_matched boolean,
    created_at bigint NOT NULL,
    started_at bigint,
    completed_at bigint,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1
);

CREATE INDEX ix_official_user_import_jobs_status_created
    ON official_user_import_jobs(status, created_at);
CREATE UNIQUE INDEX ux_official_user_import_jobs_active_linkage
    ON official_user_import_jobs(linkage_fingerprint)
    WHERE status IN (1, 2);

CREATE TABLE official_user_imports(
    official_public_user_id bigint PRIMARY KEY,
    account_id bigint NOT NULL UNIQUE REFERENCES auth_accounts(id) ON DELETE CASCADE,
    latest_job_id uuid NOT NULL REFERENCES official_user_import_jobs(id) ON DELETE RESTRICT,
    linkage_fingerprint varchar(64) NOT NULL,
    application_version varchar(32) NOT NULL,
    raw_sha256 varchar(64) NOT NULL,
    object_count integer NOT NULL,
    first_imported_at bigint NOT NULL,
    last_imported_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1
);
