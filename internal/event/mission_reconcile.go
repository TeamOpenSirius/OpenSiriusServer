package event

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Mission Row Normalization ///////////////////

func (s *Service) normalizeMissionRow(row *emMissionRow, m *protocol.MissionMaster, nowMs int64) {
	stages := emSortedStages(m)
	if len(stages) == 0 {
		if row.Target <= 0 {
			row.Target = 1
		}
		if row.Progress >= row.Target && row.Status < emStatusCleared {
			row.Status = emStatusCleared
			if row.CompletedAt == nil {
				v := nowMs
				row.CompletedAt = &v
			}
		}
		return
	}
	idx := emFindStageIndex(stages, row.CurrentStageMasterID)
	if idx < 0 {
		idx = 0
		row.CurrentStageMasterID = stages[0].Id
	}
	st := stages[idx]
	row.Target = st.StageGoalValue
	if row.ClaimedAt == nil && row.Progress >= st.StageGoalValue {
		if row.Status < emStatusCleared {
			row.Status = emStatusCleared
			v := nowMs
			row.CompletedAt = &v
		}
	} else if row.ClaimedAt == nil {
		row.Status = 0
		row.CompletedAt = nil
	}
}

func emToProtocolMission(row *emMissionRow) *protocol.Mission {
	protoID := row.ProtocolObjectID
	if protoID <= 0 {
		protoID = row.MissionMasterID
	}
	isCleared := row.Status >= emStatusCleared || row.ClaimedAt != nil
	isRewardReceived := row.ClaimedAt != nil
	return &protocol.Mission{
		Id:                          protoID,
		IsCleared:                   isCleared,
		IsRewardReceived:            isRewardReceived,
		MissionCurrentCount:         row.Progress,
		MissionMasterId:             row.MissionMasterID,
		CurrentMissionStageMasterId: row.CurrentStageMasterID,
	}
}

func (s *Service) findMissionMaster(id int64) (*protocol.MissionMaster, bool) {
	if s.d == nil || s.d.MasterData == nil || s.d.MasterData.Current() == nil ||
		s.d.MasterData.Current().MissionMaster == nil {
		return nil, false
	}
	m, ok := s.d.MasterData.Current().MissionMaster.Find(id)
	return &m, ok
}

// FindMissionMaster returns the mission master for id when it is available.
func (s *Service) FindMissionMaster(id int64) (*protocol.MissionMaster, bool) {
	return s.findMissionMaster(id)
}

/////////////////// Mission Listing and Persistence ///////////////////

// ListMissions returns active mission progress rows for the user from mission_progress.
func (s *Service) ListMissions(ctx context.Context, userID int64, category *protocol.MissionCategories) ([]*protocol.Mission, error) {
	rows, err := s.loadMissionRows(ctx, s.d.DB, userID, false)
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	out := make([]*protocol.Mission, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		m, ok := s.findMissionMaster(r.MissionMasterID)
		if !ok || !emMissionIsActive(*m, now) {
			continue
		}
		if r.PeriodKey != emMissionPeriodKey(*m, now) {
			continue
		}
		if category != nil && m.MissionCategory != *category {
			continue
		}
		out = append(out, emToProtocolMission(r))
	}
	return out, nil
}

func (s *Service) loadMissionRows(ctx context.Context, db *gorm.DB, userID int64, forUpdate bool) ([]emMissionRow, error) {
	var rows []emMissionRow
	q := `SELECT user_id, mission_master_id, period_key, progress, target, status,
	             completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
	      FROM mission_progress WHERE user_id = ? ORDER BY mission_master_id, period_key`
	if forUpdate {
		q += " FOR UPDATE"
	}
	err := db.WithContext(ctx).Raw(q, userID).Scan(&rows).Error
	return rows, err
}

// LoadMissionRows returns persisted mission rows in the engine's canonical order.
func (s *Service) LoadMissionRows(ctx context.Context, db *gorm.DB, userID int64, forUpdate bool) ([]MissionRow, error) {
	return s.loadMissionRows(ctx, db, userID, forUpdate)
}

/////////////////// Canonical Mission Reconciliation ///////////////////

