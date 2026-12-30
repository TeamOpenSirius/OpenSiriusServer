ALTER TABLE user_profiles
    ADD COLUMN content_language integer NOT NULL DEFAULT 0;

ALTER TABLE user_profiles
    ADD CONSTRAINT ck_user_profiles_content_language
    CHECK (content_language IN (0, 1));
