package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

const (
	MaxStaminaRecoverTimesPerRequest = 100
	staminaRecoveryJewelCostPerTime  = int64(50)
	staminaRecoveryAmountPerTime     = int32(100)
)

// DomainError carries an HTTP status code and reason string for handler responses.
type DomainError struct {
	StatusCode int
	Reason     string
}

func (e *DomainError) Error() string { return e.Reason }

// UserDataService handles MasterData manifest, user snapshot assembly, notifications,
// login bonus, player actions, and profile editing.
type UserDataService struct {
	c *Container
}

// NewUserDataService constructs a UserDataService backed by Container.
func NewUserDataService(c *Container) *UserDataService {
	return &UserDataService{c: c}
}

// BuildMasterDataManifest returns the current MasterData manifest.
func (s *UserDataService) BuildMasterDataManifest() *protocol.MasterDataManifest {
	uri := "mastermemory.db"
	version := "1.0.0-oss"
	if s != nil && s.c != nil {
		if s.c.Config.MasterData.URI != "" {
			uri = s.c.Config.MasterData.URI
		}
		if s.c.Config.MasterData.Version != "" {
			version = s.c.Config.MasterData.Version
		}
	}
	return &protocol.MasterDataManifest{
		Uri:              uri,
		SasToken:         "",
		Version:          version,
		PublishTimestamp: s.c.Clock.NowUTC().UnixMilli(),
	}
}

// BuildUserDataSnapshot builds the initial /api/data/user snapshot array for accountID.
func (s *UserDataService) BuildUserDataSnapshot(ctx context.Context, accountID int64) ([]any, error) {
	unions, err := s.GetUserData(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return orderUserDataSnapshot(unions), nil
}

// GetUserData assembles the complete /api/data/user snapshot as explicit
// IDataObjectUnion entries with the same union tags used by SiriusServer.
func (s *UserDataService) GetUserData(ctx context.Context, accountID int64) ([]protocol.IDataObjectUnion, error) {
	var characterCount, musicCount int64
	if err := s.c.DB.WithContext(ctx).Table("character_instances").
		Where("user_id = ?", accountID).Count(&characterCount).Error; err != nil {
		return nil, err
	}
	if err := s.c.DB.WithContext(ctx).Table("music_states").
		Where("user_id = ?", accountID).Count(&musicCount).Error; err != nil {
		return nil, err
	}
	if characterCount == 0 || musicCount == 0 {
		if err := s.EnsureInitialized(ctx, accountID); err != nil {
			return nil, err
		}
	}
	if err := s.reconcileUserDataSnapshotState(ctx, accountID); err != nil {
		return nil, err
	}

	objects := make([]protocol.IDataObjectUnion, 0, 160)
	core, err := s.appendCoreUserData(ctx, accountID, &objects)
	if err != nil {
		return nil, err
	}
	if err := s.appendCharacterUserData(ctx, accountID, &objects); err != nil {
		return nil, err
	}
	if err := s.appendAssetUserData(ctx, accountID, core.publicUserID, &objects); err != nil {
		return nil, err
	}
	if err := s.appendPartyUserData(ctx, accountID, &objects); err != nil {
		return nil, err
	}
	if err := s.appendProgressUserData(ctx, accountID, core.publicUserID, &objects); err != nil {
		return nil, err
	}
	if err := s.appendExtendedUserData(ctx, accountID, core.publicUserID, &objects); err != nil {
		return nil, err
	}
	return objects, nil
}

func orderUserDataSnapshot(unions []protocol.IDataObjectUnion) []any {
	byTag := make(map[int32][]any)
	for _, union := range unions {
		if union.Value == nil {
			continue
		}
		byTag[union.Key] = append(byTag[union.Key], union)
	}
	objects := make([]any, 0, len(unions)+6)
	used := make(map[int32]bool, len(byTag))
	appendTags := func(tags ...int32) {
		for _, tag := range tags {
			objects = append(objects, byTag[tag]...)
			used[tag] = true
		}
	}

	objects = append(objects, nil)
	appendTags(4, 5, 96, 162, 179, 94, 150, 41, 109, 40)
	objects = append(objects, nil)
	appendTags(97, 48, 122)
	objects = append(objects, nil)
	appendTags(6, 7, 124, 125, 174, 0, 1, 3, 2, 66, 67, 192, 128)
	objects = append(objects, nil)
	appendTags(148)
	objects = append(objects, nil)

	remaining := make([]int32, 0, len(byTag))
	for tag := range byTag {
		if !used[tag] {
			remaining = append(remaining, tag)
		}
	}
	sort.Slice(remaining, func(i, j int) bool { return remaining[i] < remaining[j] })
	appendTags(remaining...)
	objects = append(objects, nil)
	return objects
}

func (s *UserDataService) reconcileUserDataSnapshotState(ctx context.Context, accountID int64) error {
	md := s.c.masterDatabase()
	if md == nil {
		return nil
	}
	now := s.c.Clock.NowUTC()
	return s.c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Exec(`SELECT pg_advisory_xact_lock(?)`, accountID).Error; err != nil {
			return fmt.Errorf("lock user data snapshot reconciliation: %w", err)
		}
		if err := ensureWeeklyMissionProgress(ctx, tx, accountID, md, now); err != nil {
			return err
		}
		if err := ensureDailyFreeJewelShopStates(ctx, tx, accountID, md, now); err != nil {
			return err
		}
		return s.reconcileSnapshotMissionProgress(ctx, tx, accountID, md, now)
	})
}

func (s *UserDataService) reconcileSnapshotMissionProgress(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	md *protocol.MasterDatabase,
	now time.Time,
) error {
	progress := make(map[int64]int64, 64)
	for _, missionID := range []int64{
		110, 120, 130, 140, 150, 160,
		210, 220, 230, 240, 250, 260,
		310, 320, 330, 340, 350, 360,
		410, 420, 430, 440, 450, 460,
		1000, 1100, 1200, 1300, 1600, 1800, 1900,
		2000, 2100, 2200, 2300, 2900, 3200, 4500,
	} {
		progress[missionID] = 0
	}

	var profileRank int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT COALESCE(player_rank, 0) FROM user_profiles WHERE user_id = ?`,
		accountID,
	).Scan(&profileRank).Error; err != nil {
		return err
	}
	progress[1000] = profileRank
	progress[1100] = profileRank

	var totals struct {
		CharacterLevels int64 `gorm:"column:character_levels"`
		PosterLevels    int64 `gorm:"column:poster_levels"`
		ClearCount      int64 `gorm:"column:clear_count"`
		StaminaCost     int64 `gorm:"column:stamina_cost"`
		LoginCount      int64 `gorm:"column:login_count"`
		CircleMembers   int64 `gorm:"column:circle_members"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT
			COALESCE((SELECT SUM(level) FROM character_instances WHERE user_id = ?), 0) AS character_levels,
			COALESCE((SELECT SUM(level) FROM poster_instances WHERE user_id = ?), 0) AS poster_levels,
			COALESCE((SELECT SUM(clear_count) FROM live_stage_states WHERE user_id = ?), 0) AS clear_count,
			COALESCE((SELECT SUM(stamina_cost) FROM live_sessions WHERE user_id = ? AND completed_at IS NOT NULL), 0) AS stamina_cost,
			COALESCE((SELECT login_count FROM user_login_states WHERE user_id = ?), 0) AS login_count,
			(SELECT COUNT(*) FROM circle_members WHERE user_id = ? AND is_active = true) AS circle_members`,
		accountID, accountID, accountID, accountID, accountID, accountID,
	).Scan(&totals).Error; err != nil {
		return err
	}
	progress[1200] = totals.CharacterLevels
	progress[1300] = totals.PosterLevels
	progress[1600] = totals.ClearCount
	progress[1800] = totals.ClearCount
	progress[1900] = totals.LoginCount
	progress[3200] = totals.StaminaCost
	if totals.CircleMembers > 0 {
		progress[3000] = 1
	}

	friendCount, err := s.c.acceptedFriendCount(ctx, tx, accountID)
	if err != nil {
		return err
	}
	progress[4500] = int64(friendCount)

	var liveLamps struct {
		StellaFullCombo   int64 `gorm:"column:stella_full_combo"`
		StellaAllPerfect  int64 `gorm:"column:stella_all_perfect"`
		OlivierFullCombo  int64 `gorm:"column:olivier_full_combo"`
		OlivierAllPerfect int64 `gorm:"column:olivier_all_perfect"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT
			COUNT(*) FILTER (WHERE difficulty = ? AND full_combo) AS stella_full_combo,
			COUNT(*) FILTER (WHERE difficulty = ? AND all_perfect) AS stella_all_perfect,
			COUNT(*) FILTER (WHERE difficulty = ? AND full_combo) AS olivier_full_combo,
			COUNT(*) FILTER (WHERE difficulty = ? AND all_perfect) AS olivier_all_perfect
		 FROM live_stage_states WHERE user_id = ?`,
		protocol.MusicDifficulties_Stella,
		protocol.MusicDifficulties_Stella,
		protocol.MusicDifficulties_Olivier,
		protocol.MusicDifficulties_Olivier,
		accountID,
	).Scan(&liveLamps).Error; err != nil {
		return err
	}
	progress[2000] = liveLamps.StellaFullCombo
	progress[2100] = liveLamps.OlivierFullCombo
	progress[2200] = liveLamps.StellaAllPerfect
	progress[2300] = liveLamps.OlivierAllPerfect

	var completedEpisodeIDs []int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT DISTINCT episode_master_id
		 FROM story_episode_states WHERE user_id = ? AND status >= 2`,
		accountID,
	).Scan(&completedEpisodeIDs).Error; err != nil {
		return err
	}
	spotEpisodeIDs := make(map[int64]bool)
	if md.SpotConversationMaster != nil {
		for _, master := range md.SpotConversationMaster.All() {
			if master.EpisodeMasterId > 0 {
				spotEpisodeIDs[master.EpisodeMasterId] = true
			}
		}
	}
	for _, episodeID := range completedEpisodeIDs {
		if spotEpisodeIDs[episodeID] {
			progress[2900]++
		}
	}

	emService := NewEventsMissionsService(s.c)
	missionIDs := make([]int64, 0, len(progress))
	for missionID := range progress {
		missionIDs = append(missionIDs, missionID)
	}
	sort.Slice(missionIDs, func(i, j int) bool { return missionIDs[i] < missionIDs[j] })
	nowMs := now.UnixMilli()
	for _, missionID := range missionIDs {
		if err := emService.emUpsertMissionProgress(
			ctx, tx, accountID, missionID, progress[missionID], true, false, nowMs,
		); err != nil {
			return err
		}
	}

	upsert := func(
		ctx context.Context,
		db *gorm.DB,
		userID, missionID, value int64,
		setAtLeast, replaceValue bool,
	) error {
		return emService.emUpsertMissionProgress(
			ctx, db, userID, missionID, value, setAtLeast, replaceValue, nowMs,
		)
	}
	if err := emService.emReconcileBeginnerMissions(ctx, tx, accountID, md, nowMs, upsert); err != nil {
		return err
	}

	dailyCompleted, err := emService.emActiveDailyCompletedCount(
		ctx, tx, accountID, md, emDailyPeriodKey(now), now,
	)
	if err != nil {
		return err
	}
	if err := emService.emUpsertMissionProgress(
		ctx, tx, accountID, 100300, dailyCompleted, true, false, nowMs,
	); err != nil {
		return err
	}

	purchased, err := emService.emDailyFreePackPurchased(ctx, tx, accountID, emDailyPeriodKey(now))
	if err != nil {
		return err
	}
	if purchased {
		if err := emService.emUpsertMissionProgress(
			ctx, tx, accountID, 100400, 1, true, false, nowMs,
		); err != nil {
			return err
		}
	}
	return nil
}

