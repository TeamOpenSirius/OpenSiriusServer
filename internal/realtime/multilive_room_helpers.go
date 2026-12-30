package realtime

import (
	"crypto/rand"
	"encoding/hex"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"google.golang.org/grpc/codes"
	"math/big"
	"strings"
)

/////////////////// MultiLive Room Utilities And Membership ///////////////////

func cloneMultiLiveUser(user *protocol.MultiLiveUser) *protocol.MultiLiveUser {
	if user == nil {
		return nil
	}
	cloned := *user
	cloned.LeaderCharacter = cloneMultiLiveCharacter(user.LeaderCharacter)
	return &cloned
}

func cloneMultiLiveCharacter(character *protocol.MultiLiveCharacter) *protocol.MultiLiveCharacter {
	if character == nil {
		return nil
	}
	cloned := *character
	cloned.MNameColorId = cloneInt64Pointer(character.MNameColorId)
	cloned.MNamePlateId = cloneInt64Pointer(character.MNamePlateId)
	cloned.MTrophyId1 = cloneInt64Pointer(character.MTrophyId1)
	cloned.MTrophyId2 = cloneInt64Pointer(character.MTrophyId2)
	cloned.MTrophyId3 = cloneInt64Pointer(character.MTrophyId3)
	cloned.MNameplateDetailId = cloneInt64Pointer(character.MNameplateDetailId)
	return &cloned
}

func cloneInt64Pointer(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func applyMultiMemberClearLampBonuses(users []*protocol.MultiLiveUser) {
	allPerfectCount := 0
	fullComboOrBetterCount := 0
	for _, user := range users {
		if user.ClearLamp >= protocol.ClearLamps_AllPerfect &&
			user.ClearLamp <= protocol.ClearLamps_AllPerfectMulti3 {
			allPerfectCount++
		}
		if user.ClearLamp >= protocol.ClearLamps_FullCombo &&
			user.ClearLamp <= protocol.ClearLamps_AllPerfectMulti3 {
			fullComboOrBetterCount++
		}
	}
	for _, user := range users {
		if user.ClearLamp >= protocol.ClearLamps_AllPerfect &&
			user.ClearLamp <= protocol.ClearLamps_AllPerfectMulti3 {
			bonus := clampInt(allPerfectCount-1, 0, 3)
			user.ClearLamp = protocol.ClearLamps(int32(protocol.ClearLamps_AllPerfect) + int32(bonus))
			continue
		}
		if user.ClearLamp >= protocol.ClearLamps_FullCombo &&
			user.ClearLamp <= protocol.ClearLamps_FullComboMulti3 {
			bonus := clampInt(fullComboOrBetterCount-1, 0, 3)
			user.ClearLamp = protocol.ClearLamps(int32(protocol.ClearLamps_FullCombo) + int32(bonus))
		}
	}
}

func clampInt(value, minimum, maximum int) int {
	if value < minimum {
		return minimum
	}
	if value > maximum {
		return maximum
	}
	return value
}

func randomIndex(length int) int {
	if length <= 1 {
		return 0
	}
	value, err := rand.Int(rand.Reader, big.NewInt(int64(length)))
	if err != nil {
		return 0
	}
	return int(value.Int64())
}

func randomInt64Inclusive(minimum, maximum int64) int64 {
	if maximum <= minimum {
		return minimum
	}
	span := new(big.Int).Sub(big.NewInt(maximum), big.NewInt(minimum))
	span.Add(span, big.NewInt(1))
	value, err := rand.Int(rand.Reader, span)
	if err != nil {
		return minimum
	}
	return minimum + value.Int64()
}

func accountIDPtr(accountID int64) *int64 {
	if accountID <= 0 {
		return nil
	}
	value := accountID
	return &value
}

func hallTypeForSetting(liveSettingMasterID int64) protocol.MultiLiveHallType {
	switch protocol.MultiLiveHallType(liveSettingMasterID) {
	case protocol.MultiLiveHallType_Sirius,
		protocol.MultiLiveHallType_Eden,
		protocol.MultiLiveHallType_Gingaza,
		protocol.MultiLiveHallType_Denki,
		protocol.MultiLiveHallType_DenkiReprint,
		protocol.MultiLiveHallType_TeamChallenge:
		return protocol.MultiLiveHallType(liveSettingMasterID)
	default:
		return protocol.MultiLiveHallType_None
	}
}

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

func (h *MultiLiveHub) deleteRoomLocked(room *multiLiveRoom) {
	delete(h.rooms, room.hallID)
	if room.keyCode > 0 {
		delete(h.byKey, room.keyCode)
	}
	room.clearMusicDeadline()
}
