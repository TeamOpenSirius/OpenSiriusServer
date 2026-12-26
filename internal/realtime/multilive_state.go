package realtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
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

type multiLiveGoal struct {
	masterID   int64
	musicID    int64
	difficulty protocol.TeamChallengeDifficultyTypes
	goalType   protocol.TeamChallengeGoalTypes
	value      int64
}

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

func (h *MultiLiveHub) isValidMusic(musicID int64) bool {
	if musicID <= 0 {
		return false
	}
	master := h.masterDatabase()
	if master == nil || master.MusicMaster == nil || master.LiveMaster == nil {
		return true
	}
	music, exists := master.MusicMaster.Find(musicID)
	if !exists || music.Id <= 0 || music.Invisible || music.IsLongVersion {
		return false
	}
	for _, live := range master.LiveMaster.All() {
		if live.Id > 0 && live.MusicMasterId == musicID {
			return true
		}
	}
	return false
}

func (h *MultiLiveHub) allowedMusicIDs(liveSettingMasterID int64) ([]int64, bool) {
	master := h.masterDatabase()
	if master == nil || master.MusicMaster == nil || master.LiveMaster == nil {
		return nil, false
	}
	if master.LiveSettingMaster != nil {
		if _, exists := master.LiveSettingMaster.Find(liveSettingMasterID); !exists {
			return []int64{}, true
		}
	}

	playable := make(map[int64]struct{})
	for _, live := range master.LiveMaster.All() {
		if live.Id > 0 && live.MusicMasterId > 0 {
			playable[live.MusicMasterId] = struct{}{}
		}
	}
	seen := make(map[int64]struct{})
	ids := make([]int64, 0)
	for _, music := range master.MusicMaster.All() {
		if music.Id <= 0 || music.Invisible || music.IsLongVersion {
			continue
		}
		if _, ok := playable[music.Id]; !ok {
			continue
		}
		if _, ok := seen[music.Id]; ok {
			continue
		}
		seen[music.Id] = struct{}{}
		ids = append(ids, music.Id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, true
}

func (h *MultiLiveHub) lotTeamChallengeGoal(
	difficulty protocol.TeamChallengeDifficultyTypes,
) (*multiLiveGoal, error) {
	master := h.masterDatabase()
	if master == nil || master.TeamChallengeMaster == nil {
		return nil, fmt.Errorf("no active TeamChallenge goal is available for difficulty %d", difficulty)
	}

	now := h.nowUTC()
	candidates := make([]protocol.TeamChallengeMaster, 0)
	for _, candidate := range master.TeamChallengeMaster.All() {
		if candidate.Id <= 0 ||
			candidate.MusicMasterId <= 0 ||
			candidate.GoalMinValue < 0 ||
			candidate.GoalMaxValue < candidate.GoalMinValue ||
			candidate.Difficulty != difficulty ||
			!validTeamChallengeGoalType(candidate.GoalType) ||
			now.Before(candidate.StartDate) ||
			!now.Before(candidate.EndDate) {
			continue
		}
		candidates = append(candidates, candidate)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no active TeamChallenge goal is available for difficulty %d", difficulty)
	}

	selected := candidates[randomIndex(len(candidates))]
	goalValue := selected.GoalMinValue
	if selected.GoalMaxValue > selected.GoalMinValue {
		goalValue = randomInt64Inclusive(selected.GoalMinValue, selected.GoalMaxValue)
	}
	return &multiLiveGoal{
		masterID:   selected.Id,
		musicID:    selected.MusicMasterId,
		difficulty: selected.Difficulty,
		goalType:   selected.GoalType,
		value:      goalValue,
	}, nil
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

func (h *MultiLiveHub) databaseAvailable() bool {
	return h.svc != nil && h.svc.DB != nil
}

func (h *MultiLiveHub) createMatchRecord(
	ctx context.Context,
	snapshot multiLiveMatchSnapshot,
	selectedMusicID int64,
	goal *multiLiveGoal,
) (int64, error) {
	if !h.databaseAvailable() {
		return h.nextMatchID.Add(1), nil
	}
	if len(snapshot.members) == 0 {
		return 0, fmt.Errorf("MultiLive match has no members")
	}

	now := h.nowMillis()
	multiLiveType := int32(protocol.MultiLiveTypes_Default)
	var goalDifficulty *int32
	if goal != nil {
		multiLiveType = int32(protocol.MultiLiveTypes_TeamChallenge)
		value := int32(goal.difficulty)
		goalDifficulty = &value
	}
	match := multiLiveMatchRecord{
		MatchKey:                    fmt.Sprintf("%s:%d", snapshot.hallID, snapshot.roundNumber),
		HallID:                      snapshot.hallID,
		RoundNumber:                 snapshot.roundNumber,
		MultiLiveType:               multiLiveType,
		HallType:                    int32(snapshot.hallType),
		LiveSettingMasterID:         snapshot.liveSettingMasterID,
		IsPrivate:                   snapshot.isPrivate,
		HostAccountID:               snapshot.hostAccountID,
		SelectedMusicID:             selectedMusicID,
		TeamChallengeGoalDifficulty: goalDifficulty,
		MemberCount:                 int32(len(snapshot.members)),
		ExpectedResultCount:         int32(len(snapshot.members)),
		Status:                      0,
		SettlementStatus:            0,
		CreatedAt:                   now,
		UpdatedAt:                   now,
	}
	members := make([]multiLiveMatchMemberRecord, 0, len(snapshot.members))
	for _, member := range snapshot.members {
		leader := member.user.LeaderCharacter
		record := multiLiveMatchMemberRecord{
			AccountID:            member.accountID,
			HashUserID:           member.user.HashUserId,
			UserName:             member.user.UserName,
			UserNamePlateColorID: member.user.UserNamePlateColorId,
			SelectedMusicID:      member.user.SelectedMusicId,
			IsRandomMusic:        member.user.IsRandomMusic,
			Difficulty:           int32(member.user.Difficulty),
			IsAFK:                member.user.IsAFK,
			CreatedAt:            now,
			UpdatedAt:            now,
		}
		if goal != nil {
			record.SelectedMusicID = selectedMusicID
		}
		if leader != nil {
			record.LeaderMCharacterID = leader.MCharacterId
			record.LeaderTalentStage = leader.TalentStage
			record.LeaderMNameColorID = cloneInt64Pointer(leader.MNameColorId)
			record.LeaderMNamePlateID = cloneInt64Pointer(leader.MNamePlateId)
			record.LeaderMTrophyID1 = cloneInt64Pointer(leader.MTrophyId1)
			record.LeaderMTrophyID2 = cloneInt64Pointer(leader.MTrophyId2)
			record.LeaderMTrophyID3 = cloneInt64Pointer(leader.MTrophyId3)
			record.LeaderDisplayAwakening = leader.DisplayAwakeningStatus
			record.LeaderMNameplateDetailID = cloneInt64Pointer(leader.MNameplateDetailId)
			record.LeaderTotalStatus = leader.TotalStatus
			record.LeaderMNameBaseColorID = leader.MNameBaseColorid
		}
		members = append(members, record)
	}

	err := h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&match).Error; err != nil {
			return err
		}
		for i := range members {
			members[i].MatchID = match.ID
			members[i].MemberID = snapshot.members[i].memberID
		}
		return tx.Create(&members).Error
	})
	if err != nil {
		return 0, err
	}
	return match.ID, nil
}

