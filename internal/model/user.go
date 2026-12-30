package model

// UserProfile maps to user_profiles.
type UserProfile struct {
	UserID                        int64   `gorm:"column:user_id;primaryKey"`
	ProtocolObjectID              int64   `gorm:"column:protocol_object_id;not null;default:1"`
	DisplayName                   string  `gorm:"column:display_name;not null"`
	PlayerRank                    int32   `gorm:"column:player_rank;not null;default:1"`
	PlayerExperience              int64   `gorm:"column:player_experience;not null;default:0"`
	CurrentRankPoint              int64   `gorm:"column:current_rank_point;not null;default:0"`
	CurrentStamina                int32   `gorm:"column:current_stamina;not null;default:100"`
	MaxStaminaRestoredAt          int64   `gorm:"column:max_stamina_restored_at;not null"`
	PlayerRankLimit               int32   `gorm:"column:player_rank_limit;not null;default:999"`
	StaminaRecoverTimesWithJewel  int32   `gorm:"column:stamina_recover_times_with_jewel;not null;default:0"`
	CircleUsageRestrictionsEndAt  *int64  `gorm:"column:circle_usage_restrictions_end_at"`
	CircleID                      *int64  `gorm:"column:circle_id"`
	GameStartAt                   int64   `gorm:"column:game_start_at;not null"`
	HashUserID                    string  `gorm:"column:hash_user_id;not null"`
	BanLevel                      int32   `gorm:"column:ban_level;not null;default:0"`
	TutorialStatus                int32   `gorm:"column:tutorial_status;not null;default:99"`
	MonthlyPayment                int64   `gorm:"column:monthly_payment;not null;default:0"`
	SplashLastDisplayedAt         *int64  `gorm:"column:splash_last_displayed_at"`
	IsCapedPlayerRank             bool    `gorm:"column:is_caped_player_rank;not null;default:false"`
	RequireCapedPlayerRankAnnounce bool   `gorm:"column:require_caped_player_rank_announce;not null;default:false"`
	Comment                       string  `gorm:"column:comment;not null;default:''"`
	MainUCharacterID              int64   `gorm:"column:main_u_character_id;not null;default:0"`
	FavoriteCharacterMasterID     *int64  `gorm:"column:favorite_character_master_id"`
	PlayerRate                    int64   `gorm:"column:player_rate;not null;default:0"`
	MaxPlayerRate                 int64   `gorm:"column:max_player_rate;not null;default:0"`
	BirthdayMonth                 *int32  `gorm:"column:birthday_month"`
	BirthdayDay                   *int32  `gorm:"column:birthday_day"`
	BirthDate                     *int64  `gorm:"column:birth_date"`
	IconMasterID                  *int64  `gorm:"column:icon_master_id"`
	IconFrameMasterID             *int64  `gorm:"column:icon_frame_master_id"`
	NameplateMasterID             *int64  `gorm:"column:nameplate_master_id"`
	NameColorMasterID             *int64  `gorm:"column:name_color_master_id"`
	TrophyMasterID                *int64  `gorm:"column:trophy_master_id"`
	HomeCharacterID               *int64  `gorm:"column:home_character_id"`
	CreatedAt                     int64   `gorm:"column:created_at;not null"`
	UpdatedAt                     int64   `gorm:"column:updated_at;not null"`
	Revision                      int64   `gorm:"column:revision;not null;default:1"`
	TrophyMasterID2               *int64  `gorm:"column:trophy_master_id_2"`
	TrophyMasterID3               *int64  `gorm:"column:trophy_master_id_3"`
	IsPublicPlayerRate            bool    `gorm:"column:is_public_player_rate;not null;default:false"`
	IsPublicAlbumMainPage         bool    `gorm:"column:is_public_album_main_page;not null;default:false"`
	PlayerRateExact               float64 `gorm:"column:player_rate_exact;not null;default:0"`
	MaxPlayerRateExact            float64 `gorm:"column:max_player_rate_exact;not null;default:0"`
}

func (UserProfile) TableName() string { return "user_profiles" }

// AssetWallet maps to asset_wallets.
type AssetWallet struct {
	UserID           int64 `gorm:"column:user_id;primaryKey"`
	CurrencyType     int32 `gorm:"column:currency_type;primaryKey"`
	CurrencyMasterID int64 `gorm:"column:currency_master_id;primaryKey;default:0"`
	PaidAmount       int64 `gorm:"column:paid_amount;not null;default:0"`
	FreeAmount       int64 `gorm:"column:free_amount;not null;default:0"`
	UpdatedAt        int64 `gorm:"column:updated_at;not null"`
	Revision         int64 `gorm:"column:revision;not null;default:1"`
}

func (AssetWallet) TableName() string { return "asset_wallets" }

// UserLoginState maps to user_login_states.
type UserLoginState struct {
	UserID               int64   `gorm:"column:user_id;primaryKey"`
	LoginCount           int32   `gorm:"column:login_count;not null;default:0"`
	ConsecutiveLoginDays int32   `gorm:"column:consecutive_login_days;not null;default:0"`
	LastLoginAt          *int64  `gorm:"column:last_login_at"`
	LastDailyResetKey    *string `gorm:"column:last_daily_reset_key"`
	LastWeeklyResetKey   *string `gorm:"column:last_weekly_reset_key"`
	LastMonthlyResetKey  *string `gorm:"column:last_monthly_reset_key"`
	ComebackStartedAt    *int64  `gorm:"column:comeback_started_at"`
	ComebackCampaignID   *int64  `gorm:"column:comeback_campaign_id"`
	UpdatedAt            int64   `gorm:"column:updated_at;not null"`
	Revision             int64   `gorm:"column:revision;not null;default:1"`
}

func (UserLoginState) TableName() string { return "user_login_states" }
