package userdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Progress and Extended Snapshot Objects ///////////////////

func (s *Service) appendProgressUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	var hints []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		PageCategory     int32 `gorm:"column:page_category"`
		Viewed           bool  `gorm:"column:viewed"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Table("official_user_imports").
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
		if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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

func (s *Service) appendExtendedUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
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

/////////////////// Additional Progress Snapshot Objects ///////////////////

func (s *Service) appendAdditionalProgressUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	var pickupMissions []struct {
		MissionMasterID int64  `gorm:"column:mission_master_id"`
		ReceivedIDs     []byte `gorm:"column:received_detail_master_ids_msgpack"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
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

	nowMs := s.d.Clock.NowUTC().UnixMilli()
	var buffs []struct {
		ID               int64 `gorm:"column:id"`
		EffectType       int32 `gorm:"column:effect_type"`
		BuffItemMasterID int64 `gorm:"column:buff_item_master_id"`
		ValidUntil       int64 `gorm:"column:valid_until"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	err := s.d.DB.WithContext(ctx).
		Where("user_id = ?", accountID).
		Take(&invitationState).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		invitationMissions, err := s.buildFriendInvitationMissionObjects(
			ctx,
			s.d.DB,
			accountID,
			invitationState,
			s.d.Clock.NowUTC(),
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
