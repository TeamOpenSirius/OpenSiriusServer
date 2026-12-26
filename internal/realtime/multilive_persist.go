package realtime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
)

func (h *MultiLiveHub) databaseAvailable() bool {
	return h.svc != nil && h.svc.DB != nil
}

func (h *MultiLiveHub) createMatchRecord(
	ctx context.Context,
	snapshot multiLiveMatchSnapshot,
	selectedMusicID int64,
	goal *multiLiveGoal,
) (int64, error) {
	if !h.databaseAvailable() {
		return h.nextMatchID.Add(1), nil
	}
	if len(snapshot.members) == 0 {
		return 0, fmt.Errorf("MultiLive match has no members")
	}

	now := h.nowMillis()
	multiLiveType := int32(protocol.MultiLiveTypes_Default)
	var goalDifficulty *int32
	if goal != nil {
		multiLiveType = int32(protocol.MultiLiveTypes_TeamChallenge)
		value := int32(goal.difficulty)
		goalDifficulty = &value
	}
	match := multiLiveMatchRecord{
		MatchKey:                    fmt.Sprintf("%s:%d", snapshot.hallID, snapshot.roundNumber),
		HallID:                      snapshot.hallID,
		RoundNumber:                 snapshot.roundNumber,
		MultiLiveType:               multiLiveType,
		HallType:                    int32(snapshot.hallType),
		LiveSettingMasterID:         snapshot.liveSettingMasterID,
		IsPrivate:                   snapshot.isPrivate,
		HostAccountID:               snapshot.hostAccountID,
		SelectedMusicID:             selectedMusicID,
		TeamChallengeGoalDifficulty: goalDifficulty,
		MemberCount:                 int32(len(snapshot.members)),
		ExpectedResultCount:         int32(len(snapshot.members)),
		Status:                      0,
		SettlementStatus:            0,
		CreatedAt:                   now,
		UpdatedAt:                   now,
	}
	members := make([]multiLiveMatchMemberRecord, 0, len(snapshot.members))
	for _, member := range snapshot.members {
		leader := member.user.LeaderCharacter
		record := multiLiveMatchMemberRecord{
			AccountID:            member.accountID,
			HashUserID:           member.user.HashUserId,
			UserName:             member.user.UserName,
			UserNamePlateColorID: member.user.UserNamePlateColorId,
			SelectedMusicID:      member.user.SelectedMusicId,
			IsRandomMusic:        member.user.IsRandomMusic,
			Difficulty:           int32(member.user.Difficulty),
			IsAFK:                member.user.IsAFK,
			CreatedAt:            now,
			UpdatedAt:            now,
		}
		if goal != nil {
			record.SelectedMusicID = selectedMusicID
		}
		if leader != nil {
			record.LeaderMCharacterID = leader.MCharacterId
			record.LeaderTalentStage = leader.TalentStage
			record.LeaderMNameColorID = cloneInt64Pointer(leader.MNameColorId)
			record.LeaderMNamePlateID = cloneInt64Pointer(leader.MNamePlateId)
			record.LeaderMTrophyID1 = cloneInt64Pointer(leader.MTrophyId1)
			record.LeaderMTrophyID2 = cloneInt64Pointer(leader.MTrophyId2)
			record.LeaderMTrophyID3 = cloneInt64Pointer(leader.MTrophyId3)
			record.LeaderDisplayAwakening = leader.DisplayAwakeningStatus
			record.LeaderMNameplateDetailID = cloneInt64Pointer(leader.MNameplateDetailId)
			record.LeaderTotalStatus = leader.TotalStatus
			record.LeaderMNameBaseColorID = leader.MNameBaseColorid
		}
		members = append(members, record)
	}

	err := h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&match).Error; err != nil {
			return err
		}
		for i := range members {
			members[i].MatchID = match.ID
			members[i].MemberID = snapshot.members[i].memberID
		}
		return tx.Create(&members).Error
	})
	if err != nil {
		return 0, err
	}
	return match.ID, nil
}

