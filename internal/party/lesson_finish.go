package party

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Lesson Session Completion ///////////////////

// extractLessonBaseMasterIDFromSession recovers the base master ID from session data.
func extractLessonBaseMasterIDFromSession(
	partySnapshotJSON string,
	startPayload []byte,
) (int64, bool) {
	if strings.TrimSpace(partySnapshotJSON) != "" && partySnapshotJSON != "{}" {
		var payload map[string]any
		if err := json.Unmarshal([]byte(partySnapshotJSON), &payload); err == nil {
			for _, key := range []string{
				"CharacterBaseMasterId",
				"characterBaseMasterId",
				"character_base_master_id",
			} {
				if value, ok := payload[key]; ok {
					switch number := value.(type) {
					case float64:
						if int64(number) > 0 {
							return int64(number), true
						}
					case int64:
						if number > 0 {
							return number, true
						}
					}
				}
			}
		}
	}
	if len(startPayload) > 0 {
		var start struct {
			CharacterBaseMasterId int32 `msgpack:"CharacterBaseMasterId"`
		}
		if err := msgpack.Unmarshal(startPayload, &start); err == nil &&
			start.CharacterBaseMasterId > 0 {
			return int64(start.CharacterBaseMasterId), true
		}
		var payload map[string]any
		if err := json.Unmarshal(startPayload, &payload); err == nil {
			for _, key := range []string{"CharacterBaseMasterId", "characterBaseMasterId"} {
				if value, ok := payload[key].(float64); ok && int64(value) > 0 {
					return int64(value), true
				}
			}
		}
	}
	return 0, false
}

// FinishLesson settles a character lesson session and returns BooleanResult updates.
func (s *Service) FinishLesson(
	ctx context.Context,
	accountID int64,
	payload *protocol.FinishLessonPayload,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	res, err := s.FinishLessonDetailed(ctx, accountID, payload)
	if err != nil {
		return nil, err
	}
	return &PartyInboxResult[*protocol.BooleanResult]{
		Payload:         &protocol.BooleanResult{IsSuccess: true},
		Updates:         res.Updates,
		CompressUpdates: false,
	}, nil
}

