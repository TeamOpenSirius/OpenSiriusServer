package realtime

import (
	"context"
	"fmt"
	"sort"

	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"google.golang.org/grpc/codes"
)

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

func (h *MultiLiveHub) beginMusicSelectionLocked(room *multiLiveRoom) {
	if room.hallType != protocol.MultiLiveHallType_TeamChallenge {
		room.musicDeadlineSeq++
		room.musicDeadlineAt = h.nowUTC().Add(multiLiveMusicSelectionTimeout)
	}
	group := h.hub.Groups().Get(roomGroupName(room.hallID))
	if group != nil {
		var currentCount *int32
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnCountDownDecideMember, currentCount)
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnReadyGroup, room.isPrivate)
	}
}

func (h *MultiLiveHub) tryStartAutomaticLocked(room *multiLiveRoom) bool {
	if room.phase != multiLivePhaseRecruiting && room.phase != multiLivePhaseMemberDeciding {
		return false
	}
	minimum := automaticPublicMembers
	if room.isPrivate {
		minimum = maxRoomMembers
	}
	if len(room.members) < minimum {
		return false
	}
	expected := room.memberIDs()
	room.synchronizeBarrier(multiLiveBarrierDecideMember, expected)
	if !room.allReady() {
		return false
	}
	if !room.barrierComplete(multiLiveBarrierDecideMember, expected) {
		return false
	}
	if !room.transition(multiLivePhaseMusicSelecting) {
		return false
	}
	h.touchRoomAndMember(room)
	h.beginMusicSelectionLocked(room)
	return true
}

func (h *MultiLiveHub) selectMusicAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	var (
		musicID  int64
		isRandom bool
		isAFK    bool
	)
	if err := ctx.DecodeArgs(&musicID, &isRandom, &isAFK); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SelectMusicAsync args: %v", err))
	}
	if !isRandom && !h.isValidMusic(musicID) {
		return nil, failedPrecondition("SelectMusicAsync was rejected: InvalidSelection.")
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSelectMusic, false, "SelectMusicAsync")
	if err != nil {
		return nil, failedPrecondition(fmt.Sprintf("SelectMusicAsync was rejected: %v", err))
	}

	member.user.SelectedMusicId = musicID
	member.user.IsRandomMusic = isRandom
	member.user.IsAFK = isAFK
	member.user.Status = protocol.MultiLiveUserStatus_SelectedMusic
	member.hasSelectedMusic = true
	h.touchRoomAndMember(room)

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectMusic, memberID, musicID, isRandom)
	}
	if room.allMusicSelected() {
		if err := h.rollMusicLocked(ctx.Context(), room, false); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) rollMusicLocked(ctx context.Context, room *multiLiveRoom, forceTimeout bool) error {
	if room.phase != multiLivePhaseMusicSelecting {
		room.clearMusicDeadline()
		return nil
	}
	allSelected := room.allMusicSelected()
	if !allSelected && !forceTimeout {
		return nil
	}

	// Random votes do not contribute a separately rolled song. The full pool is
	// only used when no concrete valid song vote exists.
	candidates := make([]int64, 0)
	for _, memberID := range room.memberIDs() {
		member := room.members[memberID]
		if member.hasSelectedMusic &&
			!member.user.IsRandomMusic &&
			h.isValidMusic(member.user.SelectedMusicId) {
			candidates = append(candidates, member.user.SelectedMusicId)
		}
	}
	if len(candidates) == 0 {
		pool, _ := h.allowedMusicIDs(room.liveSettingMasterID)
		if len(pool) > 0 {
			candidates = append(candidates, pool[randomIndex(len(pool))])
		}
	}

	if len(candidates) == 0 {
		room.clearMusicDeadline()
		if group := h.hub.Groups().Get(roomGroupName(room.hallID)); group != nil {
			_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnLotMusicFaultStatus)
		}
		if room.transition(multiLivePhaseRecruiting) {
			for _, member := range room.members {
				member.user.Status = protocol.MultiLiveUserStatus_Joined
				member.user.SelectedMusicId = 0
				member.user.IsRandomMusic = false
				member.user.Difficulty = protocol.MusicDifficulties_None
				member.user.IsAFK = false
				member.user.IsReadyDecideMember = false
				member.hasSelectedMusic = false
				member.hasSelectedDifficulty = false
			}
			room.selectedMusicID = 0
			room.goal = nil
			room.goalDifficulty = 0
			room.resetBarriers()
			room.synchronizeBarrier(multiLiveBarrierDecideMember, room.memberIDs())
			h.touchRoomAndMember(room)
		}
		return nil
	}

	selectedMusicID := candidates[randomIndex(len(candidates))]
	matchID, err := h.createMatchRecord(ctx, room.matchSnapshot(), selectedMusicID, nil)
	if err != nil {
		return err
	}
	if !h.tryBindMatchLocked(room, matchID, selectedMusicID) {
		_ = h.abortMatchRecord(ctx, matchID, "room_bind_conflict")
		return nil
	}
	room.clearMusicDeadline()

	if room.phase == multiLivePhaseMusicDecided && room.allDifficultySelected() {
		if room.transition(multiLivePhaseWaitingForGameReady) {
			h.touchRoomAndMember(room)
		}
	}

	if group := h.hub.Groups().Get(roomGroupName(room.hallID)); group != nil {
		_ = group.Broadcast(
			protocol.IMultiLiveHubReceiver_OnLotMusic,
			selectedMusicID,
			matchID,
		)
	}
	return nil
}

