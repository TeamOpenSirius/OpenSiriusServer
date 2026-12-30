package realtime

import (
	"context"
	"fmt"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"sync"
	"sync/atomic"
	"time"
)

/////////////////// MultiLive Hub Registration And Membership ///////////////////

const (
	connKeyMultiLiveHallID    = "multilive:hall_id"
	connKeyMultiLiveMemberID  = "multilive:member_id"
	connKeyMultiLivePrincipal = "multilive:principal"
	connKeyMultiLiveLastAuth  = "multilive:last_auth"

	maxRoomMembers             = 4
	automaticPublicMembers     = 2
	multiLiveManualStartMinMem = 1

	multiLiveStampMinInterval         = 250 * time.Millisecond
	multiLiveSyncStatusMinInterval    = 100 * time.Millisecond
	multiLiveMusicSelectionTimeout    = 20 * time.Second
	multiLiveInGameRevalidateInterval = 2 * time.Second

	multiLivePublicIdleTimeout  = 120 * time.Second
	multiLivePrivateIdleTimeout = 1800 * time.Second
	multiLiveActiveIdleTimeout  = 900 * time.Second

	multiLiveInvitationPending   = int32(0)
	multiLiveInvitationAccepted  = int32(1)
	multiLiveInvitationCancelled = int32(3)
	multiLiveInvitationExpired   = int32(4)

	realtimeHubKindMultiLive = int32(3)
)

// MultiLiveHub implements MagicOnion IMultiLiveHub over MagicGonion.
type MultiLiveHub struct {
	svc *deps.Deps
	hub *magicgonion.HubBuilder

	mu          sync.RWMutex
	rooms       map[string]*multiLiveRoom
	byKey       map[int32]string
	nextMatchID atomic.Int64
}

// NewMultiLiveHub constructs and registers all IMultiLiveHub methods from internal/protocol.
func NewMultiLiveHub(svc *deps.Deps) *MultiLiveHub {
	h := &MultiLiveHub{
		svc:   svc,
		hub:   magicgonion.NewHub(protocol.HubService_IMultiLiveHub),
		rooms: make(map[string]*multiLiveRoom),
		byKey: make(map[int32]string),
	}

	h.hub.OnDisconnected(h.onDisconnected)
	h.hub.Handle(protocol.IMultiLiveHub_BeforeGameCalculateAsync, h.beforeGameCalculateAsync)
	h.hub.Handle(protocol.IMultiLiveHub_ContinuePlayAsync, h.continuePlayAsync)
	h.hub.Handle(protocol.IMultiLiveHub_CreatePrivateHallAsync, h.createPrivateHallAsync)
	h.hub.Handle(protocol.IMultiLiveHub_DecideMemberAsync, h.decideMemberAsync)
	h.hub.Handle(protocol.IMultiLiveHub_EntryFinalResultAsync, h.entryFinalResultAsync)
	h.hub.Handle(protocol.IMultiLiveHub_ExitGameAsync, h.exitGameAsync)
	h.hub.Handle(protocol.IMultiLiveHub_FetchUsersAsync, h.fetchUsersAsync)
	h.hub.Handle(protocol.IMultiLiveHub_JoinPrivateHallFromInviteAsync, h.joinPrivateHallFromInviteAsync)
	h.hub.Handle(protocol.IMultiLiveHub_JoinPrivateHallWithKeyCodeAsync, h.joinPrivateHallWithKeyCodeAsync)
	h.hub.Handle(protocol.IMultiLiveHub_JoinPublicHallAsync, h.joinPublicHallAsync)
	h.hub.Handle(protocol.IMultiLiveHub_NotifyCircleMemberAsync, h.notifyCircleMemberAsync)
	h.hub.Handle(protocol.IMultiLiveHub_NotifyFriendsAsync, h.notifyFriendsAsync)
	h.hub.Handle(protocol.IMultiLiveHub_OpenPrivateRoomAsync, h.openPrivateRoomAsync)
	h.hub.Handle(protocol.IMultiLiveHub_ReadyForDecideMember, h.readyForDecideMember)
	h.hub.Handle(protocol.IMultiLiveHub_ReadyGameAsync, h.readyGameAsync)
	h.hub.Handle(protocol.IMultiLiveHub_SelectDifficultyAsync, h.selectDifficultyAsync)
	h.hub.Handle(protocol.IMultiLiveHub_SelectGoalDifficultyForTeamChallengeAsync, h.selectGoalDifficultyForTeamChallengeAsync)
	h.hub.Handle(protocol.IMultiLiveHub_SelectMusicAsync, h.selectMusicAsync)
	h.hub.Handle(protocol.IMultiLiveHub_SelectMusicDifficultyAndPartyForTeamChallengeAsync, h.selectMusicDifficultyAndPartyForTeamChallengeAsync)
	h.hub.Handle(protocol.IMultiLiveHub_SelectStampAsync, h.selectStampAsync)
	h.hub.Handle(protocol.IMultiLiveHub_StartGameAsync, h.startGameAsync)
	h.hub.Handle(protocol.IMultiLiveHub_SyncInGameStatusAsync, h.syncInGameStatusAsync)

	go h.maintenanceLoop()
	return h
}

