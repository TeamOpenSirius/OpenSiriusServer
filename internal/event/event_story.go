package event

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Event User State and Tips ///////////////////

func (s *Service) upsertEventUserState(ctx context.Context, db *gorm.DB, userID int64, eventType int32, eventMasterID int64, mutate func(*emEventUserState)) (*emEventUserState, error) {
	var state emEventUserState
	nowMs := s.nowMs()
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND event_type = ? AND event_master_id = ?", userID, eventType, eventMasterID).
		First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		state = emEventUserState{
			UserID:        userID,
			EventMasterID: eventMasterID,
			EventType:     eventType,
			StateJSON:     "{}",
			StartedAt:     &nowMs,
			UpdatedAt:     nowMs,
			Revision:      1,
		}
		if eventType == emEventTypeStory || eventType == emEventTypeNoneStory {
			state.LoginDays = 1
		}
		if mutate != nil {
			mutate(&state)
		}
		if state.StateJSON == "" {
			state.StateJSON = "{}"
		}
		err = db.WithContext(ctx).Exec(
			`INSERT INTO event_user_states
			 (user_id, event_master_id, event_type, phase, points, rank_score, read_tips, login_days, state_json, started_at, updated_at, revision, camp_type, camp_support_point)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?, ?, 1, ?, ?)`,
			userID, eventMasterID, eventType, state.Phase, state.Points, state.RankScore, state.ReadTips,
			state.LoginDays, state.StateJSON, state.StartedAt, nowMs, state.CampType, state.CampSupportPoint,
		).Error
		return &state, err
	}
	if err != nil {
		return nil, err
	}
	if mutate != nil {
		mutate(&state)
	}
	if state.StateJSON == "" {
		state.StateJSON = "{}"
	}
	state.UpdatedAt = nowMs
	state.Revision++
	err = db.WithContext(ctx).Exec(
		`UPDATE event_user_states
		 SET phase = ?, points = ?, rank_score = ?, read_tips = ?, login_days = ?, state_json = ?::jsonb,
		     updated_at = ?, revision = ?, camp_type = ?, camp_support_point = ?
		 WHERE user_id = ? AND event_type = ? AND event_master_id = ?`,
		state.Phase, state.Points, state.RankScore, state.ReadTips, state.LoginDays, state.StateJSON,
		state.UpdatedAt, state.Revision, state.CampType, state.CampSupportPoint, userID, eventType, eventMasterID,
	).Error
	return &state, err
}

// MarkEventTips persists read_tips in event_user_states and returns the updated Event/StoryEvent object.
func (s *Service) MarkEventTips(ctx context.Context, userID int64, eventType int32, eventMasterID int64) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	md := s.d.MasterData.Current()
	if md == nil {
		return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	switch eventType {
	case emEventTypeStory:
		if md.StoryEventMaster == nil {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
		if _, ok := md.StoryEventMaster.Find(eventMasterID); !ok {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	case emEventTypeNoneStory:
		if md.EventMaster == nil {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
		if _, ok := md.EventMaster.Find(eventMasterID); !ok {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	case emEventTypeCharacterPt:
		if md.CharacterPointEventMaster == nil {
			return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
		}
		if _, ok := md.CharacterPointEventMaster.Find(eventMasterID); !ok {
			return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
		}
	}
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		state, err := s.upsertEventUserState(ctx, tx, userID, eventType, eventMasterID, func(st *emEventUserState) {
			st.ReadTips = true
		})
		if err != nil {
			return err
		}
		res.Payload.IsSuccess = true
		ptsTime := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
		if state.PointsUpdatedAt != nil {
			ptsTime = time.UnixMilli(*state.PointsUpdatedAt).UTC()
		}
		var lastRank *int32
		if state.RankScore > 0 {
			v := int32(state.RankScore)
			lastRank = &v
		}
		if eventType == emEventTypeStory {
			res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.StoryEvent{
				Id:                       eventMasterID,
				StoryEventMasterId:       eventMasterID,
				TotalAcquiredPoint:       int32(state.Points),
				AcquiredPointUpdatedDate: ptsTime,
				LastRank:                 lastRank,
				ReadTips:                 state.ReadTips,
				LoginDays:                state.LoginDays,
			}})
		} else if eventType == emEventTypeCharacterPt {
			stateMeta := struct {
				ProtocolObjectID int64 `json:"protocolObjectId"`
				GroupValue       int64 `json:"groupValue"`
			}{}
			_ = json.Unmarshal([]byte(state.StateJSON), &stateMeta)
			if stateMeta.ProtocolObjectID <= 0 {
				stateMeta.ProtocolObjectID = eventMasterID
			}
			var cbPtr *int64
			if stateMeta.GroupValue > 0 {
				v := stateMeta.GroupValue
				cbPtr = &v
			}
			res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.CharacterPointEvent{
				Id:                          stateMeta.ProtocolObjectID,
				CharacterPointEventMasterId: eventMasterID,
				CharacterBaseMasterId:       cbPtr,
				TotalAcquiredPoint:          int32(state.Points),
				LastRank:                    int32(state.RankScore),
				ReadTips:                    state.ReadTips,
			}})
		} else {
			res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.Event{
				Id:                       eventMasterID,
				EventMasterId:            eventMasterID,
				TotalAcquiredPoint:       int32(state.Points),
				AcquiredPointUpdatedDate: ptsTime,
				LastRank:                 lastRank,
				ReadTips:                 state.ReadTips,
				LoginDays:                state.LoginDays,
			}})
		}
		return nil
	})
	if err != nil {
		res.Payload.IsSuccess = false
		return res, err
	}
	return res, nil
}