func (h *MultiLiveHub) updateMatchMemberDifficulty(
	ctx context.Context,
	matchID int64,
	memberID int32,
	difficulty protocol.MusicDifficulties,
	isAFK bool,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	result := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchMemberRecord{}).
		Where("match_id = ? AND member_id = ?", matchID, memberID).
		Updates(map[string]any{
			"difficulty": int32(difficulty),
			"is_afk":     isAFK,
			"updated_at": h.nowMillis(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("MultiLive match member %d no longer exists", memberID)
	}
	return nil
}

func (h *MultiLiveHub) startMatchRecord(ctx context.Context, matchID int64) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	deadlineMs := now + 15*60*1000
	result := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ? AND status = ?", matchID, 0).
		Updates(map[string]any{
			"status":             1,
			"started_at":         now,
			"result_deadline_at": deadlineMs,
			"updated_at":         now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var status int32
	if err := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ?", matchID).
		Select("status").
		Scan(&status).Error; err != nil {
		return err
	}
	if status == 1 {
		return nil
	}
	return fmt.Errorf("MultiLive match %d could not be started", matchID)
}

func (h *MultiLiveHub) beginResultCollection(ctx context.Context, matchID int64) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	result := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ? AND status IN ?", matchID, []int32{0, 1}).
		Updates(map[string]any{"status": 2, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	return nil
}

func (h *MultiLiveHub) submitMatchMemberResult(
	ctx context.Context,
	matchID int64,
	memberID int32,
	score int64,
	clearLamp protocol.ClearLamps,
	maxCombo int,
	timingCounts map[protocol.TimingTypes]int,
	submissionKey string,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var match multiLiveMatchRecord
		if err := tx.Where("id = ?", matchID).First(&match).Error; err != nil {
			return err
		}
		if match.Status == 3 || match.Status == 4 {
			return fmt.Errorf("MultiLive match %d is closed", matchID)
		}

		var member multiLiveMatchMemberRecord
		if err := tx.Where("match_id = ? AND member_id = ?", matchID, memberID).First(&member).Error; err != nil {
			return err
		}
		alreadySubmitted := false
		if member.ResultSubmittedAt != nil {
			if member.ResultSubmissionKey != nil && *member.ResultSubmissionKey == submissionKey {
				alreadySubmitted = true
			} else {
				return fmt.Errorf("MultiLive member result conflicts with an existing submission")
			}
		}

		if !alreadySubmitted {
			var keyCount int64
			if err := tx.Model(&multiLiveMatchMemberRecord{}).
				Where("result_submission_key = ? AND NOT (match_id = ? AND member_id = ?)", submissionKey, matchID, memberID).
				Count(&keyCount).Error; err != nil {
				return err
			}
			if keyCount > 0 {
				return fmt.Errorf("MultiLive result submission key is already owned")
			}

			updates := map[string]any{
				"score":                 score,
				"clear_lamp":            int32(clearLamp),
				"max_combo":             maxCombo,
				"is_exit_game":          true,
				"result_submission_key": submissionKey,
				"result_submitted_at":   now,
				"updated_at":            now,
			}
			if err := tx.Model(&multiLiveMatchMemberRecord{}).
				Where("match_id = ? AND member_id = ?", matchID, memberID).
				Updates(updates).Error; err != nil {
				return err
			}

			for timingType, count := range timingCounts {
				var existing multiLiveMatchTimingCountRecord
				err := tx.Where(
					"match_id = ? AND member_id = ? AND timing_type = ?",
					matchID,
					memberID,
					int32(timingType),
				).First(&existing).Error
				switch {
				case errors.Is(err, gorm.ErrRecordNotFound):
					record := multiLiveMatchTimingCountRecord{
						MatchID:     matchID,
						MemberID:    memberID,
						TimingType:  int32(timingType),
						TimingCount: int32(count),
					}
					if err := tx.Create(&record).Error; err != nil {
						return err
					}
				case err != nil:
					return err
				default:
					if err := tx.Model(&existing).Update("timing_count", count).Error; err != nil {
						return err
					}
				}
			}
		}

		if alreadySubmitted {
			return nil
		}
		receivedExpr := gorm.Expr("LEAST(received_result_count + 1, expected_result_count)")
		return tx.Model(&multiLiveMatchRecord{}).
			Where("id = ?", matchID).
			Updates(map[string]any{
				"received_result_count": receivedExpr,
				"status":                2,
				"updated_at":            now,
			}).Error
	})
}

func (h *MultiLiveHub) markMatchMemberDisconnected(
	ctx context.Context,
	matchID int64,
	memberID int32,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var member multiLiveMatchMemberRecord
		if err := tx.Where("match_id = ? AND member_id = ?", matchID, memberID).First(&member).Error; err != nil {
			return err
		}
		if member.DisconnectedAt != nil {
			return nil
		}
		if err := tx.Model(&multiLiveMatchMemberRecord{}).
			Where("match_id = ? AND member_id = ? AND disconnected_at IS NULL", matchID, memberID).
			Updates(map[string]any{"disconnected_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if member.ResultSubmittedAt != nil {
			return nil
		}
		var match multiLiveMatchRecord
		if err := tx.Where("id = ?", matchID).First(&match).Error; err != nil {
			return err
		}
		if match.Status > 2 {
			return nil
		}
		expected := match.ExpectedResultCount - 1
		if expected < 1 {
			expected = 1
		}
		if expected < match.ReceivedResultCount {
			expected = match.ReceivedResultCount
		}
		return tx.Model(&multiLiveMatchRecord{}).
			Where("id = ?", matchID).
			Updates(map[string]any{"expected_result_count": expected, "updated_at": now}).Error
	})
}