func (h *MultiLiveHub) updateMatchMemberDifficulty(
	ctx context.Context,
	matchID int64,
	memberID int32,
	difficulty protocol.MusicDifficulties,
	isAFK bool,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	result := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchMemberRecord{}).
		Where("match_id = ? AND member_id = ?", matchID, memberID).
		Updates(map[string]any{
			"difficulty": int32(difficulty),
			"is_afk":     isAFK,
			"updated_at": h.nowMillis(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("MultiLive match member %d no longer exists", memberID)
	}
	return nil
}

func (h *MultiLiveHub) startMatchRecord(ctx context.Context, matchID int64) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	deadlineMs := now + 15*60*1000
	result := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ? AND status = ?", matchID, 0).
		Updates(map[string]any{
			"status":             1,
			"started_at":         now,
			"result_deadline_at": deadlineMs,
			"updated_at":         now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var status int32
	if err := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ?", matchID).
		Select("status").
		Scan(&status).Error; err != nil {
		return err
	}
	if status == 1 {
		return nil
	}
	return fmt.Errorf("MultiLive match %d could not be started", matchID)
}

func (h *MultiLiveHub) beginResultCollection(ctx context.Context, matchID int64) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	result := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ? AND status IN ?", matchID, []int32{0, 1}).
		Updates(map[string]any{"status": 2, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	return nil
}

func (h *MultiLiveHub) submitMatchMemberResult(
	ctx context.Context,
	matchID int64,
	memberID int32,
	score int64,
	clearLamp protocol.ClearLamps,
	maxCombo int,
	timingCounts map[protocol.TimingTypes]int,
	submissionKey string,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var match multiLiveMatchRecord
		if err := tx.Where("id = ?", matchID).First(&match).Error; err != nil {
			return err
		}
		if match.Status == 3 || match.Status == 4 {
			return fmt.Errorf("MultiLive match %d is closed", matchID)
		}

		var member multiLiveMatchMemberRecord
		if err := tx.Where("match_id = ? AND member_id = ?", matchID, memberID).First(&member).Error; err != nil {
			return err
		}
		alreadySubmitted := false
		if member.ResultSubmittedAt != nil {
			if member.ResultSubmissionKey != nil && *member.ResultSubmissionKey == submissionKey {
				alreadySubmitted = true
			} else {
				return fmt.Errorf("MultiLive member result conflicts with an existing submission")
			}
		}

		if !alreadySubmitted {
			var keyCount int64
			if err := tx.Model(&multiLiveMatchMemberRecord{}).
				Where("result_submission_key = ? AND NOT (match_id = ? AND member_id = ?)", submissionKey, matchID, memberID).
				Count(&keyCount).Error; err != nil {
				return err
			}
			if keyCount > 0 {
				return fmt.Errorf("MultiLive result submission key is already owned")
			}

			updates := map[string]any{
				"score":                 score,
				"clear_lamp":            int32(clearLamp),
				"max_combo":             maxCombo,
				"is_exit_game":          true,
				"result_submission_key": submissionKey,
				"result_submitted_at":   now,
				"updated_at":            now,
			}
			if err := tx.Model(&multiLiveMatchMemberRecord{}).
				Where("match_id = ? AND member_id = ?", matchID, memberID).
				Updates(updates).Error; err != nil {
				return err
			}

			for timingType, count := range timingCounts {
				var existing multiLiveMatchTimingCountRecord
				err := tx.Where(
					"match_id = ? AND member_id = ? AND timing_type = ?",
					matchID,
					memberID,
					int32(timingType),
				).First(&existing).Error
				switch {
				case errors.Is(err, gorm.ErrRecordNotFound):
					record := multiLiveMatchTimingCountRecord{
						MatchID:     matchID,
						MemberID:    memberID,
						TimingType:  int32(timingType),
						TimingCount: int32(count),
					}
					if err := tx.Create(&record).Error; err != nil {
						return err
					}
				case err != nil:
					return err
				default:
					if err := tx.Model(&existing).Update("timing_count", count).Error; err != nil {
						return err
					}
				}
			}
		}

		if alreadySubmitted {
			return nil
		}
		receivedExpr := gorm.Expr("LEAST(received_result_count + 1, expected_result_count)")
		return tx.Model(&multiLiveMatchRecord{}).
			Where("id = ?", matchID).
			Updates(map[string]any{
				"received_result_count": receivedExpr,
				"status":                2,
				"updated_at":            now,
			}).Error
	})
}

func (h *MultiLiveHub) markMatchMemberDisconnected(
	ctx context.Context,
	matchID int64,
	memberID int32,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var member multiLiveMatchMemberRecord
		if err := tx.Where("match_id = ? AND member_id = ?", matchID, memberID).First(&member).Error; err != nil {
			return err
		}
		if member.DisconnectedAt != nil {
			return nil
		}
		if err := tx.Model(&multiLiveMatchMemberRecord{}).
			Where("match_id = ? AND member_id = ? AND disconnected_at IS NULL", matchID, memberID).
			Updates(map[string]any{"disconnected_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if member.ResultSubmittedAt != nil {
			return nil
		}
		var match multiLiveMatchRecord
		if err := tx.Where("id = ?", matchID).First(&match).Error; err != nil {
			return err
		}
		if match.Status > 2 {
			return nil
		}
		expected := match.ExpectedResultCount - 1
		if expected < 1 {
			expected = 1
		}
		if expected < match.ReceivedResultCount {
			expected = match.ReceivedResultCount
		}
		return tx.Model(&multiLiveMatchRecord{}).
			Where("id = ?", matchID).
			Updates(map[string]any{"expected_result_count": expected, "updated_at": now}).Error
	})
}

