UPDATE triple_cast_user_basics
SET party_order_1 = 0,
    party_order_2 = 1,
    party_order_3 = 2,
    updated_at = (EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::bigint,
    revision = revision + 1
WHERE party_order_1 IS NULL
  AND party_order_2 IS NULL
  AND party_order_3 IS NULL;