func (h *MultiLiveHub) tryBindMatchLocked(room *multiLiveRoom, matchID int64, selectedMusicID int64) bool {
	if room.phase != multiLivePhaseMusicSelecting || room.activeMatchID != 0 {
		return false
	}
	room.activeMatchID = matchID
	room.selectedMusicID = selectedMusicID
	room.expectedResultCount = int32(len(room.members))
	room.phase = multiLivePhaseMusicDecided
	h.touchRoomAndMember(room)
	return true
}

func (h *MultiLiveHub) selectStampAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	var stampID int64
	if err := ctx.DecodeArgs(&stampID); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SelectStampAsync args: %v", err))
	}

	h.mu.Lock()
	_, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSelectStamp, false, "SelectStampAsync")
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	if stampID <= 0 {
		h.mu.Unlock()
		return nil, failedPrecondition("The MultiLive stamp is invalid.")
	}
	now := h.nowUTC()
	if !member.lastStampAt.IsZero() && now.Sub(member.lastStampAt) < multiLiveStampMinInterval {
		h.mu.Unlock()
		return nil, nil
	}
	member.lastStampAt = now
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectStamp, memberID, stampID)
	}
	return nil, nil
}

func (h *MultiLiveHub) selectDifficultyAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	var (
		difficulty protocol.MusicDifficulties
		isAFK      bool
	)
	if err := ctx.DecodeArgs(&difficulty, &isAFK); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SelectDifficultyAsync args: %v", err))
	}
	if !validMusicDifficulty(difficulty) {
		return nil, failedPrecondition("The selected MultiLive difficulty is invalid.")
	}

	h.mu.Lock()
	room, _, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSelectDifficulty, false, "SelectDifficultyAsync")
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	musicMasterID := room.selectedMusicID
	h.mu.Unlock()

	allowed, derr := h.isDifficultyAllowed(ctx.Context(), principal.AccountID, musicMasterID, difficulty)
	if derr != nil {
		return nil, magicgonion.NewReturnStatusError(codes.Unavailable, "MultiLive difficulty authorization is unavailable.")
	}
	if !allowed {
		return nil, failedPrecondition("Stella difficulty has not been released for this music.")
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSelectDifficulty, false, "SelectDifficultyAsync")
	if err != nil {
		return nil, err
	}

	member.user.Difficulty = difficulty
	member.user.IsAFK = isAFK
	member.user.Status = protocol.MultiLiveUserStatus_SelectedDifficulty
	member.hasSelectedDifficulty = true
	h.touchRoomAndMember(room)
	if room.activeMatchID <= 0 {
		return nil, failedPrecondition("The MultiLive match member no longer exists.")
	}
	if err := h.updateMatchMemberDifficulty(
		ctx.Context(),
		room.activeMatchID,
		memberID,
		difficulty,
		isAFK,
	); err != nil {
		return nil, failedPrecondition("The MultiLive match member no longer exists.")
	}

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectDifficulty, memberID, difficulty)
	}
	if room.allDifficultySelected() && room.phase == multiLivePhaseMusicDecided {
		if room.transition(multiLivePhaseBeforeGameCalculate) {
			h.touchRoomAndMember(room)
			if !room.goGameNotified {
				if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
					_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnGoGame)
				}
				room.goGameNotified = true
			}
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) readyGameAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationReadyGame, false, "ReadyGameAsync")
	if err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 || room.selectedMusicID <= 0 {
		return nil, failedPrecondition("The MultiLive match has not been created.")
	}
	if !member.hasSelectedDifficulty {
		return nil, failedPrecondition("The MultiLive difficulty must be selected before ReadyGame.")
	}
	expected := room.memberIDs()
	if !room.barrierComplete(multiLiveBarrierBeforeGameCalculate, expected) {
		return nil, failedPrecondition("BeforeGameCalculate has not completed for all MultiLive members.")
	}

	member.user.Status = protocol.MultiLiveUserStatus_ReadyGame
	h.touchRoomAndMember(room)
	barrier := room.arriveBarrier(multiLiveBarrierReadyGame, memberID, expected)
	if barrier.complete {
		if err := h.startMatchRecord(ctx.Context(), room.activeMatchID); err != nil {
			return nil, failedPrecondition("The MultiLive match could not be started.")
		}
		if room.phase != multiLivePhasePlaying {
			if !room.transition(multiLivePhasePlaying) {
				return nil, failedPrecondition("The MultiLive room could not enter Playing.")
			}
			h.touchRoomAndMember(room)
			for _, item := range room.members {
				item.user.Status = protocol.MultiLiveUserStatus_PlayingGame
			}
			if !room.playNotified {
				if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
					_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnPlayGame)
				}
				room.playNotified = true
			}
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) beforeGameCalculateAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationBeforeGameCalculate, false, "BeforeGameCalculateAsync")
	if err != nil {
		return nil, err
	}

	member.user.Status = protocol.MultiLiveUserStatus_BeforeGameCalculate
	h.touchRoomAndMember(room)
	expected := room.memberIDs()
	barrier := room.arriveBarrier(multiLiveBarrierBeforeGameCalculate, memberID, expected)
	if barrier.complete && !room.beforeGameNotified {
		if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
			_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnBeforeGameCalculate)
		}
		room.beforeGameNotified = true
	}
	return nil, nil
}

