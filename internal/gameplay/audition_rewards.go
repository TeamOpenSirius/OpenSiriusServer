package gameplay

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Audition Settlement and Rewards ///////////////////

type gameplayAuditionState struct {
	AuditionMasterID int64
	Phase            int32
	SkipClearPhase   int32
	BestScore        int64
	Status           int32
	ClearedAt        *int64
}

func gameplayHasCompletedAuditionStages(
	states map[int64]*gameplayAuditionState,
	masters []*protocol.AuditionMaster,
	stageCount, requiredPhase int,
) bool {
	if len(masters) < stageCount {
		return false
	}
	for index := 0; index < stageCount; index++ {
		state := states[masters[index].Id]
		if state == nil {
			return false
		}
		phase := state.Phase
		if state.SkipClearPhase > phase {
			phase = state.SkipClearPhase
		}
		if phase < int32(requiredPhase) {
			return false
		}
	}
	return true
}

func gameplayReleasedAuditions(md *protocol.MasterDatabase, now time.Time) []*protocol.AuditionMaster {
	if md == nil || md.AuditionMaster == nil {
		return []*protocol.AuditionMaster{}
	}
	out := make([]*protocol.AuditionMaster, 0)
	for _, row := range md.AuditionMaster.All() {
		if row.Id <= 0 {
			continue
		}
		start := gameplayMasterJstInstant(row.DisplayStartAt)
		end := gameplayMasterJstInstant(row.DisplayEndAt)
		if start.IsZero() || end.IsZero() || now.Before(start) || !now.Before(end) {
			continue
		}
		copyRow := row
		out = append(out, &copyRow)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Id < out[j].Id })
	return out
}

