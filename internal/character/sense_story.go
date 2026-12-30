package character

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Character Side Stories ///////////////////

type sideStoryRequirement struct {
	ItemMasterID int64
	Quantity     int64
	DisplayOrder int32
}

type sideStoryPlan struct {
	RequiredCharacterLevel int32
	Requirements           []sideStoryRequirement
}

// ReleaseSideStory executes the ReleaseSideStory flow.
func (s *Service) ReleaseSideStory(
	ctx context.Context,
	accountID, characterMasterID int64,
	order protocol.CharacterEpisodeOrder,
) (*Result[*protocol.BooleanResult], error) {
	if order != protocol.CharacterEpisodeOrder_First && order != protocol.CharacterEpisodeOrder_Second {
		return nil, reject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	plan, err := resolveSideStoryPlan(md, characterMasterID, order)
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByMasterID(ctx, tx, accountID, characterMasterID, true)
		if err != nil {
			return err
		}
		before := protocol.CharacterEpisodeOrder(character.ReleasedEpisodeOrder)
		if before >= order {
			updates, err := s.projectSideStoryUpdates(ctx, tx, md, character, plan.Requirements)
			if err != nil {
				return err
			}
			out = Result[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}
		var expected protocol.CharacterEpisodeOrder
		switch before {
		case protocol.CharacterEpisodeOrder_None:
			expected = protocol.CharacterEpisodeOrder_First
		case protocol.CharacterEpisodeOrder_First:
			expected = protocol.CharacterEpisodeOrder_Second
		default:
			return reject(400, "all_episodes_released")
		}
		if order != expected {
			return reject(400, "invalid_episode_sequence")
		}
		if character.Level < plan.RequiredCharacterLevel {
			return reject(400, "insufficient_character_level")
		}
		if order == protocol.CharacterEpisodeOrder_Second &&
			protocol.CharacterEpisodeOrder(character.ReadEpisodeOrder) < protocol.CharacterEpisodeOrder_First {
			return reject(400, "previous_episode_not_read")
		}
		required := map[int64]int64{}
		for _, req := range plan.Requirements {
			required[req.ItemMasterID] = req.Quantity
		}
		if _, err := s.ConsumeItemStacks(ctx, tx, accountID, required, nowMs, "insufficient_item"); err != nil {
			return err
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"released_episode_order": int32(order),
		}, nowMs); err != nil {
			return err
		}
		character.ReleasedEpisodeOrder = int32(order)
		updates, err := s.projectSideStoryUpdates(ctx, tx, md, character, plan.Requirements)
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

func resolveSideStoryPlan(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	order protocol.CharacterEpisodeOrder,
) (*sideStoryPlan, error) {
	character, ok := characterMaster(md, characterMasterID)
	if !ok {
		return nil, reject(404, "character_master_not_found")
	}
	if md.CharacterEpisodeMaster == nil {
		return nil, reject(404, "episode_master_not_found")
	}
	var episode *protocol.CharacterEpisodeMaster
	for _, row := range md.CharacterEpisodeMaster.All() {
		if row.CharacterMasterId == characterMasterID && row.EpisodeOrder == order {
			rowCopy := row
			episode = &rowCopy
			break
		}
	}
	if episode == nil || episode.EpisodeMasterId <= 0 || episode.RequiredCharacterLevel <= 0 {
		return nil, reject(404, "episode_master_not_found")
	}
	var groupID int64
	switch order {
	case protocol.CharacterEpisodeOrder_First:
		groupID = character.FirstEpisodeReleaseItemGroupId
	case protocol.CharacterEpisodeOrder_Second:
		groupID = character.SecondEpisodeReleaseItemGroupId
	default:
		return nil, reject(400, "invalid_order")
	}
	plan := &sideStoryPlan{
		RequiredCharacterLevel: episode.RequiredCharacterLevel,
		Requirements:           []sideStoryRequirement{},
	}
	if groupID <= 0 {
		return plan, nil
	}
	if md.CharacterEpisodeReleaseItemGroupMaster == nil {
		return nil, reject(500, "release_item_group_not_found")
	}
	group, ok := md.CharacterEpisodeReleaseItemGroupMaster.Find(groupID)
	if !ok {
		return nil, reject(500, "release_item_group_not_found")
	}
	rows := append([]*protocol.CharacterEpisodeReleaseItemMaster{}, group.Items...)
	if len(rows) == 0 {
		return nil, reject(500, "release_item_group_invalid")
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Order < rows[j].Order })
	type agg struct {
		quantity int64
		order    int32
	}
	quantities := map[int64]agg{}
	for _, row := range rows {
		if row == nil || row.ItemMasterId <= 0 || row.RequiredQuantity <= 0 {
			return nil, reject(500, "release_item_group_invalid")
		}
		current, exists := quantities[row.ItemMasterId]
		if !exists || row.Order < current.order {
			current.order = row.Order
		}
		current.quantity += int64(row.RequiredQuantity)
		quantities[row.ItemMasterId] = current
	}
	ids := make([]int64, 0, len(quantities))
	for id := range quantities {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if quantities[ids[i]].order == quantities[ids[j]].order {
			return ids[i] < ids[j]
		}
		return quantities[ids[i]].order < quantities[ids[j]].order
	})
	for _, id := range ids {
		plan.Requirements = append(plan.Requirements, sideStoryRequirement{
			ItemMasterID: id,
			Quantity:     quantities[id].quantity,
			DisplayOrder: quantities[id].order,
		})
	}
	return plan, nil
}

