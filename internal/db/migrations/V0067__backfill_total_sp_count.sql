UPDATE user_profiles AS profile
SET total_sp_count = totals.total_sp_count
FROM (
    SELECT user_id, SUM(point)::integer AS total_sp_count
    FROM sp_rate_states
    GROUP BY user_id
) AS totals
WHERE profile.user_id = totals.user_id
  AND profile.total_sp_count <> totals.total_sp_count;
