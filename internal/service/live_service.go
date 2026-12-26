package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Domain errors returned by LiveService.
var (
	ErrLiveInvalidArgument     = errors.New("invalid argument")
	ErrLiveNotFound            = errors.New("not found")
	ErrLiveConflict            = errors.New("conflict")
	ErrLiveInsufficientStamina = errors.New("insufficient stamina")
)

const (
	liveSessionStatusActive   int32 = 0
	liveSessionStatusFinished int32 = 1
	liveSessionStatusRetired  int32 = 2

	LiveModeNormal      int32 = 0
	LiveModeLesson      int32 = 1
	LiveModeGhost       int32 = 2
	LiveModeMultiLive   int32 = 3
	LiveModeConcert     int32 = 4
	LiveModeBonus       int32 = 5
	LiveModeTripleCast  int32 = 6
	LiveModeMusicCourse int32 = 7
	LiveModeTrialParty  int32 = 8
	LiveModeTournament  int32 = 9
	LiveModeMultiRoom   int32 = 10
)

// InsufficientStaminaError carries stamina deficit metadata for fault responses.
type InsufficientStaminaError struct {
	Required    int32
	Current     int32
	UpdatedUser *protocol.User
}

func (e *InsufficientStaminaError) Error() string {
	return fmt.Sprintf("Required stamina: %d; current stamina: %d.", e.Required, e.Current)
}

func (e *InsufficientStaminaError) Unwrap() error {
	return ErrLiveInsufficientStamina
}

// LiveService encapsulates database-backed live, audition, league, triple cast,
// and multi-room operations.
type LiveService struct {
	c *Container
}

// NewLiveService constructs a LiveService backed by Container.
func NewLiveService(c *Container) *LiveService {
	return &LiveService{c: c}
}

func (s *LiveService) nowMs() int64 {
	if s.c != nil && s.c.Clock != nil {
		return s.c.Clock.NowUTC().UnixMilli()
	}
	return time.Now().UTC().UnixMilli()
}

func newOpaqueID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func EmptyLiveUnit(activeLiveID int64) *protocol.LiveUnit {
	return &protocol.LiveUnit{
		Actors:         map[int32]*protocol.Actor{},
		TimeEvents:     map[int32]*protocol.TimingEvent{},
		PossibleSenses: []*protocol.Sense{},
		StartEffects:   []*protocol.Effect{},
		StarAct: &protocol.StarAct{
			EffectBranches: []*protocol.EffectBranch{},
		},
		UActiveLiveId: activeLiveID,
	}
}

func EmptyLiveTimeEvent() *protocol.LiveTimeEvent {
	return &protocol.LiveTimeEvent{
		Timings:   []*protocol.SenseTimingEvent{},
		CoolTimes: []*protocol.SenseCoolTime{},
	}
}

func EmptyAuditionClearedInfo() *protocol.AuditionClearedInformationResult {
	return &protocol.AuditionClearedInformationResult{
		PartiesPhases: []*protocol.AuditionClearedInformationParties{},
	}
}

func EmptyAuditionParty() *protocol.AuditionClearParty {
	return &protocol.AuditionClearParty{
		Slots:      []*protocol.AuditionClearPartySlot{},
		UserName:   "",
		PlayerRank: "",
	}
}

func EmptyLeagueReceiveResults() *protocol.LeagueReceiveResults {
	return &protocol.LeagueReceiveResults{
		ClassRewardReceivedThings:        []*protocol.ReceivedThing{},
		ClassRewardType:                  protocol.LeagueClassChangeTypes_None,
		FirstAchieveReceivedThings:       []*protocol.ReceivedThing{},
		GroupRankReceivedThings:          []*protocol.ReceivedThing{},
		IsFirstTimeEnrolledClass:         false,
		AllClassGlobalRankReceivedThings: []*protocol.ReceivedThing{},
	}
}

func EmptyMultiRoomDetail() *protocol.MultiRoomDetailResult {
	return &protocol.MultiRoomDetailResult{
		MultiRoomInformationResult: &protocol.MultiRoomInformationResult{
			HashedMultiRoomId: "",
			RoomName:          "",
		},
		MultiRoomRankings: []*protocol.MultiRoomRanking{},
		IsFinished:        true,
		Password:          "",
	}
}

