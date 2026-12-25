package realtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"sync/atomic"

	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
)

const (
	connKeyMultiLiveHallID   = "multilive:hall_id"
	connKeyMultiLiveMemberID = "multilive:member_id"
	maxRoomMembers           = 4
	automaticPublicMembers   = 2
)

// MultiLiveHub implements MagicOnion IMultiLiveHub over MagicGonion.
type MultiLiveHub struct {
	svc *service.Container
	hub *magicgonion.HubBuilder

	mu          sync.RWMutex
	rooms       map[string]*multiLiveRoom
	byKey       map[int32]string
	nextKey     atomic.Int32
	nextMatchID atomic.Int64
}

// NewMultiLiveHub constructs and registers all IMultiLiveHub methods from pkg/protocol.
func NewMultiLiveHub(svc *service.Container) *MultiLiveHub {
	h := &MultiLiveHub{
		svc:   svc,
		hub:   magicgonion.NewHub(protocol.HubService_IMultiLiveHub),
		rooms: make(map[string]*multiLiveRoom),
		byKey: make(map[int32]string),
	}
	h.nextKey.Store(100000)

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
	return h
}

// Builder returns the underlying MagicGonion HubBuilder.
func (h *MultiLiveHub) Builder() *magicgonion.HubBuilder { return h.hub }

func roomGroupName(hallID string) string {
	return "multilive:" + hallID
}

func newHallID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newKeyCode() int32 {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return 123456
	}
	return int32(100000 + n.Int64())
}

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

func (h *MultiLiveHub) requireRoom(ctx *magicgonion.HubContext) (string, int32, error) {
	hallID, memberID, ok := getRoomMembership(ctx.Conn)
	if !ok {
		return "", 0, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"Client has not joined a MultiLive hall.",
		)
	}
	return hallID, memberID, nil
}

func (h *MultiLiveHub) roomForMemberLocked(
	hallID string,
	memberID int32,
) (*multiLiveRoom, *multiLiveMember, error) {
	room, exists := h.rooms[hallID]
	if !exists {
		return nil, nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive room no longer exists.",
		)
	}
	member, exists := room.members[memberID]
	if !exists {
		return nil, nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive member no longer exists.",
		)
	}
	return room, member, nil
}

func requireOperation(room *multiLiveRoom, operation multiLiveRoomOperation, method string) error {
	if room.canExecute(operation) {
		return nil
	}
	return magicgonion.NewReturnStatusError(
		codes.FailedPrecondition,
		fmt.Sprintf("%s is not allowed during the %s phase.", method, room.phase),
	)
}

func requireHost(room *multiLiveRoom, memberID int32, method string) error {
	if room.hostMemberID == memberID {
		return nil
	}
	return magicgonion.NewReturnStatusError(
		codes.PermissionDenied,
		fmt.Sprintf("Only the room host may call %s.", method),
	)
}

func (h *MultiLiveHub) createPrivateHallAsync(ctx *magicgonion.HubContext) (any, error) {
	var (
		hallType             protocol.MultiLiveHallType
		liveSettingMasterID  int64
		userName             string
		userNamePlateColorID int64
		leaderCharacter      protocol.MultiLiveCharacter
	)
	if err := ctx.DecodeArgs(&hallType, &liveSettingMasterID, &userName, &userNamePlateColorID, &leaderCharacter); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid CreatePrivateHallAsync args: %v", err))
	}

	hallID := newHallID()
	keyCode := newKeyCode()
	memberID := int32(1)
	user := &protocol.MultiLiveUser{
		MemberId:             memberID,
		UserName:             userName,
		Status:               protocol.MultiLiveUserStatus_Joined,
		LeaderCharacter:      cloneMultiLiveCharacter(&leaderCharacter),
		UserNamePlateColorId: userNamePlateColorID,
		HashUserId:           ctx.Conn.ContextID(),
		IsReadyDecideMember:  true,
	}
	room := newMultiLiveRoom(
		hallID,
		hallType,
		liveSettingMasterID,
		true,
		keyCode,
		h.nowUTC(),
	)
	room.hostMemberID = memberID
	room.members[memberID] = &multiLiveMember{
		connID: ctx.Conn.ContextID(),
		user:   user,
	}
	room.synchronizeBarrier(multiLiveBarrierDecideMember, []int32{memberID})
	room.arriveBarrier(multiLiveBarrierDecideMember, memberID, []int32{memberID})

	h.mu.Lock()
	h.rooms[hallID] = room
	h.byKey[keyCode] = hallID
	h.mu.Unlock()

	ctx.Conn.SetItem(connKeyMultiLiveHallID, hallID)
	ctx.Conn.SetItem(connKeyMultiLiveMemberID, memberID)
	ctx.Groups.Add(roomGroupName(hallID), ctx.Conn)

	if h.svc != nil && h.svc.Logger != nil {
		h.svc.Logger.Info("MultiLiveHub CreatePrivateHallAsync",
			zap.String("hall_id", hallID),
			zap.Int32("member_id", memberID),
			zap.Int32("key_code", keyCode))
	}

	return &protocol.MultiLiveCreatePrivateHallResult{
		IsSucceeded:        true,
		HallId:             hallID,
		MemberId:           memberID,
		PrivateHallKeyCode: keyCode,
	}, nil
}

