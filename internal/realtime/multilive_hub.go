package realtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
)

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
	svc *service.Container
	hub *magicgonion.HubBuilder

	mu          sync.RWMutex
	rooms       map[string]*multiLiveRoom
	byKey       map[int32]string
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

func roomGroupName(hallID string) string {
	return "multilive:" + hallID
}

func createHallIDWithPrefix(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	hexPart := strings.ToUpper(hex.EncodeToString(b[:]))[:12]
	return prefix + hexPart
}

func (h *MultiLiveHub) newKeyCodeLocked() int32 {
	for attempt := 0; attempt < 32; attempt++ {
		var b [4]byte
		_, _ = rand.Read(b[:])
		n := int32(b[0])<<16 | int32(b[1])<<8 | int32(b[2])
		keyCode := 10000000 + n%90000000
		if _, exists := h.byKey[keyCode]; !exists {
			return keyCode
		}
	}
	return 10000000 + int32(h.nowMillis()%90000000)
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

func (h *MultiLiveHub) createPrivateHallAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, err := h.authenticate(ctx, true)
	if err != nil {
		return nil, err
	}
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

	if until, restricted, rerr := h.activeMultiLiveRestriction(ctx.Context(), principal.AccountID); rerr == nil && restricted {
		return &protocol.MultiLiveCreatePrivateHallResult{
			IsSucceeded:           false,
			HallId:                "",
			RestrictionFinishedAt: &until,
		}, nil
	}
	if strings.TrimSpace(userName) == "" {
		userName = principal.DisplayName
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.removeExistingMembershipForConnLocked(ctx, ctx.Conn.ContextID(), principal.AccountID)

	hallID := createHallIDWithPrefix("P")
	for {
		if _, exists := h.rooms[hallID]; !exists {
			break
		}
		hallID = createHallIDWithPrefix("P")
	}
	keyCode := h.newKeyCodeLocked()
	memberID := int32(1)
	hashUserID := principal.HashUserID
	if hashUserID == "" {
		hashUserID = ctx.Conn.ContextID()
	}
	user := &protocol.MultiLiveUser{
		MemberId:             memberID,
		UserName:             userName,
		Status:               protocol.MultiLiveUserStatus_Joined,
		LeaderCharacter:      cloneMultiLiveCharacter(&leaderCharacter),
		UserNamePlateColorId: userNamePlateColorID,
		HashUserId:           hashUserID,
		Difficulty:           protocol.MusicDifficulties_None,
		ClearLamp:            protocol.ClearLamps_None,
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
		connID:    ctx.Conn.ContextID(),
		accountID: principal.AccountID,
		user:      user,
	}
	expected := room.memberIDs()
	room.synchronizeBarrier(multiLiveBarrierDecideMember, expected)
	room.arriveBarrier(multiLiveBarrierDecideMember, memberID, expected)

	h.rooms[hallID] = room
	h.byKey[keyCode] = hallID

	ctx.Conn.SetItem(connKeyMultiLiveHallID, hallID)
	ctx.Conn.SetItem(connKeyMultiLiveMemberID, memberID)
	ctx.Groups.Add(roomGroupName(hallID), ctx.Conn)
	if err := registerRealtimePresence(ctx.Context(), h.svc, ctx.Conn.ContextID(), principal.AccountID, realtimeHubKindMultiLive); err != nil {
		h.logError("MultiLiveHub presence registration failed", room, err)
	}

	return &protocol.MultiLiveCreatePrivateHallResult{
		IsSucceeded:        true,
		HallId:             hallID,
		MemberId:           memberID,
		PrivateHallKeyCode: keyCode,
	}, nil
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

func (h *MultiLiveHub) joinRoom(
	ctx *magicgonion.HubContext,
	principal *realtimeSessionPrincipal,
	room *multiLiveRoom,
	userName string,
	userNamePlateColorID int64,
	leaderCharacter *protocol.MultiLiveCharacter,
) *protocol.MultiLiveJoinResult {
	if !room.canExecute(multiLiveOperationJoin) {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_RoomClosed,
			HallId:    "",
		}
	}

	for memberID, existing := range room.members {
		if existing.accountID > 0 && existing.accountID == principal.AccountID {
			h.rebindMemberLocked(ctx, room, memberID, existing, principal)
			return h.joinResult(room, memberID)
		}
	}

	if len(room.members) >= maxRoomMembers {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_ReachedMaxMember,
			HallId:    "",
		}
	}

	h.removeExistingMembershipForConnLocked(ctx, ctx.Conn.ContextID(), principal.AccountID)
	if strings.TrimSpace(userName) == "" {
		userName = principal.DisplayName
	}
	hashUserID := principal.HashUserID
	if hashUserID == "" {
		hashUserID = ctx.Conn.ContextID()
	}
	memberID := room.allocateMemberID()
	if memberID == 0 {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_ReachedMaxMember,
			HallId:    "",
		}
	}
	user := &protocol.MultiLiveUser{
		MemberId:             memberID,
		UserName:             userName,
		Status:               protocol.MultiLiveUserStatus_Joined,
		LeaderCharacter:      cloneMultiLiveCharacter(leaderCharacter),
		UserNamePlateColorId: userNamePlateColorID,
		HashUserId:           hashUserID,
		Difficulty:           protocol.MusicDifficulties_None,
		ClearLamp:            protocol.ClearLamps_None,
	}
	member := &multiLiveMember{
		connID:    ctx.Conn.ContextID(),
		accountID: principal.AccountID,
		user:      user,
	}
	room.members[memberID] = member
	if room.hostMemberID == 0 {
		room.hostMemberID = memberID
	}
	h.touchRoomAndMember(room)
	room.synchronizeBarrier(multiLiveBarrierDecideMember, room.memberIDs())

	ctx.Conn.SetItem(connKeyMultiLiveHallID, room.hallID)
	ctx.Conn.SetItem(connKeyMultiLiveMemberID, memberID)
	group := ctx.Groups.Add(roomGroupName(room.hallID), ctx.Conn)
	_ = group.BroadcastExceptSelf(ctx.Conn, protocol.IMultiLiveHubReceiver_OnJoin, cloneMultiLiveUser(user))
	if err := registerRealtimePresence(ctx.Context(), h.svc, ctx.Conn.ContextID(), principal.AccountID, realtimeHubKindMultiLive); err != nil {
		h.logError("MultiLiveHub presence registration failed", room, err)
	}

	h.tryStartAutomaticLocked(room)
	return h.joinResult(room, memberID)
}

