DELETE FROM mail_messages AS message
WHERE NOT EXISTS (
    SELECT 1
    FROM mail_recipients AS recipient
    WHERE recipient.message_id = message.id
);

DELETE FROM triple_cast_groups AS group_row
WHERE NOT EXISTS (
    SELECT 1
    FROM triple_cast_group_members AS member
    WHERE member.triple_cast_group_id = group_row.id
);

DELETE FROM league_groups AS group_row
WHERE NOT EXISTS (
    SELECT 1
    FROM league_states AS state
    WHERE state.group_id = group_row.id
);