func (h *MultiLiveHub) joinRoom(
	ctx *magicgonion.HubContext,
	room *multiLiveRoom,
	userName string,
	userNamePlateColorID int64,
	leaderCharacter *protocol.MultiLiveCharacter,
) *protocol.MultiLiveJoinResult {
	if !room.canExecute(multiLiveOperationJoin) {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_RoomClosed,
			HallId:    room.hallID,
		}
	}
	if oldHallID, oldMemberID, ok := getRoomMembership(ctx.Conn); ok {
		if oldHallID == room.hallID {
			if _, exists := room.members[oldMemberID]; exists {
				return h.joinResult(room, oldMemberID)
			}
		} else if oldRoom := h.rooms[oldHallID]; oldRoom != nil {
			delete(oldRoom.members, oldMemberID)
			oldRoom.removeMemberFromBarriers(oldMemberID)
			oldRoom.failoverHost()
			if len(oldRoom.members) == 0 {
				h.deleteRoomLocked(oldRoom)
			} else if oldGroup := h.hub.Groups().Get(roomGroupName(oldHallID)); oldGroup != nil {
				_ = oldGroup.BroadcastExceptSelf(
					ctx.Conn,
					protocol.IMultiLiveHubReceiver_OnLeaveAnyOne,
					oldMemberID,
				)
			}
			if oldGroup := h.hub.Groups().Get(roomGroupName(oldHallID)); oldGroup != nil {
				oldGroup.Remove(ctx.Conn)
			}
		}
	}
	if len(room.members) >= maxRoomMembers {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_ReachedMaxMember,
			HallId:    room.hallID,
		}
	}

	memberID := room.allocateMemberID()
	if memberID == 0 {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_ReachedMaxMember,
			HallId:    room.hallID,
		}
	}
	user := &protocol.MultiLiveUser{
		MemberId:             memberID,
		UserName:             userName,
		Status:               protocol.MultiLiveUserStatus_Joined,
		LeaderCharacter:      cloneMultiLiveCharacter(leaderCharacter),
		UserNamePlateColorId: userNamePlateColorID,
		HashUserId:           ctx.Conn.ContextID(),
	}
	room.members[memberID] = &multiLiveMember{
		connID: ctx.Conn.ContextID(),
		user:   user,
	}
	room.synchronizeBarrier(multiLiveBarrierDecideMember, room.memberIDs())

	ctx.Conn.SetItem(connKeyMultiLiveHallID, room.hallID)
	ctx.Conn.SetItem(connKeyMultiLiveMemberID, memberID)
	group := ctx.Groups.Add(roomGroupName(room.hallID), ctx.Conn)
	_ = group.BroadcastExceptSelf(ctx.Conn, protocol.IMultiLiveHubReceiver_OnJoin, cloneMultiLiveUser(user))
	_ = group.BroadcastToSelf(ctx.Conn, protocol.IMultiLiveHubReceiver_OnJoinedRoom)

	h.tryStartAutomaticLocked(room)

	return &protocol.MultiLiveJoinResult{
		ErrorCode:           protocol.MultiLiveJoinErrorCodes_None,
		HallId:              room.hallID,
		MemberId:            memberID,
		KeyCode:             room.keyCode,
		LiveSettingMasterId: room.liveSettingMasterID,
	}
}

func (h *MultiLiveHub) joinPrivateHallFromInviteAsync(ctx *magicgonion.HubContext) (any, error) {
	var (
		hallID               string
		userName             string
		userNamePlateColorID int64
		leaderCharacter      protocol.MultiLiveCharacter
	)
	if err := ctx.DecodeArgs(&hallID, &userName, &userNamePlateColorID, &leaderCharacter); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid JoinPrivateHallFromInviteAsync args: %v", err))
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, exists := h.rooms[hallID]
	if !exists {
		return &protocol.MultiLiveJoinResult{ErrorCode: protocol.MultiLiveJoinErrorCodes_NotFoundHall}, nil
	}
	return h.joinRoom(ctx, room, userName, userNamePlateColorID, &leaderCharacter), nil
}

