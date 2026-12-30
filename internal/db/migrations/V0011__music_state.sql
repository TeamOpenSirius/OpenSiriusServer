CREATE TABLE music_states(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    music_master_id bigint NOT NULL,
    protocol_object_id bigint NOT NULL DEFAULT 0,
    unlocked boolean NOT NULL DEFAULT false,
    bookmark boolean NOT NULL DEFAULT false,
    bookmark_flags integer NOT NULL DEFAULT 0 CHECK(bookmark_flags BETWEEN 0 AND 7),
    play_count integer NOT NULL DEFAULT 0 CHECK(play_count >= 0),
    last_played_at bigint,
    updated_at bigint NOT NULL,
    stella_released boolean NOT NULL DEFAULT false,
    olivier_release_status integer NOT NULL DEFAULT 0 CHECK(olivier_release_status BETWEEN 0 AND 3),
    vocal_version integer NOT NULL DEFAULT 1 CHECK(vocal_version > 0),
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0),
    PRIMARY KEY(user_id, music_master_id)
);

CREATE UNIQUE INDEX uq_music_states_user_protocol_object
ON music_states(user_id, protocol_object_id)
WHERE protocol_object_id > 0;

CREATE INDEX idx_music_states_user_last_played
ON music_states(user_id, last_played_at DESC)
WHERE last_played_at IS NOT NULL;

CREATE TRIGGER trg_music_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON music_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
