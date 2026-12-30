package userdata

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Snapshot Assembly and Ordering ///////////////////

// BuildUserDataSnapshot builds the ordered /api/data/user snapshot array.
func (s *Service) BuildUserDataSnapshot(ctx context.Context, accountID int64) ([]any, error) {
	unions, err := s.GetUserData(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return orderUserDataSnapshot(unions), nil
}

// GetUserData assembles the complete /api/data/user snapshot as explicit
// IDataObjectUnion entries with the same union tags used by SiriusServer.
// GetUserData assembles all IDataObjectUnion entries for /api/data/user.
func (s *Service) GetUserData(ctx context.Context, accountID int64) ([]protocol.IDataObjectUnion, error) {
	var characterCount, musicCount int64
	if err := s.d.DB.WithContext(ctx).Table("character_instances").
		Where("user_id = ?", accountID).Count(&characterCount).Error; err != nil {
		return nil, err
	}
	if err := s.d.DB.WithContext(ctx).Table("music_states").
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

/////////////////// Snapshot Mission and Shop Reconciliation ///////////////////

func (s *Service) reconcileUserDataSnapshotState(ctx context.Context, accountID int64) error {
	md := s.masterDatabase()
	if md == nil {
		return nil
	}
	now := s.d.Clock.NowUTC()
	return db.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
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

/////////////////// Core Profile and Player Objects ///////////////////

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

func (s *Service) appendCoreUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) (snapshotCoreContext, error) {
	var profile snapshotProfileRow
	if err := s.d.DB.WithContext(ctx).Raw(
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
		if err := s.d.DB.WithContext(ctx).Raw(
			`SELECT protocol_object_id, character_master_id, display_awakening_status
			 FROM character_instances
			 WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`,
			accountID, profile.MainUCharacterID,
		).Scan(&mainCharacter).Error; err != nil {
			return snapshotCoreContext{}, err
		}
	}
	if mainCharacter.ProtocolObjectID == 0 && profile.FavoriteCharacterMasterID != nil {
		if err := s.d.DB.WithContext(ctx).Raw(
			`SELECT protocol_object_id, character_master_id, display_awakening_status
			 FROM character_instances
			 WHERE user_id = ? AND character_master_id = ? LIMIT 1`,
			accountID, *profile.FavoriteCharacterMasterID,
		).Scan(&mainCharacter).Error; err != nil {
			return snapshotCoreContext{}, err
		}
	}
	if mainCharacter.ProtocolObjectID == 0 {
		if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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

func (s *Service) appendCoreDerivedUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	var notificationState struct {
		ImportantReadAt *int64 `gorm:"column:important_read_at"`
		UpdateReadAt    *int64 `gorm:"column:update_read_at"`
		BugReadAt       *int64 `gorm:"column:bug_read_at"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT limit_type, period_key, current_value, maximum_value, updated_at
		 FROM user_limits WHERE user_id = ? ORDER BY updated_at DESC`,
		accountID,
	).Scan(&limits).Error; err != nil {
		return err
	}
	periodKey := s.d.Clock.NowUTC().UTC().Format("2006-01-02")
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
	if err := s.d.DB.WithContext(ctx).Raw(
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
	if err := s.d.DB.WithContext(ctx).Raw(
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

	// Load Olivier SpRate (星章) records so the client displays accurate star totals on login.
	var spRates []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		LiveMasterID     int64 `gorm:"column:live_master_id"`
		Point            int32 `gorm:"column:point"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, live_master_id, point
		 FROM sp_rate_states WHERE user_id = ? AND point > 0 ORDER BY live_master_id`,
		accountID,
	).Scan(&spRates).Error; err == nil {
		for _, sp := range spRates {
			id := sp.ProtocolObjectID
			if id <= 0 {
				id = sp.LiveMasterID
			}
			*objects = append(*objects, protocol.IDataObjectUnion{
				Value: &protocol.SpRate{
					Id:           id,
					LiveMasterId: sp.LiveMasterID,
					Point:        sp.Point,
				},
			})
		}
	}
	return nil
}
