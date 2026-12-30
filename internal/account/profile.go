package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Protocol User Projection ///////////////////

func init() {
	msgpack.Register(protocol.User{}, encodeProtocolUser, nil)
}

// ValidateEditProfile mirrors ProfileEditService input validation before character ownership checks.
func (s *Service) ValidateEditProfile(p protocol.EditUserProfilePayload) bool {
	if strings.TrimSpace(p.Name) == "" {
		return false
	}
	if p.MainUCharacterId <= 0 && p.MainCharacterMasterId <= 0 {
		return false
	}
	return p.HomeSkinMasterId >= 0
}

// ToProtocolUser converts a DB UserProfile and AssetWallets into protocol.User.
// Deprecated PaidJewel, FreeJewel, and Coin fields are zeroed to match C# UserProtocolProjection.
func ToProtocolUser(p *model.UserProfile, _ []model.AssetWallet) *protocol.User {
	circleID := ""
	if p.CircleID != nil {
		circleID = fmt.Sprintf("%d", *p.CircleID)
	}
	var circleRestrictEnd time.Time
	if p.CircleUsageRestrictionsEndAt != nil {
		circleRestrictEnd = core.JSTWireTimeFromMs(*p.CircleUsageRestrictionsEndAt)
	}
	var splashAt time.Time
	if p.SplashLastDisplayedAt != nil {
		splashAt = core.JSTWireTimeFromMs(*p.SplashLastDisplayedAt)
	}
	return &protocol.User{
		Id:                             p.UserID,
		PlayerRank:                     p.PlayerRank,
		CurrentRankPoint:               int32(p.CurrentRankPoint),
		CurrentStamina:                 p.CurrentStamina,
		MaxStaminaRestoredAt:           core.JSTWireTimeFromMs(p.MaxStaminaRestoredAt),
		PaidJewel:                      0,
		FreeJewel:                      0,
		Coin:                           0,
		PlayerRankLimit:                p.PlayerRankLimit,
		StaminaRecoverTimesWithJewel:   p.StaminaRecoverTimesWithJewel,
		CircleUsageRestrictionsEndTime: circleRestrictEnd,
		CircleId:                       circleID,
		GameStartAt:                    core.JSTWireTimeFromMs(p.GameStartAt),
		HashUserId:                     p.HashUserID,
		BanLevel:                       protocol.BanLevels(p.BanLevel),
		TutorialStatus:                 protocol.TutorialStatus(p.TutorialStatus),
		MonthlyPayment:                 int32(p.MonthlyPayment),
		SplashLastDisplayedAt:          splashAt,
		IsCapedPlayerRank:              p.IsCapedPlayerRank,
		RequireCapedPlayerRankAnnounce: p.RequireCapedPlayerRankAnnounce,
	}
}

// encodeProtocolUser encodes protocol.User using the exact 20-field C# array layout.
func encodeProtocolUser(enc *msgpack.Encoder, value reflect.Value) error {
	user := value.Interface().(protocol.User)
	if err := enc.EncodeArrayLen(20); err != nil {
		return err
	}
	if err := enc.EncodeInt64(user.Id); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.PlayerRank); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.CurrentRankPoint); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.CurrentStamina); err != nil {
		return err
	}
	if err := enc.EncodeTime(user.MaxStaminaRestoredAt.UTC()); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.PaidJewel); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.FreeJewel); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.Coin); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.PlayerRankLimit); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.StaminaRecoverTimesWithJewel); err != nil {
		return err
	}
	if err := enc.EncodeTime(user.CircleUsageRestrictionsEndTime.UTC()); err != nil {
		return err
	}
	if user.CircleId == "" {
		if err := enc.EncodeNil(); err != nil {
			return err
		}
	} else if err := enc.EncodeString(user.CircleId); err != nil {
		return err
	}
	if err := enc.EncodeTime(user.GameStartAt.UTC()); err != nil {
		return err
	}
	if err := enc.EncodeString(user.HashUserId); err != nil {
		return err
	}
	if err := enc.EncodeInt32(int32(user.BanLevel)); err != nil {
		return err
	}
	if err := enc.EncodeInt32(int32(user.TutorialStatus)); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.MonthlyPayment); err != nil {
		return err
	}
	if err := enc.EncodeTime(user.SplashLastDisplayedAt.UTC()); err != nil {
		return err
	}
	if err := enc.EncodeBool(user.IsCapedPlayerRank); err != nil {
		return err
	}
	return enc.EncodeBool(user.RequireCapedPlayerRankAnnounce)
}

