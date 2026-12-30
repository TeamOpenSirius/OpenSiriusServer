ALTER TABLE official_user_import_jobs
    ADD COLUMN IF NOT EXISTS unsupported_object_count integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS unsupported_object_cache_path text NULL,
    ADD COLUMN IF NOT EXISTS warning_code text NULL,
    ADD COLUMN IF NOT EXISTS warning_detail text NULL;
