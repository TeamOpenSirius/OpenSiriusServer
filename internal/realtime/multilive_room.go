package realtime

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"google.golang.org/grpc/codes"
)

type multiLiveRoomPhase int32

const (
	multiLivePhaseRecruiting multiLiveRoomPhase = iota
	multiLivePhaseMemberDeciding
	multiLivePhaseMusicSelecting
	multiLivePhaseMusicDecided
	multiLivePhaseWaitingForGameReady
	multiLivePhaseBeforeGameCalculate
	multiLivePhasePlaying
	multiLivePhaseCollectingResults
	multiLivePhaseFinalResult
	multiLivePhaseContinuing
	multiLivePhaseDestroyed
)

func (p multiLiveRoomPhase) String() string {
	switch p {
	case multiLivePhaseRecruiting:
		return "Recruiting"
	case multiLivePhaseMemberDeciding:
		return "MemberDeciding"
	case multiLivePhaseMusicSelecting:
		return "MusicSelecting"
	case multiLivePhaseMusicDecided:
		return "MusicDecided"
	case multiLivePhaseWaitingForGameReady:
		return "WaitingForGameReady"
	case multiLivePhaseBeforeGameCalculate:
		return "BeforeGameCalculate"
	case multiLivePhasePlaying:
		return "Playing"
	case multiLivePhaseCollectingResults:
		return "CollectingResults"
	case multiLivePhaseFinalResult:
		return "FinalResult"
	case multiLivePhaseContinuing:
		return "Continuing"
	case multiLivePhaseDestroyed:
		return "Destroyed"
	default:
		return fmt.Sprintf("Unknown(%d)", p)
	}
}

type multiLiveRoomOperation int32

const (
	multiLiveOperationJoin multiLiveRoomOperation = iota
	multiLiveOperationOpenPrivateRoom
	multiLiveOperationNotifyCircle
	multiLiveOperationNotifyFriends
	multiLiveOperationSetReadyForMemberDecision
	multiLiveOperationDecideMembers
	multiLiveOperationSelectMusic
	multiLiveOperationSelectDifficulty
	multiLiveOperationSelectStamp
	multiLiveOperationReadyGame
	multiLiveOperationBeforeGameCalculate
	multiLiveOperationStartGame
	multiLiveOperationSyncInGameStatus
	multiLiveOperationExitGame
	multiLiveOperationEnterFinalResult
	multiLiveOperationContinuePlay
	multiLiveOperationSelectTeamChallengeGoal
	multiLiveOperationSelectTeamChallengeParty
	multiLiveOperationLeave
	multiLiveOperationDestroy
)

type multiLiveRoom struct {
	hallID              string
	hallType            protocol.MultiLiveHallType
	liveSettingMasterID int64
	isPrivate           bool
	isOpenToPublic      bool
	keyCode             int32
	hostMemberID        int32
	members             map[int32]*multiLiveMember
	phase               multiLiveRoomPhase
	roundNumber         int32
	version             uint64
	activeMatchID       int64
	expectedResultCount int32
	selectedMusicID     int64
	goalDifficulty      protocol.TeamChallengeDifficultyTypes
	goal                *multiLiveGoal
	barriers            map[multiLiveBarrierKey]*multiLiveBarrier
	createdAt           time.Time
	updatedAt           time.Time
	musicDeadlineSeq    uint64
	musicDeadlineAt     time.Time
	goGameNotified      bool
	beforeGameNotified  bool
	playNotified        bool
	resultsNotified     bool
	teamSessionNotified bool
}

type multiLiveMember struct {
	connID                string
	accountID             int64
	user                  *protocol.MultiLiveUser
	hasSelectedMusic      bool
	hasSelectedDifficulty bool
	resultSubmitted       bool
	maxCombo              int
	timingCounts          map[protocol.TimingTypes]int
	lastStampAt           time.Time
	lastSyncAt            time.Time
}

func newMultiLiveRoom(
	hallID string,
	hallType protocol.MultiLiveHallType,
	liveSettingMasterID int64,
	isPrivate bool,
	keyCode int32,
	now time.Time,
) *multiLiveRoom {
	return &multiLiveRoom{
		hallID:              hallID,
		hallType:            hallType,
		liveSettingMasterID: liveSettingMasterID,
		isPrivate:           isPrivate,
		keyCode:             keyCode,
		members:             make(map[int32]*multiLiveMember),
		phase:               multiLivePhaseRecruiting,
		roundNumber:         1,
		version:             1,
		barriers:            make(map[multiLiveBarrierKey]*multiLiveBarrier),
		createdAt:           now,
		updatedAt:           now,
	}
}

func (r *multiLiveRoom) touch(now time.Time) {
	r.updatedAt = now
	r.version++
}

func (r *multiLiveRoom) clearMusicDeadline() {
	r.musicDeadlineSeq++
	r.musicDeadlineAt = time.Time{}
}