func (h *MultiLiveHub) joinPrivateHallWithKeyCodeAsync(ctx *magicgonion.HubContext) (any, error) {
	var (
		keyCode              int32
		userName             string
		userNamePlateColorID int64
		leaderCharacter      protocol.MultiLiveCharacter
	)
	if err := ctx.DecodeArgs(&keyCode, &userName, &userNamePlateColorID, &leaderCharacter); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid JoinPrivateHallWithKeyCodeAsync args: %v", err))
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	hallID, exists := h.byKey[keyCode]
	if !exists {
		return &protocol.MultiLiveJoinResult{ErrorCode: protocol.MultiLiveJoinErrorCodes_NotFoundHall}, nil
	}
	room, exists := h.rooms[hallID]
	if !exists || !room.isPrivate {
		return &protocol.MultiLiveJoinResult{ErrorCode: protocol.MultiLiveJoinErrorCodes_NotFoundHall}, nil
	}
	return h.joinRoom(ctx, room, userName, userNamePlateColorID, &leaderCharacter), nil
}

func (h *MultiLiveHub) joinPublicHallAsync(ctx *magicgonion.HubContext) (any, error) {
	var (
		liveSettingMasterID  int64
		userName             string
		userNamePlateColorID int64
		leaderCharacter      protocol.MultiLiveCharacter
	)
	if err := ctx.DecodeArgs(&liveSettingMasterID, &userName, &userNamePlateColorID, &leaderCharacter); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid JoinPublicHallAsync args: %v", err))
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if hallID, memberID, ok := getRoomMembership(ctx.Conn); ok {
		if room, exists := h.rooms[hallID]; exists {
			if _, exists := room.members[memberID]; exists {
				return h.joinResult(room, memberID), nil
			}
		}
	}

	candidates := make([]*multiLiveRoom, 0)
	for _, room := range h.rooms {
		if room.phase == multiLivePhaseRecruiting &&
			(!room.isPrivate || room.isOpenToPublic) &&
			room.liveSettingMasterID == liveSettingMasterID &&
			len(room.members) < maxRoomMembers {
			candidates = append(candidates, room)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		leftOpen := candidates[i].isPrivate && candidates[i].isOpenToPublic
		rightOpen := candidates[j].isPrivate && candidates[j].isOpenToPublic
		if leftOpen != rightOpen {
			return leftOpen
		}
		return candidates[i].createdAt.Before(candidates[j].createdAt)
	})
	if len(candidates) > 0 {
		return h.joinRoom(ctx, candidates[0], userName, userNamePlateColorID, &leaderCharacter), nil
	}

	hallID := newHallID()
	room := newMultiLiveRoom(
		hallID,
		hallTypeForSetting(liveSettingMasterID),
		liveSettingMasterID,
		false,
		newKeyCode(),
		h.nowUTC(),
	)
	h.rooms[hallID] = room
	return h.joinRoom(ctx, room, userName, userNamePlateColorID, &leaderCharacter), nil
}

func (h *MultiLiveHub) joinResult(room *multiLiveRoom, memberID int32) *protocol.MultiLiveJoinResult {
	return &protocol.MultiLiveJoinResult{
		ErrorCode:           protocol.MultiLiveJoinErrorCodes_None,
		HallId:              room.hallID,
		MemberId:            memberID,
		KeyCode:             room.keyCode,
		LiveSettingMasterId: room.liveSettingMasterID,
	}
}

func (h *MultiLiveHub) openPrivateRoomAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireHost(room, memberID, "OpenPrivateRoomAsync"); err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationOpenPrivateRoom, "OpenPrivateRoomAsync"); err != nil {
		return nil, err
	}
	if !room.isPrivate {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"Only a private MultiLive room may be opened to public matchmaking.",
		)
	}
	if !room.isOpenToPublic {
		room.isOpenToPublic = true
		room.version++
	}
	return nil, nil
}

func (h *MultiLiveHub) notifyCircleMemberAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationNotifyCircle, "NotifyCircleMemberAsync"); err != nil {
		return nil, err
	}
	return nil, nil
}

func (h *MultiLiveHub) notifyFriendsAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationNotifyFriends, "NotifyFriendsAsync"); err != nil {
		return nil, err
	}
	return nil, nil
}

func (h *MultiLiveHub) readyForDecideMember(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	var isReady bool
	if err := ctx.DecodeArgs(&isReady); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid ReadyForDecideMember args: %v", err))
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationSetReadyForMemberDecision, "ReadyForDecideMember"); err != nil {
		return nil, err
	}

	member.user.IsReadyDecideMember = isReady
	expected := room.memberIDs()
	if isReady {
		room.arriveBarrier(multiLiveBarrierDecideMember, memberID, expected)
	} else {
		room.withdrawBarrier(multiLiveBarrierDecideMember, memberID)
	}
	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.BroadcastExceptSelf(
			ctx.Conn,
			protocol.IMultiLiveHubReceiver_OnReadyDecideMember,
			memberID,
			isReady,
		)
	}
	h.tryStartAutomaticLocked(room)
	return nil, nil
}