func (h *MultiLiveHub) startGameAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.authorizeLocked(hallID, memberID, multiLiveOperationStartGame, false, "StartGameAsync")
	if err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 {
		return nil, failedPrecondition("The MultiLive match has not been created.")
	}
	expected := room.memberIDs()
	if !room.barrierComplete(multiLiveBarrierBeforeGameCalculate, expected) {
		return nil, failedPrecondition("BeforeGameCalculate has not completed for all MultiLive members.")
	}

	barrier := room.arriveBarrier(multiLiveBarrierStartGame, memberID, expected)
	if barrier.complete {
		if err := h.startMatchRecord(ctx.Context(), room.activeMatchID); err == nil {
			if room.phase != multiLivePhasePlaying && room.transition(multiLivePhasePlaying) {
				h.touchRoomAndMember(room)
				for _, member := range room.members {
					member.user.Status = protocol.MultiLiveUserStatus_PlayingGame
				}
				if !room.playNotified {
					if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
						_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnPlayGame)
					}
					room.playNotified = true
				}
			}
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) syncInGameStatusAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, false)
	if err != nil {
		return nil, err
	}

	var (
		comboCount int32
		comboType  protocol.ComboTypes
		life       int32
	)
	if err := ctx.DecodeArgs(&comboCount, &comboType, &life); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SyncInGameStatusAsync args: %v", err))
	}
	if comboCount < 0 || life < 0 || !validComboType(comboType) {
		return nil, failedPrecondition("The MultiLive in-game status is invalid.")
	}

	h.mu.Lock()
	_, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSyncInGameStatus, false, "SyncInGameStatusAsync")
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	now := h.nowUTC()
	if !member.lastSyncAt.IsZero() && now.Sub(member.lastSyncAt) < multiLiveSyncStatusMinInterval {
		h.mu.Unlock()
		return nil, nil
	}
	member.lastSyncAt = now
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.BroadcastExceptSelf(
			ctx.Conn,
			protocol.IMultiLiveHubReceiver_OnSyncInGameStatus,
			memberID,
			comboCount,
			comboType,
			life,
		)
	}
	return nil, nil
}