func (s *Service) projectSideStoryUpdates(
	ctx context.Context,
	tx *gorm.DB,
	md *protocol.MasterDatabase,
	character *characterRow,
	requirements []sideStoryRequirement,
) ([]protocol.IDataObjectUnion, error) {
	characterUpdate, err := s.projectCharacter(ctx, tx, character, false, md)
	if err != nil {
		return nil, err
	}
	updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
	for _, req := range requirements {
		stock, err := s.ReadItemStock(ctx, tx, character.UserID, req.ItemMasterID)
		if err != nil {
			return nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           req.ItemMasterID,
			ItemMasterId: req.ItemMasterID,
			Stock:        int32(stock),
		}})
	}
	return updates, nil
}

/////////////////// Sense Enhancement ///////////////////

type senseRequirement struct {
	ItemMasterID int64 `json:"ItemMasterId"`
	Quantity     int64 `json:"RequiredQuantity"`
}

func senseMaxLevel(senseType protocol.SenseTypes) (int32, error) {
	switch senseType {
	case protocol.SenseTypes_Support,
		protocol.SenseTypes_Control,
		protocol.SenseTypes_Amplification,
		protocol.SenseTypes_Special,
		protocol.SenseTypes_Alternative:
		return 5, nil
	default:
		return 0, reject(400, "unsupported_sense_type")
	}
}

func (s *Service) resolveSenseRequirements(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	priority protocol.SenseFirePriority,
	currentLevel, levelTo int32,
) ([]senseRequirement, error) {
	character, ok := characterMaster(md, characterMasterID)
	if !ok {
		return nil, reject(400, "character_master_not_found")
	}
	var senseMasterID int64
	switch priority {
	case protocol.SenseFirePriority_Primary:
		if character.SenseMasterId <= 0 {
			return nil, reject(400, "invalid_priority")
		}
		senseMasterID = character.SenseMasterId
	case protocol.SenseFirePriority_Secondary:
		if character.SecondarySenseMasterId == nil || *character.SecondarySenseMasterId <= 0 {
			return nil, reject(400, "secondary_sense_not_available")
		}
		senseMasterID = *character.SecondarySenseMasterId
	default:
		return nil, reject(400, "invalid_priority")
	}
	if md.SenseMaster == nil {
		return nil, reject(400, "sense_master_not_found")
	}
	sense, ok := md.SenseMaster.Find(senseMasterID)
	if !ok {
		return nil, reject(400, "sense_master_not_found")
	}
	maxLevel, err := senseMaxLevel(sense.Type)
	if err != nil {
		return nil, err
	}
	if levelTo > maxLevel {
		return nil, reject(400, "max_level")
	}
	if character.SenseEnhanceItemGroupMasterId <= 0 || md.CharacterSenseEnhanceItemGroupMaster == nil {
		return nil, reject(400, "master_group_not_found")
	}
	group, ok := md.CharacterSenseEnhanceItemGroupMaster.Find(character.SenseEnhanceItemGroupMasterId)
	if !ok {
		return nil, reject(400, "master_group_not_found")
	}
	rows := make([]*protocol.CharacterSenseEnhanceItemMaster, 0)
	for _, row := range group.Items {
		if row != nil && row.CurrentLevel >= currentLevel && row.CurrentLevel < levelTo {
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CurrentLevel < rows[j].CurrentLevel })
	configured := make([]int32, 0, len(rows))
	lastConfigured := int32(-1)
	for _, row := range rows {
		if row.CurrentLevel == lastConfigured {
			continue
		}
		configured = append(configured, row.CurrentLevel)
		lastConfigured = row.CurrentLevel
	}
	expected := make([]int32, 0, levelTo-currentLevel)
	for level := currentLevel; level < levelTo; level++ {
		expected = append(expected, level)
	}
	if len(configured) != len(expected) {
		return nil, reject(400, "master_gap")
	}
	for i := range configured {
		if configured[i] != expected[i] {
			return nil, reject(400, "master_gap")
		}
	}
	quantities := map[int64]int64{}
	for _, row := range rows {
		if row.ItemMasterId <= 0 || row.RequiredQuantity <= 0 {
			return nil, reject(400, "master_invalid")
		}
		quantities[row.ItemMasterId] += int64(row.RequiredQuantity)
	}
	ids := make([]int64, 0, len(quantities))
	for id := range quantities {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]senseRequirement, 0, len(ids))
	for _, id := range ids {
		out = append(out, senseRequirement{ItemMasterID: id, Quantity: quantities[id]})
	}
	return out, nil
}