/////////////////// Profile Editing ///////////////////

// EditProfile mirrors ProfileEditService.EditAsync and its profile-mission reconciliation.
func (s *Service) EditProfile(
	ctx context.Context,
	accountID int64,
	payload protocol.EditUserProfilePayload,
) (*protocol.UserProfile, []protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	name := strings.TrimSpace(payload.Name)
	if name == "" || (payload.MainUCharacterId <= 0 && payload.MainCharacterMasterId <= 0) ||
		payload.HomeSkinMasterId < 0 {
		return nil, nil, nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_profile_edit"}
	}
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, nil, nil, err
	}

	nowMs := s.NowMs()
	var mainCharacter struct {
		ID                     int64 `gorm:"column:id"`
		ProtocolObjectID       int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID      int64 `gorm:"column:character_master_id"`
		DisplayAwakeningStatus bool  `gorm:"column:display_awakening_status"`
	}
	var profileRow struct {
		ProtocolObjectID      int64   `gorm:"column:protocol_object_id"`
		DisplayName           string  `gorm:"column:display_name"`
		Comment               string  `gorm:"column:comment"`
		MainUCharacterID      int64   `gorm:"column:main_u_character_id"`
		NameplateMasterID     *int64  `gorm:"column:nameplate_master_id"`
		NameColorMasterID     *int64  `gorm:"column:name_color_master_id"`
		TrophyMasterID        *int64  `gorm:"column:trophy_master_id"`
		TrophyMasterID2       *int64  `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3       *int64  `gorm:"column:trophy_master_id_3"`
		PlayerRateExact       float64 `gorm:"column:player_rate_exact"`
		IsPublicPlayerRate    bool    `gorm:"column:is_public_player_rate"`
		TotalSpCount          int32   `gorm:"column:total_sp_count"`
		IsPublicAlbumMainPage bool    `gorm:"column:is_public_album_main_page"`
		IconFrameMasterID     *int64  `gorm:"column:icon_frame_master_id"`
	}
	var homeSkinMasterID *int64
	var missionUpdates []protocol.IDataObjectUnion
	var effects []protocol.INotificationObjectUnion

	err := dbpkg.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
		var profile model.UserProfile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&profile, "user_id = ?", accountID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return &DomainError{StatusCode: http.StatusNotFound, Reason: "profile_not_found"}
			}
			return err
		}

		if payload.MainCharacterMasterId > 0 {
			if err := tx.Raw(
				`SELECT id, protocol_object_id, character_master_id, display_awakening_status
				 FROM character_instances
				 WHERE user_id = ? AND character_master_id = ?
				 ORDER BY protocol_object_id
				 LIMIT 1`,
				accountID, payload.MainCharacterMasterId,
			).Scan(&mainCharacter).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Raw(
				`SELECT id, protocol_object_id, character_master_id, display_awakening_status
				 FROM character_instances
				 WHERE user_id = ? AND protocol_object_id = ?
				 ORDER BY protocol_object_id
				 LIMIT 1`,
				accountID, payload.MainUCharacterId,
			).Scan(&mainCharacter).Error; err != nil {
				return err
			}
		}
		if mainCharacter.ID == 0 {
			return &DomainError{StatusCode: http.StatusBadRequest, Reason: "character_not_owned"}
		}

		var home struct {
			UserID           int64  `gorm:"column:user_id"`
			HomeSkinMasterID *int64 `gorm:"column:home_skin_master_id"`
		}
		if err := tx.Raw(
			`SELECT user_id, home_skin_master_id
			 FROM user_home_display_preferences
			 WHERE user_id = ?
			 FOR UPDATE`,
			accountID,
		).Scan(&home).Error; err != nil {
			return err
		}
		if home.UserID == 0 {
			return &DomainError{StatusCode: http.StatusInternalServerError, Reason: "home_preference_not_found"}
		}

		homeSkinMasterID = nullablePositive(payload.HomeSkinMasterId)
		if err := tx.Exec(
			`UPDATE user_home_display_preferences
			 SET home_skin_master_id = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ?`,
			homeSkinMasterID, nowMs, accountID,
		).Error; err != nil {
			return err
		}

		if mainCharacter.DisplayAwakeningStatus != payload.DisplayAwakeningStatus {
			mainCharacter.DisplayAwakeningStatus = payload.DisplayAwakeningStatus
			if err := tx.Exec(
				`UPDATE character_instances
				 SET display_awakening_status = ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND id = ?`,
				payload.DisplayAwakeningStatus, nowMs, accountID, mainCharacter.ID,
			).Error; err != nil {
				return err
			}
		}

		if err := tx.Model(&model.UserProfile{}).
			Where("user_id = ?", accountID).
			Updates(map[string]any{
				"display_name":                 name,
				"comment":                      payload.Introduction,
				"main_u_character_id":          mainCharacter.ProtocolObjectID,
				"favorite_character_master_id": mainCharacter.CharacterMasterID,
				"nameplate_master_id":          payload.MNameplateId,
				"name_color_master_id":         payload.NameBaseColorMasterid,
				"trophy_master_id":             payload.MTrophyId1,
				"trophy_master_id_2":           payload.MTrophyId2,
				"trophy_master_id_3":           payload.MTrophyId3,
				"is_public_player_rate":        payload.IsPublicPlayerRate,
				"icon_frame_master_id":         payload.IconFrameMasterId,
				"updated_at":                   nowMs,
				"revision":                     gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}

		if err := tx.Raw(
			`SELECT protocol_object_id, display_name, COALESCE(comment, '') AS comment,
			        main_u_character_id, nameplate_master_id, name_color_master_id,
			        trophy_master_id, trophy_master_id_2, trophy_master_id_3,
			        player_rate_exact, is_public_player_rate, total_sp_count,
			        is_public_album_main_page, icon_frame_master_id
			 FROM user_profiles
			 WHERE user_id = ?`,
			accountID,
		).Scan(&profileRow).Error; err != nil {
			return err
		}

		var err error
		missionUpdates, effects, err = s.reconcileProfileBeginnerMissions(ctx, tx, accountID, nowMs)
		return err
	})
	if err != nil {
		return nil, nil, nil, err
	}

	var classType int32
	_ = s.DB.WithContext(ctx).Raw(
		`SELECT current_class_type FROM league_user_basics WHERE user_id = ?`,
		accountID,
	).Scan(&classType).Error

	var nameColorMasterID, iconFrameMasterID, homeSkinID int64
	if profileRow.NameColorMasterID != nil {
		nameColorMasterID = *profileRow.NameColorMasterID
	}
	if profileRow.IconFrameMasterID != nil {
		iconFrameMasterID = *profileRow.IconFrameMasterID
	}
	if homeSkinMasterID != nil {
		homeSkinID = *homeSkinMasterID
	}
	updated := &protocol.UserProfile{
		Id:                     profileRow.ProtocolObjectID,
		Name:                   profileRow.DisplayName,
		Introduction:           profileRow.Comment,
		MainUCharacterId:       profileRow.MainUCharacterID,
		MNameplateId:           profileRow.NameplateMasterID,
		MNameColorId:           1,
		MTrophyId1:             profileRow.TrophyMasterID,
		MTrophyId2:             profileRow.TrophyMasterID2,
		MTrophyId3:             profileRow.TrophyMasterID3,
		PlayerRate:             profileRow.PlayerRateExact,
		IsPublicPlayerRate:     profileRow.IsPublicPlayerRate,
		LeagueClass:            protocol.LeagueClassTypes(classType),
		TotalSpCount:           profileRow.TotalSpCount,
		IsPublicAlbumMainPage:  profileRow.IsPublicAlbumMainPage,
		MainCharacterMasterId:  mainCharacter.CharacterMasterID,
		DisplayAwakeningStatus: mainCharacter.DisplayAwakeningStatus,
		IsPublicActivityLog:    false,
		NameBaseColorMasterId:  nameColorMasterID,
		IconFrameMasterId:      iconFrameMasterID,
		HomeSkinMasterId:       homeSkinID,
	}
	return updated, missionUpdates, effects, nil
}

/////////////////// Profile Mission Reconciliation ///////////////////

// reconcileProfileBeginnerMissions reconciles profile-backed beginner missions and aggregates.
func (s *Service) reconcileProfileBeginnerMissions(
	ctx context.Context,
	tx *gorm.DB,
	accountID, nowMs int64,
) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	if s.hooks.ReconcileMissionProgress == nil {
		return nil, nil, nil
	}
	md := s.masterDB()
	if md == nil || md.MissionMaster == nil {
		return nil, nil, nil
	}
	now := time.UnixMilli(nowMs).UTC()
	masters := make(map[int64]*protocol.MissionMaster, 42)
	for _, master := range md.MissionMaster.All() {
		if master.MissionCategory != protocol.MissionCategories_Beginner ||
			master.Id < 1 || master.Id > 42 || !missionMasterActive(master, now) {
			continue
		}
		value := master
		masters[master.Id] = &value
	}
	if len(masters) == 0 {
		return nil, nil, nil
	}

	var profile struct {
		PlayerRank      int64    `gorm:"column:player_rank"`
		Nameplate       *int64   `gorm:"column:nameplate_master_id"`
		Trophy1         *int64   `gorm:"column:trophy_master_id"`
		Trophy2         *int64   `gorm:"column:trophy_master_id_2"`
		Trophy3         *int64   `gorm:"column:trophy_master_id_3"`
		Comment         string   `gorm:"column:comment"`
		PlayerRateExact *float64 `gorm:"column:player_rate_exact"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT player_rank, nameplate_master_id, trophy_master_id,
		        trophy_master_id_2, trophy_master_id_3,
		        COALESCE(comment, '') AS comment, player_rate_exact
		 FROM user_profiles
		 WHERE user_id = ?`,
		accountID,
	).Scan(&profile).Error; err != nil {
		return nil, nil, err
	}
	positive := func(value *int64) bool { return value != nil && *value > 0 }
	nameplateOrTrophy := int64(0)
	if positive(profile.Nameplate) || positive(profile.Trophy1) ||
		positive(profile.Trophy2) || positive(profile.Trophy3) {
		nameplateOrTrophy = 1
	}
	commentSet := int64(0)
	if strings.TrimSpace(profile.Comment) != "" {
		commentSet = 1
	}
	playerRate := int64(0)
	if profile.PlayerRateExact != nil && *profile.PlayerRateExact > 0 {
		playerRate = int64(*profile.PlayerRateExact)
	}
	metricValues := map[int64]int64{
		7:  profile.PlayerRank,
		13: profile.PlayerRank,
		19: profile.PlayerRank,
		25: profile.PlayerRank,
		31: profile.PlayerRank,
		37: profile.PlayerRank,
		27: nameplateOrTrophy,
		28: commentSet,
		29: playerRate,
	}

	existingRows, err := loadProfileMissionRows(ctx, tx, accountID)
	if err != nil {
		return nil, nil, err
	}
	rowsByID := make(map[int64]profileMissionRow, len(existingRows))
	for _, row := range existingRows {
		if row.PeriodKey == "permanent" {
			rowsByID[row.MissionMasterID] = row
		}
	}

	completed := make(map[int64]bool, len(masters))
	for id, master := range masters {
		row, hasRow := rowsByID[id]
		if value, isMetric := metricValues[id]; isMetric {
			if !hasRow {
				stages := sortedProfileMissionStages(master)
				if len(stages) > 0 && value >= stages[0].StageGoalValue {
					completed[id] = true
				}
				continue
			}
			stages := sortedProfileMissionStages(master)
			if len(stages) == 0 {
				if row.ClaimedAt != nil {
					completed[id] = true
				}
				continue
			}
			stageIndex := findProfileMissionStageIndex(stages, row.CurrentStageMasterID)
			if stageIndex < 0 {
				stageIndex = 0
			}
			progress := row.Progress
			if value > progress {
				progress = value
			}
			if row.ClaimedAt != nil || progress >= stages[stageIndex].StageGoalValue {
				completed[id] = true
			}
			continue
		}
		if hasRow && profileMissionRowCompleted(row, master) {
			completed[id] = true
		}
	}

	aggregateValues := make(map[int64]int64, 7)
	for _, aggregateID := range []int64{6, 12, 18, 24, 30, 36, 42} {
		master, ok := masters[aggregateID]
		if !ok {
			continue
		}
		count := int64(0)
		for completedID := range completed {
			if aggregateID == 42 {
				if completedID >= 1 && completedID <= 41 {
					count++
				}
			} else if completedID >= aggregateID-5 && completedID < aggregateID {
				count++
			}
		}
		aggregateValues[aggregateID] = count

		row, hasRow := rowsByID[aggregateID]
		stages := sortedProfileMissionStages(master)
		switch {
		case hasRow && len(stages) == 0:
			if row.ClaimedAt != nil || row.Status >= profileMissionStatusCleared {
				completed[aggregateID] = true
			} else {
				delete(completed, aggregateID)
			}
		case hasRow:
			stageIndex := findProfileMissionStageIndex(stages, row.CurrentStageMasterID)
			if stageIndex < 0 {
				stageIndex = 0
			}
			if row.ClaimedAt != nil || count >= stages[stageIndex].StageGoalValue {
				completed[aggregateID] = true
			} else {
				delete(completed, aggregateID)
			}
		case len(stages) > 0 && count >= stages[0].StageGoalValue:
			completed[aggregateID] = true
		default:
			delete(completed, aggregateID)
		}
	}

	progressMap := make(map[int64]int64, len(metricValues)+len(aggregateValues))
	for id, value := range metricValues {
		progressMap[id] = value
	}
	for id, value := range aggregateValues {
		progressMap[id] = value
	}
	if _, _, err := s.reconcileMissionProgress(ctx, tx, accountID, progressMap, nowMs); err != nil {
		return nil, nil, err
	}

	touched := make(map[int64]bool, len(progressMap))
	for id := range progressMap {
		if _, ok := masters[id]; ok {
			touched[id] = true
		}
	}
	finalRows, err := loadTouchedProfileMissionRows(ctx, tx, accountID, touched)
	if err != nil {
		return nil, nil, err
	}
	finalByID := make(map[int64]profileMissionRow, len(finalRows))
	for _, row := range finalRows {
		if row.PeriodKey == "permanent" {
			finalByID[row.MissionMasterID] = row
		}
	}
	pendingCleared := make(map[int64]int64)
	for id := range touched {
		before, hasBefore := rowsByID[id]
		after, hasAfter := finalByID[id]
		if !hasAfter {
			continue
		}
		beforeCleared := hasBefore && profileMissionRowIsCleared(before)
		afterCleared := profileMissionRowIsCleared(after)
		if !beforeCleared && afterCleared && after.ClaimedAt == nil {
			pendingCleared[id] = after.CurrentStageMasterID
		}
	}

	updates := make([]protocol.IDataObjectUnion, 0, len(touched))
	effects := make([]protocol.INotificationObjectUnion, 0)
	for i := range finalRows {
		r := &finalRows[i]
		if !touched[r.MissionMasterID] {
			continue
		}
		master, ok := masters[r.MissionMasterID]
		if !ok || r.PeriodKey != "permanent" || r.ProtocolObjectID <= 0 {
			continue
		}
		stages := sortedProfileMissionStages(master)
		stageIndex := findProfileMissionStageIndex(stages, r.CurrentStageMasterID)
		if stageIndex < 0 {
			continue
		}
		pm := profileMissionToProtocol(r)
		pm.IsCleared = r.ClaimedAt != nil ||
			(stages[stageIndex].StageGoalValue > 0 && r.Progress >= stages[stageIndex].StageGoalValue)
		updates = append(updates, protocol.IDataObjectUnion{Value: pm})
		if stage, ok := pendingCleared[r.MissionMasterID]; ok &&
			pm.IsCleared && !pm.IsRewardReceived && stage == r.CurrentStageMasterID {
			effects = append(effects, protocol.INotificationObjectUnion{Value: &protocol.MissionCleared{
				MissionMasterId:      r.MissionMasterID,
				MissionStageMasterId: r.CurrentStageMasterID,
			}})
		}
	}
	for i := range updates {
		updates[i].Key = 48
	}
	return updates, effects, nil
}