func ensureWeeklyMissionProgress(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	md *protocol.MasterDatabase,
	now time.Time,
) error {
	if md.MissionMaster == nil {
		return nil
	}
	periodKey := emWeeklyPeriodKey(now)
	nowMs := now.UnixMilli()
	for _, master := range md.MissionMaster.All() {
		if master.Id <= 0 ||
			master.MissionCategory != protocol.MissionCategories_Weekly ||
			!masterWindowActive(master.StartDate, master.EndDate, now) {
			continue
		}
		stages := emSortedStages(&master)
		if len(stages) == 0 {
			continue
		}
		firstStage := stages[0]

		var existing struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT protocol_object_id FROM mission_progress
			 WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
			accountID, master.Id, periodKey,
		).Scan(&existing).Error; err != nil {
			return err
		}
		if existing.ProtocolObjectID > 0 {
			continue
		}

		var permanent struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT protocol_object_id FROM mission_progress
			 WHERE user_id = ? AND mission_master_id = ? AND period_key = 'permanent'`,
			accountID, master.Id,
		).Scan(&permanent).Error; err != nil {
			return err
		}
		if permanent.ProtocolObjectID > 0 {
			if err := tx.WithContext(ctx).Exec(
				`UPDATE mission_progress SET
					period_key = ?,
					target = ?,
					current_stage_master_id = ?,
					status = CASE WHEN progress >= ? THEN 2 ELSE 0 END,
					completed_at = CASE WHEN progress >= ? THEN COALESCE(completed_at, ?) ELSE NULL END,
					updated_at = ?,
					revision = revision + 1
				 WHERE user_id = ? AND mission_master_id = ? AND period_key = 'permanent'`,
				periodKey, firstStage.StageGoalValue, firstStage.Id,
				firstStage.StageGoalValue, firstStage.StageGoalValue, nowMs,
				nowMs, accountID, master.Id,
			).Error; err != nil {
				return err
			}
			continue
		}

		protocolID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO mission_progress (
				user_id, mission_master_id, period_key, progress, target, status,
				unlocked_at, current_stage_master_id, protocol_object_id, updated_at, revision
			) VALUES (?, ?, ?, 0, ?, 0, ?, ?, ?, ?, 1)
			ON CONFLICT (user_id, mission_master_id, period_key) DO NOTHING`,
			accountID, master.Id, periodKey, firstStage.StageGoalValue,
			nowMs, firstStage.Id, protocolID, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureDailyFreeJewelShopStates(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	md *protocol.MasterDatabase,
	now time.Time,
) error {
	if md.JewelShopItemMaster == nil {
		return nil
	}
	period, err := resolveShopPurchasePeriod(protocol.ShopReplaceTypes_Daily, now)
	if err != nil {
		return err
	}
	nowMs := now.UnixMilli()
	for _, master := range md.JewelShopItemMaster.All() {
		if master.Id <= 0 ||
			master.PurchaseLimit == nil || *master.PurchaseLimit <= 0 ||
			master.ReplaceTypes == nil || *master.ReplaceTypes != protocol.ShopReplaceTypes_Daily ||
			master.PurchaseType != protocol.ShopPurchaseTypes_Free ||
			!jewelShopMasterActive(&master, now) {
			continue
		}

		var state userJewelShopStateRecord
		err := tx.WithContext(ctx).
			Where("user_id = ? AND jewel_shop_item_master_id = ?", accountID, master.Id).
			Take(&state).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			protocolID, err := allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO user_jewel_shop_states (
					user_id, jewel_shop_item_master_id, protocol_object_id,
					current_period_key, purchase_count, total_purchase_count,
					repurchase_at, updated_at, revision
				) VALUES (?, ?, ?, ?, 0, 0, ?, ?, 1)
				ON CONFLICT (user_id, jewel_shop_item_master_id) DO NOTHING`,
				accountID, master.Id, protocolID, period.PeriodKey,
				period.RepurchaseAt, nowMs,
			).Error; err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if state.CurrentPeriodKey == period.PeriodKey {
			continue
		}
		purchaseCount := int32(0)
		if state.RepurchaseAt != nil && *state.RepurchaseAt > nowMs {
			purchaseCount = state.PurchaseCount
		}
		if err := tx.WithContext(ctx).Model(&userJewelShopStateRecord{}).
			Where("user_id = ? AND jewel_shop_item_master_id = ?", accountID, master.Id).
			Updates(map[string]any{
				"current_period_key": period.PeriodKey,
				"purchase_count":     purchaseCount,
				"repurchase_at":      period.RepurchaseAt,
				"updated_at":         nowMs,
				"revision":           gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

func jewelShopMasterActive(master *protocol.JewelShopItemMaster, now time.Time) bool {
	if master.StartDate != nil && !master.StartDate.IsZero() &&
		now.Before(masterJSTInstant(*master.StartDate)) {
		return false
	}
	if master.EndDate != nil && !master.EndDate.IsZero() &&
		!now.Before(masterJSTInstant(*master.EndDate)) {
		return false
	}
	return true
}

type snapshotCoreContext struct {
	publicUserID int64
}

type snapshotProfileRow struct {
	UserID                         int64   `gorm:"column:user_id"`
	PublicUserID                   int64   `gorm:"column:public_user_id"`
	ProtocolObjectID               int64   `gorm:"column:protocol_object_id"`
	DisplayName                    string  `gorm:"column:display_name"`
	PlayerRank                     int32   `gorm:"column:player_rank"`
	CurrentRankPoint               int64   `gorm:"column:current_rank_point"`
	CurrentStamina                 int32   `gorm:"column:current_stamina"`
	MaxStaminaRestoredAt           int64   `gorm:"column:max_stamina_restored_at"`
	PlayerRankLimit                int32   `gorm:"column:player_rank_limit"`
	StaminaRecoverTimesWithJewel   int32   `gorm:"column:stamina_recover_times_with_jewel"`
	CircleUsageRestrictionsEndAt   *int64  `gorm:"column:circle_usage_restrictions_end_at"`
	CircleID                       *int64  `gorm:"column:circle_id"`
	GameStartAt                    int64   `gorm:"column:game_start_at"`
	HashUserID                     string  `gorm:"column:hash_user_id"`
	BanLevel                       int32   `gorm:"column:ban_level"`
	TutorialStatus                 int32   `gorm:"column:tutorial_status"`
	MonthlyPayment                 int64   `gorm:"column:monthly_payment"`
	SplashLastDisplayedAt          *int64  `gorm:"column:splash_last_displayed_at"`
	IsCapedPlayerRank              bool    `gorm:"column:is_caped_player_rank"`
	RequireCapedPlayerRankAnnounce bool    `gorm:"column:require_caped_player_rank_announce"`
	Comment                        string  `gorm:"column:comment"`
	MainUCharacterID               int64   `gorm:"column:main_u_character_id"`
	FavoriteCharacterMasterID      *int64  `gorm:"column:favorite_character_master_id"`
	PlayerRateExact                float64 `gorm:"column:player_rate_exact"`
	IsPublicPlayerRate             bool    `gorm:"column:is_public_player_rate"`
	IsPublicAlbumMainPage          bool    `gorm:"column:is_public_album_main_page"`
	NameplateMasterID              *int64  `gorm:"column:nameplate_master_id"`
	NameColorMasterID              *int64  `gorm:"column:name_color_master_id"`
	TrophyMasterID                 *int64  `gorm:"column:trophy_master_id"`
	TrophyMasterID2                *int64  `gorm:"column:trophy_master_id_2"`
	TrophyMasterID3                *int64  `gorm:"column:trophy_master_id_3"`
	NameBaseColorMasterID          *int64  `gorm:"column:name_base_color_master_id"`
	IconFrameMasterID              *int64  `gorm:"column:icon_frame_master_id"`
	TotalSpCount                   int32   `gorm:"column:total_sp_count"`
	IsPublicActivityLog            bool    `gorm:"column:is_public_activity_log"`
	BirthDate                      *int64  `gorm:"column:birth_date"`
	HomeSkinMasterID               *int64  `gorm:"column:home_skin_master_id"`
	LeagueClass                    int32   `gorm:"column:league_class"`
}

type snapshotMainCharacterRow struct {
	ProtocolObjectID       int64 `gorm:"column:protocol_object_id"`
	CharacterMasterID      int64 `gorm:"column:character_master_id"`
	DisplayAwakeningStatus bool  `gorm:"column:display_awakening_status"`
}

func (s *UserDataService) appendCoreUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) (snapshotCoreContext, error) {
	var profile snapshotProfileRow
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT p.user_id, a.public_user_id, p.protocol_object_id, p.display_name,
		        p.player_rank, p.current_rank_point, p.current_stamina, p.max_stamina_restored_at,
		        p.player_rank_limit, p.stamina_recover_times_with_jewel,
		        p.circle_usage_restrictions_end_at, p.circle_id, p.game_start_at,
		        p.hash_user_id, p.ban_level, p.tutorial_status, p.monthly_payment,
		        p.splash_last_displayed_at, p.is_caped_player_rank,
		        p.require_caped_player_rank_announce, p.comment, p.main_u_character_id,
		        p.favorite_character_master_id, p.player_rate_exact,
		        p.is_public_player_rate, p.is_public_album_main_page, p.nameplate_master_id,
		        p.name_color_master_id, p.trophy_master_id, p.trophy_master_id_2,
		        p.trophy_master_id_3, p.name_base_color_master_id, p.icon_frame_master_id,
		        p.total_sp_count, p.is_public_activity_log, p.birth_date,
		        h.home_skin_master_id, COALESCE(l.current_class_type, 0) AS league_class
		 FROM user_profiles p
		 JOIN auth_accounts a ON a.id = p.user_id
		 LEFT JOIN user_home_display_preferences h ON h.user_id = p.user_id
		 LEFT JOIN league_user_basics l ON l.user_id = p.user_id
		 WHERE p.user_id = ?`,
		accountID,
	).Scan(&profile).Error; err != nil {
		return snapshotCoreContext{}, err
	}
	if profile.UserID == 0 {
		return snapshotCoreContext{}, gorm.ErrRecordNotFound
	}

	mainCharacter := snapshotMainCharacterRow{}
	if profile.MainUCharacterID > 0 {
		if err := s.c.DB.WithContext(ctx).Raw(
			`SELECT protocol_object_id, character_master_id, display_awakening_status
			 FROM character_instances
			 WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`,
			accountID, profile.MainUCharacterID,
		).Scan(&mainCharacter).Error; err != nil {
			return snapshotCoreContext{}, err
		}
	}
	if mainCharacter.ProtocolObjectID == 0 && profile.FavoriteCharacterMasterID != nil {
		if err := s.c.DB.WithContext(ctx).Raw(
			`SELECT protocol_object_id, character_master_id, display_awakening_status
			 FROM character_instances
			 WHERE user_id = ? AND character_master_id = ? LIMIT 1`,
			accountID, *profile.FavoriteCharacterMasterID,
		).Scan(&mainCharacter).Error; err != nil {
			return snapshotCoreContext{}, err
		}
	}
	if mainCharacter.ProtocolObjectID == 0 {
		if err := s.c.DB.WithContext(ctx).Raw(
			`SELECT protocol_object_id, character_master_id, display_awakening_status
			 FROM character_instances
			 WHERE user_id = ?
			 ORDER BY CASE WHEN protocol_object_id > 0 THEN protocol_object_id ELSE id END, id
			 LIMIT 1`,
			accountID,
		).Scan(&mainCharacter).Error; err != nil {
			return snapshotCoreContext{}, err
		}
	}

	var wallets []struct {
		CurrencyType int32 `gorm:"column:currency_type"`
		PaidAmount   int64 `gorm:"column:paid_amount"`
		FreeAmount   int64 `gorm:"column:free_amount"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT currency_type, paid_amount, free_amount FROM asset_wallets
		 WHERE user_id = ? AND currency_master_id = 0`,
		accountID,
	).Scan(&wallets).Error; err != nil {
		return snapshotCoreContext{}, err
	}
	var paidJewel, freeJewel, coin int32
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeJewel:
			paidJewel += int32(wallet.PaidAmount)
			freeJewel += int32(wallet.FreeAmount)
		case currencyTypeCoin:
			coin += int32(wallet.FreeAmount + wallet.PaidAmount)
		}
	}

	circleID := ""
	if profile.CircleID != nil {
		circleID = strconv.FormatInt(*profile.CircleID, 10)
	}
	*objects = append(*objects,
		dataObjectUnion(0, &protocol.User{
			Id:                             profile.PublicUserID,
			PlayerRank:                     profile.PlayerRank,
			CurrentRankPoint:               int32(profile.CurrentRankPoint),
			CurrentStamina:                 profile.CurrentStamina,
			MaxStaminaRestoredAt:           unixMilliTime(profile.MaxStaminaRestoredAt),
			PaidJewel:                      paidJewel,
			FreeJewel:                      freeJewel,
			Coin:                           coin,
			PlayerRankLimit:                profile.PlayerRankLimit,
			StaminaRecoverTimesWithJewel:   profile.StaminaRecoverTimesWithJewel,
			CircleUsageRestrictionsEndTime: unixMilliTimeValue(profile.CircleUsageRestrictionsEndAt),
			CircleId:                       circleID,
			GameStartAt:                    unixMilliTime(profile.GameStartAt),
			HashUserId:                     profile.HashUserID,
			BanLevel:                       protocol.BanLevels(profile.BanLevel),
			TutorialStatus:                 protocol.TutorialStatus(profile.TutorialStatus),
			MonthlyPayment:                 int32(profile.MonthlyPayment),
			SplashLastDisplayedAt:          unixMilliTimeValue(profile.SplashLastDisplayedAt),
			IsCapedPlayerRank:              profile.IsCapedPlayerRank,
			RequireCapedPlayerRankAnnounce: profile.RequireCapedPlayerRankAnnounce,
		}),
		dataObjectUnion(1, &protocol.UserProfile{
			Id:                     profile.ProtocolObjectID,
			Name:                   profile.DisplayName,
			Introduction:           profile.Comment,
			MainUCharacterId:       mainCharacter.ProtocolObjectID,
			MNameplateId:           profile.NameplateMasterID,
			MNameColorId:           valueOr(profile.NameColorMasterID, 1),
			MTrophyId1:             profile.TrophyMasterID,
			MTrophyId2:             profile.TrophyMasterID2,
			MTrophyId3:             profile.TrophyMasterID3,
			PlayerRate:             profile.PlayerRateExact,
			IsPublicPlayerRate:     profile.IsPublicPlayerRate,
			LeagueClass:            protocol.LeagueClassTypes(profile.LeagueClass),
			TotalSpCount:           profile.TotalSpCount,
			IsPublicAlbumMainPage:  profile.IsPublicAlbumMainPage,
			MainCharacterMasterId:  mainCharacter.CharacterMasterID,
			DisplayAwakeningStatus: mainCharacter.DisplayAwakeningStatus,
			IsPublicActivityLog:    profile.IsPublicActivityLog,
			NameBaseColorMasterId:  valueOr(profile.NameBaseColorMasterID, 0),
			IconFrameMasterId:      valueOr(profile.IconFrameMasterID, 0),
			HomeSkinMasterId:       valueOr(profile.HomeSkinMasterID, 0),
		}),
		dataObjectUnion(128, &protocol.Currency{
			Id:        profile.ProtocolObjectID,
			Coin:      coin,
			FreeJewel: freeJewel,
			PaidJewel: paidJewel,
		}),
	)

	var preference struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		MultiPartyID     int64 `gorm:"column:multi_party_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, multi_party_id FROM user_preferences WHERE user_id = ?`,
		accountID,
	).Scan(&preference).Error; err != nil {
		return snapshotCoreContext{}, err
	}
	if preference.ProtocolObjectID > 0 {
		var birthDate *time.Time
		if profile.BirthDate != nil && *profile.BirthDate > 0 {
			value := unixMilliTime(*profile.BirthDate)
			birthDate = &value
		}
		*objects = append(*objects, dataObjectUnion(2, &protocol.UserPreference{
			Id:           preference.ProtocolObjectID,
			MultiPartyId: preference.MultiPartyID,
			BirthDate:    birthDate,
		}))
	}

	homePreference, homeBGM, err := s.loadHomeDisplayAndBGM(ctx, accountID)
	if err != nil {
		return snapshotCoreContext{}, err
	}
	if homePreference != nil {
		*objects = append(*objects, dataObjectUnion(3, homePreference))
	}
	if homeBGM != nil {
		*objects = append(*objects, dataObjectUnion(161, homeBGM))
	}

	if err := s.appendCoreDerivedUserData(ctx, accountID, profile.PublicUserID, objects); err != nil {
		return snapshotCoreContext{}, err
	}

	var album struct {
		ProtocolObjectID   int64 `gorm:"column:protocol_object_id"`
		Level              int32 `gorm:"column:level"`
		PublishPageNumber  int32 `gorm:"column:publish_page_number"`
		CurrentPresetOrder int32 `gorm:"column:current_preset_order"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, level, publish_page_number, current_preset_order
		 FROM user_album_states WHERE user_id = ?`,
		accountID,
	).Scan(&album).Error; err != nil {
		return snapshotCoreContext{}, err
	}
	if album.ProtocolObjectID > 0 {
		*objects = append(*objects, dataObjectUnion(124, &protocol.Album{
			Id:                 album.ProtocolObjectID,
			Level:              album.Level,
			PublishPageNumber:  album.PublishPageNumber,
			CurrentPresetOrder: album.CurrentPresetOrder,
		}))
	}

	var invitation struct {
		InvitationCode string `gorm:"column:invitation_code"`
		InvitedBy      *int64 `gorm:"column:invited_by_user_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT invitation_code, invited_by_user_id FROM friend_invitation_states WHERE user_id = ?`,
		accountID,
	).Scan(&invitation).Error; err != nil {
		return snapshotCoreContext{}, err
	}
	if invitation.InvitationCode != "" {
		*objects = append(*objects, dataObjectUnion(179, &protocol.FriendInvitation{
			Id:                          profile.ProtocolObjectID,
			InvitationCode:              invitation.InvitationCode,
			HasInputOtherInvitationCode: invitation.InvitedBy != nil,
		}))
	}
	return snapshotCoreContext{publicUserID: profile.PublicUserID}, nil
}