// SettleAudition settles an audition live result, persisting progress and granting rewards.
func (s *GameplayModesService) SettleAudition(
	ctx context.Context,
	request AuditionPartySettlement,
) (*AuditionSettlementResult, error) {
	if request.AccountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	md := s.masterDB()
	if md == nil || md.AuditionMaster == nil {
		return nil, gameplayError(http.StatusInternalServerError, "audition_master_not_found")
	}
	audition, ok := md.AuditionMaster.Find(request.AuditionMasterID)
	if !ok {
		return nil, gameplayError(http.StatusInternalServerError, "audition_master_not_found")
	}
	if audition.MusicMasterId > 0 && audition.MusicMasterId != request.MusicMasterID {
		return nil, gameplayError(http.StatusInternalServerError, "audition_music_mismatch")
	}
	now := request.CompletedAtMs
	if now <= 0 {
		now = s.nowMs()
	}
	released := gameplayReleasedAuditions(md, gameplayTimeFromMs(now))
	targetStageIndex := -1
	for index, master := range released {
		if master.Id == request.AuditionMasterID {
			targetStageIndex = index
			break
		}
	}
	if targetStageIndex < 0 {
		return nil, gameplayError(http.StatusInternalServerError, "audition_order_not_found")
	}
	phases, err := gameplayAuditionPhases(md, request.AuditionMasterID)
	if err != nil {
		return nil, err
	}

	var result *AuditionSettlementResult
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var stateRows []struct {
			AuditionMasterID int64  `gorm:"column:audition_master_id"`
			Phase            int32  `gorm:"column:phase"`
			SkipClearPhase   int32  `gorm:"column:skip_clear_phase"`
			BestScore        int64  `gorm:"column:best_score"`
			Status           int32  `gorm:"column:status"`
			ClearedAt        *int64 `gorm:"column:cleared_at"`
			UpdatedAt        int64  `gorm:"column:updated_at"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT audition_master_id, phase, skip_clear_phase, best_score, status, cleared_at, updated_at
			FROM audition_clear_states WHERE user_id = ?
		`, request.AccountID).Scan(&stateRows).Error; err != nil {
			return err
		}
		originalStates := make(map[int64]*gameplayAuditionState, len(stateRows))
		states := make(map[int64]*gameplayAuditionState, len(stateRows))
		for _, row := range stateRows {
			value := &gameplayAuditionState{
				AuditionMasterID: row.AuditionMasterID,
				Phase:            row.Phase,
				SkipClearPhase:   row.SkipClearPhase,
				BestScore:        row.BestScore,
				Status:           row.Status,
				ClearedAt:        row.ClearedAt,
			}
			originalStates[row.AuditionMasterID] = &gameplayAuditionState{
				AuditionMasterID: row.AuditionMasterID,
				Phase:            row.Phase,
				SkipClearPhase:   row.SkipClearPhase,
				BestScore:        row.BestScore,
				Status:           row.Status,
				ClearedAt:        row.ClearedAt,
			}
			states[row.AuditionMasterID] = value
		}
		before := states[request.AuditionMasterID]
		twoStarUnlocked := gameplayHasCompletedAuditionStages(states, released, 20, 1)
		threeStarUnlocked := gameplayHasCompletedAuditionStages(states, released, 30, 2)
		maximumAllowedPhase := int32(1)
		if threeStarUnlocked {
			maximumAllowedPhase = 3
		} else if twoStarUnlocked {
			maximumAllowedPhase = 2
		}
		beforePhase := int32(0)
		if before != nil {
			beforePhase = max(int32(0), before.Phase)
		}
		achievedPhase := int32(0)
		maxPhase := int32(0)
		for _, phase := range phases {
			if phase.Phase > maxPhase {
				maxPhase = phase.Phase
			}
			if phase.Phase <= maximumAllowedPhase && request.Score >= phase.ClearScore && phase.Phase > achievedPhase {
				achievedPhase = phase.Phase
			}
		}
		afterPhase := max(beforePhase, achievedPhase)
		newlyCleared := make([]gameplayAuditionPhase, 0)
		for _, phase := range phases {
			if phase.Phase > beforePhase && phase.Phase <= afterPhase {
				newlyCleared = append(newlyCleared, phase)
			}
		}
		completeStatus := int32(0)
		if afterPhase >= maxPhase {
			completeStatus = 1
		}
		if before == nil {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO audition_clear_states
					(user_id, audition_master_id, phase, skip_clear_phase, best_score, status, cleared_at, updated_at)
				VALUES (?, ?, ?, 0, ?, ?, ?, ?)
			`, request.AccountID, request.AuditionMasterID, afterPhase, request.Score, completeStatus,
				gameplayNullableInt64(completeStatus == 1, now), now).Error; err != nil {
				return err
			}
		} else {
			phaseValue := max(before.Phase, afterPhase)
			bestScore := max(before.BestScore, request.Score)
			statusValue := max(before.Status, completeStatus)
			clearedAt := gameplayExistingClearedAt(originalStates[request.AuditionMasterID], now, completeStatus == 1)
			if err := tx.WithContext(ctx).Exec(`
				UPDATE audition_clear_states
				SET phase = ?, best_score = ?, status = ?, cleared_at = ?, updated_at = ?
				WHERE user_id = ? AND audition_master_id = ?
			`, phaseValue, bestScore, statusValue, clearedAt, now,
				request.AccountID, request.AuditionMasterID).Error; err != nil {
				return err
			}
		}
		states[request.AuditionMasterID] = &gameplayAuditionState{
			AuditionMasterID: request.AuditionMasterID,
			Phase:            afterPhase,
			SkipClearPhase:   gameplayStateSkip(before),
			BestScore:        max(gameplayStateBest(before), request.Score),
			Status:           completeStatus,
			ClearedAt:        gameplayExistingClearedAt(originalStates[request.AuditionMasterID], now, completeStatus == 1),
		}

		requiredTargetPhase := afterPhase
		if requiredTargetPhase < 1 {
			requiredTargetPhase = 1
		}
		if requiredTargetPhase > 2 {
			requiredTargetPhase = 2
		}
		isChallengeClear := maxPhase >= 3 && achievedPhase >= requiredTargetPhase
		type skippedStage struct {
			Master        *protocol.AuditionMaster
			StageNumber   int
			RequiredPhase int32
			OriginalState *gameplayAuditionState
		}
		skippedStages := make([]skippedStage, 0)
		if isChallengeClear {
			for index := 0; index < targetStageIndex; index++ {
				master := released[index]
				state := states[master.Id]
				completedPhase := int32(0)
				if state != nil {
					completedPhase = max(state.Phase, state.SkipClearPhase)
				}
				if completedPhase >= requiredTargetPhase {
					continue
				}
				original := originalStates[master.Id]
				skippedStages = append(skippedStages, skippedStage{
					Master:        master,
					StageNumber:   index + 1,
					RequiredPhase: requiredTargetPhase,
					OriginalState: original,
				})
			}
		}
		for _, skipped := range skippedStages {
			if skipped.OriginalState == nil {
				if err := tx.WithContext(ctx).Exec(`
					INSERT INTO audition_clear_states
						(user_id, audition_master_id, phase, skip_clear_phase, best_score, status, updated_at)
					VALUES (?, ?, 0, ?, 0, 0, ?)
				`, request.AccountID, skipped.Master.Id, skipped.RequiredPhase, now).Error; err != nil {
					return err
				}
			} else {
				newSkip := max(skipped.OriginalState.SkipClearPhase, skipped.RequiredPhase)
				if err := tx.WithContext(ctx).Exec(`
					UPDATE audition_clear_states
					SET skip_clear_phase = ?, updated_at = ?
					WHERE user_id = ? AND audition_master_id = ?
				`, newSkip, now, request.AccountID, skipped.Master.Id).Error; err != nil {
					return err
				}
			}
			previous := states[skipped.Master.Id]
			phaseValue := gameplayStatePhase(previous)
			skipValue := max(gameplayStateSkip(previous), skipped.RequiredPhase)
			states[skipped.Master.Id] = &gameplayAuditionState{
				AuditionMasterID: skipped.Master.Id,
				Phase:            phaseValue,
				SkipClearPhase:   skipValue,
				BestScore:        gameplayStateBest(previous),
				Status:           0,
			}
		}

		retroactivePhases := make([]gameplayAuditionPhase, 0)
		retroactiveMasterIDs := make(map[int64]bool)
		if gameplayHasCompletedAuditionStages(states, released, 20, 1) {
			phaseTwoByMaster := make(map[int64]gameplayAuditionPhase)
			if md.AuditionPhaseMaster != nil {
				for _, row := range md.AuditionPhaseMaster.All() {
					if row.AuditionasterId <= 0 || row.Phase != 2 {
						continue
					}
					candidate := gameplayAuditionPhase{
						ID:               row.Id,
						AuditionMasterID: row.AuditionasterId,
						Phase:            2,
						ClearScore:       row.ClearScore,
						RewardPackageID:  row.AuditionRewardPackageMasterId,
					}
					existing, found := phaseTwoByMaster[row.AuditionasterId]
					if !found || candidate.ID < existing.ID {
						phaseTwoByMaster[row.AuditionasterId] = candidate
					}
				}
			}
			stateIDs := make([]int64, 0, len(states))
			for masterID := range states {
				stateIDs = append(stateIDs, masterID)
			}
			sort.Slice(stateIDs, func(i, j int) bool { return stateIDs[i] < stateIDs[j] })
			for _, masterID := range stateIDs {
				state := states[masterID]
				phaseTwo, found := phaseTwoByMaster[masterID]
				if !found || state.Phase >= 2 || state.BestScore <= 0 || state.BestScore < phaseTwo.ClearScore {
					continue
				}
				stageMaxPhase := int32(0)
				for _, phase := range md.AuditionPhaseMaster.All() {
					if phase.AuditionasterId == masterID && int32(phase.Phase) > stageMaxPhase {
						stageMaxPhase = int32(phase.Phase)
					}
				}
				statusValue := int32(0)
				if stageMaxPhase <= 2 {
					statusValue = 1
				}
				clearedAt := any(nil)
				if stageMaxPhase <= 2 {
					clearedAt = now
				}
				if err := tx.WithContext(ctx).Exec(`
					UPDATE audition_clear_states
					SET phase = 2, status = GREATEST(status, ?), cleared_at = COALESCE(cleared_at, ?), updated_at = ?
					WHERE user_id = ? AND audition_master_id = ? AND phase < 2
				`, statusValue, clearedAt, now, request.AccountID, masterID).Error; err != nil {
					return err
				}
				states[masterID] = &gameplayAuditionState{
					AuditionMasterID: masterID,
					Phase:            2,
					SkipClearPhase:   state.SkipClearPhase,
					BestScore:        state.BestScore,
					Status:           max(state.Status, statusValue),
					ClearedAt:        state.ClearedAt,
				}
				retroactivePhases = append(retroactivePhases, phaseTwo)
				retroactiveMasterIDs[masterID] = true
			}
			if retroactiveMasterIDs[request.AuditionMasterID] {
				afterPhase = max(afterPhase, 2)
			}
		}

		var partyID int64
		var partyPublicUserID string
		if achievedPhase > 0 {
			partyID, partyPublicUserID, err = s.recordBestAuditionSnapshot(
				ctx, tx, request.AccountID, request.AuditionMasterID, afterPhase, request.Score,
				request.Difficulty, request.RateGrade, request.PartySnapshotJSON, now,
			)
			if err != nil {
				return err
			}
		}

		rewardPhases := make([]gameplayAuditionPhase, 0, len(newlyCleared)+len(retroactivePhases))
		rewardPhases = append(rewardPhases, newlyCleared...)
		rewardPhases = append(rewardPhases, retroactivePhases...)
		for _, skipped := range skippedStages {
			oldPhase := gameplayStatePhase(skipped.OriginalState)
			oldSkip := gameplayStateSkip(skipped.OriginalState)
			oldCompleted := max(oldPhase, oldSkip)
			if md.AuditionPhaseMaster != nil {
				for _, row := range md.AuditionPhaseMaster.All() {
					if row.AuditionasterId == skipped.Master.Id && int32(row.Phase) > oldCompleted && int32(row.Phase) <= skipped.RequiredPhase {
						rewardPhases = append(rewardPhases, gameplayAuditionPhase{
							ID:               row.Id,
							AuditionMasterID: row.AuditionasterId,
							Phase:            int32(row.Phase),
							ClearScore:       row.ClearScore,
							RewardPackageID:  row.AuditionRewardPackageMasterId,
						})
					}
				}
			}
		}
		uniqueRewardPhases := make(map[[2]int64]gameplayAuditionPhase)
		for _, phase := range rewardPhases {
			uniqueRewardPhases[[2]int64{phase.AuditionMasterID, int64(phase.Phase)}] = phase
		}
		phaseKeys := make([][2]int64, 0, len(uniqueRewardPhases))
		for key := range uniqueRewardPhases {
			phaseKeys = append(phaseKeys, key)
		}
		sort.Slice(phaseKeys, func(i, j int) bool {
			if phaseKeys[i][0] != phaseKeys[j][0] {
				return phaseKeys[i][0] < phaseKeys[j][0]
			}
			return phaseKeys[i][1] < phaseKeys[j][1]
		})
		var claimedKeys []string
		if err := tx.WithContext(ctx).Raw(`
			SELECT grant_key FROM asset_reward_grants
			WHERE user_id = ? AND grant_key LIKE 'audition-phase:%'
		`, request.AccountID).Scan(&claimedKeys).Error; err != nil {
			return err
		}
		claimed := make(map[string]bool, len(claimedKeys))
		for _, key := range claimedKeys {
			claimed[key] = true
		}
		var importedCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM official_user_imports WHERE account_id = ?
		`, request.AccountID).Scan(&importedCount).Error; err != nil {
			return err
		}
		rewardRows := make([]gameplayReward, 0)
		for _, key := range phaseKeys {
			phase := uniqueRewardPhases[key]
			claimKey := fmt.Sprintf("audition-phase:%d:%d", phase.AuditionMasterID, phase.Phase)
			if claimed[claimKey] {
				continue
			}
			original := originalStates[phase.AuditionMasterID]
			if importedCount > 0 && original != nil && original.SkipClearPhase >= phase.Phase {
				continue
			}
			claimed[claimKey] = true
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO asset_reward_grants
					(user_id, grant_key, source_type, source_master_id, granted_at, claimed_at, state, revision)
				VALUES (?, ?, 0, ?, ?, ?, 1, 1)
			`, request.AccountID, claimKey, phase.AuditionMasterID, now, now).Error; err != nil {
				return err
			}
			if phase.RewardPackageID <= 0 || md.AuditionRewardPackageMaster == nil {
				continue
			}
			pkg, ok := md.AuditionRewardPackageMaster.Find(phase.RewardPackageID)
			if !ok {
				return gameplayError(http.StatusInternalServerError, "audition_reward_package_not_found")
			}
			for _, reward := range pkg.Rewards {
				if reward == nil {
					continue
				}
				rewardRows = append(rewardRows, gameplayReward{
					Type:     reward.ThingType,
					MasterID: reward.ThingId,
					Quantity: reward.ThingQuantity,
				})
			}
		}

		maximumPlayerRank := int32(50 + len(released))
		completedTwoStarStages := 0
		for _, state := range states {
			if state.Phase >= 2 || state.SkipClearPhase >= 2 {
				completedTwoStarStages++
			}
		}
		calculatedRankLimit := int32(50 + completedTwoStarStages)
		if calculatedRankLimit > maximumPlayerRank {
			calculatedRankLimit = maximumPlayerRank
		}
		var currentRankLimit int32
		if err := tx.WithContext(ctx).Raw(`
			SELECT player_rank_limit FROM user_profiles WHERE user_id = ?
		`, request.AccountID).Scan(&currentRankLimit).Error; err != nil {
			return err
		}
		rankCapRewardCount := max(int32(0), calculatedRankLimit-currentRankLimit)
		filteredRewards := rewardRows[:0]
		for _, reward := range rewardRows {
			if reward.Type == protocol.ThingTypes_Item && reward.MasterID == 610001 {
				continue
			}
			filteredRewards = append(filteredRewards, reward)
		}
		rewardRows = filteredRewards
		if rankCapRewardCount > 0 {
			rewardRows = append(rewardRows, gameplayReward{
				Type:     protocol.ThingTypes_Item,
				MasterID: 610001,
				Quantity: rankCapRewardCount,
			})
		}
		mergedRewards := gameplayMergeRewards(rewardRows)
		grantUpdates, received, err := s.grantRewards(
			ctx, tx, request.AccountID, mergedRewards, now, maximumPlayerRank,
		)
		if err != nil {
			return err
		}
		updates := make([]protocol.IDataObjectUnion, 0, len(grantUpdates)+len(skippedStages)+3)
		var finalUser *protocol.IDataObjectUnion
		for index := range grantUpdates {
			if _, ok := grantUpdates[index].Value.(*protocol.User); ok {
				value := grantUpdates[index]
				finalUser = &value
				continue
			}
			updates = append(updates, grantUpdates[index])
		}
		for _, skipped := range skippedStages {
			state := states[skipped.Master.Id]
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.AuditionClear{
				Id:                   skipped.Master.Id,
				AuditionMasterId:     skipped.Master.Id,
				ClearPhase:           uint8(gameplayStatePhase(state)),
				AuditionClearPartyId: 0,
				UserId:               "",
				SkipClearPhase:       uint8(gameplayStateSkip(state)),
			}})
		}
		retroactiveIDs := make([]int64, 0, len(retroactiveMasterIDs))
		for masterID := range retroactiveMasterIDs {
			if masterID == request.AuditionMasterID {
				continue
			}
			skipped := false
			for _, stage := range skippedStages {
				if stage.Master.Id == masterID {
					skipped = true
					break
				}
			}
			if !skipped {
				retroactiveIDs = append(retroactiveIDs, masterID)
			}
		}
		sort.Slice(retroactiveIDs, func(i, j int) bool { return retroactiveIDs[i] < retroactiveIDs[j] })
		for _, masterID := range retroactiveIDs {
			state := states[masterID]
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.AuditionClear{
				Id:                   masterID,
				AuditionMasterId:     masterID,
				ClearPhase:           2,
				AuditionClearPartyId: 0,
				UserId:               "",
				SkipClearPhase:       uint8(gameplayStateSkip(state)),
			}})
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.AuditionClear{
			Id:                   request.AuditionMasterID,
			AuditionMasterId:     request.AuditionMasterID,
			ClearPhase:           uint8(afterPhase),
			AuditionClearPartyId: partyID,
			UserId:               partyPublicUserID,
			SkipClearPhase:       uint8(gameplayStateSkip(before)),
		}})
		if finalUser != nil {
			updates = append(updates, *finalUser)
		}
		clearedStageCount := int32(0)
		if len(newlyCleared) > 0 && max(gameplayStatePhase(before), gameplayStateSkip(before)) == 0 {
			clearedStageCount++
		}
		clearedStageCount += int32(len(skippedStages))
		result = &AuditionSettlementResult{
			BeforePhase:       uint8(beforePhase),
			AfterPhase:        uint8(afterPhase),
			Rewards:           received,
			ClearedStageCount: clearedStageCount,
			Updates:           updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func gameplayExistingClearedAt(state *gameplayAuditionState, now int64, complete bool) *int64 {
	if state != nil && state.ClearedAt != nil {
		value := *state.ClearedAt
		return &value
	}
	if complete {
		return &now
	}
	return nil
}

func gameplayStatePhase(state *gameplayAuditionState) int32 {
	if state == nil {
		return 0
	}
	return state.Phase
}

func gameplayStateSkip(state *gameplayAuditionState) int32 {
	if state == nil {
		return 0
	}
	return state.SkipClearPhase
}

func gameplayStateBest(state *gameplayAuditionState) int64 {
	if state == nil {
		return 0
	}
	return state.BestScore
}
