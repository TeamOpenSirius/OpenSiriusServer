CREATE TABLE circle_support_daily_points (
    circle_id bigint NOT NULL REFERENCES circles(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    day_started_at bigint NOT NULL,
    points integer NOT NULL CHECK (points >= 0),
    PRIMARY KEY (circle_id, user_id, day_started_at)
);

-- Only the last recorded day's contribution exists in the old schema. Preserve
-- that evidence; older overwritten daily totals cannot be reconstructed.
INSERT INTO circle_support_daily_points(circle_id, user_id, day_started_at, points)
SELECT circle_id, user_id,
       (floor((last_active_at + 32400000)::numeric / 86400000) * 86400000 - 32400000)::bigint,
       contribution
FROM circle_members WHERE last_active_at > 0 AND contribution > 0;
