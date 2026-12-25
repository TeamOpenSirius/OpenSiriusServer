CREATE TABLE net_game_tickets (
    ticket_id text PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    profile_id text NOT NULL,
    consumed_at bigint NOT NULL
);

CREATE INDEX ix_net_game_tickets_account_id_consumed_at
    ON net_game_tickets(account_id, consumed_at);