func (h *MultiLiveHub) markFinalResultEntered(
	ctx context.Context,
	matchID int64,
	memberID int32,
) (bool, error) {
	if !h.databaseAvailable() || matchID <= 0 {
		return true, nil
	}
	now := h.nowMillis()
	updated := h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchMemberRecord{}).
		Where("match_id = ? AND member_id = ?", matchID, memberID).
		Updates(map[string]any{
			"final_result_entered_at": gorm.Expr("COALESCE(final_result_entered_at, ?)", now),
			"updated_at":              now,
		})
	if updated.Error != nil {
		return false, updated.Error
	}
	return updated.RowsAffected == 1, nil
}

func (h *MultiLiveHub) setMVPMembers(
	ctx context.Context,
	matchID int64,
	memberIDs []int32,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&multiLiveMatchMemberRecord{}).
			Where("match_id = ?", matchID).
			Updates(map[string]any{"is_mvp": false, "updated_at": now}).Error; err != nil {
			return err
		}
		if len(memberIDs) == 0 {
			return nil
		}
		return tx.Model(&multiLiveMatchMemberRecord{}).
			Where("match_id = ? AND member_id IN ?", matchID, memberIDs).
			Updates(map[string]any{"is_mvp": true, "updated_at": now}).Error
	})
}