func (h *MultiLiveHub) markFinalResultEntered(
	ctx context.Context,
	matchID int64,
	memberID int32,
) (bool, error) {
	if !h.databaseAvailable() || matchID <= 0 {
		return true, nil
	}
	now := h.nowMillis()
	updated := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchMemberRecord{}).
		Where("match_id = ? AND member_id = ?", matchID, memberID).
		Updates(map[string]any{
			"final_result_entered_at": gorm.Expr("COALESCE(final_result_entered_at, ?)", now),
			"updated_at":              now,
		})
	if updated.Error != nil {
		return false, updated.Error
	}
	return updated.RowsAffected == 1, nil
}

func (h *MultiLiveHub) setMVPMembers(
	ctx context.Context,
	matchID int64,
	memberIDs []int32,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&multiLiveMatchMemberRecord{}).
			Where("match_id = ?", matchID).
			Updates(map[string]any{"is_mvp": false, "updated_at": now}).Error; err != nil {
			return err
		}
		if len(memberIDs) == 0 {
			return nil
		}
		return tx.Model(&multiLiveMatchMemberRecord{}).
			Where("match_id = ? AND member_id IN ?", matchID, memberIDs).
			Updates(map[string]any{"is_mvp": true, "updated_at": now}).Error
	})
}

func (h *MultiLiveHub) completeMatchRecord(ctx context.Context, matchID int64) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ? AND status = ? AND received_result_count >= expected_result_count", matchID, 2).
		Updates(map[string]any{"status": 3, "completed_at": now, "updated_at": now}).Error
}

func (h *MultiLiveHub) abortMatchRecord(
	ctx context.Context,
	matchID int64,
	reason string,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ? AND status NOT IN ?", matchID, []int32{3, 4}).
		Updates(map[string]any{
			"status":           4,
			"aborted_at":       now,
			"settlement_error": reason,
			"updated_at":       now,
		}).Error
}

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
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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

type multiLiveMatchRecord struct {
	ID                          int64   `gorm:"column:id;primaryKey;autoIncrement"`
	MatchKey                    string  `gorm:"column:match_key;not null"`
	HallID                      string  `gorm:"column:hall_id;not null"`
	RoundNumber                 int32   `gorm:"column:round_number;not null"`
	MultiLiveType               int32   `gorm:"column:multi_live_type;not null"`
	HallType                    int32   `gorm:"column:hall_type;not null"`
	LiveSettingMasterID         int64   `gorm:"column:live_setting_master_id;not null"`
	IsPrivate                   bool    `gorm:"column:is_private;not null"`
	HostAccountID               *int64  `gorm:"column:host_account_id"`
	SelectedMusicID             int64   `gorm:"column:selected_music_id;not null"`
	TeamChallengeGoalDifficulty *int32  `gorm:"column:team_challenge_goal_difficulty"`
	MemberCount                 int32   `gorm:"column:member_count;not null"`
	ExpectedResultCount         int32   `gorm:"column:expected_result_count;not null"`
	ReceivedResultCount         int32   `gorm:"column:received_result_count;not null"`
	Status                      int32   `gorm:"column:status;not null"`
	SettlementStatus            int32   `gorm:"column:settlement_status;not null"`
	SettlementAttempts          int32   `gorm:"column:settlement_attempts;not null"`
	SettlementError             *string `gorm:"column:settlement_error"`
	CreatedAt                   int64   `gorm:"column:created_at;not null"`
	StartedAt                   *int64  `gorm:"column:started_at"`
	ResultDeadlineAt            *int64  `gorm:"column:result_deadline_at"`
	CompletedAt                 *int64  `gorm:"column:completed_at"`
	AbortedAt                   *int64  `gorm:"column:aborted_at"`
	UpdatedAt                   int64   `gorm:"column:updated_at;not null"`
}

