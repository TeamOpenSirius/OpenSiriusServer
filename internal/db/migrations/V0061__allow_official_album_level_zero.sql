ALTER TABLE user_album_states
    DROP CONSTRAINT IF EXISTS user_album_states_level_check;

ALTER TABLE user_album_states
    ADD CONSTRAINT user_album_states_level_check CHECK (level >= 0);