func (s *UserDataService) appendCoreDerivedUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	var notificationState struct {
		ImportantReadAt *int64 `gorm:"column:important_read_at"`
		UpdateReadAt    *int64 `gorm:"column:update_read_at"`
		BugReadAt       *int64 `gorm:"column:bug_read_at"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT important_read_at, update_read_at, bug_read_at
		 FROM user_notification_states WHERE user_id = ?`,
		accountID,
	).Scan(&notificationState).Error; err != nil {
		return err
	}
	*objects = append(*objects, dataObjectUnion(94, &protocol.Notification{
		Id:              publicUserID,
		ImportantReadAt: unixMilliTimeValue(notificationState.ImportantReadAt),
		UpdateReadAt:    unixMilliTimeValue(notificationState.UpdateReadAt),
		BugReadAt:       unixMilliTimeValue(notificationState.BugReadAt),
	}))

	var bonus struct {
		ExperienceBonus     float64 `gorm:"column:experience_bonus"`
		LessonStarRankBonus float64 `gorm:"column:lesson_star_rank_bonus"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT
			COALESCE(MAX(CASE WHEN bonus_type = 1 THEN value END), 0) AS experience_bonus,
			COALESCE(MAX(CASE WHEN bonus_type = 2 THEN value END), 0) AS lesson_star_rank_bonus
		 FROM user_bonuses WHERE user_id = ?`,
		accountID,
	).Scan(&bonus).Error; err != nil {
		return err
	}
	*objects = append(*objects, dataObjectUnion(67, &protocol.UserBonus{
		Id:                  publicUserID,
		ExperienceBonus:     float32(bonus.ExperienceBonus),
		LessonStarRankBonus: float32(bonus.LessonStarRankBonus),
	}))

	var limits []struct {
		LimitType    int32  `gorm:"column:limit_type"`
		PeriodKey    string `gorm:"column:period_key"`
		CurrentValue int64  `gorm:"column:current_value"`
		MaximumValue *int64 `gorm:"column:maximum_value"`
		UpdatedAt    int64  `gorm:"column:updated_at"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT limit_type, period_key, current_value, maximum_value, updated_at
		 FROM user_limits WHERE user_id = ? ORDER BY updated_at DESC`,
		accountID,
	).Scan(&limits).Error; err != nil {
		return err
	}
	periodKey := s.c.Clock.NowUTC().UTC().Format("2006-01-02")
	var autoPlayTimes, musicCourseTimes, photoLimit, photoLimitTimes, accessoryLimit, accessoryLimitTimes int32
	var lastLimitUpdatedAt *int64
	var latestPhoto, latestAccessory *struct {
		CurrentValue int64
		MaximumValue int64
	}
	for _, row := range limits {
		if lastLimitUpdatedAt == nil || row.UpdatedAt > *lastLimitUpdatedAt {
			value := row.UpdatedAt
			lastLimitUpdatedAt = &value
		}
		switch row.LimitType {
		case 1:
			if row.PeriodKey == periodKey {
				autoPlayTimes += int32(row.CurrentValue)
			}
		case 3:
			if row.PeriodKey == periodKey {
				musicCourseTimes += int32(row.CurrentValue)
			}
		case 10:
			if latestPhoto == nil {
				latestPhoto = &struct {
					CurrentValue int64
					MaximumValue int64
				}{CurrentValue: row.CurrentValue, MaximumValue: valueOr(row.MaximumValue, 0)}
			}
		case 11:
			if latestAccessory == nil {
				latestAccessory = &struct {
					CurrentValue int64
					MaximumValue int64
				}{CurrentValue: row.CurrentValue, MaximumValue: valueOr(row.MaximumValue, 0)}
			}
		}
	}
	if latestPhoto != nil {
		photoLimit = int32(latestPhoto.MaximumValue)
		photoLimitTimes = int32(latestPhoto.CurrentValue)
	}
	if latestAccessory != nil {
		accessoryLimit = int32(latestAccessory.MaximumValue)
		accessoryLimitTimes = int32(latestAccessory.CurrentValue)
	}

	var dailyLessonTimes int64
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT COALESCE(SUM(play_count), 0) FROM daily_lesson_states
		 WHERE user_id = ? AND period_key = ?`,
		accountID, periodKey,
	).Scan(&dailyLessonTimes).Error; err != nil {
		return err
	}
	*objects = append(*objects, dataObjectUnion(109, &protocol.DailyLimit{
		Id:                            publicUserID,
		AutoPlayTimes:                 autoPlayTimes,
		DailyLessonTimes:              int32(dailyLessonTimes),
		LastRefreshedAt:               unixMilliTimePtr(lastLimitUpdatedAt),
		MusicCourseFreeChallengeTimes: musicCourseTimes,
	}))
	*objects = append(*objects, dataObjectUnion(40, &protocol.DailyLesson{
		TimesLeft: maxInt32Value(0, 1-int32(dailyLessonTimes)),
	}))
	*objects = append(*objects, dataObjectUnion(138, &protocol.Limit{
		Id:                                     publicUserID,
		AdditionalAcquirablePhotoLimit:         photoLimit,
		AcquirablePhotoLimitIncreasedTimes:     photoLimitTimes,
		AdditionalAcquirableAccessoryLimit:     accessoryLimit,
		AcquirableAccessoryLimitIncreasedTimes: accessoryLimitTimes,
	}))

	var restriction struct {
		MultiLiveRestrictionEndAt *int64 `gorm:"column:multi_live_restriction_end_at"`
		ReadMultiLiveDialog       bool   `gorm:"column:read_multi_live_dialog"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT multi_live_restriction_end_at, read_multi_live_dialog
		 FROM user_restriction_states WHERE user_id = ?`,
		accountID,
	).Scan(&restriction).Error; err != nil {
		return err
	}
	var readDialog *bool
	if restriction.MultiLiveRestrictionEndAt != nil || restriction.ReadMultiLiveDialog {
		value := restriction.ReadMultiLiveDialog
		readDialog = &value
	}
	*objects = append(*objects, dataObjectUnion(148, &protocol.Restriction{
		Id:                             publicUserID,
		MultiLiveRestrictionFinishedAt: unixMilliTimePtr(restriction.MultiLiveRestrictionEndAt),
		ReadMultiLiveRestrictionDialog: readDialog,
	}))
	return nil
}

type snapshotCharacterRow struct {
	ID                           int64  `gorm:"column:id"`
	ProtocolObjectID             int64  `gorm:"column:protocol_object_id"`
	CharacterMasterID            int64  `gorm:"column:character_master_id"`
	CharacterBaseID              int64  `gorm:"column:character_base_id"`
	CharacterBaseMasterID        int64  `gorm:"column:character_base_master_id"`
	CostumeMasterID              *int64 `gorm:"column:costume_master_id"`
	Level                        int32  `gorm:"column:level"`
	Experience                   int64  `gorm:"column:experience"`
	StarRank                     int32  `gorm:"column:star_rank"`
	TotalStarPoint               int64  `gorm:"column:total_star_point"`
	TalentStage                  int32  `gorm:"column:talent_stage"`
	AwakeningLevel               int32  `gorm:"column:awakening_level"`
	SenseLevel                   int32  `gorm:"column:sense_level"`
	KeyMissionLevel              int32  `gorm:"column:key_mission_level"`
	PortalCharacterID            int64  `gorm:"column:portal_character_id"`
	PortalDisplayAwakeningStatus bool   `gorm:"column:portal_display_awakening_status"`
	ReadEpisodeOrder             int32  `gorm:"column:read_episode_order"`
	ReleasedEpisodeOrder         int32  `gorm:"column:released_episode_order"`
	DisplayAwakeningStatus       bool   `gorm:"column:display_awakening_status"`
	SecondaryCharacterBaseID     *int64 `gorm:"column:secondary_character_base_id"`
	SecondarySenseLevel          int32  `gorm:"column:secondary_sense_level"`
	SelectionType                int32  `gorm:"column:selection_type"`
	Favorite                     bool   `gorm:"column:favorite"`
}

func (s *UserDataService) appendCharacterUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var characters []snapshotCharacterRow
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT id, protocol_object_id, character_master_id,
		        COALESCE(character_base_id, 0) AS character_base_id,
		        COALESCE(character_base_master_id, 0) AS character_base_master_id,
		        costume_master_id, level, experience, star_rank, total_star_point,
		        talent_stage, awakening_level, sense_level, key_mission_level,
		        portal_character_id, portal_display_awakening_status,
		        read_episode_order, released_episode_order, display_awakening_status,
		        secondary_character_base_id, secondary_sense_level,
		        selection_type, favorite
		 FROM character_instances WHERE user_id = ? ORDER BY protocol_object_id, id`,
		accountID,
	).Scan(&characters).Error; err != nil {
		return err
	}

	groups := map[int64][]snapshotCharacterRow{}
	baseOrder := make([]int64, 0)
	for _, character := range characters {
		baseMasterID := character.CharacterBaseMasterID
		if _, ok := groups[baseMasterID]; !ok {
			baseOrder = append(baseOrder, baseMasterID)
		}
		groups[baseMasterID] = append(groups[baseMasterID], character)
	}
	sort.Slice(baseOrder, func(i, j int) bool { return baseOrder[i] < baseOrder[j] })
	for _, baseMasterID := range baseOrder {
		group := groups[baseMasterID]
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].Favorite != group[j].Favorite {
				return group[i].Favorite
			}
			return group[i].ProtocolObjectID < group[j].ProtocolObjectID
		})
		basis := group[0]
		baseProtocolID := int64(0)
		for _, character := range group {
			if character.CharacterBaseID > 0 &&
				(baseProtocolID == 0 || character.CharacterBaseID < baseProtocolID) {
				baseProtocolID = character.CharacterBaseID
			}
		}
		starRank := int32(0)
		totalStarPoint := int64(0)
		keyMissionLevel := int32(0)
		for _, character := range group {
			if character.StarRank > starRank {
				starRank = character.StarRank
			}
			if character.TotalStarPoint > totalStarPoint {
				totalStarPoint = character.TotalStarPoint
			}
			if character.KeyMissionLevel > keyMissionLevel {
				keyMissionLevel = character.KeyMissionLevel
			}
		}
		portalCharacterID := basis.CharacterMasterID
		for _, character := range group {
			if basis.PortalCharacterID > 0 &&
				(character.CharacterMasterID == basis.PortalCharacterID ||
					character.ProtocolObjectID == basis.PortalCharacterID) {
				portalCharacterID = character.CharacterMasterID
				break
			}
		}
		*objects = append(*objects, dataObjectUnion(5, &protocol.CharacterBase{
			Id:                           baseProtocolID,
			CharacterBaseMasterId:        baseMasterID,
			StarRank:                     starRank,
			TotalStarPoint:               int32(totalStarPoint),
			CostumeMasterId:              basis.CostumeMasterID,
			KeyMissionLevel:              keyMissionLevel,
			PortalCharacterId:            portalCharacterID,
			PortalDisplayAwakeningStatus: basis.PortalDisplayAwakeningStatus,
		}))
		sort.SliceStable(group, func(i, j int) bool {
			return group[i].ProtocolObjectID < group[j].ProtocolObjectID
		})
		for _, character := range group {
			*objects = append(*objects, dataObjectUnion(4, &protocol.Character{
				Id:                       character.ProtocolObjectID,
				CharacterMasterId:        character.CharacterMasterID,
				Level:                    character.Level,
				CurrentExperience:        int32(character.Experience),
				TalentStage:              character.TalentStage,
				AwakeningPhase:           character.AwakeningLevel,
				CharacterBaseId:          baseProtocolID,
				SenseLevel:               character.SenseLevel,
				ReadEpisodeOrder:         protocol.CharacterEpisodeOrder(character.ReadEpisodeOrder),
				ReleasedEpisodeOrder:     protocol.CharacterEpisodeOrder(character.ReleasedEpisodeOrder),
				DisplayAwakeningStatus:   character.DisplayAwakeningStatus,
				SecondaryCharacterBaseId: character.SecondaryCharacterBaseID,
				SecondarySenseLevel:      character.SecondarySenseLevel,
				SelectionType:            protocol.CharacterSelectionTypes(character.SelectionType),
				IsFavorite:               character.Favorite,
			}))
		}
	}

	var costumes []struct {
		ID              int64 `gorm:"column:id"`
		CostumeMasterID int64 `gorm:"column:costume_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT id, costume_master_id FROM costume_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&costumes).Error; err != nil {
		return err
	}
	for _, costume := range costumes {
		*objects = append(*objects, dataObjectUnion(43, &protocol.Costume{
			Id:              costume.ID,
			CostumeMasterId: costume.CostumeMasterID,
		}))
	}

	if err := s.appendCharacterLessons(ctx, accountID, characters, objects); err != nil {
		return err
	}
	if err := s.appendCharacterMissions(ctx, accountID, characters, objects); err != nil {
		return err
	}
	if err := s.appendLinkCharacters(ctx, accountID, objects); err != nil {
		return err
	}
	return nil
}

func (s *UserDataService) appendCharacterLessons(ctx context.Context, accountID int64, characters []snapshotCharacterRow, objects *[]protocol.IDataObjectUnion) error {
	firstCharacterByBase := map[int64]int64{}
	for _, character := range characters {
		if character.CharacterBaseMasterID <= 0 {
			continue
		}
		current := firstCharacterByBase[character.CharacterBaseMasterID]
		if current == 0 || character.ProtocolObjectID < current {
			firstCharacterByBase[character.CharacterBaseMasterID] = character.ProtocolObjectID
		}
	}

	var rows []struct {
		CharacterBaseMasterID   int64  `gorm:"column:character_base_master_id"`
		BestScore               int64  `gorm:"column:best_score"`
		LeaderPosition          int32  `gorm:"column:leader_position"`
		RewardReceivedHighScore int64  `gorm:"column:reward_received_high_score"`
		Position                *int32 `gorm:"column:position"`
		CharacterProtocolID     *int64 `gorm:"column:character_protocol_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT l.character_base_master_id, l.best_score, l.leader_position,
		        l.reward_received_high_score, s.position,
		        c.protocol_object_id AS character_protocol_id
		 FROM user_character_lessons l
		 LEFT JOIN user_character_lesson_slots s
		   ON s.user_id = l.user_id AND s.character_base_master_id = l.character_base_master_id
		 LEFT JOIN character_instances c ON c.id = s.character_instance_id
		 WHERE l.user_id = ?
		 ORDER BY l.character_base_master_id, s.position`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	byBase := map[int64][]struct {
		CharacterBaseMasterID   int64  `gorm:"column:character_base_master_id"`
		BestScore               int64  `gorm:"column:best_score"`
		LeaderPosition          int32  `gorm:"column:leader_position"`
		RewardReceivedHighScore int64  `gorm:"column:reward_received_high_score"`
		Position                *int32 `gorm:"column:position"`
		CharacterProtocolID     *int64 `gorm:"column:character_protocol_id"`
	}{}
	for _, row := range rows {
		byBase[row.CharacterBaseMasterID] = append(byBase[row.CharacterBaseMasterID], row)
	}
	baseIDs := make([]int64, 0, len(firstCharacterByBase)+len(byBase))
	seen := map[int64]bool{}
	for baseID := range firstCharacterByBase {
		seen[baseID] = true
		baseIDs = append(baseIDs, baseID)
	}
	for baseID := range byBase {
		if !seen[baseID] {
			baseIDs = append(baseIDs, baseID)
		}
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
	for _, baseID := range baseIDs {
		lessonRows := byBase[baseID]
		bestScore := int64(0)
		leaderPosition := int32(0)
		rewardHighScore := int64(0)
		if len(lessonRows) > 0 {
			bestScore = lessonRows[0].BestScore
			leaderPosition = lessonRows[0].LeaderPosition
			rewardHighScore = lessonRows[0].RewardReceivedHighScore
		}
		slotCharacters := map[int32]int64{}
		for _, row := range lessonRows {
			if row.Position != nil && *row.Position >= 1 && *row.Position <= 5 && row.CharacterProtocolID != nil {
				slotCharacters[*row.Position] = *row.CharacterProtocolID
			}
		}
		if _, ok := slotCharacters[1]; !ok {
			if first := firstCharacterByBase[baseID]; first > 0 {
				slotCharacters[1] = first
			}
		}
		if leaderPosition < 1 || leaderPosition > 5 || slotCharacters[leaderPosition] == 0 {
			leaderPosition = 1
			if slotCharacters[1] == 0 {
				leaderPosition = 0
			}
		}
		slots := make([]*protocol.CharacterLessonSlot, 0, defaultPartySlotCount)
		for position := int32(1); position <= defaultPartySlotCount; position++ {
			var characterID *int64
			if value := slotCharacters[position]; value > 0 {
				characterID = &value
			}
			slots = append(slots, &protocol.CharacterLessonSlot{
				Position:       position,
				SetCharacterId: characterID,
			})
		}
		*objects = append(*objects, dataObjectUnion(39, &protocol.CharacterLesson{
			CharacterBaseMasterId:   baseID,
			SetCharacters:           slots,
			BestScore:               bestScore,
			LeaderPosition:          leaderPosition,
			RewardReceivedHighScore: rewardHighScore,
		}))
	}
	return nil
}

func (s *UserDataService) appendCharacterMissions(
	ctx context.Context,
	accountID int64,
	characters []snapshotCharacterRow,
	objects *[]protocol.IDataObjectUnion,
) error {
	var rows []struct {
		CharacterInstanceID      int64 `gorm:"column:character_instance_id"`
		CharacterBaseMasterID    int64 `gorm:"column:character_base_master_id"`
		CharacterMissionMasterID int64 `gorm:"column:mission_master_id"`
		ProtocolObjectID         int64 `gorm:"column:protocol_object_id"`
		CurrentStageMasterID     int64 `gorm:"column:current_stage_master_id"`
		CurrentCount             int64 `gorm:"column:progress"`
		ClearedStageOrder        int32 `gorm:"column:cleared_stage_order"`
		RewardReceivedStageOrder int32 `gorm:"column:reward_received_stage_order"`
		CompletedLevel           int32 `gorm:"column:completed_level"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT m.character_instance_id, COALESCE(c.character_base_master_id, 0) AS character_base_master_id,
		        m.mission_master_id, m.protocol_object_id, m.current_stage_master_id,
		        m.progress, m.cleared_stage_order, m.reward_received_stage_order,
		        m.completed_level
		 FROM character_missions m
		 JOIN character_instances c ON c.id = m.character_instance_id
		 WHERE m.user_id = ?`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	type missionKey struct {
		baseID    int64
		missionID int64
	}
	best := map[missionKey]struct {
		CharacterInstanceID      int64 `gorm:"column:character_instance_id"`
		CharacterBaseMasterID    int64 `gorm:"column:character_base_master_id"`
		CharacterMissionMasterID int64 `gorm:"column:mission_master_id"`
		ProtocolObjectID         int64 `gorm:"column:protocol_object_id"`
		CurrentStageMasterID     int64 `gorm:"column:current_stage_master_id"`
		CurrentCount             int64 `gorm:"column:progress"`
		ClearedStageOrder        int32 `gorm:"column:cleared_stage_order"`
		RewardReceivedStageOrder int32 `gorm:"column:reward_received_stage_order"`
		CompletedLevel           int32 `gorm:"column:completed_level"`
	}{}
	for _, row := range rows {
		if row.CharacterBaseMasterID <= 0 || row.CharacterMissionMasterID <= 0 {
			continue
		}
		key := missionKey{baseID: row.CharacterBaseMasterID, missionID: row.CharacterMissionMasterID}
		existing, ok := best[key]
		if !ok || row.CurrentCount > existing.CurrentCount ||
			(row.CurrentCount == existing.CurrentCount && row.ClearedStageOrder > existing.ClearedStageOrder) ||
			(row.CurrentCount == existing.CurrentCount && row.ClearedStageOrder == existing.ClearedStageOrder && row.RewardReceivedStageOrder > existing.RewardReceivedStageOrder) ||
			(row.CurrentCount == existing.CurrentCount && row.ClearedStageOrder == existing.ClearedStageOrder && row.RewardReceivedStageOrder == existing.RewardReceivedStageOrder && row.CompletedLevel > existing.CompletedLevel) ||
			(row.CurrentCount == existing.CurrentCount && row.ClearedStageOrder == existing.ClearedStageOrder && row.RewardReceivedStageOrder == existing.RewardReceivedStageOrder && row.CompletedLevel == existing.CompletedLevel && row.ProtocolObjectID > existing.ProtocolObjectID) {
			best[key] = row
		}
	}
	keys := make([]missionKey, 0, len(best))
	for key := range best {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].baseID == keys[j].baseID {
			return keys[i].missionID < keys[j].missionID
		}
		return keys[i].baseID < keys[j].baseID
	})

	md := s.c.masterDatabase()
	var characterBases map[int64]protocol.CharacterBaseMaster
	var categories map[int64]protocol.CharacterMissionCategoryLevelMaster
	var stagesByID map[int64]*protocol.CharacterMissionStageMaster
	var stagesByMission map[int64][]*protocol.CharacterMissionStageMaster
	keyLevels := make(map[int64]int32)
	for _, character := range characters {
		if character.CharacterBaseMasterID <= 0 {
			continue
		}
		keyLevel, ok := keyLevels[character.CharacterBaseMasterID]
		if !ok || character.KeyMissionLevel > keyLevel {
			keyLevels[character.CharacterBaseMasterID] = character.KeyMissionLevel
		}
	}
	if md != nil {
		characterBases = make(map[int64]protocol.CharacterBaseMaster)
		if md.CharacterBaseMaster != nil {
			for _, master := range md.CharacterBaseMaster.All() {
				if master.Id > 0 {
					characterBases[master.Id] = master
				}
			}
		}
		categories = make(map[int64]protocol.CharacterMissionCategoryLevelMaster)
		if md.CharacterMissionCategoryLevelMaster != nil {
			for _, master := range md.CharacterMissionCategoryLevelMaster.All() {
				if master.Id > 0 {
					categories[master.Id] = master
				}
			}
		}
		stagesByID = make(map[int64]*protocol.CharacterMissionStageMaster)
		stagesByMission = make(map[int64][]*protocol.CharacterMissionStageMaster)
		if md.CharacterMissionMaster != nil {
			for _, master := range md.CharacterMissionMaster.All() {
				for _, stage := range master.Stages {
					if stage == nil || stage.Id <= 0 || stage.CharacterMissionMasterId <= 0 {
						continue
					}
					if _, ok := categories[stage.CharacterMissionCategoryLevelMasterId]; !ok {
						continue
					}
					stagesByID[stage.Id] = stage
					stagesByMission[stage.CharacterMissionMasterId] = append(
						stagesByMission[stage.CharacterMissionMasterId],
						stage,
					)
				}
			}
		}
	}
	now := s.c.Clock.NowUTC()
	for _, key := range keys {
		row := best[key]
		if md != nil {
			base, ok := characterBases[row.CharacterBaseMasterID]
			if !ok || base.CharacterBaseType == protocol.CharacterBaseTypes_Collaboration {
				continue
			}
			keyLevel, ok := keyLevels[row.CharacterBaseMasterID]
			if !ok {
				continue
			}
			stage, ok := stagesByID[row.CurrentStageMasterID]
			if !ok || stage.CharacterMissionMasterId != row.CharacterMissionMasterID {
				continue
			}
			category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
			if !ok {
				continue
			}
			supportsSense := base.Id != 401
			if category.Level > keyLevel+1 {
				unlockedCount := 0
				hasFutureStage := false
				for _, candidate := range stagesByMission[row.CharacterMissionMasterID] {
					if !supportsSense && candidate.ExclusionNoSenseCharacter {
						continue
					}
					candidateCategory, ok := categories[candidate.CharacterMissionCategoryLevelMasterId]
					if !ok || candidateCategory.Level > keyLevel+1 {
						continue
					}
					unlockedCount++
					if candidate.StageOrder > row.RewardReceivedStageOrder {
						hasFutureStage = true
					}
				}
				if unlockedCount == 0 || hasFutureStage {
					continue
				}
			}
			if !category.StartDate.IsZero() && now.Before(masterJSTInstant(category.StartDate)) {
				continue
			}
			if !category.EndDate.IsZero() && !now.Before(masterJSTInstant(category.EndDate)) {
				continue
			}
			if !supportsSense && stage.ExclusionNoSenseCharacter {
				continue
			}
		}
		*objects = append(*objects, dataObjectUnion(96, &protocol.CharacterMission{
			Id:                       row.ProtocolObjectID,
			CharacterBaseMasterId:    row.CharacterBaseMasterID,
			CharacterMissionMasterId: row.CharacterMissionMasterID,
			CurrentStageMasterId:     row.CurrentStageMasterID,
			CurrentCount:             row.CurrentCount,
			ClearedStageOrder:        row.ClearedStageOrder,
			RewardReceivedStageOrder: row.RewardReceivedStageOrder,
			CompletedLevel:           row.CompletedLevel,
		}))
	}
	return nil
}

func (s *UserDataService) appendLinkCharacters(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var rows []struct {
		CharacterBaseMasterID       int64  `gorm:"column:character_base_master_id"`
		LinkedCharacterBaseMasterID *int64 `gorm:"column:linked_character_base_master_id"`
		CompanyMasterID             int64  `gorm:"column:company_master_id"`
		RewardReceivedMaxRank       int32  `gorm:"column:reward_received_max_rank"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT character_base_master_id, linked_character_base_master_id,
		        company_master_id, reward_received_max_rank
		 FROM character_links WHERE user_id = ? ORDER BY character_base_master_id`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		*objects = append(*objects, dataObjectUnion(162, &protocol.LinkCharacter{
			Id:                          row.CharacterBaseMasterID,
			CharacterBaseMasterId:       row.CharacterBaseMasterID,
			CompanyMasterId:             row.CompanyMasterID,
			LinkedCharacterBaseMasterId: row.LinkedCharacterBaseMasterID,
			RewardReceivedMaxRank:       row.RewardReceivedMaxRank,
		}))
	}
	return nil
}

func (s *UserDataService) appendAssetUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	var favoriteCostumes []struct {
		CharacterBaseMasterID int64 `gorm:"column:character_base_master_id"`
		CostumeMasterID       int64 `gorm:"column:costume_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT character_base_master_id, costume_master_id
		 FROM costume_favorites WHERE user_id = ?
		 ORDER BY character_base_master_id, costume_master_id`,
		accountID,
	).Scan(&favoriteCostumes).Error; err != nil {
		return err
	}
	favoriteByBase := map[int64][]int64{}
	baseOrder := make([]int64, 0)
	for _, row := range favoriteCostumes {
		if _, ok := favoriteByBase[row.CharacterBaseMasterID]; !ok {
			baseOrder = append(baseOrder, row.CharacterBaseMasterID)
		}
		favoriteByBase[row.CharacterBaseMasterID] = append(
			favoriteByBase[row.CharacterBaseMasterID], row.CostumeMasterID,
		)
	}
	sort.Slice(baseOrder, func(i, j int) bool { return baseOrder[i] < baseOrder[j] })
	for _, baseID := range baseOrder {
		*objects = append(*objects, dataObjectUnion(191, &protocol.FavoriteCostume{
			Id:                       baseID,
			CharacterBaseMasterId:    baseID,
			FavoriteCostumeMasterIds: favoriteByBase[baseID],
		}))
	}

	var stacks []struct {
		ItemType         int32 `gorm:"column:item_type"`
		ItemMasterID     int64 `gorm:"column:item_master_id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		Quantity         int64 `gorm:"column:quantity"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT item_type, item_master_id, COALESCE(protocol_object_id, 0) AS protocol_object_id, quantity
		 FROM asset_item_stacks WHERE user_id = ? AND quantity > 0
		 ORDER BY item_type, item_master_id`,
		accountID,
	).Scan(&stacks).Error; err != nil {
		return err
	}
	stacksByType := map[int32][]struct {
		ItemType         int32 `gorm:"column:item_type"`
		ItemMasterID     int64 `gorm:"column:item_master_id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		Quantity         int64 `gorm:"column:quantity"`
	}{}
	for _, row := range stacks {
		stacksByType[row.ItemType] = append(stacksByType[row.ItemType], row)
	}
	possessionIDs := func(itemType int32) []int64 {
		rows := stacksByType[itemType]
		out := make([]int64, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.ItemMasterID)
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out
	}
	for _, row := range stacksByType[int32(protocol.ThingTypes_Item)] {
		*objects = append(*objects, dataObjectUnion(27, &protocol.Item{
			Id:           row.ItemMasterID,
			ItemMasterId: row.ItemMasterID,
			Stock:        int32(row.Quantity),
		}))
	}

	var favoriteStampIDs []int64
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT stamp_master_id FROM favorite_stamps
		 WHERE user_id = ? ORDER BY ordinal`,
		accountID,
	).Scan(&favoriteStampIDs).Error; err != nil {
		return err
	}
	*objects = append(*objects, dataObjectUnion(47, &protocol.Stamp{
		Id:                     publicUserID,
		StampMasterIds:         possessionIDs(int32(protocol.ThingTypes_Stamp)),
		FavoriteStampMasterIds: favoriteStampIDs,
	}))

	for _, row := range stacksByType[int32(protocol.ThingTypes_Nameplate)] {
		objectID := row.ProtocolObjectID
		if objectID <= 0 {
			objectID = row.ItemMasterID
		}
		*objects = append(*objects, dataObjectUnion(45, &protocol.Nameplate{
			Id:                objectID,
			NamePlateMasterId: row.ItemMasterID,
		}))
	}
	for _, row := range stacksByType[int32(protocol.ThingTypes_Decoration)] {
		objectID := row.ProtocolObjectID
		if objectID <= 0 {
			objectID = row.ItemMasterID
		}
		*objects = append(*objects, dataObjectUnion(129, &protocol.Decoration{
			Id:                 objectID,
			DecorationMasterId: row.ItemMasterID,
		}))
	}
	for _, row := range stacksByType[int32(protocol.ThingTypes_AlbumTheme)] {
		objectID := row.ProtocolObjectID
		if objectID <= 0 {
			objectID = row.ItemMasterID
		}
		*objects = append(*objects, dataObjectUnion(152, &protocol.AlbumTheme{
			Id:                 objectID,
			AlbumThemeMasterId: row.ItemMasterID,
		}))
	}
	for _, itemType := range []int32{
		int32(protocol.ThingTypes_NameColor),
		int32(protocol.ThingTypes_Bomb),
		int32(protocol.ThingTypes_Note),
		int32(protocol.ThingTypes_NameBaseColor),
		int32(protocol.ThingTypes_IconFrame),
		int32(protocol.ThingTypes_HomeSkin),
	} {
		ids := possessionIDs(itemType)
		if len(ids) == 0 {
			continue
		}
		switch protocol.ThingTypes(itemType) {
		case protocol.ThingTypes_NameColor:
			*objects = append(*objects, dataObjectUnion(44, &protocol.NameColor{
				Id:                 publicUserID,
				NameColorMasterIds: ids,
			}))
		case protocol.ThingTypes_Bomb:
			*objects = append(*objects, dataObjectUnion(42, &protocol.Bomb{
				Id:            publicUserID,
				BombMasterIds: ids,
			}))
		case protocol.ThingTypes_Note:
			*objects = append(*objects, dataObjectUnion(46, &protocol.Note{
				Id:            publicUserID,
				NoteMasterIds: ids,
			}))
		case protocol.ThingTypes_NameBaseColor:
			*objects = append(*objects, dataObjectUnion(181, &protocol.NameBaseColor{
				Id:                     publicUserID,
				NameBaseColorMasterIds: ids,
			}))
		case protocol.ThingTypes_IconFrame:
			*objects = append(*objects, dataObjectUnion(182, &protocol.IconFrame{
				Id:                 publicUserID,
				IconFrameMasterIds: ids,
			}))
		case protocol.ThingTypes_HomeSkin:
			*objects = append(*objects, dataObjectUnion(189, &protocol.HomeSkin{
				Id:                publicUserID,
				HomeSkinMasterIds: ids,
			}))
		}
	}

	var posters []struct {
		ID                           int64 `gorm:"column:id"`
		PosterMasterID               int64 `gorm:"column:poster_master_id"`
		Level                        int32 `gorm:"column:level"`
		BreakthroughPhase            int32 `gorm:"column:breakthrough_phase"`
		ReleasedEpisode              int32 `gorm:"column:released_episode"`
		ItemConsumeBreakthroughCount int32 `gorm:"column:item_consume_breakthrough_count"`
		Favorite                     bool  `gorm:"column:favorite"`
		AlternativeImagePattern      int32 `gorm:"column:alternative_image_pattern"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT id, poster_master_id, level, breakthrough_phase, released_episode,
		        item_consume_breakthrough_count, favorite, alternative_image_pattern
		 FROM poster_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&posters).Error; err != nil {
		return err
	}
	for _, poster := range posters {
		*objects = append(*objects, dataObjectUnion(11, &protocol.Poster{
			Id:                           poster.ID,
			PosterMasterId:               poster.PosterMasterID,
			Level:                        poster.Level,
			BreakthroughPhase:            poster.BreakthroughPhase,
			ReleasedEpisode:              protocol.PosterEpisodeTypes(poster.ReleasedEpisode),
			ItemConsumeBreakThroughCount: poster.ItemConsumeBreakthroughCount,
			IsFavorite:                   poster.Favorite,
			AlternativeImagePattern:      poster.AlternativeImagePattern,
		}))
	}

	referenceCounts := map[int64]int32{}
	var accessoryRefs []struct {
		AccessoryInstanceID int64 `gorm:"column:accessory_instance_id"`
		Count               int32 `gorm:"column:count"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT ps.accessory_instance_id, COUNT(*)::integer AS count
		 FROM party_slots ps JOIN parties p ON p.id = ps.party_id
		 WHERE p.user_id = ? AND ps.accessory_instance_id IS NOT NULL
		 GROUP BY ps.accessory_instance_id`,
		accountID,
	).Scan(&accessoryRefs).Error; err != nil {
		return err
	}
	for _, row := range accessoryRefs {
		referenceCounts[row.AccessoryInstanceID] += row.Count
	}
	accessoryRefs = nil
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT ps.accessory_instance_id, COUNT(*)::integer AS count
		 FROM triple_cast_party_slots ps JOIN triple_cast_parties p ON p.id = ps.party_id
		 WHERE p.user_id = ? AND ps.accessory_instance_id IS NOT NULL
		 GROUP BY ps.accessory_instance_id`,
		accountID,
	).Scan(&accessoryRefs).Error; err != nil {
		return err
	}
	for _, row := range accessoryRefs {
		referenceCounts[row.AccessoryInstanceID] += row.Count
	}

	var accessories []struct {
		ID                        int64  `gorm:"column:id"`
		AccessoryMasterID         int64  `gorm:"column:accessory_master_id"`
		Level                     int32  `gorm:"column:level"`
		Locked                    bool   `gorm:"column:locked"`
		Favorite                  bool   `gorm:"column:favorite"`
		EffectIDsMsgpack          []byte `gorm:"column:effect_ids_msgpack"`
		ImportedReferenceCounting *int32 `gorm:"column:imported_reference_counting"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT id, accessory_master_id, level, locked, favorite,
		        effect_ids_msgpack, imported_reference_counting
		 FROM accessory_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&accessories).Error; err != nil {
		return err
	}
	for _, accessory := range accessories {
		referenceCounting := referenceCounts[accessory.ID]
		if accessory.ImportedReferenceCounting != nil {
			referenceCounting = *accessory.ImportedReferenceCounting
		}
		var effects []int64
		if len(accessory.EffectIDsMsgpack) > 0 {
			_ = msgpack.Unmarshal(accessory.EffectIDsMsgpack, &effects)
		}
		*objects = append(*objects, dataObjectUnion(26, &protocol.Accessory{
			Id:                accessory.ID,
			AccessoryMasterId: accessory.AccessoryMasterID,
			Level:             accessory.Level,
			Locked:            accessory.Locked,
			AccessoryEffects:  effects,
			ReferenceCounting: referenceCounting,
			IsFavorite:        accessory.Favorite,
		}))
	}

	var trophies []struct {
		ProtocolObjectID    int64 `gorm:"column:protocol_object_id"`
		TrophyMasterID      int64 `gorm:"column:trophy_master_id"`
		TrophyGroupMasterID int64 `gorm:"column:trophy_group_master_id"`
		CurrentOrder        int32 `gorm:"column:current_order"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, trophy_master_id, trophy_group_master_id, current_order
		 FROM user_trophies WHERE user_id = ? ORDER BY protocol_object_id`,
		accountID,
	).Scan(&trophies).Error; err != nil {
		return err
	}
	for _, trophy := range trophies {
		*objects = append(*objects, dataObjectUnion(63, &protocol.Trophy{
			Id:                  trophy.ProtocolObjectID,
			TrophyMasterId:      trophy.TrophyMasterID,
			TrophyGroupMasterId: trophy.TrophyGroupMasterID,
			CurrentOrder:        trophy.CurrentOrder,
		}))
	}

	var autoSell struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		AutoSellRarity   int32 `gorm:"column:auto_sell_rarity"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, auto_sell_rarity
		 FROM user_accessory_auto_sell_settings WHERE user_id = ?`,
		accountID,
	).Scan(&autoSell).Error; err != nil {
		return err
	}
	if autoSell.ProtocolObjectID > 0 {
		*objects = append(*objects, dataObjectUnion(190, &protocol.AccessoryAutoSell{
			Id:             autoSell.ProtocolObjectID,
			AutoSellRarity: protocol.PossessionRarityFlag(autoSell.AutoSellRarity),
		}))
	}
	return nil
}