// StartLive creates an active live_sessions row and consumes stamina according to C# LiveStartService.
func (s *LiveService) StartLive(
	ctx context.Context,
	userID int64,
	liveMasterID int64,
	partyID int64,
	mode int32,
	useStamina bool,
	staminaRatio int32,
	payload any,
) (*protocol.LiveUnit, *model.UserProfile, error) {
	if err := s.validateLiveStartRequest(ctx, userID, liveMasterID, partyID, mode, payload); err != nil {
		return nil, nil, err
	}
	unit, profile, err := s.startLiveSession(ctx, userID, liveMasterID, partyID, mode, useStamina, staminaRatio, payload)
	if err != nil {
		var staminaErr *InsufficientStaminaError
		if errors.As(err, &staminaErr) {
			u := s.LiveStartUser(ctx, userID)
			if u != nil {
				u.CurrentStamina = staminaErr.Current
			}
			staminaErr.UpdatedUser = u
		}
		return nil, nil, err
	}
	return unit, profile, nil
}

func (s *LiveService) validateLiveStartRequest(ctx context.Context, userID, liveMasterID, partyID int64, mode int32, payload any) error {
	if userID <= 0 || s.c == nil || s.c.DB == nil {
		return ErrLiveInvalidArgument
	}
	if mode != LiveModeNormal && mode != LiveModeBonus && mode != LiveModeConcert {
		return nil
	}
	liveSettingID := int64(0)
	switch p := payload.(type) {
	case *protocol.StartLivePayload:
		if p != nil {
			liveSettingID = p.LiveSettingMasterId
		}
	case protocol.StartLivePayload:
		liveSettingID = p.LiveSettingMasterId
	}
	if partyID <= 0 || liveMasterID <= 0 || liveSettingID <= 0 {
		return ErrLiveInvalidArgument
	}
	md := s.masterDB()
	live := findLiveMaster(md, liveMasterID)
	if live == nil || live.MusicMasterId <= 0 || findMusicMaster(md, live.MusicMasterId) == nil {
		return ErrLiveInvalidArgument
	}
	if live.Difficulty <= protocol.MusicDifficulties_None || md == nil || md.LiveSettingMaster == nil {
		return ErrLiveInvalidArgument
	}
	if _, ok := md.LiveSettingMaster.Find(liveSettingID); !ok {
		return ErrLiveInvalidArgument
	}
	accountID, err := s.resolveAccountID(ctx, s.c.DB, userID)
	if err != nil {
		return err
	}
	var partyRows []struct {
		ID int64 `gorm:"column:id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT id FROM parties WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`,
		accountID, partyID,
	).Scan(&partyRows).Error; err != nil || len(partyRows) == 0 {
		return ErrLiveInvalidArgument
	}
	var slotCount, distinctPos int64
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT COUNT(*), COUNT(DISTINCT position) FROM party_slots WHERE party_id = ?`,
		partyRows[0].ID,
	).Row().Scan(&slotCount, &distinctPos); err != nil {
		return err
	}
	if slotCount != 5 || distinctPos != 5 {
		return ErrLiveInvalidArgument
	}
	var emptySlots int64
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM party_slots ps
		 JOIN character_instances ci ON ci.id = ps.character_instance_id
		 WHERE ps.party_id = ? AND (ci.user_id <> ? OR ci.character_master_id <= 0 OR COALESCE(ci.character_base_master_id, 0) <= 0)`,
		partyRows[0].ID, accountID,
	).Row().Scan(&emptySlots); err != nil {
		return err
	}
	if emptySlots > 0 {
		return ErrLiveInvalidArgument
	}
	return nil
}

// LiveStartUser builds the protocol User projection for the caller's current state.
func (s *LiveService) LiveStartUser(ctx context.Context, userID int64) *protocol.User {
	accountID, err := s.resolveAccountID(ctx, s.c.DB, userID)
	if err != nil {
		return nil
	}
	var prof model.UserProfile
	if err := s.c.DB.WithContext(ctx).Where("user_id = ?", accountID).First(&prof).Error; err != nil {
		return nil
	}
	var wallets []model.AssetWallet
	_ = s.c.DB.WithContext(ctx).Where("user_id = ?", accountID).Find(&wallets).Error
	return ToProtocolUser(&prof, wallets)
}

// StartTripleCastLive creates a triple-cast live session with three ordered party LiveUnits.
func (s *LiveService) StartTripleCastLive(
	ctx context.Context,
	userID int64,
	liveMasterID int64,
	tripleCastMasterID int64,
) (*protocol.StartTripleCastLiveResult, error) {
	return s.startTripleCastSession(ctx, userID, liveMasterID, tripleCastMasterID)
}

