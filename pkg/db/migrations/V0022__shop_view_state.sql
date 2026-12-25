CREATE TABLE shop_view_states (
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    shop_type integer NOT NULL,
    shop_master_id bigint NOT NULL,
    first_viewed_at bigint NOT NULL,
    last_viewed_at bigint NOT NULL,
    PRIMARY KEY (user_id, shop_type, shop_master_id)
);