func (s *UserDataService) appendPartyUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var parties []struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		SlotIndex        int32  `gorm:"column:slot_index"`
		Name             string `gorm:"column:name"`
		LeaderPosition   int32  `gorm:"column:leader_position"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, slot_index, name, leader_position
		 FROM parties WHERE user_id = ? AND party_type = 0
		 ORDER BY slot_index, protocol_object_id`,
		accountID,
	).Scan(&parties).Error; err != nil {
		return err
	}
	for _, party := range parties {
		*objects = append(*objects, dataObjectUnion(6, &protocol.Party{
			Id:             party.ProtocolObjectID,
			Order:          party.SlotIndex,
			Name:           party.Name,
			LeaderPosition: party.LeaderPosition,
		}))
	}

	var slots []struct {
		ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
		PartyProtocolObjectID   int64  `gorm:"column:party_protocol_object_id"`
		Position                int32  `gorm:"column:position"`
		CharacterProtocolID     int64  `gorm:"column:character_protocol_id"`
		PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
		AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
		BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT ps.protocol_object_id, p.protocol_object_id AS party_protocol_object_id,
		        ps.position, COALESCE(c.protocol_object_id, 0) AS character_protocol_id,
		        ps.poster_instance_id, ps.accessory_instance_id,
		        ps.bonus_ability_enable_flags
		 FROM party_slots ps
		 JOIN parties p ON p.id = ps.party_id
		 LEFT JOIN character_instances c ON c.id = ps.character_instance_id
		 WHERE p.user_id = ? AND p.party_type = 0
		 ORDER BY p.slot_index, ps.position`,
		accountID,
	).Scan(&slots).Error; err != nil {
		return err
	}
	for _, slot := range slots {
		*objects = append(*objects, dataObjectUnion(7, &protocol.PartySlot{
			Id:                      slot.ProtocolObjectID,
			PartyId:                 slot.PartyProtocolObjectID,
			Position:                slot.Position,
			CharacterId:             slot.CharacterProtocolID,
			PosterId:                slot.PosterInstanceID,
			AccessoryId:             slot.AccessoryInstanceID,
			BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusAbilityEnableFlags),
		}))
	}
	return nil
}

func (s *UserDataService) appendProgressUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	var hints []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		PageCategory     int32 `gorm:"column:page_category"`
		Viewed           bool  `gorm:"column:viewed"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, page_category, viewed
		 FROM user_game_hints WHERE user_id = ? ORDER BY protocol_object_id`,
		accountID,
	).Scan(&hints).Error; err != nil {
		return err
	}
	for _, hint := range hints {
		*objects = append(*objects, dataObjectUnion(66, &protocol.GameHint{
			Id:             hint.ProtocolObjectID,
			PageCategory:   protocol.PageCategories(hint.PageCategory),
			HasAlreadyRead: hint.Viewed,
		}))
	}

	var missions []struct {
		ProtocolObjectID     int64  `gorm:"column:protocol_object_id"`
		MissionMasterID      int64  `gorm:"column:mission_master_id"`
		Progress             int64  `gorm:"column:progress"`
		Status               int32  `gorm:"column:status"`
		ClaimedAt            *int64 `gorm:"column:claimed_at"`
		CurrentStageMasterID int64  `gorm:"column:current_stage_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, mission_master_id, progress, status,
		        claimed_at, current_stage_master_id
		 FROM mission_progress WHERE user_id = ?
		 ORDER BY mission_master_id, period_key`,
		accountID,
	).Scan(&missions).Error; err != nil {
		return err
	}
	for _, mission := range missions {
		*objects = append(*objects, dataObjectUnion(48, &protocol.Mission{
			Id:                          mission.ProtocolObjectID,
			IsCleared:                   mission.Status >= 2,
			IsRewardReceived:            mission.ClaimedAt != nil,
			MissionCurrentCount:         mission.Progress,
			MissionMasterId:             mission.MissionMasterID,
			CurrentMissionStageMasterId: mission.CurrentStageMasterID,
		}))
	}

	var gradualGroups []struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		GroupMasterID    int64  `gorm:"column:group_master_id"`
		StartAt          *int64 `gorm:"column:start_at"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, group_master_id, start_at
		 FROM gradual_mission_groups WHERE user_id = ? ORDER BY protocol_object_id`,
		accountID,
	).Scan(&gradualGroups).Error; err != nil {
		return err
	}
	for _, group := range gradualGroups {
		startAt := time.Time{}
		if group.StartAt != nil {
			startAt = unixMilliTime(*group.StartAt)
		}
		*objects = append(*objects, dataObjectUnion(122, &protocol.GradualMissionGroup{
			Id:                          group.ProtocolObjectID,
			GradualMissionGroupMasterId: group.GroupMasterID,
			StartAt:                     startAt,
		}))
	}

	var missionPasses []struct {
		ProtocolObjectID                int64  `gorm:"column:protocol_object_id"`
		MissionPassMasterID             int64  `gorm:"column:mission_pass_master_id"`
		PremiumUnlocked                 bool   `gorm:"column:premium_unlocked"`
		FreeClaimedJSON                 string `gorm:"column:free_claimed_json"`
		PremiumClaimedJSON              string `gorm:"column:premium_claimed_json"`
		ImportedFreeRewardReceivedPhase *int32 `gorm:"column:imported_free_reward_received_phase"`
		ImportedSpRewardReceivedPhase   *int32 `gorm:"column:imported_sp_reward_received_phase"`
		ImportedTerminated              *bool  `gorm:"column:imported_terminated"`
		ImportedFreeRewardLoopCount     *int32 `gorm:"column:imported_free_reward_loop_count"`
		ImportedFreeLoopReceivedPhase   *int32 `gorm:"column:imported_free_reward_loop_received_phase"`
		ImportedPaidRewardLoopCount     *int32 `gorm:"column:imported_paid_reward_loop_count"`
		ImportedPaidLoopReceivedPhase   *int32 `gorm:"column:imported_paid_reward_loop_received_phase"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, mission_pass_master_id, premium_unlocked,
		        free_claimed_json::text AS free_claimed_json,
		        premium_claimed_json::text AS premium_claimed_json,
		        imported_free_reward_received_phase, imported_sp_reward_received_phase,
		        imported_terminated, imported_free_reward_loop_count,
		        imported_free_reward_loop_received_phase,
		        imported_paid_reward_loop_count,
		        imported_paid_reward_loop_received_phase
		 FROM mission_pass_states WHERE user_id = ? ORDER BY mission_pass_master_id`,
		accountID,
	).Scan(&missionPasses).Error; err != nil {
		return err
	}
	for _, pass := range missionPasses {
		freeRewardPhase := pass.ImportedFreeRewardReceivedPhase
		spRewardPhase := pass.ImportedSpRewardReceivedPhase
		if pass.ImportedTerminated == nil {
			freeValue := maxJSONArrayInt32(pass.FreeClaimedJSON)
			spValue := maxJSONArrayInt32(pass.PremiumClaimedJSON)
			freeRewardPhase = &freeValue
			spRewardPhase = &spValue
		}
		freeLoopCount := int32(1)
		paidLoopCount := int32(1)
		freeLoopReceived := int32(0)
		paidLoopReceived := int32(0)
		if pass.ImportedFreeRewardLoopCount != nil {
			freeLoopCount = *pass.ImportedFreeRewardLoopCount
		}
		if pass.ImportedPaidRewardLoopCount != nil {
			paidLoopCount = *pass.ImportedPaidRewardLoopCount
		}
		if pass.ImportedFreeLoopReceivedPhase != nil {
			freeLoopReceived = *pass.ImportedFreeLoopReceivedPhase
		}
		if pass.ImportedPaidLoopReceivedPhase != nil {
			paidLoopReceived = *pass.ImportedPaidLoopReceivedPhase
		}
		terminated := false
		if pass.ImportedTerminated != nil {
			terminated = *pass.ImportedTerminated
		}
		*objects = append(*objects, dataObjectUnion(97, &protocol.MissionPass{
			Id:                          pass.ProtocolObjectID,
			UserId:                      0,
			MissionPassMasterId:         pass.MissionPassMasterID,
			Paid:                        pass.PremiumUnlocked,
			FreeRewardReceivedPhase:     freeRewardPhase,
			SpRewardReceivedPhase:       spRewardPhase,
			Terminated:                  terminated,
			FreeRewardLoopCount:         &freeLoopCount,
			FreeRewardLoopReceivedPhase: &freeLoopReceived,
			PaidRewardLoopCount:         &paidLoopCount,
			PaidRewardLoopReceivedPhase: &paidLoopReceived,
		}))
	}

	var musicRows []struct {
		ProtocolObjectID     int64 `gorm:"column:protocol_object_id"`
		MusicMasterID        int64 `gorm:"column:music_master_id"`
		StellaReleased       bool  `gorm:"column:stella_released"`
		VocalVersion         int32 `gorm:"column:vocal_version"`
		OlivierReleaseStatus int32 `gorm:"column:olivier_release_status"`
		Unlocked             bool  `gorm:"column:unlocked"`
		Bookmark             bool  `gorm:"column:bookmark"`
		BookmarkFlags        int32 `gorm:"column:bookmark_flags"`
		HasBookmarkObject    bool  `gorm:"column:has_bookmark_object"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, music_master_id, stella_released, vocal_version,
		        olivier_release_status, unlocked, bookmark, bookmark_flags,
		        has_bookmark_object
		 FROM music_states WHERE user_id = ? ORDER BY music_master_id`,
		accountID,
	).Scan(&musicRows).Error; err != nil {
		return err
	}
	for _, music := range musicRows {
		*objects = append(*objects, dataObjectUnion(25, &protocol.Music{
			Id:                   music.ProtocolObjectID,
			MusicMasterId:        music.MusicMasterID,
			StellaReleased:       music.StellaReleased,
			VocalVersion:         music.VocalVersion,
			OlivierReleaseStatus: protocol.OlivierReleaseStatuses(music.OlivierReleaseStatus),
			IsPossession:         music.Unlocked,
		}))
		if music.BookmarkFlags != 0 {
			*objects = append(*objects, dataObjectUnion(146, &protocol.MusicBookmark{
				MusicMasterId:     music.MusicMasterID,
				MusicBookmarkFlag: protocol.MusicBookmarkFlags(music.BookmarkFlags),
			}))
		}
	}

	var lives []struct {
		ProtocolObjectID int64   `gorm:"column:protocol_object_id"`
		LiveMasterID     int64   `gorm:"column:live_master_id"`
		TimesCompleted   int64   `gorm:"column:times_completed"`
		AchievementRate  float64 `gorm:"column:achievement_rate"`
		NotationRate     float64 `gorm:"column:notation_rate"`
		ClearLamp        int32   `gorm:"column:clear_lamp"`
		RateGrade        int32   `gorm:"column:rate_grade"`
		Status           int32   `gorm:"column:status"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT COALESCE(MAX(protocol_object_id), 0) AS protocol_object_id,
		        live_master_id, COALESCE(SUM(clear_count), 0) AS times_completed,
		        COALESCE(MAX(best_achievement_rate), 0) AS achievement_rate,
		        COALESCE(MAX(best_notation_rate), 0) AS notation_rate,
		        COALESCE(MAX(clear_lamp), 0) AS clear_lamp,
		        COALESCE(MAX(rate_grade), 0) AS rate_grade,
		        COALESCE(MAX(status), 2) AS status
		 FROM live_stage_states WHERE user_id = ?
		 GROUP BY live_master_id ORDER BY live_master_id`,
		accountID,
	).Scan(&lives).Error; err != nil {
		return err
	}
	for _, live := range lives {
		objectID := live.ProtocolObjectID
		if objectID <= 0 {
			objectID = live.LiveMasterID
		}
		*objects = append(*objects, dataObjectUnion(24, &protocol.Live{
			Id:              objectID,
			LiveMasterId:    live.LiveMasterID,
			TimesCompleted:  int32(live.TimesCompleted),
			AchievementRate: float32(live.AchievementRate),
			NotationRate:    float32(live.NotationRate),
			ClearLamp:       protocol.ClearLamps(live.ClearLamp),
			Status:          protocol.LiveReleaseStatus(live.Status),
			RateGrade:       protocol.AchievementRateGrades(live.RateGrade),
		}))
	}

	var episodes []struct {
		EpisodeMasterID int64 `gorm:"column:episode_master_id"`
		HasReadAll      bool  `gorm:"column:has_read_all"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT episode_master_id, has_read_all
		 FROM story_episode_states WHERE user_id = ? ORDER BY episode_master_id`,
		accountID,
	).Scan(&episodes).Error; err != nil {
		return err
	}
	for _, episode := range episodes {
		*objects = append(*objects, dataObjectUnion(95, &protocol.Episode{
			EpisodeMasterId: episode.EpisodeMasterID,
			HasReadAll:      episode.HasReadAll,
		}))
	}

	var presets []struct {
		PresetIndex      int32  `gorm:"column:preset_index"`
		PresetJSON       string `gorm:"column:preset_json"`
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT preset_index, preset_json::text AS preset_json, protocol_object_id
		 FROM album_presets WHERE user_id = ? ORDER BY preset_index`,
		accountID,
	).Scan(&presets).Error; err != nil {
		return err
	}
	for _, preset := range presets {
		name := fmt.Sprintf("Album %d", preset.PresetIndex+1)
		var meta struct {
			Name string `json:"name"`
		}
		if json.Unmarshal([]byte(preset.PresetJSON), &meta) == nil && strings.TrimSpace(meta.Name) != "" {
			name = meta.Name
		}
		*objects = append(*objects, dataObjectUnion(174, &protocol.AlbumPreset{
			Id:    preset.ProtocolObjectID,
			Name:  name,
			Order: preset.PresetIndex + 1,
		}))
	}

	var dropLimits []struct {
		DropGroupID  int64 `gorm:"column:drop_group_id"`
		CurrentCount int32 `gorm:"column:current_count"`
		LimitCount   int32 `gorm:"column:limit_count"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT DISTINCT ON (drop_group_id)
		        drop_group_id, current_count, limit_count
		 FROM live_drop_limits WHERE user_id = ?
		 ORDER BY drop_group_id, updated_at DESC`,
		accountID,
	).Scan(&dropLimits).Error; err != nil {
		return err
	}
	for _, limit := range dropLimits {
		*objects = append(*objects, dataObjectUnion(147, &protocol.LiveDropLimit{
			MultiLiveScheduleMasterId: limit.DropGroupID,
			CurrentCount:              limit.CurrentCount,
			CountLimit:                limit.LimitCount,
		}))
	}

	var officialImportCount int64
	if err := s.c.DB.WithContext(ctx).Table("official_user_imports").
		Where("account_id = ?", accountID).
		Count(&officialImportCount).Error; err != nil {
		return err
	}
	if officialImportCount > 0 {
		var timeLimited []struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
			ControlMasterID  int64 `gorm:"column:control_master_id"`
			ExpiredAt        int64 `gorm:"column:expired_at"`
		}
		if err := s.c.DB.WithContext(ctx).Raw(
			`SELECT protocol_object_id, control_master_id, expired_at
			 FROM user_time_limited_controls WHERE user_id = ? ORDER BY protocol_object_id`,
			accountID,
		).Scan(&timeLimited).Error; err != nil {
			return err
		}
		for _, control := range timeLimited {
			*objects = append(*objects, dataObjectUnion(150, &protocol.TimeLimitedControl{
				Id:                         control.ProtocolObjectID,
				TimeLimitedControlMasterId: control.ControlMasterID,
				ExpiredAt:                  unixMilliTime(control.ExpiredAt),
			}))
		}
	}

	var viewedShops []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		ShopType         int32 `gorm:"column:shop_type"`
		ShopMasterID     int64 `gorm:"column:shop_master_id"`
		LastViewedAt     int64 `gorm:"column:last_viewed_at"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT COALESCE(protocol_object_id, 0) AS protocol_object_id,
		        shop_type, shop_master_id, last_viewed_at
		 FROM shop_view_states WHERE user_id = ? ORDER BY shop_type, shop_master_id`,
		accountID,
	).Scan(&viewedShops).Error; err != nil {
		return err
	}
	for _, shop := range viewedShops {
		var exchangeShopID *int64
		if shop.ShopMasterID > 0 {
			value := shop.ShopMasterID
			exchangeShopID = &value
		}
		*objects = append(*objects, dataObjectUnion(65, &protocol.ViewedShop{
			Id:                   int64(shop.ShopType)*1_000_000_000 + shop.ShopMasterID,
			ExchangeShopMasterId: exchangeShopID,
			LastViewedAt:         unixMilliTime(shop.LastViewedAt),
			ViewedShopCategory:   protocol.ViewedShopCategoryTypes(shop.ShopType),
		}))
	}

	var gachas []struct {
		GachaMasterID int64   `gorm:"column:gacha_master_id"`
		DrawCount     int64   `gorm:"column:draw_count"`
		StateJSON     *string `gorm:"column:state_json"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT gacha_master_id, draw_count, state_json::text AS state_json
		 FROM gacha_states WHERE user_id = ? ORDER BY gacha_master_id`,
		accountID,
	).Scan(&gachas).Error; err != nil {
		return err
	}
	for _, gacha := range gachas {
		*objects = append(*objects, dataObjectUnion(175, &protocol.Gacha{
			Id:            gacha.GachaMasterID,
			GachaMasterId: gacha.GachaMasterID,
			RollCount:     int32(gacha.DrawCount),
		}))
		if gacha.StateJSON != nil {
			var state struct {
				SelectedGachaThingIDs []int64 `json:"selectedGachaThingIds"`
			}
			if json.Unmarshal([]byte(*gacha.StateJSON), &state) == nil {
				*objects = append(*objects, dataObjectUnion(139, &protocol.GachaSelectedThing{
					GachaMasterId: gacha.GachaMasterID,
					GachaThingIds: state.SelectedGachaThingIDs,
				}))
			}
		}
	}

	var gachaRerolls []struct {
		GachaMasterID int64 `gorm:"column:gacha_master_id"`
		RerollCount   int64 `gorm:"column:reroll_count"`
		IsDecided     bool  `gorm:"column:is_decided"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT gacha_master_id, reroll_count, is_decided
		 FROM gacha_reroll_sessions WHERE user_id = ? ORDER BY gacha_master_id`,
		accountID,
	).Scan(&gachaRerolls).Error; err != nil {
		return err
	}
	for _, reroll := range gachaRerolls {
		*objects = append(*objects, dataObjectUnion(183, &protocol.GachaReRoll{
			GachaMasterId: reroll.GachaMasterID,
			RollCount:     int32(reroll.RerollCount),
			IsDecided:     reroll.IsDecided,
		}))
	}

	var comics []int64
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT comic_episode_master_id FROM comic_states
		 WHERE user_id = ? AND read_at > 0 ORDER BY comic_episode_master_id`,
		accountID,
	).Scan(&comics).Error; err != nil {
		return err
	}
	for _, comicID := range comics {
		*objects = append(*objects, dataObjectUnion(135, &protocol.Comic{
			ComicEpisodeMasterId: comicID,
		}))
	}
	_ = publicUserID
	return nil
}

func (s *UserDataService) appendExtendedUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	if err := s.appendBlockedUsers(ctx, accountID, objects); err != nil {
		return err
	}
	if err := s.appendInboxUserData(ctx, accountID, objects); err != nil {
		return err
	}
	if err := s.appendAlbumMediaUserData(ctx, accountID, objects); err != nil {
		return err
	}
	if err := s.appendShopUserData(ctx, accountID, objects); err != nil {
		return err
	}
	if err := s.appendAdditionalProgressUserData(ctx, accountID, publicUserID, objects); err != nil {
		return err
	}
	if err := s.appendEventUserData(ctx, accountID, objects); err != nil {
		return err
	}
	if err := s.appendLeagueAndPartyStateUserData(ctx, accountID, objects); err != nil {
		return err
	}
	return nil
}

func (s *UserDataService) appendBlockedUsers(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var rows []struct {
		PublicUserID int64 `gorm:"column:public_user_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT blocked.public_user_id
		 FROM social_blocks b
		 JOIN auth_accounts blocked ON blocked.id = b.blocked_user_id
		 WHERE b.user_id = ?
		 ORDER BY blocked.public_user_id`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		*objects = append(*objects, dataObjectUnion(188, &protocol.UserBlock{
			Id:          row.PublicUserID,
			BlockUserId: strconv.FormatInt(row.PublicUserID, 10),
		}))
	}
	return nil
}

func (s *UserDataService) appendInboxUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var rows []struct {
		RecipientProtocolObjectID int64  `gorm:"column:recipient_protocol_object_id"`
		MessageID                 int64  `gorm:"column:message_id"`
		AttachmentID              *int64 `gorm:"column:attachment_id"`
		ResourceType              int32  `gorm:"column:resource_type"`
		ResourceMasterID          int64  `gorm:"column:resource_master_id"`
		Quantity                  int64  `gorm:"column:quantity"`
		ProtocolIsTimeLimited     *bool  `gorm:"column:protocol_is_time_limited"`
		Title                     string `gorm:"column:title"`
		Body                      string `gorm:"column:body"`
		DeliveredAt               int64  `gorm:"column:delivered_at"`
		ClaimedAt                 *int64 `gorm:"column:claimed_at"`
		ExpiresAt                 *int64 `gorm:"column:expires_at"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT r.protocol_object_id AS recipient_protocol_object_id,
		        m.id AS message_id, a.id AS attachment_id,
		        COALESCE(a.resource_type, 0) AS resource_type,
		        COALESCE(a.resource_master_id, 0) AS resource_master_id,
		        COALESCE(a.quantity, 0) AS quantity,
		        m.protocol_is_time_limited, m.title, m.body,
		        r.delivered_at, r.claimed_at, m.expires_at
		 FROM mail_recipients r
		 JOIN mail_messages m ON m.id = r.message_id
		 LEFT JOIN mail_attachments a ON a.message_id = m.id
		 WHERE r.user_id = ? AND r.deleted_at IS NULL
		   AND m.starts_at <= ?
		   AND (m.expires_at IS NULL OR m.expires_at >= ?)
		 ORDER BY r.delivered_at, m.id, a.id`,
		accountID, nowMs, nowMs,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		objectID := row.RecipientProtocolObjectID
		if objectID <= 0 {
			if row.AttachmentID != nil {
				objectID = *row.AttachmentID
			} else {
				objectID = row.MessageID
			}
		}
		thingType := protocol.ThingTypes(0)
		if row.AttachmentID != nil {
			thingType = protocol.ThingTypes(row.ResourceType)
		}
		isTimeLimited := row.ExpiresAt != nil
		if row.ProtocolIsTimeLimited != nil {
			isTimeLimited = *row.ProtocolIsTimeLimited
		}
		*objects = append(*objects, dataObjectUnion(41, &protocol.Inbox{
			Id:             objectID,
			ThingType:      thingType,
			ThingId:        row.ResourceMasterID,
			ThingQuantity:  int32(row.Quantity),
			IsTimeLimited:  isTimeLimited,
			HasReceived:    row.ClaimedAt != nil,
			Title:          row.Title,
			Description:    row.Body,
			SentAt:         unixMilliTime(row.DeliveredAt),
			ReceivedAt:     unixMilliTimePtr(row.ClaimedAt),
			ReceiveLimitAt: unixMilliTimeValue(row.ExpiresAt),
		}))
	}
	return nil
}

func (s *UserDataService) appendAlbumMediaUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var pages []struct {
		ID                 int64  `gorm:"column:id"`
		Page               int32  `gorm:"column:page_index"`
		LayoutType         int32  `gorm:"column:layout_type"`
		Publishing         bool   `gorm:"column:publishing"`
		ItemsMsgpack       []byte `gorm:"column:items_msgpack"`
		PageJSON           string `gorm:"column:page_json"`
		AlbumThemeMasterID *int64 `gorm:"column:album_theme_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT p.id, p.page_index, p.layout_type, p.publishing,
		        p.items_msgpack, p.page_json::text AS page_json,
		        p.album_theme_master_id
		 FROM album_pages p
		 JOIN albums a ON a.id = p.album_id
		 JOIN user_album_states u ON u.user_id = a.user_id
		 WHERE a.user_id = ? AND a.slot_index = u.current_preset_order - 1
		 ORDER BY p.page_index, p.id`,
		accountID,
	).Scan(&pages).Error; err != nil {
		return err
	}
	for _, page := range pages {
		items := page.ItemsMsgpack
		if items == nil {
			items = []byte(page.PageJSON)
		}
		*objects = append(*objects, dataObjectUnion(125, &protocol.AlbumPage{
			Id:                 page.ID,
			Page:               page.Page,
			EditType:           protocol.EditTypes(page.LayoutType),
			Publishing:         page.Publishing,
			Items:              items,
			AlbumThemeMasterId: page.AlbumThemeMasterID,
		}))
	}

	var videos []struct {
		ProtocolObjectID   int64 `gorm:"column:protocol_object_id"`
		MusicVideoMasterID int64 `gorm:"column:music_video_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, music_video_master_id
		 FROM user_music_videos WHERE user_id = ? ORDER BY protocol_object_id`,
		accountID,
	).Scan(&videos).Error; err != nil {
		return err
	}
	for _, video := range videos {
		*objects = append(*objects, dataObjectUnion(131, &protocol.MusicVideo{
			Id:                 video.ProtocolObjectID,
			MusicVideoMasterId: video.MusicVideoMasterID,
		}))
	}

	var photos []struct {
		ID                       int64  `gorm:"column:id"`
		FileName                 string `gorm:"column:file_name"`
		SasToken                 string `gorm:"column:sas_token"`
		PhotoEffectMasterID      *int64 `gorm:"column:photo_effect_master_id"`
		Lock                     bool   `gorm:"column:lock"`
		UseAlbumPage             *int32 `gorm:"column:use_album_page"`
		Level                    int32  `gorm:"column:level"`
		Rarity                   int32  `gorm:"column:rarity"`
		SignMasterID             *int64 `gorm:"column:sign_master_id"`
		CreatedAt                int64  `gorm:"column:created_at"`
		ThumbnailSasToken        string `gorm:"column:thumbnail_sas_token"`
		AppearedCharacterBaseIDs []byte `gorm:"column:appeared_character_base_master_ids"`
		TaggedCharacterBaseIDs   []byte `gorm:"column:tagged_character_base_master_ids"`
		UseDecoPage              int32  `gorm:"column:use_deco_page"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT id, file_name, sas_token, photo_effect_master_id, lock,
		        use_album_page, level, rarity, sign_master_id, created_at,
		        thumbnail_sas_token, appeared_character_base_master_ids,
		        tagged_character_base_master_ids, use_deco_page
		 FROM photos WHERE user_id = ? AND file_name IS NOT NULL
		 ORDER BY id`,
		accountID,
	).Scan(&photos).Error; err != nil {
		return err
	}
	for _, photo := range photos {
		*objects = append(*objects, dataObjectUnion(123, &protocol.Photo{
			Id:                             photo.ID,
			FileName:                       photo.FileName,
			SasToken:                       photo.SasToken,
			PhotoEffectMasterId:            photo.PhotoEffectMasterID,
			Lock:                           photo.Lock,
			UseAlbumPage:                   photo.UseAlbumPage,
			Level:                          photo.Level,
			Rarity:                         protocol.PhotoRarities(photo.Rarity),
			SignMasterId:                   photo.SignMasterID,
			GeneratedAt:                    unixMilliTime(photo.CreatedAt),
			ThumbnailSasToken:              photo.ThumbnailSasToken,
			AppearedCharacterBaseMasterIds: decodeInt64MessagePack(photo.AppearedCharacterBaseIDs),
			TaggedCharacterBaseMasterIds:   decodeInt64MessagePack(photo.TaggedCharacterBaseIDs),
			UseDecoPage:                    protocol.UseDecoPageFlag(photo.UseDecoPage),
		}))
	}
	return nil
}

func (s *UserDataService) appendShopUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var market struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		LastRefreshedAt  int64 `gorm:"column:last_refreshed_at"`
		RefreshTimes     int32 `gorm:"column:refresh_times"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, last_refreshed_at, refresh_times
		 FROM user_markets WHERE user_id = ?`,
		accountID,
	).Scan(&market).Error; err != nil {
		return err
	}
	if market.ProtocolObjectID > 0 {
		*objects = append(*objects, dataObjectUnion(64, &protocol.Market{
			Id:              market.ProtocolObjectID,
			LastRefreshedAt: unixMilliTime(market.LastRefreshedAt),
			RefreshTimes:    market.RefreshTimes,
		}))
	}

	var permanent []struct {
		MasterID      int64 `gorm:"column:permanent_market_thing_master_id"`
		PurchaseCount int32 `gorm:"column:purchase_count"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT permanent_market_thing_master_id, purchase_count
		 FROM user_permanent_market_things
		 WHERE user_id = ? AND purchase_count > 0
		 ORDER BY permanent_market_thing_master_id`,
		accountID,
	).Scan(&permanent).Error; err != nil {
		return err
	}
	for _, row := range permanent {
		*objects = append(*objects, dataObjectUnion(149, &protocol.PermanentMarketThing{
			PermanentMarketThingMasterId: row.MasterID,
			PurchaseCount:                row.PurchaseCount,
		}))
	}

	var exchangeLimits []struct {
		ProtocolObjectID      int64  `gorm:"column:protocol_object_id"`
		ProductMasterID       int64  `gorm:"column:product_master_id"`
		PurchaseCount         int32  `gorm:"column:purchase_count"`
		ReplaceType           int32  `gorm:"column:replace_type"`
		SpecifiedNumberOfDays *int32 `gorm:"column:specified_number_of_days_limit"`
		Until                 *int64 `gorm:"column:until"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT DISTINCT ON (product_master_id)
		        COALESCE(protocol_object_id, 0) AS protocol_object_id,
		        product_master_id, purchase_count,
		        COALESCE(imported_replace_type, 0) AS replace_type,
		        imported_specified_number_of_days_limit AS specified_number_of_days_limit,
		        imported_until AS until
		 FROM shop_purchase_limits
		 WHERE user_id = ? AND shop_type = 2 AND purchase_count > 0
		 ORDER BY product_master_id, updated_at DESC`,
		accountID,
	).Scan(&exchangeLimits).Error; err != nil {
		return err
	}
	for _, row := range exchangeLimits {
		objectID := row.ProtocolObjectID
		if objectID <= 0 {
			objectID = row.ProductMasterID
		}
		*objects = append(*objects, dataObjectUnion(102, &protocol.ExchangeLimit{
			Id:                         objectID,
			ExchangeShopThingId:        row.ProductMasterID,
			ReplaceType:                protocol.ShopReplaceTypes(row.ReplaceType),
			SpecifiedNumberOfDaysLimit: row.SpecifiedNumberOfDays,
			ExchangedCount:             row.PurchaseCount,
			Until:                      unixMilliTimePtr(row.Until),
		}))
	}

	var jewelShops []struct {
		ProtocolObjectID   int64  `gorm:"column:protocol_object_id"`
		ItemMasterID       int64  `gorm:"column:jewel_shop_item_master_id"`
		PurchaseCount      int32  `gorm:"column:purchase_count"`
		TotalPurchaseCount int32  `gorm:"column:total_purchase_count"`
		RepurchaseAt       *int64 `gorm:"column:repurchase_at"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, jewel_shop_item_master_id,
		        purchase_count, total_purchase_count, repurchase_at
		 FROM user_jewel_shop_states
		 WHERE user_id = ? ORDER BY protocol_object_id`,
		accountID,
	).Scan(&jewelShops).Error; err != nil {
		return err
	}
	for _, row := range jewelShops {
		*objects = append(*objects, dataObjectUnion(108, &protocol.JewelShop{
			Id:                    row.ProtocolObjectID,
			JewelShopItemMasterId: row.ItemMasterID,
			PurchaseCount:         row.PurchaseCount,
			TotalPurchaseCount:    row.TotalPurchaseCount,
			RePurchaseDate:        unixMilliTimePtr(row.RepurchaseAt),
		}))
	}
	return nil
}

func (s *UserDataService) appendAdditionalProgressUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	var pickupMissions []struct {
		MissionMasterID int64  `gorm:"column:mission_master_id"`
		ReceivedIDs     []byte `gorm:"column:received_detail_master_ids_msgpack"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT mission_master_id, received_detail_master_ids_msgpack
		 FROM pickup_character_mission_states
		 WHERE user_id = ? ORDER BY mission_master_id`,
		accountID,
	).Scan(&pickupMissions).Error; err != nil {
		return err
	}
	for _, mission := range pickupMissions {
		*objects = append(*objects, dataObjectUnion(154, &protocol.PickupCharacterMission{
			PickupCharacterMissionMasterId: mission.MissionMasterID,
			ReceivedDetailMasterIds:        decodeInt64MessagePack(mission.ReceivedIDs),
		}))
	}

	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var buffs []struct {
		ID               int64 `gorm:"column:id"`
		EffectType       int32 `gorm:"column:effect_type"`
		BuffItemMasterID int64 `gorm:"column:buff_item_master_id"`
		ValidUntil       int64 `gorm:"column:valid_until"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT id, effect_type, buff_item_master_id, valid_until
		 FROM user_buff_item_statuses
		 WHERE user_id = ? AND valid_until > ? AND effect_type <> ?
		 ORDER BY effect_type`,
		accountID, nowMs, int32(protocol.CampaignEffectTypes_ForDisplay),
	).Scan(&buffs).Error; err != nil {
		return err
	}
	for _, buff := range buffs {
		*objects = append(*objects, dataObjectUnion(192, &protocol.BuffItemStatus{
			Id:               buff.ID,
			EffectType:       protocol.CampaignEffectTypes(buff.EffectType),
			BuffItemMasterId: buff.BuffItemMasterID,
			ValidUntil:       unixMilliTime(buff.ValidUntil),
		}))
	}

	var auditions []struct {
		AuditionMasterID int64 `gorm:"column:audition_master_id"`
		Phase            int32 `gorm:"column:phase"`
		SkipClearPhase   int32 `gorm:"column:skip_clear_phase"`
		PartyID          int64 `gorm:"column:party_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT s.audition_master_id, s.phase, s.skip_clear_phase,
		        COALESCE((
		            SELECT p.id
		            FROM audition_clear_party_snapshots p
		            WHERE p.user_id = s.user_id
		              AND p.audition_master_id = s.audition_master_id
		            ORDER BY p.score DESC, p.updated_at, p.id
		            LIMIT 1
		        ), 0) AS party_id
		 FROM audition_clear_states s
		 WHERE s.user_id = ? AND (s.phase > 0 OR s.skip_clear_phase > 0)
		 ORDER BY s.audition_master_id`,
		accountID,
	).Scan(&auditions).Error; err != nil {
		return err
	}
	for _, audition := range auditions {
		*objects = append(*objects, dataObjectUnion(90, &protocol.AuditionClear{
			Id:                   audition.AuditionMasterID,
			AuditionMasterId:     audition.AuditionMasterID,
			ClearPhase:           uint8(audition.Phase),
			AuditionClearPartyId: audition.PartyID,
			UserId:               strconv.FormatInt(publicUserID, 10),
			SkipClearPhase:       uint8(audition.SkipClearPhase),
		}))
	}

	var theaterStories []struct {
		ProtocolObjectID     int64 `gorm:"column:protocol_object_id"`
		TheaterStoryMasterID int64 `gorm:"column:theater_story_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, theater_story_master_id
		 FROM theater_story_states
		 WHERE user_id = ? AND status > 0 AND protocol_object_id > 0
		 ORDER BY protocol_object_id`,
		accountID,
	).Scan(&theaterStories).Error; err != nil {
		return err
	}
	for _, story := range theaterStories {
		*objects = append(*objects, dataObjectUnion(132, &protocol.TheaterStory{
			Id:                   story.ProtocolObjectID,
			TheaterStoryMasterId: story.TheaterStoryMasterID,
		}))
	}

	var invitationState friendInvitationStateRecord
	err := s.c.DB.WithContext(ctx).
		Where("user_id = ?", accountID).
		Take(&invitationState).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		invitationMissions, err := s.c.buildFriendInvitationMissionObjects(
			ctx,
			s.c.DB,
			accountID,
			invitationState,
			s.c.Clock.NowUTC(),
		)
		if err != nil {
			return err
		}
		for _, mission := range invitationMissions {
			*objects = append(*objects, dataObjectUnion(180, mission))
		}
	}

	var multiRoom struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		OwnerMultiRoomID string `gorm:"column:owner_multi_room_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, owner_multi_room_id
		 FROM multi_room_basic_states WHERE user_id = ?`,
		accountID,
	).Scan(&multiRoom).Error; err != nil {
		return err
	}
	if multiRoom.ProtocolObjectID > 0 {
		*objects = append(*objects, dataObjectUnion(193, &protocol.MultiRoomBasic{
			Id:               multiRoom.ProtocolObjectID,
			OwnerMultiRoomId: multiRoom.OwnerMultiRoomID,
		}))
	}
	return nil
}

func (s *UserDataService) appendEventUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var rows []struct {
		EventMasterID int64  `gorm:"column:event_master_id"`
		EventType     int32  `gorm:"column:event_type"`
		Points        int64  `gorm:"column:points"`
		RankScore     int64  `gorm:"column:rank_score"`
		ReadTips      bool   `gorm:"column:read_tips"`
		LoginDays     int32  `gorm:"column:login_days"`
		PointsUpdated *int64 `gorm:"column:points_updated_at"`
		StateJSON     string `gorm:"column:state_json"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT event_master_id, event_type, points, rank_score, read_tips,
		        login_days, points_updated_at, state_json::text AS state_json
		 FROM event_user_states WHERE user_id = ?
		 ORDER BY event_type, event_master_id`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		switch protocol.EventTypes(row.EventType) {
		case protocol.EventTypes_StoryEvent:
			var lastRank *int32
			if row.RankScore > 0 {
				value := int32(row.RankScore)
				lastRank = &value
			}
			*objects = append(*objects, dataObjectUnion(101, &protocol.StoryEvent{
				Id:                       row.EventMasterID,
				StoryEventMasterId:       row.EventMasterID,
				TotalAcquiredPoint:       int32(row.Points),
				AcquiredPointUpdatedDate: unixMilliTimeValue(row.PointsUpdated),
				LastRank:                 lastRank,
				ReadTips:                 row.ReadTips,
				LoginDays:                row.LoginDays,
			}))
		case protocol.EventTypes_CharacterBasePoint:
			var state struct {
				ProtocolObjectID int64 `json:"protocolObjectId"`
				GroupValue       int64 `json:"groupValue"`
			}
			_ = json.Unmarshal([]byte(row.StateJSON), &state)
			if state.ProtocolObjectID <= 0 {
				state.ProtocolObjectID = row.EventMasterID
			}
			*objects = append(*objects, dataObjectUnion(144, &protocol.CharacterPointEvent{
				Id:                          state.ProtocolObjectID,
				CharacterPointEventMasterId: row.EventMasterID,
				CharacterBaseMasterId:       nullablePositive(state.GroupValue),
				TotalAcquiredPoint:          int32(row.Points),
				LastRank:                    int32(row.RankScore),
				ReadTips:                    row.ReadTips,
			}))
		default:
			var lastRank *int32
			if row.RankScore > 0 {
				value := int32(row.RankScore)
				lastRank = &value
			}
			*objects = append(*objects, dataObjectUnion(156, &protocol.Event{
				Id:                       row.EventMasterID,
				EventMasterId:            row.EventMasterID,
				TotalAcquiredPoint:       int32(row.Points),
				AcquiredPointUpdatedDate: unixMilliTimeValue(row.PointsUpdated),
				LastRank:                 lastRank,
				ReadTips:                 row.ReadTips,
				LoginDays:                row.LoginDays,
			}))
		}
	}
	return nil
}

func (s *UserDataService) appendLeagueAndPartyStateUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var leagueBasic struct {
		StarEnrollCount          int32  `gorm:"column:star_enroll_count"`
		DaiStarEnrollCount       int32  `gorm:"column:dai_star_enroll_count"`
		CurrentClassType         int32  `gorm:"column:current_class_type"`
		BestClassType            int32  `gorm:"column:best_class_type"`
		LastJoinedLeagueSeasonID *int64 `gorm:"column:last_joined_league_season_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT star_enroll_count, dai_star_enroll_count, current_class_type,
		        best_class_type, last_joined_league_season_master_id
		 FROM league_user_basics WHERE user_id = ?`,
		accountID,
	).Scan(&leagueBasic).Error; err != nil {
		return err
	}
	if leagueBasic.CurrentClassType > 0 {
		*objects = append(*objects, dataObjectUnion(100, &protocol.LeagueBasic{
			StarEnrollCount:                leagueBasic.StarEnrollCount,
			DaiStarEnrollCount:             leagueBasic.DaiStarEnrollCount,
			CurrentClassType:               protocol.LeagueClassTypes(leagueBasic.CurrentClassType),
			BestClassType:                  protocol.LeagueClassTypes(leagueBasic.BestClassType),
			LastJoinedLeagueSeasonMasterId: leagueBasic.LastJoinedLeagueSeasonID,
		}))
	}

	var leagueMember struct {
		GroupID        int64  `gorm:"column:group_id"`
		LeagueMasterID int64  `gorm:"column:league_master_id"`
		BestScore      *int64 `gorm:"column:best_score"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT group_id, league_master_id, best_score
		 FROM league_states WHERE user_id = ?
		 ORDER BY updated_at DESC, league_master_id DESC LIMIT 1`,
		accountID,
	).Scan(&leagueMember).Error; err != nil {
		return err
	}
	if leagueMember.LeagueMasterID > 0 {
		bestScore := int64(0)
		if leagueMember.BestScore != nil {
			bestScore = *leagueMember.BestScore
		}
		*objects = append(*objects, dataObjectUnion(106, &protocol.LeagueGroupMember{
			LeagueGroupId:  leagueMember.GroupID,
			LeagueMasterId: leagueMember.LeagueMasterID,
			BestScore:      &bestScore,
		}))
	}

	var leagueHistory struct {
		LeagueMasterID     int64  `gorm:"column:league_master_id"`
		ClassType          int32  `gorm:"column:class_type"`
		HistoryCount       int32  `gorm:"column:history_count"`
		RewardReceivedAt   *int64 `gorm:"column:reward_received_at"`
		IsPlayed           bool   `gorm:"column:is_played"`
		ClassChangeType    int32  `gorm:"column:class_change_type"`
		GroupRank          int32  `gorm:"column:group_rank"`
		GlobalRank         int32  `gorm:"column:global_rank"`
		AllClassGlobalRank int32  `gorm:"column:all_class_global_rank"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT league_master_id, class_type, history_count, reward_received_at,
		        is_played, class_change_type, group_rank, global_rank,
		        all_class_global_rank
		 FROM league_history_states WHERE user_id = ?
		 ORDER BY league_master_id DESC LIMIT 1`,
		accountID,
	).Scan(&leagueHistory).Error; err != nil {
		return err
	}
	if leagueHistory.LeagueMasterID > 0 {
		*objects = append(*objects, dataObjectUnion(107, &protocol.LeagueHistory{
			LeagueMasterId:     leagueHistory.LeagueMasterID,
			ClassType:          protocol.LeagueClassTypes(leagueHistory.ClassType),
			HistoryCount:       leagueHistory.HistoryCount,
			IsSendedReward:     leagueHistory.RewardReceivedAt != nil,
			IsPlayed:           leagueHistory.IsPlayed,
			ClassChangeType:    protocol.LeagueClassChangeTypes(leagueHistory.ClassChangeType),
			GroupRank:          leagueHistory.GroupRank,
			GlobalRank:         leagueHistory.GlobalRank,
			AllClassGlobalRank: leagueHistory.AllClassGlobalRank,
		}))
	}

	var tripleCastBasic struct {
		ProtocolObjectID   int64  `gorm:"column:protocol_object_id"`
		StarEnrollCount    int32  `gorm:"column:star_enroll_count"`
		DaiStarEnrollCount int32  `gorm:"column:dai_star_enroll_count"`
		CurrentClassType   int32  `gorm:"column:current_class_type"`
		BestClassType      int32  `gorm:"column:best_class_type"`
		LastJoinedSeasonID *int64 `gorm:"column:last_joined_triple_cast_season_master_id"`
		PartyOrder1        *int32 `gorm:"column:party_order_1"`
		PartyOrder2        *int32 `gorm:"column:party_order_2"`
		PartyOrder3        *int32 `gorm:"column:party_order_3"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, star_enroll_count, dai_star_enroll_count,
		        current_class_type, best_class_type,
		        last_joined_triple_cast_season_master_id,
		        party_order_1, party_order_2, party_order_3
		 FROM triple_cast_user_basics WHERE user_id = ?`,
		accountID,
	).Scan(&tripleCastBasic).Error; err != nil {
		return err
	}
	if tripleCastBasic.ProtocolObjectID > 0 {
		*objects = append(*objects, dataObjectUnion(168, &protocol.TripleCastBasic{
			Id:                                 tripleCastBasic.ProtocolObjectID,
			StarEnrollCount:                    tripleCastBasic.StarEnrollCount,
			DaiStarEnrollCount:                 tripleCastBasic.DaiStarEnrollCount,
			CurrentClassType:                   protocol.LeagueClassTypes(tripleCastBasic.CurrentClassType),
			BestClassType:                      protocol.LeagueClassTypes(tripleCastBasic.BestClassType),
			LastJoinedTripleCastSeasonMasterId: tripleCastBasic.LastJoinedSeasonID,
			PartyOrder1:                        tripleCastBasic.PartyOrder1,
			PartyOrder2:                        tripleCastBasic.PartyOrder2,
			PartyOrder3:                        tripleCastBasic.PartyOrder3,
		}))
	}

	var tripleCastMember struct {
		GroupID      int64  `gorm:"column:group_id"`
		TripleCastID int64  `gorm:"column:triple_cast_master_id"`
		BestScore    *int64 `gorm:"column:best_score"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT COALESCE(NULLIF(protocol_group_id, 0), triple_cast_group_id) AS group_id,
		        triple_cast_master_id, best_score
		 FROM triple_cast_group_members WHERE user_id = ?
		 ORDER BY updated_at DESC, triple_cast_master_id DESC LIMIT 1`,
		accountID,
	).Scan(&tripleCastMember).Error; err != nil {
		return err
	}
	if tripleCastMember.TripleCastID > 0 {
		bestScore := int64(0)
		if tripleCastMember.BestScore != nil {
			bestScore = *tripleCastMember.BestScore
		}
		*objects = append(*objects, dataObjectUnion(169, &protocol.TripleCastGroupMember{
			TripleCastGroupId:  tripleCastMember.GroupID,
			TripleCastMasterId: tripleCastMember.TripleCastID,
			BestScore:          &bestScore,
		}))
	}

	var tripleCastHistory []struct {
		TripleCastMasterID int64 `gorm:"column:triple_cast_master_id"`
		ClassType          int32 `gorm:"column:class_type"`
		HistoryCount       int32 `gorm:"column:history_count"`
		IsSendedReward     bool  `gorm:"column:is_sended_reward"`
		IsPlayed           bool  `gorm:"column:is_played"`
		ClassChangeType    int32 `gorm:"column:class_change_type"`
		GroupRank          int32 `gorm:"column:group_rank"`
		GlobalRank         int32 `gorm:"column:global_rank"`
		AllClassGlobalRank int32 `gorm:"column:all_class_global_rank"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT triple_cast_master_id, class_type, history_count,
		        is_sended_reward, is_played, class_change_type, group_rank,
		        global_rank, all_class_global_rank
		 FROM triple_cast_history_states
		 WHERE user_id = ? ORDER BY triple_cast_master_id`,
		accountID,
	).Scan(&tripleCastHistory).Error; err != nil {
		return err
	}
	for _, history := range tripleCastHistory {
		*objects = append(*objects, dataObjectUnion(176, &protocol.TripleCastHistory{
			TripleCastMasterId: history.TripleCastMasterID,
			ClassType:          protocol.LeagueClassTypes(history.ClassType),
			HistoryCount:       history.HistoryCount,
			IsSendedReward:     history.IsSendedReward,
			IsPlayed:           history.IsPlayed,
			ClassChangeType:    protocol.LeagueClassChangeTypes(history.ClassChangeType),
			GroupRank:          history.GroupRank,
			GlobalRank:         history.GlobalRank,
			AllClassGlobalRank: history.AllClassGlobalRank,
		}))
	}

	var tripleParties []struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		PartyOrder       int32  `gorm:"column:party_order"`
		Name             string `gorm:"column:name"`
		LeaderPosition   int32  `gorm:"column:leader_position"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, party_order, name, leader_position
		 FROM triple_cast_parties WHERE user_id = ?
		 ORDER BY party_order, protocol_object_id`,
		accountID,
	).Scan(&tripleParties).Error; err != nil {
		return err
	}
	for _, party := range tripleParties {
		*objects = append(*objects, dataObjectUnion(166, &protocol.TripleCastParty{
			Id:             party.ProtocolObjectID,
			Order:          party.PartyOrder,
			Name:           party.Name,
			LeaderPosition: party.LeaderPosition,
		}))
	}

	var tripleSlots []struct {
		ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
		PartyProtocolObjectID   int64  `gorm:"column:party_protocol_object_id"`
		Position                int32  `gorm:"column:position"`
		CharacterProtocolID     int64  `gorm:"column:character_protocol_id"`
		PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
		AccessoryID             *int64 `gorm:"column:accessory_id"`
		BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT s.protocol_object_id, p.protocol_object_id AS party_protocol_object_id,
		        s.position, c.protocol_object_id AS character_protocol_id,
		        s.poster_instance_id,
		        COALESCE(s.imported_accessory_protocol_object_id, s.accessory_instance_id) AS accessory_id,
		        s.bonus_ability_enable_flags
		 FROM triple_cast_party_slots s
		 JOIN triple_cast_parties p ON p.id = s.party_id
		 JOIN character_instances c ON c.id = s.character_instance_id
		 WHERE p.user_id = ?
		 ORDER BY p.party_order, s.position`,
		accountID,
	).Scan(&tripleSlots).Error; err != nil {
		return err
	}
	for _, slot := range tripleSlots {
		*objects = append(*objects, dataObjectUnion(167, &protocol.TripleCastPartySlot{
			Id:                      slot.ProtocolObjectID,
			PartyId:                 slot.PartyProtocolObjectID,
			Position:                slot.Position,
			CharacterId:             slot.CharacterProtocolID,
			PosterId:                slot.PosterInstanceID,
			AccessoryId:             slot.AccessoryID,
			BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusAbilityEnableFlags),
		}))
	}

	if err := s.appendTrialPartyEventUserData(ctx, accountID, objects); err != nil {
		return err
	}
	return nil
}

