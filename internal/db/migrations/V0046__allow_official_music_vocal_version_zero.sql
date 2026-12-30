ALTER TABLE music_states
    DROP CONSTRAINT music_states_vocal_version_check;

ALTER TABLE music_states
    ADD CONSTRAINT music_states_vocal_version_check CHECK(vocal_version >= 0);
