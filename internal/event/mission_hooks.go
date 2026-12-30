package event

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Profile Beginner Mission Reconciliation ///////////////////

func loadProfileMissionRow(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	master *protocol.MissionMaster,
	now time.Time,
) (*emMissionRow, error) {
	var row emMissionRow
	if err := tx.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id,
		        updated_at, revision
		 FROM mission_progress
		 WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
		accountID, master.Id, emMissionPeriodKey(*master, now),
	).Scan(&row).Error; err != nil {
		return nil, err
	}
	if row.UserID == 0 {
		return nil, nil
	}
	return &row, nil
}

func missionRowIsCleared(row *emMissionRow) bool {
	return row != nil && (row.Status >= emStatusCleared || row.ClaimedAt != nil)
}

// ReconcileProfileBeginnerMissions reconciles profile-derived beginner
// missions and aggregates, returning keyed mission updates and cleared effects.
func (s *Service) ReconcileProfileBeginnerMissions(
	ctx context.Context,
	tx *gorm.DB,
	accountID, nowMs int64,
) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	if s.d == nil || s.d.MasterData == nil || s.d.MasterData.Current() == nil {
		return nil, nil, nil
	}
	md := s.d.MasterData.Current()
	if md == nil || md.MissionMaster == nil {
		return nil, nil, nil
	}
	now := time.UnixMilli(nowMs).UTC()
	masters := make(map[int64]*protocol.MissionMaster, 42)
	for _, master := range md.MissionMaster.All() {
		if master.MissionCategory != protocol.MissionCategories_Beginner ||
			master.Id < 1 || master.Id > 42 || !emMissionIsActive(master, now) {
			continue
		}
		value := master
		masters[master.Id] = &value
	}
	if len(masters) == 0 {
		return nil, nil, nil
	}

	var profile struct {
		PlayerRank      int64    `gorm:"column:player_rank"`
		Nameplate       *int64   `gorm:"column:nameplate_master_id"`
		Trophy1         *int64   `gorm:"column:trophy_master_id"`
		Trophy2         *int64   `gorm:"column:trophy_master_id_2"`
		Trophy3         *int64   `gorm:"column:trophy_master_id_3"`
		Comment         string   `gorm:"column:comment"`
		PlayerRateExact *float64 `gorm:"column:player_rate_exact"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT player_rank, nameplate_master_id, trophy_master_id,
		        trophy_master_id_2, trophy_master_id_3,
		        COALESCE(comment, '') AS comment, player_rate_exact
		 FROM user_profiles
		 WHERE user_id = ?`,
		accountID,
	).Scan(&profile).Error; err != nil {
		return nil, nil, err
	}
	positive := func(value *int64) bool { return value != nil && *value > 0 }
	nameplateOrTrophy := int64(0)
	if positive(profile.Nameplate) || positive(profile.Trophy1) ||
		positive(profile.Trophy2) || positive(profile.Trophy3) {
		nameplateOrTrophy = 1
	}
	commentSet := int64(0)
	if strings.TrimSpace(profile.Comment) != "" {
		commentSet = 1
	}
	playerRate := int64(0)
	if profile.PlayerRateExact != nil && *profile.PlayerRateExact > 0 {
		playerRate = int64(*profile.PlayerRateExact)
	}
	metricOrder := []int64{7, 13, 19, 25, 31, 37, 27, 28, 29}
	metricValues := map[int64]int64{
		7:  profile.PlayerRank,
		13: profile.PlayerRank,
		19: profile.PlayerRank,
		25: profile.PlayerRank,
		31: profile.PlayerRank,
		37: profile.PlayerRank,
		27: nameplateOrTrophy,
		28: commentSet,
		29: playerRate,
	}

	touched := make(map[int64]bool, len(masters))
	pendingCleared := make(map[int64]int64)
	apply := func(masterID, value int64, replaceValue bool) error {
		master, ok := masters[masterID]
		if !ok {
			return nil
		}
		before, err := loadProfileMissionRow(ctx, tx, accountID, master, now)
		if err != nil {
			return err
		}
		if err := s.emUpsertMissionProgress(
			ctx, tx, accountID, masterID, value, true, replaceValue, nowMs,
		); err != nil {
			return err
		}
		after, err := loadProfileMissionRow(ctx, tx, accountID, master, now)
		if err != nil {
			return err
		}
		if after == nil {
			return nil
		}
		touched[masterID] = true
		if !missionRowIsCleared(before) && missionRowIsCleared(after) && after.ClaimedAt == nil {
			pendingCleared[masterID] = after.CurrentStageMasterID
		}
		return nil
	}

	for _, masterID := range metricOrder {
		if err := apply(masterID, metricValues[masterID], false); err != nil {
			return nil, nil, err
		}
	}

	rows, err := s.loadMissionRows(ctx, tx, accountID, false)
	if err != nil {
		return nil, nil, err
	}
	completed := make(map[int64]bool)
	for _, row := range rows {
		if row.PeriodKey != "permanent" || row.MissionMasterID < 1 || row.MissionMasterID > 42 {
			continue
		}
		if row.ClaimedAt != nil {
			completed[row.MissionMasterID] = true
			continue
		}
		master, ok := masters[row.MissionMasterID]
		if !ok {
			continue
		}
		stages := emSortedStages(master)
		stageIndex := emFindStageIndex(stages, row.CurrentStageMasterID)
		if row.Status >= emStatusCleared && stageIndex >= 0 &&
			stages[stageIndex].StageGoalValue > 0 &&
			row.Progress >= stages[stageIndex].StageGoalValue {
			completed[row.MissionMasterID] = true
		}
	}

	for _, aggregateID := range []int64{6, 12, 18, 24, 30, 36, 42} {
		if _, ok := masters[aggregateID]; !ok {
			continue
		}
		count := int64(0)
		for completedID := range completed {
			if aggregateID == 42 {
				if completedID >= 1 && completedID <= 41 {
					count++
				}
			} else if completedID >= aggregateID-5 && completedID < aggregateID {
				count++
			}
		}
		if err := apply(aggregateID, count, true); err != nil {
			return nil, nil, err
		}
		master := masters[aggregateID]
		row, err := loadProfileMissionRow(ctx, tx, accountID, master, now)
		if err != nil {
			return nil, nil, err
		}
		if row != nil && row.Status >= emStatusCleared {
			completed[aggregateID] = true
		} else {
			delete(completed, aggregateID)
		}
	}

	updates, effects, err := s.emCollectTouchedMissions(ctx, tx, accountID, touched, pendingCleared, now)
	if err != nil {
		return nil, nil, err
	}
	for i := range updates {
		updates[i].Key = 48
	}
	return updates, effects, nil
}