func (s *UserDataService) appendTrialPartyEventUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var events []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		MasterID         int64 `gorm:"column:trial_party_event_master_id"`
		CurrentStage     int32 `gorm:"column:current_stage_order"`
		IsCompleted      bool  `gorm:"column:is_completed"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, trial_party_event_master_id,
		        current_stage_order, is_completed
		 FROM trial_party_events WHERE user_id = ?
		 ORDER BY trial_party_event_master_id`,
		accountID,
	).Scan(&events).Error; err != nil {
		return err
	}
	for _, event := range events {
		objectID := event.ProtocolObjectID
		if objectID <= 0 {
			objectID = event.MasterID
		}
		*objects = append(*objects, dataObjectUnion(184, &protocol.TrialPartyEvent{
			Id:                      objectID,
			TrialPartyEventMasterId: event.MasterID,
			CurrentStageOrder:       event.CurrentStage,
			IsCompleted:             event.IsCompleted,
		}))
	}

	var stages []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		MasterID         int64 `gorm:"column:trial_party_event_stage_master_id"`
		IsCleared        bool  `gorm:"column:is_cleared"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, trial_party_event_stage_master_id, is_cleared
		 FROM trial_party_event_stages WHERE user_id = ?
		 ORDER BY trial_party_event_stage_master_id`,
		accountID,
	).Scan(&stages).Error; err != nil {
		return err
	}
	for _, stage := range stages {
		objectID := stage.ProtocolObjectID
		if objectID <= 0 {
			objectID = stage.MasterID
		}
		*objects = append(*objects, dataObjectUnion(185, &protocol.TrialPartyEventStage{
			Id:                           objectID,
			TrialPartyEventStageMasterId: stage.MasterID,
			IsCleared:                    stage.IsCleared,
		}))
	}

	var parties []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		StageMasterID    int64 `gorm:"column:trial_party_event_stage_master_id"`
		LeaderPosition   int32 `gorm:"column:leader_position"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, trial_party_event_stage_master_id, leader_position
		 FROM trial_party_event_stage_parties WHERE user_id = ?
		 ORDER BY trial_party_event_stage_master_id`,
		accountID,
	).Scan(&parties).Error; err != nil {
		return err
	}
	for _, party := range parties {
		*objects = append(*objects, dataObjectUnion(186, &protocol.TrialPartyEventStageParty{
			Id:                           party.ProtocolObjectID,
			TrialPartyEventStageMasterId: party.StageMasterID,
			LeaderPosition:               party.LeaderPosition,
		}))
	}

	var slots []struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		PartyProtocolID  int64  `gorm:"column:party_protocol_object_id"`
		Position         int32  `gorm:"column:position"`
		CharacterMaster  int64  `gorm:"column:trial_party_character_master_id"`
		PosterMaster     *int64 `gorm:"column:trial_party_poster_master_id"`
		AccessoryMaster  *int64 `gorm:"column:trial_party_accessory_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, party_protocol_object_id, position,
		        trial_party_character_master_id, trial_party_poster_master_id,
		        trial_party_accessory_master_id
		 FROM trial_party_event_stage_party_slots WHERE user_id = ?
		 ORDER BY party_protocol_object_id, position`,
		accountID,
	).Scan(&slots).Error; err != nil {
		return err
	}
	for _, slot := range slots {
		*objects = append(*objects, dataObjectUnion(187, &protocol.TrialPartyEventStagePartySlot{
			Id:                          slot.ProtocolObjectID,
			TrialPartyEventStagePartyId: slot.PartyProtocolID,
			Position:                    slot.Position,
			TrialPartyCharacterMasterId: slot.CharacterMaster,
			TrialPartyPosterMasterId:    slot.PosterMaster,
			TrialPartyAccessoryMasterId: slot.AccessoryMaster,
		}))
	}
	return nil
}