// ReconcileMissionProgress upserts absolute progress values for active missions,
// emitting MissionCleared effects for newly cleared stages.
func (s *Service) ReconcileMissionProgress(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	progressMap map[int64]int64,
	nowMs int64,
) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	updates := make([]protocol.IDataObjectUnion, 0)
	effects := make([]protocol.INotificationObjectUnion, 0)
	ids := make([]int64, 0, len(progressMap))
	for id := range progressMap {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	existing, err := s.loadMissionRows(ctx, db, userID, true)
	if err != nil {
		return nil, nil, err
	}
	byKey := make(map[string]int, len(existing))
	for i := range existing {
		byKey[fmt.Sprintf("%d:%s", existing[i].MissionMasterID, existing[i].PeriodKey)] = i
	}
	now := s.nowTime()
	_ = nowMs

	for _, mid := range ids {
		m, ok := s.findMissionMaster(mid)
		if !ok || !emMissionIsActive(*m, now) {
			continue
		}
		stages := emSortedStages(m)
		if len(stages) == 0 {
			continue
		}
		periodKey := emMissionPeriodKey(*m, now)
		key := fmt.Sprintf("%d:%s", mid, periodKey)
		idx, exists := byKey[key]
		newlyCleared := false
		if !exists {
			protoID, err := s.nextProtocolObjectID(ctx, db)
			if err != nil {
				return nil, nil, err
			}
			row := emMissionRow{
				UserID:               userID,
				MissionMasterID:      mid,
				PeriodKey:            periodKey,
				Progress:             progressMap[mid],
				Target:               stages[0].StageGoalValue,
				CurrentStageMasterID: stages[0].Id,
				ProtocolObjectID:     protoID,
				UpdatedAt:            nowMs,
				Revision:             1,
			}
			s.normalizeMissionRow(&row, m, nowMs)
			newlyCleared = row.Status >= emStatusCleared
			if err := db.WithContext(ctx).Exec(
				`INSERT INTO mission_progress
				 (user_id, mission_master_id, period_key, progress, target, status, completed_at, claimed_at,
				  current_stage_master_id, protocol_object_id, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
				userID, mid, periodKey, row.Progress, row.Target, row.Status,
				row.CompletedAt, row.ClaimedAt, row.CurrentStageMasterID, row.ProtocolObjectID, nowMs,
			).Error; err != nil {
				return nil, nil, err
			}
			existing = append(existing, row)
			byKey[key] = len(existing) - 1
		} else {
			row := &existing[idx]
			if progressMap[mid] > row.Progress {
				row.Progress = progressMap[mid]
				prevStatus := row.Status
				s.normalizeMissionRow(row, m, nowMs)
				if row.Status >= emStatusCleared && prevStatus < emStatusCleared {
					newlyCleared = true
				}
				row.UpdatedAt = nowMs
				row.Revision++
				if err := s.updateMissionRow(ctx, db, row, prevStatusRevision(row.Revision)); err != nil {
					return nil, nil, err
				}
			}
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: emToProtocolMission(&existing[byKey[key]])})
		if newlyCleared {
			r := existing[byKey[key]]
			effects = append(effects, protocol.INotificationObjectUnion{Key: 0, Value: &protocol.MissionCleared{
				MissionMasterId:      r.MissionMasterID,
				MissionStageMasterId: r.CurrentStageMasterID,
			}})
		}
	}
	return updates, effects, nil
}

func prevStatusRevision(rev int64) int64 {
	if rev <= 1 {
		return 1
	}
	return rev - 1
}

func (s *Service) updateMissionRow(ctx context.Context, db *gorm.DB, row *emMissionRow, expectRevision int64) error {
	res := db.WithContext(ctx).Exec(
		`UPDATE mission_progress
		 SET progress = ?, target = ?, status = ?, completed_at = ?, claimed_at = ?,
		     current_stage_master_id = ?, updated_at = ?, revision = ?
		 WHERE user_id = ? AND mission_master_id = ? AND period_key = ? AND revision = ?`,
		row.Progress, row.Target, row.Status, row.CompletedAt, row.ClaimedAt,
		row.CurrentStageMasterID, row.UpdatedAt, row.Revision, row.UserID, row.MissionMasterID, row.PeriodKey, expectRevision,
	)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return emError(409, "concurrent_mission_claim", ErrEventMissionConflict)
	}
	return nil
}

/////////////////// Mission Progress Persistence Helpers ///////////////////

func (s *Service) emActiveComebackCampaignID(ctx context.Context, db *gorm.DB, userID int64) (*int64, error) {
	var ids []int64
	err := db.WithContext(ctx).Raw(`SELECT COALESCE(comeback_campaign_id, 0) FROM user_login_states WHERE user_id = ?`, userID).Scan(&ids).Error
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	if ids[0] <= 0 {
		return nil, nil
	}
	v := ids[0]
	return &v, nil
}

func (s *Service) emDailyFreePackPurchased(ctx context.Context, db *gorm.DB, userID int64, periodKey string) (bool, error) {
	var count int64
	err := db.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM user_jewel_shop_states
		 WHERE user_id = ? AND jewel_shop_item_master_id = 4101 AND current_period_key = ? AND purchase_count > 0`,
		userID, periodKey,
	).Scan(&count).Error
	return count > 0, err
}

// DailyFreePackPurchased reports whether the daily free pack was purchased in periodKey.
func (s *Service) DailyFreePackPurchased(ctx context.Context, db *gorm.DB, userID int64, periodKey string) (bool, error) {
	return s.emDailyFreePackPurchased(ctx, db, userID, periodKey)
}

func (s *Service) emActiveDailyCompletedCount(ctx context.Context, db *gorm.DB, userID int64, md *protocol.MasterDatabase, periodKey string, now time.Time) (int64, error) {
	activeIDs := make([]int64, 0)
	if md != nil && md.MissionMaster != nil {
		for _, m := range md.MissionMaster.All() {
			if m.Id > 0 && m.Id != 100300 && m.MissionCategory == protocol.MissionCategories_Daily && emMissionIsActive(m, now) {
				activeIDs = append(activeIDs, m.Id)
			}
		}
	}
	if len(activeIDs) == 0 {
		return 0, nil
	}
	var count int64
	err := db.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM mission_progress
		 WHERE user_id = ? AND mission_master_id IN ? AND period_key = ? AND status >= 2`,
		userID, activeIDs, periodKey,
	).Scan(&count).Error
	return count, err
}

// ActiveDailyCompletedCount counts cleared active daily missions for periodKey.
func (s *Service) ActiveDailyCompletedCount(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	periodKey string,
	now time.Time,
) (int64, error) {
	return s.emActiveDailyCompletedCount(ctx, db, userID, md, periodKey, now)
}

// emUpsertMissionProgress mirrors C# MissionProgressTriggerService.UpdateAsync and records
// the touched mission ID for the response merge pass.
func (s *Service) emUpsertMissionProgress(ctx context.Context, db *gorm.DB, userID, masterID, value int64, setAtLeast, replaceValue bool, nowMs int64) error {
	m, ok := s.findMissionMaster(masterID)
	if !ok {
		return emError(500, "mission master not found", ErrEventMissionNotFound)
	}
	stages := emSortedStages(m)
	if len(stages) == 0 {
		return nil
	}
	first := stages[0]
	periodKey := emMissionPeriodKey(*m, s.nowTime())

	var rows []emMissionRow
	if err := db.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
		 FROM mission_progress WHERE user_id = ? AND mission_master_id = ? ORDER BY period_key FOR UPDATE`,
		userID, masterID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	var current *emMissionRow
	for i := range rows {
		if rows[i].PeriodKey == periodKey {
			current = &rows[i]
			break
		}
	}
	if periodKey != "permanent" {
		var permanent *emMissionRow
		for i := range rows {
			if rows[i].PeriodKey == "permanent" {
				permanent = &rows[i]
				break
			}
		}
		if err := db.WithContext(ctx).Exec(
			`DELETE FROM mission_progress WHERE user_id = ? AND mission_master_id = ? AND period_key <> ?`,
			userID, masterID, periodKey,
		).Error; err != nil {
			return err
		}
		if current == nil && permanent != nil {
			protoID := permanent.ProtocolObjectID
			if protoID <= 0 {
				var err error
				protoID, err = s.nextProtocolObjectID(ctx, db)
				if err != nil {
					return err
				}
			}
			copied := *permanent
			copied.PeriodKey = periodKey
			copied.ProtocolObjectID = protoID
			copied.UpdatedAt = nowMs
			copied.Revision = permanent.Revision + 1
			current = &copied
			if err := db.WithContext(ctx).Exec(
				`INSERT INTO mission_progress
				 (user_id, mission_master_id, period_key, progress, target, status, completed_at, claimed_at,
				  current_stage_master_id, protocol_object_id, unlocked_at, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				current.UserID, current.MissionMasterID, current.PeriodKey, current.Progress, current.Target,
				current.Status, current.CompletedAt, current.ClaimedAt, current.CurrentStageMasterID,
				current.ProtocolObjectID, nowMs, nowMs, current.Revision,
			).Error; err != nil {
				return err
			}
		}
	}

	if current == nil {
		protoID, err := s.nextProtocolObjectID(ctx, db)
		if err != nil {
			return err
		}
		status := int32(0)
		var completedAt *int64
		if value >= first.StageGoalValue {
			status = emStatusCleared
			v := nowMs
			completedAt = &v
		}
		return db.WithContext(ctx).Exec(
			`INSERT INTO mission_progress
			 (user_id, mission_master_id, period_key, progress, target, status, completed_at,
			  current_stage_master_id, protocol_object_id, unlocked_at, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
			userID, masterID, periodKey, value, first.StageGoalValue, status, completedAt,
			first.Id, protoID, nowMs, nowMs,
		).Error
	}

	stageIdx := emFindStageIndex(stages, current.CurrentStageMasterID)
	if stageIdx < 0 {
		stageIdx = 0
	}
	stage := stages[stageIdx]
	progress := value
	if current.ClaimedAt != nil || !replaceValue {
		if setAtLeast && current.Progress > progress {
			progress = current.Progress
		}
	}
	target := stage.StageGoalValue
	status := int32(0)
	var completedAt *int64
	if current.ClaimedAt != nil || progress >= target {
		status = current.Status
		if status < emStatusCleared {
			status = emStatusCleared
		}
		completedAt = current.CompletedAt
		if completedAt == nil {
			v := nowMs
			completedAt = &v
		}
	}
	protoID := current.ProtocolObjectID
	if protoID <= 0 {
		var err error
		protoID, err = s.nextProtocolObjectID(ctx, db)
		if err != nil {
			return err
		}
	}
	return db.WithContext(ctx).Exec(
		`UPDATE mission_progress
		 SET progress = ?, target = ?, status = ?, completed_at = ?,
		     current_stage_master_id = ?, protocol_object_id = ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
		progress, target, status, completedAt, stage.Id, protoID, nowMs,
		userID, masterID, periodKey,
	).Error
}

func (s *Service) emAdvanceClaimedMission(ctx context.Context, db *gorm.DB, r *emMissionRow, next *protocol.MissionStageMaster, nowMs int64) error {
	if next == nil {
		v := nowMs
		r.ClaimedAt = &v
	} else {
		r.Target = next.StageGoalValue
		r.CurrentStageMasterID = next.Id
		r.ClaimedAt = nil
		if r.Progress >= r.Target {
			r.Status = emStatusCleared
			v := nowMs
			r.CompletedAt = &v
		} else {
			r.Status = 0
			r.CompletedAt = nil
		}
	}
	r.UpdatedAt = nowMs
	return db.WithContext(ctx).Exec(
		`UPDATE mission_progress
		 SET target = ?, status = ?, completed_at = ?, claimed_at = ?,
		     current_stage_master_id = ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
		r.Target, r.Status, r.CompletedAt, r.ClaimedAt, r.CurrentStageMasterID, r.UpdatedAt,
		r.UserID, r.MissionMasterID, r.PeriodKey,
	).Error
}

/////////////////// Mission Callback Helpers ///////////////////

// UpsertMissionProgress mirrors MissionProgressTriggerService.UpdateAsync for
// vertical packages that reconcile a single mission inside an existing transaction.
func (s *Service) UpsertMissionProgress(
	ctx context.Context,
	db *gorm.DB,
	userID, masterID, value int64,
	setAtLeast, replaceValue bool,
	nowMs int64,
) error {
	return s.emUpsertMissionProgress(ctx, db, userID, masterID, value, setAtLeast, replaceValue, nowMs)
}