// FinishLessonDetailed settles a lesson session and builds the live finish envelope.
func (s *Service) FinishLessonDetailed(
	ctx context.Context,
	accountID int64,
	payload *protocol.FinishLessonPayload,
) (*LessonSettlementResponse, error) {
	if accountID <= 0 || payload == nil || payload.Score < 0 ||
		payload.MaxCombo < 0 || payload.Judges == nil {
		return nil, reject("invalid_payload", 400)
	}
	requestHash := sha256.Sum256(mustMarshalMsgpack(payload))
	var out LessonSettlementResponse
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		var session struct {
			ID                string `gorm:"column:id"`
			State             int32  `gorm:"column:state"`
			ExpiresAt         int64  `gorm:"column:expires_at"`
			PartySnapshotJSON string `gorm:"column:party_snapshot_json"`
			StartPayload      []byte `gorm:"column:start_payload"`
			RequestHash       []byte `gorm:"column:request_hash"`
			ResultHash        []byte `gorm:"column:result_hash"`
			ResponseBlob      []byte `gorm:"column:response_blob"`
		}
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(`
			SELECT id, state, expires_at, COALESCE(party_snapshot_json, '{}') AS party_snapshot_json,
			       COALESCE(start_payload, ''::bytea) AS start_payload,
			       request_hash, result_hash, response_blob
			FROM live_sessions
			WHERE user_id = ? AND mode IN (?, ?)
			ORDER BY started_at DESC, id DESC LIMIT 1 FOR UPDATE`,
			accountID,
			csLiveModeLesson,
			liveModeLesson,
		).Scan(&session).Error
		if err != nil {
			return err
		}
		if session.ID == "" {
			return reject("lesson_session_not_found", 400)
		}
		baseMasterID, ok := extractLessonBaseMasterIDFromSession(
			session.PartySnapshotJSON,
			session.StartPayload,
		)
		if !ok || baseMasterID <= 0 {
			return reject("lesson_session_corrupt", 500)
		}
		if session.State == liveSessionStateCompleted {
			if len(session.ResultHash) > 0 &&
				!equalBytes(session.ResultHash, requestHash[:]) {
				return reject("lesson_finish_conflict", 400)
			}
			updates, err := s.buildLessonFinishUpdates(
				ctx,
				tx,
				accountID,
				baseMasterID,
				now,
			)
			if err != nil {
				return err
			}
			lessonResult := &protocol.LessonResult{}
			if len(session.ResponseBlob) > 0 {
				_ = msgpack.Unmarshal(session.ResponseBlob, lessonResult)
			}
			if lessonResult.CharacterBaseMasterId == 0 {
				lessonResult = s.buildCurrentLessonResult(
					ctx,
					tx,
					accountID,
					baseMasterID,
				)
			}
			out = LessonSettlementResponse{
				Updates:      updates,
				LessonResult: lessonResult,
				FinishLiveResult: &protocol.FinishLiveResult{
					LessonResult:      lessonResult,
					LeagueRewards:     []*protocol.ReceivedThing{},
					AuditionRewards:   []*protocol.ReceivedThing{},
					StoryEventRewards: []*protocol.ReceivedThing{},
				},
			}
			return nil
		}
		if session.State != liveSessionStateStarted {
			return reject("lesson_session_not_started", 400)
		}
		if session.ExpiresAt <= now {
			_ = tx.WithContext(ctx).Exec(
				`UPDATE live_sessions SET state = ?, completed_at = ?, updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ?`,
				liveSessionStateExpired,
				now,
				now,
				session.ID,
				accountID,
			).Error
			return reject("lesson_session_expired", 400)
		}

		settleResult, err := s.settleLessonCore(
			ctx,
			tx,
			accountID,
			baseMasterID,
			payload.Score,
			now,
		)
		if err != nil {
			return err
		}
		blob := mustMarshalMsgpack(settleResult.LessonResult)
		res := tx.WithContext(ctx).Exec(`
			UPDATE live_sessions SET state = ?, completed_at = ?, result_hash = ?, response_blob = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND state = ?`,
			liveSessionStateCompleted,
			now,
			requestHash[:],
			blob,
			now,
			session.ID,
			accountID,
			liveSessionStateStarted,
		)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return reject("lesson_finish_conflict", 400)
		}
		lessonResult := settleResult.LessonResult
		out = LessonSettlementResponse{
			Updates:      settleResult.Updates,
			LessonResult: lessonResult,
			FinishLiveResult: &protocol.FinishLiveResult{
				LessonResult:      lessonResult,
				LeagueRewards:     []*protocol.ReceivedThing{},
				AuditionRewards:   []*protocol.ReceivedThing{},
				StoryEventRewards: []*protocol.ReceivedThing{},
			},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// buildCurrentLessonResult builds the current lesson result projection.
func (s *Service) buildCurrentLessonResult(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID int64,
) *protocol.LessonResult {
	var best int64
	_ = tx.WithContext(ctx).Raw(
		`SELECT COALESCE(best_score, 0) FROM user_character_lessons WHERE user_id = ? AND character_base_master_id = ?`,
		accountID,
		baseMasterID,
	).Scan(&best).Error
	rows, _ := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	base := readCharacterBaseFromRows(rows, baseMasterID)
	return &protocol.LessonResult{
		CharacterBaseMasterId: baseMasterID,
		HighScoreBefore:       best,
		HighScoreAfter:        best,
		HighScoreRewards:      []*protocol.ReceivedThing{},
		StarPointResult: &protocol.StarPointResult{
			RankBefore:        base.StarRank,
			RankAfter:         base.StarRank,
			StarPointBefore:   base.TotalStarPoint,
			StarPointAfter:    base.TotalStarPoint,
			StarPointAcquired: 0,
			ReceivedReward:    []*protocol.ReceivedThing{},
		},
	}
}

// settleLessonCore performs the transactional lesson settlement.
func (s *Service) settleLessonCore(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID, score, nowMs int64,
) (*LessonSettlementResponse, error) {
	var rewardReceivedHighScore int64
	lessonRow := tx.WithContext(ctx).Raw(
		`SELECT best_score FROM user_character_lessons WHERE user_id = ? AND character_base_master_id = ? FOR UPDATE`,
		accountID,
		baseMasterID,
	).Row()
	var highScoreBefore int64
	if err := lessonRow.Scan(&highScoreBefore); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, reject("lesson_party_not_created", 500)
		}
		return nil, err
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT reward_received_high_score FROM user_character_lessons WHERE user_id = ? AND character_base_master_id = ?`,
		accountID,
		baseMasterID,
	).Scan(&rewardReceivedHighScore).Error; err != nil {
		return nil, err
	}
	highScoreAfter := highScoreBefore
	if score > highScoreAfter {
		highScoreAfter = score
	}

	var updates []protocol.IDataObjectUnion
	starPointResult, err := s.settleLessonPoints(
		ctx,
		tx,
		accountID,
		baseMasterID,
		score,
		nowMs,
		&updates,
	)
	if err != nil {
		return nil, err
	}
	rewardHighScoreAfter, highScoreRewards, err := s.grantLessonHighScoreRewards(
		ctx,
		tx,
		accountID,
		baseMasterID,
		rewardReceivedHighScore,
		highScoreAfter,
		nowMs,
		&updates,
	)
	if err != nil {
		return nil, err
	}

	periodKey := gameDayPeriodKey(nowMs)
	plainKey := gameDayDateKey(nowMs)
	var existingKey string
	_ = tx.WithContext(ctx).Raw(`SELECT period_key FROM daily_lesson_states
		WHERE user_id = ? AND lesson_master_id = ? AND period_key IN (?, ?) LIMIT 1`,
		accountID,
		baseMasterID,
		periodKey,
		plainKey,
	).Scan(&existingKey).Error
	if existingKey != "" {
		periodKey = existingKey
	} else if existingPlainKeyPresent(ctx, tx, accountID, plainKey) {
		periodKey = plainKey
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO daily_lesson_states (user_id, lesson_master_id, period_key, play_count, best_score, updated_at)
		VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT (user_id, lesson_master_id, period_key) DO UPDATE SET
			play_count = daily_lesson_states.play_count + 1,
			best_score = GREATEST(daily_lesson_states.best_score, EXCLUDED.best_score),
			updated_at = EXCLUDED.updated_at`,
		accountID,
		baseMasterID,
		periodKey,
		score,
		nowMs,
	).Error; err != nil {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		UPDATE user_character_lessons SET best_score = GREATEST(best_score, ?),
			reward_received_high_score = GREATEST(reward_received_high_score, ?), updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND character_base_master_id = ?`,
		score,
		rewardHighScoreAfter,
		nowMs,
		accountID,
		baseMasterID,
	).Error; err != nil {
		return nil, err
	}

	finishUpdates, err := s.buildLessonFinishUpdates(
		ctx,
		tx,
		accountID,
		baseMasterID,
		nowMs,
	)
	if err != nil {
		return nil, err
	}
	merged := dedupePIUpdates(
		append(finishUpdates, filterBaseAndLessonUpdates(updates)...),
	)
	lessonResult := &protocol.LessonResult{
		CharacterBaseMasterId: baseMasterID,
		StarPointResult:       starPointResult,
		HighScoreRewards:      highScoreRewards,
		HighScoreBefore:       highScoreBefore,
		HighScoreAfter:        highScoreAfter,
	}
	return &LessonSettlementResponse{
		Updates:      merged,
		LessonResult: lessonResult,
	}, nil
}

/////////////////// Lesson Projection Helpers ///////////////////

// existingPlainKeyPresent reports whether a plain game-day key already exists.
func existingPlainKeyPresent(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	plainKey string,
) bool {
	var count int64
	_ = tx.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM daily_lesson_states WHERE user_id = ? AND period_key = ?`,
		accountID,
		plainKey,
	).Scan(&count).Error
	return count > 0
}