// GetNotifications returns notifications visible to the authenticated account.
func (s *UserDataService) GetNotifications(ctx context.Context, accountID int64) ([]*protocol.NotificationResult, error) {
	return s.queryNotifications(ctx, &accountID)
}

// GetAnonymousNotifications returns public/anonymous notifications.
func (s *UserDataService) GetAnonymousNotifications(ctx context.Context, _ bool) ([]*protocol.NotificationResult, error) {
	return s.queryNotifications(ctx, nil)
}

func (s *UserDataService) queryNotifications(ctx context.Context, accountID *int64) ([]*protocol.NotificationResult, error) {
	var rows []struct {
		ProtocolNotificationID int64   `gorm:"column:protocol_notification_id"`
		NotificationType       int32   `gorm:"column:notification_type"`
		TabCategory            int32   `gorm:"column:tab_category"`
		Title                  *string `gorm:"column:title"`
		PayloadJSON            *string `gorm:"column:payload_json"`
		CreatedAt              int64   `gorm:"column:created_at"`
	}
	var err error
	if accountID != nil {
		err = s.c.DB.WithContext(ctx).Raw(
			`SELECT protocol_notification_id, notification_type, tab_category, title, payload_json, created_at
			 FROM notifications WHERE user_id IS NULL OR user_id = ? ORDER BY created_at DESC LIMIT 100`,
			*accountID,
		).Scan(&rows).Error
	} else {
		err = s.c.DB.WithContext(ctx).Raw(
			`SELECT protocol_notification_id, notification_type, tab_category, title, payload_json, created_at
			 FROM notifications WHERE user_id IS NULL ORDER BY created_at DESC LIMIT 100`,
		).Scan(&rows).Error
	}
	if err != nil {
		return []*protocol.NotificationResult{}, nil
	}

	out := make([]*protocol.NotificationResult, 0, len(rows))
	for i, r := range rows {
		title := ""
		if r.Title != nil {
			title = *r.Title
		}
		banner := ""
		if r.PayloadJSON != nil {
			var meta map[string]any
			if json.Unmarshal([]byte(*r.PayloadJSON), &meta) == nil {
				if v, ok := meta["banner_path"].(string); ok {
					banner = v
				}
			}
		}
		t := time.UnixMilli(r.CreatedAt).UTC()
		out = append(out, &protocol.NotificationResult{
			Id:                      r.ProtocolNotificationID,
			BannerPath:              banner,
			Title:                   title,
			PostingAt:               t,
			LastUpdatedAt:           t,
			NotificationTabCategory: protocol.NotificationTabCategory(r.TabCategory),
			NotificationCategory:    protocol.NotificationCategory(r.NotificationType),
			IsConfirmation:          false,
			Order:                   int32(i + 1),
		})
	}
	return out, nil
}

