package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	Required int32
	Current  int32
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

// StartLive creates an active live_sessions row and optionally consumes stamina.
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
	if userID <= 0 || liveMasterID < 0 {
		return nil, nil, ErrLiveInvalidArgument
	}
	now := s.nowMs()
	var payloadJSON *string
	if payload != nil {
		if raw, err := json.Marshal(payload); err == nil {
			str := string(raw)
			payloadJSON = &str
		}
	}

	var updatedProfile *model.UserProfile
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		if useStamina && staminaRatio > 0 {
			var profile model.UserProfile
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("user_id = ?", userID).First(&profile).Error; err == nil {
				required := staminaRatio
				if profile.CurrentStamina < required {
					return &InsufficientStaminaError{
						Required: required,
						Current:  profile.CurrentStamina,
					}
				}
				profile.CurrentStamina -= required
				profile.UpdatedAt = now
				profile.Revision++
				if err := tx.Save(&profile).Error; err != nil {
					return err
				}
				updatedProfile = &profile
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}

		sess := model.LiveSession{
			ID:           newOpaqueID("live_"),
			UserID:       userID,
			LiveMasterID: liveMasterID,
			PartyID:      partyID,
			Mode:         mode,
			Status:       liveSessionStatusActive,
			PayloadJSON:  payloadJSON,
			StartedAt:    now,
		}
		return tx.Create(&sess).Error
	})
	if err != nil {
		return nil, nil, err
	}

	return EmptyLiveUnit(now), updatedProfile, nil
}

// StartTripleCastLive creates a triple-cast live session and returns empty ordered LiveUnits.
func (s *LiveService) StartTripleCastLive(
	ctx context.Context,
	userID int64,
	liveMasterID int64,
	tripleCastMasterID int64,
) (*protocol.StartTripleCastLiveResult, error) {
	if userID <= 0 || liveMasterID <= 0 || tripleCastMasterID <= 0 {
		return nil, ErrLiveInvalidArgument
	}
	now := s.nowMs()
	raw, _ := json.Marshal(map[string]int64{
		"mLiveId":       liveMasterID,
		"mTripleCastId": tripleCastMasterID,
	})
	payloadStr := string(raw)
	sess := model.LiveSession{
		ID:           newOpaqueID("tc_"),
		UserID:       userID,
		LiveMasterID: liveMasterID,
		PartyID:      0,
		Mode:         LiveModeTripleCast,
		Status:       liveSessionStatusActive,
		PayloadJSON:  &payloadStr,
		StartedAt:    now,
	}
	if err := s.c.DB.WithContext(ctx).Create(&sess).Error; err != nil {
		return nil, err
	}
	return &protocol.StartTripleCastLiveResult{
		LiveUnits: []*protocol.LiveUnitWithOrder{},
	}, nil
}

// FinishLive completes the caller's latest active live session and persists a live_results row.
func (s *LiveService) FinishLive(
	ctx context.Context,
	userID int64,
	score int64,
	maxCombo int32,
	isCleared bool,
) (*protocol.FinishLiveResult, error) {
	now := s.nowMs()
	var isHighScore bool
	clearLamp := protocol.ClearLamps_None
	if isCleared {
		clearLamp = protocol.ClearLamps_Clear
	}

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var sess model.LiveSession
		var sessID *string
		liveMasterID := int64(0)
		err := tx.Where("user_id = ? AND status = ?", userID, liveSessionStatusActive).
			Order("started_at DESC").First(&sess).Error
		if err == nil {
			sessID = &sess.ID
			liveMasterID = sess.LiveMasterID
			if err := tx.Model(&sess).Updates(map[string]any{
				"status":      liveSessionStatusFinished,
				"finished_at": now,
			}).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		var prevBest model.LiveResult
		prevErr := tx.Where("user_id = ? AND live_master_id = ?", userID, liveMasterID).
			Order("score DESC").First(&prevBest).Error
		if errors.Is(prevErr, gorm.ErrRecordNotFound) || (prevErr == nil && score > prevBest.Score) {
			isHighScore = true
		}

		res := model.LiveResult{
			UserID:       userID,
			SessionID:    sessID,
			LiveMasterID: liveMasterID,
			Score:        score,
			MaxCombo:     maxCombo,
			ClearType:    int32(clearLamp),
			CreatedAt:    now,
		}
		return tx.Create(&res).Error
	})
	if err != nil {
		return nil, err
	}

	return &protocol.FinishLiveResult{
		LeagueRewards:     []*protocol.ReceivedThing{},
		ClearLamp:         clearLamp,
		RateGrade:         protocol.AchievementRateGrades_None,
		IsHighScore:       isHighScore,
		AuditionRewards:   []*protocol.ReceivedThing{},
		StoryEventRewards: []*protocol.ReceivedThing{},
	}, nil
}

// FinishAnotherNotationLive completes an another-notation live run.
func (s *LiveService) FinishAnotherNotationLive(
	ctx context.Context,
	userID int64,
	anotherNotationMasterID int64,
) (*protocol.FinishLiveResult, error) {
	now := s.nowMs()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var sess model.LiveSession
		var sessID *string
		err := tx.Where("user_id = ? AND status = ?", userID, liveSessionStatusActive).
			Order("started_at DESC").First(&sess).Error
		if err == nil {
			sessID = &sess.ID
			if err := tx.Model(&sess).Updates(map[string]any{
				"status":      liveSessionStatusFinished,
				"finished_at": now,
			}).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		return tx.Create(&model.LiveResult{
			UserID:       userID,
			SessionID:    sessID,
			LiveMasterID: anotherNotationMasterID,
			Score:        0,
			MaxCombo:     0,
			ClearType:    int32(protocol.ClearLamps_Clear),
			CreatedAt:    now,
		}).Error
	})
	if err != nil {
		return nil, err
	}

	return &protocol.FinishLiveResult{
		LeagueRewards:     []*protocol.ReceivedThing{},
		ClearLamp:         protocol.ClearLamps_Clear,
		RateGrade:         protocol.AchievementRateGrades_None,
		AuditionRewards:   []*protocol.ReceivedThing{},
		StoryEventRewards: []*protocol.ReceivedThing{},
	}, nil
}

// RetireLive marks all active live sessions for userID as retired.
func (s *LiveService) RetireLive(ctx context.Context, userID int64) (bool, error) {
	now := s.nowMs()
	err := s.c.DB.WithContext(ctx).
		Model(&model.LiveSession{}).
		Where("user_id = ? AND status = ?", userID, liveSessionStatusActive).
		Updates(map[string]any{
			"status":      liveSessionStatusRetired,
			"finished_at": now,
		}).Error
	if err != nil {
		return false, err
	}
	return true, nil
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
	var rows []model.LiveResult
	if err := s.c.DB.WithContext(ctx).
		Where("live_master_id = ?", musicCourseID).
		Order("score DESC, created_at ASC").
		Limit(50).
		Find(&rows).Error; err != nil {
		return []*protocol.CourseRankingResult{}, err
	}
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
	var best model.LiveResult
	err := s.c.DB.WithContext(ctx).
		Where("user_id = ?", userID).
		Order("clear_type DESC").
		First(&best).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &protocol.UpdateClearLampResult{ClearLamp: protocol.ClearLamps_None}, nil
	}
	if err != nil {
		return nil, err
	}
	return &protocol.UpdateClearLampResult{ClearLamp: protocol.ClearLamps(best.ClearType)}, nil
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
	return &protocol.MusicCourseRandomSelectResult{
		Details: []*protocol.MusicCourseRandomSelectResultDetail{},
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
