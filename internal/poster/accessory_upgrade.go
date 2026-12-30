package poster

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Accessory Level Up Plan and Execution ///////////////////

type accessoryLevelPlan struct {
	LevelFrom        int32
	LevelTo          int32
	RequiredCoin     int64
	Items            map[int64]int64
	AllItemMasterIDs []int64
}

func (s *Service) resolveAccessoryLevelPlan(
	md *protocol.MasterDatabase,
	accessoryMasterID int64,
	levelFrom, levelTo int32,
) (*accessoryLevelPlan, error) {
	if md == nil || md.AccessoryMaster == nil {
		return nil, reject(400, "accessory_master_missing")
	}
	master, ok := md.AccessoryMaster.Find(accessoryMasterID)
	if !ok {
		return nil, reject(400, "accessory_master_missing")
	}
	if master.AccessoryLevelPatternGroupId <= 0 || md.AccessoryLevelPatternGroupMaster == nil {
		return nil, reject(400, "level_group_missing")
	}
	group, ok := md.AccessoryLevelPatternGroupMaster.Find(master.AccessoryLevelPatternGroupId)
	if !ok {
		return nil, reject(400, "level_group_missing")
	}
	patternsByLevel := map[int32]*protocol.AccessoryLevelPatternMaster{}
	maxPatternLevel := int32(0)
	for _, pattern := range group.Patterns {
		if pattern == nil {
			continue
		}
		if _, exists := patternsByLevel[pattern.Level]; exists {
			return nil, reject(400, "level_pattern_invalid")
		}
		patternsByLevel[pattern.Level] = pattern
		if pattern.Level > maxPatternLevel {
			maxPatternLevel = pattern.Level
		}
	}
	if len(patternsByLevel) == 0 {
		return nil, reject(400, "level_pattern_missing")
	}
	if levelTo > maxPatternLevel+1 {
		return nil, reject(400, "max_level")
	}
	plan := &accessoryLevelPlan{
		LevelFrom: levelFrom,
		LevelTo:   levelTo,
		Items:     map[int64]int64{},
	}
	if levelTo <= levelFrom {
		plan.AllItemMasterIDs = []int64{}
		return plan, nil
	}
	validItems := map[int64]struct{}{}
	if md.ItemMaster != nil {
		for _, item := range md.ItemMaster.All() {
			if item.Id > 0 {
				validItems[item.Id] = struct{}{}
			}
		}
	}
	for level := levelFrom; level < levelTo; level++ {
		pattern := patternsByLevel[level]
		if pattern == nil {
			return nil, reject(400, "level_pattern_missing")
		}
		if pattern.RequiredCoin < 0 {
			return nil, reject(400, "level_pattern_invalid")
		}
		plan.RequiredCoin += int64(pattern.RequiredCoin)
		for _, item := range pattern.Items {
			if item == nil || item.ItemMasterId <= 0 || item.Quantity <= 0 {
				return nil, reject(400, "level_item_invalid")
			}
			if _, ok := validItems[item.ItemMasterId]; !ok {
				return nil, reject(400, "level_item_invalid")
			}
			if err := mergeItemCosts(
				plan.Items, item.ItemMasterId, int64(item.Quantity),
			); err != nil {
				return nil, err
			}
		}
	}
	plan.AllItemMasterIDs = make([]int64, 0, len(plan.Items))
	for id := range plan.Items {
		plan.AllItemMasterIDs = append(plan.AllItemMasterIDs, id)
	}
	sort.Slice(plan.AllItemMasterIDs, func(i, j int) bool {
		return plan.AllItemMasterIDs[i] < plan.AllItemMasterIDs[j]
	})
	return plan, nil
}