// FinishLive completes the caller's latest live session and runs full Live settlement.
func (s *LiveService) FinishLive(
	ctx context.Context,
	userID int64,
	score int64,
	maxCombo int32,
	isCleared bool,
) (*protocol.FinishLiveResult, error) {
	if userID <= 0 || score < 0 || maxCombo < 0 {
		return nil, ErrLiveInvalidArgument
	}
	return s.finishLiveCore(ctx, userID, &finishLiveInput{
		Score:     score,
		MaxCombo:  maxCombo,
		IsCleared: isCleared,
	})
}

// FinishAnotherNotationLive completes an another-notation live run.
func (s *LiveService) FinishAnotherNotationLive(
	ctx context.Context,
	userID int64,
	anotherNotationMasterID int64,
) (*protocol.FinishLiveResult, error) {
	return s.finishAnotherNotationSession(ctx, userID, anotherNotationMasterID, nil)
}

// RetireLive marks all active live sessions for userID as retired.
func (s *LiveService) RetireLive(ctx context.Context, userID int64) (bool, error) {
	return s.retireLiveSessions(ctx, userID)
}

// EditBookmark upserts the caller's music bookmark flag in music_states.
func (s *LiveService) EditBookmark(ctx context.Context, userID, musicMasterID int64, bookmarkFlag int32) (bool, error) {
	if userID <= 0 || musicMasterID <= 0 || bookmarkFlag < 0 || (bookmarkFlag & ^int32(7)) != 0 {
		return false, ErrLiveInvalidArgument
	}
	now := s.nowMs()
	row := model.MusicState{
		UserID:        userID,
		MusicMasterID: musicMasterID,
		IsUnlocked:    true,
		IsBookmarked:  bookmarkFlag != 0,
		UpdatedAt:     now,
	}
	err := s.c.DB.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "music_master_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"is_bookmarked", "updated_at"}),
		}).
		Create(&row).Error
	if err != nil {
		return false, err
	}
	return true, nil
}

// GetCourseRanking returns top recorded live_results entries formatted as CourseRankingResult.
func (s *LiveService) GetCourseRanking(ctx context.Context, musicCourseID int64) ([]*protocol.CourseRankingResult, error) {
	if musicCourseID <= 0 {
		return []*protocol.CourseRankingResult{}, ErrLiveInvalidArgument
	}
	type courseRow struct {
		Score     int64 `gorm:"column:score"`
		CreatedAt int64 `gorm:"column:accepted_at"`
		UserID    int64 `gorm:"column:public_user_id"`
	}
	var rows []courseRow
	_ = s.c.DB.WithContext(ctx).Raw(`
		SELECT r.score, r.accepted_at, COALESCE(a.public_user_id, r.user_id) AS public_user_id
		FROM live_results r
		LEFT JOIN auth_accounts a ON a.id = r.user_id
		WHERE r.live_master_id = ? OR r.session_id IN (SELECT id FROM live_sessions WHERE live_master_id = ?)
		ORDER BY r.score DESC, r.accepted_at ASC
		LIMIT 50
	`, musicCourseID, musicCourseID).Scan(&rows).Error
	out := make([]*protocol.CourseRankingResult, 0, len(rows))
	for i, r := range rows {
		out = append(out, &protocol.CourseRankingResult{
			Rank:   int32(i + 1),
			UserId: r.UserID,
			CourseResult: &protocol.CourseResult{
				TotalAchievementRatePercentRecord: "0",
				BestRecordChallengeCount:          1,
				BestRecordDate:                    time.UnixMilli(r.CreatedAt).UTC(),
			},
		})
	}
	return out, nil
}

// GetMultiLiveInformation returns score buckets for a multi-live session.
func (s *LiveService) GetMultiLiveInformation(ctx context.Context, multiLiveID int64) (*protocol.MultiLiveInformation, error) {
	if multiLiveID <= 0 {
		return nil, ErrLiveInvalidArgument
	}
	return &protocol.MultiLiveInformation{
		Scores: map[int32][]*protocol.AdditionalScore{},
	}, nil
}

