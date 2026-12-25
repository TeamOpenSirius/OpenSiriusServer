package realtime

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/big"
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
	maxRoomMembers           = 5
)

type multiLiveRoom struct {
	hallID              string
	hallType            protocol.MultiLiveHallType
	liveSettingMasterID int64
	isPrivate           bool
	keyCode             int32
	hostMemberID        int32
	nextMemberID        int32
	members             map[int32]*multiLiveMember
	selectedMusicID     int64
	goalDifficulty      protocol.MusicDifficulties
}

type multiLiveMember struct {
	connID string
	user   *protocol.MultiLiveUser
}

// MultiLiveHub implements MagicOnion IMultiLiveHub over MagicGonion.
type MultiLiveHub struct {
	svc *service.Container
	hub *magicgonion.HubBuilder

	mu      sync.RWMutex
	rooms   map[string]*multiLiveRoom
	byKey   map[int32]string
	nextKey atomic.Int32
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

func (h *MultiLiveHub) onDisconnected(conn *magicgonion.Connection) {
	hallID, memberID, ok := getRoomMembership(conn)
	if !ok {
		return
	}

	h.mu.Lock()
	room, exists := h.rooms[hallID]
	if !exists {
		h.mu.Unlock()
		return
	}
	delete(room.members, memberID)
	if len(room.members) == 0 {
		delete(h.rooms, hallID)
		if room.keyCode > 0 {
			delete(h.byKey, room.keyCode)
		}
		h.mu.Unlock()
		return
	}
	if room.hostMemberID == memberID {
		for id := range room.members {
			room.hostMemberID = id
			break
		}
	}
	h.mu.Unlock()

	if group := h.hub.Groups().Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnLeaveAnyOne, memberID)
	}
}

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
		LeaderCharacter:      &leaderCharacter,
		UserNamePlateColorId: userNamePlateColorID,
		HashUserId:           ctx.Conn.ContextID(),
	}

	room := &multiLiveRoom{
		hallID:              hallID,
		hallType:            hallType,
		liveSettingMasterID: liveSettingMasterID,
		isPrivate:           true,
		keyCode:             keyCode,
		hostMemberID:        memberID,
		nextMemberID:        memberID,
		members: map[int32]*multiLiveMember{
			memberID: {connID: ctx.Conn.ContextID(), user: user},
		},
	}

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