// filterBaseAndLessonUpdates removes canonical base and lesson projections.
func filterBaseAndLessonUpdates(
	in []protocol.IDataObjectUnion,
) []protocol.IDataObjectUnion {
	out := make([]protocol.IDataObjectUnion, 0, len(in))
	for _, update := range in {
		switch update.Value.(type) {
		case *protocol.CharacterBase, *protocol.CharacterLesson:
			continue
		default:
			out = append(out, update)
		}
	}
	return out
}

// dedupePIUpdates deduplicates updates by concrete type and protocol object ID.
func dedupePIUpdates(in []protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	out := make([]protocol.IDataObjectUnion, 0, len(in))
	seen := map[string]int{}
	for _, update := range in {
		key := fmt.Sprintf("%T:%v", update.Value, piObjectID(update.Value))
		if index, ok := seen[key]; ok {
			out[index] = update
			continue
		}
		seen[key] = len(out)
		out = append(out, update)
	}
	return out
}

// piObjectID extracts a protocol object ID from an update value.
func piObjectID(value any) int64 {
	switch object := value.(type) {
	case interface{ GetId() int64 }:
		return object.GetId()
	}
	return 0
}

// mustMarshalMsgpack marshals a value to MessagePack.
func mustMarshalMsgpack(value any) []byte {
	body, _ := msgpack.Marshal(value)
	return body
}

