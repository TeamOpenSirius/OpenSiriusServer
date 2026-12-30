package event

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

/////////////////// Mission Reward Receipt ///////////////////

// ReceiveMissionRewards reconciles mission progress, claims cleared rewards for one mission,
// all missions in a category, or specific mission IDs, and returns the updated mission states
// along with Currency/Item/Nameplate grant updates (matching C# ReceiveCoreAsync).
func (s *Service) ReceiveMissionRewards(ctx context.Context, userID int64, missionID *int64, category *protocol.MissionCategories, missionIDs []int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	if userID <= 0 {
		return nil, emError(401, "unauthorized", ErrEventMissionDenied)
	}
	if missionID != nil && *missionID <= 0 {
		return nil, emError(500, "mission reward receive failed", ErrEventMissionInvalid)
	}
	res := newEMResult([]*protocol.ReceivedThing{})
	now := s.nowTime()
	nowMs := now.UnixMilli()
	if s.d.MasterData == nil || s.d.MasterData.Current() == nil {
		return nil, emError(500, "master data unavailable", ErrEventMissionNotFound)
	}
	md := s.d.MasterData.Current()
	touched := make(map[int64]bool)
	touch := func(id int64) { touched[id] = true }
	pendingCleared := make(map[int64]int64)
	upsert := func(ux context.Context, udb *gorm.DB, uid, mid, val int64, atLeast, replace bool) error {
		prevCleared := false
		var existingRows []struct {
			PeriodKey string `gorm:"column:period_key"`
			Status    int32  `gorm:"column:status"`
			ClaimedAt *int64 `gorm:"column:claimed_at"`
		}
		if mm, ok := s.findMissionMaster(mid); ok {
			pKey := emMissionPeriodKey(*mm, now)
			_ = udb.WithContext(ux).Raw(
				`SELECT period_key, status, claimed_at FROM mission_progress WHERE user_id = ? AND mission_master_id = ?`,
				uid, mid,
			).Scan(&existingRows).Error
			for _, er := range existingRows {
				if er.PeriodKey == pKey || (pKey != "permanent" && er.PeriodKey == "permanent") {
					prevCleared = er.Status >= emStatusCleared || er.ClaimedAt != nil
					break
				}
			}
		}
		touch(mid)
		if err := s.emUpsertMissionProgress(ux, udb, uid, mid, val, atLeast, replace, nowMs); err != nil {
			return err
		}
		if mm, ok := s.findMissionMaster(mid); ok {
			var newStatus int32
			var newStage int64
			_ = udb.WithContext(ux).Raw(
				`SELECT status, current_stage_master_id FROM mission_progress WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
				uid, mid, emMissionPeriodKey(*mm, now),
			).Row().Scan(&newStatus, &newStage)
			if !prevCleared && newStatus >= emStatusCleared {
				pendingCleared[mid] = newStage
			}
		}
		return nil
	}

	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		// 1. Repair daily free pack mission 100400 when purchased.
		purchased, err := s.emDailyFreePackPurchased(ctx, tx, userID, emDailyPeriodKey(now))
		if err != nil {
			return err
		}
		if purchased {
			if err := upsert(ctx, tx, userID, 100400, 1, false, false); err != nil {
				return err
			}
		}

		// 2. Refresh daily completion aggregate mission 100300.
		dailyCompleted, err := s.emActiveDailyCompletedCount(ctx, tx, userID, md, emDailyPeriodKey(now), now)
		if err != nil {
			return err
		}
		if err := upsert(ctx, tx, userID, 100300, dailyCompleted, true, false); err != nil {
			return err
		}

		// 3. Reconcile beginner missions when requested (and no non-beginner mission ID).
		if category == nil || *category == protocol.MissionCategories_Beginner {
			isBeginnerScope := true
			if missionID != nil {
				m, ok := s.findMissionMaster(*missionID)
				isBeginnerScope = ok && m.MissionCategory == protocol.MissionCategories_Beginner
			}
			if isBeginnerScope {
				if err := s.emReconcileBeginnerMissions(ctx, tx, userID, md, nowMs, upsert); err != nil {
					return err
				}
			}
		}

		// 4. Repair candidates: existing rows in current period whose progress is at least stored.
		repairRows, err := s.loadMissionRows(ctx, tx, userID, false)
		if err != nil {
			return err
		}
		activeComeback, err := s.emActiveComebackCampaignID(ctx, tx, userID)
		if err != nil {
			return err
		}
		for i := range repairRows {
			r := &repairRows[i]
			if missionID != nil && r.MissionMasterID != *missionID {
				continue
			}
			m, ok := s.findMissionMaster(r.MissionMasterID)
			if !ok || !emMissionIsActive(*m, now) {
				continue
			}
			expectedKey := emMissionPeriodKey(*m, now)
			if r.PeriodKey != expectedKey && r.PeriodKey != "permanent" {
				continue
			}
			if m.ComebackCampaignMasterId != nil && *m.ComebackCampaignMasterId > 0 &&
				(activeComeback == nil || *m.ComebackCampaignMasterId != *activeComeback) {
				continue
			}
			if category != nil && m.MissionCategory != *category {
				continue
			}
			if err := upsert(ctx, tx, userID, r.MissionMasterID, r.Progress, true, false); err != nil {
				return err
			}
		}

		// 5. Load claimable rows: status >= 2 and unclaimed.
		rows, err := s.loadMissionRows(ctx, tx, userID, true)
		if err != nil {
			return err
		}
		unlockedBeginner, err := s.emUnlockedBeginnerMissionIDs(ctx, tx, userID, md, now)
		if err != nil {
			return err
		}
		grants := make([]emRewardGrant, 0)
		acc := newEMGrantAccumulator()
		type claimedMission struct {
			row  emMissionRow
			next *protocol.MissionStageMaster
		}
		claims := make([]claimedMission, 0)
		for i := range rows {
			r := rows[i]
			if missionID != nil && r.MissionMasterID != *missionID {
				continue
			}
			m, ok := s.findMissionMaster(r.MissionMasterID)
			if !ok || !emMissionIsActive(*m, now) {
				continue
			}
			pKey := emMissionPeriodKey(*m, now)
			if r.PeriodKey != pKey {
				continue
			}
			if category != nil && m.MissionCategory != *category {
				continue
			}
			if r.ClaimedAt != nil || r.Status < emStatusCleared {
				continue
			}
			if m.MissionCategory == protocol.MissionCategories_Beginner && unlockedBeginner != nil && !unlockedBeginner[r.MissionMasterID] {
				continue
			}
			stages := emSortedStages(m)
			idx := -1
			for si, st := range stages {
				if st.Id == r.CurrentStageMasterID {
					idx = si
					break
				}
			}
			if idx < 0 || stages[idx].StageGoalValue <= 0 || r.Progress < stages[idx].StageGoalValue {
				continue
			}
			var next *protocol.MissionStageMaster
			if idx+1 < len(stages) {
				next = stages[idx+1]
			}
			for _, rw := range stages[idx].Rewards {
				if rw != nil && rw.ThingQuantity > 0 {
					grants = append(grants, emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity})
				}
			}
			touch(r.MissionMasterID)
			claims = append(claims, claimedMission{row: r, next: next})
		}

		if len(grants) > 0 {
			if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
				return err
			}
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Updates = append(res.Updates, acc.updates...)
		for _, cm := range claims {
			if err := s.emAdvanceClaimedMission(ctx, tx, &cm.row, cm.next, nowMs); err != nil {
				return err
			}
		}
		merged, effects, err := s.emCollectTouchedMissions(ctx, tx, userID, touched, pendingCleared, now)
		if err != nil {
			return err
		}
		res.Updates = append(res.Updates, merged...)
		res.Effects = append(res.Effects, effects...)
		res.Payload = acc.receivedThings()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

/////////////////// Touched Mission Collection ///////////////////

// CollectTouchedMissions returns mission updates and cleared effects for touched
// mission IDs inside an existing transaction.
func (s *Service) CollectTouchedMissions(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	touched map[int64]bool,
	pendingCleared map[int64]int64,
	now time.Time,
) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	return s.emCollectTouchedMissions(ctx, tx, userID, touched, pendingCleared, now)
}

func (s *Service) emCollectTouchedMissions(ctx context.Context, tx *gorm.DB, userID int64, touched map[int64]bool, pendingCleared map[int64]int64, now time.Time) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	out := make([]protocol.IDataObjectUnion, 0)
	effects := make([]protocol.INotificationObjectUnion, 0)
	if len(touched) == 0 {
		return out, effects, nil
	}
	ids := make([]int64, 0, len(touched))
	for id := range touched {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var rows []emMissionRow
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	pgArray := "{" + strings.Join(parts, ",") + "}"
	// Intentionally no ORDER BY: C# ReceiveCoreAsync also emits repaired mission updates
	// in non-deterministic order (unordered query feeding Dictionary insertion order),
	// so keep database heap order rather than imposing a new ordering contract.
	if err := tx.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
		 FROM mission_progress WHERE user_id = ? AND mission_master_id = ANY(?::bigint[])`,
		userID, pgArray,
	).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	for i := range rows {
		r := &rows[i]
		m, ok := s.findMissionMaster(r.MissionMasterID)
		if !ok || r.PeriodKey != emMissionPeriodKey(*m, now) || r.ProtocolObjectID <= 0 {
			continue
		}
		stages := emSortedStages(m)
		stageIdx := emFindStageIndex(stages, r.CurrentStageMasterID)
		if stageIdx < 0 {
			continue
		}
		pm := emToProtocolMission(r)
		pm.IsCleared = r.ClaimedAt != nil || (stages[stageIdx].StageGoalValue > 0 && r.Progress >= stages[stageIdx].StageGoalValue)
		out = append(out, protocol.IDataObjectUnion{Value: pm})
		if st, ok := pendingCleared[r.MissionMasterID]; ok && pm.IsCleared && !pm.IsRewardReceived && st == r.CurrentStageMasterID {
			effects = append(effects, protocol.INotificationObjectUnion{Value: &protocol.MissionCleared{
				MissionMasterId:      r.MissionMasterID,
				MissionStageMasterId: r.CurrentStageMasterID,
			}})
		}
	}
	return out, effects, nil
}

/////////////////// Pickup Character Mission Rewards ///////////////////

// ReceivePickupCharacterMissionRewards claims pickup character mission detail rewards.
func (s *Service) ReceivePickupCharacterMissionRewards(ctx context.Context, userID, missionMasterID int64, detailMasterID *int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	if s.d.MasterData == nil || s.d.MasterData.Current() == nil {
		return nil, emError(404, "mission_master_not_found", ErrEventMissionNotFound)
	}
	md := s.d.MasterData.Current()
	if md.PickupCharacterMissionMaster == nil || md.PickupCharacterMissionDetailGroupMaster == nil {
		return nil, emError(404, "mission_master_not_found", ErrEventMissionNotFound)
	}
	master, ok := md.PickupCharacterMissionMaster.Find(missionMasterID)
	if !ok {
		return nil, emError(404, "mission_master_not_found", ErrEventMissionNotFound)
	}
	group, ok := md.PickupCharacterMissionDetailGroupMaster.Find(master.PickupCharacterMissionDetailGroupMasterId)
	if !ok || len(group.Details) == 0 {
		return nil, emError(404, "detail_group_master_not_found", ErrEventMissionNotFound)
	}
	now := s.nowTime()
	if (!master.StartDate.IsZero() && now.Before(master.StartDate)) || (!master.EndDate.IsZero() && !now.Before(master.EndDate)) {
		return nil, emError(400, "mission_not_active", ErrEventMissionNotEligible)
	}
	nowMs := now.UnixMilli()

	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		var ch struct {
			ID             int64 `gorm:"column:id"`
			Level          int32 `gorm:"column:level"`
			AwakeningLevel int32 `gorm:"column:awakening_level"`
			BloomLevel     int32 `gorm:"column:bloom_level"`
			TalentStage    int32 `gorm:"column:talent_stage"`
			SenseLevel     int32 `gorm:"column:sense_level"`
			SecondarySense int32 `gorm:"column:secondary_sense_level"`
			ReadOrder      int32 `gorm:"column:read_episode_order"`
		}
		if err := tx.Raw(
			`SELECT id, level, awakening_level, bloom_level, talent_stage, sense_level, secondary_sense_level, read_episode_order
			 FROM character_instances WHERE user_id = ? AND character_master_id = ? ORDER BY protocol_object_id LIMIT 1`,
			userID, master.CharacterMasterId,
		).Scan(&ch).Error; err != nil {
			return err
		}
		if ch.ID == 0 {
			return emError(400, "character_not_owned", ErrEventMissionDenied)
		}

		var rawMsgpack []byte
		if err := tx.Raw(`SELECT received_detail_master_ids_msgpack FROM pickup_character_mission_states WHERE user_id = ? AND mission_master_id = ?`, userID, missionMasterID).Scan(&rawMsgpack).Error; err != nil {
			return err
		}
		received := make(map[int64]bool)
		if len(rawMsgpack) > 0 {
			var ids []int64
			if err := msgpack.Unmarshal(rawMsgpack, &ids); err == nil {
				for _, id := range ids {
					received[id] = true
				}
			}
		}

		details := make([]*protocol.PickupCharacterMissionDetailMaster, 0, len(group.Details))
		for _, d := range group.Details {
			if d != nil {
				details = append(details, d)
			}
		}
		sort.SliceStable(details, func(i, j int) bool {
			if details[i].Order != details[j].Order {
				return details[i].Order < details[j].Order
			}
			return details[i].Id < details[j].Id
		})

		currentVal := func(c protocol.PickupCharacterMissionCheckCondition) int64 {
			switch c {
			case protocol.PickupCharacterMissionCheckCondition_Level:
				return int64(ch.Level)
			case protocol.PickupCharacterMissionCheckCondition_AwakeningPhase:
				return int64(ch.AwakeningLevel)
			case protocol.PickupCharacterMissionCheckCondition_TalentStage:
				t := ch.TalentStage
				if ch.BloomLevel > t {
					t = ch.BloomLevel
				}
				return int64(t)
			case protocol.PickupCharacterMissionCheckCondition_SenseLevel:
				s1 := ch.SenseLevel
				if ch.SecondarySense > s1 {
					s1 = ch.SecondarySense
				}
				return int64(s1)
			case protocol.PickupCharacterMissionCheckCondition_EpisodeOrder:
				return int64(ch.ReadOrder)
			default:
				return 0
			}
		}

		grants := make([]emRewardGrant, 0)
		claimedIDs := make([]int64, 0)
		for _, d := range details {
			if d.Id <= 0 || received[d.Id] || currentVal(d.CheckCondition) < int64(d.GoalValue) {
				continue
			}
			if detailMasterID != nil && d.Id != *detailMasterID {
				continue
			}
			claimedIDs = append(claimedIDs, d.Id)
			for _, rw := range d.Rewards {
				if rw != nil && rw.ThingQuantity > 0 {
					grants = append(grants, emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity})
				}
			}
		}
		if detailMasterID != nil {
			exists := false
			for _, d := range details {
				if d.Id == *detailMasterID {
					exists = true
					break
				}
			}
			if !exists {
				return emError(404, "mission_detail_not_found", ErrEventMissionNotFound)
			}
			if received[*detailMasterID] {
				return emError(400, "mission_detail_already_received", ErrEventMissionNotEligible)
			}
			if len(claimedIDs) == 0 {
				return emError(400, "mission_detail_not_cleared", ErrEventMissionNotEligible)
			}
		}

		allReceived := make([]int64, 0, len(received)+len(claimedIDs))
		for id := range received {
			allReceived = append(allReceived, id)
		}
		allReceived = append(allReceived, claimedIDs...)
		sort.Slice(allReceived, func(i, j int) bool { return allReceived[i] < allReceived[j] })
		uniq := make([]int64, 0, len(allReceived))
		var prev int64 = -1
		for _, v := range allReceived {
			if v != prev {
				uniq = append(uniq, v)
				prev = v
			}
		}
		encoded, err := msgpack.Marshal(uniq)
		if err != nil {
			return err
		}
		if err := tx.Exec(
			`INSERT INTO pickup_character_mission_states (user_id, mission_master_id, received_detail_master_ids_msgpack, updated_at, revision)
			 VALUES (?, ?, ?, ?, 1)
			 ON CONFLICT (user_id, mission_master_id)
			 DO UPDATE SET received_detail_master_ids_msgpack = EXCLUDED.received_detail_master_ids_msgpack,
			               updated_at = EXCLUDED.updated_at,
			               revision = pickup_character_mission_states.revision + 1`,
			userID, missionMasterID, encoded, nowMs,
		).Error; err != nil {
			return err
		}

		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.PickupCharacterMission{
			PickupCharacterMissionMasterId: missionMasterID,
			ReceivedDetailMasterIds:        uniq,
		}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
