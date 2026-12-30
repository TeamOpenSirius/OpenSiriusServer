// Package live implements Lives vertical slices including start, finish, scoring, and rewards.

package live

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Finish Entrypoints and Session Lifecycle ///////////////////

// FinishLive completes the caller's latest live session and runs full Live settlement.
func (s *Service) FinishLive(ctx context.Context, userID int64, score int64, maxCombo int32, isCleared bool) (*protocol.FinishLiveResult, error) {
	if userID <= 0 || score < 0 || maxCombo < 0 {
		return nil, ErrLiveInvalidArgument
	}
	res, _, _, err := s.finishLiveCore(ctx, userID, &finishLiveInput{Score: score, MaxCombo: maxCombo, IsCleared: isCleared})
	return res, err
}

// FinishLiveWithPayload completes the caller's latest live session from a full FinishLivePayload,
// returning the result together with all protocol DataObject updates and effects.
func (s *Service) FinishLiveWithPayload(ctx context.Context, userID int64, payload protocol.FinishLivePayload) (*protocol.FinishLiveResult, []protocol.IDataObjectUnion, []any, error) {
	if userID <= 0 || payload.Score < 0 || payload.MaxCombo < 0 {
		return nil, nil, nil, ErrLiveInvalidArgument
	}
	var senseScore, starActScore, additionalScore int64
	for _, b := range payload.SenseScoreBlocks {
		if b != nil {
			senseScore += b.Score
		}
	}
	for _, b := range payload.StarActScoreBlocks {
		if b != nil {
			starActScore += b.Score
		}
	}
	for _, b := range payload.MultiLiveAdditionalScoreBlocks {
		if b != nil {
			additionalScore += b.Score
		}
	}
	rawReq, _ := msgpack.Marshal(payload)
	return s.finishLiveCore(ctx, userID, &finishLiveInput{
		Score:                 payload.Score,
		MaxCombo:              payload.MaxCombo,
		IsCleared:             payload.IsCleared,
		BaseScoreBlocks:       payload.BaseScoreBlocks,
		SenseScore:            senseScore,
		StarActScore:          starActScore,
		StarActCount:          int32(len(payload.StarActScoreBlocks)),
		AdditionalScore:       additionalScore,
		TripleCastPartyScores: payload.TripleCastPartyScores,
		HasBlocks:             len(payload.BaseScoreBlocks) > 0,
		RawRequest:            rawReq,
	})
}

// FinishAnotherNotationLive completes an another-notation live run.
func (s *Service) FinishAnotherNotationLive(ctx context.Context, userID int64, anotherNotationMasterID int64) (*protocol.FinishLiveResult, error) {
	return s.finishAnotherNotationSession(ctx, userID, anotherNotationMasterID, nil)
}

// RetireLive marks all active live sessions for userID as retired.
func (s *Service) RetireLive(ctx context.Context, userID int64) (bool, error) {
	return s.retireLiveSessions(ctx, userID)
}

func (s *Service) retireLiveSessions(ctx context.Context, userID int64) (bool, error) {
	now := s.nowMs()
	accountID, err := s.resolveAccountID(ctx, s.Deps.DB, userID)
	if err != nil {
		return false, err
	}
	err = s.Deps.DB.WithContext(ctx).Exec(`
		UPDATE live_sessions SET state = ?, completed_at = COALESCE(completed_at, ?), retired_at = COALESCE(retired_at, ?), updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND state = ?
	`, liveSessionStateRetired, now, now, now, accountID, liveSessionStateStarted).Error
	if err != nil {
		return false, err
	}
	return true, nil
}

/////////////////// Finish Input and Stored Response Codec ///////////////////

type finishLiveInput struct {
	Score           int64
	MaxCombo        int32
	IsCleared       bool
	IsAutoPlay      bool
	BaseScoreBlocks []*protocol.BaseScoreBlock
	SenseScore      int64
	StarActScore    int64
	StarActCount          int32
	AdditionalScore       int64
	TripleCastPartyScores []*protocol.TripleCastPartyScore
	HasBlocks             bool
	RawRequest      []byte
	SessionID       *string
	AnotherMasterID *int64
}