func (h *MultiLiveHub) decideMemberAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireHost(room, memberID, "DecideMemberAsync"); err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationDecideMembers, "DecideMemberAsync"); err != nil {
		return nil, err
	}
	if !room.isPrivate {
		expected := room.memberIDs()
		if !room.allReady() || !room.barrierComplete(multiLiveBarrierDecideMember, expected) {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"All public MultiLive members must be ready before starting.",
			)
		}
	}
	if !room.transition(multiLivePhaseMusicSelecting) {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive room could not enter music selection.",
		)
	}
	h.broadcastMusicSelectionStartLocked(room)
	return nil, nil
}

func (h *MultiLiveHub) broadcastMusicSelectionStartLocked(room *multiLiveRoom) {
	group := h.hub.Groups().Get(roomGroupName(room.hallID))
	if group == nil {
		return
	}
	_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnCountDownDecideMember, nil)
	_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnReadyGroup, room.isPrivate)
}

func (h *MultiLiveHub) tryStartAutomaticLocked(room *multiLiveRoom) bool {
	if room.phase != multiLivePhaseRecruiting && room.phase != multiLivePhaseMemberDeciding {
		return false
	}
	minimum := automaticPublicMembers
	if room.isPrivate {
		minimum = maxRoomMembers
	}
	if len(room.members) < minimum || !room.allReady() {
		return false
	}
	expected := room.memberIDs()
	if !room.barrierComplete(multiLiveBarrierDecideMember, expected) {
		return false
	}
	if !room.transition(multiLivePhaseMusicSelecting) {
		return false
	}
	h.broadcastMusicSelectionStartLocked(room)
	return true
}

func (h *MultiLiveHub) selectMusicAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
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
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The selected MultiLive music is unavailable.",
		)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationSelectMusic, "SelectMusicAsync"); err != nil {
		return nil, err
	}

	member.user.SelectedMusicId = musicID
	member.user.IsRandomMusic = isRandom
	member.user.IsAFK = isAFK
	member.user.Status = protocol.MultiLiveUserStatus_SelectedMusic
	member.hasSelectedMusic = true

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectMusic, memberID, musicID, isRandom)
	}
	if room.allMusicSelected() {
		if err := h.rollMusicLocked(ctx.Context(), room); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) rollMusicLocked(ctx context.Context, room *multiLiveRoom) error {
	if room.phase != multiLivePhaseMusicSelecting || !room.allMusicSelected() {
		return nil
	}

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
		pool, catalogAvailable := h.allowedMusicIDs(room.liveSettingMasterID)
		if !catalogAvailable || len(pool) == 0 {
			if group := h.hub.Groups().Get(roomGroupName(room.hallID)); group != nil {
				_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnLotMusicFaultStatus)
			}
			room.resetMusicSelection()
			room.synchronizeBarrier(multiLiveBarrierDecideMember, room.memberIDs())
			return nil
		}
		candidates = pool
	}

	selectedMusicID := candidates[randomIndex(len(candidates))]
	matchID, err := h.createMatchRecord(ctx, room.matchSnapshot(), selectedMusicID, nil)
	if err != nil {
		return err
	}
	if !room.transition(multiLivePhaseMusicDecided) {
		_ = h.abortMatchRecord(ctx, matchID, "room_bind_conflict")
		return magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive room could not bind the selected music.",
		)
	}
	room.activeMatchID = matchID
	room.selectedMusicID = selectedMusicID
	if room.allDifficultySelected() && room.canTransition(multiLivePhaseWaitingForGameReady) {
		room.transition(multiLivePhaseWaitingForGameReady)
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

func (h *MultiLiveHub) selectStampAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	var stampID int64
	if err := ctx.DecodeArgs(&stampID); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SelectStampAsync args: %v", err))
	}
	if stampID <= 0 {
		return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, "The MultiLive stamp is invalid.")
	}

	h.mu.RLock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err == nil {
		err = requireOperation(room, multiLiveOperationSelectStamp, "SelectStampAsync")
	}
	h.mu.RUnlock()
	if err != nil {
		return nil, err
	}

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectStamp, memberID, stampID)
	}
	return nil, nil
}

