package character

import (
	"context"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Mission Master and Progress Evaluation Helpers ///////////////////

func missionCategoryMasters(md *protocol.MasterDatabase) missionCategoryMap {
	out := missionCategoryMap{}
	if md == nil || md.CharacterMissionCategoryLevelMaster == nil {
		return out
	}
	for _, row := range md.CharacterMissionCategoryLevelMaster.All() {
		if row.Id <= 0 {
			continue
		}
		rowCopy := row
		out[row.Id] = &rowCopy
	}
	return out
}

func isCollaborationBase(md *protocol.MasterDatabase, baseID int64) bool {
	if md == nil || md.CharacterBaseMaster == nil {
		return false
	}
	base, ok := md.CharacterBaseMaster.Find(baseID)
	return ok && base.CharacterBaseType == protocol.CharacterBaseTypes_Collaboration
}

func supportsCharacterSense(baseID int64) bool {
	return baseID != 401
}

func missionMasterWindowActive(start, end time.Time, now time.Time) bool {
	return (start.IsZero() || !now.Before(start)) && (end.IsZero() || now.Before(end))
}

func missionStages(
	md *protocol.MasterDatabase,
	categories missionCategoryMap,
	supportsSense bool,
	now time.Time,
) []*protocol.CharacterMissionStageMaster {
	out := make([]*protocol.CharacterMissionStageMaster, 0)
	if md == nil || md.CharacterMissionMaster == nil {
		return out
	}
	for _, mission := range md.CharacterMissionMaster.All() {
		for _, stage := range mission.Stages {
			if stage == nil || stage.Id <= 0 || stage.CharacterMissionMasterId <= 0 ||
				stage.StageOrder <= 0 || stage.GoalCount <= 0 ||
				(!supportsSense && stage.ExclusionNoSenseCharacter) {
				continue
			}
			category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
			if !ok || category.Level <= 0 || category.GiveStarPoint < 0 ||
				!missionMasterWindowActive(category.StartDate, category.EndDate, now) {
				continue
			}
			out = append(out, stage)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StageOrder != out[j].StageOrder {
			return out[i].StageOrder < out[j].StageOrder
		}
		return out[i].Id < out[j].Id
	})
	return out
}

func missionCurrentLevels(
	stages []*protocol.CharacterMissionStageMaster,
	categories missionCategoryMap,
	keyMissionLevel int32,
	count func(int64) int64,
	received func(int64) int32,
) map[protocol.CharacterMissionCategoryTypes]int32 {
	type levelGroup struct {
		level  int32
		stages []*protocol.CharacterMissionStageMaster
	}
	byType := map[protocol.CharacterMissionCategoryTypes]map[int32][]*protocol.CharacterMissionStageMaster{}
	for _, stage := range stages {
		category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
		if !ok {
			continue
		}
		if byType[category.CategoryType] == nil {
			byType[category.CategoryType] = map[int32][]*protocol.CharacterMissionStageMaster{}
		}
		byType[category.CategoryType][category.Level] = append(
			byType[category.CategoryType][category.Level], stage,
		)
	}
	out := make(map[protocol.CharacterMissionCategoryTypes]int32, len(byType))
	for categoryType, levelsMap := range byType {
		levels := make([]levelGroup, 0, len(levelsMap))
		for level, grouped := range levelsMap {
			if int64(level) <= int64(keyMissionLevel)+1 {
				levels = append(levels, levelGroup{level: level, stages: grouped})
			}
		}
		sort.Slice(levels, func(i, j int) bool { return levels[i].level < levels[j].level })
		selected := int32(0)
		for _, level := range levels {
			unfinished := false
			for _, stage := range level.stages {
				if count(stage.CharacterMissionMasterId) < stage.GoalCount ||
					received(stage.CharacterMissionMasterId) < stage.StageOrder {
					unfinished = true
					break
				}
			}
			if unfinished {
				selected = level.level
				break
			}
			selected = level.level
		}
		out[categoryType] = selected
	}
	return out
}

func resolveMissionState(
	stages []*protocol.CharacterMissionStageMaster,
	categories missionCategoryMap,
	progress int64,
	existingReward int32,
) missionState {
	ordered := append([]*protocol.CharacterMissionStageMaster{}, stages...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].StageOrder < ordered[j].StageOrder })
	cleared := int32(0)
	for _, stage := range ordered {
		if stage.GoalCount <= progress && stage.StageOrder > cleared {
			cleared = stage.StageOrder
		}
	}
	reward := existingReward
	if reward < 0 {
		reward = 0
	}
	if reward > cleared {
		reward = cleared
	}
	currentStageID := int64(0)
	for _, stage := range ordered {
		if stage.StageOrder > reward {
			currentStageID = stage.Id
			break
		}
	}
	if currentStageID == 0 && len(ordered) > 0 {
		currentStageID = ordered[len(ordered)-1].Id
	}
	completedLevel := int32(0)
	byCategory := map[int64][]*protocol.CharacterMissionStageMaster{}
	for _, stage := range ordered {
		byCategory[stage.CharacterMissionCategoryLevelMasterId] = append(
			byCategory[stage.CharacterMissionCategoryLevelMasterId], stage,
		)
	}
	for categoryID, grouped := range byCategory {
		category, ok := categories[categoryID]
		if !ok || category.Level <= 0 {
			continue
		}
		allReceived := true
		for _, stage := range grouped {
			if reward < stage.StageOrder {
				allReceived = false
				break
			}
		}
		if allReceived && category.Level > completedLevel {
			completedLevel = category.Level
		}
	}
	return missionState{
		CurrentStageMasterID:     currentStageID,
		ClearedStageOrder:        cleared,
		RewardReceivedStageOrder: reward,
		CompletedLevel:           completedLevel,
	}
}

