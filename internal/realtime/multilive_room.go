package realtime

import (
	"fmt"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"sort"
	"time"
)

/////////////////// MultiLive Room State And Transitions ///////////////////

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