func (h *MultiLiveHub) joinRoom(ctx *magicgonion.HubContext, room *multiLiveRoom, userName string, userNamePlateColorID int64, leaderCharacter *protocol.MultiLiveCharacter) *protocol.MultiLiveJoinResult {
	if len(room.members) >= maxRoomMembers {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_ReachedMaxMember,
		}
	}
	room.nextMemberID++
	memberID := room.nextMemberID
	user := &protocol.MultiLiveUser{
		MemberId:             memberID,
		UserName:             userName,
		Status:               protocol.MultiLiveUserStatus_Joined,
		LeaderCharacter:      leaderCharacter,
		UserNamePlateColorId: userNamePlateColorID,
		HashUserId:           ctx.Conn.ContextID(),
	}
	room.members[memberID] = &multiLiveMember{connID: ctx.Conn.ContextID(), user: user}

	ctx.Conn.SetItem(connKeyMultiLiveHallID, room.hallID)
	ctx.Conn.SetItem(connKeyMultiLiveMemberID, memberID)
	group := ctx.Groups.Add(roomGroupName(room.hallID), ctx.Conn)
	_ = group.BroadcastExceptSelf(ctx.Conn, protocol.IMultiLiveHubReceiver_OnJoin, user)
	_ = group.BroadcastToSelf(ctx.Conn, protocol.IMultiLiveHubReceiver_OnJoinedRoom)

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
	room, ok := h.rooms[hallID]
	if !ok {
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
	hallID, ok := h.byKey[keyCode]
	if !ok {
		return &protocol.MultiLiveJoinResult{ErrorCode: protocol.MultiLiveJoinErrorCodes_NotFoundHall}, nil
	}
	room, ok := h.rooms[hallID]
	if !ok {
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
	for _, room := range h.rooms {
		if !room.isPrivate && room.liveSettingMasterID == liveSettingMasterID && len(room.members) < maxRoomMembers {
			return h.joinRoom(ctx, room, userName, userNamePlateColorID, &leaderCharacter), nil
		}
	}

	hallID := newHallID()
	memberID := int32(1)
	user := &protocol.MultiLiveUser{
		MemberId:             memberID,
		UserName:             userName,
		Status:               protocol.MultiLiveUserStatus_Joined,
		LeaderCharacter:      &leaderCharacter,
		UserNamePlateColorId: userNamePlateColorID,
		HashUserId:           ctx.Conn.ContextID(),
	}
	room := &multiLiveRoom{
		hallID:              hallID,
		hallType:            protocol.MultiLiveHallType_Sirius,
		liveSettingMasterID: liveSettingMasterID,
		isPrivate:           false,
		hostMemberID:        memberID,
		nextMemberID:        memberID,
		members: map[int32]*multiLiveMember{
			memberID: {connID: ctx.Conn.ContextID(), user: user},
		},
	}
	h.rooms[hallID] = room
	ctx.Conn.SetItem(connKeyMultiLiveHallID, hallID)
	ctx.Conn.SetItem(connKeyMultiLiveMemberID, memberID)
	group := ctx.Groups.Add(roomGroupName(hallID), ctx.Conn)
	_ = group.BroadcastToSelf(ctx.Conn, protocol.IMultiLiveHubReceiver_OnJoinedRoom)

	return &protocol.MultiLiveJoinResult{
		ErrorCode:           protocol.MultiLiveJoinErrorCodes_None,
		HallId:              hallID,
		MemberId:            memberID,
		LiveSettingMasterId: liveSettingMasterID,
	}, nil
}

func (h *MultiLiveHub) openPrivateRoomAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	room, ok := h.rooms[hallID]
	if !ok {
		h.mu.Unlock()
		return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, "The MultiLive room no longer exists.")
	}
	if room.hostMemberID != memberID {
		h.mu.Unlock()
		return nil, magicgonion.NewReturnStatusError(codes.PermissionDenied, "Only the room host may open the private room.")
	}
	room.isPrivate = false
	h.mu.Unlock()
	return nil, nil
}

func (h *MultiLiveHub) notifyCircleMemberAsync(ctx *magicgonion.HubContext) (any, error) {
	if _, _, err := h.requireRoom(ctx); err != nil {
		return nil, err
	}
	return nil, nil
}

func (h *MultiLiveHub) notifyFriendsAsync(ctx *magicgonion.HubContext) (any, error) {
	if _, _, err := h.requireRoom(ctx); err != nil {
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
	_ = ctx.DecodeArgs(&isReady)

	h.mu.Lock()
	if room, ok := h.rooms[hallID]; ok {
		if m, exists := room.members[memberID]; exists {
			m.user.IsReadyDecideMember = isReady
		}
	}
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.BroadcastExceptSelf(ctx.Conn, protocol.IMultiLiveHubReceiver_OnReadyDecideMember, memberID, isReady)
	}
	return nil, nil
}

func (h *MultiLiveHub) decideMemberAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, _, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}
	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnCountDownDecideMember)
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnReadyGroup)
	}
	return nil, nil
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

	h.mu.Lock()
	if room, ok := h.rooms[hallID]; ok {
		if m, exists := room.members[memberID]; exists {
			m.user.SelectedMusicId = musicID
			m.user.IsRandomMusic = isRandom
			m.user.IsAFK = isAFK
			m.user.Status = protocol.MultiLiveUserStatus_SelectedMusic
		}
		room.selectedMusicID = musicID
	}
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectMusic, memberID, musicID, isRandom)
	}
	return nil, nil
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

	allSelected := false
	h.mu.Lock()
	if room, ok := h.rooms[hallID]; ok {
		if m, exists := room.members[memberID]; exists {
			m.user.Difficulty = difficulty
			m.user.IsAFK = isAFK
			m.user.Status = protocol.MultiLiveUserStatus_SelectedDifficulty
		}
		allSelected = len(room.members) > 0
		for _, m := range room.members {
			if m.user.Status < protocol.MultiLiveUserStatus_SelectedDifficulty {
				allSelected = false
				break
			}
		}
	}
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectDifficulty, memberID, difficulty)
		if allSelected {
			_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnGoGame)
		}
	}
	return nil, nil
}