/////////////////// Stamp Beginner Mission Reconciliation ///////////////////

// ReconcileStampMissions reconciles beginner missions after favorite-stamp
// changes and returns committed mission updates plus newly cleared effects.
func (s *Service) ReconcileStampMissions(
	ctx context.Context,
	tx *gorm.DB,
	accountID, nowMs int64,
) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	md := s.d.MasterData.Current()
	masters := make(map[int64]bool, 42)
	now := time.UnixMilli(nowMs)
	if md != nil && md.MissionMaster != nil {
		for _, m := range md.MissionMaster.All() {
			if m.MissionCategory == protocol.MissionCategories_Beginner && m.Id >= 1 && m.Id <= 42 && emMissionIsActive(m, now) {
				masters[m.Id] = true
			}
		}
	}
	if len(masters) == 0 {
		return nil, nil, nil
	}

	var existingIDs []int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT mission_master_id FROM mission_progress
		WHERE user_id = ? AND period_key = 'permanent' AND mission_master_id >= 1 AND mission_master_id <= 42`,
		accountID).Scan(&existingIDs).Error; err != nil {
		return nil, nil, err
	}
	touched := make(map[int64]bool, len(existingIDs)+8)
	for _, id := range existingIDs {
		touched[id] = true
	}

	pendingCleared := make(map[int64]int64)
	upsertOne := func(id, value int64, setAtLeast, replaceValue bool) error {
		if !masters[id] {
			return nil
		}
		m, ok := s.findMissionMaster(id)
		if !ok {
			return nil
		}
		stages := emSortedStages(m)
		if len(stages) == 0 {
			return nil
		}
		periodKey := emMissionPeriodKey(*m, now)
		var rows []emMissionRow
		if err := tx.WithContext(ctx).Raw(
			`SELECT user_id, mission_master_id, period_key, progress, target, status,
			        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
			 FROM mission_progress WHERE user_id = ? AND mission_master_id = ? AND period_key = ? FOR UPDATE`,
			accountID, id, periodKey,
		).Scan(&rows).Error; err != nil {
			return err
		}
		wasCleared := false
		if len(rows) > 0 {
			wasCleared = rows[0].Status >= emStatusCleared || rows[0].ClaimedAt != nil
		}
		if err := s.emUpsertMissionProgress(ctx, tx, accountID, id, value, setAtLeast, replaceValue, nowMs); err != nil {
			return err
		}
		touched[id] = true
		var after []emMissionRow
		if err := tx.WithContext(ctx).Raw(
			`SELECT user_id, mission_master_id, period_key, progress, target, status,
			        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
			 FROM mission_progress WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
			accountID, id, periodKey,
		).Scan(&after).Error; err != nil {
			return err
		}
		if !wasCleared && len(after) > 0 {
			r := &after[0]
			if r.Status >= emStatusCleared || r.ClaimedAt != nil {
				pendingCleared[id] = r.CurrentStageMasterID
			}
		}
		return nil
	}

	var stampCount int64
	if err := tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM favorite_stamps WHERE user_id = ?`, accountID).Scan(&stampCount).Error; err != nil {
		return nil, nil, err
	}
	metric21 := int64(0)
	if stampCount > 0 {
		metric21 = 1
	}
	if err := upsertOne(21, metric21, true, false); err != nil {
		return nil, nil, err
	}

	type completedRow struct {
		MissionMasterID      int64  `gorm:"column:mission_master_id"`
		Progress             int64  `gorm:"column:progress"`
		Status               int32  `gorm:"column:status"`
		ClaimedAt            *int64 `gorm:"column:claimed_at"`
		CurrentStageMasterID int64  `gorm:"column:current_stage_master_id"`
	}
	var completedRows []completedRow
	if err := tx.WithContext(ctx).Raw(
		`SELECT mission_master_id, progress, status, claimed_at, current_stage_master_id FROM mission_progress
		 WHERE user_id = ? AND period_key = 'permanent' AND mission_master_id >= 1 AND mission_master_id <= 42`,
		accountID,
	).Scan(&completedRows).Error; err != nil {
		return nil, nil, err
	}
	completedSet := make(map[int64]bool)
	for _, r := range completedRows {
		done := r.ClaimedAt != nil
		if m, ok := s.findMissionMaster(r.MissionMasterID); ok {
			stages := emSortedStages(m)
			if idx := emFindStageIndex(stages, r.CurrentStageMasterID); idx >= 0 {
				done = done || (r.Status >= emStatusCleared && stages[idx].StageGoalValue > 0 && r.Progress >= stages[idx].StageGoalValue)
			}
		}
		if done {
			completedSet[r.MissionMasterID] = true
		}
	}
	for _, id := range []int64{6, 12, 18, 24, 30, 36, 42} {
		if !masters[id] {
			continue
		}
		var count int64
		for cid := range completedSet {
			if id == 42 {
				if cid <= 41 {
					count++
				}
			} else if cid >= id-5 && cid < id {
				count++
			}
		}
		if err := upsertOne(id, count, true, true); err != nil {
			return nil, nil, err
		}
		m, ok := s.findMissionMaster(id)
		if ok {
			stages := emSortedStages(m)
			if len(stages) > 0 && count < stages[0].StageGoalValue {
				delete(completedSet, id)
			} else {
				completedSet[id] = true
			}
		}
	}

	touchedIDs := make([]int64, 0, len(touched))
	for id := range touched {
		touchedIDs = append(touchedIDs, id)
	}
	sort.Slice(touchedIDs, func(i, j int) bool { return touchedIDs[i] < touchedIDs[j] })
	var finalRows []emMissionRow
	if err := tx.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
		 FROM mission_progress WHERE user_id = ? AND mission_master_id IN ?`,
		accountID, touchedIDs,
	).Scan(&finalRows).Error; err != nil {
		return nil, nil, err
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(finalRows))
	effects := make([]protocol.INotificationObjectUnion, 0)
	for i := range finalRows {
		r := &finalRows[i]
		m, ok := s.findMissionMaster(r.MissionMasterID)
		if !ok || r.PeriodKey != emMissionPeriodKey(*m, now) || r.ProtocolObjectID <= 0 {
			continue
		}
		stageIdx := -1
		for j, st := range m.Stages {
			if st != nil && st.Id == r.CurrentStageMasterID {
				stageIdx = j
				break
			}
		}
		if stageIdx < 0 {
			continue
		}
		stageGoal := m.Stages[stageIdx].StageGoalValue
		isCleared := r.ClaimedAt != nil || (stageGoal > 0 && r.Progress >= stageGoal)
		isRewardReceived := r.ClaimedAt != nil
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Mission{
			Id:                          r.ProtocolObjectID,
			IsCleared:                   isCleared,
			IsRewardReceived:            isRewardReceived,
			MissionCurrentCount:         r.Progress,
			MissionMasterId:             r.MissionMasterID,
			CurrentMissionStageMasterId: r.CurrentStageMasterID,
		}})
		if isCleared && !isRewardReceived {
			if stg, found := pendingCleared[r.MissionMasterID]; found && stg == r.CurrentStageMasterID {
				effects = append(effects, protocol.INotificationObjectUnion{Key: 0, Value: &protocol.MissionCleared{
					MissionMasterId:      r.MissionMasterID,
					MissionStageMasterId: r.CurrentStageMasterID,
				}})
			}
		}
	}
	return updates, effects, nil
}
