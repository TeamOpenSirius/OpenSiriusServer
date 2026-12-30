package friend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Invitation Code Check ///////////////////

// CheckFriendInvitation resolves an invitation code to its owner's public profile.
func (c *Service) CheckFriendInvitation(
	ctx context.Context,
	userID int64,
	invitationCode string,
) (*protocol.FriendInvitationUserInfoResult, error) {
	empty := func(status protocol.InvitationCodeResultStatuses) *protocol.FriendInvitationUserInfoResult {
		return &protocol.FriendInvitationUserInfoResult{ResultStatus: status}
	}
	if strings.TrimSpace(invitationCode) == "" {
		return empty(protocol.InvitationCodeResultStatuses_InvalidInvitationCode), nil
	}
	var rows []struct {
		InviterID     int64  `gorm:"column:inviter_id"`
		AccountID     *int64 `gorm:"column:account_id"`
		AccountStatus *int32 `gorm:"column:account_status"`
		PublicUserID  *int64 `gorm:"column:public_user_id"`
		ProfileID     *int64 `gorm:"column:profile_id"`
		HashUserID    string `gorm:"column:hash_user_id"`
		DisplayName   string `gorm:"column:display_name"`
		PlayerRank    int32  `gorm:"column:player_rank"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT s.user_id AS inviter_id, a.id AS account_id, a.status AS account_status,
		       a.public_user_id, p.user_id AS profile_id, COALESCE(p.hash_user_id, '') AS hash_user_id,
		       COALESCE(p.display_name, '') AS display_name, COALESCE(p.player_rank, 0) AS player_rank
		FROM friend_invitation_states s
		LEFT JOIN auth_accounts a ON a.id = s.user_id
		LEFT JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.invitation_code = ?
		LIMIT 2
	`, invitationCode).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return empty(protocol.InvitationCodeResultStatuses_InvalidInvitationCode), nil
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("friend invitation code matched multiple owners")
	}
	row := rows[0]
	if row.InviterID == userID {
		return empty(protocol.InvitationCodeResultStatuses_OwnInvitationCode), nil
	}
	if row.AccountID == nil || row.AccountStatus == nil || *row.AccountStatus != 0 ||
		row.ProfileID == nil || row.PublicUserID == nil || *row.PublicUserID <= 0 ||
		row.HashUserID == "" {
		return empty(protocol.InvitationCodeResultStatuses_InviteUserNotFound), nil
	}
	return &protocol.FriendInvitationUserInfoResult{
		HashedUserId: row.HashUserID,
		Name:         row.DisplayName,
		PlayerRank:   int64(row.PlayerRank),
		ResultStatus: protocol.InvitationCodeResultStatuses_Success,
	}, nil
}

/////////////////// Invitation State and Missions ///////////////////

// buildInvitationObject builds invitation object.
func (c *Service) buildInvitationObject(
	state friendInvitationStateRecord,
) *protocol.FriendInvitation {
	return &protocol.FriendInvitation{
		Id:             state.ProtocolObjectID,
		InvitationCode: state.InvitationCode,
		HasInputOtherInvitationCode: state.HasInputOtherInvitationCode ||
			(state.InvitedByUserID != nil && *state.InvitedByUserID > 0),
	}
}

