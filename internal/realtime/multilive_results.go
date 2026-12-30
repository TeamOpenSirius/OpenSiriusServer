package realtime

import (
	"context"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"sort"
)

/////////////////// MultiLive Result Aggregation ///////////////////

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
