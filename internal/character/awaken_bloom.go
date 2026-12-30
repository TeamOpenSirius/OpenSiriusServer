package character

import (
	"context"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Character Awakening ///////////////////

type awakeningRequirement struct {
	ItemMasterID int64
	Quantity     int64
}

// AwakenCharacter executes the AwakenCharacter flow.
func (s *Service) AwakenCharacter(
	ctx context.Context,
	accountID, characterID int64,
) (*Result[*protocol.BooleanResult], error) {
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
		if character.AwakeningLevel < 0 || character.AwakeningLevel > 1 {
			return reject(500, "invalid_awakening_phase")
		}
		requirements, err := awakeningRequirements(md, character.CharacterMasterID, character.AwakeningLevel)
		if err != nil {
			return err
		}
		if character.AwakeningLevel == 1 {
			replayRequirements, err := awakeningRequirements(md, character.CharacterMasterID, 0)
			if err != nil {
				return err
			}
			updates, err := s.projectAwakeningReplay(ctx, tx, md, character, replayRequirements)
			if err != nil {
				return err
			}
			out = Result[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}
		if character.Level < 25 {
			return reject(400, "level_too_low")
		}
		required := map[int64]int64{}
		for _, req := range requirements {
			required[req.ItemMasterID] = req.Quantity
		}
		itemUpdates, err := s.ConsumeItemStacks(ctx, tx, accountID, required, nowMs, "insufficient_item")
		if err != nil {
			return err
		}
		supports := supportsAwakenedCard(md, character.CharacterMasterID)
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"awakening_level":          int32(1),
			"display_awakening_status": supports,
		}, nowMs); err != nil {
			return err
		}
		character.AwakeningLevel = 1
		character.DisplayAwakeningStatus = supports
		characterUpdate, err := s.projectCharacter(ctx, tx, character, true, md)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
		updates = append(updates, itemUpdates...)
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

func (s *Service) projectAwakeningReplay(
	ctx context.Context,
	tx *gorm.DB,
	md *protocol.MasterDatabase,
	character *characterRow,
	requirements []awakeningRequirement,
) ([]protocol.IDataObjectUnion, error) {
	characterUpdate, err := s.projectCharacter(ctx, tx, character, true, md)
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

func awakeningRequirements(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	phase int32,
) ([]awakeningRequirement, error) {
	master, ok := characterMaster(md, characterMasterID)
	if !ok {
		return nil, reject(500, "character_master_missing")
	}
	if master.CharacterAwakeningItemGroupMasterId == nil || *master.CharacterAwakeningItemGroupMasterId <= 0 {
		return nil, reject(400, "awakening_not_supported")
	}
	if md.CharacterAwakeningItemGroupMaster == nil {
		return nil, reject(500, "awakening_group_missing")
	}
	group, ok := md.CharacterAwakeningItemGroupMaster.Find(*master.CharacterAwakeningItemGroupMasterId)
	if !ok {
		return nil, reject(500, "awakening_group_missing")
	}
	validItems := map[int64]struct{}{}
	if md.ItemMaster != nil {
		for _, item := range md.ItemMaster.All() {
			if item.Id > 0 {
				validItems[item.Id] = struct{}{}
			}
		}
	}
	rows := make([]*protocol.CharacterAwakeningItemMaster, 0)
	for _, item := range group.Items {
		if item != nil && item.AwakeningPhase == phase {
			rows = append(rows, item)
		}
	}
	if len(rows) == 0 {
		return nil, reject(500, "awakening_items_missing")
	}
	quantities := map[int64]int64{}
	for _, row := range rows {
		if row.ItemMasterId <= 0 || row.RequiredQuantity <= 0 {
			return nil, reject(500, "awakening_item_invalid")
		}
		if _, ok := validItems[row.ItemMasterId]; !ok {
			return nil, reject(500, "awakening_item_invalid")
		}
		quantities[row.ItemMasterId] += int64(row.RequiredQuantity)
	}
	ids := make([]int64, 0, len(quantities))
	for id := range quantities {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]awakeningRequirement, 0, len(ids))
	for _, id := range ids {
		out = append(out, awakeningRequirement{ItemMasterID: id, Quantity: quantities[id]})
	}
	return out, nil
}

// SwitchDisplayAwakeningStatus executes the SwitchDisplayAwakeningStatus flow.
func (s *Service) SwitchDisplayAwakeningStatus(
	ctx context.Context,
	accountID, characterID int64,
) (*Result[*protocol.BooleanResult], error) {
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
		if !supportsAwakenedCard(md, character.CharacterMasterID) || character.AwakeningLevel < 1 {
			return reject(400, "awakening_not_supported")
		}
		next := !character.DisplayAwakeningStatus
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"display_awakening_status": next,
		}, nowMs); err != nil {
			return err
		}
		character.DisplayAwakeningStatus = next
		update, err := s.projectCharacter(ctx, tx, character, true, md)
		if err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: update}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