func missionProtocolUpdate(row *missionRow) protocol.IDataObjectUnion {
	return protocol.IDataObjectUnion{Value: &protocol.CharacterMission{
		Id:                       row.ProtocolObjectID,
		CharacterBaseMasterId:    row.CharacterBaseMasterID,
		CharacterMissionMasterId: row.MissionMasterID,
		CurrentStageMasterId:     row.CurrentStageMasterID,
		CurrentCount:             row.Progress,
		ClearedStageOrder:        row.ClearedStageOrder,
		RewardReceivedStageOrder: row.RewardReceivedStageOrder,
		CompletedLevel:           row.CompletedLevel,
	}}
}

/////////////////// Single and Bulk Mission Reward Receipt ///////////////////

// ReceiveCharacterMission executes the ReceiveCharacterMission flow.
func (s *Service) ReceiveCharacterMission(
	ctx context.Context,
	accountID, baseMasterID int64,
	keyMission bool,
) (*Result[*protocol.StarPointResult], error) {
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	if keyMission {
		return s.receiveKeyCharacterMission(ctx, accountID, baseMasterID)
	}
	var out Result[*protocol.StarPointResult]
	nowMs := s.nowMs()
	err := s.d.WithTx(ctx, func(tx *gorm.DB) error {
		result, updates, err := s.receiveAllCharacterMissionsInTx(
			ctx, tx, accountID, baseMasterID, nowMs,
		)
		if err != nil {
			return err
		}
		out = Result[*protocol.StarPointResult]{
			Payload: result,
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func missionCategoryLevels(
	md *protocol.MasterDatabase,
	categories missionCategoryMap,
	rows []missionRow,
	supportsSense bool,
	now time.Time,
) map[protocol.CharacterMissionCategoryTypes]int32 {
	receivedOrderByMission := map[int64]int32{}
	for _, row := range rows {
		order := row.ClearedStageOrder
		if row.RewardReceivedStageOrder < order {
			order = row.RewardReceivedStageOrder
		}
		if order > receivedOrderByMission[row.MissionMasterID] {
			receivedOrderByMission[row.MissionMasterID] = order
		}
	}
	stagesByCategoryLevel := map[int64][]*protocol.CharacterMissionStageMaster{}
	if md.CharacterMissionMaster != nil {
		for _, mission := range md.CharacterMissionMaster.All() {
			for _, stage := range mission.Stages {
				if stage == nil || stage.CharacterMissionMasterId <= 0 ||
					stage.StageOrder <= 0 || stage.CharacterMissionCategoryLevelMasterId <= 0 ||
					(!supportsSense && stage.ExclusionNoSenseCharacter) {
					continue
				}
				if _, ok := categories[stage.CharacterMissionCategoryLevelMasterId]; !ok {
					continue
				}
				stagesByCategoryLevel[stage.CharacterMissionCategoryLevelMasterId] = append(
					stagesByCategoryLevel[stage.CharacterMissionCategoryLevelMasterId], stage,
				)
			}
		}
	}
	byType := map[protocol.CharacterMissionCategoryTypes][]*protocol.CharacterMissionCategoryLevelMaster{}
	for _, category := range categories {
		if category.Level > 0 && category.CategoryType != 0 &&
			missionMasterWindowActive(category.StartDate, category.EndDate, now) {
			byType[category.CategoryType] = append(byType[category.CategoryType], category)
		}
	}
	out := map[protocol.CharacterMissionCategoryTypes]int32{}
	for categoryType, grouped := range byType {
		sort.Slice(grouped, func(i, j int) bool { return grouped[i].Level < grouped[j].Level })
		reached := int32(0)
		for _, category := range grouped {
			if category.Level != reached+1 {
				break
			}
			requiredStages, ok := stagesByCategoryLevel[category.Id]
			if !ok {
				break
			}
			complete := true
			for _, stage := range requiredStages {
				if receivedOrderByMission[stage.CharacterMissionMasterId] < stage.StageOrder {
					complete = false
					break
				}
			}
			if !complete {
				break
			}
			reached = category.Level
		}
		out[categoryType] = reached
	}
	return out
}

func (s *Service) receiveKeyCharacterMission(
	ctx context.Context,
	accountID, baseMasterID int64,
) (*Result[*protocol.StarPointResult], error) {
	var out Result[*protocol.StarPointResult]
	nowMs := s.nowMs()
	err := s.d.WithTx(ctx, func(tx *gorm.DB) error {
		md, err := s.masterData()
		if err != nil {
			return err
		}
		progress, err := s.ReconcileMissions(
			ctx, tx, accountID, []int64{baseMasterID}, nowMs,
		)
		if err != nil {
			return err
		}
		characters, err := s.charactersForBase(ctx, tx, accountID, baseMasterID, true)
		if err != nil {
			return err
		}
		if len(characters) == 0 {
			return reject(409, "character_base_not_owned")
		}
		beforeRank := int32(0)
		beforePoints := int32(0)
		beforeKeyLevel := int32(0)
		instanceIDs := make([]int64, 0, len(characters))
		for _, row := range characters {
			instanceIDs = append(instanceIDs, row.ID)
			if row.StarRank > beforeRank {
				beforeRank = row.StarRank
			}
			if row.TotalStarPoint > int64(beforePoints) {
				beforePoints = int32(row.TotalStarPoint)
			}
			if row.KeyMissionLevel > beforeKeyLevel {
				beforeKeyLevel = row.KeyMissionLevel
			}
		}
		if isCollaborationBase(md, baseMasterID) {
			out = Result[*protocol.StarPointResult]{
				Payload: emptyStarPointResult(beforeRank, beforePoints),
				Updates: progress,
			}
			return nil
		}
		if md.CharacterBaseMaster == nil {
			return reject(500, "character_base_master_not_found")
		}
		if _, ok := md.CharacterBaseMaster.Find(baseMasterID); !ok {
			return reject(500, "character_base_master_not_found")
		}
		rows, err := s.loadMissionsForInstances(ctx, tx, accountID, instanceIDs, true)
		if err != nil {
			return err
		}
		categories := missionCategoryMasters(md)
		categoryLevels := missionCategoryLevels(
			md, categories, rows, supportsCharacterSense(baseMasterID),
			time.UnixMilli(nowMs).UTC(),
		)
		requiredByLevel := map[int32]int32{}
		if md.CharacterKeyMissionMaster != nil {
			for _, row := range md.CharacterKeyMissionMaster.All() {
				if row.Level > 0 && row.RequiredCategoryCount > 0 &&
					missionMasterWindowActive(
						row.StartDate, row.EndDate, time.UnixMilli(nowMs).UTC(),
					) {
					requiredByLevel[row.Level] = row.RequiredCategoryCount
				}
			}
		}
		achievableLimit := int32(0)
		for level := int32(1); ; level++ {
			required, ok := requiredByLevel[level]
			if !ok {
				break
			}
			count := int32(0)
			for _, reached := range categoryLevels {
				if reached >= level {
					count++
				}
			}
			if count < required {
				break
			}
			achievableLimit = level
		}
		achievable := beforeKeyLevel + 1
		if achievable > achievableLimit {
			achievable = achievableLimit
		}
		acquired := int64(0)
		if md.CharacterKeyMissionMaster != nil {
			for _, row := range md.CharacterKeyMissionMaster.All() {
				if row.Level > beforeKeyLevel && row.Level <= achievable &&
					row.GiveStarPoint > 0 &&
					missionMasterWindowActive(
						row.StartDate, row.EndDate, time.UnixMilli(nowMs).UTC(),
					) {
					acquired += int64(row.GiveStarPoint)
				}
			}
		}
		if achievable <= beforeKeyLevel {
			out = Result[*protocol.StarPointResult]{
				Payload: emptyStarPointResult(beforeRank, beforePoints),
				Updates: progress,
			}
			return nil
		}
		for i := range characters {
			if err := s.updateCharacterFields(ctx, tx, &characters[i], map[string]any{
				"key_mission_level": achievable,
			}, nowMs); err != nil {
				return err
			}
		}
		settlement, settlementUpdates, err := s.applyCharacterStarRank(
			ctx, tx, accountID, baseMasterID, acquired, nowMs,
		)
		if err != nil {
			return err
		}
		unlocked, err := s.ReconcileMissions(
			ctx, tx, accountID, []int64{baseMasterID}, nowMs,
		)
		if err != nil {
			return err
		}
		out = Result[*protocol.StarPointResult]{
			Payload: settlement,
			Updates: dedupeMissionUpdates(
				mergeUpdates(settlementUpdates, unlocked),
			),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// BulkReceiveCharacterMissions executes the BulkReceiveCharacterMissions flow.
func (s *Service) BulkReceiveCharacterMissions(
	ctx context.Context,
	accountID int64,
) (*Result[[]*protocol.CharacterBaseStarPointResult], error) {
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	var out Result[[]*protocol.CharacterBaseStarPointResult]
	var baseIDs []int64
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT DISTINCT character_base_master_id
		FROM character_instances
		WHERE user_id = ? AND character_base_master_id > 0
		ORDER BY character_base_master_id
	`, accountID).Scan(&baseIDs).Error; err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	updates := []protocol.IDataObjectUnion{}
	if len(baseIDs) > 0 {
		err := s.d.WithTx(ctx, func(tx *gorm.DB) error {
			reconciled, err := s.ReconcileMissions(
				ctx, tx, accountID, nil, nowMs,
			)
			if err != nil {
				return err
			}
			updates = append(updates, reconciled...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	results := make([]*protocol.CharacterBaseStarPointResult, 0)
	for _, baseID := range baseIDs {
		if isCollaborationBase(md, baseID) {
			linked, err := s.linkCharacter(ctx, accountID, baseID, 0, true)
			if err != nil {
				return nil, err
			}
			updates = append(updates, linked.Updates...)
			if len(linked.Payload) > 0 {
				results = append(results, &protocol.CharacterBaseStarPointResult{
					CharacterBaseMasterId:       baseID,
					StarPointResult:             emptyStarPointResult(0, 0),
					LinkCharacterReceivedReward: linked.Payload,
				})
			}
			continue
		}
		receipt, err := s.ReceiveCharacterMission(ctx, accountID, baseID, false)
		if err != nil {
			return nil, err
		}
		updates = append(updates, receipt.Updates...)
		if receipt.Payload.StarPointAcquired > 0 || len(receipt.Payload.ReceivedReward) > 0 {
			results = append(results, &protocol.CharacterBaseStarPointResult{
				CharacterBaseMasterId:       baseID,
				StarPointResult:             receipt.Payload,
				LinkCharacterReceivedReward: []*protocol.ReceivedThing{},
			})
		}
	}
	out = Result[[]*protocol.CharacterBaseStarPointResult]{
		Payload: results,
		Updates: dedupeMissionUpdates(updates),
	}
	return &out, nil
}

// CheckInitializeMissions executes the CheckInitializeMissions flow.
func (s *Service) CheckInitializeMissions(
	ctx context.Context,
	accountID int64,
) (*Result[*protocol.BooleanResult], error) {
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	var out Result[*protocol.BooleanResult]
	nowMs := s.nowMs()
	err := s.d.WithTx(ctx, func(tx *gorm.DB) error {
		updates, err := s.ReconcileMissions(ctx, tx, accountID, nil, nowMs)
		if err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
