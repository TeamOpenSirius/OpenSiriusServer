package character

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Mission Reconciliation Types and Constants ///////////////////

const (
	characterMissionLive             int64 = 1
	characterMissionStarAct          int64 = 2
	characterMissionLevel            int64 = 3
	characterMissionEpisode          int64 = 4
	characterMissionSense            int64 = 5
	characterMissionTalent           int64 = 6
	characterMissionPosterCollection int64 = 7
	characterMissionPosterStory      int64 = 8
	characterMissionPhoto            int64 = 9
	characterMissionSpotStory        int64 = 10
	characterMissionStamp            int64 = 11
)

/////////////////// Character Mission Reconciliation ///////////////////

// ReconcileMissions updates character mission progress and returns mutated mission objects.
func (s *Service) ReconcileMissions(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	requestedBases []int64,
	nowMs int64,
) ([]protocol.IDataObjectUnion, error) {
	return s.reconcileMissionsInternal(ctx, tx, accountID, requestedBases, nowMs, false)
}

func (s *Service) reconcileMissionsInternal(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	requestedBases []int64,
	nowMs int64,
	posterCollectionOnly bool,
) ([]protocol.IDataObjectUnion, error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	now := time.UnixMilli(nowMs).UTC()
	secondaryBaseByCharacterMaster := map[int64]int64{}
	if md.CharacterMaster != nil {
		for _, master := range md.CharacterMaster.All() {
			if master.Id > 0 && master.SecondaryCharacterBaseMasterId != nil &&
				*master.SecondaryCharacterBaseMasterId > 0 {
				secondaryBaseByCharacterMaster[master.Id] = *master.SecondaryCharacterBaseMasterId
			}
		}
	}
	requestedSet := map[int64]struct{}{}
	for _, baseID := range requestedBases {
		if baseID > 0 {
			requestedSet[baseID] = struct{}{}
		}
	}
	var allCharacterRows []struct {
		ID                    int64  `gorm:"column:id"`
		CharacterMasterID     int64  `gorm:"column:character_master_id"`
		CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
		Level                 int32  `gorm:"column:level"`
		ReadEpisodeOrder      int32  `gorm:"column:read_episode_order"`
		SenseLevel            int32  `gorm:"column:sense_level"`
		TalentStage           int32  `gorm:"column:talent_stage"`
		KeyMissionLevel       int32  `gorm:"column:key_mission_level"`
		SecondarySenseLevel   int32  `gorm:"column:secondary_sense_level"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, character_master_id, character_base_master_id, level, read_episode_order,
		       sense_level, talent_stage, key_mission_level, secondary_sense_level
		FROM character_instances WHERE user_id = ?
	`, accountID).Scan(&allCharacterRows).Error; err != nil {
		return nil, err
	}
	if len(requestedSet) > 0 {
		for _, row := range allCharacterRows {
			if row.CharacterBaseMasterID == nil {
				continue
			}
			if _, ok := requestedSet[*row.CharacterBaseMasterID]; !ok {
				continue
			}
			if secondaryBase, ok := secondaryBaseByCharacterMaster[row.CharacterMasterID]; ok {
				requestedSet[secondaryBase] = struct{}{}
			}
		}
	}
	metricsByBase := map[int64]*characterMetric{}
	secondaryMetrics := map[int64]struct {
		Level, Talent, Episodes, Sense int64
	}{}
	for _, row := range allCharacterRows {
		if row.CharacterBaseMasterID != nil && *row.CharacterBaseMasterID > 0 {
			baseID := *row.CharacterBaseMasterID
			if len(requestedSet) > 0 {
				if _, ok := requestedSet[baseID]; !ok {
					goto secondary
				}
			}
			metric := metricsByBase[baseID]
			if metric == nil {
				metric = &characterMetric{BaseID: baseID, InstanceID: row.ID}
				metricsByBase[baseID] = metric
			}
			if row.ID < metric.InstanceID {
				metric.InstanceID = row.ID
			}
			metric.TotalLevel += int64(row.Level)
			metric.TotalEpisodes += int64(row.ReadEpisodeOrder)
			metric.TotalSense += int64(row.SenseLevel)
			metric.TotalTalent += int64(row.TalentStage)
			if row.KeyMissionLevel > metric.KeyMissionLevel {
				metric.KeyMissionLevel = row.KeyMissionLevel
			}
		}
	secondary:
		if secondaryBase, ok := secondaryBaseByCharacterMaster[row.CharacterMasterID]; ok {
			current := secondaryMetrics[secondaryBase]
			current.Level += int64(row.Level)
			current.Talent += int64(row.TalentStage)
			current.Episodes += int64(row.ReadEpisodeOrder)
			current.Sense += int64(row.SecondarySenseLevel)
			secondaryMetrics[secondaryBase] = current
		}
	}
	if len(metricsByBase) == 0 {
		return []protocol.IDataObjectUnion{}, nil
	}
	for baseID, metric := range metricsByBase {
		if secondary, ok := secondaryMetrics[baseID]; ok {
			metric.TotalLevel += secondary.Level
			metric.TotalTalent += secondary.Talent
			metric.TotalEpisodes += secondary.Episodes
			metric.TotalSense += secondary.Sense
		}
	}
	baseIDs := make([]int64, 0, len(metricsByBase))
	for baseID := range metricsByBase {
		baseIDs = append(baseIDs, baseID)
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })

	ownedPosters := make([]struct {
		PosterMasterID  int64
		ReleasedEpisode int32
	}, 0)
	if err := tx.WithContext(ctx).Raw(
		`SELECT poster_master_id, released_episode FROM poster_instances WHERE user_id = ?`,
		accountID,
	).Scan(&ownedPosters).Error; err != nil {
		return nil, err
	}
	posterCollectionByBase := map[int64]int64{}
	posterStoryByBase := map[int64]int64{}
	if md.PosterMaster != nil {
		seenPosterMasters := map[int64]struct{}{}
		for _, poster := range ownedPosters {
			if _, seen := seenPosterMasters[poster.PosterMasterID]; !seen {
				seenPosterMasters[poster.PosterMasterID] = struct{}{}
				if master, ok := md.PosterMaster.Find(poster.PosterMasterID); ok {
					seenBases := map[int64]struct{}{}
					for _, baseID := range master.AppearanceCharacterBaseMasterIds {
						if baseID > 0 {
							seenBases[baseID] = struct{}{}
						}
					}
					for baseID := range seenBases {
						posterCollectionByBase[baseID]++
					}
				}
			}
			if poster.ReleasedEpisode > 0 {
				if master, ok := md.PosterMaster.Find(poster.PosterMasterID); ok {
					seenBases := map[int64]struct{}{}
					for _, baseID := range master.AppearanceCharacterBaseMasterIds {
						if baseID > 0 {
							seenBases[baseID] = struct{}{}
						}
					}
					for baseID := range seenBases {
						posterStoryByBase[baseID] += int64(poster.ReleasedEpisode)
					}
				}
			}
		}
	}
	readEpisodeIDs := map[int64]struct{}{}
	var episodeRows []struct {
		EpisodeMasterID int64 `gorm:"column:episode_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT episode_master_id FROM story_episode_states WHERE user_id = ? AND status >= 2`,
		accountID,
	).Scan(&episodeRows).Error; err != nil {
		return nil, err
	}
	for _, row := range episodeRows {
		readEpisodeIDs[row.EpisodeMasterID] = struct{}{}
	}
	spotStoryByBase := map[int64]int64{}
	if md.SpotConversationMaster != nil {
		seen := map[string]struct{}{}
		for _, row := range md.SpotConversationMaster.All() {
			if _, ok := readEpisodeIDs[row.EpisodeMasterId]; !ok {
				continue
			}
			for _, baseID := range []*int64{row.CharacterId1, row.CharacterId2, row.CharacterId3} {
				if baseID == nil || *baseID <= 0 {
					continue
				}
				key := fmt.Sprintf("%d:%d", *baseID, row.EpisodeMasterId)
				if _, exists := seen[key]; exists {
					continue
				}
				seen[key] = struct{}{}
				spotStoryByBase[*baseID]++
			}
		}
	}
	ownedStampIDs := map[int64]struct{}{}
	var stampRows []struct {
		ItemMasterID int64 `gorm:"column:item_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT item_master_id FROM asset_item_stacks
		 WHERE user_id = ? AND item_type = ? AND quantity > 0`,
		accountID, int32(protocol.ThingTypes_Stamp),
	).Scan(&stampRows).Error; err != nil {
		return nil, err
	}
	for _, row := range stampRows {
		ownedStampIDs[row.ItemMasterID] = struct{}{}
	}
	stampByBase := map[int64]int64{}
	if md.StampMaster != nil {
		for _, stamp := range md.StampMaster.All() {
			if stamp.IsDefault {
				continue
			}
			if _, ok := ownedStampIDs[stamp.Id]; !ok {
				continue
			}
			seenBases := map[int64]struct{}{}
			if stamp.CharacterBaseMasterId > 0 {
				seenBases[stamp.CharacterBaseMasterId] = struct{}{}
			}
			for _, baseID := range stamp.CharacterBaseMasterIds {
				if baseID > 0 {
					seenBases[baseID] = struct{}{}
				}
			}
			for baseID := range seenBases {
				stampByBase[baseID]++
			}
		}
	}

	missionRows := make([]missionRow, 0)
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(`
		SELECT m.user_id, m.character_instance_id, m.mission_master_id, m.progress,
		       m.status, m.completed_at, m.current_stage_master_id, m.protocol_object_id,
		       m.cleared_stage_order, m.reward_received_stage_order, m.completed_level,
		       m.updated_at, m.revision,
		       COALESCE(c.character_base_master_id, 0) AS character_base_master_id
		FROM character_missions m
		JOIN character_instances c ON c.id = m.character_instance_id
		WHERE m.user_id = ? AND c.user_id = ?
		FOR UPDATE OF m
	`, accountID, accountID).Scan(&missionRows).Error; err != nil {
		return nil, err
	}
	activeBases := map[int64]struct{}{}
	for _, baseID := range baseIDs {
		activeBases[baseID] = struct{}{}
	}
	existing := map[missionKey]*missionRow{}
	duplicates := map[missionKey][]*missionRow{}
	for i := range missionRows {
		row := &missionRows[i]
		if row.CharacterBaseMasterID <= 0 {
			continue
		}
		if _, ok := activeBases[row.CharacterBaseMasterID]; !ok {
			continue
		}
		key := missionKey{BaseID: row.CharacterBaseMasterID, MissionID: row.MissionMasterID}
		duplicates[key] = append(duplicates[key], row)
		current := existing[key]
		if current == nil ||
			row.Progress > current.Progress ||
			(row.Progress == current.Progress && row.ClearedStageOrder > current.ClearedStageOrder) ||
			(row.Progress == current.Progress && row.ClearedStageOrder == current.ClearedStageOrder &&
				row.RewardReceivedStageOrder > current.RewardReceivedStageOrder) ||
			(row.Progress == current.Progress && row.ClearedStageOrder == current.ClearedStageOrder &&
				row.RewardReceivedStageOrder == current.RewardReceivedStageOrder &&
				row.CharacterInstanceID < current.CharacterInstanceID) {
			existing[key] = row
		}
	}
	for key, selected := range existing {
		maxReward := selected.RewardReceivedStageOrder
		for _, row := range duplicates[key] {
			if row.RewardReceivedStageOrder > maxReward {
				maxReward = row.RewardReceivedStageOrder
			}
		}
		selected.RewardReceivedStageOrder = maxReward
	}
	categories := missionCategoryMasters(md)
	updates := make([]protocol.IDataObjectUnion, 0)
	for _, baseID := range baseIDs {
		metric := metricsByBase[baseID]
		if isCollaborationBase(md, baseID) {
			keys := make([]missionKey, 0)
			for key := range existing {
				if key.BaseID == baseID {
					keys = append(keys, key)
				}
			}
			sort.Slice(keys, func(i, j int) bool { return keys[i].MissionID < keys[j].MissionID })
			for _, key := range keys {
				row := existing[key]
				stageID := row.CurrentStageMasterID
				if md.CharacterMissionMaster != nil {
					if mission, ok := md.CharacterMissionMaster.Find(row.MissionMasterID); ok &&
						len(mission.Stages) > 0 {
						ordered := append([]*protocol.CharacterMissionStageMaster{}, mission.Stages...)
						sort.SliceStable(ordered, func(i, j int) bool {
							return ordered[i].StageOrder < ordered[j].StageOrder
						})
						if ordered[0] != nil {
							stageID = ordered[0].Id
						}
					}
				}
				update := *row
				update.CurrentStageMasterID = stageID
				updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.CharacterMission{
					Id:                       update.ProtocolObjectID,
					CharacterBaseMasterId:    baseID,
					CharacterMissionMasterId: update.MissionMasterID,
					CurrentStageMasterId:     stageID,
				}})
			}
			continue
		}
		allStages := missionStages(md, categories, supportsCharacterSense(baseID), now)
		stagesByMission := map[int64][]*protocol.CharacterMissionStageMaster{}
		for _, stage := range allStages {
			stagesByMission[stage.CharacterMissionMasterId] = append(
				stagesByMission[stage.CharacterMissionMasterId], stage,
			)
		}
		metricValues := map[int64]int64{
			characterMissionLive:             0,
			characterMissionStarAct:          0,
			characterMissionLevel:            metric.TotalLevel,
			characterMissionEpisode:          metric.TotalEpisodes,
			characterMissionPosterCollection: posterCollectionByBase[baseID],
			characterMissionPosterStory:      posterStoryByBase[baseID],
			characterMissionSense:            metric.TotalSense,
			characterMissionTalent:           metric.TotalTalent,
			characterMissionPhoto:            0,
			characterMissionSpotStory:        spotStoryByBase[baseID],
			characterMissionStamp:            stampByBase[baseID],
		}
		progressByMission := map[int64]int64{}
		for missionID := range stagesByMission {
			before := int64(0)
			if row := existing[missionKey{BaseID: baseID, MissionID: missionID}]; row != nil {
				before = row.Progress
			}
			switch missionID {
			case characterMissionLive, characterMissionStarAct, characterMissionPhoto:
				progressByMission[missionID] = before + metricValues[missionID]
			default:
				progressByMission[missionID] = maxInt64(before, metricValues[missionID])
			}
		}
		currentLevels := missionCurrentLevels(
			allStages, categories, metric.KeyMissionLevel,
			func(missionID int64) int64 { return progressByMission[missionID] },
			func(missionID int64) int32 {
				if row := existing[missionKey{BaseID: baseID, MissionID: missionID}]; row != nil {
					return row.RewardReceivedStageOrder
				}
				return 0
			},
		)
		missionIDs := make([]int64, 0, len(stagesByMission))
		for missionID := range stagesByMission {
			missionIDs = append(missionIDs, missionID)
		}
		sort.Slice(missionIDs, func(i, j int) bool { return missionIDs[i] < missionIDs[j] })
		for _, missionID := range missionIDs {
			if posterCollectionOnly && missionID != characterMissionPosterCollection {
				continue
			}
			missionStages := stagesByMission[missionID]
			displayed := make([]*protocol.CharacterMissionStageMaster, 0, len(missionStages))
			maxDisplayedStageOrder := int32(0)
			for _, stage := range missionStages {
				category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
				if !ok || category.Level > currentLevels[category.CategoryType] {
					continue
				}
				displayed = append(displayed, stage)
				if stage.StageOrder > maxDisplayedStageOrder {
					maxDisplayedStageOrder = stage.StageOrder
				}
			}
			if len(displayed) == 0 {
				continue
			}
			key := missionKey{BaseID: baseID, MissionID: missionID}
			record := existing[key]
			isNew := record == nil
			if isNew {
				protocolID, err := AllocateProtocolObjectID(ctx, tx)
				if err != nil {
					return nil, err
				}
				record = &missionRow{
					UserID:                accountID,
					CharacterInstanceID:   metric.InstanceID,
					MissionMasterID:       missionID,
					ProtocolObjectID:      protocolID,
					Revision:              1,
					CharacterBaseMasterID: baseID,
				}
				existing[key] = record
			}
			progress := progressByMission[missionID]
			state := resolveMissionState(
				missionStages, categories, progress, record.RewardReceivedStageOrder,
			)
			record.Progress = progress
			record.CurrentStageMasterID = state.CurrentStageMasterID
			record.ClearedStageOrder = state.ClearedStageOrder
			record.RewardReceivedStageOrder = state.RewardReceivedStageOrder
			record.CompletedLevel = state.CompletedLevel
			if state.ClearedStageOrder >= maxDisplayedStageOrder {
				record.Status = 2
				if record.CompletedAt == nil {
					completedAt := nowMs
					record.CompletedAt = &completedAt
				}
			} else {
				record.Status = 0
				record.CompletedAt = nil
			}
			record.UpdatedAt = nowMs
			if isNew {
				if err := tx.WithContext(ctx).Exec(`
					INSERT INTO character_missions (
						user_id, character_instance_id, mission_master_id, progress, status,
						completed_at, claimed_at, current_stage_master_id, protocol_object_id,
						cleared_stage_order, reward_received_stage_order, completed_level,
						updated_at, revision
					) VALUES (?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, 1)
				`, record.UserID, record.CharacterInstanceID, record.MissionMasterID,
					record.Progress, record.Status, record.CompletedAt, record.CurrentStageMasterID,
					record.ProtocolObjectID, record.ClearedStageOrder,
					record.RewardReceivedStageOrder, record.CompletedLevel, record.UpdatedAt).Error; err != nil {
					return nil, err
				}
			} else {
				record.Revision++
				if err := tx.WithContext(ctx).Exec(`
					UPDATE character_missions
					SET progress = ?, status = ?, completed_at = ?, current_stage_master_id = ?,
					    cleared_stage_order = ?, reward_received_stage_order = ?,
					    completed_level = ?, updated_at = ?, revision = revision + 1
					WHERE character_instance_id = ? AND mission_master_id = ?
				`, record.Progress, record.Status, record.CompletedAt, record.CurrentStageMasterID,
					record.ClearedStageOrder, record.RewardReceivedStageOrder,
					record.CompletedLevel, record.UpdatedAt,
					record.CharacterInstanceID, record.MissionMasterID).Error; err != nil {
					return nil, err
				}
			}
			for _, duplicate := range duplicates[key] {
				if duplicate == record {
					continue
				}
				duplicate.Progress = record.Progress
				duplicate.CurrentStageMasterID = record.CurrentStageMasterID
				duplicate.ClearedStageOrder = record.ClearedStageOrder
				duplicate.RewardReceivedStageOrder = record.RewardReceivedStageOrder
				duplicate.CompletedLevel = record.CompletedLevel
				duplicate.Status = record.Status
				duplicate.CompletedAt = record.CompletedAt
				duplicate.UpdatedAt = nowMs
				duplicate.Revision++
				if err := tx.WithContext(ctx).Exec(`
					UPDATE character_missions
					SET progress = ?, status = ?, completed_at = ?, current_stage_master_id = ?,
					    cleared_stage_order = ?, reward_received_stage_order = ?,
					    completed_level = ?, updated_at = ?, revision = revision + 1
					WHERE character_instance_id = ? AND mission_master_id = ?
				`, duplicate.Progress, duplicate.Status, duplicate.CompletedAt,
					duplicate.CurrentStageMasterID, duplicate.ClearedStageOrder,
					duplicate.RewardReceivedStageOrder, duplicate.CompletedLevel,
					duplicate.UpdatedAt,
					duplicate.CharacterInstanceID, duplicate.MissionMasterID).Error; err != nil {
					return nil, err
				}
			}
			updates = append(updates, missionProtocolUpdate(record))
		}
	}
	return updates, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