func (h *MultiLiveHub) rebindMemberLocked(
	ctx *magicgonion.HubContext,
	room *multiLiveRoom,
	memberID int32,
	member *multiLiveMember,
	principal *realtimeSessionPrincipal,
) {
	member.connID = ctx.Conn.ContextID()
	member.accountID = principal.AccountID
	h.touchRoomAndMember(room)
	ctx.Conn.SetItem(connKeyMultiLiveHallID, room.hallID)
	ctx.Conn.SetItem(connKeyMultiLiveMemberID, memberID)
	ctx.Groups.Add(roomGroupName(room.hallID), ctx.Conn)
}

func (h *MultiLiveHub) restrictedJoinResult(ctx *magicgonion.HubContext, accountID int64) *protocol.MultiLiveJoinResult {
	until, restricted, err := h.activeMultiLiveRestriction(ctx.Context(), accountID)
	if err == nil && restricted {
		return &protocol.MultiLiveJoinResult{
			ErrorCode:             protocol.MultiLiveJoinErrorCodes_Restricting,
			HallId:                "",
			RestrictionFinishedAt: &until,
		}
	}
	return nil
}

func (h *MultiLiveHub) joinPrivateHallFromInviteAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, err := h.authenticate(ctx, true)
	if err != nil {
		return nil, err
	}
	var (
		hallID               string
		userName             string
		userNamePlateColorID int64
		leaderCharacter      protocol.MultiLiveCharacter
	)
	if err := ctx.DecodeArgs(&hallID, &userName, &userNamePlateColorID, &leaderCharacter); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid JoinPrivateHallFromInviteAsync args: %v", err))
	}
	if restricted := h.restrictedJoinResult(ctx, principal.AccountID); restricted != nil {
		return restricted, nil
	}
	if hasPending, herr := h.hasPendingInvitation(ctx.Context(), hallID, principal.AccountID); herr == nil && !hasPending {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_NotFoundHall,
			HallId:    "",
		}, nil
	}

	h.mu.Lock()
	room, exists := h.rooms[hallID]
	if !exists {
		h.mu.Unlock()
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_NotFoundHall,
			HallId:    "",
		}, nil
	}
	result := h.joinRoom(ctx, principal, room, userName, userNamePlateColorID, &leaderCharacter)
	h.mu.Unlock()

	if result.ErrorCode == protocol.MultiLiveJoinErrorCodes_None {
		h.acceptPendingInvitationsForHall(ctx.Context(), hallID, principal.AccountID)
	}
	return result, nil
}

