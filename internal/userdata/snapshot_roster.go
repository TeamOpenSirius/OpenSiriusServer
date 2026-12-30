package userdata

import (
	"context"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Character and Lesson Snapshot Objects ///////////////////

type snapshotCharacterRow struct {
	ID                           int64  `gorm:"column:id"`
	ProtocolObjectID             int64  `gorm:"column:protocol_object_id"`
	CharacterMasterID            int64  `gorm:"column:character_master_id"`
	CharacterBaseID              int64  `gorm:"column:character_base_id"`
	CharacterBaseMasterID        int64  `gorm:"column:character_base_master_id"`
	CostumeMasterID              *int64 `gorm:"column:costume_master_id"`
	Level                        int32  `gorm:"column:level"`
	Experience                   int64  `gorm:"column:experience"`
	StarRank                     int32  `gorm:"column:star_rank"`
	TotalStarPoint               int64  `gorm:"column:total_star_point"`
	TalentStage                  int32  `gorm:"column:talent_stage"`
	AwakeningLevel               int32  `gorm:"column:awakening_level"`
	SenseLevel                   int32  `gorm:"column:sense_level"`
	KeyMissionLevel              int32  `gorm:"column:key_mission_level"`
	PortalCharacterID            int64  `gorm:"column:portal_character_id"`
	PortalDisplayAwakeningStatus bool   `gorm:"column:portal_display_awakening_status"`
	ReadEpisodeOrder             int32  `gorm:"column:read_episode_order"`
	ReleasedEpisodeOrder         int32  `gorm:"column:released_episode_order"`
	DisplayAwakeningStatus       bool   `gorm:"column:display_awakening_status"`
	SecondaryCharacterBaseID     *int64 `gorm:"column:secondary_character_base_id"`
	SecondarySenseLevel          int32  `gorm:"column:secondary_sense_level"`
	SelectionType                int32  `gorm:"column:selection_type"`
	Favorite                     bool   `gorm:"column:favorite"`
}

func (s *Service) appendCharacterUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var characters []snapshotCharacterRow
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT id, protocol_object_id, character_master_id,
		        COALESCE(character_base_id, 0) AS character_base_id,
		        COALESCE(character_base_master_id, 0) AS character_base_master_id,
		        costume_master_id, level, experience, star_rank, total_star_point,
		        talent_stage, awakening_level, sense_level, key_mission_level,
		        portal_character_id, portal_display_awakening_status,
		        read_episode_order, released_episode_order, display_awakening_status,
		        secondary_character_base_id, secondary_sense_level,
		        selection_type, favorite
		 FROM character_instances WHERE user_id = ? ORDER BY protocol_object_id, id`,
		accountID,
	).Scan(&characters).Error; err != nil {
		return err
	}

	groups := map[int64][]snapshotCharacterRow{}
	baseOrder := make([]int64, 0)
	for _, character := range characters {
		baseMasterID := character.CharacterBaseMasterID
		if _, ok := groups[baseMasterID]; !ok {
			baseOrder = append(baseOrder, baseMasterID)
		}
		groups[baseMasterID] = append(groups[baseMasterID], character)
	}
	sort.Slice(baseOrder, func(i, j int) bool { return baseOrder[i] < baseOrder[j] })
	for _, baseMasterID := range baseOrder {
		group := groups[baseMasterID]
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].Favorite != group[j].Favorite {
				return group[i].Favorite
			}
			return group[i].ProtocolObjectID < group[j].ProtocolObjectID
		})
		basis := group[0]
		baseProtocolID := int64(0)
		for _, character := range group {
			if character.CharacterBaseID > 0 &&
				(baseProtocolID == 0 || character.CharacterBaseID < baseProtocolID) {
				baseProtocolID = character.CharacterBaseID
			}
		}
		starRank := int32(0)
		totalStarPoint := int64(0)
		keyMissionLevel := int32(0)
		for _, character := range group {
			if character.StarRank > starRank {
				starRank = character.StarRank
			}
			if character.TotalStarPoint > totalStarPoint {
				totalStarPoint = character.TotalStarPoint
			}
			if character.KeyMissionLevel > keyMissionLevel {
				keyMissionLevel = character.KeyMissionLevel
			}
		}
		portalCharacterID := basis.CharacterMasterID
		for _, character := range group {
			if basis.PortalCharacterID > 0 &&
				(character.CharacterMasterID == basis.PortalCharacterID ||
					character.ProtocolObjectID == basis.PortalCharacterID) {
				portalCharacterID = character.CharacterMasterID
				break
			}
		}
		*objects = append(*objects, dataObjectUnion(5, &protocol.CharacterBase{
			Id:                           baseProtocolID,
			CharacterBaseMasterId:        baseMasterID,
			StarRank:                     starRank,
			TotalStarPoint:               int32(totalStarPoint),
			CostumeMasterId:              basis.CostumeMasterID,
			KeyMissionLevel:              keyMissionLevel,
			PortalCharacterId:            portalCharacterID,
			PortalDisplayAwakeningStatus: basis.PortalDisplayAwakeningStatus,
		}))
		sort.SliceStable(group, func(i, j int) bool {
			return group[i].ProtocolObjectID < group[j].ProtocolObjectID
		})
		for _, character := range group {
			*objects = append(*objects, dataObjectUnion(4, &protocol.Character{
				Id:                       character.ProtocolObjectID,
				CharacterMasterId:        character.CharacterMasterID,
				Level:                    character.Level,
				CurrentExperience:        int32(character.Experience),
				TalentStage:              character.TalentStage,
				AwakeningPhase:           character.AwakeningLevel,
				CharacterBaseId:          baseProtocolID,
				SenseLevel:               character.SenseLevel,
				ReadEpisodeOrder:         protocol.CharacterEpisodeOrder(character.ReadEpisodeOrder),
				ReleasedEpisodeOrder:     protocol.CharacterEpisodeOrder(character.ReleasedEpisodeOrder),
				DisplayAwakeningStatus:   character.DisplayAwakeningStatus,
				SecondaryCharacterBaseId: character.SecondaryCharacterBaseID,
				SecondarySenseLevel:      character.SecondarySenseLevel,
				SelectionType:            protocol.CharacterSelectionTypes(character.SelectionType),
				IsFavorite:               character.Favorite,
			}))
		}
	}

	var costumes []struct {
		ID              int64 `gorm:"column:id"`
		CostumeMasterID int64 `gorm:"column:costume_master_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT id, costume_master_id FROM costume_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&costumes).Error; err != nil {
		return err
	}
	for _, costume := range costumes {
		*objects = append(*objects, dataObjectUnion(43, &protocol.Costume{
			Id:              costume.ID,
			CostumeMasterId: costume.CostumeMasterID,
		}))
	}

	if err := s.appendCharacterLessons(ctx, accountID, characters, objects); err != nil {
		return err
	}
	if err := s.appendCharacterMissions(ctx, accountID, characters, objects); err != nil {
		return err
	}
	if err := s.appendLinkCharacters(ctx, accountID, objects); err != nil {
		return err
	}
	return nil
}

