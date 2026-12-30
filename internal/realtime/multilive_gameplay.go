package realtime

import (
	"fmt"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"google.golang.org/grpc/codes"
	"sort"
)

/////////////////// MultiLive Music And Team Challenge Rules ///////////////////

type multiLiveGoal struct {
	masterID   int64
	musicID    int64
	difficulty protocol.TeamChallengeDifficultyTypes
	goalType   protocol.TeamChallengeGoalTypes
	value      int64
}

func (h *MultiLiveHub) isValidMusic(musicID int64) bool {
	if musicID <= 0 {
		return false
	}
	master := h.masterDatabase()
	if master == nil || master.MusicMaster == nil || master.LiveMaster == nil {
		return true
	}
	music, exists := master.MusicMaster.Find(musicID)
	if !exists || music.Id <= 0 || music.Invisible || music.IsLongVersion {
		return false
	}
	for _, live := range master.LiveMaster.All() {
		if live.Id > 0 && live.MusicMasterId == musicID {
			return true
		}
	}
	return false
}

func (h *MultiLiveHub) allowedMusicIDs(liveSettingMasterID int64) ([]int64, bool) {
	master := h.masterDatabase()
	if master == nil || master.MusicMaster == nil || master.LiveMaster == nil {
		return nil, false
	}
	if master.LiveSettingMaster != nil {
		if _, exists := master.LiveSettingMaster.Find(liveSettingMasterID); !exists {
			return []int64{}, true
		}
	}

	playable := make(map[int64]struct{})
	for _, live := range master.LiveMaster.All() {
		if live.Id > 0 && live.MusicMasterId > 0 {
			playable[live.MusicMasterId] = struct{}{}
		}
	}
	seen := make(map[int64]struct{})
	ids := make([]int64, 0)
	for _, music := range master.MusicMaster.All() {
		if music.Id <= 0 || music.Invisible || music.IsLongVersion {
			continue
		}
		if _, ok := playable[music.Id]; !ok {
			continue
		}
		if _, ok := seen[music.Id]; ok {
			continue
		}
		seen[music.Id] = struct{}{}
		ids = append(ids, music.Id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, true
}

func (h *MultiLiveHub) lotTeamChallengeGoal(
	difficulty protocol.TeamChallengeDifficultyTypes,
) (*multiLiveGoal, error) {
	master := h.masterDatabase()
	if master == nil || master.TeamChallengeMaster == nil {
		return nil, fmt.Errorf("no active TeamChallenge goal is available for difficulty %d", difficulty)
	}

	now := h.nowUTC()
	candidates := make([]protocol.TeamChallengeMaster, 0)
	for _, candidate := range master.TeamChallengeMaster.All() {
		if candidate.Id <= 0 ||
			candidate.MusicMasterId <= 0 ||
			candidate.GoalMinValue < 0 ||
			candidate.GoalMaxValue < candidate.GoalMinValue ||
			candidate.Difficulty != difficulty ||
			!validTeamChallengeGoalType(candidate.GoalType) ||
			now.Before(candidate.StartDate) ||
			!now.Before(candidate.EndDate) {
			continue
		}
		candidates = append(candidates, candidate)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no active TeamChallenge goal is available for difficulty %d", difficulty)
	}

	selected := candidates[randomIndex(len(candidates))]
	goalValue := selected.GoalMinValue
	if selected.GoalMaxValue > selected.GoalMinValue {
		goalValue = randomInt64Inclusive(selected.GoalMinValue, selected.GoalMaxValue)
	}
	return &multiLiveGoal{
		masterID:   selected.Id,
		musicID:    selected.MusicMasterId,
		difficulty: selected.Difficulty,
		goalType:   selected.GoalType,
		value:      goalValue,
	}, nil
}

func validMusicDifficulty(difficulty protocol.MusicDifficulties) bool {
	return difficulty >= protocol.MusicDifficulties_Normal &&
		difficulty <= protocol.MusicDifficulties_Olivier
}

func validTeamChallengeDifficulty(difficulty protocol.TeamChallengeDifficultyTypes) bool {
	return difficulty >= protocol.TeamChallengeDifficultyTypes_Easy &&
		difficulty <= protocol.TeamChallengeDifficultyTypes_Hard
}

func validTeamChallengeGoalType(goalType protocol.TeamChallengeGoalTypes) bool {
	switch goalType {
	case protocol.TeamChallengeGoalTypes_TotalScore,
		protocol.TeamChallengeGoalTypes_TotalCombo,
		protocol.TeamChallengeGoalTypes_TotalStarAct:
		return true
	default:
		return false
	}
}

func validClearLamp(clearLamp protocol.ClearLamps) bool {
	return clearLamp >= protocol.ClearLamps_None &&
		clearLamp <= protocol.ClearLamps_AllPerfectMulti3
}

func validComboType(comboType protocol.ComboTypes) bool {
	return comboType >= protocol.ComboTypes_None &&
		comboType <= protocol.ComboTypes_AllPerfect
}

func validTimingType(timingType protocol.TimingTypes) bool {
	return timingType >= protocol.TimingTypes_MISS &&
		timingType <= protocol.TimingTypes_PERFECT_STAR
}

/////////////////// Gameplay RPC Handlers ///////////////////

func (h *MultiLiveHub) selectGoalDifficultyForTeamChallengeAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	var difficulty protocol.TeamChallengeDifficultyTypes
	if err := ctx.DecodeArgs(&difficulty); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SelectGoalDifficultyForTeamChallengeAsync args: %v", err))
	}
	if !validTeamChallengeDifficulty(difficulty) {
		return nil, failedPrecondition("The TeamChallenge goal difficulty is invalid.")
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSelectTeamChallengeGoal, true, "SelectGoalDifficultyForTeamChallengeAsync")
	if err != nil {
		return nil, err
	}
	if room.hallType != protocol.MultiLiveHallType_TeamChallenge {
		return nil, failedPrecondition("A TeamChallenge MultiLive room is required.")
	}
	if room.activeMatchID != 0 {
		return nil, nil
	}

	goal, err := h.lotTeamChallengeGoal(difficulty)
	if err != nil {
		return nil, failedPrecondition("No active TeamChallenge goal is available for the selected difficulty.")
	}
	matchID, err := h.createMatchRecord(ctx.Context(), room.matchSnapshot(), goal.musicID, goal)
	if err != nil {
		return nil, err
	}
	lottedGoal := &protocol.TeamChallengeGoalLotResult{
		TeamChallengeMasterId: goal.masterID,
		GoalValue:             goal.value,
	}
	if err := h.upsertTeamChallengeResultForMatch(
		ctx.Context(),
		matchID,
		&protocol.TeamChallengeResult{
			ThisTimeGoal: lottedGoal,
			IsCleared:    false,
		},
	); err != nil {
		_ = h.abortMatchRecord(ctx.Context(), matchID, "team_challenge_room_bind_conflict")
		return nil, err
	}
	if !h.tryBindMatchLocked(room, matchID, goal.musicID) {
		_ = h.abortMatchRecord(ctx.Context(), matchID, "team_challenge_room_bind_conflict")
		return nil, failedPrecondition("The TeamChallenge match could not be bound: ConcurrencyConflict.")
	}
	room.goal = goal
	room.goalDifficulty = difficulty
	room.clearMusicDeadline()

	result := &protocol.StartTeamChallengeSessionResult{
		MultiLiveId: matchID,
		LottedGoal:  lottedGoal,
	}
	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil && !room.teamSessionNotified {
		_ = group.Broadcast(
			protocol.IMultiLiveHubReceiver_OnStartSessionForTeamChallenge,
			result,
		)
		room.teamSessionNotified = true
	}
	return nil, nil
}