func (h *MultiLiveHub) joinPrivateHallWithKeyCodeAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, err := h.authenticate(ctx, true)
	if err != nil {
		return nil, err
	}
	var (
		keyCode              int32
		userName             string
		userNamePlateColorID int64
		leaderCharacter      protocol.MultiLiveCharacter
	)
	if err := ctx.DecodeArgs(&keyCode, &userName, &userNamePlateColorID, &leaderCharacter); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid JoinPrivateHallWithKeyCodeAsync args: %v", err))
	}
	if restricted := h.restrictedJoinResult(ctx, principal.AccountID); restricted != nil {
		return restricted, nil
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	hallID, exists := h.byKey[keyCode]
	if !exists {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_NotFoundHall,
			HallId:    "",
		}, nil
	}
	room, exists := h.rooms[hallID]
	if !exists || !room.isPrivate {
		return &protocol.MultiLiveJoinResult{
			ErrorCode: protocol.MultiLiveJoinErrorCodes_NotFoundHall,
			HallId:    "",
		}, nil
	}
	return h.joinRoom(ctx, principal, room, userName, userNamePlateColorID, &leaderCharacter), nil
}

func (h *MultiLiveHub) joinPublicHallAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, err := h.authenticate(ctx, true)
	if err != nil {
		return nil, err
	}
	var (
		liveSettingMasterID  int64
		userName             string
		userNamePlateColorID int64
		leaderCharacter      protocol.MultiLiveCharacter
	)
	if err := ctx.DecodeArgs(&liveSettingMasterID, &userName, &userNamePlateColorID, &leaderCharacter); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid JoinPublicHallAsync args: %v", err))
	}
	if restricted := h.restrictedJoinResult(ctx, principal.AccountID); restricted != nil {
		return restricted, nil
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	for _, room := range h.rooms {
		if (!room.isPrivate || room.isOpenToPublic) &&
			room.liveSettingMasterID == liveSettingMasterID &&
			room.phase != multiLivePhaseCollectingResults &&
			room.phase != multiLivePhaseFinalResult &&
			room.phase != multiLivePhaseContinuing &&
			room.phase != multiLivePhaseDestroyed {
			for memberID, member := range room.members {
				if member.accountID > 0 && member.accountID == principal.AccountID {
					h.rebindMemberLocked(ctx, room, memberID, member, principal)
					return h.joinResult(room, memberID), nil
				}
			}
		}
	}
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
		return h.joinRoom(ctx, principal, candidates[0], userName, userNamePlateColorID, &leaderCharacter), nil
	}

	hallID := createHallIDWithPrefix("M")
	for {
		if _, exists := h.rooms[hallID]; !exists {
			break
		}
		hallID = createHallIDWithPrefix("M")
	}
	room := newMultiLiveRoom(
		hallID,
		hallTypeForSetting(liveSettingMasterID),
		liveSettingMasterID,
		false,
		0,
		h.nowUTC(),
	)
	h.rooms[hallID] = room
	return h.joinRoom(ctx, principal, room, userName, userNamePlateColorID, &leaderCharacter), nil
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
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.authorizeLocked(hallID, memberID, multiLiveOperationOpenPrivateRoom, true, "OpenPrivateRoomAsync")
	if err != nil {
		return nil, err
	}
	if !room.isOpenToPublic {
		room.isOpenToPublic = true
		h.touchRoomAndMember(room)
	}
	return nil, nil
}