func (h *MultiLiveHub) selectDifficultyAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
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
		return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, "The selected MultiLive difficulty is invalid.")
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationSelectDifficulty, "SelectDifficultyAsync"); err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive match has not been created.",
		)
	}

	member.user.Difficulty = difficulty
	member.user.IsAFK = isAFK
	member.user.Status = protocol.MultiLiveUserStatus_SelectedDifficulty
	member.hasSelectedDifficulty = true
	if err := h.updateMatchMemberDifficulty(
		ctx.Context(),
		room.activeMatchID,
		memberID,
		difficulty,
		isAFK,
	); err != nil {
		return nil, err
	}

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectDifficulty, memberID, difficulty)
	}
	if room.allDifficultySelected() &&
		(room.phase == multiLivePhaseMusicDecided || room.phase == multiLivePhaseWaitingForGameReady) {
		if !room.transition(multiLivePhaseBeforeGameCalculate) {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The MultiLive room could not enter game calculation.",
			)
		}
		if !room.goGameNotified {
			if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
				_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnGoGame)
			}
			room.goGameNotified = true
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) fetchUsersAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	return h.fetchUsersResultLocked(room, memberID), nil
}

func (h *MultiLiveHub) fetchUsersResultLocked(
	room *multiLiveRoom,
	currentMemberID int32,
) *protocol.MultiLiveFetchUsersResult {
	users := make([]*protocol.MultiLiveUser, 0, len(room.members))
	for _, memberID := range room.memberIDs() {
		users = append(users, cloneMultiLiveUser(room.members[memberID].user))
	}
	applyMultiMemberClearLampBonuses(users)
	canOpen := currentMemberID == room.hostMemberID &&
		(room.phase == multiLivePhaseRecruiting || room.phase == multiLivePhaseMemberDeciding) &&
		len(room.members) > 0 &&
		(room.isPrivate || room.allReady())
	return &protocol.MultiLiveFetchUsersResult{
		HostMemberId: room.hostMemberID,
		Users:        users,
		CanOpenHall:  canOpen,
	}
}

func (h *MultiLiveHub) readyGameAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationReadyGame, "ReadyGameAsync"); err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 || room.selectedMusicID <= 0 {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive match has not been created.",
		)
	}
	if !member.hasSelectedDifficulty {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive difficulty must be selected before ReadyGame.",
		)
	}
	expected := room.memberIDs()
	if !room.barrierComplete(multiLiveBarrierBeforeGameCalculate, expected) {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"BeforeGameCalculate has not completed for all MultiLive members.",
		)
	}

	member.user.Status = protocol.MultiLiveUserStatus_ReadyGame
	barrier := room.arriveBarrier(multiLiveBarrierReadyGame, memberID, expected)
	if barrier.complete {
		if err := h.startMatchRecord(ctx.Context(), room.activeMatchID); err != nil {
			return nil, err
		}
		if room.phase != multiLivePhasePlaying && !room.transition(multiLivePhasePlaying) {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The MultiLive room could not enter the Playing phase.",
			)
		}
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
	return nil, nil
}

func (h *MultiLiveHub) beforeGameCalculateAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationBeforeGameCalculate, "BeforeGameCalculateAsync"); err != nil {
		return nil, err
	}

	member.user.Status = protocol.MultiLiveUserStatus_BeforeGameCalculate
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
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationStartGame, "StartGameAsync"); err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive match has not been created.",
		)
	}
	expected := room.memberIDs()
	if !room.barrierComplete(multiLiveBarrierBeforeGameCalculate, expected) {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"BeforeGameCalculate has not completed for all MultiLive members.",
		)
	}

	barrier := room.arriveBarrier(multiLiveBarrierStartGame, memberID, expected)
	if barrier.complete {
		if err := h.startMatchRecord(ctx.Context(), room.activeMatchID); err != nil {
			return nil, err
		}
		if room.phase != multiLivePhasePlaying && !room.transition(multiLivePhasePlaying) {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The MultiLive room could not enter the Playing phase.",
			)
		}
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
	return nil, nil
}