func (h *MultiLiveHub) completeMatchRecord(ctx context.Context, matchID int64) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ? AND status = ? AND received_result_count >= expected_result_count", matchID, 2).
		Updates(map[string]any{"status": 3, "completed_at": now, "updated_at": now}).Error
}

func (h *MultiLiveHub) abortMatchRecord(
	ctx context.Context,
	matchID int64,
	reason string,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	now := h.nowMillis()
	return h.svc.DB.WithContext(ctx).
		Model(&multiLiveMatchRecord{}).
		Where("id = ? AND status NOT IN ?", matchID, []int32{3, 4}).
		Updates(map[string]any{
			"status":           4,
			"aborted_at":       now,
			"settlement_error": reason,
			"updated_at":       now,
		}).Error
}

func (h *MultiLiveHub) upsertTeamChallengeSelection(
	ctx context.Context,
	matchID int64,
	memberID int32,
	payload protocol.TeamChallengeSelectDifficulyAndParty,
) error {
	if !h.databaseAvailable() || matchID <= 0 {
		return nil
	}
	character := payload.MultiLiveCharacter
	if character == nil {
		return fmt.Errorf("TeamChallenge party selection is missing its character")
	}
	now := h.nowMillis()
	record := multiLiveTeamChallengeSelectionRecord{
		MatchID:                matchID,
		MemberID:               memberID,
		Difficulty:             int32(payload.Difficulty),
		MCharacterID:           character.MCharacterId,
		TalentStage:            character.TalentStage,
		MNameColorID:           cloneInt64Pointer(character.MNameColorId),
		MNamePlateID:           cloneInt64Pointer(character.MNamePlateId),
		MTrophyID1:             cloneInt64Pointer(character.MTrophyId1),
		MTrophyID2:             cloneInt64Pointer(character.MTrophyId2),
		MTrophyID3:             cloneInt64Pointer(character.MTrophyId3),
		DisplayAwakeningStatus: character.DisplayAwakeningStatus,
		MNameplateDetailID:     cloneInt64Pointer(character.MNameplateDetailId),
		TotalStatus:            character.TotalStatus,
		MNameBaseColorID:       character.MNameBaseColorid,
		SelectedAt:             now,
	}
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing multiLiveTeamChallengeSelectionRecord
		err := tx.Where("match_id = ? AND member_id = ?", matchID, memberID).First(&existing).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			return tx.Create(&record).Error
		case err != nil:
			return err
		default:
			record.PartyID = cloneInt64Pointer(existing.PartyID)
			return tx.Where("match_id = ? AND member_id = ?", matchID, memberID).Save(&record).Error
		}
	})
}

func (h *MultiLiveHub) upsertTeamChallengeResultForMatch(
	ctx context.Context,
	matchID int64,
	result *protocol.TeamChallengeResult,
) error {
	if !h.databaseAvailable() || matchID <= 0 || result == nil || result.ThisTimeGoal == nil {
		return nil
	}
	record := multiLiveTeamChallengeResultRecord{
		MatchID:               matchID,
		TeamChallengeMasterID: result.ThisTimeGoal.TeamChallengeMasterId,
		GoalValue:             result.ThisTimeGoal.GoalValue,
		ActualGoalValue:       result.ActualGoalValue,
		IsCleared:             result.IsCleared,
		CreatedAt:             h.nowMillis(),
	}
	return h.svc.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing multiLiveTeamChallengeResultRecord
		err := tx.Where("match_id = ?", matchID).First(&existing).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			return tx.Create(&record).Error
		case err != nil:
			return err
		default:
			return tx.Model(&multiLiveTeamChallengeResultRecord{}).
				Where("match_id = ?", matchID).
				Updates(map[string]any{
					"team_challenge_master_id": record.TeamChallengeMasterID,
					"goal_value":               record.GoalValue,
					"actual_goal_value":        record.ActualGoalValue,
					"is_cleared":               record.IsCleared,
					"created_at":               record.CreatedAt,
				}).Error
		}
	})
}

