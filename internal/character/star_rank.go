package character

import (
	"context"
	"math"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Star Rank Evaluation and Application ///////////////////

func (s *Service) loadMissionsForInstances(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	instanceIDs []int64,
	lock bool,
) ([]missionRow, error) {
	if len(instanceIDs) == 0 {
		return []missionRow{}, nil
	}
	sql := `SELECT user_id, character_instance_id, mission_master_id, progress, status,
	               completed_at, current_stage_master_id, protocol_object_id,
	               cleared_stage_order, reward_received_stage_order, completed_level,
	               updated_at, revision
	        FROM character_missions
	        WHERE user_id = ? AND character_instance_id IN ?
	        ORDER BY character_instance_id, mission_master_id`
	if lock {
		sql += ` FOR UPDATE`
	}
	rows := make([]missionRow, 0)
	if err := tx.WithContext(ctx).Raw(sql, accountID, instanceIDs).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func bestMissionByMaster(rows []missionRow) map[int64]*missionRow {
	out := map[int64]*missionRow{}
	for i := range rows {
		row := &rows[i]
		current := out[row.MissionMasterID]
		if current == nil ||
			row.Progress > current.Progress ||
			(row.Progress == current.Progress &&
				row.RewardReceivedStageOrder > current.RewardReceivedStageOrder) ||
			(row.Progress == current.Progress &&
				row.RewardReceivedStageOrder == current.RewardReceivedStageOrder &&
				row.CharacterInstanceID < current.CharacterInstanceID) {
			out[row.MissionMasterID] = row
		}
	}
	return out
}

func emptyStarPointResult(rank, points int32) *protocol.StarPointResult {
	return &protocol.StarPointResult{
		RankBefore:        rank,
		RankAfter:         rank,
		StarPointBefore:   points,
		StarPointAfter:    points,
		StarPointAcquired: 0,
		ReceivedReward:    []*protocol.ReceivedThing{},
	}
}

func (s *Service) calculateStarRank(
	md *protocol.MasterDatabase,
	currentRank, currentStarPoint int32,
	acquiredStarPoint int64,
) (int32, int32, error) {
	if currentStarPoint < 0 || acquiredStarPoint < 0 {
		return 0, 0, reject(400, "invalid_star_point")
	}
	if md == nil || md.CharacterStarRankMaster == nil {
		return 0, 0, reject(500, "star_rank_master_missing")
	}
	validRanks := map[int32]struct{}{}
	requirements := map[int32]int64{}
	for _, master := range md.CharacterStarRankMaster.All() {
		if master.Rank < 0 {
			continue
		}
		validRanks[master.Rank] = struct{}{}
		if master.NextRankPoint > 0 {
			requirements[master.Rank] = master.NextRankPoint
		}
	}
	rank := currentRank
	if rank < 0 {
		rank = 0
	}
	if _, ok := validRanks[rank]; !ok {
		return 0, 0, reject(500, "star_rank_master_missing")
	}
	points := int64(currentStarPoint) + acquiredStarPoint
	for {
		required, ok := requirements[rank]
		if !ok || points < required {
			break
		}
		if _, nextOK := validRanks[rank+1]; !nextOK {
			break
		}
		points -= required
		rank++
	}
	if points > math.MaxInt32 {
		return 0, 0, reject(500, "star_point_overflow")
	}
	return rank, int32(points), nil
}

func (s *Service) projectCharacterLesson(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID, defaultCharacterID int64,
) (*protocol.CharacterLesson, error) {
	var lesson struct {
		BestScore               int64 `gorm:"column:best_score"`
		LeaderPosition          int32 `gorm:"column:leader_position"`
		RewardReceivedHighScore int64 `gorm:"column:reward_received_high_score"`
	}
	err := tx.WithContext(ctx).Raw(`
		SELECT best_score, leader_position, reward_received_high_score
		FROM user_character_lessons
		WHERE user_id = ? AND character_base_master_id = ?
	`, accountID, baseMasterID).Scan(&lesson).Error
	if err != nil {
		return nil, err
	}
	var slotRows []struct {
		Position            int32  `gorm:"column:position"`
		CharacterProtocolID *int64 `gorm:"column:character_protocol_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT s.position, c.protocol_object_id AS character_protocol_id
		FROM user_character_lesson_slots s
		LEFT JOIN character_instances c ON c.id = s.character_instance_id
		WHERE s.user_id = ? AND s.character_base_master_id = ?
		ORDER BY s.position
	`, accountID, baseMasterID).Scan(&slotRows).Error; err != nil {
		return nil, err
	}
	slots := map[int32]*int64{}
	for _, row := range slotRows {
		if row.Position >= 1 && row.Position <= 5 && row.CharacterProtocolID != nil {
			value := *row.CharacterProtocolID
			slots[row.Position] = &value
		}
	}
	if len(slotRows) == 0 && defaultCharacterID > 0 {
		value := defaultCharacterID
		slots[1] = &value
	}
	occupied := make([]int32, 0, len(slots))
	for position, value := range slots {
		if value != nil && *value > 0 {
			occupied = append(occupied, position)
		}
	}
	sort.Slice(occupied, func(i, j int) bool { return occupied[i] < occupied[j] })
	leader := int32(0)
	contains := func(position int32) bool {
		for _, value := range occupied {
			if value == position {
				return true
			}
		}
		return false
	}
	if contains(lesson.LeaderPosition) {
		leader = lesson.LeaderPosition
	} else if len(occupied) > 0 {
		leader = occupied[0]
	}
	setCharacters := make([]*protocol.CharacterLessonSlot, 0, 5)
	for position := int32(1); position <= 5; position++ {
		setCharacters = append(setCharacters, &protocol.CharacterLessonSlot{
			Position:       position,
			SetCharacterId: slots[position],
		})
	}
	return &protocol.CharacterLesson{
		CharacterBaseMasterId:   baseMasterID,
		SetCharacters:           setCharacters,
		BestScore:               lesson.BestScore,
		LeaderPosition:          leader,
		RewardReceivedHighScore: lesson.RewardReceivedHighScore,
	}, nil
}

func resolvePortalCharacterID(characters []characterRow) int64 {
	bestByMaster := int64(0)
	bestByProtocol := int64(0)
	minimumMaster := int64(0)
	for _, row := range characters {
		if minimumMaster == 0 || row.CharacterMasterID < minimumMaster {
			minimumMaster = row.CharacterMasterID
		}
		if row.PortalCharacterID == row.CharacterMasterID &&
			(bestByMaster == 0 || row.CharacterMasterID < bestByMaster) {
			bestByMaster = row.CharacterMasterID
		}
		if row.PortalCharacterID == row.ProtocolObjectID &&
			(bestByProtocol == 0 || row.CharacterMasterID < bestByProtocol) {
			bestByProtocol = row.CharacterMasterID
		}
	}
	if bestByMaster > 0 {
		return bestByMaster
	}
	if bestByProtocol > 0 {
		return bestByProtocol
	}
	return minimumMaster
}

func (s *Service) applyCharacterStarRank(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID int64,
	acquiredStarPoint int64,
	nowMs int64,
) (*protocol.StarPointResult, []protocol.IDataObjectUnion, error) {
	md, err := s.masterData()
	if err != nil {
		return nil, nil, err
	}
	characters, err := s.charactersForBase(ctx, tx, accountID, baseMasterID, true)
	if err != nil {
		return nil, nil, err
	}
	if len(characters) == 0 {
		return nil, nil, reject(409, "character_base_not_owned")
	}
	beforeRank := int32(0)
	beforePoints := int32(0)
	for _, row := range characters {
		if row.StarRank > beforeRank {
			beforeRank = row.StarRank
		}
		if row.TotalStarPoint > int64(beforePoints) {
			beforePoints = int32(row.TotalStarPoint)
		}
	}
	afterRank, afterPoints, err := s.calculateStarRank(
		md, beforeRank, beforePoints, acquiredStarPoint,
	)
	if err != nil {
		return nil, nil, err
	}
	for i := range characters {
		if err := s.updateCharacterFields(ctx, tx, &characters[i], map[string]any{
			"star_rank":        afterRank,
			"total_star_point": int64(afterPoints),
		}, nowMs); err != nil {
			return nil, nil, err
		}
		characters[i].StarRank = afterRank
		characters[i].TotalStarPoint = int64(afterPoints)
	}
	grants, err := rankRewardGrants(md, baseMasterID, beforeRank, afterRank)
	if err != nil {
		return nil, nil, err
	}
	grantUpdates, received, err := s.GrantThings(ctx, tx, accountID, md, grants, nowMs)
	if err != nil {
		return nil, nil, err
	}
	aggregated := make([]*protocol.ReceivedThing, 0)
	type rewardKey struct {
		Type protocol.ThingTypes
		ID   int64
	}
	rewardIndex := map[rewardKey]int{}
	for _, reward := range received {
		if reward == nil || reward.Id == nil {
			continue
		}
		key := rewardKey{Type: reward.Type, ID: *reward.Id}
		if index, ok := rewardIndex[key]; ok {
			aggregated[index].Quantity += reward.Quantity
			continue
		}
		rewardIndex[key] = len(aggregated)
		aggregated = append(aggregated, &protocol.ReceivedThing{
			Type:      reward.Type,
			Id:        reward.Id,
			Quantity:  reward.Quantity,
			SentInbox: false,
		})
	}
	baseUpdate, err := s.projectStarRankCharacterBase(ctx, tx, accountID, baseMasterID)
	if err != nil {
		return nil, nil, err
	}
	lessonUpdate, err := s.projectCharacterLesson(
		ctx, tx, accountID, baseMasterID, resolvePortalCharacterID(characters),
	)
	if err != nil {
		return nil, nil, err
	}
	updates := []protocol.IDataObjectUnion{
		{Value: baseUpdate},
		{Value: lessonUpdate},
	}
	updates = append(updates, grantUpdates...)
	result := &protocol.StarPointResult{
		RankBefore:        beforeRank,
		RankAfter:         afterRank,
		StarPointBefore:   beforePoints,
		StarPointAfter:    afterPoints,
		StarPointAcquired: int32(acquiredStarPoint),
		ReceivedReward:    aggregated,
	}
	return result, updates, nil
}

/////////////////// Bulk In-Transaction Mission Receipt ///////////////////

func (s *Service) receiveAllCharacterMissionsInTx(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID int64,
	nowMs int64,
) (*protocol.StarPointResult, []protocol.IDataObjectUnion, error) {
	md, err := s.masterData()
	if err != nil {
		return nil, nil, err
	}
	progress, err := s.ReconcileMissions(
		ctx, tx, accountID, []int64{baseMasterID}, nowMs,
	)
	if err != nil {
		return nil, nil, err
	}
	characters, err := s.charactersForBase(ctx, tx, accountID, baseMasterID, true)
	if err != nil {
		return nil, nil, err
	}
	if len(characters) == 0 {
		return nil, nil, reject(409, "character_base_not_owned")
	}
	beforeRank := int32(0)
	beforePoints := int32(0)
	maxKeyMissionLevel := int32(0)
	instanceIDs := make([]int64, 0, len(characters))
	for _, row := range characters {
		instanceIDs = append(instanceIDs, row.ID)
		if row.StarRank > beforeRank {
			beforeRank = row.StarRank
		}
		if row.TotalStarPoint > int64(beforePoints) {
			beforePoints = int32(row.TotalStarPoint)
		}
		if row.KeyMissionLevel > maxKeyMissionLevel {
			maxKeyMissionLevel = row.KeyMissionLevel
		}
	}
	if isCollaborationBase(md, baseMasterID) {
		return emptyStarPointResult(beforeRank, beforePoints), progress, nil
	}
	if md.CharacterBaseMaster == nil {
		return nil, nil, reject(500, "character_base_master_not_found")
	}
	if _, ok := md.CharacterBaseMaster.Find(baseMasterID); !ok {
		return nil, nil, reject(500, "character_base_master_not_found")
	}
	categories := missionCategoryMasters(md)
	allStages := missionStages(
		md, categories, supportsCharacterSense(baseMasterID), time.UnixMilli(nowMs).UTC(),
	)
	missionRows, err := s.loadMissionsForInstances(ctx, tx, accountID, instanceIDs, true)
	if err != nil {
		return nil, nil, err
	}
	byMission := bestMissionByMaster(missionRows)
	acquired := int64(0)
	anyClaimed := false
	for {
		currentLevels := missionCurrentLevels(
			allStages, categories, maxKeyMissionLevel,
			func(missionID int64) int64 {
				if row := byMission[missionID]; row != nil {
					return row.Progress
				}
				return 0
			},
			func(missionID int64) int32 {
				if row := byMission[missionID]; row != nil {
					return row.RewardReceivedStageOrder
				}
				return 0
			},
		)
		advanced := false
		missionIDs := make([]int64, 0, len(byMission))
		for missionID := range byMission {
			missionIDs = append(missionIDs, missionID)
		}
		sort.Slice(missionIDs, func(i, j int) bool { return missionIDs[i] < missionIDs[j] })
		for _, missionID := range missionIDs {
			mission := byMission[missionID]
			applicableStages := make([]*protocol.CharacterMissionStageMaster, 0)
			for _, stage := range allStages {
				if stage.CharacterMissionMasterId == missionID {
					applicableStages = append(applicableStages, stage)
				}
			}
			sort.SliceStable(applicableStages, func(i, j int) bool {
				return applicableStages[i].StageOrder < applicableStages[j].StageOrder
			})
			claimable := make([]*protocol.CharacterMissionStageMaster, 0)
			for _, stage := range applicableStages {
				category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
				if !ok {
					continue
				}
				if stage.StageOrder > mission.RewardReceivedStageOrder &&
					stage.GoalCount <= mission.Progress &&
					category.Level == currentLevels[category.CategoryType] {
					claimable = append(claimable, stage)
				}
			}
			if len(claimable) == 0 {
				continue
			}
			for _, stage := range claimable {
				category := categories[stage.CharacterMissionCategoryLevelMasterId]
				count := int64(0)
				for _, candidate := range allStages {
					if candidate.CharacterMissionCategoryLevelMasterId == category.Id {
						count++
					}
				}
				if count < 1 {
					count = 1
				}
				acquired += int64(category.GiveStarPoint) / count
			}
			nextReward := mission.RewardReceivedStageOrder
			for _, stage := range claimable {
				if stage.StageOrder > nextReward {
					nextReward = stage.StageOrder
				}
			}
			state := resolveMissionState(
				applicableStages, categories, mission.Progress, nextReward,
			)
			mission.CurrentStageMasterID = state.CurrentStageMasterID
			mission.ClearedStageOrder = state.ClearedStageOrder
			mission.RewardReceivedStageOrder = state.RewardReceivedStageOrder
			mission.CompletedLevel = state.CompletedLevel
			mission.UpdatedAt = nowMs
			mission.Revision++
			if err := tx.WithContext(ctx).Exec(`
				UPDATE character_missions
				SET current_stage_master_id = ?, cleared_stage_order = ?,
				    reward_received_stage_order = ?, completed_level = ?,
				    updated_at = ?, revision = revision + 1
				WHERE character_instance_id = ? AND mission_master_id = ?
			`, mission.CurrentStageMasterID, mission.ClearedStageOrder,
				mission.RewardReceivedStageOrder, mission.CompletedLevel,
				mission.UpdatedAt, mission.CharacterInstanceID, mission.MissionMasterID).Error; err != nil {
				return nil, nil, err
			}
			advanced = true
			anyClaimed = true
		}
		if !advanced {
			break
		}
		nextLevels := missionCurrentLevels(
			allStages, categories, maxKeyMissionLevel,
			func(missionID int64) int64 {
				if row := byMission[missionID]; row != nil {
					return row.Progress
				}
				return 0
			},
			func(missionID int64) int32 {
				if row := byMission[missionID]; row != nil {
					return row.RewardReceivedStageOrder
				}
				return 0
			},
		)
		needsRefresh := false
		stagesByMission := map[int64][]*protocol.CharacterMissionStageMaster{}
		for _, stage := range allStages {
			stagesByMission[stage.CharacterMissionMasterId] = append(
				stagesByMission[stage.CharacterMissionMasterId], stage,
			)
		}
		for _, missionStages := range stagesByMission {
			allAboveCurrent := len(missionStages) > 0
			anyWithinNext := false
			for _, stage := range missionStages {
				category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
				if !ok {
					continue
				}
				if category.Level <= currentLevels[category.CategoryType] {
					allAboveCurrent = false
				}
				if category.Level <= nextLevels[category.CategoryType] {
					anyWithinNext = true
				}
			}
			if allAboveCurrent && anyWithinNext {
				needsRefresh = true
				break
			}
		}
		if needsRefresh {
			if _, err := s.ReconcileMissions(
				ctx, tx, accountID, []int64{baseMasterID}, nowMs,
			); err != nil {
				return nil, nil, err
			}
			missionRows, err = s.loadMissionsForInstances(
				ctx, tx, accountID, instanceIDs, true,
			)
			if err != nil {
				return nil, nil, err
			}
			byMission = bestMissionByMaster(missionRows)
		}
	}
	if !anyClaimed {
		return emptyStarPointResult(beforeRank, beforePoints), progress, nil
	}
	settlement, settlementUpdates, err := s.applyCharacterStarRank(
		ctx, tx, accountID, baseMasterID, acquired, nowMs,
	)
	if err != nil {
		return nil, nil, err
	}
	refreshed, err := s.ReconcileMissions(
		ctx, tx, accountID, []int64{baseMasterID}, nowMs,
	)
	if err != nil {
		return nil, nil, err
	}
	updates := dedupeMissionUpdates(mergeUpdates(settlementUpdates, refreshed))
	return settlement, updates, nil
}