// equalBytes compares two byte slices.
func equalBytes(first, second []byte) bool {
	if len(first) != len(second) {
		return false
	}
	for index := range first {
		if first[index] != second[index] {
			return false
		}
	}
	return true
}

/////////////////// Lesson Availability and Projection ///////////////////

// activeBuffValue returns the active buff effect value for a campaign effect.
func (s *Service) activeBuffValue(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	effectType protocol.CampaignEffectTypes,
	nowMs int64,
) (int32, error) {
	var buffMasterID int64
	if err := tx.WithContext(ctx).Raw(`SELECT buff_item_master_id FROM user_buff_item_statuses
		WHERE user_id = ? AND effect_type = ? AND valid_until > ? LIMIT 1`,
		accountID,
		int32(effectType),
		nowMs,
	).Scan(&buffMasterID).Error; err != nil {
		return 0, err
	}
	if buffMasterID <= 0 {
		return 0, nil
	}
	md := s.masterDB()
	if md != nil && md.BuffItemMaster != nil {
		if row, ok := md.BuffItemMaster.Find(buffMasterID); ok && row.EffectValue > 0 {
			return row.EffectValue, nil
		}
	}
	return 0, nil
}

// lessonAvailability returns used and remaining daily lesson counts.
func (s *Service) lessonAvailability(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	nowMs int64,
) (usedCount, remaining int32, err error) {
	periodKey := gameDayPeriodKey(nowMs)
	var used int64
	if err = tx.WithContext(ctx).Raw(`SELECT COALESCE(SUM(play_count), 0) FROM daily_lesson_states
		WHERE user_id = ? AND period_key IN (?, ?)`,
		accountID,
		periodKey,
		gameDayDateKey(nowMs),
	).Scan(&used).Error; err != nil {
		return 0, 0, err
	}
	var reserved int64
	if err = tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM live_sessions
		WHERE user_id = ? AND mode = ? AND state = ? AND expires_at > ?`,
		accountID,
		csLiveModeLesson,
		liveSessionStateStarted,
		nowMs,
	).Scan(&reserved).Error; err != nil {
		return 0, 0, err
	}
	bonus := int32(0)
	md := s.masterDB()
	nowTime := time.UnixMilli(nowMs)
	if md != nil && md.CampaignMaster != nil {
		for _, campaign := range md.CampaignMaster.All() {
			if campaign.CampaignEffectType != protocol.CampaignEffectTypes_LessonCount ||
				campaign.CampaignEffectValue <= 0 {
				continue
			}
			if !campaign.StartDate.IsZero() && !campaign.EndDate.IsZero() &&
				(nowTime.Before(campaign.StartDate) || !nowTime.Before(campaign.EndDate)) {
				continue
			}
			if campaign.CampaignEffectValue > bonus {
				bonus = campaign.CampaignEffectValue
			}
		}
	}
	buffBonus, err := s.activeBuffValue(
		ctx,
		tx,
		accountID,
		protocol.CampaignEffectTypes_LessonCount,
		nowMs,
	)
	if err != nil {
		return 0, 0, err
	}
	totalLimit := int64(1) + int64(bonus) + int64(buffBonus)
	remainingValue := totalLimit - used - reserved
	if remainingValue < 0 {
		remainingValue = 0
	}
	return int32(used), int32(remainingValue), nil
}

// readCharacterBaseFromRows projects owned character rows into a CharacterBase.
func readCharacterBaseFromRows(rows []piCharacterRow, baseMasterID int64) *protocol.CharacterBase {
	var baseID int64
	var costumeMasterID *int64
	var starRank, keyMissionLevel int32
	var totalStarPoint int64
	portalDisplay := false
	portalCharacterID := int64(0)
	minMasterID := int64(math.MaxInt64)
	for _, row := range rows {
		if row.CharacterBaseID != nil && *row.CharacterBaseID > 0 &&
			(baseID == 0 || *row.CharacterBaseID < baseID) {
			baseID = *row.CharacterBaseID
		}
		if row.StarRank > starRank {
			starRank = row.StarRank
		}
		if row.TotalStarPoint > totalStarPoint {
			totalStarPoint = row.TotalStarPoint
		}
		if row.KeyMissionLevel > keyMissionLevel {
			keyMissionLevel = row.KeyMissionLevel
		}
		if row.CostumeMasterID != nil && *row.CostumeMasterID > 0 &&
			(costumeMasterID == nil || *row.CostumeMasterID < *costumeMasterID) {
			value := *row.CostumeMasterID
			costumeMasterID = &value
		}
		if row.PortalDisplayAwakeningStatus {
			portalDisplay = true
		}
		if row.CharacterMasterID < minMasterID {
			minMasterID = row.CharacterMasterID
		}
	}
	if portalCharacterID <= 0 {
		for _, row := range rows {
			if row.PortalCharacterID == row.CharacterMasterID &&
				(portalCharacterID == 0 || row.PortalCharacterID < portalCharacterID) {
				portalCharacterID = row.PortalCharacterID
			}
		}
	}
	if portalCharacterID <= 0 {
		for _, row := range rows {
			if row.PortalCharacterID == row.ProtocolObjectID &&
				(portalCharacterID == 0 || row.CharacterMasterID < portalCharacterID) {
				portalCharacterID = row.CharacterMasterID
			}
		}
	}
	if portalCharacterID <= 0 && minMasterID != math.MaxInt64 {
		portalCharacterID = minMasterID
	}
	return &protocol.CharacterBase{
		Id:                           baseID,
		CharacterBaseMasterId:        baseMasterID,
		StarRank:                     starRank,
		TotalStarPoint:               int32(totalStarPoint),
		CostumeMasterId:              costumeMasterID,
		KeyMissionLevel:              keyMissionLevel,
		PortalCharacterId:            portalCharacterID,
		PortalDisplayAwakeningStatus: portalDisplay,
	}
}
