package circle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

const missionStatusCleared = int32(2)

// missionRow represents the mission row data structure.
type missionRow struct {
	UserID               int64  `gorm:"column:user_id"`
	MissionMasterID      int64  `gorm:"column:mission_master_id"`
	PeriodKey            string `gorm:"column:period_key"`
	Progress             int64  `gorm:"column:progress"`
	Target               int64  `gorm:"column:target"`
	Status               int32  `gorm:"column:status"`
	CompletedAt          *int64 `gorm:"column:completed_at"`
	ClaimedAt            *int64 `gorm:"column:claimed_at"`
	CurrentStageMasterID int64  `gorm:"column:current_stage_master_id"`
	ProtocolObjectID     int64  `gorm:"column:protocol_object_id"`
	UpdatedAt            int64  `gorm:"column:updated_at"`
	Revision             int64  `gorm:"column:revision"`
}

// TableName returns the database table name.
func (missionRow) TableName() string { return "mission_progress" }

/////////////////// Circle Create Mission State ///////////////////

// CreateCircleWithRequestIDAndMissionState creates a circle and returns the
// beginner mission updates/effects that C# merges through the response filter.
func (c *Service) CreateCircleWithRequestIDAndMissionState(
	ctx context.Context,
	userID int64,
	payload protocol.CirclePayload,
	requestID string,
) (
	*protocol.CreateCircleResult,
	[]protocol.IDataObjectUnion,
	[]protocol.INotificationObjectUnion,
	error,
) {
	replayed, err := c.circleCreateRequestAlreadySucceeded(ctx, userID, requestID)
	if err != nil {
		return nil, nil, nil, err
	}
	preCleared, err := c.circleBeginnerMissionClearedState(ctx, c.DB, userID)
	if err != nil {
		return nil, nil, nil, err
	}
	result, err := c.CreateCircleWithRequestID(ctx, userID, payload, requestID)
	if err != nil {
		return nil, nil, nil, err
	}
	if result == nil || result.ResultStatus != protocol.CircleResultStatus_CreateSuccess || replayed {
		return result, []protocol.IDataObjectUnion{}, []protocol.INotificationObjectUnion{}, nil
	}
	updates, effects, err := c.collectCircleCreateMissionState(
		ctx, userID, preCleared, c.Clock.NowUTC().UnixMilli(),
	)
	if err != nil {
		return nil, nil, nil, err
	}
	return result, updates, effects, nil
}

// circleCreateRequestAlreadySucceeded circleCreateRequestAlreadySucceeded implements the circle create request already succeeded helper.
func (c *Service) circleCreateRequestAlreadySucceeded(
	ctx context.Context,
	userID int64,
	requestID string,
) (bool, error) {
	trimmed := strings.TrimSpace(requestID)
	if trimmed == "" {
		return false, nil
	}
	requestDigest := sha256.Sum256([]byte(trimmed))
	requestKey := fmt.Sprintf(
		"%d:external:%s",
		userID,
		strings.ToUpper(hex.EncodeToString(requestDigest[:])),
	)
	var count int64
	err := c.DB.WithContext(ctx).Raw(`
		SELECT COUNT(*)
		FROM sys_idempotency_keys
		WHERE operation_type = 'circle.create'
		  AND request_key = ?
		  AND status = 2
	`, requestKey).Scan(&count).Error
	return count > 0, err
}