func (h *MultiLiveHub) syncInGameStatusAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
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
		return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, "The MultiLive in-game status is invalid.")
	}

	h.mu.RLock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err == nil {
		err = requireOperation(room, multiLiveOperationSyncInGameStatus, "SyncInGameStatusAsync")
	}
	h.mu.RUnlock()
	if err != nil {
		return nil, err
	}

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
	hallID, memberID, err := h.requireRoom(ctx)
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
	if score < 0 || maxCombo < 0 || !validClearLamp(clearLamp) || timingCounts == nil {
		return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, "The MultiLive game result is invalid.")
	}
	normalizedTimingCounts := make(map[protocol.TimingTypes]int, len(timingCounts))
	for timingType, count := range timingCounts {
		if !validTimingType(timingType) || count < 0 {
			return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, "The MultiLive timing counts are invalid.")
		}
		normalizedTimingCounts[timingType] = count
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationExitGame, "ExitGameAsync"); err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive match has not been created.",
		)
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
		return nil, err
	}

	member.user.Score = score
	member.user.ClearLamp = clearLamp
	member.user.IsExitGame = true
	member.user.Status = protocol.MultiLiveUserStatus_ExitGame
	member.resultSubmitted = true
	member.maxCombo = maxCombo
	member.timingCounts = normalizedTimingCounts

	if room.phase == multiLivePhasePlaying && !room.transition(multiLivePhaseCollectingResults) {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive room could not begin collecting results.",
		)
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

	submitted := make([]*multiLiveMember, 0, len(expected))
	for _, memberID := range expected {
		member := room.members[memberID]
		if member.resultSubmitted {
			submitted = append(submitted, member)
		}
	}
	if len(submitted) == 0 {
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
		return magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive result phase could not be completed.",
		)
	}

	fetchUsers := h.fetchUsersResultLocked(room, 0)
	group := h.hub.Groups().Get(roomGroupName(room.hallID))
	if room.goal != nil {
		var actual int64
		switch room.goal.goalType {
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
				TeamChallengeMasterId: room.goal.masterID,
				GoalValue:             room.goal.value,
			},
			IsCleared:       actual >= room.goal.value,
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

func (h *MultiLiveHub) entryFinalResultAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationEnterFinalResult, "EntryFinalResultAsync"); err != nil {
		return nil, err
	}
	if room.activeMatchID <= 0 {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive match has not been created.",
		)
	}
	expected := room.memberIDs()
	if room.phase == multiLivePhaseCollectingResults &&
		room.barrierComplete(multiLiveBarrierExitGame, expected) {
		if err := h.completeGameResultsLocked(ctx.Context(), room); err != nil {
			return nil, err
		}
	}
	if !room.barrierComplete(multiLiveBarrierExitGame, expected) {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"Not all MultiLive members have exited the game.",
		)
	}
	if err := h.markFinalResultEntered(ctx.Context(), room.activeMatchID, memberID); err != nil {
		return nil, err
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
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}

	idempotent := room.phase == multiLivePhaseRecruiting &&
		room.activeMatchID == 0 &&
		room.roundNumber > 1
	if idempotent {
		previousKey := multiLiveBarrierKey{
			round: room.roundNumber - 1,
			stage: multiLiveBarrierContinuePlay,
		}
		previous := room.barriers[previousKey]
		if previous == nil {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The MultiLive room is not waiting for this member to continue.",
			)
		}
		if _, exists := previous.expected[memberID]; !exists {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The MultiLive room is not waiting for this member to continue.",
			)
		}
		finalResult := room.barriers[multiLiveBarrierKey{
			round: room.roundNumber - 1,
			stage: multiLiveBarrierFinalResult,
		}]
		if finalResult == nil {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The MultiLive member has not entered the final result.",
			)
		}
		if _, expected := finalResult.expected[memberID]; !expected {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The MultiLive member has not entered the final result.",
			)
		}
		if _, arrived := finalResult.arrived[memberID]; !arrived {
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The MultiLive member has not entered the final result.",
			)
		}
		return h.joinResult(room, memberID), nil
	}
	if err := requireOperation(room, multiLiveOperationContinuePlay, "ContinuePlayAsync"); err != nil {
		return nil, err
	}

	finalState := room.barrier(multiLiveBarrierFinalResult)
	if finalState == nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive member has not entered the final result.",
		)
	}
	if _, expected := finalState.expected[memberID]; !expected {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive member has not entered the final result.",
		)
	}
	if _, arrived := finalState.arrived[memberID]; !arrived {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive member has not entered the final result.",
		)
	}
	expected := make([]int32, 0, len(finalState.expected))
	for id := range finalState.expected {
		expected = append(expected, id)
	}
	sort.Slice(expected, func(i, j int) bool { return expected[i] < expected[j] })
	continueBarrier := room.arriveBarrier(multiLiveBarrierContinuePlay, memberID, expected)
	if room.phase == multiLivePhaseFinalResult && !room.transition(multiLivePhaseContinuing) {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive room could not continue.",
		)
	}
	if continueBarrier.complete {
		if err := h.completeContinueLocked(room); err != nil {
			return nil, err
		}
		return h.joinResult(room, memberID), nil
	}

	member.user.Status = protocol.MultiLiveUserStatus_Joined
	member.user.IsExitGame = false
	member.user.IsReadyDecideMember = false
	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil && member.connID != "" {
		_ = group.BroadcastExcept(
			[]string{member.connID},
			protocol.IMultiLiveHubReceiver_OnJoin,
			cloneMultiLiveUser(member.user),
		)
	}
	return h.joinResult(room, memberID), nil
}