/////////////////// Gameplay RPC Handlers ///////////////////

func (h *MultiLiveHub) selectMusicDifficultyAndPartyForTeamChallengeAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	var payload protocol.TeamChallengeSelectDifficulyAndParty
	if err := ctx.DecodeArgs(&payload); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SelectMusicDifficultyAndPartyForTeamChallengeAsync args: %v", err))
	}
	if payload.MultiLiveCharacter == nil ||
		payload.MultiLiveCharacter.MCharacterId <= 0 ||
		!validMusicDifficulty(payload.Difficulty) {
		return nil, failedPrecondition("The TeamChallenge party selection is invalid.")
	}

	h.mu.Lock()
	room, _, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSelectTeamChallengeParty, false, "SelectMusicDifficultyAndPartyForTeamChallengeAsync")
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	if room.hallType != protocol.MultiLiveHallType_TeamChallenge || room.activeMatchID == 0 {
		h.mu.Unlock()
		return nil, failedPrecondition("An active TeamChallenge MultiLive match is required.")
	}
	musicMasterID := room.selectedMusicID
	h.mu.Unlock()

	allowed, derr := h.isDifficultyAllowed(ctx.Context(), principal.AccountID, musicMasterID, payload.Difficulty)
	if derr != nil {
		return nil, magicgonion.NewReturnStatusError(codes.Unavailable, "MultiLive difficulty authorization is unavailable.")
	}
	if !allowed {
		return nil, failedPrecondition("Stella difficulty has not been released for this music.")
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSelectTeamChallengeParty, false, "SelectMusicDifficultyAndPartyForTeamChallengeAsync")
	if err != nil {
		return nil, err
	}
	if room.hallType != protocol.MultiLiveHallType_TeamChallenge || room.activeMatchID == 0 {
		return nil, failedPrecondition("An active TeamChallenge MultiLive match is required.")
	}

	member.user.Difficulty = payload.Difficulty
	member.user.LeaderCharacter = cloneMultiLiveCharacter(payload.MultiLiveCharacter)
	member.user.SelectedMusicId = room.selectedMusicID
	member.user.Status = protocol.MultiLiveUserStatus_SelectedDifficulty
	member.hasSelectedMusic = true
	member.hasSelectedDifficulty = true
	h.touchRoomAndMember(room)
	if err := h.upsertTeamChallengeSelection(
		ctx.Context(),
		room.activeMatchID,
		memberID,
		payload,
	); err != nil {
		return nil, err
	}

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(
			protocol.IMultiLiveHubReceiver_OnSelectDifficultyAndPartyForTeamChallenge,
			memberID,
			payload,
		)
	}
	expected := room.memberIDs()
	barrier := room.arriveBarrier(multiLiveBarrierTeamChallengeSelection, memberID, expected)
	if barrier.complete {
		if room.phase != multiLivePhaseBeforeGameCalculate &&
			!room.transition(multiLivePhaseBeforeGameCalculate) {
			return nil, failedPrecondition("The TeamChallenge room could not enter calculation.")
		}
		h.touchRoomAndMember(room)
		if !room.goGameNotified {
			if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
				_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnGoGame)
			}
			room.goGameNotified = true
		}
	}
	return nil, nil
}