// GetNotificationContent fetches a single notification's full content by protocol notification ID.
func (s *UserDataService) GetNotificationContent(ctx context.Context, notificationID int64) (*protocol.NotificationContentResult, error) {
	if notificationID <= 0 {
		return nil, nil
	}
	var row struct {
		ProtocolNotificationID int64   `gorm:"column:protocol_notification_id"`
		NotificationType       int32   `gorm:"column:notification_type"`
		TabCategory            int32   `gorm:"column:tab_category"`
		Title                  *string `gorm:"column:title"`
		Body                   *string `gorm:"column:body"`
		PayloadJSON            *string `gorm:"column:payload_json"`
		CreatedAt              int64   `gorm:"column:created_at"`
	}
	err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_notification_id, notification_type, tab_category, title, body, payload_json, created_at
		 FROM notifications WHERE protocol_notification_id = ? LIMIT 1`,
		notificationID,
	).Scan(&row).Error
	if err != nil || row.ProtocolNotificationID == 0 {
		return nil, nil
	}
	title, body, banner := "", "", ""
	if row.Title != nil {
		title = *row.Title
	}
	if row.Body != nil {
		body = *row.Body
	}
	if row.PayloadJSON != nil {
		var meta map[string]any
		if json.Unmarshal([]byte(*row.PayloadJSON), &meta) == nil {
			if v, ok := meta["banner_path"].(string); ok {
				banner = v
			}
		}
	}
	t := time.UnixMilli(row.CreatedAt).UTC()
	return &protocol.NotificationContentResult{
		Id:                      row.ProtocolNotificationID,
		Body:                    body,
		Title:                   title,
		PostingAt:               t,
		LastUpdatedAt:           t,
		NotificationTabCategory: protocol.NotificationTabCategory(row.TabCategory),
		NotificationCategory:    protocol.NotificationCategory(row.NotificationType),
		BannerPath:              banner,
	}, nil
}

// UpdateNotificationReadTime persists the last-read timestamp for a notification tab category.
func (s *UserDataService) UpdateNotificationReadTime(ctx context.Context, accountID int64, payload protocol.ReadNotificationPayload) (*protocol.Notification, error) {
	col := ""
	switch payload.TabCategory {
	case protocol.NotificationTabCategory_Important:
		col = "important_read_at"
	case protocol.NotificationTabCategory_UpdateInformation:
		col = "update_read_at"
	case protocol.NotificationTabCategory_BugInformation:
		col = "bug_read_at"
	default:
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_tab_category"}
	}
	readAtMs := payload.ReadAt.UTC().UnixMilli()
	nowMs := s.c.Clock.NowUTC().UnixMilli()

	err := s.c.DB.WithContext(ctx).Exec(
		`INSERT INTO user_notification_states (user_id, `+col+`, updated_at, revision)
		 VALUES (?, ?, ?, 1)
		 ON CONFLICT (user_id) DO UPDATE
		 SET `+col+` = EXCLUDED.`+col+`, updated_at = EXCLUDED.updated_at, revision = user_notification_states.revision + 1`,
		accountID, readAtMs, nowMs,
	).Error
	if err != nil {
		return nil, err
	}
	return s.loadNotificationState(ctx, accountID)
}

// CheckReceiveLoginBonus returns pending login bonus grants (empty when none are configured).
func (s *UserDataService) CheckReceiveLoginBonus(_ context.Context, _ int64) ([]*protocol.LoginBonusResult, []any, error) {
	return []*protocol.LoginBonusResult{}, []any{}, nil
}

// RecoverStaminaByJewel spends jewels to recover player stamina.
func (s *UserDataService) RecoverStaminaByJewel(ctx context.Context, accountID int64, times int32) (*protocol.User, *protocol.Currency, error) {
	cost := int64(times) * staminaRecoveryJewelCostPerTime
	gain := times * staminaRecoveryAmountPerTime
	nowMs := s.c.Clock.NowUTC().UnixMilli()

	var updatedUser *protocol.User
	var updatedCurrency *protocol.Currency

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var profile model.UserProfile
		if err := tx.First(&profile, "user_id = ?", accountID).Error; err != nil {
			return err
		}
		var jewel model.AssetWallet
		if err := tx.Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", accountID, currencyTypeJewel).
			First(&jewel).Error; err != nil {
			return &DomainError{StatusCode: http.StatusBadRequest, Reason: "insufficient_jewel"}
		}
		totalJewel := jewel.FreeAmount + jewel.PaidAmount
		if totalJewel < cost {
			return &DomainError{StatusCode: http.StatusBadRequest, Reason: "insufficient_jewel"}
		}
		// Spend free jewel first, then paid jewel
		remaining := cost
		if jewel.FreeAmount >= remaining {
			jewel.FreeAmount -= remaining
			remaining = 0
		} else {
			remaining -= jewel.FreeAmount
			jewel.FreeAmount = 0
			jewel.PaidAmount -= remaining
		}
		jewel.UpdatedAt = nowMs
		if err := tx.Save(&jewel).Error; err != nil {
			return err
		}

		profile.CurrentStamina += gain
		profile.StaminaRecoverTimesWithJewel += times
		profile.UpdatedAt = nowMs
		if err := tx.Save(&profile).Error; err != nil {
			return err
		}

		var wallets []model.AssetWallet
		if err := tx.Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
			return err
		}
		updatedUser = ToProtocolUser(&profile, wallets)
		updatedCurrency = &protocol.Currency{
			Id:        accountID,
			Coin:      updatedUser.Coin,
			FreeJewel: updatedUser.FreeJewel,
			PaidJewel: updatedUser.PaidJewel,
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return updatedUser, updatedCurrency, nil
}

// UpdateHomeDisplayPreference updates user_home_display_preferences and returns the updated object.
func (s *UserDataService) UpdateHomeDisplayPreference(ctx context.Context, accountID int64, p protocol.UpdateHomeDisplayPreferencePayload) (*protocol.HomeDisplayPreference, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	valOrZero := func(v *int64) int64 {
		if v == nil {
			return 0
		}
		return *v
	}
	res := s.c.DB.WithContext(ctx).Exec(
		`INSERT INTO user_home_display_preferences (
			user_id, protocol_object_id, character_base_master_id, costume_master_id,
			member_character_base_master_id, story_character_base_master_id, shop_character_base_master_id,
			member_costume_master_id, story_costume_master_id, shop_costume_master_id,
			illust_character_master_id, display_awakening_status, home_character_display_type,
			login_bonus_character_base_master_id, login_bonus_costume_master_id, updated_at, revision
		) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id) DO UPDATE SET
			character_base_master_id = EXCLUDED.character_base_master_id,
			costume_master_id = EXCLUDED.costume_master_id,
			member_character_base_master_id = EXCLUDED.member_character_base_master_id,
			story_character_base_master_id = EXCLUDED.story_character_base_master_id,
			shop_character_base_master_id = EXCLUDED.shop_character_base_master_id,
			member_costume_master_id = EXCLUDED.member_costume_master_id,
			story_costume_master_id = EXCLUDED.story_costume_master_id,
			shop_costume_master_id = EXCLUDED.shop_costume_master_id,
			illust_character_master_id = EXCLUDED.illust_character_master_id,
			display_awakening_status = EXCLUDED.display_awakening_status,
			home_character_display_type = EXCLUDED.home_character_display_type,
			login_bonus_character_base_master_id = EXCLUDED.login_bonus_character_base_master_id,
			login_bonus_costume_master_id = EXCLUDED.login_bonus_costume_master_id,
			updated_at = EXCLUDED.updated_at,
			revision = user_home_display_preferences.revision + 1`,
		accountID,
		valOrZero(p.HomeCharacterBaseMasterId),
		valOrZero(p.HomeCostumeMasterId),
		valOrZero(p.MemberCharacterBaseMasterId),
		valOrZero(p.StoryCharacterBaseMasterId),
		valOrZero(p.ShopCharacterBaseMasterId),
		valOrZero(p.MemberCostumeMasterId),
		valOrZero(p.StoryCostumeMasterId),
		valOrZero(p.ShopCostumeMasterId),
		p.IllustCharacterMasterId,
		p.DisplayAwakeningStatus,
		int32(p.HomeCharacterDisplayType),
		valOrZero(p.LoginBonusCharacterBaseMasterId),
		valOrZero(p.LoginBonusSpineCostumeMasterId),
		nowMs,
	)
	if res.Error != nil {
		return nil, res.Error
	}
	pref, _, err := s.loadHomeDisplayAndBGM(ctx, accountID)
	return pref, err
}

// SetHomeBGM updates the player's home BGM preference.
func (s *UserDataService) SetHomeBGM(ctx context.Context, accountID, bgmMasterID int64, selType protocol.HomeBGMSelectionTypes, detailMasterID int64) (*protocol.HomeBGM, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var detailPtr *int64
	if detailMasterID > 0 {
		d := detailMasterID
		detailPtr = &d
	}
	if err := s.c.DB.WithContext(ctx).Exec(
		`INSERT INTO user_home_display_preferences (user_id, protocol_object_id, bgm_master_id, bgm_selection_type, bgm_detail_master_id, updated_at, revision)
		 VALUES (?, 1, ?, ?, ?, ?, 1)
		 ON CONFLICT (user_id) DO UPDATE SET
		 	bgm_master_id = EXCLUDED.bgm_master_id,
		 	bgm_selection_type = EXCLUDED.bgm_selection_type,
		 	bgm_detail_master_id = EXCLUDED.bgm_detail_master_id,
		 	updated_at = EXCLUDED.updated_at,
		 	revision = user_home_display_preferences.revision + 1`,
		accountID, bgmMasterID, int32(selType), detailPtr, nowMs,
	).Error; err != nil {
		return nil, err
	}
	return &protocol.HomeBGM{
		HomeBGMMasterId:       bgmMasterID,
		SelectionType:         selType,
		HomeBGMDetailMasterId: detailPtr,
	}, nil
}

// UpdateTutorial persists tutorial_status on user_profiles and returns the updated User.
func (s *UserDataService) UpdateTutorial(ctx context.Context, accountID int64, status protocol.TutorialStatus) (*protocol.User, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	res := s.c.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"tutorial_status": int32(status),
			"updated_at":      nowMs,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, &DomainError{StatusCode: http.StatusInternalServerError, Reason: "profile_not_found"}
	}
	return NewAccountService(s.c).GetCurrentUser(ctx, accountID)
}

// UpdateSplashLastDisplayTime updates splash_last_displayed_at on user_profiles.
func (s *UserDataService) UpdateSplashLastDisplayTime(ctx context.Context, accountID int64, at time.Time) (*protocol.User, error) {
	atMs := at.UTC().UnixMilli()
	if err := s.c.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"splash_last_displayed_at": atMs,
			"updated_at":               atMs,
		}).Error; err != nil {
		return nil, err
	}
	return NewAccountService(s.c).GetCurrentUser(ctx, accountID)
}

// MarkGameHintsRead marks the given page categories as read and returns the updated GameHint objects.
func (s *UserDataService) MarkGameHintsRead(ctx context.Context, accountID int64, categories []protocol.PageCategories) ([]*protocol.GameHint, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	out := make([]*protocol.GameHint, 0, len(categories))
	for _, cat := range categories {
		catVal := int32(cat)
		if err := s.c.DB.WithContext(ctx).Exec(
			`INSERT INTO user_game_hints (user_id, hint_master_id, page_category, viewed, protocol_object_id, updated_at, revision)
			 VALUES (?, ?, ?, true, ?, ?, 1)
			 ON CONFLICT (user_id, hint_master_id) DO UPDATE SET viewed = true, updated_at = EXCLUDED.updated_at, revision = user_game_hints.revision + 1`,
			accountID, int64(catVal), catVal, int64(catVal), nowMs,
		).Error; err != nil {
			return nil, err
		}
		out = append(out, &protocol.GameHint{
			Id:             int64(catVal),
			PageCategory:   cat,
			HasAlreadyRead: true,
		})
	}
	return out, nil
}

// ReleasePlayerRankCap clears the rank cap flag on user_profiles.
func (s *UserDataService) ReleasePlayerRankCap(ctx context.Context, accountID int64) ([]any, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	if err := s.c.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"is_caped_player_rank":               false,
			"require_caped_player_rank_announce": false,
			"updated_at":                         nowMs,
		}).Error; err != nil {
		return nil, err
	}
	user, err := NewAccountService(s.c).GetCurrentUser(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return []any{user}, nil
}

// UpdateCapedPlayerRankAnnounce clears require_caped_player_rank_announce on user_profiles.
func (s *UserDataService) UpdateCapedPlayerRankAnnounce(ctx context.Context, accountID int64) (*protocol.User, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	if err := s.c.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"require_caped_player_rank_announce": false,
			"updated_at":                         nowMs,
		}).Error; err != nil {
		return nil, err
	}
	return NewAccountService(s.c).GetCurrentUser(ctx, accountID)
}

// EditProfile updates editable profile fields on user_profiles and returns the updated UserProfile.
func (s *UserDataService) EditProfile(ctx context.Context, accountID int64, p protocol.EditUserProfilePayload) (*protocol.UserProfile, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" || len([]rune(name)) > 20 {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_name"}
	}
	intro := strings.TrimSpace(p.Introduction)
	if len([]rune(intro)) > 100 {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_introduction"}
	}

	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var profile model.UserProfile
	if err := s.c.DB.WithContext(ctx).First(&profile, "user_id = ?", accountID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, &DomainError{StatusCode: http.StatusNotFound, Reason: "profile_not_found"}
		}
		return nil, err
	}

	profile.DisplayName = name
	profile.Comment = intro
	if p.MainUCharacterId > 0 {
		profile.MainUCharacterID = p.MainUCharacterId
	}
	if p.MainCharacterMasterId > 0 {
		id := p.MainCharacterMasterId
		profile.FavoriteCharacterMasterID = &id
	}
	profile.NameplateMasterID = p.MNameplateId
	if p.MNameColorId > 0 {
		id := p.MNameColorId
		profile.NameColorMasterID = &id
	}
	profile.TrophyMasterID = p.MTrophyId1
	profile.TrophyMasterID2 = p.MTrophyId2
	profile.TrophyMasterID3 = p.MTrophyId3
	profile.IsPublicPlayerRate = p.IsPublicPlayerRate
	if p.IconFrameMasterId > 0 {
		id := p.IconFrameMasterId
		profile.IconFrameMasterID = &id
	}
	profile.UpdatedAt = nowMs

	if err := s.c.DB.WithContext(ctx).Save(&profile).Error; err != nil {
		return nil, err
	}
	return toProtocolUserProfile(&profile), nil
}

func (s *UserDataService) loadHomeDisplayAndBGM(ctx context.Context, accountID int64) (*protocol.HomeDisplayPreference, *protocol.HomeBGM, error) {
	var row struct {
		ProtocolObjectID                int64  `gorm:"column:protocol_object_id"`
		CharacterBaseMasterID           int64  `gorm:"column:character_base_master_id"`
		CostumeMasterID                 int64  `gorm:"column:costume_master_id"`
		MemberCharacterBaseMasterID     int64  `gorm:"column:member_character_base_master_id"`
		StoryCharacterBaseMasterID      int64  `gorm:"column:story_character_base_master_id"`
		ShopCharacterBaseMasterID       int64  `gorm:"column:shop_character_base_master_id"`
		MemberCostumeMasterID           int64  `gorm:"column:member_costume_master_id"`
		StoryCostumeMasterID            int64  `gorm:"column:story_costume_master_id"`
		ShopCostumeMasterID             int64  `gorm:"column:shop_costume_master_id"`
		IllustCharacterMasterID         int64  `gorm:"column:illust_character_master_id"`
		DisplayAwakeningStatus          bool   `gorm:"column:display_awakening_status"`
		HomeCharacterDisplayType        int32  `gorm:"column:home_character_display_type"`
		LoginBonusCharacterBaseMasterID int64  `gorm:"column:login_bonus_character_base_master_id"`
		LoginBonusCostumeMasterID       int64  `gorm:"column:login_bonus_costume_master_id"`
		BGMMasterID                     *int64 `gorm:"column:bgm_master_id"`
		BGMSelectionType                int32  `gorm:"column:bgm_selection_type"`
		BGMDetailMasterID               *int64 `gorm:"column:bgm_detail_master_id"`
	}
	err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, character_base_master_id, costume_master_id,
		        member_character_base_master_id, story_character_base_master_id, shop_character_base_master_id,
		        member_costume_master_id, story_costume_master_id, shop_costume_master_id,
		        illust_character_master_id, display_awakening_status, home_character_display_type,
		        login_bonus_character_base_master_id, login_bonus_costume_master_id,
		        bgm_master_id, bgm_selection_type, bgm_detail_master_id
		 FROM user_home_display_preferences WHERE user_id = ?`,
		accountID,
	).Scan(&row).Error
	if err != nil || row.ProtocolObjectID == 0 {
		return nil, nil, err
	}
	ptrIfPos := func(v int64) *int64 {
		if v <= 0 {
			return nil
		}
		x := v
		return &x
	}
	pref := &protocol.HomeDisplayPreference{
		Id:                              row.ProtocolObjectID,
		HomeCharacterBaseMasterId:       ptrIfPos(row.CharacterBaseMasterID),
		MemberCharacterBaseMasterId:     ptrIfPos(row.MemberCharacterBaseMasterID),
		StoryCharacterBaseMasterId:      ptrIfPos(row.StoryCharacterBaseMasterID),
		ShopCharacterBaseMasterId:       ptrIfPos(row.ShopCharacterBaseMasterID),
		HomeCostumeMasterId:             ptrIfPos(row.CostumeMasterID),
		MemberCostumeMasterId:           ptrIfPos(row.MemberCostumeMasterID),
		StoryCostumeMasterId:            ptrIfPos(row.StoryCostumeMasterID),
		ShopCostumeMasterId:             ptrIfPos(row.ShopCostumeMasterID),
		IllustCharacterMasterId:         row.IllustCharacterMasterID,
		DisplayAwakeningStatus:          row.DisplayAwakeningStatus,
		HomeCharacterDisplayType:        protocol.HomeCharacterDisplayTypes(row.HomeCharacterDisplayType),
		LoginBonusCharacterBaseMasterId: ptrIfPos(row.LoginBonusCharacterBaseMasterID),
		LoginBonusCostumeMasterId:       ptrIfPos(row.LoginBonusCostumeMasterID),
	}
	var bgm *protocol.HomeBGM
	if row.BGMMasterID != nil {
		sel := protocol.HomeBGMSelectionTypes(row.BGMSelectionType)
		if sel != protocol.HomeBGMSelectionTypes_Random {
			sel = protocol.HomeBGMSelectionTypes_UserSelect
		}
		bgm = &protocol.HomeBGM{
			HomeBGMMasterId:       *row.BGMMasterID,
			SelectionType:         sel,
			HomeBGMDetailMasterId: row.BGMDetailMasterID,
		}
	}
	return pref, bgm, nil
}