// Builder returns the underlying MagicGonion HubBuilder.
func (h *MultiLiveHub) Builder() *magicgonion.HubBuilder { return h.hub }

func getRoomMembership(conn *magicgonion.Connection) (string, int32, bool) {
	rawHall, ok1 := conn.GetItem(connKeyMultiLiveHallID)
	rawMember, ok2 := conn.GetItem(connKeyMultiLiveMemberID)
	if !ok1 || !ok2 {
		return "", 0, false
	}
	hallID, _ := rawHall.(string)
	memberID, _ := rawMember.(int32)
	return hallID, memberID, hallID != "" && memberID > 0
}

func (h *MultiLiveHub) authenticate(ctx *magicgonion.HubContext, forceRevalidate bool) (*realtimeSessionPrincipal, error) {
	rawPrincipal, _ := ctx.Conn.GetItem(connKeyMultiLivePrincipal)
	stored, _ := rawPrincipal.(*realtimeSessionPrincipal)
	now := h.nowUTC()
	if stored != nil {
		if rawLast, ok := ctx.Conn.GetItem(connKeyMultiLiveLastAuth); ok {
			if last, ok := rawLast.(time.Time); ok && !forceRevalidate && now.Sub(last) < multiLiveInGameRevalidateInterval {
				return stored, nil
			}
		}
	}
	current, err := authenticateRealtime(ctx.Context(), h.svc, ctx.Conn.Headers(), stored)
	if err != nil {
		return nil, err
	}
	if stored != nil && (current.AccountID != stored.AccountID || current.SessionID != stored.SessionID) {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"The realtime connection no longer matches the active session.",
		)
	}
	ctx.Conn.SetItem(connKeyMultiLivePrincipal, current)
	ctx.Conn.SetItem(connKeyMultiLiveLastAuth, now)
	return current, nil
}

func (h *MultiLiveHub) ensureRoom(ctx *magicgonion.HubContext, forceRevalidate bool) (*realtimeSessionPrincipal, string, int32, error) {
	principal, err := h.authenticate(ctx, forceRevalidate)
	if err != nil {
		return nil, "", 0, err
	}
	hallID, memberID, ok := getRoomMembership(ctx.Conn)
	if !ok || ctx.Groups.Get(roomGroupName(hallID)) == nil {
		return nil, "", 0, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"A MultiLive room must be joined first.",
		)
	}
	return principal, hallID, memberID, nil
}

func (h *MultiLiveHub) authorizeLocked(
	hallID string,
	memberID int32,
	operation multiLiveRoomOperation,
	requireHost bool,
	method string,
) (*multiLiveRoom, *multiLiveMember, error) {
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, nil, failedPrecondition(fmt.Sprintf(
			"%s was rejected by the MultiLive room state: MemberNotFound.",
			method,
		))
	}
	if operation == multiLiveOperationOpenPrivateRoom && !room.isPrivate {
		return nil, nil, failedPrecondition(method + " was rejected by the MultiLive room state: NotPrivate.")
	}
	if !room.canExecute(operation) {
		return nil, nil, failedPrecondition(fmt.Sprintf(
			"%s was rejected by the MultiLive room state: InvalidPhase.",
			method,
		))
	}
	if requireHost && room.hostMemberID != memberID {
		return nil, nil, failedPrecondition(method + " was rejected by the MultiLive room state: NotHost.")
	}
	return room, member, nil
}

func failedPrecondition(detail string) error {
	return magicgonion.NewReturnStatusError(codes.FailedPrecondition, detail)
}

func requireOperation(room *multiLiveRoom, operation multiLiveRoomOperation, method string) error {
	if room.canExecute(operation) {
		return nil
	}
	return failedPrecondition(
		fmt.Sprintf("%s is not allowed during the %s phase.", method, room.phase),
	)
}

func (h *MultiLiveHub) touchRoomAndMember(room *multiLiveRoom) {
	room.touch(h.nowUTC())
}

func (h *MultiLiveHub) removeGroupConnLocked(ctx *magicgonion.HubContext, hallID string) {
	if oldGroup := ctx.Groups.Get(roomGroupName(hallID)); oldGroup != nil {
		oldGroup.Remove(ctx.Conn)
	}
}