func calculateTotalScoreFromBlocks(base []*protocol.BaseScoreBlock, senseScore, starActScore int64) int64 {
	if len(base) == 0 {
		return senseScore + starActScore
	}
	var sum int64
	for _, b := range base {
		if b != nil {
			sum += b.Score
		}
	}
	return sum + senseScore + starActScore
}

func sessionOrSynthetic(id string) string {
	if id != "" {
		return id
	}
	return newOpaqueID("local_")
}

func neutralFinishLiveResult() *protocol.FinishLiveResult {
	return &protocol.FinishLiveResult{LeagueRewards: []*protocol.ReceivedThing{}, AuditionRewards: []*protocol.ReceivedThing{}, StoryEventRewards: []*protocol.ReceivedThing{}, LiveDropThings: []*protocol.LiveDropThing{}, AccessoryAutoSellConvertThings: []*protocol.AccessoryAutoSellConvertThing{}}
}

type finishLiveStoredResponse struct {
	Payload *protocol.FinishLiveResult
	Updates []protocol.IDataObjectUnion
	Effects []any
}

func marshalStoredFinishResponse(payload *protocol.FinishLiveResult, updates []protocol.IDataObjectUnion, effects []any) []byte {
	raw, _ := msgpack.Marshal(&finishLiveStoredResponse{Payload: payload, Updates: updates, Effects: effects})
	return raw
}

func unmarshalStoredFinishResponse(raw []byte) (*finishLiveStoredResponse, error) {
	var stored finishLiveStoredResponse
	if err := msgpack.Unmarshal(raw, &stored); err != nil {
		return nil, err
	}
	if stored.Payload == nil {
		return nil, fmt.Errorf("stored live response payload is nil")
	}
	return &stored, nil
}

type liveStageRow struct {
	ProtocolObjectID    int64   `gorm:"column:protocol_object_id"`
	PlayCount           int64   `gorm:"column:play_count"`
	ClearCount          int64   `gorm:"column:clear_count"`
	BestScore           int64   `gorm:"column:best_score"`
	BestCombo           int32   `gorm:"column:best_combo"`
	FullCombo           bool    `gorm:"column:full_combo"`
	AllPerfect          bool    `gorm:"column:all_perfect"`
	FirstClearedAt      *int64  `gorm:"column:first_cleared_at"`
	BestAchievementRate float64 `gorm:"column:best_achievement_rate"`
	BestNotationRate    float64 `gorm:"column:best_notation_rate"`
	BestLiveRate        float64 `gorm:"column:best_live_rate"`
	ClearLamp           int32   `gorm:"column:clear_lamp"`
}

type finishLiveRun struct {
	tx                         *gorm.DB
	ctx                        context.Context
	userID                     int64
	accountID                  int64
	sess                       liveSessionRow
	result                     *protocol.FinishLiveResult
	requestBytes               []byte
	reqHash                    [32]byte
	now                        int64
	md                         *protocol.MasterDatabase
	input                      *finishLiveInput
	liveMasterID               int64
	live                       *protocol.LiveMaster
	musicMasterID              int64
	difficulty                 protocol.MusicDifficulties
	music                      *protocol.MusicMaster
	startMeta                  startPayloadMeta
	isAudition                 bool
	isAutoPlay                 bool
	recordsPerformance         bool
	isGhost                    bool
	isMultiRoom                bool
	isMusicCourse              bool
	isLesson                   bool
	effectiveScore             int64
	effectiveMaxCombo          int32
	achievement                achievementCalculation
	effectiveCleared           bool
	profileRow                 model.UserProfile
	staminaCost                int32
	profileChanged             bool
	staminaBeforeRankReward    int32
	recordsOrdinaryPerformance bool
	recordsStageBest           bool
	thisLamp                   protocol.ClearLamps
	liveRate                   float64
	bestLamp                   protocol.ClearLamps
	beforeLamp                 protocol.ClearLamps
	bestAchievement            float64
	bestLiveRate               float64
	bestRateGrade              protocol.AchievementRateGrades
	isHighScore                bool
	previousAchievementRate    float64
	previousLiveRate           float64
	updates                    []protocol.IDataObjectUnion
	updateKeys                 map[string]bool
	anotherBeforeLamp          protocol.ClearLamps
	spRateResult               *protocol.SpRateUpdateResult
	progress                   rankProgression
	rankPointAcquired          int32
	liveDropThings             []*protocol.LiveDropThing
	grants                     []liveRewardGrant
	totalBefore                float64
	totalAfter                 float64
	stage                      liveStageRow
}

