package realtime

import (
	"fmt"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"google.golang.org/grpc/codes"
	"sort"
	"strings"
)

/////////////////// MultiLive Hall Creation And Joining ///////////////////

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