func (h *MultiLiveHub) exitGameAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	var (
		score        int64
		clearLamp    protocol.ClearLamps
		timingCounts map[protocol.TimingTypes]int
		maxCombo     int
	)
	if err := ctx.DecodeArgs(&score, &clearLamp, &timingCounts, &maxCombo); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid ExitGameAsync args: %v", err))
	}
	if score < 0 || maxCombo < 0 || !validClearLamp(clearLamp) {
		return nil, failedPrecondition("The MultiLive game result is invalid.")
	}
	if timingCounts == nil {
		return nil, failedPrecondition("The MultiLive timing counts are invalid.")
	}
	normalizedTimingCounts := make(map[protocol.TimingTypes]int, len(timingCounts))
	for timingType, count := range timingCounts {
		if !validTimingType(timingType) || count < 0 {
			return nil, failedPrecondition("The MultiLive timing counts are invalid.")
		}
		normalizedTimingCounts[timingType] = count
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationExitGame, false, "ExitGameAsync")
	if err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 {
		return nil, failedPrecondition("The MultiLive match has not been created.")
	}

	if err := h.beginResultCollection(ctx.Context(), room.activeMatchID); err != nil {
		return nil, err
	}
	submissionKey := resultSubmissionKey(
		room.activeMatchID,
		memberID,
		score,
		clearLamp,
		maxCombo,
		normalizedTimingCounts,
	)
	if err := h.submitMatchMemberResult(
		ctx.Context(),
		room.activeMatchID,
		memberID,
		score,
		clearLamp,
		maxCombo,
		normalizedTimingCounts,
		submissionKey,
	); err != nil {
		return nil, failedPrecondition(fmt.Sprintf("The MultiLive result was rejected: %v.", err))
	}

	member.user.Score = score
	member.user.ClearLamp = clearLamp
	member.user.IsExitGame = true
	member.user.Status = protocol.MultiLiveUserStatus_ExitGame
	member.resultSubmitted = true
	member.maxCombo = maxCombo
	member.timingCounts = normalizedTimingCounts
	h.touchRoomAndMember(room)

	if room.phase == multiLivePhasePlaying && room.transition(multiLivePhaseCollectingResults) {
		h.touchRoomAndMember(room)
	}
	expected := room.memberIDs()
	barrier := room.arriveBarrier(multiLiveBarrierExitGame, memberID, expected)
	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(
			protocol.IMultiLiveHubReceiver_OnExitGameAnyOne,
			len(barrier.expected),
			len(barrier.arrived),
		)
		_ = group.Broadcast(
			protocol.IMultiLiveHubReceiver_OnSyncGameResult,
			memberID,
			normalizedTimingCounts,
			maxCombo,
		)
	}
	if barrier.complete {
		if err := h.completeGameResultsLocked(ctx.Context(), room); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) entryFinalResultAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.authorizeLocked(hallID, memberID, multiLiveOperationEnterFinalResult, false, "EntryFinalResultAsync")
	if err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 {
		return nil, failedPrecondition("The MultiLive match has not been created.")
	}
	expected := room.memberIDs()
	if room.phase == multiLivePhaseCollectingResults &&
		room.barrierComplete(multiLiveBarrierExitGame, expected) {
		if err := h.completeGameResultsLocked(ctx.Context(), room); err != nil {
			return nil, err
		}
	}
	if !room.barrierComplete(multiLiveBarrierExitGame, expected) {
		return nil, failedPrecondition("Not all MultiLive members have exited the game.")
	}
	marked, err := h.markFinalResultEntered(ctx.Context(), room.activeMatchID, memberID)
	if err != nil || !marked {
		return nil, failedPrecondition("The MultiLive final-result entry could not be recorded.")
	}
	barrier := room.arriveBarrier(multiLiveBarrierFinalResult, memberID, expected)
	if barrier.complete {
		if err := h.completeMatchRecord(ctx.Context(), room.activeMatchID); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) continuePlayAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, failedPrecondition("The MultiLive room no longer exists.")
	}

	idempotent := room.phase == multiLivePhaseRecruiting &&
		room.activeMatchID == 0 &&
		room.roundNumber > 1
	if idempotent {
		previous := room.barriers[multiLiveBarrierKey{
			round: room.roundNumber - 1,
			stage: multiLiveBarrierContinuePlay,
		}]
		if previous == nil {
			return nil, failedPrecondition("The MultiLive room is not waiting for this member to continue.")
		}
		if _, exists := previous.expected[memberID]; !exists {
			return nil, failedPrecondition("The MultiLive room is not waiting for this member to continue.")
		}
	} else {
		room, member, err = h.authorizeLocked(hallID, memberID, multiLiveOperationContinuePlay, false, "ContinuePlayAsync")
		if err != nil {
			return nil, err
		}
	}

	continuationRound := room.roundNumber
	if idempotent {
		continuationRound--
	}
	finalState := room.barriers[multiLiveBarrierKey{
		round: continuationRound,
		stage: multiLiveBarrierFinalResult,
	}]
	if finalState == nil {
		return nil, failedPrecondition("The MultiLive member has not entered the final result.")
	}
	if _, expected := finalState.expected[memberID]; !expected {
		return nil, failedPrecondition("The MultiLive member has not entered the final result.")
	}
	if _, arrived := finalState.arrived[memberID]; !arrived {
		return nil, failedPrecondition("The MultiLive member has not entered the final result.")
	}

	expectedIDs := make([]int32, 0, len(finalState.expected))
	for id := range finalState.expected {
		expectedIDs = append(expectedIDs, id)
	}
	sort.Slice(expectedIDs, func(i, j int) bool { return expectedIDs[i] < expectedIDs[j] })
	continueBarrier := room.arriveBarrierForRound(continuationRound, multiLiveBarrierContinuePlay, memberID, expectedIDs)
	if !idempotent {
		if room.phase == multiLivePhaseFinalResult {
			if !room.transition(multiLivePhaseContinuing) &&
				room.phase != multiLivePhaseContinuing &&
				room.phase != multiLivePhaseRecruiting {
				return nil, failedPrecondition("The MultiLive room could not continue.")
			}
			h.touchRoomAndMember(room)
		}
	}

	if continueBarrier.complete {
		h.removeDisconnectedMembersLocked(room)
	}
	result := h.recordContinueLocked(room, memberID, continueBarrier.complete)
	if result == nil {
		return nil, failedPrecondition("The MultiLive room could not be reset for continued play.")
	}
	_ = member
	return result, nil
}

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
