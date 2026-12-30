package realtime

import (
	"context"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"sort"
	"time"
)

/////////////////// MultiLive Barriers And Maintenance ///////////////////

type multiLiveBarrierStage int32

const (
	multiLiveBarrierDecideMember multiLiveBarrierStage = iota
	multiLiveBarrierBeforeGameCalculate
	multiLiveBarrierReadyGame
	multiLiveBarrierStartGame
	multiLiveBarrierExitGame
	multiLiveBarrierFinalResult
	multiLiveBarrierContinuePlay
	multiLiveBarrierTeamChallengeSelection
)

type multiLiveBarrierKey struct {
	round int32
	stage multiLiveBarrierStage
}

type multiLiveBarrier struct {
	expected map[int32]struct{}
	arrived  map[int32]struct{}
}

type multiLiveBarrierSnapshot struct {
	expected []int32
	arrived  []int32
	complete bool
}

func (r *multiLiveRoom) barrier(stage multiLiveBarrierStage) *multiLiveBarrier {
	return r.barriers[multiLiveBarrierKey{round: r.roundNumber, stage: stage}]
}

func (r *multiLiveRoom) synchronizeBarrier(stage multiLiveBarrierStage, expected []int32) multiLiveBarrierSnapshot {
	key := multiLiveBarrierKey{round: r.roundNumber, stage: stage}
	state, exists := r.barriers[key]
	if !exists {
		state = &multiLiveBarrier{
			expected: make(map[int32]struct{}),
			arrived:  make(map[int32]struct{}),
		}
		r.barriers[key] = state
	}

	expectedSet := make(map[int32]struct{}, len(expected))
	for _, id := range expected {
		if id > 0 {
			expectedSet[id] = struct{}{}
		}
	}
	state.expected = expectedSet
	for id := range state.arrived {
		if _, exists := expectedSet[id]; !exists {
			delete(state.arrived, id)
		}
	}
	return barrierSnapshot(state)
}

func (r *multiLiveRoom) arriveBarrier(
	stage multiLiveBarrierStage,
	memberID int32,
	expected []int32,
) multiLiveBarrierSnapshot {
	return r.arriveBarrierForRound(r.roundNumber, stage, memberID, expected)
}

func (r *multiLiveRoom) arriveBarrierForRound(
	round int32,
	stage multiLiveBarrierStage,
	memberID int32,
	expected []int32,
) multiLiveBarrierSnapshot {
	key := multiLiveBarrierKey{round: round, stage: stage}
	state, exists := r.barriers[key]
	if !exists {
		state = &multiLiveBarrier{
			expected: make(map[int32]struct{}),
			arrived:  make(map[int32]struct{}),
		}
		r.barriers[key] = state
	}
	expectedSet := make(map[int32]struct{}, len(expected))
	for _, id := range expected {
		if id > 0 {
			expectedSet[id] = struct{}{}
		}
	}
	if len(expectedSet) > 0 {
		state.expected = expectedSet
		for id := range state.arrived {
			if _, exists := expectedSet[id]; !exists {
				delete(state.arrived, id)
			}
		}
	}
	if _, exists := state.expected[memberID]; exists {
		state.arrived[memberID] = struct{}{}
	}
	return barrierSnapshot(state)
}

func (r *multiLiveRoom) withdrawBarrier(
	stage multiLiveBarrierStage,
	memberID int32,
) multiLiveBarrierSnapshot {
	state := r.barrier(stage)
	if state == nil {
		return multiLiveBarrierSnapshot{}
	}
	delete(state.arrived, memberID)
	return barrierSnapshot(state)
}

func (r *multiLiveRoom) barrierSnapshot(stage multiLiveBarrierStage) multiLiveBarrierSnapshot {
	state := r.barrier(stage)
	if state == nil {
		return multiLiveBarrierSnapshot{}
	}
	return barrierSnapshot(state)
}

func (r *multiLiveRoom) barrierComplete(stage multiLiveBarrierStage, expected []int32) bool {
	state := r.barrier(stage)
	if state == nil {
		return false
	}
	expectedSet := make(map[int32]struct{}, len(expected))
	for _, id := range expected {
		if id > 0 {
			expectedSet[id] = struct{}{}
		}
	}
	if len(expectedSet) == 0 || len(state.expected) != len(expectedSet) || len(state.arrived) != len(expectedSet) {
		return false
	}
	for id := range expectedSet {
		if _, exists := state.expected[id]; !exists {
			return false
		}
		if _, exists := state.arrived[id]; !exists {
			return false
		}
	}
	return true
}

func (r *multiLiveRoom) removeMemberFromBarriers(memberID int32) {
	for _, state := range r.barriers {
		delete(state.expected, memberID)
		delete(state.arrived, memberID)
	}
}

func (r *multiLiveRoom) resetBarriers() {
	r.barriers = make(map[multiLiveBarrierKey]*multiLiveBarrier)
}