func (h *MultiLiveHub) fetchUsersAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, _, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.RLock()
	room, ok := h.rooms[hallID]
	if !ok {
		h.mu.RUnlock()
		return nil, magicgonion.NewReturnStatusError(codes.FailedPrecondition, "The MultiLive room no longer exists.")
	}
	users := make([]*protocol.MultiLiveUser, 0, len(room.members))
	for _, m := range room.members {
		users = append(users, m.user)
	}
	hostID := room.hostMemberID
	canOpen := room.isPrivate
	h.mu.RUnlock()

	return &protocol.MultiLiveFetchUsersResult{
		HostMemberId: hostID,
		Users:        users,
		CanOpenHall:  canOpen,
	}, nil
}

func (h *MultiLiveHub) readyGameAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	allReady := false
	h.mu.Lock()
	if room, ok := h.rooms[hallID]; ok {
		if m, exists := room.members[memberID]; exists {
			m.user.Status = protocol.MultiLiveUserStatus_ReadyGame
		}
		allReady = len(room.members) > 0
		for _, m := range room.members {
			if m.user.Status < protocol.MultiLiveUserStatus_ReadyGame {
				allReady = false
				break
			}
		}
	}
	h.mu.Unlock()

	if allReady {
		if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
			_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnPlayGame)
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
	if room, ok := h.rooms[hallID]; ok {
		if m, exists := room.members[memberID]; exists {
			m.user.Status = protocol.MultiLiveUserStatus_BeforeGameCalculate
		}
	}
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnBeforeGameCalculate)
	}
	return nil, nil
}

func (h *MultiLiveHub) syncInGameStatusAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	var score int64
	_ = ctx.DecodeArgs(&score)

	h.mu.Lock()
	if room, ok := h.rooms[hallID]; ok {
		if m, exists := room.members[memberID]; exists {
			m.user.Score = score
		}
	}
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSyncInGameStatus, memberID, score)
	}
	return nil, nil
}

func (h *MultiLiveHub) entryFinalResultAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	var score int64
	_ = ctx.DecodeArgs(&score)

	h.mu.Lock()
	if room, ok := h.rooms[hallID]; ok {
		if m, exists := room.members[memberID]; exists {
			m.user.Score = score
		}
	}
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSyncGameResult, memberID, score)
	}
	return nil, nil
}

func (h *MultiLiveHub) exitGameAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	if room, ok := h.rooms[hallID]; ok {
		if m, exists := room.members[memberID]; exists {
			m.user.IsExitGame = true
			m.user.Status = protocol.MultiLiveUserStatus_ExitGame
		}
	}
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnExitGameAnyOne, memberID)
	}
	return nil, nil
}

func (h *MultiLiveHub) continuePlayAsync(ctx *magicgonion.HubContext) (any, error) {
	if _, _, err := h.requireRoom(ctx); err != nil {
		return nil, err
	}
	return nil, nil
}

func (h *MultiLiveHub) startGameAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, _, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}
	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnPlayGame)
	}
	return nil, nil
}

func (h *MultiLiveHub) selectGoalDifficultyForTeamChallengeAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, _, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	var difficulty protocol.MusicDifficulties
	if err := ctx.DecodeArgs(&difficulty); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid SelectGoalDifficultyForTeamChallengeAsync args: %v", err))
	}

	h.mu.Lock()
	if room, ok := h.rooms[hallID]; ok {
		room.goalDifficulty = difficulty
	}
	h.mu.Unlock()

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnStartSessionForTeamChallenge)
	}
	return nil, nil
}

func (h *MultiLiveHub) selectMusicDifficultyAndPartyForTeamChallengeAsync(ctx *magicgonion.HubContext) (any, error) {
	hallID, memberID, err := h.requireRoom(ctx)
	if err != nil {
		return nil, err
	}

	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.Broadcast(protocol.IMultiLiveHubReceiver_OnSelectDifficultyAndPartyForTeamChallenge, memberID)
	}
	return nil, nil
}