// EnhanceSenseLevel executes the EnhanceSenseLevel flow.
func (s *Service) EnhanceSenseLevel(
	ctx context.Context,
	accountID, characterID int64,
	levelTo int32,
	priority protocol.SenseFirePriority,
) (*Result[*protocol.BooleanResult], error) {
	if levelTo <= 0 || (priority != protocol.SenseFirePriority_Primary &&
		priority != protocol.SenseFirePriority_Secondary) {
		return nil, reject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		master, ok := characterMaster(md, character.CharacterMasterID)
		if !ok {
			return reject(400, "character_master_not_found")
		}
		var currentLevel int32
		if priority == protocol.SenseFirePriority_Primary {
			currentLevel = character.SenseLevel
			if currentLevel < 1 {
				currentLevel = 1
			}
		} else {
			if master.SecondarySenseMasterId == nil || *master.SecondarySenseMasterId <= 0 {
				return reject(400, "secondary_sense_not_available")
			}
			currentLevel = character.SecondarySenseLevel
			if currentLevel < 1 {
				currentLevel = 1
			}
		}
		if levelTo < currentLevel {
			return reject(400, "invalid_target")
		}
		requirements, err := s.resolveSenseRequirements(
			md, character.CharacterMasterID, priority, currentLevel, levelTo,
		)
		if err != nil {
			return err
		}
		if levelTo == currentLevel {
			replay, err := s.readSenseReplayRequirements(ctx, tx, accountID, characterID, priority, levelTo)
			if err != nil {
				return err
			}
			requirements = replay
		}
		normalizedPrimary := character.SenseLevel
		if normalizedPrimary < 1 {
			normalizedPrimary = 1
		}
		normalizedSecondary := int32(0)
		if master.SecondarySenseMasterId != nil && *master.SecondarySenseMasterId > 0 {
			normalizedSecondary = character.SecondarySenseLevel
			if normalizedSecondary < 1 {
				normalizedSecondary = 1
			}
		}
		changed := levelTo != currentLevel
		if changed {
			required := map[int64]int64{}
			for _, req := range requirements {
				required[req.ItemMasterID] = req.Quantity
			}
			if _, err := s.ConsumeItemStacks(ctx, tx, accountID, required, nowMs, "insufficient_item"); err != nil {
				return err
			}
			fields := map[string]any{
				"sense_level":           normalizedPrimary,
				"secondary_sense_level": normalizedSecondary,
			}
			if priority == protocol.SenseFirePriority_Primary {
				normalizedPrimary = levelTo
				fields["sense_level"] = levelTo
			} else {
				normalizedSecondary = levelTo
				fields["secondary_sense_level"] = levelTo
			}
			if err := s.updateCharacterFields(ctx, tx, character, fields, nowMs); err != nil {
				return err
			}
			character.SenseLevel = normalizedPrimary
			character.SecondarySenseLevel = normalizedSecondary
			raw, err := json.Marshal(requirements)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO character_sense_enhance_operations (
					user_id, character_id, priority, level_from, level_to,
					consumed_items_json, created_at
				) VALUES (?, ?, ?, ?, ?, ?::jsonb, ?)
				ON CONFLICT (user_id, character_id, priority, level_from, level_to)
				DO UPDATE SET consumed_items_json = EXCLUDED.consumed_items_json,
				              created_at = EXCLUDED.created_at
			`, accountID, characterID, int32(priority), currentLevel, levelTo, string(raw), nowMs).Error; err != nil {
				return err
			}
		} else {
			if character.SenseLevel != normalizedPrimary || character.SecondarySenseLevel != normalizedSecondary {
				if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
					"sense_level":           normalizedPrimary,
					"secondary_sense_level": normalizedSecondary,
				}, nowMs); err != nil {
					return err
				}
				character.SenseLevel = normalizedPrimary
				character.SecondarySenseLevel = normalizedSecondary
			}
		}
		characterUpdate, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
		for _, req := range requirements {
			stock, err := s.ReadItemStock(ctx, tx, accountID, req.ItemMasterID)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
				Id:           req.ItemMasterID,
				ItemMasterId: req.ItemMasterID,
				Stock:        int32(stock),
			}})
		}
		if changed {
			missionUpdates, err := s.ReconcileMissions(
				ctx, tx, accountID, []int64{character.CharacterBaseMasterID}, nowMs,
			)
			if err != nil {
				return err
			}
			updates = append(updates, missionUpdates...)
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

func (s *Service) readSenseReplayRequirements(
	ctx context.Context,
	tx *gorm.DB,
	userID, characterID int64,
	priority protocol.SenseFirePriority,
	levelTo int32,
) ([]senseRequirement, error) {
	var raw string
	err := tx.WithContext(ctx).Table("character_sense_enhance_operations").
		Select("consumed_items_json::text").
		Where("user_id = ? AND character_id = ? AND priority = ? AND level_to = ?",
			userID, characterID, int32(priority), levelTo).
		Order("created_at DESC").Limit(1).Take(&raw).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return []senseRequirement{}, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return []senseRequirement{}, nil
	}
	var out []senseRequirement
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Character preferences and bases ---