func (r *multiLiveRoom) canExecute(operation multiLiveRoomOperation) bool {
	switch r.phase {
	case multiLivePhaseRecruiting:
		return operation == multiLiveOperationJoin ||
			operation == multiLiveOperationOpenPrivateRoom ||
			operation == multiLiveOperationNotifyCircle ||
			operation == multiLiveOperationNotifyFriends ||
			operation == multiLiveOperationSetReadyForMemberDecision ||
			operation == multiLiveOperationDecideMembers ||
			operation == multiLiveOperationSelectStamp ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhaseMemberDeciding:
		return operation == multiLiveOperationOpenPrivateRoom ||
			operation == multiLiveOperationSetReadyForMemberDecision ||
			operation == multiLiveOperationDecideMembers ||
			operation == multiLiveOperationSelectStamp ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhaseMusicSelecting:
		return operation == multiLiveOperationSelectMusic ||
			operation == multiLiveOperationSelectDifficulty ||
			operation == multiLiveOperationSelectStamp ||
			operation == multiLiveOperationSelectTeamChallengeGoal ||
			operation == multiLiveOperationSelectTeamChallengeParty ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhaseMusicDecided:
		return operation == multiLiveOperationSelectDifficulty ||
			operation == multiLiveOperationSelectStamp ||
			operation == multiLiveOperationReadyGame ||
			operation == multiLiveOperationSelectTeamChallengeGoal ||
			operation == multiLiveOperationSelectTeamChallengeParty ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhaseWaitingForGameReady:
		return operation == multiLiveOperationSelectDifficulty ||
			operation == multiLiveOperationSelectStamp ||
			operation == multiLiveOperationReadyGame ||
			operation == multiLiveOperationSelectTeamChallengeParty ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhaseBeforeGameCalculate:
		return operation == multiLiveOperationReadyGame ||
			operation == multiLiveOperationBeforeGameCalculate ||
			operation == multiLiveOperationStartGame ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhasePlaying:
		return operation == multiLiveOperationStartGame ||
			operation == multiLiveOperationSyncInGameStatus ||
			operation == multiLiveOperationExitGame ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhaseCollectingResults:
		return operation == multiLiveOperationExitGame ||
			operation == multiLiveOperationEnterFinalResult ||
			operation == multiLiveOperationSelectStamp ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhaseFinalResult:
		return operation == multiLiveOperationEnterFinalResult ||
			operation == multiLiveOperationContinuePlay ||
			operation == multiLiveOperationSelectStamp ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	case multiLivePhaseContinuing:
		return operation == multiLiveOperationEnterFinalResult ||
			operation == multiLiveOperationContinuePlay ||
			operation == multiLiveOperationLeave ||
			operation == multiLiveOperationDestroy
	default:
		return false
	}
}

func (r *multiLiveRoom) canTransition(target multiLiveRoomPhase) bool {
	if r.phase == target {
		return true
	}
	switch r.phase {
	case multiLivePhaseRecruiting:
		return target == multiLivePhaseMemberDeciding ||
			target == multiLivePhaseMusicSelecting ||
			target == multiLivePhaseDestroyed
	case multiLivePhaseMemberDeciding:
		return target == multiLivePhaseRecruiting ||
			target == multiLivePhaseMusicSelecting ||
			target == multiLivePhaseDestroyed
	case multiLivePhaseMusicSelecting:
		return target == multiLivePhaseMusicDecided ||
			target == multiLivePhaseRecruiting ||
			target == multiLivePhaseDestroyed
	case multiLivePhaseMusicDecided:
		return target == multiLivePhaseWaitingForGameReady ||
			target == multiLivePhaseBeforeGameCalculate ||
			target == multiLivePhaseDestroyed
	case multiLivePhaseWaitingForGameReady:
		return target == multiLivePhaseBeforeGameCalculate ||
			target == multiLivePhaseDestroyed
	case multiLivePhaseBeforeGameCalculate:
		return target == multiLivePhasePlaying ||
			target == multiLivePhaseDestroyed
	case multiLivePhasePlaying:
		return target == multiLivePhaseCollectingResults ||
			target == multiLivePhaseDestroyed
	case multiLivePhaseCollectingResults:
		return target == multiLivePhaseFinalResult ||
			target == multiLivePhaseDestroyed
	case multiLivePhaseFinalResult:
		return target == multiLivePhaseContinuing ||
			target == multiLivePhaseDestroyed
	case multiLivePhaseContinuing:
		return target == multiLivePhaseRecruiting ||
			target == multiLivePhaseDestroyed
	default:
		return false
	}
}

func (r *multiLiveRoom) transition(target multiLiveRoomPhase) bool {
	if !r.canTransition(target) {
		return false
	}
	if r.phase != target {
		r.phase = target
		r.version++
	}
	return true
}

