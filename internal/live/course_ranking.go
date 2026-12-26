// Package live implements Lives vertical slices including start, finish, scoring, and rewards.

package live

import (
	"context"
	"crypto/rand"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm/clause"
)

/////////////////// Course Ranking and Music Course Selection ///////////////////

// GetCourseRanking returns top recorded live_results entries formatted as CourseRankingResult.
func (s *Service) GetCourseRanking(ctx context.Context, musicCourseID int64) ([]*protocol.CourseRankingResult, error) {
	if musicCourseID <= 0 {
		return []*protocol.CourseRankingResult{}, ErrLiveInvalidArgument
	}
	type courseRow struct {
		Score     int64 `gorm:"column:score"`
		CreatedAt int64 `gorm:"column:accepted_at"`
		UserID    int64 `gorm:"column:public_user_id"`
	}
	var rows []courseRow
	_ = s.Deps.DB.WithContext(ctx).Raw(`
		SELECT r.score, r.accepted_at, COALESCE(a.public_user_id, r.user_id) AS public_user_id
		FROM live_results r
		LEFT JOIN auth_accounts a ON a.id = r.user_id
		WHERE r.live_master_id = ? OR r.session_id IN (SELECT id FROM live_sessions WHERE live_master_id = ?)
		ORDER BY r.score DESC, r.accepted_at ASC
		LIMIT 50
	`, musicCourseID, musicCourseID).Scan(&rows).Error
	out := make([]*protocol.CourseRankingResult, 0, len(rows))
	for i, r := range rows {
		out = append(out, &protocol.CourseRankingResult{Rank: int32(i + 1), UserId: r.UserID, CourseResult: &protocol.CourseResult{TotalAchievementRatePercentRecord: "0", BestRecordChallengeCount: 1, BestRecordDate: time.UnixMilli(r.CreatedAt).UTC()}})
	}
	return out, nil
}

// SelectMusicCourseRandomMusic selects random music details for a course.
func (s *Service) SelectMusicCourseRandomMusic(musicCourseMasterID int64) (*protocol.MusicCourseRandomSelectResult, error) {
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
	sort.Slice(order, func(i, j int) bool {
		return order[i] < order[j]
	})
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
		details = append(details, &protocol.MusicCourseRandomSelectResultDetail{SetListNumber: setListNumber, LiveMasterId: chosen})
	}
	return &protocol.MusicCourseRandomSelectResult{Details: details}, nil
}

func isCustomLiveMarker(marker int64) bool {
	return marker <= customLiveMarkerBase-700_000_000 && marker >= customLiveMarkerBase-889_999_999
}

/////////////////// Multi-Live, Clear Lamp, Ghost, and Bookmarks ///////////////////

// GetMultiLiveInformation returns score buckets for a multi-live session.
func (s *Service) GetMultiLiveInformation(ctx context.Context, multiLiveID int64) (*protocol.MultiLiveInformation, error) {
	if multiLiveID <= 0 {
		return nil, ErrLiveInvalidArgument
	}
	return &protocol.MultiLiveInformation{Scores: map[int32][]*protocol.AdditionalScore{}}, nil
}

// UpdateClearLamp returns the best clear lamp recorded for userID.
func (s *Service) UpdateClearLamp(ctx context.Context, userID, multiLiveID int64) (*protocol.UpdateClearLampResult, error) {
	if multiLiveID <= 0 {
		return nil, ErrLiveInvalidArgument
	}
	accountID, err := s.resolveAccountID(ctx, s.Deps.DB, userID)
	if err != nil {
		return nil, err
	}
	var best int32
	if err := s.Deps.DB.WithContext(ctx).Raw(`SELECT COALESCE(MAX(clear_lamp), 0) FROM live_stage_states WHERE user_id = ?`, accountID).Row().Scan(&best); err != nil {
		return &protocol.UpdateClearLampResult{ClearLamp: protocol.ClearLamps_None}, nil
	}
	return &protocol.UpdateClearLampResult{ClearLamp: protocol.ClearLamps(best)}, nil
}

// MatchingGhostLive returns a default ghost live matching response.
func (s *Service) MatchingGhostLive(ctx context.Context, userID int64) (*protocol.GhostLiveResult, error) {
	return &protocol.GhostLiveResult{MatchingResult: protocol.MatchingResult_Draw}, nil
}

// EditBookmark upserts the caller's music bookmark flag in music_states.
func (s *Service) EditBookmark(ctx context.Context, userID, musicMasterID int64, bookmarkFlag int32) (bool, error) {
	if userID <= 0 || musicMasterID <= 0 || bookmarkFlag < 0 || (bookmarkFlag & ^int32(7)) != 0 {
		return false, ErrLiveInvalidArgument
	}
	now := s.nowMs()
	row := model.MusicState{UserID: userID, MusicMasterID: musicMasterID, IsUnlocked: true, IsBookmarked: bookmarkFlag != 0, UpdatedAt: now}
	err := s.Deps.DB.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "music_master_id"}}, DoUpdates: clause.AssignmentColumns([]string{"is_bookmarked", "updated_at"})}).Create(&row).Error
	if err != nil {
		return false, err
	}
	return true, nil
}

