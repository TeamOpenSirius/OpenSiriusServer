package realtime

import (
	"context"
	"errors"
	"fmt"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"sort"
	"strings"
)

/////////////////// MultiLive Team Challenge Persistence ///////////////////

func (h *MultiLiveHub) upsertTeamChallengeSelection(
	ctx context.Context,
	matchID int64,
	memberID int32,
	payload protocol.TeamChallengeSelectDifficulyAndParty,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	character := payload.MultiLiveCharacter
	if character == nil {
		return fmt.Errorf("TeamChallenge party selection is missing its character")
	}
	now := h.nowMillis()
	record := multiLiveTeamChallengeSelectionRecord{
		MatchID:                matchID,
		MemberID:               memberID,
		Difficulty:             int32(payload.Difficulty),
		MCharacterID:           character.MCharacterId,
		TalentStage:            character.TalentStage,
		MNameColorID:           cloneInt64Pointer(character.MNameColorId),
		MNamePlateID:           cloneInt64Pointer(character.MNamePlateId),
		MTrophyID1:             cloneInt64Pointer(character.MTrophyId1),
		MTrophyID2:             cloneInt64Pointer(character.MTrophyId2),
		MTrophyID3:             cloneInt64Pointer(character.MTrophyId3),
		DisplayAwakeningStatus: character.DisplayAwakeningStatus,
		MNameplateDetailID:     cloneInt64Pointer(character.MNameplateDetailId),
		TotalStatus:            character.TotalStatus,
		MNameBaseColorID:       character.MNameBaseColorid,
		SelectedAt:             now,
	}
	return db.WithTx(ctx, h.svc.DB, func(tx *gorm.DB) error {
		var existing multiLiveTeamChallengeSelectionRecord
		err := tx.Where("match_id = ? AND member_id = ?", matchID, memberID).First(&existing).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			return tx.Create(&record).Error
		case err != nil:
			return err
		default:
			record.PartyID = cloneInt64Pointer(existing.PartyID)
			return tx.Where("match_id = ? AND member_id = ?", matchID, memberID).Save(&record).Error
		}
	})
}

func (h *MultiLiveHub) upsertTeamChallengeResultForMatch(
	ctx context.Context,
	matchID int64,
	result *protocol.TeamChallengeResult,
) error {
	if !h.databaseAvailable() || matchID <= 0 || result == nil || result.ThisTimeGoal == nil {
		return nil
	}
	record := multiLiveTeamChallengeResultRecord{
		MatchID:               matchID,
		TeamChallengeMasterID: result.ThisTimeGoal.TeamChallengeMasterId,
		GoalValue:             result.ThisTimeGoal.GoalValue,
		ActualGoalValue:       result.ActualGoalValue,
		IsCleared:             result.IsCleared,
		CreatedAt:             h.nowMillis(),
	}
	return db.WithTx(ctx, h.svc.DB, func(tx *gorm.DB) error {
		var existing multiLiveTeamChallengeResultRecord
		err := tx.Where("match_id = ?", matchID).First(&existing).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			return tx.Create(&record).Error
		case err != nil:
			return err
		default:
			return tx.Model(&multiLiveTeamChallengeResultRecord{}).
				Where("match_id = ?", matchID).
				Updates(map[string]any{
					"team_challenge_master_id": record.TeamChallengeMasterID,
					"goal_value":               record.GoalValue,
					"actual_goal_value":        record.ActualGoalValue,
					"is_cleared":               record.IsCleared,
					"created_at":               record.CreatedAt,
				}).Error
		}
	})
}