func (h *MultiLiveHub) removeExistingMembershipForConnLocked(
	ctx *magicgonion.HubContext,
	connectionID string,
	accountID int64,
) {
	hallID, memberID, ok := getRoomMembership(ctx.Conn)
	if ok {
		if oldRoom := h.rooms[hallID]; oldRoom != nil {
			if existing, exists := oldRoom.members[memberID]; exists && existing.connID == connectionID {
				delete(oldRoom.members, memberID)
				oldRoom.removeMemberFromBarriers(memberID)
				h.touchRoomAndMember(oldRoom)
				if len(oldRoom.members) == 0 {
					h.deleteRoomLocked(oldRoom)
				} else if oldRoom.hostMemberID == memberID {
					oldRoom.hostMemberID = oldRoom.memberIDs()[0]
				}
			}
		}
		h.removeGroupConnLocked(ctx, hallID)
	}
	ctx.Conn.SetItem(connKeyMultiLiveHallID, "")
	ctx.Conn.SetItem(connKeyMultiLiveMemberID, int32(0))

	h.removeOtherAccountMembershipsLocked(connectionID, accountID)
}

func (h *MultiLiveHub) removeOtherAccountMembershipsLocked(connectionID string, accountID int64) {
	if accountID <= 0 {
		return
	}
	for _, room := range h.rooms {
		for memberID, member := range room.members {
			if member.connID != "" && member.connID != connectionID && member.accountID == accountID {
				delete(room.members, memberID)
				room.removeMemberFromBarriers(memberID)
				h.touchRoomAndMember(room)
				if len(room.members) == 0 {
					h.deleteRoomLocked(room)
				} else if room.hostMemberID == memberID {
					room.hostMemberID = room.memberIDs()[0]
				}
			}
		}
	}
}

