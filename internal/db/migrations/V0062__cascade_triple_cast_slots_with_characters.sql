ALTER TABLE triple_cast_party_slots
    DROP CONSTRAINT IF EXISTS triple_cast_party_slots_character_instance_id_fkey;

ALTER TABLE triple_cast_party_slots
    ADD CONSTRAINT triple_cast_party_slots_character_instance_id_fkey
    FOREIGN KEY (character_instance_id)
    REFERENCES character_instances(id)
    ON DELETE CASCADE;
