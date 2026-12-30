// Package live implements Lives vertical slices including start, finish, scoring, and rewards.

package live

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Stamina Recovery, Drop Frames, and Session Clock ///////////////////

func maxStaminaForRank(md *protocol.MasterDatabase, rank int32) int32 {
	maxStamina := int32(100)
	if md != nil && md.PlayerRankMaster != nil {
		if row, ok := md.PlayerRankMaster.Find(rank); ok && row.MaxStamina > 0 {
			return row.MaxStamina
		}
	}
	return maxStamina
}

func recoverProfileStaminaFields(current, maxStamina int32, restoredAt, now int64) (int32, int64) {
	if current >= maxStamina || restoredAt <= 0 {
		return current, restoredAt
	}
	rec := (now - restoredAt) / (80 * 1000)
	if rec <= 0 {
		return current, restoredAt
	}
	newCurrent := int64(current) + rec
	if newCurrent >= int64(maxStamina) {
		return maxStamina, now
	}
	return int32(newCurrent), restoredAt + rec*80*1000
}

func newOpaqueID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func isLiveDropFrameActive(frame *protocol.LiveDropFrameMaster, now time.Time) bool {
	if frame.StartDate != nil && !frame.StartDate.IsZero() && now.Before(*frame.StartDate) {
		return false
	}
	if frame.EndDate != nil && !frame.EndDate.IsZero() && !now.Before(*frame.EndDate) {
		return false
	}
	return true
}

func liveDropConditionMet(cond protocol.FrameLotConditionTypes, value *int32, consumedStamina bool, score int64, starActCount int32, achievementRate float64) bool {
	condVal := int64(0)
	if value != nil {
		condVal = int64(*value)
	}
	switch cond {
	case protocol.FrameLotConditionTypes_None:
		return true
	case protocol.FrameLotConditionTypes_ConsumeStamina:
		return consumedStamina
	case protocol.FrameLotConditionTypes_ScoreWithConsumeStamina:
		return consumedStamina && score >= condVal
	case protocol.FrameLotConditionTypes_StarActCountWithConsumeStamina:
		return consumedStamina && int64(starActCount) >= condVal
	case protocol.FrameLotConditionTypes_AchievementRateWithConsumeStamina:
		return consumedStamina && achievementRate >= float64(condVal)
	default:
		return false
	}
}

func findLiveSettingMaster(md *protocol.MasterDatabase, settingID int64, live *protocol.LiveMaster, mode int32) *protocol.LiveSettingMaster {
	if md == nil || md.LiveSettingMaster == nil {
		return nil
	}
	if settingID > 0 {
		if row, ok := md.LiveSettingMaster.Find(settingID); ok {
			return &row
		}
	}
	preferredType := protocol.LiveTypes_Normal
	switch mode {
	case csLiveModeMultiLive:
		preferredType = protocol.LiveTypes_Multi
	case csLiveModeLesson:
		preferredType = protocol.LiveTypes_Lesson
	case csLiveModeAudition:
		preferredType = protocol.LiveTypes_Audition
	case csLiveModeLeague:
		preferredType = protocol.LiveTypes_League
	case csLiveModeConcert:
		preferredType = protocol.LiveTypes_Concert
	case csLiveModeBonus:
		preferredType = protocol.LiveTypes_BonusLive
	case csLiveModeMusicCourse:
		preferredType = protocol.LiveTypes_CourseMode
	case csLiveModeTripleCast:
		preferredType = protocol.LiveTypes_TripleCast
	case csLiveModeGhost:
		preferredType = protocol.LiveTypes_GhostLive
	case csLiveModeTrialParty:
		preferredType = protocol.LiveTypes_Trial
	}
	for _, row := range md.LiveSettingMaster.All() {
		if row.LiveType == preferredType {
			r := row
			return &r
		}
	}
	return nil
}

func (s *Service) updateLiveDropLimits(tx *gorm.DB, accountID int64, sess liveSessionRow, md *protocol.MasterDatabase, now int64) []protocol.IDataObjectUnion {
	if sess.Mode != csLiveModeMultiLive || md == nil || md.MultiLiveScheduleMaster == nil {
		return nil
	}
	nowTime := time.UnixMilli(now)
	var schedID int64
	for _, sc := range md.MultiLiveScheduleMaster.All() {
		if !sc.StartDate.IsZero() && nowTime.Before(sc.StartDate) {
			continue
		}
		if !sc.EndDate.IsZero() && nowTime.After(sc.EndDate) {
			continue
		}
		schedID = sc.Id
		break
	}
	if schedID <= 0 {
		return nil
	}
	periodKey := fmt.Sprintf("schedule:%d", schedID)
	var existing struct {
		CurrentCount int32 `gorm:"column:current_count"`
		LimitCount   int32 `gorm:"column:limit_count"`
	}
	_ = tx.Raw(`SELECT current_count, limit_count FROM live_drop_limits WHERE user_id = ? AND drop_group_id = ? AND period_key = ?`, accountID, schedID, periodKey).Scan(&existing).Error
	limit := existing.LimitCount
	if limit <= 0 {
		limit = 20
	}
	if existing.CurrentCount >= limit {
		return nil
	}
	current := existing.CurrentCount + 1
	if err := tx.Exec(`
		INSERT INTO live_drop_limits (user_id, drop_group_id, period_key, current_count, limit_count, updated_at)
		VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT (user_id, drop_group_id, period_key) DO UPDATE SET
			current_count = live_drop_limits.current_count + 1, updated_at = EXCLUDED.updated_at
	`, accountID, schedID, periodKey, limit, now).Error; err != nil {
		return nil
	}
	return []protocol.IDataObjectUnion{{Value: &protocol.LiveDropLimit{MultiLiveScheduleMasterId: schedID, CurrentCount: current, CountLimit: limit}}}
}