// UpdateClearLamp returns the best clear lamp recorded for userID.
func (s *LiveService) UpdateClearLamp(ctx context.Context, userID, multiLiveID int64) (*protocol.UpdateClearLampResult, error) {
	if multiLiveID <= 0 {
		return nil, ErrLiveInvalidArgument
	}
	accountID, err := s.resolveAccountID(ctx, s.c.DB, userID)
	if err != nil {
		return nil, err
	}
	var best int32
	if err := s.c.DB.WithContext(ctx).Raw(`SELECT COALESCE(MAX(clear_lamp), 0) FROM live_stage_states WHERE user_id = ?`, accountID).Row().Scan(&best); err != nil {
		return &protocol.UpdateClearLampResult{ClearLamp: protocol.ClearLamps_None}, nil
	}
	return &protocol.UpdateClearLampResult{ClearLamp: protocol.ClearLamps(best)}, nil
}

// MatchingGhostLive returns a default ghost live matching response.
func (s *LiveService) MatchingGhostLive(ctx context.Context, userID int64) (*protocol.GhostLiveResult, error) {
	return &protocol.GhostLiveResult{
		MatchingResult: protocol.MatchingResult_Draw,
	}, nil
}

// SelectMusicCourseRandomMusic selects random music details for a course.
func (s *LiveService) SelectMusicCourseRandomMusic(musicCourseMasterID int64) (*protocol.MusicCourseRandomSelectResult, error) {
	if musicCourseMasterID <= 0 {
		return nil, ErrLiveInvalidArgument
	}
	md := s.masterDB()
	if md == nil || md.MusicCourseMaster == nil {
		return nil, ErrLiveNotFound
	}
	course, ok := md.MusicCourseMaster.Find(musicCourseMasterID)
	if !ok {
		return nil, ErrLiveNotFound
	}
	groups := make(map[int32][]int64)
	order := make([]int32, 0)
	for _, detail := range course.Details {
		if detail == nil || detail.LiveMasterId == nil || *detail.LiveMasterId <= 0 || detail.SetListNumber < 0 {
			continue
		}
		if _, seen := groups[detail.SetListNumber]; !seen {
			order = append(order, detail.SetListNumber)
		}
		groups[detail.SetListNumber] = append(groups[detail.SetListNumber], *detail.LiveMasterId)
	}
	if len(groups) == 0 {
		return nil, ErrLiveConflict
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	details := make([]*protocol.MusicCourseRandomSelectResultDetail, 0, len(order))
	for _, setListNumber := range order {
		pool := groups[setListNumber]
		chosen := pool[0]
		if len(pool) > 1 {
			var raw [4]byte
			if _, err := rand.Read(raw[:]); err == nil {
				n := uint32(raw[0])<<24 | uint32(raw[1])<<16 | uint32(raw[2])<<8 | uint32(raw[3])
				chosen = pool[int(n)%len(pool)]
			}
		}
		details = append(details, &protocol.MusicCourseRandomSelectResultDetail{
			SetListNumber: setListNumber,
			LiveMasterId:  chosen,
		})
	}
	return &protocol.MusicCourseRandomSelectResult{
		Details: details,
	}, nil
}

// GetLeagueTopMenuInformation returns a default LeagueTopMenuInformationResult.
func (s *LiveService) GetLeagueTopMenuInformation(ctx context.Context, userID int64) *protocol.LeagueTopMenuInformationResult {
	now := time.UnixMilli(s.nowMs()).UTC()
	return &protocol.LeagueTopMenuInformationResult{
		DisplayStartAt:  now,
		CountingStartAt: now,
		DisplayEndAt:    now.Add(7 * 24 * time.Hour),
	}
}

func (s *LiveService) roomToInfo(r model.MultiRoom) *protocol.MultiRoomInformationResult {
	start := time.UnixMilli(r.CreatedAt).UTC()
	return &protocol.MultiRoomInformationResult{
		HashedMultiRoomId: r.ID,
		RoomName:          r.ID,
		PlayMode:          protocol.MultiRoomPlayModes(r.RoomType),
		JoinedMemberCount: 1,
		CanJoinMaxMember:  r.MaxMembers,
		StartDate:         start,
		EndDate:           start.Add(24 * time.Hour),
	}
}

// CreateMultiRoom inserts a new open multi_rooms record.
func (s *LiveService) CreateMultiRoom(
	ctx context.Context,
	userID int64,
	req protocol.CreateMultiRoomPayload,
) (*protocol.MultiRoomCreateResult, error) {
	if req.CanJoinMaxMember <= 0 {
		req.CanJoinMaxMember = 4
	}
	now := s.nowMs()
	roomID := newOpaqueID("mr_")
	room := model.MultiRoom{
		ID:         roomID,
		HostUserID: userID,
		RoomType:   int32(req.PlayMode),
		Status:     0,
		MaxMembers: req.CanJoinMaxMember,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.c.DB.WithContext(ctx).Create(&room).Error; err != nil {
		return nil, err
	}
	info := s.roomToInfo(room)
	if req.RoomName != "" {
		info.RoomName = req.RoomName
	}
	info.LiveMasterId1 = req.LiveMasterId1
	info.LiveMasterId2 = req.LiveMasterId2
	info.LiveMasterId3 = req.LiveMasterId3
	info.HasPassword = req.Password != ""
	if !req.StartDate.IsZero() {
		info.StartDate = req.StartDate.UTC()
	}
	if !req.EndDate.IsZero() {
		info.EndDate = req.EndDate.UTC()
	}
	return &protocol.MultiRoomCreateResult{
		HashedMultiRoomId: roomID,
		RoomDetail: &protocol.MultiRoomDetailResult{
			MultiRoomInformationResult: info,
			MultiRoomRankings:          []*protocol.MultiRoomRanking{},
			IsFinished:                 false,
			Password:                   req.Password,
		},
	}, nil
}

// ListMultiRooms returns open multi rooms hosted by or visible to the user.
func (s *LiveService) ListMultiRooms(ctx context.Context, userID int64) ([]*protocol.MultiRoomInformationResult, error) {
	var rows []model.MultiRoom
	if err := s.c.DB.WithContext(ctx).
		Where("status = 0 AND host_user_id = ?", userID).
		Order("created_at DESC").
		Limit(50).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.MultiRoomInformationResult, 0, len(rows))
	for _, r := range rows {
		out = append(out, s.roomToInfo(r))
	}
	return out, nil
}

// GetMultiRoomDetail fetches a multi room by ID.
func (s *LiveService) GetMultiRoomDetail(ctx context.Context, roomID string) (*protocol.MultiRoomDetailResult, error) {
	if roomID == "" {
		return nil, ErrLiveInvalidArgument
	}
	var room model.MultiRoom
	if err := s.c.DB.WithContext(ctx).Where("id = ?", roomID).First(&room).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrLiveNotFound
		}
		return nil, err
	}
	return &protocol.MultiRoomDetailResult{
		MultiRoomInformationResult: s.roomToInfo(room),
		MultiRoomRankings:          []*protocol.MultiRoomRanking{},
		IsFinished:                 room.Status != 0,
	}, nil
}