func (r *finishLiveRun) addUpdate(key string, obj protocol.IDataObjectUnion) {
	if r.updateKeys[key] {
		return
	}
	r.updateKeys[key] = true
	r.updates = append(r.updates, obj)
}

func (s *Service) finishLiveCore(ctx context.Context, userID int64, input *finishLiveInput) (*protocol.FinishLiveResult, []protocol.IDataObjectUnion, []any, error) {
	if s.Deps == nil || s.Deps.DB == nil {
		return nil, nil, nil, ErrLiveNotFound
	}
	if input.Score < 0 || input.MaxCombo < 0 {
		return nil, nil, nil, ErrLiveInvalidArgument
	}
	r := &finishLiveRun{ctx: ctx, userID: userID, now: s.nowMs(), md: s.masterDB(), input: input, result: &protocol.FinishLiveResult{}, updates: make([]protocol.IDataObjectUnion, 0, 16), updateKeys: map[string]bool{}}
	err := s.withTx(ctx, func(tx *gorm.DB) error {
		r.tx = tx
		if err := s.finishLivePhaseOne(r); err != nil {
			return err
		}
		if err := s.finishLivePhaseTwo(r); err != nil {
			return err
		}
		if err := s.finishLivePhaseThree(r); err != nil {
			return err
		}
		return s.finishLivePersistResult(r)
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return r.result, r.updates, []any{}, nil
}

func (s *Service) finishLivePhaseOne(r *finishLiveRun) error {
	accountID := r.accountID
	achievement := r.achievement
	beforeLamp := r.beforeLamp
	bestAchievement := r.bestAchievement
	bestLamp := r.bestLamp
	bestLiveRate := r.bestLiveRate
	bestRateGrade := r.bestRateGrade
	difficulty := r.difficulty
	effectiveCleared := r.effectiveCleared
	effectiveMaxCombo := r.effectiveMaxCombo
	effectiveScore := r.effectiveScore
	isAudition := r.isAudition
	isAutoPlay := r.isAutoPlay
	isGhost := r.isGhost
	isHighScore := r.isHighScore
	isLesson := r.isLesson
	isMultiRoom := r.isMultiRoom
	isMusicCourse := r.isMusicCourse
	live := r.live
	liveMasterID := r.liveMasterID
	liveRate := r.liveRate
	music := r.music
	musicMasterID := r.musicMasterID
	previousAchievementRate := r.previousAchievementRate
	previousLiveRate := r.previousLiveRate
	profileChanged := r.profileChanged
	profileRow := r.profileRow
	recordsOrdinaryPerformance := r.recordsOrdinaryPerformance
	recordsPerformance := r.recordsPerformance
	recordsStageBest := r.recordsStageBest
	reqHash := r.reqHash
	requestBytes := r.requestBytes
	result := r.result
	sess := r.sess
	stage := r.stage
	staminaBeforeRankReward := r.staminaBeforeRankReward
	staminaCost := r.staminaCost
	startMeta := r.startMeta
	thisLamp := r.thisLamp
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
		r.bestAchievement = bestAchievement
		r.bestLamp = bestLamp
		r.bestLiveRate = bestLiveRate
		r.bestRateGrade = bestRateGrade
		r.difficulty = difficulty
		r.effectiveCleared = effectiveCleared
		r.effectiveMaxCombo = effectiveMaxCombo
		r.effectiveScore = effectiveScore
		r.isAudition = isAudition
		r.isAutoPlay = isAutoPlay
		r.isGhost = isGhost
		r.isHighScore = isHighScore
		r.isLesson = isLesson
		r.isMultiRoom = isMultiRoom
		r.isMusicCourse = isMusicCourse
		r.live = live
		r.liveMasterID = liveMasterID
		r.liveRate = liveRate
		r.music = music
		r.musicMasterID = musicMasterID
		r.previousAchievementRate = previousAchievementRate
		r.previousLiveRate = previousLiveRate
		r.profileChanged = profileChanged
		r.profileRow = profileRow
		r.recordsOrdinaryPerformance = recordsOrdinaryPerformance
		r.recordsPerformance = recordsPerformance
		r.recordsStageBest = recordsStageBest
		r.reqHash = reqHash
		r.requestBytes = requestBytes
		r.result = result
		r.sess = sess
		r.stage = stage
		r.staminaBeforeRankReward = staminaBeforeRankReward
		r.staminaCost = staminaCost
		r.startMeta = startMeta
		r.thisLamp = thisLamp
		r.totalBefore = totalBefore
		r.tx = tx
	}()
	accountID, err := s.resolveAccountID(ctx, tx, userID)
	if err != nil {
		return err
	}
	if err := tx.Exec(`SELECT 1 FROM auth_accounts WHERE id = ? FOR UPDATE`, accountID).Error; err != nil {
		return err
	}
	if input.SessionID != nil {
		err = tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? AND id = ? LIMIT 1 FOR UPDATE`, accountID, *input.SessionID).Scan(&sess).Error
	} else if input.AnotherMasterID != nil {
		err = tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? AND mode = ? AND state = ? ORDER BY started_at DESC LIMIT 1 FOR UPDATE`, accountID, csLiveModeMusicCourse, liveSessionStateStarted).Scan(&sess).Error
	} else {
		err = tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? ORDER BY started_at DESC, id DESC LIMIT 1 FOR UPDATE`, accountID).Scan(&sess).Error
	}
	if err != nil || sess.ID == "" {
		if input.AnotherMasterID != nil {
			var musicMasterID int64
			var difficulty protocol.MusicDifficulties
			if md != nil && md.AnotherNotationMaster != nil {
				if an, ok := md.AnotherNotationMaster.Find(*input.AnotherMasterID); ok {
					musicMasterID, difficulty = an.MusicMasterId, an.Difficulty
				}
			}
			sess = liveSessionRow{ID: "", UserID: accountID, LiveMasterID: 0, MusicMasterID: musicMasterID, Difficulty: int32(difficulty), State: liveSessionStateStarted, StartedAt: now, ExpiresAt: now + liveSessionLifetimeMs, Mode: csLiveModeMusicCourse, LiveSettingID: 0}
		} else {
			return ErrLiveNotFound
		}
	}
	requestBytes, _ = json.Marshal(struct {
		Score   int64
		Combo   int32
		Cleared bool
		LiveID  int64
		Another *int64
	}{input.Score, input.MaxCombo, input.IsCleared, sess.LiveMasterID, input.AnotherMasterID})
	if len(input.RawRequest) > 0 {
		requestBytes = input.RawRequest
	}
	reqHash = sha256.Sum256(requestBytes)
	if sess.ID != "" {
		if sess.State == liveSessionStateCompleted {
			if len(sess.RequestHash) == 32 && string(sess.RequestHash) == string(reqHash[:]) && len(sess.ResponseBlob) > 0 {
				if stored, err := unmarshalStoredFinishResponse(sess.ResponseBlob); err == nil {
					result = stored.Payload
					return nil
				}
			}
			return ErrLiveConflict
		}
		if sess.State != liveSessionStateStarted {
			return ErrLiveConflict
		}
		if sess.ExpiresAt > 0 && sess.ExpiresAt <= now {
			_ = tx.Exec(`UPDATE live_sessions SET state = ?, completed_at = ?, updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ?`, liveSessionStateExpired, now, now, sess.ID, accountID).Error
			return ErrLiveConflict
		}
	}
	liveMasterID = sess.LiveMasterID
	live = findLiveMaster(md, liveMasterID)
	musicMasterID = sess.MusicMasterID
	difficulty = protocol.MusicDifficulties(sess.Difficulty)
	if live != nil {
		musicMasterID = live.MusicMasterId
		difficulty = live.Difficulty
	}
	if input.AnotherMasterID != nil {
		if md != nil && md.AnotherNotationMaster != nil {
			if an, ok := md.AnotherNotationMaster.Find(*input.AnotherMasterID); ok {
				musicMasterID = an.MusicMasterId
				difficulty = an.Difficulty
			}
		}
	}
	music = findMusicMaster(md, musicMasterID)
	startMeta = parseStartPayloadMeta(sess.StartPayload)
	isAudition = sess.Mode == csLiveModeAudition || startMeta.AuditionID != nil
	isAutoPlay = sess.IsAutoPlay || input.IsAutoPlay || startMeta.AutoPlay
	recordsPerformance = !isAutoPlay
	isGhost = sess.Mode == csLiveModeGhost
	isMultiRoom = sess.Mode == csLiveModeMultiRoom
	isMusicCourse = sess.Mode == csLiveModeMusicCourse
	isLesson = sess.Mode == csLiveModeLesson
	effectiveScore = input.Score
	effectiveMaxCombo = input.MaxCombo
	if input.HasBlocks && len(input.BaseScoreBlocks) > 0 {
		effectiveScore = calculateTotalScoreFromBlocks(input.BaseScoreBlocks, input.SenseScore, input.StarActScore)
		var maxC int32
		for _, b := range input.BaseScoreBlocks {
			if b != nil && b.Combo > maxC {
				maxC = b.Combo
			}
		}
		effectiveMaxCombo = maxC
		if last := input.BaseScoreBlocks[len(input.BaseScoreBlocks)-1]; last != nil {
			input.IsCleared = last.Life > 0
		}
	}
	if effectiveScore < 0 {
		return ErrLiveInvalidArgument
	}
	if len(input.BaseScoreBlocks) > 0 {
		achievement = calculateAchievementRateFromBlocks(input.BaseScoreBlocks)
	} else {
		noteCount := int32(0)
		if live != nil {
			noteCount = live.NoteCount
		}
		achievement = estimateAchievementFromSummary(effectiveScore, effectiveMaxCombo, noteCount, input.IsCleared)
	}
	effectiveCleared = input.IsCleared
	profileRow = model.UserProfile{}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", accountID).First(&profileRow).Error; err != nil {
		return err
	}
	staminaCost = sess.StaminaCost
	profileChanged = false
	if !sess.StaminaSettled {
		consume := staminaCost
		if consume > profileRow.CurrentStamina {
			consume = profileRow.CurrentStamina
		}
		if consume < 0 {
			consume = 0
		}
		staminaCost = consume
		profileRow.CurrentStamina -= consume
		profileRow.MaxStaminaRestoredAt = now
		if err := tx.Exec(`UPDATE user_profiles SET current_stamina = ?, max_stamina_restored_at = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, profileRow.CurrentStamina, now, now, accountID).Error; err != nil {
			return err
		}
		profileChanged = true
	}
	staminaBeforeRankReward = profileRow.CurrentStamina
	recordsOrdinaryPerformance = recordsPerformance && !isMultiRoom && input.AnotherMasterID == nil
	recordsStageBest = recordsPerformance && !isMultiRoom && input.AnotherMasterID == nil && liveMasterID > 0
	thisLamp = protocol.ClearLamps_None
	if recordsOrdinaryPerformance {
		thisLamp = calculateClearLamp(effectiveCleared, effectiveMaxCombo, int32(achievement.NoteCount), achievement)
	}
	liveRate = float64(0)
	if recordsOrdinaryPerformance {
		liveRate = calculateLiveRate(live, music, achievement.ThisTime)
	}
	difficultyInt := int32(difficulty)
	if liveMasterID > 0 {
		_ = tx.Raw(`SELECT protocol_object_id, play_count, clear_count, best_score, best_combo, full_combo, all_perfect, first_cleared_at, best_achievement_rate, best_notation_rate, best_live_rate, clear_lamp
			FROM live_stage_states WHERE user_id = ? AND live_master_id = ? AND difficulty = ?`, accountID, liveMasterID, difficultyInt).Scan(&stage).Error
	}
	var totalBeforeRaw float64
	_ = tx.Raw(`SELECT COALESCE(SUM(best_notation_rate), 0) FROM (SELECT best_notation_rate FROM live_stage_states WHERE user_id = ? AND best_notation_rate > 0 ORDER BY best_notation_rate DESC LIMIT ?) t`, accountID, playerRateBestCount).Row().Scan(&totalBeforeRaw)
	totalBefore = math.Round(totalBeforeRaw*100) / 100
	beforeLamp = protocol.ClearLamps(stage.ClearLamp)
	bestLamp = beforeLamp
	if recordsOrdinaryPerformance {
		bestLamp = strongerClearLamp(beforeLamp, thisLamp)
	}
	previousAchievementRate = stage.BestAchievementRate
	previousLiveRate = stage.BestLiveRate
	bestAchievement = previousAchievementRate
	if recordsPerformance {
		bestAchievement = math.Max(previousAchievementRate, achievement.ThisTime)
	}
	bestLiveRate = previousLiveRate
	if recordsOrdinaryPerformance {
		bestLiveRate = math.Max(previousLiveRate, liveRate)
	}
	bestRateGrade = calculateRateGrade(bestAchievement)
	isHighScore = recordsStageBest && effectiveScore > stage.BestScore
	protocolObjectID := stage.ProtocolObjectID
	if recordsStageBest && protocolObjectID <= 0 {
		protocolObjectID = s.allocateProtocolID(tx)
	}
	if recordsStageBest {
		playCount := stage.PlayCount + 1
		clearCount := stage.ClearCount
		if effectiveCleared {
			clearCount++
		}
		bestScore := effectiveScore
		if stage.BestScore > bestScore {
			bestScore = stage.BestScore
		}
		bestCombo := liveMaxInt32(stage.BestCombo, effectiveMaxCombo)
		fullCombo := stage.FullCombo || thisLamp == protocol.ClearLamps_FullCombo || thisLamp == protocol.ClearLamps_AllPerfect
		allPerfect := stage.AllPerfect || thisLamp == protocol.ClearLamps_AllPerfect
		firstCleared := stage.FirstClearedAt
		if firstCleared == nil && effectiveCleared {
			t := now
			firstCleared = &t
		}
		noteRateBest := math.Max(stage.BestNotationRate, bestLiveRate)
		if err := tx.Exec(`
			INSERT INTO live_stage_states (
				user_id, live_master_id, difficulty, clear_count, best_score, best_rank, best_combo, full_combo,
				all_perfect, first_cleared_at, last_played_at, updated_at, revision, protocol_object_id, play_count,
				best_achievement_rate, best_notation_rate, best_live_rate, rate_grade, clear_lamp, status
			) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, 2)
			ON CONFLICT (user_id, live_master_id, difficulty) DO UPDATE SET
				clear_count = EXCLUDED.clear_count, best_score = EXCLUDED.best_score,
				best_combo = EXCLUDED.best_combo, full_combo = EXCLUDED.full_combo, all_perfect = EXCLUDED.all_perfect,
				first_cleared_at = COALESCE(live_stage_states.first_cleared_at, EXCLUDED.first_cleared_at),
				last_played_at = EXCLUDED.last_played_at, updated_at = EXCLUDED.updated_at,
				revision = live_stage_states.revision + 1, play_count = EXCLUDED.play_count,
				best_achievement_rate = EXCLUDED.best_achievement_rate, best_notation_rate = EXCLUDED.best_notation_rate,
				best_live_rate = EXCLUDED.best_live_rate, rate_grade = EXCLUDED.rate_grade, clear_lamp = EXCLUDED.clear_lamp
		`, accountID, liveMasterID, difficultyInt, clearCount, bestScore, bestCombo, fullCombo, allPerfect, firstCleared, now, now, protocolObjectID, playCount, bestAchievement, noteRateBest, bestLiveRate, int32(bestRateGrade), int32(bestLamp)).Error; err != nil {
			return err
		}
		r.addUpdate("live", protocol.IDataObjectUnion{Value: &protocol.Live{Id: protocolObjectID, LiveMasterId: liveMasterID, TimesCompleted: int32(playCount), AchievementRate: float32(bestAchievement), NotationRate: float32(noteRateBest), ClearLamp: bestLamp, Status: protocol.LiveReleaseStatus_None, RateGrade: bestRateGrade}})
	} else if !isAudition && !isMultiRoom && stage.ProtocolObjectID > 0 && recordsPerformance {
		_ = tx.Exec(`UPDATE live_stage_states SET play_count = play_count + 1, last_played_at = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND live_master_id = ? AND difficulty = ?`, now, now, accountID, liveMasterID, difficultyInt).Error
	}
	return nil
}
