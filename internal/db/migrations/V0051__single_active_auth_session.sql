WITH ranked_sessions AS (
    SELECT id,
           row_number() OVER (
               PARTITION BY account_id
               ORDER BY issued_at DESC, id DESC
           ) AS active_order
    FROM auth_sessions
    WHERE revoked_at IS NULL
)
UPDATE auth_sessions AS session
SET revoked_at = (extract(epoch FROM clock_timestamp()) * 1000)::bigint
FROM ranked_sessions AS ranked
WHERE session.id = ranked.id
  AND ranked.active_order > 1;

CREATE UNIQUE INDEX IF NOT EXISTS ux_auth_sessions_single_active_account
    ON auth_sessions(account_id)
    WHERE revoked_at IS NULL;