// ensureFriendInvitationState provisions the per-account friend invitation row
// that C# creates during account initialization. Accounts registered without a
// prior /api/data/user snapshot may not have the row yet.
func (c *Service) ensureFriendInvitationState(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*friendInvitationStateRecord, error) {
	var state friendInvitationStateRecord
	err := db.WithContext(ctx).Where("user_id = ?", userID).Take(&state).Error
	if err == nil {
		return &state, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var accountUUID string
	if err := db.WithContext(ctx).Raw(
		`SELECT account_uuid::text FROM auth_accounts WHERE id = ? AND status = 0`,
		userID,
	).Scan(&accountUUID).Error; err != nil {
		return nil, err
	}
	accountUUID = strings.ReplaceAll(strings.TrimSpace(accountUUID), "-", "")
	if accountUUID == "" {
		return nil, &DomainStateError{Reason: "invitation_state_missing", StatusCode: 500}
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	for attempt := 0; attempt < 8; attempt++ {
		seed := accountUUID
		if attempt > 0 {
			seed = fmt.Sprintf("%s-%d", accountUUID, attempt)
		}
		code := newUserInvitationCode(seed, 10)
		err := db.WithContext(ctx).Exec(
			`INSERT INTO friend_invitation_states (user_id, invitation_code, state_json, updated_at, revision)
			 VALUES (?, ?, '{}'::jsonb, ?, 1)
			 ON CONFLICT (user_id) DO NOTHING`,
			userID, code, nowMs,
		).Error
		if err != nil {
			continue
		}
		if err := db.WithContext(ctx).Where("user_id = ?", userID).Take(&state).Error; err != nil {
			return nil, err
		}
		return &state, nil
	}
	return nil, &DomainStateError{Reason: "invitation_state_missing", StatusCode: 500}
}

// buildFriendInvitationMissionObjects builds friend invitation mission objects.
func (c *Service) buildFriendInvitationMissionObjects(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	state friendInvitationStateRecord,
	now time.Time,
) ([]*protocol.FriendInvitationMission, error) {
	progress, err := c.readFriendInvitationProgress(ctx, db, userID, state)
	if err != nil {
		return nil, err
	}
	receivedIDs, err := c.readInvitationReceivedStageIDs(ctx, db, userID, state.StateJSON)
	if err != nil {
		return nil, err
	}
	md := c.masterDatabase()
	if md == nil || md.FriendInvitationMissionMaster == nil {
		return []*protocol.FriendInvitationMission{}, nil
	}
	masters := append([]protocol.FriendInvitationMissionMaster(nil), md.FriendInvitationMissionMaster.All()...)
	sort.Slice(masters, func(i, j int) bool { return masters[i].Id < masters[j].Id })
	result := make([]*protocol.FriendInvitationMission, 0)
	for _, master := range masters {
		startAt := core.MasterJSTInstant(master.StartDate)
		endAt := core.MasterJSTInstant(master.EndDate)
		if master.Id <= 0 || master.StartDate.IsZero() || master.EndDate.IsZero() ||
			now.Before(startAt) || !now.Before(endAt) {
			continue
		}
		currentCount := resolveFriendInvitationCurrentCount(master.Id, progress)
		stages := append([]*protocol.FriendInvitationMissionStageMaster(nil), master.Stages...)
		sort.Slice(stages, func(i, j int) bool {
			if stages[i].MissionStageOrder != stages[j].MissionStageOrder {
				return stages[i].MissionStageOrder < stages[j].MissionStageOrder
			}
			return stages[i].Id < stages[j].Id
		})
		for _, stage := range stages {
			if stage == nil || stage.Id <= 0 {
				continue
			}
			_, received := receivedIDs[stage.Id]
			result = append(result, &protocol.FriendInvitationMission{
				Id:                                   stage.Id,
				FriendInvitationMissionMasterId:      master.Id,
				FriendInvitationMissionStageMasterId: stage.Id,
				CurrentCount:                         currentCount,
				IsCleared:                            currentCount >= stage.GoalCount && !received,
				IsRewardReceived:                     received,
			})
		}
	}
	return result, nil
}

// friendInvitationProgress represents the friend invitation progress data structure.
type friendInvitationProgress struct {
	invitedCount           int32
	qualifiedInvitedCount  int32
	hasInputInvitationCode bool
	importedCounts         map[int64]int32
}

// readFriendInvitationProgress reads friend invitation progress.
func (c *Service) readFriendInvitationProgress(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	state friendInvitationStateRecord,
) (friendInvitationProgress, error) {
	var ranks []int32
	if err := db.WithContext(ctx).Raw(`
		SELECT p.player_rank
		FROM friend_invitation_states s
		JOIN auth_accounts a ON a.id = s.user_id AND a.status = 0
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.invited_by_user_id = ?
	`, userID).Scan(&ranks).Error; err != nil {
		return friendInvitationProgress{}, err
	}
	qualified := int32(0)
	for _, rank := range ranks {
		if rank >= qualifiedInvitedPlayerRank {
			qualified++
		}
	}
	imported := make(map[int64]int32)
	var importedRows []struct {
		MissionMasterID int64 `gorm:"column:mission_master_id"`
		CurrentCount    int32 `gorm:"column:current_count"`
	}
	if err := db.WithContext(ctx).Raw(`
		SELECT mission_master_id, MAX(GREATEST(current_count, 0))::integer AS current_count
		FROM friend_invitation_mission_states
		WHERE user_id = ? AND mission_master_id > 0
		GROUP BY mission_master_id
	`, userID).Scan(&importedRows).Error; err != nil {
		return friendInvitationProgress{}, err
	}
	for _, row := range importedRows {
		imported[row.MissionMasterID] = row.CurrentCount
	}
	hasInput := state.HasInputOtherInvitationCode ||
		(state.InvitedByUserID != nil && *state.InvitedByUserID > 0)
	return friendInvitationProgress{
		invitedCount:           int32(len(ranks)),
		qualifiedInvitedCount:  qualified,
		hasInputInvitationCode: hasInput,
		importedCounts:         imported,
	}, nil
}

// resolveFriendInvitationCurrentCount resolves friend invitation current count.
func resolveFriendInvitationCurrentCount(
	missionMasterID int64,
	progress friendInvitationProgress,
) int32 {
	imported := progress.importedCounts[missionMasterID]
	if missionMasterID == friendInvitationInputMission {
		local := int32(0)
		if progress.hasInputInvitationCode {
			local = 1
		}
		if local > imported {
			return local
		}
		return imported
	}
	local := progress.invitedCount
	if _, qualified := qualifiedInvitedMissionIDs[missionMasterID]; qualified {
		local = progress.qualifiedInvitedCount
	}
	if imported >= math.MaxInt32-local {
		return math.MaxInt32
	}
	return imported + local
}

// parseInvitationStateJSON parses invitation state json.
func parseInvitationStateJSON(raw string) map[string]json.RawMessage {
	result := make(map[string]json.RawMessage)
	if strings.TrimSpace(raw) == "" {
		return result
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded == nil {
		return result
	}
	return decoded
}

// invitationReceivedStageIDsFromJSON invitationReceivedStageIDsFromJSON implements the invitation received stage i ds from json helper.
func invitationReceivedStageIDsFromJSON(state map[string]json.RawMessage) map[int64]struct{} {
	result := make(map[int64]struct{})
	raw, exists := state["receivedStageIds"]
	if !exists {
		return result
	}
	var ids []int64
	if err := json.Unmarshal(raw, &ids); err != nil {
		return result
	}
	for _, id := range ids {
		if id > 0 {
			result[id] = struct{}{}
		}
	}
	return result
}

// readInvitationReceivedStageIDs reads invitation received stage i ds.
func (c *Service) readInvitationReceivedStageIDs(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	rawState string,
) (map[int64]struct{}, error) {
	result := invitationReceivedStageIDsFromJSON(parseInvitationStateJSON(rawState))
	var imported []int64
	if err := db.WithContext(ctx).Raw(`
		SELECT mission_stage_master_id
		FROM friend_invitation_mission_states
		WHERE user_id = ? AND is_reward_received AND mission_stage_master_id > 0
	`, userID).Scan(&imported).Error; err != nil {
		return nil, err
	}
	for _, id := range imported {
		result[id] = struct{}{}
	}
	return result, nil
}

/////////////////// Invitation Mutations ///////////////////

// InputFriendInvitation records another user's invitation code.
func (c *Service) InputFriendInvitation(
	ctx context.Context,
	userID int64,
	invitationCode string,
) (*FriendInvitationMutationResult, error) {
	code := strings.TrimSpace(invitationCode)
	if code == "" {
		return nil, &DomainStateError{Reason: "invalid_invitation_code", StatusCode: 400}
	}
	if _, err := c.ensureFriendInvitationState(ctx, c.DB, userID); err != nil {
		return nil, err
	}
	nowTime := c.Clock.NowUTC()
	nowMs := nowTime.UnixMilli()
	var result *FriendInvitationMutationResult
	err := dbpkg.WithSerializableTx(ctx, c.DB, func(tx *gorm.DB) error {
		var inviterIDs []int64
		err := tx.WithContext(ctx).Raw(`
			SELECT s.user_id
			FROM friend_invitation_states s
			JOIN auth_accounts a ON a.id = s.user_id AND a.status = 0
			JOIN user_profiles p ON p.user_id = s.user_id
			WHERE s.invitation_code = ?
		`, code).Scan(&inviterIDs).Error
		if err != nil {
			return err
		}
		if len(inviterIDs) > 1 {
			return fmt.Errorf("friend invitation code matched multiple owners")
		}
		if len(inviterIDs) == 0 || inviterIDs[0] <= 0 {
			return &DomainStateError{Reason: "invalid_invitation_code", StatusCode: 400}
		}
		inviterID := inviterIDs[0]
		if inviterID == userID {
			return &DomainStateError{Reason: "own_invitation_code", StatusCode: 400}
		}
		var state friendInvitationStateRecord
		err = tx.WithContext(ctx).Where("user_id = ?", userID).Take(&state).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return &DomainStateError{Reason: "invitation_state_missing", StatusCode: 500}
		}
		if err != nil {
			return err
		}
		if state.InvitedByUserID != nil && *state.InvitedByUserID > 0 {
			if *state.InvitedByUserID != inviterID {
				return &DomainStateError{Reason: "already_input_invitation_code", StatusCode: 409}
			}
			if !state.HasInputOtherInvitationCode {
				if err := tx.WithContext(ctx).Model(&friendInvitationStateRecord{}).
					Where("user_id = ?", userID).
					Updates(map[string]any{
						"has_input_other_invitation_code": true,
						"updated_at":                      nowMs,
						"revision":                        gorm.Expr("revision + 1"),
					}).Error; err != nil {
					return err
				}
				state.HasInputOtherInvitationCode = true
				state.UpdatedAt = nowMs
				state.Revision++
			}
		} else {
			if err := tx.WithContext(ctx).Model(&friendInvitationStateRecord{}).
				Where("user_id = ?", userID).
				Updates(map[string]any{
					"invited_by_user_id":              inviterID,
					"has_input_other_invitation_code": true,
					"accepted_at":                     nowMs,
					"updated_at":                      nowMs,
					"revision":                        gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			state.InvitedByUserID = socialPtrInt64(inviterID)
			state.HasInputOtherInvitationCode = true
			state.AcceptedAt = socialPtrInt64(nowMs)
			state.UpdatedAt = nowMs
			state.Revision++
		}
		missions, err := c.buildFriendInvitationMissionObjects(ctx, tx, userID, state, nowTime)
		if err != nil {
			return err
		}
		updates := make([]protocol.IDataObjectUnion, 0, len(missions)+1)
		updates = append(updates, protocol.IDataObjectUnion{Key: 179, Value: c.buildInvitationObject(state)})
		for _, mission := range missions {
			updates = append(updates, protocol.IDataObjectUnion{Key: 180, Value: mission})
		}
		result = &FriendInvitationMutationResult{
			Result:         &protocol.BooleanResult{IsSuccess: true},
			UpdatedObjects: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// UpdateFriendInvitations returns the current invitation and mission objects.
func (c *Service) UpdateFriendInvitations(
	ctx context.Context,
	userID int64,
) (*FriendInvitationMutationResult, error) {
	state, err := c.ensureFriendInvitationState(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	missions, err := c.buildFriendInvitationMissionObjects(
		ctx, c.DB, userID, *state, c.Clock.NowUTC(),
	)
	if err != nil {
		return nil, err
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(missions)+1)
	updates = append(updates, protocol.IDataObjectUnion{Key: 179, Value: c.buildInvitationObject(*state)})
	for _, mission := range missions {
		updates = append(updates, protocol.IDataObjectUnion{Key: 180, Value: mission})
	}
	return &FriendInvitationMutationResult{
		Result:         &protocol.BooleanResult{IsSuccess: true},
		UpdatedObjects: updates,
	}, nil
}