/////////////////// Another Notation Settlement and Course Queries ///////////////////

func findLiveMaster(md *protocol.MasterDatabase, id int64) *protocol.LiveMaster {
	if md != nil && md.LiveMaster != nil && id > 0 {
		if row, ok := md.LiveMaster.Find(id); ok {
			return &row
		}
	}
	return nil
}

func findMusicMaster(md *protocol.MasterDatabase, id int64) *protocol.MusicMaster {
	if md != nil && md.MusicMaster != nil && id > 0 {
		if row, ok := md.MusicMaster.Find(id); ok {
			return &row
		}
	}
	return nil
}

func toCSharpLiveMode(mode int32) int32 {
	switch mode {
	case LiveModeNormal:
		return csLiveModeNormal
	case LiveModeLesson:
		return csLiveModeLesson
	case LiveModeGhost:
		return csLiveModeGhost
	case LiveModeMultiLive:
		return csLiveModeMultiLive
	case LiveModeConcert:
		return csLiveModeConcert
	case LiveModeBonus:
		return csLiveModeBonus
	case LiveModeTripleCast:
		return csLiveModeTripleCast
	case LiveModeMusicCourse, LiveModeTournament:
		return csLiveModeMusicCourse
	case LiveModeTrialParty:
		return csLiveModeTrialParty
	case LiveModeMultiRoom:
		return csLiveModeMultiRoom
	default:
		return csLiveModeNormal
	}
}

func normalizeDecimalString(v string) string {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return v
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func (s *Service) finishAnotherNotationSession(ctx context.Context, userID, anotherMasterID int64, payload *finishLiveInput) (*protocol.FinishLiveResult, error) {
	if userID <= 0 || anotherMasterID == 0 {
		return nil, ErrLiveInvalidArgument
	}
	if isCustomLiveMarker(anotherMasterID) {
		res := neutralFinishLiveResult()
		res.ClearLamp = protocol.ClearLamps_None
		if payload != nil {
			ach := calculateAchievementRateFromBlocks(payload.BaseScoreBlocks)
			res.ClearLamp = calculateClearLamp(payload.IsCleared, payload.MaxCombo, int32(ach.NoteCount), ach)
			res.RateGrade = calculateRateGrade(ach.ThisTime)
			res.AchievementRateAverage = ach.ThisTime
			if !payload.IsAutoPlay {
				res.RateResult = &protocol.RateResult{AchievementRateResult: &protocol.RateUpdateResult{ThisTime: ach.ThisTime}, LiveRateResult: &protocol.RateUpdateResult{}}
			}
		}
		return res, nil
	}
	md := s.masterDB()
	var musicMasterID int64
	var difficulty protocol.MusicDifficulties
	if md != nil && md.AnotherNotationMaster != nil {
		an, ok := md.AnotherNotationMaster.Find(anotherMasterID)
		if !ok || an.MusicMasterId <= 0 {
			return nil, ErrLiveInvalidArgument
		}
		musicMasterID = an.MusicMasterId
		difficulty = an.Difficulty
	}
	if payload == nil {
		payload = &finishLiveInput{IsCleared: true}
	}
	payload.AnotherMasterID = &anotherMasterID
	if len(payload.BaseScoreBlocks) > 0 {
		payload.HasBlocks = true
		payload.Score = calculateTotalScoreFromBlocks(payload.BaseScoreBlocks, payload.SenseScore, payload.StarActScore)
		var maxCombo int32
		for _, b := range payload.BaseScoreBlocks {
			if b != nil && b.Combo > maxCombo {
				maxCombo = b.Combo
			}
		}
		payload.MaxCombo = maxCombo
		last := payload.BaseScoreBlocks[len(payload.BaseScoreBlocks)-1]
		if last != nil {
			payload.IsCleared = last.Life > 0
		}
	}
	accountID, err := s.resolveAccountID(ctx, s.Deps.DB, userID)
	if err != nil {
		return nil, err
	}
	var sess liveSessionRow
	now := s.nowMs()
	_ = s.Deps.DB.WithContext(ctx).Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? ORDER BY started_at DESC, id DESC LIMIT 1`, accountID).Scan(&sess).Error
	belongsToCourse := sess.ID != "" && sess.Mode == csLiveModeMusicCourse && ((sess.State == liveSessionStateStarted && sess.ExpiresAt > now) || sess.State == liveSessionStateCompleted) && sess.MusicMasterID == musicMasterID && sess.IsAutoPlay == payload.IsAutoPlay && sess.Difficulty == int32(difficulty)
	if belongsToCourse {
		sid := sess.ID
		payload.SessionID = &sid
		return s.finishLiveCore(ctx, userID, payload)
	}
	return s.finishLiveCore(ctx, userID, payload)
}