func (h *MultiLiveHub) notifyCircleMemberAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}
	var (
		mainCharacterID        int64
		displayAwakeningStatus bool
		mIconFrameMasterID     int64
	)
	if err := ctx.DecodeArgs(&mainCharacterID, &displayAwakeningStatus, &mIconFrameMasterID); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid NotifyCircleMemberAsync args: %v", err))
	}

	h.mu.RLock()
	_, _, err = h.roomForMemberLocked(hallID, memberID)
	h.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	if principal.CircleID == nil || *principal.CircleID <= 0 {
		return nil, failedPrecondition("The MultiLive member does not belong to a circle.")
	}
	return nil, nil
}

func (h *MultiLiveHub) notifyFriendsAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}
	var (
		friendUserIDs     []string
		mainCharacterID   int64
		displayAwakening  bool
		playerRank        int32
		trophyMasterID1   *int64
		trophyMasterID2   *int64
		trophyMasterID3   *int64
		iconFrameMasterID int64
	)
	if err := ctx.DecodeArgs(&friendUserIDs, &mainCharacterID, &displayAwakening, &playerRank, &trophyMasterID1, &trophyMasterID2, &trophyMasterID3, &iconFrameMasterID); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid NotifyFriendsAsync args: %v", err))
	}

	h.mu.RLock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err == nil {
		err = requireOperation(room, multiLiveOperationNotifyFriends, "NotifyFriendsAsync")
	}
	roomHallID := ""
	roomHallType := protocol.MultiLiveHallType_None
	memberCount := 0
	if room != nil {
		roomHallID = room.hallID
		roomHallType = room.hallType
		memberCount = len(room.members)
	}
	h.mu.RUnlock()
	if err != nil {
		return nil, failedPrecondition(fmt.Sprintf("Friend invitations were rejected: %v.", err))
	}
	if !h.databaseAvailable() {
		return nil, failedPrecondition("Friend invitations were rejected: DatabaseUnavailable.")
	}
	sender, err := h.loadSenderProfile(ctx.Context(), principal.AccountID)
	if err != nil {
		return nil, failedPrecondition("Friend invitations were rejected: SenderProfileNotFound.")
	}
	if err := h.createFriendInvitations(ctx.Context(), sender, roomHallID, roomHallType, memberCount, friendUserIDs); err != nil {
		return nil, failedPrecondition(fmt.Sprintf("Friend invitations were rejected: %v.", err))
	}
	return nil, nil
}

func (h *MultiLiveHub) readyForDecideMember(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	var isReady bool
	if err := ctx.DecodeArgs(&isReady); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid ReadyForDecideMember args: %v", err))
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSetReadyForMemberDecision, false, "ReadyForDecideMember")
	if err != nil {
		return nil, err
	}

	member.user.IsReadyDecideMember = isReady
	h.touchRoomAndMember(room)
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
	if !room.isPrivate {
		h.tryStartAutomaticLocked(room)
	}
	return nil, nil
}