// JoinMultiRoom validates that the target multi room exists and is open.
func (s *LiveService) JoinMultiRoom(ctx context.Context, roomID string) (bool, error) {
	if roomID == "" {
		return false, ErrLiveInvalidArgument
	}
	var room model.MultiRoom
	if err := s.c.DB.WithContext(ctx).Where("id = ? AND status = 0", roomID).First(&room).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// ReleaseMultiRoom closes a multi room owned by hostUserID.
func (s *LiveService) ReleaseMultiRoom(ctx context.Context, hostUserID int64, roomID string) (bool, error) {
	if roomID == "" {
		return false, ErrLiveInvalidArgument
	}
	res := s.c.DB.WithContext(ctx).
		Model(&model.MultiRoom{}).
		Where("id = ? AND host_user_id = ?", roomID, hostUserID).
		Updates(map[string]any{"status": 1, "updated_at": s.nowMs()})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// ResignMultiRoom records a resignation check for the given room ID.
func (s *LiveService) ResignMultiRoom(ctx context.Context, roomID string) (bool, error) {
	if roomID == "" {
		return false, ErrLiveInvalidArgument
	}
	return true, nil
}

// SearchMultiRooms lists open multi rooms filtered optionally by room ID.
func (s *LiveService) SearchMultiRooms(ctx context.Context, hashedRoomID string) ([]*protocol.MultiRoomInformationResult, error) {
	q := s.c.DB.WithContext(ctx).Where("status = 0")
	if hashedRoomID != "" {
		q = q.Where("id = ?", hashedRoomID)
	}
	var rows []model.MultiRoom
	if err := q.Order("created_at DESC").Limit(50).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.MultiRoomInformationResult, 0, len(rows))
	for _, r := range rows {
		out = append(out, s.roomToInfo(r))
	}
	return out, nil
}
