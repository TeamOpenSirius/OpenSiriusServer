ALTER TABLE sp_rate_states
    ADD COLUMN IF NOT EXISTS achievement_star integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS accuracy_star integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS lamp_star integer NOT NULL DEFAULT 0;