func (h *MultiLiveHub) decideMemberAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.authorizeLocked(hallID, memberID, multiLiveOperationDecideMembers, true, "DecideMemberAsync")
	if err != nil {
		return nil, err
	}
	if len(room.members) < multiLiveManualStartMinMem {
		return nil, failedPrecondition("DecideMemberAsync could not advance the MultiLive room: InsufficientMembers.")
	}
	expected := room.memberIDs()
	room.synchronizeBarrier(multiLiveBarrierDecideMember, expected)
	// MultiLiveRoomCoordinator: private manual start ignores readiness/barrier; public manual start checks them.
	if !room.isPrivate {
		if !room.allReady() || !room.barrierComplete(multiLiveBarrierDecideMember, expected) {
			return nil, failedPrecondition("DecideMemberAsync could not advance the MultiLive room: BarrierIncomplete.")
		}
	}
	if !room.transition(multiLivePhaseMusicSelecting) {
		return nil, failedPrecondition("DecideMemberAsync could not advance the MultiLive room: InvalidPhase.")
	}
	h.touchRoomAndMember(room)
	h.beginMusicSelectionLocked(room)
	return nil, nil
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

func (h *MultiLiveHub) fetchUsersAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err != nil {
		return nil, failedPrecondition("The MultiLive room no longer exists.")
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
	_, isMember := room.members[currentMemberID]
	canOpen := isMember &&
		currentMemberID == room.hostMemberID &&
		(room.phase == multiLivePhaseRecruiting || room.phase == multiLivePhaseMemberDeciding) &&
		len(room.members) >= multiLiveManualStartMinMem &&
		(room.isPrivate || room.allReady())
	return &protocol.MultiLiveFetchUsersResult{
		HostMemberId: room.hostMemberID,
		Users:        users,
		CanOpenHall:  canOpen,
	}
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

func (h *MultiLiveHub) expectedResultCountFromDB(ctx context.Context, matchID int64) (int, bool) {
	if !h.databaseAvailable() {
		return 0, false
	}
	var expected int32
	if err := h.svc.DB.WithContext(ctx).
		Table("realtime_multi_live_matches").
		Select("expected_result_count").
		Where("id = ?", matchID).
		Row().Scan(&expected); err != nil || expected <= 0 {
		return 0, false
	}
	return int(expected), true
}

func (h *MultiLiveHub) resolveTeamChallengeGoalFromDB(ctx context.Context, matchID int64) *multiLiveGoal {
	if !h.databaseAvailable() {
		return nil
	}
	var row struct {
		MasterID  int64 `gorm:"column:team_challenge_master_id"`
		GoalValue int64 `gorm:"column:goal_value"`
	}
	if err := h.svc.DB.WithContext(ctx).
		Table("realtime_multi_live_team_challenge_results").
		Select("team_challenge_master_id, goal_value").
		Where("match_id = ?", matchID).
		Row().Scan(&row.MasterID, &row.GoalValue); err != nil || row.MasterID <= 0 {
		return nil
	}
	goal := &multiLiveGoal{
		masterID: row.MasterID,
		value:    row.GoalValue,
	}
	if master := h.masterDatabase(); master != nil && master.TeamChallengeMaster != nil {
		if entity, ok := master.TeamChallengeMaster.Find(row.MasterID); ok {
			goal.musicID = entity.MusicMasterId
			goal.goalType = entity.GoalType
		}
	}
	if goal.goalType == 0 {
		goal.goalType = protocol.TeamChallengeGoalTypes_TotalScore
	}
	return goal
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

func (h *MultiLiveHub) removeDisconnectedMembersLocked(room *multiLiveRoom) int {
	removed := 0
	for memberID, member := range room.members {
		if member.user.Status == protocol.MultiLiveUserStatus_Disconnected {
			delete(room.members, memberID)
			room.removeMemberFromBarriers(memberID)
			removed++
		}
	}
	if removed > 0 {
		if len(room.members) == 0 {
			h.deleteRoomLocked(room)
		} else {
			if _, exists := room.members[room.hostMemberID]; !exists {
				room.failoverHost()
			}
			h.touchRoomAndMember(room)
		}
	}
	return removed
}

func (h *MultiLiveHub) recordContinueLocked(
	room *multiLiveRoom,
	memberID int32,
	completeRound bool,
) *protocol.MultiLiveJoinResult {
	if room.phase == multiLivePhaseRecruiting && room.activeMatchID == 0 {
		return h.joinResult(room, memberID)
	}
	if room.phase != multiLivePhaseContinuing {
		return nil
	}
	if _, exists := room.members[memberID]; !exists {
		return nil
	}

	if !room.isPrivate {
		room.isPrivate = true
		room.isOpenToPublic = false
		if room.keyCode > 0 {
			delete(h.byKey, room.keyCode)
		}
		room.keyCode = h.newKeyCodeLocked()
		h.byKey[room.keyCode] = room.hallID
	}

	if !completeRound {
		member := room.members[memberID]
		member.user.Status = protocol.MultiLiveUserStatus_Joined
		member.user.IsExitGame = false
		member.user.IsReadyDecideMember = false
		h.touchRoomAndMember(room)
		group := h.hub.Groups().Get(roomGroupName(room.hallID))
		if group != nil && member.connID != "" {
			_ = group.BroadcastExcept(
				[]string{member.connID},
				protocol.IMultiLiveHubReceiver_OnJoin,
				cloneMultiLiveUser(member.user),
			)
		}
		return h.joinResult(room, memberID)
	}

	for _, m := range room.members {
		m.user.Status = protocol.MultiLiveUserStatus_Joined
		m.user.IsRandomMusic = false
		m.user.SelectedMusicId = 0
		m.user.Difficulty = protocol.MusicDifficulties_None
		m.user.ClearLamp = protocol.ClearLamps_None
		m.user.Score = 0
		m.user.IsExitGame = false
		m.user.IsAFK = false
		m.user.IsReadyDecideMember = false
		m.hasSelectedMusic = false
		m.hasSelectedDifficulty = false
		m.resultSubmitted = false
		m.maxCombo = 0
		m.timingCounts = nil
	}
	room.roundNumber++
	room.activeMatchID = 0
	room.selectedMusicID = 0
	room.phase = multiLivePhaseRecruiting
	room.goGameNotified = false
	room.beforeGameNotified = false
	room.playNotified = false
	room.resultsNotified = false
	room.teamSessionNotified = false
	room.clearMusicDeadline()
	h.touchRoomAndMember(room)

	group := h.hub.Groups().Get(roomGroupName(room.hallID))
	if group != nil {
		for _, m := range room.members {
			if m.connID != "" {
				_ = group.BroadcastExcept(
					[]string{m.connID},
					protocol.IMultiLiveHubReceiver_OnJoin,
					cloneMultiLiveUser(m.user),
				)
			}
		}
	}

	expectedMemberIDs := room.memberIDs()
	room.synchronizeBarrier(multiLiveBarrierDecideMember, expectedMemberIDs)
	for _, continuedMemberID := range expectedMemberIDs {
		room.members[continuedMemberID].user.IsReadyDecideMember = true
		room.arriveBarrier(multiLiveBarrierDecideMember, continuedMemberID, expectedMemberIDs)
		if group != nil {
			_ = group.Broadcast(
				protocol.IMultiLiveHubReceiver_OnReadyDecideMember,
				continuedMemberID,
				true,
			)
		}
	}
	h.touchRoomAndMember(room)
	return h.joinResult(room, memberID)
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

func (h *MultiLiveHub) deleteRoomLocked(room *multiLiveRoom) {
	delete(h.rooms, room.hallID)
	if room.keyCode > 0 {
		delete(h.byKey, room.keyCode)
	}
	room.clearMusicDeadline()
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