func (s *Service) appendCharacterLessons(ctx context.Context, accountID int64, characters []snapshotCharacterRow, objects *[]protocol.IDataObjectUnion) error {
	firstCharacterByBase := map[int64]int64{}
	for _, character := range characters {
		if character.CharacterBaseMasterID <= 0 {
			continue
		}
		current := firstCharacterByBase[character.CharacterBaseMasterID]
		if current == 0 || character.ProtocolObjectID < current {
			firstCharacterByBase[character.CharacterBaseMasterID] = character.ProtocolObjectID
		}
	}

	var rows []struct {
		CharacterBaseMasterID   int64  `gorm:"column:character_base_master_id"`
		BestScore               int64  `gorm:"column:best_score"`
		LeaderPosition          int32  `gorm:"column:leader_position"`
		RewardReceivedHighScore int64  `gorm:"column:reward_received_high_score"`
		Position                *int32 `gorm:"column:position"`
		CharacterProtocolID     *int64 `gorm:"column:character_protocol_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT l.character_base_master_id, l.best_score, l.leader_position,
		        l.reward_received_high_score, s.position,
		        c.protocol_object_id AS character_protocol_id
		 FROM user_character_lessons l
		 LEFT JOIN user_character_lesson_slots s
		   ON s.user_id = l.user_id AND s.character_base_master_id = l.character_base_master_id
		 LEFT JOIN character_instances c ON c.id = s.character_instance_id
		 WHERE l.user_id = ?
		 ORDER BY l.character_base_master_id, s.position`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	byBase := map[int64][]struct {
		CharacterBaseMasterID   int64  `gorm:"column:character_base_master_id"`
		BestScore               int64  `gorm:"column:best_score"`
		LeaderPosition          int32  `gorm:"column:leader_position"`
		RewardReceivedHighScore int64  `gorm:"column:reward_received_high_score"`
		Position                *int32 `gorm:"column:position"`
		CharacterProtocolID     *int64 `gorm:"column:character_protocol_id"`
	}{}
	for _, row := range rows {
		byBase[row.CharacterBaseMasterID] = append(byBase[row.CharacterBaseMasterID], row)
	}
	baseIDs := make([]int64, 0, len(firstCharacterByBase)+len(byBase))
	seen := map[int64]bool{}
	for baseID := range firstCharacterByBase {
		seen[baseID] = true
		baseIDs = append(baseIDs, baseID)
	}
	for baseID := range byBase {
		if !seen[baseID] {
			baseIDs = append(baseIDs, baseID)
		}
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
	for _, baseID := range baseIDs {
		lessonRows := byBase[baseID]
		bestScore := int64(0)
		leaderPosition := int32(0)
		rewardHighScore := int64(0)
		if len(lessonRows) > 0 {
			bestScore = lessonRows[0].BestScore
			leaderPosition = lessonRows[0].LeaderPosition
			rewardHighScore = lessonRows[0].RewardReceivedHighScore
		}
		slotCharacters := map[int32]int64{}
		for _, row := range lessonRows {
			if row.Position != nil && *row.Position >= 1 && *row.Position <= 5 && row.CharacterProtocolID != nil {
				slotCharacters[*row.Position] = *row.CharacterProtocolID
			}
		}
		if _, ok := slotCharacters[1]; !ok {
			if first := firstCharacterByBase[baseID]; first > 0 {
				slotCharacters[1] = first
			}
		}
		if leaderPosition < 1 || leaderPosition > 5 || slotCharacters[leaderPosition] == 0 {
			leaderPosition = 1
			if slotCharacters[1] == 0 {
				leaderPosition = 0
			}
		}
		slots := make([]*protocol.CharacterLessonSlot, 0, defaultPartySlotCount)
		for position := int32(1); position <= defaultPartySlotCount; position++ {
			var characterID *int64
			if value := slotCharacters[position]; value > 0 {
				characterID = &value
			}
			slots = append(slots, &protocol.CharacterLessonSlot{
				Position:       position,
				SetCharacterId: characterID,
			})
		}
		*objects = append(*objects, dataObjectUnion(39, &protocol.CharacterLesson{
			CharacterBaseMasterId:   baseID,
			SetCharacters:           slots,
			BestScore:               bestScore,
			LeaderPosition:          leaderPosition,
			RewardReceivedHighScore: rewardHighScore,
		}))
	}
	return nil
}

/////////////////// Character Mission and Link Objects ///////////////////

func (s *Service) appendCharacterMissions(
	ctx context.Context,
	accountID int64,
	characters []snapshotCharacterRow,
	objects *[]protocol.IDataObjectUnion,
) error {
	var rows []struct {
		CharacterInstanceID      int64 `gorm:"column:character_instance_id"`
		CharacterBaseMasterID    int64 `gorm:"column:character_base_master_id"`
		CharacterMissionMasterID int64 `gorm:"column:mission_master_id"`
		ProtocolObjectID         int64 `gorm:"column:protocol_object_id"`
		CurrentStageMasterID     int64 `gorm:"column:current_stage_master_id"`
		CurrentCount             int64 `gorm:"column:progress"`
		ClearedStageOrder        int32 `gorm:"column:cleared_stage_order"`
		RewardReceivedStageOrder int32 `gorm:"column:reward_received_stage_order"`
		CompletedLevel           int32 `gorm:"column:completed_level"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT m.character_instance_id, COALESCE(c.character_base_master_id, 0) AS character_base_master_id,
		        m.mission_master_id, m.protocol_object_id, m.current_stage_master_id,
		        m.progress, m.cleared_stage_order, m.reward_received_stage_order,
		        m.completed_level
		 FROM character_missions m
		 JOIN character_instances c ON c.id = m.character_instance_id
		 WHERE m.user_id = ?`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	type missionKey struct {
		baseID    int64
		missionID int64
	}
	best := map[missionKey]struct {
		CharacterInstanceID      int64 `gorm:"column:character_instance_id"`
		CharacterBaseMasterID    int64 `gorm:"column:character_base_master_id"`
		CharacterMissionMasterID int64 `gorm:"column:mission_master_id"`
		ProtocolObjectID         int64 `gorm:"column:protocol_object_id"`
		CurrentStageMasterID     int64 `gorm:"column:current_stage_master_id"`
		CurrentCount             int64 `gorm:"column:progress"`
		ClearedStageOrder        int32 `gorm:"column:cleared_stage_order"`
		RewardReceivedStageOrder int32 `gorm:"column:reward_received_stage_order"`
		CompletedLevel           int32 `gorm:"column:completed_level"`
	}{}
	for _, row := range rows {
		if row.CharacterBaseMasterID <= 0 || row.CharacterMissionMasterID <= 0 {
			continue
		}
		key := missionKey{baseID: row.CharacterBaseMasterID, missionID: row.CharacterMissionMasterID}
		existing, ok := best[key]
		if !ok || row.CurrentCount > existing.CurrentCount ||
			(row.CurrentCount == existing.CurrentCount && row.ClearedStageOrder > existing.ClearedStageOrder) ||
			(row.CurrentCount == existing.CurrentCount && row.ClearedStageOrder == existing.ClearedStageOrder && row.RewardReceivedStageOrder > existing.RewardReceivedStageOrder) ||
			(row.CurrentCount == existing.CurrentCount && row.ClearedStageOrder == existing.ClearedStageOrder && row.RewardReceivedStageOrder == existing.RewardReceivedStageOrder && row.CompletedLevel > existing.CompletedLevel) ||
			(row.CurrentCount == existing.CurrentCount && row.ClearedStageOrder == existing.ClearedStageOrder && row.RewardReceivedStageOrder == existing.RewardReceivedStageOrder && row.CompletedLevel == existing.CompletedLevel && row.ProtocolObjectID > existing.ProtocolObjectID) {
			best[key] = row
		}
	}
	keys := make([]missionKey, 0, len(best))
	for key := range best {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].baseID == keys[j].baseID {
			return keys[i].missionID < keys[j].missionID
		}
		return keys[i].baseID < keys[j].baseID
	})

	md := s.masterDatabase()
	var characterBases map[int64]protocol.CharacterBaseMaster
	var categories map[int64]protocol.CharacterMissionCategoryLevelMaster
	var stagesByID map[int64]*protocol.CharacterMissionStageMaster
	var stagesByMission map[int64][]*protocol.CharacterMissionStageMaster
	keyLevels := make(map[int64]int32)
	for _, character := range characters {
		if character.CharacterBaseMasterID <= 0 {
			continue
		}
		keyLevel, ok := keyLevels[character.CharacterBaseMasterID]
		if !ok || character.KeyMissionLevel > keyLevel {
			keyLevels[character.CharacterBaseMasterID] = character.KeyMissionLevel
		}
	}
	if md != nil {
		characterBases = make(map[int64]protocol.CharacterBaseMaster)
		if md.CharacterBaseMaster != nil {
			for _, master := range md.CharacterBaseMaster.All() {
				if master.Id > 0 {
					characterBases[master.Id] = master
				}
			}
		}
		categories = make(map[int64]protocol.CharacterMissionCategoryLevelMaster)
		if md.CharacterMissionCategoryLevelMaster != nil {
			for _, master := range md.CharacterMissionCategoryLevelMaster.All() {
				if master.Id > 0 {
					categories[master.Id] = master
				}
			}
		}
		stagesByID = make(map[int64]*protocol.CharacterMissionStageMaster)
		stagesByMission = make(map[int64][]*protocol.CharacterMissionStageMaster)
		if md.CharacterMissionMaster != nil {
			for _, master := range md.CharacterMissionMaster.All() {
				for _, stage := range master.Stages {
					if stage == nil || stage.Id <= 0 || stage.CharacterMissionMasterId <= 0 {
						continue
					}
					if _, ok := categories[stage.CharacterMissionCategoryLevelMasterId]; !ok {
						continue
					}
					stagesByID[stage.Id] = stage
					stagesByMission[stage.CharacterMissionMasterId] = append(
						stagesByMission[stage.CharacterMissionMasterId],
						stage,
					)
				}
			}
		}
	}
	now := s.d.Clock.NowUTC()
	for _, key := range keys {
		row := best[key]
		if md != nil {
			base, ok := characterBases[row.CharacterBaseMasterID]
			if !ok || base.CharacterBaseType == protocol.CharacterBaseTypes_Collaboration {
				continue
			}
			keyLevel, ok := keyLevels[row.CharacterBaseMasterID]
			if !ok {
				continue
			}
			stage, ok := stagesByID[row.CurrentStageMasterID]
			if !ok || stage.CharacterMissionMasterId != row.CharacterMissionMasterID {
				continue
			}
			category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
			if !ok {
				continue
			}
			supportsSense := base.Id != 401
			if category.Level > keyLevel+1 {
				unlockedCount := 0
				hasFutureStage := false
				for _, candidate := range stagesByMission[row.CharacterMissionMasterID] {
					if !supportsSense && candidate.ExclusionNoSenseCharacter {
						continue
					}
					candidateCategory, ok := categories[candidate.CharacterMissionCategoryLevelMasterId]
					if !ok || candidateCategory.Level > keyLevel+1 {
						continue
					}
					unlockedCount++
					if candidate.StageOrder > row.RewardReceivedStageOrder {
						hasFutureStage = true
					}
				}
				if unlockedCount == 0 || hasFutureStage {
					continue
				}
			}
			if !category.StartDate.IsZero() && now.Before(masterJSTInstant(category.StartDate)) {
				continue
			}
			if !category.EndDate.IsZero() && !now.Before(masterJSTInstant(category.EndDate)) {
				continue
			}
			if !supportsSense && stage.ExclusionNoSenseCharacter {
				continue
			}
		}
		*objects = append(*objects, dataObjectUnion(96, &protocol.CharacterMission{
			Id:                       row.ProtocolObjectID,
			CharacterBaseMasterId:    row.CharacterBaseMasterID,
			CharacterMissionMasterId: row.CharacterMissionMasterID,
			CurrentStageMasterId:     row.CurrentStageMasterID,
			CurrentCount:             row.CurrentCount,
			ClearedStageOrder:        row.ClearedStageOrder,
			RewardReceivedStageOrder: row.RewardReceivedStageOrder,
			CompletedLevel:           row.CompletedLevel,
		}))
	}
	return nil
}

func (s *Service) appendLinkCharacters(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var rows []struct {
		CharacterBaseMasterID       int64  `gorm:"column:character_base_master_id"`
		LinkedCharacterBaseMasterID *int64 `gorm:"column:linked_character_base_master_id"`
		CompanyMasterID             int64  `gorm:"column:company_master_id"`
		RewardReceivedMaxRank       int32  `gorm:"column:reward_received_max_rank"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT character_base_master_id, linked_character_base_master_id,
		        company_master_id, reward_received_max_rank
		 FROM character_links WHERE user_id = ? ORDER BY character_base_master_id`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		*objects = append(*objects, dataObjectUnion(162, &protocol.LinkCharacter{
			Id:                          row.CharacterBaseMasterID,
			CharacterBaseMasterId:       row.CharacterBaseMasterID,
			CompanyMasterId:             row.CompanyMasterID,
			LinkedCharacterBaseMasterId: row.LinkedCharacterBaseMasterID,
			RewardReceivedMaxRank:       row.RewardReceivedMaxRank,
		}))
	}
	return nil
}
