-- One official account may now own several private accounts: a conflict import allocates a fresh
-- public user id instead of failing, while the incremental policy keeps refreshing the account
-- that is already bound. official_user_imports therefore needs a surrogate primary key; account_id
-- stays unique because a private account still has exactly one official origin.
ALTER TABLE official_user_imports
    DROP CONSTRAINT official_user_imports_pkey;

CREATE SEQUENCE official_user_imports_id_sequence AS bigint
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 32;

ALTER TABLE official_user_imports
    ADD COLUMN id bigint;

UPDATE official_user_imports
SET id = nextval('official_user_imports_id_sequence');

ALTER TABLE official_user_imports
    ALTER COLUMN id SET NOT NULL;

ALTER TABLE official_user_imports
    ALTER COLUMN id SET DEFAULT nextval('official_user_imports_id_sequence');

ALTER TABLE official_user_imports
    ADD CONSTRAINT official_user_imports_pkey PRIMARY KEY (id);

ALTER SEQUENCE official_user_imports_id_sequence OWNED BY official_user_imports.id;

CREATE INDEX ix_official_user_imports_official_public_user_id
    ON official_user_imports(official_public_user_id);

-- A job now records how it obtains its response and how it resolves an already bound official
-- account, instead of overloading warning_code as a flow marker. warning_code keeps only real
-- warnings, so a retried or requeued file import can no longer silently lose its data source.
ALTER TABLE official_user_import_jobs
    ADD COLUMN source integer NOT NULL DEFAULT 0 CHECK (source BETWEEN 0 AND 1),
    ADD COLUMN conflict_policy integer NOT NULL DEFAULT 0 CHECK (conflict_policy BETWEEN 0 AND 1),
    ADD COLUMN target_account_id bigint REFERENCES auth_accounts(id) ON DELETE SET NULL,
    ADD COLUMN is_retry boolean NOT NULL DEFAULT false;

UPDATE official_user_import_jobs
SET source = 1
WHERE warning_code = 'file_import';

UPDATE official_user_import_jobs
SET is_retry = true
WHERE warning_code IN ('retry_cached_import', 'retry_failed_parts');

UPDATE official_user_import_jobs
SET warning_code = NULL
WHERE warning_code IN ('file_import', 'retry_cached_import', 'retry_failed_parts');
