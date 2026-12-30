package realtime

import (
	"fmt"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"google.golang.org/grpc/codes"
	"sort"
)

/////////////////// MultiLive Gameplay Flow Handlers ///////////////////

/////////////////// Gameplay RPC Handlers ///////////////////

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

/////////////////// Gameplay RPC Handlers ///////////////////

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

/////////////////// Gameplay RPC Handlers ///////////////////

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

/////////////////// Gameplay RPC Handlers ///////////////////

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

/////////////////// Gameplay RPC Handlers ///////////////////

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

/////////////////// Gameplay RPC Handlers ///////////////////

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