func (r *multiLiveRoom) memberIDs() []int32 {
	ids := make([]int32, 0, len(r.members))
	for id := range r.members {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func (r *multiLiveRoom) allReady() bool {
	if len(r.members) == 0 {
		return false
	}
	for _, member := range r.members {
		if !member.user.IsReadyDecideMember {
			return false
		}
	}
	return true
}

func (r *multiLiveRoom) allMusicSelected() bool {
	if len(r.members) == 0 {
		return false
	}
	for _, member := range r.members {
		if !member.hasSelectedMusic {
			return false
		}
	}
	return true
}

func (r *multiLiveRoom) allDifficultySelected() bool {
	if len(r.members) == 0 {
		return false
	}
	for _, member := range r.members {
		if !member.hasSelectedDifficulty {
			return false
		}
	}
	return true
}

func (r *multiLiveRoom) allocateMemberID() int32 {
	for id := int32(1); id <= maxRoomMembers; id++ {
		if _, exists := r.members[id]; !exists {
			return id
		}
	}
	return 0
}

func (r *multiLiveRoom) failoverHost() {
	if _, exists := r.members[r.hostMemberID]; exists {
		return
	}
	ids := r.memberIDs()
	if len(ids) > 0 {
		r.hostMemberID = ids[randomIndex(len(ids))]
		return
	}
	r.hostMemberID = 0
}

func (r *multiLiveRoom) resetMusicSelection() {
	for _, member := range r.members {
		member.user.Status = protocol.MultiLiveUserStatus_Joined
		member.user.SelectedMusicId = 0
		member.user.IsRandomMusic = false
		member.user.Difficulty = protocol.MusicDifficulties_None
		member.user.IsAFK = false
		member.user.IsReadyDecideMember = false
		member.hasSelectedMusic = false
		member.hasSelectedDifficulty = false
	}
	r.selectedMusicID = 0
	r.goal = nil
	r.goalDifficulty = 0
	r.phase = multiLivePhaseRecruiting
	r.version++
	r.resetBarriers()
	r.clearMusicDeadline()
}

func (r *multiLiveRoom) resetForContinue() {
	for _, member := range r.members {
		member.user.Status = protocol.MultiLiveUserStatus_Joined
		member.user.IsRandomMusic = false
		member.user.SelectedMusicId = 0
		member.user.Difficulty = protocol.MusicDifficulties_None
		member.user.ClearLamp = protocol.ClearLamps_None
		member.user.Score = 0
		member.user.IsExitGame = false
		member.user.IsAFK = false
		member.user.IsReadyDecideMember = false
		member.hasSelectedMusic = false
		member.hasSelectedDifficulty = false
		member.resultSubmitted = false
		member.maxCombo = 0
		member.timingCounts = nil
	}
	r.roundNumber++
	r.activeMatchID = 0
	r.selectedMusicID = 0
	r.goal = nil
	r.goalDifficulty = 0
	r.phase = multiLivePhaseRecruiting
	r.version++
	r.goGameNotified = false
	r.beforeGameNotified = false
	r.playNotified = false
	r.resultsNotified = false
	r.teamSessionNotified = false
	r.clearMusicDeadline()
}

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

type multiLiveMatchMemberSnapshot struct {
	memberID              int32
	accountID             *int64
	user                  *protocol.MultiLiveUser
	hasSelectedMusic      bool
	hasSelectedDifficulty bool
}

type multiLiveMatchSnapshot struct {
	hallID              string
	hallType            protocol.MultiLiveHallType
	liveSettingMasterID int64
	isPrivate           bool
	hostAccountID       *int64
	hostMemberID        int32
	roundNumber         int32
	members             []multiLiveMatchMemberSnapshot
}

func (r *multiLiveRoom) matchSnapshot() multiLiveMatchSnapshot {
	ids := r.memberIDs()
	members := make([]multiLiveMatchMemberSnapshot, 0, len(ids))
	var hostAccountID *int64
	for _, id := range ids {
		member := r.members[id]
		if member.accountID > 0 {
			accID := member.accountID
			if id == r.hostMemberID {
				hostAccountID = &accID
			}
		}
		members = append(members, multiLiveMatchMemberSnapshot{
			memberID:              id,
			accountID:             accountIDPtr(member.accountID),
			user:                  cloneMultiLiveUser(member.user),
			hasSelectedMusic:      member.hasSelectedMusic,
			hasSelectedDifficulty: member.hasSelectedDifficulty,
		})
	}
	return multiLiveMatchSnapshot{
		hallID:              r.hallID,
		hallType:            r.hallType,
		liveSettingMasterID: r.liveSettingMasterID,
		isPrivate:           r.isPrivate,
		hostAccountID:       hostAccountID,
		hostMemberID:        r.hostMemberID,
		roundNumber:         r.roundNumber,
		members:             members,
	}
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