// LevelUpAccessory executes the LevelUpAccessory domain flow.
func (s *Service) LevelUpAccessory(
	ctx context.Context,
	accountID, accessoryID int64,
	levelTo int32,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || accessoryID <= 0 || levelTo <= 0 {
		return nil, reject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		accessory, err := s.findAccessoryByID(ctx, tx, accountID, accessoryID, true)
		if err != nil {
			return err
		}
		plan, err := s.resolveAccessoryLevelPlan(
			md, accessory.AccessoryMasterID, accessory.Level, levelTo,
		)
		if err != nil {
			return err
		}
		if levelTo < accessory.Level {
			return reject(400, "level_not_forward")
		}
		if levelTo == accessory.Level {
			accessoryUpdate, err := s.projectAccessory(ctx, tx, accessory, md)
			if err != nil {
				return err
			}
			currency, err := s.readCurrencyUpdate(ctx, tx, accountID)
			if err != nil {
				return err
			}
			out = Result[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: []protocol.IDataObjectUnion{
					{Value: accessoryUpdate},
					{Value: currency},
				},
			}
			return nil
		}
		var wallet *walletRow
		if plan.RequiredCoin > 0 {
			wallet, err = s.deductFreeWallet(
				ctx, tx, accountID, currencyTypeCoin, plan.RequiredCoin, nowMs, "insufficient_coin",
			)
			if err != nil {
				return err
			}
		}
		if _, err := s.chars.ConsumeItemStacks(
			ctx, tx, accountID, plan.Items, nowMs, "insufficient_item",
		); err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Table("accessory_instances").
			Where("id = ?", accessory.ID).
			Updates(map[string]any{
				"level":      levelTo,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		accessory.Level = levelTo
		accessory.UpdatedAt = nowMs
		accessory.Revision++
		entries := make([]ledgerEntry, 0, len(plan.AllItemMasterIDs)+1)
		if plan.RequiredCoin > 0 && wallet != nil {
			balance := wallet.FreeAmount + wallet.PaidAmount
			entries = append(entries, ledgerEntry{
				ResourceType: int32(protocol.ThingTypes_Coin),
				FreeDelta:    -plan.RequiredCoin,
				BalanceAfter: &balance,
			})
		}
		for _, itemID := range plan.AllItemMasterIDs {
			stock, err := s.chars.ReadItemStock(ctx, tx, accountID, itemID)
			if err != nil {
				return err
			}
			balance := stock
			entries = append(entries, ledgerEntry{
				ResourceType:     int32(protocol.ThingTypes_Item),
				ResourceMasterID: itemID,
				QuantityDelta:    -plan.Items[itemID],
				BalanceAfter:     &balance,
			})
		}
		reasonMasterID := accessory.AccessoryMasterID
		operationID := fmt.Sprintf(
			"accessory.levelup:%d:%d:%d:%d:%s",
			accountID, accessoryID, plan.LevelFrom, levelTo, randomHex(16),
		)
		if _, err := s.recordAssetTransaction(
			ctx, tx, operationID, accountID, 9, &reasonMasterID,
			"Accessory", fmt.Sprintf("%d", accessoryID),
			map[string]any{"levelFrom": plan.LevelFrom, "levelTo": levelTo},
			entries, nowMs,
		); err != nil {
			return err
		}
		accessoryUpdate, err := s.projectAccessory(ctx, tx, accessory, md)
		if err != nil {
			return err
		}
		currency, err := s.readCurrencyUpdate(ctx, tx, accountID)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{
			{Value: accessoryUpdate},
			{Value: currency},
		}
		for _, itemID := range plan.AllItemMasterIDs {
			stock, err := s.chars.ReadItemStock(ctx, tx, accountID, itemID)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
				Id:           itemID,
				ItemMasterId: itemID,
				Stock:        int32(stock),
			}})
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

/////////////////// Accessory Sales and Auto-Sell Rewards ///////////////////

func (s *Service) accessorySaleRewards(
	md *protocol.MasterDatabase,
	accessories []*accessoryRow,
) (map[int64]int64, error) {
	inferior := int64(0)
	superior := int64(0)
	validItems := map[int64]struct{}{}
	if md.ItemMaster != nil {
		for _, item := range md.ItemMaster.All() {
			if item.Id > 0 {
				validItems[item.Id] = struct{}{}
			}
		}
	}
	for _, accessory := range accessories {
		if accessory.Level <= 0 {
			return nil, reject(400, "accessory_level_invalid")
		}
		if md.AccessoryMaster == nil {
			return nil, reject(400, "accessory_master_missing")
		}
		master, ok := md.AccessoryMaster.Find(accessory.AccessoryMasterID)
		if !ok {
			return nil, reject(400, "accessory_master_missing")
		}
		switch master.Rarity {
		case protocol.PossessionRarities_R, protocol.PossessionRarities_SR,
			protocol.PossessionRarities_SSR:
		default:
			return nil, reject(400, "accessory_rarity_invalid")
		}
		if accessory.Level == 1 {
			if master.Rarity == protocol.PossessionRarities_SSR {
				superior++
			} else {
				inferior++
			}
			continue
		}
		if master.AccessoryLevelPatternGroupId <= 0 ||
			md.AccessoryLevelPatternGroupMaster == nil {
			return nil, reject(400, "level_group_missing")
		}
		group, ok := md.AccessoryLevelPatternGroupMaster.Find(
			master.AccessoryLevelPatternGroupId,
		)
		if !ok {
			return nil, reject(400, "level_group_missing")
		}
		consumed := map[int64]int64{}
		for level := int32(1); level < accessory.Level; level++ {
			matches := make([]*protocol.AccessoryLevelPatternMaster, 0)
			for _, pattern := range group.Patterns {
				if pattern != nil && pattern.Level == level {
					matches = append(matches, pattern)
				}
			}
			if len(matches) != 1 {
				return nil, reject(400, "level_pattern_missing")
			}
			for _, item := range matches[0].Items {
				if item == nil || item.ItemMasterId <= 0 || item.Quantity <= 0 {
					return nil, reject(400, "level_item_invalid")
				}
				if _, ok := validItems[item.ItemMasterId]; !ok {
					return nil, reject(400, "level_item_invalid")
				}
				if err := mergeItemCosts(
					consumed, item.ItemMasterId, int64(item.Quantity),
				); err != nil {
					return nil, err
				}
			}
		}
		inferior += consumed[inferiorAccessorySaleItemID] / 5
		superior += consumed[superiorAccessorySaleItemID] / 5
	}
	rewards := map[int64]int64{}
	if inferior > 0 {
		rewards[inferiorAccessorySaleItemID] = inferior
	}
	if superior > 0 {
		rewards[superiorAccessorySaleItemID] = superior
	}
	return rewards, nil
}

// SellAccessories executes the SellAccessories domain flow.
func (s *Service) SellAccessories(
	ctx context.Context,
	accountID int64,
	accessoryIDs []int64,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || len(accessoryIDs) == 0 ||
		len(accessoryIDs) > maxAccessorySellBatch {
		return nil, reject(400, "invalid_request")
	}
	seen := map[int64]struct{}{}
	ids := make([]int64, 0, len(accessoryIDs))
	for _, id := range accessoryIDs {
		if id <= 0 {
			return nil, reject(400, "invalid_request")
		}
		if _, exists := seen[id]; exists {
			return nil, reject(400, "invalid_request")
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		accessories := make([]*accessoryRow, 0, len(ids))
		for _, id := range ids {
			row, err := s.findAccessoryByID(ctx, tx, accountID, id, true)
			if err != nil {
				return err
			}
			if row.Locked {
				return reject(400, "accessory_locked")
			}
			if row.Favorite {
				return reject(400, "accessory_favorite")
			}
			refs, err := s.accessoryReferenceCount(ctx, tx, row.ID)
			if err != nil {
				return err
			}
			if refs > 0 {
				return reject(400, "accessory_in_use")
			}
			accessories = append(accessories, row)
		}
		rewards, err := s.accessorySaleRewards(md, accessories)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`DELETE FROM accessory_instances WHERE user_id = ? AND id IN ?`,
			accountID, ids,
		).Error; err != nil {
			return err
		}
		rewardIDs := make([]int64, 0, len(rewards))
		for id := range rewards {
			rewardIDs = append(rewardIDs, id)
		}
		sort.Slice(rewardIDs, func(i, j int) bool { return rewardIDs[i] < rewardIDs[j] })
		entries := make([]ledgerEntry, 0, len(rewardIDs))
		updates := make([]protocol.IDataObjectUnion, 0, len(rewardIDs))
		for _, itemID := range rewardIDs {
			quantity := rewards[itemID]
			item, err := s.grantItemStack(ctx, tx, accountID, itemID, quantity, nowMs)
			if err != nil {
				return err
			}
			balance := int64(item.Stock)
			entries = append(entries, ledgerEntry{
				ResourceType:     int32(protocol.ThingTypes_Item),
				ResourceMasterID: itemID,
				QuantityDelta:    quantity,
				BalanceAfter:     &balance,
			})
			updates = append(updates, protocol.IDataObjectUnion{Value: item})
		}
		relatedIDs := make([]string, 0, len(ids))
		for _, id := range ids {
			relatedIDs = append(relatedIDs, fmt.Sprintf("%d", id))
		}
		operationID := fmt.Sprintf(
			"accessory-sell:%d:%s", accountID, randomHex(16),
		)
		if _, err := s.recordAssetTransaction(
			ctx, tx, operationID, accountID, 10, nil,
			"AccessorySale", strings.Join(relatedIDs, ","),
			map[string]any{"accessoryIds": ids, "rewards": rewards},
			entries, nowMs,
		); err != nil {
			return err
		}
		deletes := make([]*protocol.DeletedDataObject, 0, len(ids))
		for _, id := range ids {
			deletes = append(deletes, &protocol.DeletedDataObject{
				TypeName: "Accessory",
				Id:       id,
			})
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: updates,
			Deletes: deletes,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

/////////////////// Acquirable Accessory Limit Increase ///////////////////

// IncreaseAcquirableAccessoryLimit executes the IncreaseAcquirableAccessoryLimit domain flow.
func (s *Service) IncreaseAcquirableAccessoryLimit(
	ctx context.Context,
	accountID int64,
	toPhase int32,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || toPhase <= 0 || toPhase > maximumAccessoryIncrease {
		return nil, reject(400, "invalid_to_phase")
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err := s.d.WithTx(ctx, func(tx *gorm.DB) error {
		var limit struct {
			CurrentValue int64 `gorm:"column:current_value"`
		}
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Table("user_limits").
			Select("current_value").
			Where(
				"user_id = ? AND limit_type = ? AND limit_master_id = 0 AND period_key = ?",
				accountID, accessoryLimitType, lifetimePeriodKey,
			).Take(&limit).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		currentTimes := int32(limit.CurrentValue)
		if toPhase <= currentTimes {
			currency, limitUpdate, err := s.readLimitResult(ctx, tx, accountID)
			if err != nil {
				return err
			}
			out = Result[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: []protocol.IDataObjectUnion{
					{Value: currency},
					{Value: limitUpdate},
				},
			}
			return nil
		}
		increaseTimes := toPhase - currentTimes
		requiredJewel := int64(increaseTimes) * 100
		wallet, err := s.lockWallet(ctx, tx, accountID, currencyTypeJewel)
		if err != nil {
			return reject(409, "insufficient_jewel")
		}
		if wallet.FreeAmount+wallet.PaidAmount < requiredJewel {
			return reject(409, "insufficient_jewel")
		}
		freeUsed := minInt64(wallet.FreeAmount, requiredJewel)
		paidUsed := requiredJewel - freeUsed
		wallet.FreeAmount -= freeUsed
		wallet.PaidAmount -= paidUsed
		if err := tx.WithContext(ctx).Table("asset_wallets").
			Where(
				"user_id = ? AND currency_type = ? AND currency_master_id = 0",
				accountID, currencyTypeJewel,
			).Updates(map[string]any{
			"free_amount": wallet.FreeAmount,
			"paid_amount": wallet.PaidAmount,
			"updated_at":  nowMs,
			"revision":    gorm.Expr("revision + 1"),
		}).Error; err != nil {
			return err
		}
		additionalLimit := int64(toPhase) * 20
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO user_limits (
				user_id, limit_type, limit_master_id, period_key,
				current_value, maximum_value, updated_at, revision
			) VALUES (?, ?, 0, ?, ?, ?, ?, 1)
			ON CONFLICT (user_id, limit_type, limit_master_id, period_key)
			DO UPDATE SET
				current_value = EXCLUDED.current_value,
				maximum_value = EXCLUDED.maximum_value,
				updated_at = EXCLUDED.updated_at,
				revision = user_limits.revision + 1
		`, accountID, accessoryLimitType, lifetimePeriodKey,
			int64(toPhase), additionalLimit, nowMs).Error; err != nil {
			return err
		}
		balance := wallet.FreeAmount + wallet.PaidAmount
		entries := []ledgerEntry{{
			ResourceType: int32(protocol.ThingTypes_Jewel),
			PaidDelta:    -paidUsed,
			FreeDelta:    -freeUsed,
			BalanceAfter: &balance,
		}}
		operationID := fmt.Sprintf(
			"accessories.limit-increase:%d:%s", accountID, randomHex(16),
		)
		if _, err := s.recordAssetTransaction(
			ctx, tx, operationID, accountID, 14, nil,
			"AccessoryLimitIncrease", fmt.Sprintf("%d", toPhase),
			map[string]any{
				"increasedTimesBefore": currentTimes,
				"increasedTimesAfter":  toPhase,
				"increaseTimes":        increaseTimes,
				"additionalLimit":      additionalLimit,
				"freeJewelUsed":        freeUsed,
				"paidJewelUsed":        paidUsed,
			},
			entries, nowMs,
		); err != nil {
			return err
		}
		currency, limitUpdate, err := s.readLimitResult(ctx, tx, accountID)
		if err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{
				{Value: currency},
				{Value: limitUpdate},
			},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