/////////////////// JST Period Keys and Timing Event Results ///////////////////

func activePeriodKeyJST(nowMs int64) string {
	jst := time.FixedZone("JST", 9*60*60)
	return time.UnixMilli(nowMs).In(jst).Format("2006-01-02")
}

func dropGroupPeriodKey(dropGroupID int64) string {
	return fmt.Sprintf("drop:%d", dropGroupID)
}

// CalculateTimingEvents returns an empty LiveTimeEvent payload for timing event queries.
func CalculateTimingEvents() *protocol.LiveTimeEvent {
	return EmptyLiveTimeEvent()
}

// CalculateLessonTimingEvents returns an empty LiveTimeEvent payload for lesson timing queries.
func CalculateLessonTimingEvents() *protocol.LiveTimeEvent {
	return EmptyLiveTimeEvent()
}

func (s *Service) finishLivePersistResult(r *finishLiveRun) error {
	accountID := r.accountID
	achievement := r.achievement
	beforeLamp := r.beforeLamp
	bestLamp := r.bestLamp
	effectiveCleared := r.effectiveCleared
	effectiveMaxCombo := r.effectiveMaxCombo
	effectiveScore := r.effectiveScore
	grants := r.grants
	isHighScore := r.isHighScore
	liveRate := r.liveRate
	reqHash := r.reqHash
	requestBytes := r.requestBytes
	result := r.result
	sess := r.sess
	stage := r.stage
	staminaCost := r.staminaCost
	thisLamp := r.thisLamp
	totalAfter := r.totalAfter
	totalBefore := r.totalBefore
	ctx := r.ctx
	input := r.input
	now := r.now
	md := r.md
	tx := r.tx
	userID := r.userID
	_, _, _, _, _, _ = ctx, input, now, md, tx, userID
	defer func() {
		r.accountID = accountID
		r.achievement = achievement
		r.beforeLamp = beforeLamp
		r.bestLamp = bestLamp
		r.effectiveCleared = effectiveCleared
		r.effectiveMaxCombo = effectiveMaxCombo
		r.effectiveScore = effectiveScore
		r.grants = grants
		r.isHighScore = isHighScore
		r.liveRate = liveRate
		r.reqHash = reqHash
		r.requestBytes = requestBytes
		r.result = result
		r.sess = sess
		r.stage = stage
		r.staminaCost = staminaCost
		r.thisLamp = thisLamp
		r.totalAfter = totalAfter
		r.totalBefore = totalBefore
		r.tx = tx
	}()
	responseBlob := marshalStoredFinishResponse(result, r.updates, nil)
	resultJSON, _ := json.Marshal(map[string]any{"noteCount": achievement.NoteCount, "isCleared": effectiveCleared, "starActCount": input.StarActCount, "thisLamp": int32(thisLamp), "bestLamp": int32(bestLamp), "isPersonalBest": effectiveScore > stage.BestScore})
	baseScore := input.Score
	if input.HasBlocks || input.SenseScore > 0 || input.StarActScore > 0 {
		baseScore = effectiveScore - input.SenseScore - input.StarActScore
	}
	var resultID int64
	if err := tx.Raw(`
		INSERT INTO live_results (
			session_id, user_id, star_act_score, accepted_at, clear_lamp, request_hash, request_blob, response_blob,
			score, max_combo, is_cleared, clear_type, before_clear_lamp, rate_grade, achievement_rate, live_rate,
			total_rate_before, total_rate_after, is_high_score, base_score, sense_score, additional_score, result_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id
	`, sessionOrSynthetic(sess.ID), accountID, input.StarActScore, now, int32(bestLamp), reqHash[:], requestBytes, responseBlob, effectiveScore, effectiveMaxCombo, effectiveCleared, int32(bestLamp), int32(beforeLamp), int32(result.RateGrade), achievement.ThisTime, liveRate, totalBefore, totalAfter, isHighScore, baseScore, input.SenseScore, input.AdditionalScore, string(resultJSON)).Row().Scan(&resultID); err != nil {
		return err
	}
	for _, g := range grants {
		if supportsLiveReward(md, g.Type, g.MasterID, g.Quantity) {
			_ = tx.Exec(`INSERT INTO live_result_rewards (live_result_id, resource_type, resource_master_id, quantity) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, resultID, int32(g.Type), g.MasterID, g.Quantity).Error
		}
	}
	if sess.ID != "" {
		if err := tx.Exec(`UPDATE live_sessions SET state = ?, completed_at = ?, result_hash = ?, response_blob = ?, stamina_cost = ?, stamina_settled = true, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`, liveSessionStateCompleted, now, reqHash[:], responseBlob, staminaCost, now, accountID, sess.ID).Error; err != nil {
			return err
		}
	}
	return nil
}
