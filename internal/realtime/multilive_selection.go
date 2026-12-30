package realtime

import (
	"context"
	"fmt"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"google.golang.org/grpc/codes"
)

/////////////////// MultiLive Music And Difficulty Selection ///////////////////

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

/////////////////// Gameplay RPC Handlers ///////////////////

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

/////////////////// Gameplay RPC Handlers ///////////////////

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

/////////////////// Gameplay RPC Handlers ///////////////////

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