/////////////////// Talent Bloom ///////////////////

type bloomStage struct {
	Stage                int32
	Type                 protocol.TalentBloomItemTypes
	RequiredPieceAmount  int32
	GenericBloomItemID   *int64
	RequiredItemMasterID *int64
	RequiredItemAmount   int32
}

type bloomPlan struct {
	CharacterMasterID  int64
	CharacterBaseID    int64
	ForbidGenericItems bool
	IsPairActor        bool
	Stages             []bloomStage
	Rewards            []*protocol.CharacterBloomRewardMaster
}

func (s *Service) resolveBloomPlan(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	currentStage, stageTo int32,
	nowMs int64,
) (*bloomPlan, error) {
	character, ok := characterMaster(md, characterMasterID)
	if !ok {
		return nil, reject(400, "character_master_missing")
	}
	if character.Id <= 0 || character.CharacterBaseMasterId <= 0 || character.Rarity == 0 {
		return nil, reject(400, "character_master_invalid")
	}
	rowsByStage := map[int32]*protocol.CharacterBloomItemMaster{}
	if md.CharacterBloomItemMaster != nil {
		for _, row := range md.CharacterBloomItemMaster.All() {
			if row.Rarity != character.Rarity || row.CurrentStage < 0 {
				continue
			}
			if _, exists := rowsByStage[row.CurrentStage]; !exists {
				rowCopy := row
				rowsByStage[row.CurrentStage] = &rowCopy
			}
		}
	}
	actualMax := int32(0)
	for stage := range rowsByStage {
		if stage+1 > actualMax {
			actualMax = stage + 1
		}
	}
	releasedMax := int32(5)
	now := timeUnixMilli(nowMs)
	if character.MaxTalentStageReleaseDate != nil &&
		!now.Before(*character.MaxTalentStageReleaseDate) {
		releasedMax = character.MaxTalentStage
	}
	maxStage := actualMax
	if releasedMax < maxStage {
		maxStage = releasedMax
	}
	if stageTo <= 0 || stageTo > maxStage {
		return nil, reject(400, "max_stage")
	}
	stages := make([]bloomStage, 0, stageTo-currentStage)
	for stage := currentStage; stage < stageTo; stage++ {
		row, ok := rowsByStage[stage]
		if !ok || row.RequiredPieceAmount < 0 {
			return nil, reject(400, "master_gap")
		}
		stages = append(stages, bloomStage{
			Stage:                stage,
			Type:                 row.TalentBloomItemType,
			RequiredPieceAmount:  row.RequiredPieceAmount,
			GenericBloomItemID:   row.GenericBloomItemMasterId,
			RequiredItemMasterID: row.RequiredItemMasterId,
			RequiredItemAmount:   int32Value(row.RequiredItemAmount),
		})
	}
	rewards := make([]*protocol.CharacterBloomRewardMaster, 0)
	if character.BloomBonusGroupMasterId > 0 {
		if md.CharacterBloomBonusGroupMaster == nil {
			return nil, reject(400, "reward_master_missing")
		}
		group, ok := md.CharacterBloomBonusGroupMaster.Find(character.BloomBonusGroupMasterId)
		if !ok {
			return nil, reject(400, "reward_master_missing")
		}
		for _, row := range group.BloomRewards {
			if row == nil || row.Phase <= currentStage || row.Phase > stageTo {
				continue
			}
			if row.ThingId <= 0 || row.ThingQuantity <= 0 {
				return nil, reject(400, "reward_master_invalid")
			}
			rewards = append(rewards, row)
		}
		sort.SliceStable(rewards, func(i, j int) bool { return rewards[i].Phase < rewards[j].Phase })
	}
	return &bloomPlan{
		CharacterMasterID:  character.Id,
		CharacterBaseID:    character.CharacterBaseMasterId,
		ForbidGenericItems: character.ForbidGenericItemBloom,
		IsPairActor:        character.SecondaryCharacterBaseMasterId != nil && *character.SecondaryCharacterBaseMasterId > 0,
		Stages:             stages,
		Rewards:            rewards,
	}, nil
}

