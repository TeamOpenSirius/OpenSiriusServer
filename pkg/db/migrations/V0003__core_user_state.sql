CREATE TABLE user_preferences(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL DEFAULT 1,
    multi_party_id bigint NOT NULL DEFAULT 0,
    preference_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0)
);

CREATE TABLE user_home_display_preferences(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    protocol_object_id bigint NOT NULL DEFAULT 1,
    character_base_master_id bigint NOT NULL DEFAULT 0,
    costume_master_id bigint NOT NULL DEFAULT 0,
    illust_character_master_id bigint NOT NULL DEFAULT 0,
    display_awakening_status boolean NOT NULL DEFAULT false,
    home_character_display_type integer NOT NULL DEFAULT 0,
    home_skin_master_id bigint,
    bgm_master_id bigint,
    poster_ids_json jsonb NOT NULL DEFAULT '[]'::jsonb,
    character_layout_json jsonb NOT NULL DEFAULT '[]'::jsonb,
    extra_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0),
    member_character_base_master_id bigint NOT NULL DEFAULT 0,
    story_character_base_master_id bigint NOT NULL DEFAULT 0,
    shop_character_base_master_id bigint NOT NULL DEFAULT 0,
    member_costume_master_id bigint NOT NULL DEFAULT 0,
    story_costume_master_id bigint NOT NULL DEFAULT 0,
    shop_costume_master_id bigint NOT NULL DEFAULT 0,
    login_bonus_character_base_master_id bigint NOT NULL DEFAULT 0,
    login_bonus_costume_master_id bigint NOT NULL DEFAULT 0,
    bgm_selection_type integer NOT NULL DEFAULT 1 CHECK(bgm_selection_type IN (1, 2)),
    bgm_detail_master_id bigint
);

CREATE TABLE user_login_states(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    login_count integer NOT NULL DEFAULT 0 CHECK(login_count >= 0),
    consecutive_login_days integer NOT NULL DEFAULT 0 CHECK(consecutive_login_days >= 0),
    last_login_at bigint,
    last_daily_reset_key text,
    last_weekly_reset_key text,
    last_monthly_reset_key text,
    comeback_started_at bigint,
    comeback_campaign_id bigint,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0)
);

CREATE TABLE asset_wallets(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    currency_type integer NOT NULL,
    currency_master_id bigint NOT NULL DEFAULT 0,
    paid_amount bigint NOT NULL DEFAULT 0 CHECK(paid_amount >= 0),
    free_amount bigint NOT NULL DEFAULT 0 CHECK(free_amount >= 0),
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0),
    PRIMARY KEY(user_id, currency_type, currency_master_id)
);

CREATE TABLE user_bonuses(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    bonus_type integer NOT NULL,
    bonus_master_id bigint NOT NULL DEFAULT 0,
    value double precision NOT NULL DEFAULT 0,
    current_login_count integer NOT NULL DEFAULT 0 CHECK(current_login_count >= 0),
    last_received_date text,
    first_received_at bigint,
    last_received_at bigint,
    created_at bigint NOT NULL,
    expires_at bigint,
    state_json jsonb,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0),
    PRIMARY KEY(user_id, bonus_type, bonus_master_id)
);

CREATE TABLE user_limits(
    user_id bigint NOT NULL REFERENCES auth_accounts(id) ON DELETE CASCADE,
    limit_type integer NOT NULL,
    limit_master_id bigint NOT NULL DEFAULT 0,
    period_key text NOT NULL,
    current_value bigint NOT NULL DEFAULT 0 CHECK(current_value >= 0),
    maximum_value bigint,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0),
    PRIMARY KEY(user_id, limit_type, limit_master_id, period_key)
);

CREATE TABLE user_notification_states(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    important_read_at bigint,
    update_read_at bigint,
    bug_read_at bigint,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0)
);

CREATE TABLE user_restriction_states(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    multi_live_restriction_end_at bigint,
    read_multi_live_dialog boolean NOT NULL DEFAULT false,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0)
);

CREATE TABLE friend_invitation_states(
    user_id bigint PRIMARY KEY REFERENCES auth_accounts(id) ON DELETE CASCADE,
    invitation_code text NOT NULL UNIQUE,
    invited_by_user_id bigint REFERENCES auth_accounts(id) ON DELETE SET NULL,
    accepted_at bigint,
    state_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0)
);

CREATE TRIGGER trg_user_preferences_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_preferences
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
CREATE TRIGGER trg_user_home_display_preferences_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_home_display_preferences
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
CREATE TRIGGER trg_user_login_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_login_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
CREATE TRIGGER trg_asset_wallets_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON asset_wallets
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
CREATE TRIGGER trg_user_bonuses_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_bonuses
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
CREATE TRIGGER trg_user_limits_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_limits
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
CREATE TRIGGER trg_user_notification_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_notification_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
CREATE TRIGGER trg_user_restriction_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON user_restriction_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
CREATE TRIGGER trg_friend_invitation_states_bump_state_revision
AFTER INSERT OR UPDATE OR DELETE ON friend_invitation_states
FOR EACH ROW EXECUTE FUNCTION bump_user_state_revision();