func (s *UserDataService) loadNotificationState(ctx context.Context, accountID int64) (*protocol.Notification, error) {
	var row struct {
		UserID          int64  `gorm:"column:user_id"`
		ImportantReadAt *int64 `gorm:"column:important_read_at"`
		UpdateReadAt    *int64 `gorm:"column:update_read_at"`
		BugReadAt       *int64 `gorm:"column:bug_read_at"`
	}
	err := s.c.DB.WithContext(ctx).Raw(
		`SELECT user_id, important_read_at, update_read_at, bug_read_at FROM user_notification_states WHERE user_id = ?`,
		accountID,
	).Scan(&row).Error
	if err != nil || row.UserID == 0 {
		return nil, err
	}
	toTime := func(ms *int64) time.Time {
		if ms == nil || *ms <= 0 {
			return time.Unix(0, 0).UTC()
		}
		return time.UnixMilli(*ms).UTC()
	}
	return &protocol.Notification{
		Id:              row.UserID,
		ImportantReadAt: toTime(row.ImportantReadAt),
		UpdateReadAt:    toTime(row.UpdateReadAt),
		BugReadAt:       toTime(row.BugReadAt),
	}, nil
}

func toProtocolUserProfile(p *model.UserProfile) *protocol.UserProfile {
	var nameColorID int64
	if p.NameColorMasterID != nil {
		nameColorID = *p.NameColorMasterID
	}
	var mainCharMasterID int64
	if p.FavoriteCharacterMasterID != nil {
		mainCharMasterID = *p.FavoriteCharacterMasterID
	}
	var iconFrameMasterID int64
	if p.IconFrameMasterID != nil {
		iconFrameMasterID = *p.IconFrameMasterID
	}
	return &protocol.UserProfile{
		Id:                    p.ProtocolObjectID,
		Name:                  p.DisplayName,
		Introduction:          p.Comment,
		MainUCharacterId:      p.MainUCharacterID,
		MNameplateId:          p.NameplateMasterID,
		MNameColorId:          nameColorID,
		MTrophyId1:            p.TrophyMasterID,
		MTrophyId2:            p.TrophyMasterID2,
		MTrophyId3:            p.TrophyMasterID3,
		PlayerRate:            p.PlayerRateExact,
		IsPublicPlayerRate:    p.IsPublicPlayerRate,
		IsPublicAlbumMainPage: p.IsPublicAlbumMainPage,
		MainCharacterMasterId: mainCharMasterID,
		IconFrameMasterId:     iconFrameMasterID,
	}
}

func dataObjectUnion(key int32, value any) protocol.IDataObjectUnion {
	return protocol.IDataObjectUnion{Key: key, Value: value}
}

func decodeInt64MessagePack(value []byte) []int64 {
	if len(value) == 0 {
		return []int64{}
	}
	var decoded []int64
	if err := msgpack.Unmarshal(value, &decoded); err != nil || decoded == nil {
		return []int64{}
	}
	return decoded
}

func maxJSONArrayInt32(value string) int32 {
	var values []int32
	if err := json.Unmarshal([]byte(value), &values); err != nil || len(values) == 0 {
		return 0
	}
	maximum := values[0]
	for _, candidate := range values[1:] {
		if candidate > maximum {
			maximum = candidate
		}
	}
	return maximum
}

func unixMilliTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func unixMilliTimeValue(ms *int64) time.Time {
	if ms == nil {
		return time.Time{}
	}
	return unixMilliTime(*ms)
}

func unixMilliTimePtr(ms *int64) *time.Time {
	if ms == nil || *ms <= 0 {
		return nil
	}
	value := unixMilliTime(*ms)
	return &value
}

func valueOr(value *int64, fallback int64) int64 {
	if value == nil {
		return fallback
	}
	return *value
}

func maxInt32Value(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}
