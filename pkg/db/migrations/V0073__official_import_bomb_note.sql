-- Official imports skipped union 42 (Bomb) and union 46 (Note) because no relational
-- projection existed for those possession collections. Keep the object identity and
-- the owned master ids so re-imports no longer drop them from /api/data/user.
ALTER TABLE official_user_imports ADD COLUMN IF NOT EXISTS bomb_object_id bigint NOT NULL DEFAULT 0;
ALTER TABLE official_user_imports ADD COLUMN IF NOT EXISTS note_object_id bigint NOT NULL DEFAULT 0;
ALTER TABLE official_user_imports ADD COLUMN IF NOT EXISTS bomb_master_ids_message_pack bytea;
ALTER TABLE official_user_imports ADD COLUMN IF NOT EXISTS note_master_ids_message_pack bytea;
