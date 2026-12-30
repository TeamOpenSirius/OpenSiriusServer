CREATE TABLE user_accessory_auto_sell_settings(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL UNIQUE,
    auto_sell_rarity integer NOT NULL DEFAULT 0 CHECK(auto_sell_rarity >= 0 AND (auto_sell_rarity & ~14) = 0),
    created_at bigint NOT NULL,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1
);