func (h *MultiLiveHub) completeContinueLocked(room *multiLiveRoom) error {
	for memberID, member := range room.members {
		if member.user.Status == protocol.MultiLiveUserStatus_Disconnected {
			delete(room.members, memberID)
			room.removeMemberFromBarriers(memberID)
		}
	}
	room.failoverHost()
	if len(room.members) == 0 {
		h.deleteRoomLocked(room)
		return magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive room no longer has members to continue.",
		)
	}
	if !room.isPrivate {
		if room.keyCode > 0 {
			delete(h.byKey, room.keyCode)
		}
		room.isPrivate = true
		room.isOpenToPublic = false
		room.keyCode = newKeyCode()
		h.byKey[room.keyCode] = room.hallID
	}
	room.resetForContinue()

	group := h.hub.Groups().Get(roomGroupName(room.hallID))
	for _, memberID := range room.memberIDs() {
		member := room.members[memberID]
		if group != nil && member.connID != "" {
			_ = group.BroadcastExcept(
				[]string{member.connID},
				protocol.IMultiLiveHubReceiver_OnJoin,
				cloneMultiLiveUser(member.user),
			)
		}
	}
	expected := room.memberIDs()
	room.synchronizeBarrier(multiLiveBarrierDecideMember, expected)
	for _, memberID := range expected {
		member := room.members[memberID]
		member.user.IsReadyDecideMember = true
		room.arriveBarrier(multiLiveBarrierDecideMember, memberID, expected)
		if group != nil {
			_ = group.Broadcast(
				protocol.IMultiLiveHubReceiver_OnReadyDecideMember,
				memberID,
				true,
			)
		}
	}
	return nil
}

