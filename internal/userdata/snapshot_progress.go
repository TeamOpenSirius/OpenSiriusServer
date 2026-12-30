package userdata

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Snapshot Mission Progress Reconciliation ///////////////////

func (s *Service) reconcileSnapshotMissionProgress(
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

	friendCount, err := acceptedFriendCount(ctx, tx, accountID)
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

	nowMs := now.UnixMilli()
	if dailyCompleted, err := activeDailyCompletedCount(ctx, tx, accountID, md, dailyPeriodKey(now), now); err != nil {
		return err
	} else {
		progress[100300] = dailyCompleted
	}
	if purchased, err := dailyFreePackPurchased(ctx, tx, accountID, dailyPeriodKey(now)); err != nil {
		return err
	} else if purchased {
		progress[100400] = 1
	}
	if err := s.reconcileMissions(ctx, tx, accountID, progress, nowMs); err != nil {
		return err
	}
	if s.hooks.ReconcileBeginnerMissions != nil {
		return s.hooks.ReconcileBeginnerMissions(ctx, tx, accountID, nowMs)
	}
	return nil
}

/////////////////// Weekly Mission and Daily Shop State Helpers ///////////////////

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
	periodKey := weeklyPeriodKey(now)
	nowMs := now.UnixMilli()
	for _, master := range md.MissionMaster.All() {
		if master.Id <= 0 ||
			master.MissionCategory != protocol.MissionCategories_Weekly ||
			!masterWindowActive(master.StartDate, master.EndDate, now) {
			continue
		}
		stages := sortedMissionStages(&master)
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

/////////////////// Shop and Album Snapshot Objects ///////////////////

func (s *Service) appendShopUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var market struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		LastRefreshedAt  int64 `gorm:"column:last_refreshed_at"`
		RefreshTimes     int32 `gorm:"column:refresh_times"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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

func (s *Service) appendAlbumMediaUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var pages []struct {
		ID                 int64  `gorm:"column:id"`
		Page               int32  `gorm:"column:page_index"`
		LayoutType         int32  `gorm:"column:layout_type"`
		Publishing         bool   `gorm:"column:publishing"`
		ItemsMsgpack       []byte `gorm:"column:items_msgpack"`
		PageJSON           string `gorm:"column:page_json"`
		AlbumThemeMasterID *int64 `gorm:"column:album_theme_master_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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

/////////////////// Period and Mission Helper Functions ///////////////////

func weeklyPeriodKey(now time.Time) string {
	jst := now.In(time.FixedZone("JST", 9*3600)).Add(-5 * time.Hour)
	day := time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, jst.Location())
	daysFromMonday := (int(day.Weekday()) + 6) % 7
	monday := day.AddDate(0, 0, -daysFromMonday)
	return fmt.Sprintf("weekly:%04d-%02d-%02d", monday.Year(), int(monday.Month()), monday.Day())
}

func dailyPeriodKey(now time.Time) string {
	jst := now.In(time.FixedZone("JST", 9*3600)).Add(-5 * time.Hour)
	return fmt.Sprintf("daily:%04d-%02d-%02d", jst.Year(), int(jst.Month()), jst.Day())
}

func dailyFreePackPurchased(ctx context.Context, tx *gorm.DB, userID int64, periodKey string) (bool, error) {
	var count int64
	err := tx.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM user_jewel_shop_states
		 WHERE user_id = ? AND jewel_shop_item_master_id = 4101 AND current_period_key = ? AND purchase_count > 0`,
		userID, periodKey,
	).Scan(&count).Error
	return count > 0, err
}

func activeDailyCompletedCount(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	periodKey string,
	now time.Time,
) (int64, error) {
	activeIDs := make([]int64, 0)
	if md != nil && md.MissionMaster != nil {
		for _, m := range md.MissionMaster.All() {
			active := (m.StartDate.IsZero() || !now.Before(m.StartDate)) && (m.EndDate.IsZero() || now.Before(m.EndDate))
			if m.Id > 0 && m.Id != 100300 && m.MissionCategory == protocol.MissionCategories_Daily && active {
				activeIDs = append(activeIDs, m.Id)
			}
		}
	}
	if len(activeIDs) == 0 {
		return 0, nil
	}
	var count int64
	err := tx.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM mission_progress
		 WHERE user_id = ? AND mission_master_id IN ? AND period_key = ? AND status >= 2`,
		userID, activeIDs, periodKey,
	).Scan(&count).Error
	return count, err
}