func resultSubmissionKey(
	matchID int64,
	memberID int32,
	score int64,
	clearLamp protocol.ClearLamps,
	maxCombo int,
	timingCounts map[protocol.TimingTypes]int,
) string {
	keys := make([]protocol.TimingTypes, 0, len(timingCounts))
	for timingType := range timingCounts {
		keys = append(keys, timingType)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var builder strings.Builder
	fmt.Fprintf(&builder, "%d:%d:%d:%d:%d:", matchID, memberID, score, clearLamp, maxCombo)
	for index, timingType := range keys {
		if index > 0 {
			builder.WriteByte(',')
		}
		fmt.Fprintf(&builder, "%d=%d", timingType, timingCounts[timingType])
	}
	return builder.String()
}

func (h *MultiLiveHub) isDifficultyAllowed(
	ctx context.Context,
	accountID int64,
	musicMasterID int64,
	difficulty protocol.MusicDifficulties,
) (bool, error) {
	if difficulty != protocol.MusicDifficulties_Stella {
		return true, nil
	}
	if musicMasterID <= 0 || accountID <= 0 {
		return false, nil
	}
	if !h.databaseAvailable() {
		return true, nil
	}

	var releasedCount int64
	if err := h.svc.DB.WithContext(ctx).
		Table("music_states").
		Where("user_id = ? AND olivier_release_status >= ?", accountID, int32(protocol.OlivierReleaseStatuses_Released)).
		Distinct("music_master_id").
		Count(&releasedCount).Error; err != nil {
		return false, err
	}
	if releasedCount >= 20 {
		return true, nil
	}

	var count int64
	if err := h.svc.DB.WithContext(ctx).
		Table("music_states").
		Where(
			"user_id = ? AND music_master_id = ? AND (stella_released = ? OR olivier_release_status >= ?)",
			accountID,
			musicMasterID,
			true,
			int32(protocol.OlivierReleaseStatuses_Released),
		).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

type multiLiveTeamChallengeSelectionRecord struct {
	MatchID                int64  `gorm:"column:match_id;primaryKey"`
	MemberID               int32  `gorm:"column:member_id;primaryKey"`
	Difficulty             int32  `gorm:"column:difficulty;not null"`
	MCharacterID           int64  `gorm:"column:m_character_id;not null"`
	TalentStage            int32  `gorm:"column:talent_stage;not null"`
	MNameColorID           *int64 `gorm:"column:m_name_color_id"`
	MNamePlateID           *int64 `gorm:"column:m_name_plate_id"`
	MTrophyID1             *int64 `gorm:"column:m_trophy_id_1"`
	MTrophyID2             *int64 `gorm:"column:m_trophy_id_2"`
	MTrophyID3             *int64 `gorm:"column:m_trophy_id_3"`
	DisplayAwakeningStatus bool   `gorm:"column:display_awakening_status;not null"`
	MNameplateDetailID     *int64 `gorm:"column:m_nameplate_detail_id"`
	TotalStatus            int32  `gorm:"column:total_status;not null"`
	MNameBaseColorID       int64  `gorm:"column:m_name_base_color_id;not null"`
	PartyID                *int64 `gorm:"column:party_id"`
	SelectedAt             int64  `gorm:"column:selected_at;not null"`
}

func (multiLiveTeamChallengeSelectionRecord) TableName() string {
	return "realtime_multi_live_team_challenge_member_selections"
}

type multiLiveTeamChallengeResultRecord struct {
	MatchID               int64 `gorm:"column:match_id;primaryKey"`
	TeamChallengeMasterID int64 `gorm:"column:team_challenge_master_id;not null"`
	GoalValue             int64 `gorm:"column:goal_value;not null"`
	ActualGoalValue       int64 `gorm:"column:actual_goal_value;not null"`
	IsCleared             bool  `gorm:"column:is_cleared;not null"`
	CreatedAt             int64 `gorm:"column:created_at;not null"`
}

func (multiLiveTeamChallengeResultRecord) TableName() string {
	return "realtime_multi_live_team_challenge_results"
}

func (h *MultiLiveHub) expectedResultCountFromDB(ctx context.Context, matchID int64) (int, bool) {
	if !h.databaseAvailable() {
		return 0, false
	}
	var expected int32
	if err := h.svc.DB.WithContext(ctx).
		Table("realtime_multi_live_matches").
		Select("expected_result_count").
		Where("id = ?", matchID).
		Row().Scan(&expected); err != nil || expected <= 0 {
		return 0, false
	}
	return int(expected), true
}

func (h *MultiLiveHub) resolveTeamChallengeGoalFromDB(ctx context.Context, matchID int64) *multiLiveGoal {
	if !h.databaseAvailable() {
		return nil
	}
	var row struct {
		MasterID  int64 `gorm:"column:team_challenge_master_id"`
		GoalValue int64 `gorm:"column:goal_value"`
	}
	if err := h.svc.DB.WithContext(ctx).
		Table("realtime_multi_live_team_challenge_results").
		Select("team_challenge_master_id, goal_value").
		Where("match_id = ?", matchID).
		Row().Scan(&row.MasterID, &row.GoalValue); err != nil || row.MasterID <= 0 {
		return nil
	}
	goal := &multiLiveGoal{
		masterID: row.MasterID,
		value:    row.GoalValue,
	}
	if master := h.masterDatabase(); master != nil && master.TeamChallengeMaster != nil {
		if entity, ok := master.TeamChallengeMaster.Find(row.MasterID); ok {
			goal.musicID = entity.MusicMasterId
			goal.goalType = entity.GoalType
		}
	}
	if goal.goalType == 0 {
		goal.goalType = protocol.TeamChallengeGoalTypes_TotalScore
	}
	return goal
}
