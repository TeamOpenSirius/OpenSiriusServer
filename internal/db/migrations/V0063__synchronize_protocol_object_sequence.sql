SELECT setval(
    'protocol_object_id_sequence',
    GREATEST(
        (SELECT last_value + CASE WHEN is_called THEN 1 ELSE 0 END
         FROM protocol_object_id_sequence),
        COALESCE((SELECT MAX(id) + 1 FROM costume_instances), 1)),
    false);