func barrierSnapshot(state *multiLiveBarrier) multiLiveBarrierSnapshot {
	expected := make([]int32, 0, len(state.expected))
	for id := range state.expected {
		expected = append(expected, id)
	}
	sort.Slice(expected, func(i, j int) bool { return expected[i] < expected[j] })

	arrived := make([]int32, 0, len(state.arrived))
	for id := range state.arrived {
		arrived = append(arrived, id)
	}
	sort.Slice(arrived, func(i, j int) bool { return arrived[i] < arrived[j] })

	complete := len(expected) > 0 && len(arrived) == len(expected)
	if complete {
		for _, id := range expected {
			if _, exists := state.arrived[id]; !exists {
				complete = false
				break
			}
		}
	}
	return multiLiveBarrierSnapshot{expected: expected, arrived: arrived, complete: complete}
}

func (h *MultiLiveHub) advanceLoadingAfterDepartureLocked(
	ctx context.Context,
	room *multiLiveRoom,
) error {
	if room.phase != multiLivePhaseBeforeGameCalculate ||
		room.activeMatchID <= 0 ||
		len(room.members) == 0 {
		return nil
	}
	expected := room.memberIDs()
	if !room.barrierComplete(multiLiveBarrierBeforeGameCalculate, expected) {
		return nil
	}
	group := h.hub.Groups().Get(roomGroupName(room.hallID))
	if !room.beforeGameNotified {
		if group != nil {
			_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnBeforeGameCalculate)
		}
		room.beforeGameNotified = true
	}
	if !room.barrierComplete(multiLiveBarrierReadyGame, expected) {
		return nil
	}
	if err := h.startMatchRecord(ctx, room.activeMatchID); err != nil {
		return nil
	}
	if room.phase != multiLivePhasePlaying {
		if !room.transition(multiLivePhasePlaying) {
			return nil
		}
		h.touchRoomAndMember(room)
	}
	for _, member := range room.members {
		member.user.Status = protocol.MultiLiveUserStatus_PlayingGame
	}
	if !room.playNotified {
		if group != nil {
			_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnPlayGame)
		}
		room.playNotified = true
	}
	return nil
}

func (h *MultiLiveHub) maintenanceLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastCleanup := time.Now()
	for now := range ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		h.processMaintenance(ctx, now)
		cancel()
		if now.Sub(lastCleanup) >= 15*time.Second {
			lastCleanup = now
			h.cleanupExpiredRooms()
		}
	}
}

func (h *MultiLiveHub) processMaintenance(ctx context.Context, now time.Time) {
	type dueMusicRoll struct {
		hallID   string
		seq      uint64
		round    int32
		deadline time.Time
	}
	h.mu.Lock()
	due := make([]dueMusicRoll, 0)
	for hallID, room := range h.rooms {
		if room.phase == multiLivePhaseMusicSelecting &&
			!room.musicDeadlineAt.IsZero() &&
			!now.Before(room.musicDeadlineAt) {
			due = append(due, dueMusicRoll{
				hallID:   hallID,
				seq:      room.musicDeadlineSeq,
				round:    room.roundNumber,
				deadline: room.musicDeadlineAt,
			})
		}
	}
	h.mu.Unlock()

	for _, item := range due {
		h.mu.Lock()
		room, exists := h.rooms[item.hallID]
		if exists &&
			room.phase == multiLivePhaseMusicSelecting &&
			room.musicDeadlineSeq == item.seq &&
			room.roundNumber == item.round &&
			room.musicDeadlineAt.Equal(item.deadline) &&
			!h.nowUTC().Before(room.musicDeadlineAt) {
			if err := h.rollMusicLocked(ctx, room, true); err != nil {
				h.logError("MultiLiveHub music deadline roll failed", room, err)
			}
		}
		h.mu.Unlock()
	}

	h.mu.Lock()
	for _, room := range h.rooms {
		if !room.isPrivate {
			h.tryStartAutomaticLocked(room)
		}
	}
	h.mu.Unlock()
	_ = now
}

func (h *MultiLiveHub) cleanupExpiredRooms() {
	now := h.nowUTC()
	expiredHallIDs := make([]string, 0)
	h.mu.Lock()
	for hallID, room := range h.rooms {
		timeout := multiLiveActiveIdleTimeout
		switch room.phase {
		case multiLivePhaseRecruiting, multiLivePhaseMemberDeciding, multiLivePhaseMusicSelecting:
			if room.isPrivate {
				timeout = multiLivePrivateIdleTimeout
			} else {
				timeout = multiLivePublicIdleTimeout
			}
		}
		if now.Sub(room.updatedAt) >= timeout {
			expiredHallIDs = append(expiredHallIDs, hallID)
			h.deleteRoomLocked(room)
			group := h.hub.Groups().Get(roomGroupName(hallID))
			if group != nil {
				_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnDestroy)
			}
		}
	}
	h.mu.Unlock()
	_ = expiredHallIDs

	if h.databaseAvailable() {
		nowMs := now.UnixMilli()
		_ = h.svc.DB.Exec(`
			UPDATE realtime_multi_live_invitations
			SET status = ?, handled_at = ?, updated_at = ?
			WHERE status = ? AND expires_at <= ?
		`, multiLiveInvitationExpired, nowMs, nowMs, multiLiveInvitationPending, nowMs).Error
	}
}