func timeUnixMilli(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}

func int32Value(v *int32) int32 {
	if v == nil {
		return 0
	}
	return *v
}

// BloomTalent executes the BloomTalent flow.
func (s *Service) BloomTalent(
	ctx context.Context,
	accountID, characterID int64,
	stageTo int32,
) (*Result[*protocol.BooleanResult], error) {
	if stageTo <= 0 {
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
		if character.TalentStage > stageTo {
			return reject(400, "stage_not_forward")
		}
		if character.TalentStage == stageTo {
			update, err := s.projectCharacter(ctx, tx, character, false, md)
			if err != nil {
				return err
			}
			out = Result[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: []protocol.IDataObjectUnion{{Value: update}},
			}
			return nil
		}
		plan, err := s.resolveBloomPlan(md, character.CharacterMasterID, character.TalentStage, stageTo, nowMs)
		if err != nil {
			return err
		}
		allStockIDs := make([]int64, 0)
		if md.CharacterPieceMaster != nil {
			for _, row := range md.CharacterPieceMaster.All() {
				if row.ItemMasterId > 0 {
					allStockIDs = append(allStockIDs, row.ItemMasterId)
				}
			}
		}
		if md.CharacterBaseBloomGenericItemMaster != nil {
			for _, row := range md.CharacterBaseBloomGenericItemMaster.All() {
				if row.ItemMasterId > 0 {
					allStockIDs = append(allStockIDs, row.ItemMasterId)
				}
			}
		}
		for _, stage := range plan.Stages {
			if stage.GenericBloomItemID != nil && *stage.GenericBloomItemID > 0 {
				allStockIDs = append(allStockIDs, *stage.GenericBloomItemID)
			}
			if stage.RequiredItemMasterID != nil && *stage.RequiredItemMasterID > 0 {
				allStockIDs = append(allStockIDs, *stage.RequiredItemMasterID)
			}
		}
		stocks, err := s.lockItemStacks(ctx, tx, accountID, allStockIDs)
		if err != nil {
			return err
		}
		deductions := map[int64]int64{}
		byType := map[protocol.TalentBloomItemTypes][]bloomStage{}
		for _, stage := range plan.Stages {
			byType[stage.Type] = append(byType[stage.Type], stage)
		}
		for itemType, group := range byType {
			requiredPieces := int64(0)
			for _, stage := range group {
				requiredPieces += int64(stage.RequiredPieceAmount)
			}
			if plan.IsPairActor && itemType == protocol.TalentBloomItemTypes_ActorPiece {
				requiredPieces *= 2
			}
			var specificID, baseID, globalID int64
			if md.CharacterPieceMaster != nil {
				for _, row := range md.CharacterPieceMaster.All() {
					if row.CharacterMasterId == plan.CharacterMasterID &&
						row.TalentBloomItemType == itemType && row.ItemMasterId > 0 {
						specificID = row.ItemMasterId
						break
					}
				}
			}
			if md.CharacterBaseBloomGenericItemMaster != nil {
				for _, row := range md.CharacterBaseBloomGenericItemMaster.All() {
					if row.CharacterBaseMasterId == plan.CharacterBaseID &&
						row.TalentBloomItemType == itemType && row.ItemMasterId > 0 {
						baseID = row.ItemMasterId
						break
					}
				}
			}
			globalSet := map[int64]struct{}{}
			for _, stage := range group {
				if stage.GenericBloomItemID != nil && *stage.GenericBloomItemID > 0 {
					globalSet[*stage.GenericBloomItemID] = struct{}{}
				}
			}
			if len(globalSet) > 1 {
				return reject(400, "master_gap")
			}
			for id := range globalSet {
				globalID = id
			}
			local := map[int64]int64{}
			remaining := requiredPieces
			consume := func(itemID int64) {
				if remaining <= 0 || itemID <= 0 {
					return
				}
				available := stocks[itemID] - local[itemID]
				if available <= 0 {
					return
				}
				if available > remaining {
					available = remaining
				}
				local[itemID] += available
				remaining -= available
			}
			consume(specificID)
			if !plan.ForbidGenericItems {
				consume(baseID)
				consume(globalID)
			}
			if remaining != 0 {
				return reject(400, "insufficient_piece")
			}
			for id, qty := range local {
				deductions[id] += qty
			}
			requiredExtra := map[int64]int64{}
			for _, stage := range group {
				if stage.RequiredItemMasterID != nil && *stage.RequiredItemMasterID > 0 && stage.RequiredItemAmount > 0 {
					requiredExtra[*stage.RequiredItemMasterID] += int64(stage.RequiredItemAmount)
				}
			}
			multiplier := int64(1)
			if plan.IsPairActor {
				multiplier = 2
			}
			for id, qty := range requiredExtra {
				deductions[id] += qty * multiplier
			}
		}
		for id, qty := range deductions {
			if stocks[id] < qty {
				return reject(400, "insufficient_piece")
			}
		}
		deductionUpdates := make([]protocol.IDataObjectUnion, 0, len(deductions))
		deductionIDs := make([]int64, 0, len(deductions))
		for id := range deductions {
			deductionIDs = append(deductionIDs, id)
		}
		sort.Slice(deductionIDs, func(i, j int) bool { return deductionIDs[i] < deductionIDs[j] })
		for _, id := range deductionIDs {
			stock := stocks[id] - deductions[id]
			if err := tx.WithContext(ctx).Table("asset_item_stacks").
				Where("user_id = ? AND item_type = ? AND item_master_id = ?",
					accountID, int32(protocol.ThingTypes_Item), id).
				Updates(map[string]any{
					"quantity":   stock,
					"updated_at": nowMs,
					"revision":   gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			deductionUpdates = append(deductionUpdates, protocol.IDataObjectUnion{Value: &protocol.Item{
				Id:           id,
				ItemMasterId: id,
				Stock:        int32(stock),
			}})
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"talent_stage": stageTo,
		}, nowMs); err != nil {
			return err
		}
		character.TalentStage = stageTo
		characterUpdate, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		grants := make([]ThingGrant, 0, len(plan.Rewards))
		for _, reward := range plan.Rewards {
			grants = append(grants, ThingGrant{
				Type:     reward.ThingType,
				MasterID: reward.ThingId,
				Quantity: int64(reward.ThingQuantity),
			})
		}
		rewardUpdates, _, err := s.GrantThings(ctx, tx, accountID, md, grants, nowMs)
		if err != nil {
			return err
		}
		missionUpdates, err := s.ReconcileMissions(
			ctx, tx, accountID, []int64{character.CharacterBaseMasterID}, nowMs,
		)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
		updates = append(updates, deductionUpdates...)
		updates = append(updates, rewardUpdates...)
		updates = append(updates, missionUpdates...)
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