func (h *MultiLiveHub) selectGoalDifficultyForTeamChallengeAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	var difficulty protocol.TeamChallengeDifficultyTypes
	if err := ctx.DecodeArgs(&difficulty); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SelectGoalDifficultyForTeamChallengeAsync args: %v", err))
	}
	if !validTeamChallengeDifficulty(difficulty) {
		return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, "The TeamChallenge goal difficulty is invalid.")
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireHost(room, memberID, "SelectGoalDifficultyForTeamChallengeAsync"); err != nil {
		return nil, err
	}
	if room.hallType != protocol.MultiLiveHallType_TeamChallenge {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"A TeamChallenge MultiLive room is required.",
		)
	}
	if err := requireOperation(room, multiLiveOperationSelectTeamChallengeGoal, "SelectGoalDifficultyForTeamChallengeAsync"); err != nil {
		return nil, err
	}
	if room.activeMatchID > 0 {
		return nil, nil
	}

	goal, err := h.lotTeamChallengeGoal(difficulty)
	if err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, err.Error())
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
		_ = h.abortMatchRecord(ctx.Context(), matchID, "team_challenge_result_init_failed")
		return nil, err
	}
	if !room.transition(multiLivePhaseMusicDecided) {
		_ = h.abortMatchRecord(ctx.Context(), matchID, "team_challenge_room_bind_conflict")
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The TeamChallenge match could not be bound.",
		)
	}
	room.activeMatchID = matchID
	room.selectedMusicID = goal.musicID
	room.goal = goal
	room.goalDifficulty = difficulty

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
	hallID, memberID, err := h.requireRoom(ctx)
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
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The TeamChallenge party selection is invalid.",
		)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, err
	}
	if err := requireOperation(room, multiLiveOperationSelectTeamChallengeParty, "SelectMusicDifficultyAndPartyForTeamChallengeAsync"); err != nil {
		return nil, err
	}
	if room.hallType != protocol.MultiLiveHallType_TeamChallenge || room.activeMatchID <= 0 {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"An active TeamChallenge MultiLive match is required.",
		)
	}

	member.user.Difficulty = payload.Difficulty
	member.user.LeaderCharacter = cloneMultiLiveCharacter(payload.MultiLiveCharacter)
	member.user.SelectedMusicId = room.selectedMusicID
	member.user.Status = protocol.MultiLiveUserStatus_SelectedDifficulty
	member.hasSelectedMusic = true
	member.hasSelectedDifficulty = true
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
			return nil, magicgonion.NewReturnStatusError(
				codes.FailedPrecondition,
				"The TeamChallenge room could not enter game calculation.",
			)
		}
		if !room.goGameNotified {
			if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
				_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnGoGame)
			}
			room.goGameNotified = true
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) onDisconnected(conn *magicgonion.Connection) {
	hallID, memberID, ok := getRoomMembership(conn)
	if !ok {
		return
	}

	ctx := context.Background()
	group := h.hub.Groups().Get(roomGroupName(hallID))
	h.mu.Lock()
	room, exists := h.rooms[hallID]
	if !exists {
		h.mu.Unlock()
		return
	}
	member, exists := room.members[memberID]
	if !exists {
		h.mu.Unlock()
		return
	}

	retainMember := room.activeMatchID > 0 &&
		(room.phase == multiLivePhasePlaying || room.phase == multiLivePhaseCollectingResults)
	if retainMember {
		member.connID = ""
		member.user.Status = protocol.MultiLiveUserStatus_Disconnected
		member.user.IsExitGame = true
		member.user.IsAFK = true
		if err := h.markMatchMemberDisconnected(ctx, room.activeMatchID, memberID); err != nil {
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
			if err := h.abortMatchRecord(ctx, room.activeMatchID, "all_members_disconnected"); err != nil {
				h.logError("MultiLiveHub abort disconnected match failed", room, err)
			}
			h.deleteRoomLocked(room)
			h.mu.Unlock()
			return
		}
		if room.phase == multiLivePhasePlaying {
			room.transition(multiLivePhaseCollectingResults)
		}
		expected := room.memberIDs()
		exitBarrier := room.arriveBarrier(multiLiveBarrierExitGame, memberID, expected)
		room.arriveBarrier(multiLiveBarrierFinalResult, memberID, expected)
		room.arriveBarrier(multiLiveBarrierContinuePlay, memberID, expected)
		if group != nil {
			_ = group.Broadcast(
				protocol.IMultiLiveHubReceiver_OnExitGameAnyOne,
				len(exitBarrier.expected),
				len(exitBarrier.arrived),
			)
		}
		if exitBarrier.complete {
			if err := h.completeGameResultsLocked(ctx, room); err != nil {
				h.logError("MultiLiveHub complete results after disconnect failed", room, err)
			}
		}
		h.mu.Unlock()
		return
	}

	delete(room.members, memberID)
	room.removeMemberFromBarriers(memberID)
	room.failoverHost()
	if len(room.members) == 0 {
		if room.activeMatchID > 0 {
			if err := h.abortMatchRecord(ctx, room.activeMatchID, "room_destroyed_after_disconnect"); err != nil {
				h.logError("MultiLiveHub abort match after room destruction failed", room, err)
			}
		}
		h.deleteRoomLocked(room)
		h.mu.Unlock()
		return
	}
	if room.activeMatchID > 0 {
		if err := h.markMatchMemberDisconnected(ctx, room.activeMatchID, memberID); err != nil {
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
			if err := h.completeContinueLocked(room); err != nil {
				h.logError("MultiLiveHub complete continuation after disconnect failed", room, err)
			}
		}
	}
	room.synchronizeBarrier(multiLiveBarrierDecideMember, room.memberIDs())
	if err := h.advanceLoadingAfterDepartureLocked(ctx, room); err != nil {
		h.logError("MultiLiveHub advance loading after departure failed", room, err)
	}
	h.tryStartAutomaticLocked(room)
	if room.phase == multiLivePhaseMusicSelecting && room.allMusicSelected() {
		if err := h.rollMusicLocked(ctx, room); err != nil {
			h.logError("MultiLiveHub roll music after disconnect failed", room, err)
		}
	}
	if room.phase == multiLivePhaseCollectingResults &&
		room.barrierComplete(multiLiveBarrierExitGame, room.memberIDs()) {
		if err := h.completeGameResultsLocked(ctx, room); err != nil {
			h.logError("MultiLiveHub complete results after departure failed", room, err)
		}
	}
	if room.activeMatchID > 0 &&
		room.phase == multiLivePhaseFinalResult &&
		room.barrierComplete(multiLiveBarrierFinalResult, room.memberIDs()) {
		if err := h.completeMatchRecord(ctx, room.activeMatchID); err != nil {
			h.logError("MultiLiveHub complete match after departure failed", room, err)
		}
	}
	h.mu.Unlock()

	if group != nil {
		_ = group.BroadcastExceptSelf(
			conn,
			protocol.IMultiLiveHubReceiver_OnLeaveAnyOne,
			memberID,
		)
	}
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
		return err
	}
	if room.phase != multiLivePhasePlaying && !room.transition(multiLivePhasePlaying) {
		return magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"The MultiLive room could not enter the Playing phase.",
		)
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

func (h *MultiLiveHub) deleteRoomLocked(room *multiLiveRoom) {
	delete(h.rooms, room.hallID)
	if room.keyCode > 0 {
		delete(h.byKey, room.keyCode)
	}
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