func (h *MultiLiveHub) onDisconnected(conn *magicgonion.Connection) {
	hallID, memberID, ok := getRoomMembership(conn)
	if !ok {
		_ = cleanupRealtimePresence(h.svc, conn.ContextID(), 0)
		return
	}
	conn.SetItem(connKeyMultiLiveHallID, "")
	conn.SetItem(connKeyMultiLiveMemberID, int32(0))

	cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	group := h.hub.Groups().Get(roomGroupName(hallID))
	leaveBroadcast := false
	accountIDForPresence := int64(0)

	h.mu.Lock()
	room, exists := h.rooms[hallID]
	if !exists {
		h.mu.Unlock()
		_ = cleanupRealtimePresence(h.svc, conn.ContextID(), accountIDForPresence)
		return
	}
	member, exists := room.members[memberID]
	if !exists || member.connID != conn.ContextID() {
		h.mu.Unlock()
		_ = cleanupRealtimePresence(h.svc, conn.ContextID(), accountIDForPresence)
		return
	}
	accountIDForPresence = member.accountID
	wasHost := room.hostMemberID == memberID

	retainMember := room.activeMatchID > 0 &&
		(room.phase == multiLivePhasePlaying || room.phase == multiLivePhaseCollectingResults)
	if retainMember {
		member.connID = ""
		member.user.Status = protocol.MultiLiveUserStatus_Disconnected
		member.user.IsExitGame = true
		member.user.IsAFK = true
		h.touchRoomAndMember(room)
		h.applyMemberDisconnectedResultCountLocked(room, memberID)
		if err := h.markMatchMemberDisconnected(cleanupCtx, room.activeMatchID, memberID); err != nil {
			h.logError("MultiLiveHub mark disconnected member failed", room, err)
		}

		allDisconnected := len(room.members) > 0
		for _, item := range room.members {
			if item.user.Status != protocol.MultiLiveUserStatus_Disconnected {
				allDisconnected = false
				break
			}
		}
		if allDisconnected {
			if err := h.abortMatchRecord(cleanupCtx, room.activeMatchID, "all_members_disconnected"); err != nil {
				h.logError("MultiLiveHub abort disconnected match failed", room, err)
			}
			h.deleteRoomLocked(room)
			h.mu.Unlock()
			_ = cleanupRealtimePresence(h.svc, conn.ContextID(), accountIDForPresence)
			return
		}
		if room.phase == multiLivePhasePlaying && room.transition(multiLivePhaseCollectingResults) {
			h.touchRoomAndMember(room)
		}
		expected := room.memberIDs()
		exitBarrier := room.arriveBarrier(multiLiveBarrierExitGame, memberID, expected)
		room.arriveBarrier(multiLiveBarrierFinalResult, memberID, expected)
		room.arriveBarrier(multiLiveBarrierContinuePlay, memberID, expected)
		if room.phase == multiLivePhaseCollectingResults &&
			room.barrierComplete(multiLiveBarrierExitGame, expected) {
			if err := h.completeGameResultsLocked(cleanupCtx, room); err != nil {
				h.logError("MultiLiveHub complete results after retained disconnect failed", room, err)
			}
		}
		h.mu.Unlock()
		if group != nil {
			_ = group.Broadcast(
				protocol.IMultiLiveHubReceiver_OnExitGameAnyOne,
				len(exitBarrier.expected),
				len(exitBarrier.arrived),
			)
		}
		_ = cleanupRealtimePresence(h.svc, conn.ContextID(), accountIDForPresence)
		return
	}

	delete(room.members, memberID)
	room.removeMemberFromBarriers(memberID)
	if wasHost && accountIDForPresence > 0 {
		h.cancelHostInvitationsForHall(cleanupCtx, hallID, accountIDForPresence)
	}
	roomDestroyed := len(room.members) == 0
	leaveBroadcast = !roomDestroyed
	if roomDestroyed {
		if room.activeMatchID > 0 {
			if err := h.abortMatchRecord(cleanupCtx, room.activeMatchID, "room_destroyed_after_disconnect"); err != nil {
				h.logError("MultiLiveHub abort match after room destruction failed", room, err)
			}
		}
		h.deleteRoomLocked(room)
		h.mu.Unlock()
		_ = cleanupRealtimePresence(h.svc, conn.ContextID(), accountIDForPresence)
		return
	}

	if _, hostExists := room.members[room.hostMemberID]; !hostExists {
		room.failoverHost()
	}
	if room.activeMatchID > 0 {
		h.applyMemberDisconnectedResultCountLocked(room, memberID)
		if err := h.markMatchMemberDisconnected(cleanupCtx, room.activeMatchID, memberID); err != nil {
			h.logError("MultiLiveHub mark disconnected member failed", room, err)
		}
	}

	continueBarrier := room.barrier(multiLiveBarrierContinuePlay)
	if room.phase == multiLivePhaseContinuing &&
		continueBarrier != nil &&
		barrierSnapshot(continueBarrier).complete {
		continuingMemberID := int32(0)
		for _, id := range room.memberIDs() {
			if _, arrived := continueBarrier.arrived[id]; arrived {
				continuingMemberID = id
				break
			}
		}
		if continuingMemberID > 0 {
			_ = h.recordContinueLocked(room, continuingMemberID, true)
		}
	}

	if err := h.advanceLoadingAfterDepartureLocked(cleanupCtx, room); err != nil {
		h.logError("MultiLiveHub advance loading after departure failed", room, err)
	}
	room.synchronizeBarrier(multiLiveBarrierDecideMember, room.memberIDs())
	h.touchRoomAndMember(room)
	if _, ok := h.rooms[hallID]; ok {
		h.tryStartAutomaticLocked(room)
	}
	if room.phase == multiLivePhaseMusicSelecting {
		if err := h.rollMusicLocked(cleanupCtx, room, false); err != nil {
			h.logError("MultiLiveHub roll music after disconnect failed", room, err)
		}
	}
	if room.activeMatchID > 0 &&
		room.phase == multiLivePhaseCollectingResults &&
		room.barrierComplete(multiLiveBarrierExitGame, room.memberIDs()) {
		if err := h.completeGameResultsLocked(cleanupCtx, room); err != nil {
			h.logError("MultiLiveHub complete results after departure failed", room, err)
		}
	}
	if room.activeMatchID > 0 &&
		room.phase == multiLivePhaseFinalResult &&
		room.barrierComplete(multiLiveBarrierFinalResult, room.memberIDs()) {
		if err := h.completeMatchRecord(cleanupCtx, room.activeMatchID); err != nil {
			h.logError("MultiLiveHub complete match after departure failed", room, err)
		}
	}
	h.mu.Unlock()

	if leaveBroadcast && group != nil {
		_ = group.Broadcast(
			protocol.IMultiLiveHubReceiver_OnLeaveAnyOne,
			memberID,
		)
	}
	_ = cleanupRealtimePresence(h.svc, conn.ContextID(), accountIDForPresence)
}

func (h *MultiLiveHub) logError(message string, room *multiLiveRoom, err error) {
	if h.svc == nil || h.svc.Logger == nil {
		return
	}
	h.svc.Logger.Error(
		message,
		zap.String("hall_id", room.hallID),
		zap.Int32("round_number", room.roundNumber),
		zap.Error(err),
	)
}

func (h *MultiLiveHub) nowUTC() time.Time {
	if h.svc != nil && h.svc.Clock != nil {
		return h.svc.Clock.NowUTC()
	}
	return time.Now().UTC()
}

func (h *MultiLiveHub) nowMillis() int64 {
	return h.nowUTC().UnixMilli()
}

func (h *MultiLiveHub) masterDatabase() *protocol.MasterDatabase {
	if h.svc == nil || h.svc.MasterData == nil {
		return nil
	}
	return h.svc.MasterData.Current()
}