func (multiLiveMatchRecord) TableName() string { return "realtime_multi_live_matches" }

type multiLiveMatchMemberRecord struct {
	MatchID                  int64   `gorm:"column:match_id;primaryKey"`
	MemberID                 int32   `gorm:"column:member_id;primaryKey"`
	AccountID                *int64  `gorm:"column:account_id"`
	HashUserID               string  `gorm:"column:hash_user_id;not null"`
	UserName                 string  `gorm:"column:user_name;not null"`
	UserNamePlateColorID     int64   `gorm:"column:user_name_plate_color_id;not null"`
	LeaderMCharacterID       int64   `gorm:"column:leader_m_character_id;not null"`
	LeaderTalentStage        int32   `gorm:"column:leader_talent_stage;not null"`
	LeaderMNameColorID       *int64  `gorm:"column:leader_m_name_color_id"`
	LeaderMNamePlateID       *int64  `gorm:"column:leader_m_name_plate_id"`
	LeaderMTrophyID1         *int64  `gorm:"column:leader_m_trophy_id_1"`
	LeaderMTrophyID2         *int64  `gorm:"column:leader_m_trophy_id_2"`
	LeaderMTrophyID3         *int64  `gorm:"column:leader_m_trophy_id_3"`
	LeaderDisplayAwakening   bool    `gorm:"column:leader_display_awakening;not null"`
	LeaderMNameplateDetailID *int64  `gorm:"column:leader_m_nameplate_detail_id"`
	LeaderTotalStatus        int32   `gorm:"column:leader_total_status;not null"`
	LeaderMNameBaseColorID   int64   `gorm:"column:leader_m_name_base_color_id;not null"`
	SelectedMusicID          int64   `gorm:"column:selected_music_id;not null"`
	IsRandomMusic            bool    `gorm:"column:is_random_music;not null"`
	Difficulty               int32   `gorm:"column:difficulty;not null"`
	IsAFK                    bool    `gorm:"column:is_afk;not null"`
	Score                    *int64  `gorm:"column:score"`
	ClearLamp                *int32  `gorm:"column:clear_lamp"`
	MaxCombo                 *int32  `gorm:"column:max_combo"`
	IsExitGame               bool    `gorm:"column:is_exit_game;not null"`
	IsMVP                    bool    `gorm:"column:is_mvp;not null"`
	ResultSubmissionKey      *string `gorm:"column:result_submission_key"`
	ResultSubmittedAt        *int64  `gorm:"column:result_submitted_at"`
	FinalResultEnteredAt     *int64  `gorm:"column:final_result_entered_at"`
	DisconnectedAt           *int64  `gorm:"column:disconnected_at"`
	CreatedAt                int64   `gorm:"column:created_at;not null"`
	UpdatedAt                int64   `gorm:"column:updated_at;not null"`
}

func (multiLiveMatchMemberRecord) TableName() string { return "realtime_multi_live_match_members" }

type multiLiveMatchTimingCountRecord struct {
	MatchID     int64 `gorm:"column:match_id;primaryKey"`
	MemberID    int32 `gorm:"column:member_id;primaryKey"`
	TimingType  int32 `gorm:"column:timing_type;primaryKey"`
	TimingCount int32 `gorm:"column:timing_count;not null"`
}