/////////////////// Character Point Event State ///////////////////

// GetCharacterPointEventInformation returns current character point event totals.
func (s *Service) GetCharacterPointEventInformation(ctx context.Context, userID, eventMasterID int64) (*EventMissionResult[*protocol.CharacterPointEventInformationResult], error) {
	res := newEMResult(&protocol.CharacterPointEventInformationResult{})
	md := s.d.MasterData.Current()
	if md == nil || md.CharacterPointEventMaster == nil {
		return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.CharacterPointEventMaster.Find(eventMasterID); !ok {
		return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
	}
	var state emEventUserState
	err := s.d.DB.WithContext(ctx).
		Where("user_id = ? AND event_type = ? AND event_master_id = ?", userID, emEventTypeCharacterPt, eventMasterID).
		First(&state).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	res.Payload.CurrentTotalPoint = state.Points
	return res, nil
}

// SetCharacterPointEventCharacter persists the selected character for a CharacterPoint event.
func (s *Service) SetCharacterPointEventCharacter(ctx context.Context, userID, eventMasterID, charBaseMasterID int64) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	md := s.d.MasterData.Current()
	if md == nil || md.CharacterPointEventMaster == nil {
		return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.CharacterPointEventMaster.Find(eventMasterID); !ok {
		return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
	}
	if md.CharacterBaseMaster != nil {
		if _, ok := md.CharacterBaseMaster.Find(charBaseMasterID); !ok {
			return res, emError(404, "character_base_master_not_found", ErrEventMissionNotFound)
		}
	}
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		var cnt int64
		_ = tx.Raw(`SELECT count(*) FROM character_instances WHERE user_id = ? AND character_base_master_id = ?`, userID, charBaseMasterID).Scan(&cnt).Error
		if cnt == 0 {
			return emError(409, "character_not_owned", ErrEventMissionConflict)
		}
		protoID, err := s.nextProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		state, err := s.upsertEventUserState(ctx, tx, userID, emEventTypeCharacterPt, eventMasterID, func(st *emEventUserState) {
			m := map[string]any{}
			_ = json.Unmarshal([]byte(st.StateJSON), &m)
			if _, ok := m["protocolObjectId"]; !ok {
				m["protocolObjectId"] = protoID
			}
			m["groupValue"] = charBaseMasterID
			raw, _ := json.Marshal(m)
			st.StateJSON = string(raw)
		})
		if err != nil {
			return err
		}
		if err := s.upsertEventProgressEntry(ctx, tx, userID, eventMasterID, emProgressSelectedCh, 0, charBaseMasterID); err != nil {
			return err
		}
		var meta struct {
			ProtocolObjectID int64 `json:"protocolObjectId"`
			GroupValue       int64 `json:"groupValue"`
		}
		_ = json.Unmarshal([]byte(state.StateJSON), &meta)
		if meta.ProtocolObjectID <= 0 {
			meta.ProtocolObjectID = eventMasterID
		}
		var cbPtr *int64
		if meta.GroupValue > 0 {
			v := meta.GroupValue
			cbPtr = &v
		}
		res.Payload.IsSuccess = true
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.CharacterPointEvent{
			Id:                          meta.ProtocolObjectID,
			CharacterPointEventMasterId: eventMasterID,
			CharacterBaseMasterId:       cbPtr,
			TotalAcquiredPoint:          int32(state.Points),
			LastRank:                    int32(state.RankScore),
			ReadTips:                    state.ReadTips,
		}})
		return nil
	})
	if err != nil {
		res.Payload.IsSuccess = false
		return res, err
	}
	return res, nil
}

