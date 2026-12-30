-- A protocol object id is unique inside one account's official data, not across the whole private
-- server. Now that a single official account can back several private accounts, these global unique
-- keys have to be scoped by user, otherwise importing the same official account twice fails with a
-- duplicate key error on the copied official id.
DROP INDEX IF EXISTS "IX_user_markets_protocol_object_id";
CREATE UNIQUE INDEX "IX_user_markets_user_id_protocol_object_id"
    ON user_markets(user_id, protocol_object_id);

ALTER TABLE user_album_states
    DROP CONSTRAINT IF EXISTS user_album_states_protocol_object_id_key;
CREATE UNIQUE INDEX "IX_user_album_states_user_id_protocol_object_id"
    ON user_album_states(user_id, protocol_object_id);

ALTER TABLE user_accessory_auto_sell_settings
    DROP CONSTRAINT IF EXISTS user_accessory_auto_sell_settings_protocol_object_id_key;
CREATE UNIQUE INDEX "IX_user_accessory_auto_sell_settings_user_id_protocol_object_id"
    ON user_accessory_auto_sell_settings(user_id, protocol_object_id);

ALTER TABLE triple_cast_user_basics
    DROP CONSTRAINT IF EXISTS triple_cast_user_basics_protocol_object_id_key;
CREATE UNIQUE INDEX "IX_triple_cast_user_basics_user_id_protocol_object_id"
    ON triple_cast_user_basics(user_id, protocol_object_id);

-- An imported account keeps the official invitation code, but the code has to stay globally unique
-- while it is set because players look the owner up by code alone. An account that cannot keep the
-- official code (already owned by another private account of the same official account) falls back
-- to the private code it was provisioned with, and empty codes are allowed to repeat.
ALTER TABLE friend_invitation_states
    DROP CONSTRAINT IF EXISTS friend_invitation_states_invitation_code_key;
CREATE UNIQUE INDEX "IX_friend_invitation_states_invitation_code"
    ON friend_invitation_states(invitation_code)
    WHERE invitation_code <> '';