func (multiLiveMatchTimingCountRecord) TableName() string {
	return "realtime_multi_live_match_timing_counts"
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

func (h *MultiLiveHub) applyMemberDisconnectedResultCountLocked(room *multiLiveRoom, memberID int32) {
	if room.expectedResultCount <= 0 {
		room.expectedResultCount = int32(len(room.members)) + 1
	}
	if member, ok := room.members[memberID]; ok && member.resultSubmitted {
		return
	}
	expected := room.expectedResultCount - 1
	var received int32
	for _, m := range room.members {
		if m.resultSubmitted {
			received++
		}
	}
	if expected < 1 {
		expected = 1
	}
	if expected < received {
		expected = received
	}
	room.expectedResultCount = expected
}

func (h *MultiLiveHub) completeGameResultsLocked(
	ctx context.Context,
	room *multiLiveRoom,
) error {
	if room.resultsNotified {
		return nil
	}
	expected := room.memberIDs()
	if !room.barrierComplete(multiLiveBarrierExitGame, expected) {
		return nil
	}

	expectedResultCount := len(expected)
	if room.expectedResultCount > 0 {
		expectedResultCount = int(room.expectedResultCount)
	}
	if room.activeMatchID > 0 {
		if dbExpected, ok := h.expectedResultCountFromDB(ctx, room.activeMatchID); ok {
			expectedResultCount = dbExpected
		}
	}
	submitted := make([]*multiLiveMember, 0, len(expected))
	for _, memberID := range expected {
		member := room.members[memberID]
		if member.resultSubmitted {
			submitted = append(submitted, member)
		}
	}
	// Members disconnected during the match arrive at the ExitGame barrier without
	// submitting results; only require all remaining expected results to be submitted.
	if len(submitted) == 0 || len(submitted) < expectedResultCount {
		return nil
	}

	bestScore := submitted[0].user.Score
	for _, member := range submitted[1:] {
		if member.user.Score > bestScore {
			bestScore = member.user.Score
		}
	}
	mvpMemberIDs := make([]int32, 0)
	for _, member := range submitted {
		if member.user.Score == bestScore {
			mvpMemberIDs = append(mvpMemberIDs, member.user.MemberId)
		}
	}
	sort.Slice(mvpMemberIDs, func(i, j int) bool { return mvpMemberIDs[i] < mvpMemberIDs[j] })

	if err := h.setMVPMembers(ctx, room.activeMatchID, mvpMemberIDs); err != nil {
		return err
	}
	if room.phase == multiLivePhaseCollectingResults && !room.transition(multiLivePhaseFinalResult) {
		return failedPrecondition("The MultiLive result phase could not be completed.")
	}
	h.touchRoomAndMember(room)

	fetchUsers := h.fetchUsersResultLocked(room, 0)
	group := h.hub.Groups().Get(roomGroupName(room.hallID))
	isTeamChallenge := room.hallType == protocol.MultiLiveHallType_TeamChallenge
	if isTeamChallenge {
		goal := room.goal
		if goal == nil {
			goal = h.resolveTeamChallengeGoalFromDB(ctx, room.activeMatchID)
		}
		if goal == nil {
			return failedPrecondition("The TeamChallenge goal no longer exists.")
		}
		var actual int64
		switch goal.goalType {
		case protocol.TeamChallengeGoalTypes_TotalScore:
			for _, member := range submitted {
				actual += member.user.Score
			}
		case protocol.TeamChallengeGoalTypes_TotalCombo:
			for _, member := range submitted {
				actual += int64(member.maxCombo)
			}
		case protocol.TeamChallengeGoalTypes_TotalStarAct:
			for _, member := range submitted {
				actual += int64(member.timingCounts[protocol.TimingTypes_PERFECT_STAR])
			}
		}
		result := &protocol.TeamChallengeResult{
			ThisTimeGoal: &protocol.TeamChallengeGoalLotResult{
				TeamChallengeMasterId: goal.masterID,
				GoalValue:             goal.value,
			},
			IsCleared:       actual >= goal.value,
			ActualGoalValue: actual,
		}
		if err := h.upsertTeamChallengeResultForMatch(ctx, room.activeMatchID, result); err != nil {
			return err
		}
		if group != nil {
			_ = group.Broadcast(
				protocol.IMultiLiveHubReceiver_OnExitAllGamesForTeamChallenge,
				mvpMemberIDs,
				fetchUsers,
				result,
			)
		}
	} else if group != nil {
		_ = group.Broadcast(
			protocol.IMultiLiveHubReceiver_OnExitAllGames,
			mvpMemberIDs,
			fetchUsers,
		)
	}
	room.resultsNotified = true
	return nil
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