/////////////////// Event Progress and Threshold Rewards ///////////////////

func (s *Service) upsertEventProgressEntry(ctx context.Context, db *gorm.DB, userID, eventMasterID int64, progressType int32, progressMasterID, value int64) error {
	return db.WithContext(ctx).Exec(
		`INSERT INTO event_progress_entries (user_id, event_master_id, progress_type, progress_master_id, value, status, updated_at)
		 VALUES (?, ?, ?, ?, ?, 1, ?)
		 ON CONFLICT (user_id, event_master_id, progress_type, progress_master_id)
		 DO UPDATE SET value = EXCLUDED.value, status = 1, updated_at = EXCLUDED.updated_at`,
		userID, eventMasterID, progressType, progressMasterID, value, s.nowMs(),
	).Error
}

type emThresholdReward struct {
	id        int64
	threshold int64
	grants    []emRewardGrant
}

func (s *Service) claimEventThresholds(ctx context.Context, userID int64, eventMasterID int64, eventType int32, rewardType int32, rewards []emThresholdReward) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		var points int64
		_ = tx.Raw(`SELECT points FROM event_user_states WHERE user_id = ? AND event_master_id = ? AND event_type = ?`, userID, eventMasterID, eventType).Scan(&points).Error
		var claimedIDs []int64
		if err := tx.Raw(`SELECT reward_master_id FROM event_reward_claims WHERE user_id = ? AND event_master_id = ? AND reward_type = ?`, userID, eventMasterID, rewardType).Scan(&claimedIDs).Error; err != nil {
			return err
		}
		claimed := make(map[int64]bool, len(claimedIDs))
		for _, id := range claimedIDs {
			claimed[id] = true
		}
		nowMs := s.nowMs()
		grants := make([]emRewardGrant, 0)
		for _, r := range rewards {
			if r.id <= 0 || claimed[r.id] || points < r.threshold {
				continue
			}
			if err := tx.Exec(
				`INSERT INTO event_reward_claims (user_id, event_master_id, reward_type, reward_master_id, claimed_at)
				 VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				userID, eventMasterID, rewardType, r.id, nowMs,
			).Error; err != nil {
				return err
			}
			grants = append(grants, r.grants...)
		}
		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ReceiveTotalPointEventReward claims point threshold rewards for a TotalPointEvent.
func (s *Service) ReceiveTotalPointEventReward(ctx context.Context, userID, eventMasterID int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	md := s.d.MasterData.Current()
	if md == nil || md.TotalPointEventMaster == nil || md.TotalPointEventRewardMaster == nil {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.TotalPointEventMaster.Find(eventMasterID); !ok {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	list := make([]emThresholdReward, 0)
	for _, r := range md.TotalPointEventRewardMaster.All() {
		if r.TotalPointEventMasterId == eventMasterID && r.Id > 0 && r.Point >= 0 {
			list = append(list, emThresholdReward{
				id:        r.Id,
				threshold: r.Point,
				grants:    []emRewardGrant{{Type: r.ThingType, MasterID: r.ThingId, Quantity: r.ThingQuantity}},
			})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].id < list[j].id })
	return s.claimEventThresholds(ctx, userID, eventMasterID, emEventTypeTotalPoint, emRewardTotalPoint, list)
}

// ReceiveCircleEventCirclePointReward claims circle point threshold rewards.
func (s *Service) ReceiveCircleEventCirclePointReward(ctx context.Context, userID, circleEventMasterID int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	md := s.d.MasterData.Current()
	if md == nil || md.CircleEventMaster == nil || md.CircleEventCirclePointRewardMaster == nil {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	circleRowID := circleEventMasterID
	if _, ok := md.CircleEventMaster.Find(circleEventMasterID); !ok {
		found := false
		for _, ce := range md.CircleEventMaster.All() {
			if ce.EventMasterId == circleEventMasterID {
				circleRowID = ce.Id
				found = true
				break
			}
		}
		if !found {
			return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	}
	list := make([]emThresholdReward, 0)
	for _, r := range md.CircleEventCirclePointRewardMaster.All() {
		if r.CircleEventMasterId == circleRowID && r.Id > 0 && r.Point >= 0 {
			list = append(list, emThresholdReward{
				id:        r.Id,
				threshold: r.Point,
				grants:    []emRewardGrant{{Type: r.ThingType, MasterID: r.ThingId, Quantity: r.ThingQuantity}},
			})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].id < list[j].id })
	return s.claimEventThresholds(ctx, userID, circleEventMasterID, emEventTypeCircle, emRewardCirclePoint, list)
}

/////////////////// Circle Event and Camp State ///////////////////

// ResetCircleEventMissionCount increments the circle mission refresh count.
func (s *Service) ResetCircleEventMissionCount(ctx context.Context, userID, circleEventMasterID int64) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	md := s.d.MasterData.Current()
	if md == nil || md.CircleEventMaster == nil {
		return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.CircleEventMaster.Find(circleEventMasterID); !ok {
		return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	nowMs := s.nowMs()
	err := s.d.DB.WithContext(ctx).Exec(
		`INSERT INTO event_progress_entries (user_id, event_master_id, progress_type, progress_master_id, value, status, updated_at)
		 VALUES (?, ?, ?, 0, 1, 1, ?)
		 ON CONFLICT (user_id, event_master_id, progress_type, progress_master_id)
		 DO UPDATE SET value = event_progress_entries.value + 1, updated_at = EXCLUDED.updated_at`,
		userID, circleEventMasterID, emProgressCircleFresh, nowMs,
	).Error
	res.Payload.IsSuccess = err == nil
	return res, err
}

// SelectCamp persists camp selection into event_user_states.
func (s *Service) SelectCamp(ctx context.Context, userID, eventMasterID int64, campType int32) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	if campType != 1 && campType != 2 {
		return res, emError(400, "invalid_camp_selection", ErrEventMissionInvalid)
	}
	md := s.d.MasterData.Current()
	if md != nil && md.EventMaster != nil {
		if _, ok := md.EventMaster.Find(eventMasterID); !ok {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	}
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		_, err := s.upsertEventUserState(ctx, tx, userID, emEventTypeCamp, eventMasterID, func(st *emEventUserState) {
			st.CampType = campType
		})
		return err
	})
	res.Payload.IsSuccess = err == nil
	return res, err
}

// GrowStoryEventHighScoreBuffSetting persists high score buff level progression.
func (s *Service) GrowStoryEventHighScoreBuffSetting(ctx context.Context, userID, storyEventID, buffSettingID int64, levelTo int32) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	if levelTo <= 0 {
		return res, emError(400, "invalid_buff_level", ErrEventMissionInvalid)
	}
	md := s.d.MasterData.Current()
	if md != nil && md.StoryEventMaster != nil {
		if _, ok := md.StoryEventMaster.Find(storyEventID); !ok {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	}
	var cur int64
	_ = s.d.DB.WithContext(ctx).Raw(
		`SELECT value FROM event_progress_entries WHERE user_id = ? AND event_master_id = ? AND progress_type = ? AND progress_master_id = ?`,
		userID, storyEventID, emProgressBuffLevel, buffSettingID,
	).Scan(&cur).Error
	if levelTo <= int32(cur) {
		return res, emError(409, "buff_level_not_increased", ErrEventMissionConflict)
	}
	if err := s.upsertEventProgressEntry(ctx, s.d.DB, userID, storyEventID, emProgressBuffLevel, buffSettingID, int64(levelTo)); err != nil {
		return res, err
	}
	res.Payload.IsSuccess = true
	return res, nil
}
