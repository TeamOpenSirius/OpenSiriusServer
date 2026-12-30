package party

import (
	"context"
	"math"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Character Piece Exchange ///////////////////

// ExchangeCharacterPiece converts character pieces into Dugong item 140000.
func (s *Service) ExchangeCharacterPiece(
	ctx context.Context,
	accountID int64,
	itemMasterIDs []int64,
	requestID string,
) (*PartyInboxResult[*protocol.ReceivedThing], error) {
	if len(itemMasterIDs) == 0 || len(itemMasterIDs) > 100 {
		return nil, reject("invalid_item_count", 400)
	}
	seen := map[int64]bool{}
	for _, id := range itemMasterIDs {
		if id <= 0 {
			return nil, reject("invalid_item_master_id", 400)
		}
		if seen[id] {
			return nil, reject("duplicate_item_master_id", 400)
		}
		seen[id] = true
	}
	const rewardItemID int64 = 140000
	md := s.masterDB()
	if md == nil || md.ItemMaster == nil {
		return nil, reject("reward_item_master_not_found", 400)
	}
	if _, ok := md.ItemMaster.Find(rewardItemID); !ok {
		return nil, reject("reward_item_master_not_found", 400)
	}
	type plan struct {
		itemMasterID      int64
		characterMasterID int64
		requiredAmount    int64
	}
	plans := make([]plan, 0, len(itemMasterIDs))
	if md.CharacterPieceMaster == nil {
		return nil, reject("character_piece_master_not_found", 400)
	}
	for _, itemID := range itemMasterIDs {
		master, ok := md.CharacterPieceMaster.Find(itemID)
		if !ok || master.ItemMasterId <= 0 {
			return nil, reject("character_piece_master_not_found", 400)
		}
		if master.CharacterMasterId <= 0 || master.DugongRequiredAmount <= 0 {
			return nil, reject("invalid_character_piece_master", 400)
		}
		plans = append(plans, plan{
			itemMasterID:      itemID,
			characterMasterID: master.CharacterMasterId,
			requiredAmount:    int64(master.DugongRequiredAmount),
		})
	}
	operationID := piOperationID("item.character-piece-exchange", accountID, requestID)
	if strings.TrimSpace(requestID) != "" && operationID == "" {
		return nil, reject("invalid_request_id", 400)
	}

	var out PartyInboxResult[*protocol.ReceivedThing]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		if operationID != "" {
			var replayQuantity int64
			_ = tx.WithContext(ctx).Raw(`
				SELECT COALESCE(SUM(e.quantity_delta), 0)
				FROM asset_transaction_entries e
				JOIN asset_transactions t ON t.id = e.transaction_id
				WHERE t.operation_id = ? AND t.user_id = ? AND t.related_entity_type = ?
				  AND e.resource_type = ? AND e.resource_master_id = ? AND e.quantity_delta > 0`,
				operationID,
				accountID,
				"CharacterPieceExchange",
				int32(protocol.ThingTypes_Item),
				rewardItemID,
			).Scan(&replayQuantity).Error
			if replayQuantity > 0 {
				ids := make([]int64, 0, len(plans)+1)
				for _, conversionPlan := range plans {
					ids = append(ids, conversionPlan.itemMasterID)
				}
				ids = append(ids, rewardItemID)
				updates, err := s.readItemUpdates(ctx, tx, accountID, ids)
				if err != nil {
					return err
				}
				out = PartyInboxResult[*protocol.ReceivedThing]{
					Payload: receivedThing(
						protocol.ThingTypes_Item,
						rewardItemID,
						replayQuantity,
					),
					Updates: updates,
				}
				return nil
			}
		}

		characterMasterIDs := make([]int64, 0, len(plans))
		for _, conversionPlan := range plans {
			characterMasterIDs = append(
				characterMasterIDs,
				conversionPlan.characterMasterID,
			)
		}
		talentStages := map[int64]int32{}
		var talentRows []struct {
			CharacterMasterID int64 `gorm:"column:character_master_id"`
			TalentStage       int32 `gorm:"column:talent_stage"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT character_master_id, MAX(talent_stage)::integer AS talent_stage
			FROM character_instances WHERE user_id = ? AND character_master_id IN ?
			GROUP BY character_master_id`,
			accountID,
			characterMasterIDs,
		).Scan(&talentRows).Error; err != nil {
			return err
		}
		for _, row := range talentRows {
			talentStages[row.CharacterMasterID] = row.TalentStage
		}
		for _, conversionPlan := range plans {
			stage, ok := talentStages[conversionPlan.characterMasterID]
			if !ok {
				return reject("character_not_owned", 400)
			}
			if stage < 5 {
				return reject("talent_stage_too_low", 400)
			}
		}

		itemIDs := make([]int64, 0, len(plans)+1)
		for _, conversionPlan := range plans {
			itemIDs = append(itemIDs, conversionPlan.itemMasterID)
		}
		itemIDs = append(itemIDs, rewardItemID)
		stocks := map[int64]int64{}
		var rows []struct {
			ItemMasterID int64 `gorm:"column:item_master_id"`
			Quantity     int64 `gorm:"column:quantity"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id IN ? FOR UPDATE`,
			accountID,
			itemTypeThing,
			itemIDs,
		).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			stocks[row.ItemMasterID] = row.Quantity
		}
		type deduction struct{ itemID, quantity int64 }
		var deductions []deduction
		totalConsumed, totalConverted := int64(0), int64(0)
		for _, conversionPlan := range plans {
			convertCount := stocks[conversionPlan.itemMasterID] / conversionPlan.requiredAmount
			if convertCount <= 0 {
				return reject("insufficient_character_piece", 400)
			}
			consume := convertCount * conversionPlan.requiredAmount
			deductions = append(deductions, deduction{
				itemID:   conversionPlan.itemMasterID,
				quantity: consume,
			})
			totalConsumed += consume
			totalConverted += convertCount
		}
		if totalConverted <= 0 || totalConverted > math.MaxInt32 {
			return reject("reward_quantity_overflow", 400)
		}
		for _, item := range deductions {
			stocks[item.itemID] -= item.quantity
			if err := tx.WithContext(ctx).Exec(`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
				stocks[item.itemID],
				now,
				accountID,
				itemTypeThing,
				item.itemID,
			).Error; err != nil {
				return err
			}
		}
		stocks[rewardItemID] += totalConverted
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, acquired_at, updated_at, revision, protocol_object_id)
			VALUES (?, ?, ?, ?, ?, ?, 1, 0)
			ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
				quantity = EXCLUDED.quantity, updated_at = EXCLUDED.updated_at, revision = asset_item_stacks.revision + 1`,
			accountID,
			itemTypeThing,
			rewardItemID,
			stocks[rewardItemID],
			now,
			now,
		).Error; err != nil {
			return err
		}
		entries := make([]assetTxEntry, 0, len(deductions)+1)
		for _, item := range deductions {
			entries = append(entries, assetTxEntry{
				ResourceType:     protocol.ThingTypes_Item,
				ResourceMasterID: item.itemID,
				QuantityDelta:    -item.quantity,
				BalanceAfter:     stocks[item.itemID],
			})
		}
		entries = append(entries, assetTxEntry{
			ResourceType:     protocol.ThingTypes_Item,
			ResourceMasterID: rewardItemID,
			QuantityDelta:    totalConverted,
			BalanceAfter:     stocks[rewardItemID],
		})
		if err := s.addAssetTransaction(
			ctx,
			tx,
			accountID,
			operationID,
			16,
			"CharacterPieceExchange",
			map[string]any{
				"requestedItemMasterIds": itemMasterIDs,
				"totalConsumed":          totalConsumed,
				"rewardQuantity":         totalConverted,
			},
			entries,
		); err != nil {
			return err
		}
		updates, err := s.readItemUpdates(ctx, tx, accountID, itemIDs)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.ReceivedThing]{
			Payload: receivedThing(
				protocol.ThingTypes_Item,
				rewardItemID,
				totalConverted,
			),
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// readItemUpdates reads item stock projections.
func (s *Service) readItemUpdates(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	itemMasterIDs []int64,
) ([]protocol.IDataObjectUnion, error) {
	ids := uniqueInt64(itemMasterIDs)
	stocks := map[int64]int64{}
	if len(ids) > 0 {
		var rows []struct {
			ItemMasterID int64 `gorm:"column:item_master_id"`
			Quantity     int64 `gorm:"column:quantity"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id IN ?`,
			accountID,
			itemTypeThing,
			ids,
		).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			stocks[row.ItemMasterID] = row.Quantity
		}
	}
	out := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, id := range ids {
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           id,
			ItemMasterId: id,
			Stock:        int32(stocks[id]),
		}})
	}
	return out, nil
}