// circleBeginnerMissionClearedState circleBeginnerMissionClearedState implements the circle beginner mission cleared state helper.
func (c *Service) circleBeginnerMissionClearedState(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (map[int64]bool, error) {
	var rows []struct {
		MissionMasterID int64  `gorm:"column:mission_master_id"`
		Status          int32  `gorm:"column:status"`
		ClaimedAt       *int64 `gorm:"column:claimed_at"`
	}
	if err := db.WithContext(ctx).Raw(`
		SELECT mission_master_id, status, claimed_at
		FROM mission_progress
		WHERE user_id = ?
		  AND period_key = 'permanent'
		  AND mission_master_id BETWEEN 1 AND 42
	`, userID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	cleared := make(map[int64]bool, len(rows))
	for _, row := range rows {
		cleared[row.MissionMasterID] = row.Status >= missionStatusCleared || row.ClaimedAt != nil
	}
	return cleared, nil
}

/////////////////// Circle Beginner Mission Reconciliation ///////////////////

// reconcileCircleBeginnerMissions reconcileCircleBeginnerMissions implements the reconcile circle beginner missions helper.
func (c *Service) reconcileCircleBeginnerMissions(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	nowMs int64,
) error {
	if c.hooks.UpsertMissionProgress == nil {
		return errors.New("circle mission upsert hook is not configured")
	}
	now := time.UnixMilli(nowMs)
	activeMasters := make(map[int64]bool)
	if md := c.masterDatabase(); md != nil && md.MissionMaster != nil {
		for _, master := range md.MissionMaster.All() {
			if master.MissionCategory == protocol.MissionCategories_Beginner &&
				master.Id >= 1 && master.Id <= 42 &&
				missionIsActive(master, now) {
				activeMasters[master.Id] = true
			}
		}
	}
	if len(activeMasters) == 0 {
		return nil
	}
	if activeMasters[38] {
		if err := c.hooks.UpsertMissionProgress(
			ctx, db, userID, 38, 1, true, false, nowMs,
		); err != nil {
			return err
		}
	}

	var rows []missionRow
	if err := db.WithContext(ctx).Raw(`
		SELECT user_id, mission_master_id, period_key, progress, target, status,
		       completed_at, claimed_at, current_stage_master_id, protocol_object_id,
		       updated_at, revision
		FROM mission_progress
		WHERE user_id = ?
		  AND period_key = 'permanent'
		  AND mission_master_id BETWEEN 1 AND 42
	`, userID).Scan(&rows).Error; err != nil {
		return err
	}
	completed := make(map[int64]bool, len(rows))
	for i := range rows {
		row := &rows[i]
		if row.ClaimedAt != nil {
			completed[row.MissionMasterID] = true
			continue
		}
		if !activeMasters[row.MissionMasterID] || row.Status < missionStatusCleared {
			continue
		}
		master, ok := c.findMissionMaster(row.MissionMasterID)
		if !ok {
			continue
		}
		stages := missionSortedStages(master)
		stageIdx := missionFindStageIndex(stages, row.CurrentStageMasterID)
		if stageIdx >= 0 &&
			stages[stageIdx].StageGoalValue > 0 &&
			row.Progress >= stages[stageIdx].StageGoalValue {
			completed[row.MissionMasterID] = true
		}
	}

	for _, masterID := range []int64{6, 12, 18, 24, 30, 36, 42} {
		if !activeMasters[masterID] {
			continue
		}
		var count int64
		if masterID == 42 {
			for completedID := range completed {
				if completedID <= 41 {
					count++
				}
			}
		} else {
			for completedID := range completed {
				if completedID >= masterID-5 && completedID < masterID {
					count++
				}
			}
		}
		if err := c.hooks.UpsertMissionProgress(
			ctx, db, userID, masterID, count, true, true, nowMs,
		); err != nil {
			return err
		}
		var cleared bool
		if err := db.WithContext(ctx).Raw(`
			SELECT (claimed_at IS NOT NULL OR status >= ?)
			FROM mission_progress
			WHERE user_id = ?
			  AND mission_master_id = ?
			  AND period_key = 'permanent'
			LIMIT 1
		`, missionStatusCleared, userID, masterID).Scan(&cleared).Error; err != nil {
			return err
		}
		if cleared {
			completed[masterID] = true
		} else {
			delete(completed, masterID)
		}
	}
	return nil
}

// collectCircleCreateMissionState collectCircleCreateMissionState implements the collect circle create mission state helper.
func (c *Service) collectCircleCreateMissionState(
	ctx context.Context,
	userID int64,
	preCleared map[int64]bool,
	nowMs int64,
) (
	[]protocol.IDataObjectUnion,
	[]protocol.INotificationObjectUnion,
	error,
) {
	if c.hooks.CollectTouchedMissions == nil {
		return nil, nil, errors.New("circle mission collect hook is not configured")
	}
	var rows []missionRow
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT user_id, mission_master_id, period_key, progress, target, status,
		       completed_at, claimed_at, current_stage_master_id, protocol_object_id,
		       updated_at, revision
		FROM mission_progress
		WHERE user_id = ?
		  AND period_key = 'permanent'
		  AND mission_master_id BETWEEN 1 AND 42
	`, userID).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	touched := make(map[int64]bool, len(rows))
	pendingCleared := make(map[int64]int64)
	for i := range rows {
		row := &rows[i]
		touched[row.MissionMasterID] = true
		if row.ClaimedAt != nil || row.Status < missionStatusCleared ||
			preCleared[row.MissionMasterID] {
			continue
		}
		master, ok := c.findMissionMaster(row.MissionMasterID)
		if !ok {
			continue
		}
		stages := missionSortedStages(master)
		stageIdx := missionFindStageIndex(stages, row.CurrentStageMasterID)
		if stageIdx < 0 || stages[stageIdx].StageGoalValue <= 0 ||
			row.Progress < stages[stageIdx].StageGoalValue {
			continue
		}
		pendingCleared[row.MissionMasterID] = row.CurrentStageMasterID
	}
	return c.hooks.CollectTouchedMissions(
		ctx, c.DB, userID, touched, pendingCleared, time.UnixMilli(nowMs),
	)
}

// findMissionMaster finds mission master.
func (c *Service) findMissionMaster(id int64) (*protocol.MissionMaster, bool) {
	md := c.masterDatabase()
	if md == nil || md.MissionMaster == nil {
		return nil, false
	}
	master, ok := md.MissionMaster.Find(id)
	if !ok {
		return nil, false
	}
	return &master, true
}

// missionIsActive missionIsActive implements the mission is active helper.
func missionIsActive(master protocol.MissionMaster, now time.Time) bool {
	if !master.StartDate.IsZero() && now.Before(master.StartDate) {
		return false
	}
	if !master.EndDate.IsZero() && !now.Before(master.EndDate) {
		return false
	}
	return true
}

// missionSortedStages missionSortedStages implements the mission sorted stages helper.
func missionSortedStages(master *protocol.MissionMaster) []*protocol.MissionStageMaster {
	stages := make([]*protocol.MissionStageMaster, 0, len(master.Stages))
	for _, stage := range master.Stages {
		if stage != nil && stage.Id > 0 && stage.StageGoalValue > 0 {
			stages = append(stages, stage)
		}
	}
	sort.SliceStable(stages, func(i, j int) bool {
		if stages[i].MissionStageOrder != stages[j].MissionStageOrder {
			return stages[i].MissionStageOrder < stages[j].MissionStageOrder
		}
		return stages[i].Id < stages[j].Id
	})
	return stages
}

// missionFindStageIndex missionFindStageIndex implements the mission find stage index helper.
func missionFindStageIndex(stages []*protocol.MissionStageMaster, stageID int64) int {
	for index, stage := range stages {
		if stage.Id == stageID {
			return index
		}
	}
	return -1
}