func sortedMissionStages(m *protocol.MissionMaster) []*protocol.MissionStageMaster {
	stages := make([]*protocol.MissionStageMaster, 0, len(m.Stages))
	for _, st := range m.Stages {
		if st != nil && st.Id > 0 && st.StageGoalValue > 0 {
			stages = append(stages, st)
		}
	}
	sort.SliceStable(stages, func(i, j int) bool {
		if stages[i].MissionStageOrder != stages[j].MissionStageOrder {
			return stages[i].MissionStageOrder < stages[j].MissionStageOrder
		}
		return stages[i].Id < stages[j].Id
	})
	return stages
}

type userJewelShopStateRecord struct {
	UserID                int64  `gorm:"column:user_id;primaryKey"`
	JewelShopItemMasterID int64  `gorm:"column:jewel_shop_item_master_id;primaryKey"`
	ProtocolObjectID      int64  `gorm:"column:protocol_object_id;not null"`
	CurrentPeriodKey      string `gorm:"column:current_period_key;not null"`
	PurchaseCount         int32  `gorm:"column:purchase_count;not null"`
	TotalPurchaseCount    int32  `gorm:"column:total_purchase_count;not null"`
	RepurchaseAt          *int64 `gorm:"column:repurchase_at"`
	FirstPurchasedAt      *int64 `gorm:"column:first_purchased_at"`
	LastPurchasedAt       *int64 `gorm:"column:last_purchased_at"`
	UpdatedAt             int64  `gorm:"column:updated_at;not null"`
	Revision              int64  `gorm:"column:revision;not null"`
}

func (userJewelShopStateRecord) TableName() string { return "user_jewel_shop_states" }

type shopPurchasePeriod struct {
	PeriodKey    string
	RepurchaseAt *int64
}

func resolveShopPurchasePeriod(replaceType protocol.ShopReplaceTypes, now time.Time) (shopPurchasePeriod, error) {
	shifted := now.In(core.JST).Add(-5 * time.Hour)
	date := time.Date(shifted.Year(), shifted.Month(), shifted.Day(), 0, 0, 0, 0, core.JST)
	switch replaceType {
	case protocol.ShopReplaceTypes_None:
		return shopPurchasePeriod{PeriodKey: "all"}, nil
	case protocol.ShopReplaceTypes_Daily:
		next := date.AddDate(0, 0, 1).Add(5 * time.Hour).UTC().UnixMilli()
		return shopPurchasePeriod{PeriodKey: "daily:" + date.Format("2006-01-02"), RepurchaseAt: &next}, nil
	case protocol.ShopReplaceTypes_Weekly:
		daysSinceMonday := (int(date.Weekday()) + 6) % 7
		start := date.AddDate(0, 0, -daysSinceMonday)
		next := start.AddDate(0, 0, 7).Add(5 * time.Hour).UTC().UnixMilli()
		year, week := date.ISOWeek()
		return shopPurchasePeriod{PeriodKey: fmt.Sprintf("weekly:%04d-W%02d", year, week), RepurchaseAt: &next}, nil
	case protocol.ShopReplaceTypes_Monthly:
		monthStart := time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, core.JST)
		next := monthStart.AddDate(0, 1, 0).Add(5 * time.Hour).UTC().UnixMilli()
		return shopPurchasePeriod{PeriodKey: fmt.Sprintf("monthly:%04d-%02d", date.Year(), int(date.Month())), RepurchaseAt: &next}, nil
	default:
		return shopPurchasePeriod{}, &DomainError{StatusCode: 400, Reason: "unsupported_replace_type"}
	}
}