func resultSubmissionKey(
	matchID int64,
	memberID int32,
	score int64,
	clearLamp protocol.ClearLamps,
	maxCombo int,
	timingCounts map[protocol.TimingTypes]int,
) string {
	keys := make([]protocol.TimingTypes, 0, len(timingCounts))
	for timingType := range timingCounts {
		keys = append(keys, timingType)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var builder strings.Builder
	fmt.Fprintf(&builder, "%d:%d:%d:%d:%d:", matchID, memberID, score, clearLamp, maxCombo)
	for index, timingType := range keys {
		if index > 0 {
			builder.WriteByte(',')
		}
		fmt.Fprintf(&builder, "%d=%d", timingType, timingCounts[timingType])
	}
	return builder.String()
}

func validMusicDifficulty(difficulty protocol.MusicDifficulties) bool {
	return difficulty >= protocol.MusicDifficulties_Normal &&
		difficulty <= protocol.MusicDifficulties_Olivier
}

func (h *MultiLiveHub) isDifficultyAllowed(
	ctx context.Context,
	accountID int64,
	musicMasterID int64,
	difficulty protocol.MusicDifficulties,
) (bool, error) {
	if difficulty != protocol.MusicDifficulties_Stella {
		return true, nil
	}
	if musicMasterID <= 0 || accountID <= 0 {
		return false, nil
	}
	if !h.databaseAvailable() {
		return true, nil
	}

	var releasedCount int64
	if err := h.svc.DB.WithContext(ctx).
		Table("music_states").
		Where("user_id = ? AND olivier_release_status >= ?", accountID, int32(protocol.OlivierReleaseStatuses_Released)).
		Distinct("music_master_id").
		Count(&releasedCount).Error; err != nil {
		return false, err
	}
	if releasedCount >= 20 {
		return true, nil
	}

	var count int64
	if err := h.svc.DB.WithContext(ctx).
		Table("music_states").
		Where(
			"user_id = ? AND music_master_id = ? AND (stella_released = ? OR olivier_release_status >= ?)",
			accountID,
			musicMasterID,
			true,
			int32(protocol.OlivierReleaseStatuses_Released),
		).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func (h *MultiLiveHub) activeMultiLiveRestriction(
	ctx context.Context,
	accountID int64,
) (time.Time, bool, error) {
	if !h.databaseAvailable() || accountID <= 0 {
		return time.Time{}, false, nil
	}
	nowMs := h.nowMillis()
	var restrictedUntil int64
	err := h.svc.DB.WithContext(ctx).
		Table("realtime_multi_live_restrictions").
		Select("restricted_until").
		Where("account_id = ? AND restricted_until > ?", accountID, nowMs).
		Order("restricted_until DESC").
		Limit(1).
		Row().Scan(&restrictedUntil)
	if err != nil {
		return time.Time{}, false, nil
	}
	return time.UnixMilli(restrictedUntil).UTC(), true, nil
}

func (h *MultiLiveHub) hasPendingInvitation(
	ctx context.Context,
	hallID string,
	accountID int64,
) (bool, error) {
	if !h.databaseAvailable() || accountID <= 0 {
		return false, nil
	}
	nowMs := h.nowMillis()
	var count int64
	err := h.svc.DB.WithContext(ctx).
		Table("realtime_multi_live_invitations").
		Where(
			"recipient_account_id = ? AND hall_id = ? AND status = ? AND expires_at > ?",
			accountID,
			hallID,
			multiLiveInvitationPending,
			nowMs,
		).
		Count(&count).Error
	return count > 0, err
}

func (h *MultiLiveHub) acceptPendingInvitationsForHall(
	ctx context.Context,
	hallID string,
	accountID int64,
) {
	if !h.databaseAvailable() || accountID <= 0 {
		return
	}
	nowMs := h.nowMillis()
	_ = h.svc.DB.WithContext(ctx).Exec(`
		UPDATE realtime_multi_live_invitations
		SET status = ?, handled_at = ?, updated_at = ?
		WHERE recipient_account_id = ? AND hall_id = ? AND status = ? AND expires_at > ?
	`, multiLiveInvitationAccepted, nowMs, nowMs, accountID, hallID, multiLiveInvitationPending, nowMs).Error
}

func (h *MultiLiveHub) cancelHostInvitationsForHall(
	ctx context.Context,
	hallID string,
	senderAccountID int64,
) {
	if !h.databaseAvailable() || senderAccountID <= 0 {
		return
	}
	nowMs := h.nowMillis()
	_ = h.svc.DB.WithContext(ctx).Exec(`
		UPDATE realtime_multi_live_invitations
		SET status = ?, handled_at = ?, updated_at = ?
		WHERE hall_id = ? AND sender_account_id = ? AND status = ?
	`, multiLiveInvitationCancelled, nowMs, nowMs, hallID, senderAccountID, multiLiveInvitationPending).Error
}

type multiLiveSenderProfile struct {
	AccountID              int64
	HashUserID             string
	DisplayName            string
	CharacterMasterID      int64
	DisplayAwakeningStatus bool
	PlayerRank             int32
	TrophyMasterID1        *int64
	TrophyMasterID2        *int64
	TrophyMasterID3        *int64
	IconFrameMasterID      int64
}

func (h *MultiLiveHub) loadSenderProfile(ctx context.Context, accountID int64) (*multiLiveSenderProfile, error) {
	var row struct {
		UserID                 int64  `gorm:"column:user_id"`
		HashUserID             string `gorm:"column:hash_user_id"`
		DisplayName            string `gorm:"column:display_name"`
		PlayerRank             int32  `gorm:"column:player_rank"`
		MainUCharacterID       int64  `gorm:"column:main_u_character_id"`
		TrophyMasterID1        *int64 `gorm:"column:trophy_master_id"`
		TrophyMasterID2        *int64 `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3        *int64 `gorm:"column:trophy_master_id_3"`
		IconFrameMasterID      *int64 `gorm:"column:icon_frame_master_id"`
		CharacterMasterID      *int64 `gorm:"column:character_master_id"`
		DisplayAwakeningStatus *bool  `gorm:"column:display_awakening_status"`
	}
	err := h.svc.DB.WithContext(ctx).Raw(`
		SELECT p.user_id, p.hash_user_id, p.display_name, p.player_rank, p.main_u_character_id,
		       p.trophy_master_id, p.trophy_master_id_2, p.trophy_master_id_3, p.icon_frame_master_id,
		       c.character_master_id, c.display_awakening_status
		FROM user_profiles p
		LEFT JOIN character_instances c ON c.id = p.main_u_character_id AND c.user_id = p.user_id
		WHERE p.user_id = ?
	`, accountID).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.UserID == 0 {
		return nil, fmt.Errorf("MultiLive sender profile not found")
	}
	profile := &multiLiveSenderProfile{
		AccountID:         row.UserID,
		HashUserID:        row.HashUserID,
		DisplayName:       row.DisplayName,
		PlayerRank:        row.PlayerRank,
		TrophyMasterID1:   row.TrophyMasterID1,
		TrophyMasterID2:   row.TrophyMasterID2,
		TrophyMasterID3:   row.TrophyMasterID3,
		IconFrameMasterID: 190001,
	}
	if row.CharacterMasterID != nil {
		profile.CharacterMasterID = *row.CharacterMasterID
	}
	if row.DisplayAwakeningStatus != nil {
		profile.DisplayAwakeningStatus = *row.DisplayAwakeningStatus
	}
	if row.IconFrameMasterID != nil {
		profile.IconFrameMasterID = *row.IconFrameMasterID
	}
	return profile, nil
}

func (h *MultiLiveHub) createFriendInvitations(
	ctx context.Context,
	sender *multiLiveSenderProfile,
	roomHallID string,
	roomHallType protocol.MultiLiveHallType,
	memberCount int,
	friendUserIDs []string,
) error {
	nowMs := h.nowMillis()
	expiresMs := nowMs + 120*1000
	multiLiveType := int32(protocol.MultiLiveTypes_Default)
	if roomHallType == protocol.MultiLiveHallType_TeamChallenge {
		multiLiveType = int32(protocol.MultiLiveTypes_TeamChallenge)
	}

	trimmed := make([]string, 0, len(friendUserIDs))
	seenIDs := make(map[string]struct{}, len(friendUserIDs))
	for _, raw := range friendUserIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, exists := seenIDs[id]; exists {
			continue
		}
		seenIDs[id] = struct{}{}
		trimmed = append(trimmed, id)
		if len(trimmed) >= 100 {
			break
		}
	}

	type recipientRow struct {
		AccountID    int64  `gorm:"column:account_id"`
		PublicUserID int64  `gorm:"column:public_user_id"`
		HashUserID   string `gorm:"column:hash_user_id"`
		DisplayName  string `gorm:"column:display_name"`
	}
	recipientsByAccount := make(map[int64]recipientRow)
	if len(trimmed) > 0 {
		var rows []recipientRow
		if err := h.svc.DB.WithContext(ctx).Raw(`
			SELECT a.id AS account_id, a.public_user_id, p.hash_user_id, p.display_name
			FROM social_friendships f
			JOIN auth_accounts a ON a.id = CASE
				WHEN f.lower_user_id = ? THEN f.higher_user_id
				ELSE f.lower_user_id
			END
			JOIN user_profiles p ON p.user_id = a.id
			WHERE (f.lower_user_id = ? OR f.higher_user_id = ?)
			  AND f.status = 2
			  AND (p.hash_user_id IN ? OR CAST(a.public_user_id AS TEXT) IN ?)
		`, sender.AccountID, sender.AccountID, sender.AccountID, trimmed, trimmed).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			recipientsByAccount[row.AccountID] = row
		}
	}

	for _, recipient := range recipientsByAccount {
		inviteIDBytes := make([]byte, 16)
		_, _ = rand.Read(inviteIDBytes)
		inviteID := "mli_" + hex.EncodeToString(inviteIDBytes)
		result := h.svc.DB.WithContext(ctx).Exec(`
			INSERT INTO realtime_multi_live_invitations (
				invite_id, recipient_account_id, sender_account_id, sender_hash_user_id,
				sender_name, character_master_id, display_awakening_status, player_rank,
				trophy_master_id_1, trophy_master_id_2, trophy_master_id_3,
				multi_live_type, hall_id, member_count_snapshot, icon_frame_master_id,
				status, invited_at, expires_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT DO NOTHING
		`,
			inviteID,
			recipient.AccountID,
			sender.AccountID,
			sender.HashUserID,
			sender.DisplayName,
			sender.CharacterMasterID,
			sender.DisplayAwakeningStatus,
			sender.PlayerRank,
			sender.TrophyMasterID1,
			sender.TrophyMasterID2,
			sender.TrophyMasterID3,
			multiLiveType,
			roomHallID,
			clampInt(memberCount, 0, 4),
			sender.IconFrameMasterID,
			multiLiveInvitationPending,
			nowMs,
			expiresMs,
			nowMs,
			nowMs,
		)
		if result.Error != nil {
			return result.Error
		}
	}
	return nil
}

func validTeamChallengeDifficulty(difficulty protocol.TeamChallengeDifficultyTypes) bool {
	return difficulty >= protocol.TeamChallengeDifficultyTypes_Easy &&
		difficulty <= protocol.TeamChallengeDifficultyTypes_Hard
}

func validTeamChallengeGoalType(goalType protocol.TeamChallengeGoalTypes) bool {
	switch goalType {
	case protocol.TeamChallengeGoalTypes_TotalScore,
		protocol.TeamChallengeGoalTypes_TotalCombo,
		protocol.TeamChallengeGoalTypes_TotalStarAct:
		return true
	default:
		return false
	}
}

func validClearLamp(clearLamp protocol.ClearLamps) bool {
	return clearLamp >= protocol.ClearLamps_None &&
		clearLamp <= protocol.ClearLamps_AllPerfectMulti3
}

func validComboType(comboType protocol.ComboTypes) bool {
	return comboType >= protocol.ComboTypes_None &&
		comboType <= protocol.ComboTypes_AllPerfect
}

func validTimingType(timingType protocol.TimingTypes) bool {
	return timingType >= protocol.TimingTypes_MISS &&
		timingType <= protocol.TimingTypes_PERFECT_STAR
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

type multiLiveMatchRecord struct {
	ID                          int64   `gorm:"column:id;primaryKey;autoIncrement"`
	MatchKey                    string  `gorm:"column:match_key;not null"`
	HallID                      string  `gorm:"column:hall_id;not null"`
	RoundNumber                 int32   `gorm:"column:round_number;not null"`
	MultiLiveType               int32   `gorm:"column:multi_live_type;not null"`
	HallType                    int32   `gorm:"column:hall_type;not null"`
	LiveSettingMasterID         int64   `gorm:"column:live_setting_master_id;not null"`
	IsPrivate                   bool    `gorm:"column:is_private;not null"`
	HostAccountID               *int64  `gorm:"column:host_account_id"`
	SelectedMusicID             int64   `gorm:"column:selected_music_id;not null"`
	TeamChallengeGoalDifficulty *int32  `gorm:"column:team_challenge_goal_difficulty"`
	MemberCount                 int32   `gorm:"column:member_count;not null"`
	ExpectedResultCount         int32   `gorm:"column:expected_result_count;not null"`
	ReceivedResultCount         int32   `gorm:"column:received_result_count;not null"`
	Status                      int32   `gorm:"column:status;not null"`
	SettlementStatus            int32   `gorm:"column:settlement_status;not null"`
	SettlementAttempts          int32   `gorm:"column:settlement_attempts;not null"`
	SettlementError             *string `gorm:"column:settlement_error"`
	CreatedAt                   int64   `gorm:"column:created_at;not null"`
	StartedAt                   *int64  `gorm:"column:started_at"`
	ResultDeadlineAt            *int64  `gorm:"column:result_deadline_at"`
	CompletedAt                 *int64  `gorm:"column:completed_at"`
	AbortedAt                   *int64  `gorm:"column:aborted_at"`
	UpdatedAt                   int64   `gorm:"column:updated_at;not null"`
}

func (multiLiveMatchRecord) TableName() string { return "realtime_multi_live_matches" }

type multiLiveMatchMemberRecord struct {
	MatchID                  int64   `gorm:"column:match_id;primaryKey"`
	MemberID                 int32   `gorm:"column:member_id;primaryKey"`
	AccountID                *int64  `gorm:"column:account_id"`
	HashUserID               string  `gorm:"column:hash_user_id;not null"`
	UserName                 string  `gorm:"column:user_name;not null"`
	UserNamePlateColorID     int64   `gorm:"column:user_name_plate_color_id;not null"`
	LeaderMCharacterID       int64   `gorm:"column:leader_m_character_id;not null"`
	LeaderTalentStage        int32   `gorm:"column:leader_talent_stage;not null"`
	LeaderMNameColorID       *int64  `gorm:"column:leader_m_name_color_id"`
	LeaderMNamePlateID       *int64  `gorm:"column:leader_m_name_plate_id"`
	LeaderMTrophyID1         *int64  `gorm:"column:leader_m_trophy_id_1"`
	LeaderMTrophyID2         *int64  `gorm:"column:leader_m_trophy_id_2"`
	LeaderMTrophyID3         *int64  `gorm:"column:leader_m_trophy_id_3"`
	LeaderDisplayAwakening   bool    `gorm:"column:leader_display_awakening;not null"`
	LeaderMNameplateDetailID *int64  `gorm:"column:leader_m_nameplate_detail_id"`
	LeaderTotalStatus        int32   `gorm:"column:leader_total_status;not null"`
	LeaderMNameBaseColorID   int64   `gorm:"column:leader_m_name_base_color_id;not null"`
	SelectedMusicID          int64   `gorm:"column:selected_music_id;not null"`
	IsRandomMusic            bool    `gorm:"column:is_random_music;not null"`
	Difficulty               int32   `gorm:"column:difficulty;not null"`
	IsAFK                    bool    `gorm:"column:is_afk;not null"`
	Score                    *int64  `gorm:"column:score"`
	ClearLamp                *int32  `gorm:"column:clear_lamp"`
	MaxCombo                 *int32  `gorm:"column:max_combo"`
	IsExitGame               bool    `gorm:"column:is_exit_game;not null"`
	IsMVP                    bool    `gorm:"column:is_mvp;not null"`
	ResultSubmissionKey      *string `gorm:"column:result_submission_key"`
	ResultSubmittedAt        *int64  `gorm:"column:result_submitted_at"`
	FinalResultEnteredAt     *int64  `gorm:"column:final_result_entered_at"`
	DisconnectedAt           *int64  `gorm:"column:disconnected_at"`
	CreatedAt                int64   `gorm:"column:created_at;not null"`
	UpdatedAt                int64   `gorm:"column:updated_at;not null"`
}

func (multiLiveMatchMemberRecord) TableName() string { return "realtime_multi_live_match_members" }

type multiLiveMatchTimingCountRecord struct {
	MatchID     int64 `gorm:"column:match_id;primaryKey"`
	MemberID    int32 `gorm:"column:member_id;primaryKey"`
	TimingType  int32 `gorm:"column:timing_type;primaryKey"`
	TimingCount int32 `gorm:"column:timing_count;not null"`
}

func (multiLiveMatchTimingCountRecord) TableName() string {
	return "realtime_multi_live_match_timing_counts"
}

type multiLiveTeamChallengeSelectionRecord struct {
	MatchID                int64  `gorm:"column:match_id;primaryKey"`
	MemberID               int32  `gorm:"column:member_id;primaryKey"`
	Difficulty             int32  `gorm:"column:difficulty;not null"`
	MCharacterID           int64  `gorm:"column:m_character_id;not null"`
	TalentStage            int32  `gorm:"column:talent_stage;not null"`
	MNameColorID           *int64 `gorm:"column:m_name_color_id"`
	MNamePlateID           *int64 `gorm:"column:m_name_plate_id"`
	MTrophyID1             *int64 `gorm:"column:m_trophy_id_1"`
	MTrophyID2             *int64 `gorm:"column:m_trophy_id_2"`
	MTrophyID3             *int64 `gorm:"column:m_trophy_id_3"`
	DisplayAwakeningStatus bool   `gorm:"column:display_awakening_status;not null"`
	MNameplateDetailID     *int64 `gorm:"column:m_nameplate_detail_id"`
	TotalStatus            int32  `gorm:"column:total_status;not null"`
	MNameBaseColorID       int64  `gorm:"column:m_name_base_color_id;not null"`
	PartyID                *int64 `gorm:"column:party_id"`
	SelectedAt             int64  `gorm:"column:selected_at;not null"`
}

func (multiLiveTeamChallengeSelectionRecord) TableName() string {
	return "realtime_multi_live_team_challenge_member_selections"
}

type multiLiveTeamChallengeResultRecord struct {
	MatchID               int64 `gorm:"column:match_id;primaryKey"`
	TeamChallengeMasterID int64 `gorm:"column:team_challenge_master_id;not null"`
	GoalValue             int64 `gorm:"column:goal_value;not null"`
	ActualGoalValue       int64 `gorm:"column:actual_goal_value;not null"`
	IsCleared             bool  `gorm:"column:is_cleared;not null"`
	CreatedAt             int64 `gorm:"column:created_at;not null"`
}

func (multiLiveTeamChallengeResultRecord) TableName() string {
	return "realtime_multi_live_team_challenge_results"
}
