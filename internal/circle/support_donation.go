package circle

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Circle Support Donations ///////////////////

// DonateCircleSupportCompany consumes coins/materials toward the next company limit.
func (c *Service) DonateCircleSupportCompany(
	ctx context.Context,
	userID int64,
	payload protocol.DonateSupportLevelLimitPayload,
) (*CircleDonationSettlement, error) {
	buildResult := func(status protocol.CircleDonateSupportCompanyResult, updates []protocol.IDataObjectUnion) (*CircleDonationSettlement, error) {
		myCircle, err := c.GetMyCircleInfo(ctx, userID)
		if err != nil {
			return nil, err
		}
		return &CircleDonationSettlement{
			Result: &protocol.DonateSupportCompanyResult{
				MyCircleInformation: myCircle,
				ResultStatus:        status,
			},
			UpdatedObjects: updates,
		}, nil
	}
	if userID <= 0 || payload.Company < protocol.Companies_Sirius ||
		payload.Company > protocol.Companies_Denki || payload.CoinQuantity < 0 ||
		payload.Details == nil {
		return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
	}
	orders := make(map[int32]struct{}, len(payload.Details))
	allZero := payload.CoinQuantity == 0
	for _, detail := range payload.Details {
		if detail == nil || detail.Order <= 0 || detail.Quantity < 0 {
			return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
		}
		if _, exists := orders[detail.Order]; exists {
			return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
		}
		orders[detail.Order] = struct{}{}
		if detail.Quantity > 0 {
			allZero = false
		}
	}
	if allZero {
		return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
	}
	md := c.masterDatabase()
	if md == nil ||
		md.CircleSupportCompanyLevelDetailMaster == nil ||
		md.CircleSupportCompanyLevelLimitMaster == nil {
		return nil, fmt.Errorf("circle support company master is missing")
	}
	limitMasters := make([]protocol.CircleSupportCompanyLevelLimitMaster, 0)
	for _, row := range md.CircleSupportCompanyLevelLimitMaster.All() {
		if row.Level > 0 && row.RequiredCoinQuantity >= 0 {
			limitMasters = append(limitMasters, row)
		}
	}
	if len(limitMasters) == 0 {
		return nil, fmt.Errorf("circle support company level-limit master is missing")
	}
	sort.Slice(limitMasters, func(i, j int) bool { return limitMasters[i].Level < limitMasters[j].Level })
	initialLimit := limitMasters[0].Level - 1
	initialLevel := int32(0)
	for _, row := range md.CircleSupportCompanyLevelDetailMaster.All() {
		if row.Level > 0 && (initialLevel == 0 || row.Level < initialLevel) {
			initialLevel = row.Level
		}
	}
	if initialLevel <= 0 {
		return nil, fmt.Errorf("circle support company level master is missing")
	}
	nowTime := c.Clock.NowUTC()
	nowMs := nowTime.UnixMilli()
	status := protocol.CircleDonateSupportCompanyResult_Error
	updates := make([]protocol.IDataObjectUnion, 0)
	rollbackDonation := errors.New("circle donation rejected")
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		member, circle, err := c.findCircleMembership(ctx, tx, userID)
		if err != nil {
			return err
		}
		if member == nil || circle == nil {
			status = protocol.CircleDonateSupportCompanyResult_Error
			return rollbackDonation
		}
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", circle.ID).Take(&circleRecord{}).Error; err != nil {
			return err
		}
		var state circleSupportCompanyStateRecord
		stateErr := tx.WithContext(ctx).
			Where("circle_id = ? AND company_master_id = ?", circle.ID, int32(payload.Company)).
			Take(&state).Error
		if errors.Is(stateErr, gorm.ErrRecordNotFound) {
			state = circleSupportCompanyStateRecord{
				CircleID:        circle.ID,
				CompanyMasterID: int32(payload.Company),
				Level:           initialLevel,
				LevelLimit:      initialLimit,
				UpdatedAt:       nowMs,
			}
			if err := tx.WithContext(ctx).Create(&state).Error; err != nil {
				return err
			}
		} else if stateErr != nil {
			return stateErr
		}
		if payload.NextLevelLimit != state.LevelLimit+1 {
			return rollbackDonation
		}
		var limitMaster *protocol.CircleSupportCompanyLevelLimitMaster
		for index := range limitMasters {
			if limitMasters[index].Level == payload.NextLevelLimit {
				limitMaster = &limitMasters[index]
				break
			}
		}
		if limitMaster == nil ||
			(!limitMaster.StartDate.IsZero() && nowTime.Before(limitMaster.StartDate)) {
			return rollbackDonation
		}
		required := make([]protocol.CircleSupportCompanyLevelLimitDetailMaster, 0)
		requiredByOrder := make(map[int32]protocol.CircleSupportCompanyLevelLimitDetailMaster)
		for _, detail := range limitMaster.Details {
			if detail == nil || detail.Order <= 0 || detail.ItemMasterId <= 0 ||
				detail.RequiredQuantity <= 0 {
				return fmt.Errorf("circle support material master is invalid level_limit=%d", payload.NextLevelLimit)
			}
			if _, exists := requiredByOrder[detail.Order]; exists {
				return fmt.Errorf("circle support material master is duplicated level_limit=%d", payload.NextLevelLimit)
			}
			required = append(required, *detail)
			requiredByOrder[detail.Order] = *detail
		}
		sort.Slice(required, func(i, j int) bool { return required[i].Order < required[j].Order })
		for _, detail := range payload.Details {
			if _, exists := requiredByOrder[detail.Order]; !exists {
				return rollbackDonation
			}
		}
		var currentMaterials []circleSupportCompanyLimitMaterialRecord
		if err := tx.WithContext(ctx).
			Where("circle_id = ? AND company_master_id = ?", circle.ID, int32(payload.Company)).
			Find(&currentMaterials).Error; err != nil {
			return err
		}
		currentByOrder := make(map[int32]circleSupportCompanyLimitMaterialRecord, len(currentMaterials))
		for _, material := range currentMaterials {
			currentByOrder[material.MaterialOrder] = material
		}
		acceptedCoin := min(
			int64(payload.CoinQuantity),
			max(int64(0), limitMaster.RequiredCoinQuantity-state.LimitCoinQuantity),
		)
		exceeded := acceptedCoin != int64(payload.CoinQuantity)
		type acceptedMaterial struct {
			order    int32
			itemID   int64
			quantity int64
		}
		accepted := make([]acceptedMaterial, 0, len(payload.Details))
		itemTotals := make(map[int64]int64)
		for _, detail := range payload.Details {
			target := requiredByOrder[detail.Order]
			current := int64(0)
			if progress, exists := currentByOrder[detail.Order]; exists {
				current = progress.Quantity
			}
			amount := min(int64(detail.Quantity), max(int64(0), target.RequiredQuantity-current))
			if amount != int64(detail.Quantity) {
				exceeded = true
			}
			if amount > 0 {
				accepted = append(accepted, acceptedMaterial{
					order: detail.Order, itemID: target.ItemMasterId, quantity: amount,
				})
				itemTotals[target.ItemMasterId] += amount
			}
		}
		var wallet model.AssetWallet
		if acceptedCoin > 0 {
			err := tx.WithContext(ctx).
				Where("user_id = ? AND currency_type = ? AND currency_master_id = 0",
					userID, currencyTypeCoin).
				Take(&wallet).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && wallet.FreeAmount < acceptedCoin {
				return rollbackDonation
			}
			if err != nil {
				return err
			}
		}
		type stackRow struct {
			Quantity int64 `gorm:"column:quantity"`
		}
		stacks := make(map[int64]stackRow, len(itemTotals))
		for itemID, requiredQuantity := range itemTotals {
			var stack stackRow
			err := tx.WithContext(ctx).Raw(`
				SELECT quantity FROM asset_item_stacks
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?
			`, userID, int32(protocol.ThingTypes_Item), itemID).Scan(&stack).Error
			if err != nil {
				return err
			}
			if stack.Quantity < requiredQuantity {
				return rollbackDonation
			}
			stacks[itemID] = stack
		}
		if acceptedCoin > 0 {
			if err := tx.WithContext(ctx).Model(&model.AssetWallet{}).
				Where("user_id = ? AND currency_type = ? AND currency_master_id = 0",
					userID, currencyTypeCoin).
				Updates(map[string]any{
					"free_amount": gorm.Expr("free_amount - ?", acceptedCoin),
					"updated_at":  nowMs,
					"revision":    gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
		}
		for itemID, quantity := range itemTotals {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE asset_item_stacks
				SET quantity = quantity - ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?
			`, quantity, nowMs, userID, int32(protocol.ThingTypes_Item), itemID).Error; err != nil {
				return err
			}
		}
		for _, material := range accepted {
			progress, exists := currentByOrder[material.order]
			if !exists {
				progress = circleSupportCompanyLimitMaterialRecord{
					CircleID:        circle.ID,
					CompanyMasterID: int32(payload.Company),
					MaterialOrder:   material.order,
					Quantity:        0,
				}
				currentByOrder[material.order] = progress
			}
			progress.Quantity += material.quantity
			progress.UpdatedAt = nowMs
			currentByOrder[material.order] = progress
			if err := tx.WithContext(ctx).Save(&progress).Error; err != nil {
				return err
			}
		}
		coinAfter := state.LimitCoinQuantity + acceptedCoin
		completed := coinAfter >= limitMaster.RequiredCoinQuantity
		if completed {
			for _, requirement := range required {
				progress, exists := currentByOrder[requirement.Order]
				if !exists || progress.Quantity < requirement.RequiredQuantity {
					completed = false
					break
				}
			}
		}
		if completed {
			state.LevelLimit = payload.NextLevelLimit
			level, levelLimit, point, err := c.supportProgression(
				payload.Company, &state.Level, &state.LevelLimit, state.Experience, 0,
			)
			if err != nil {
				return err
			}
			state.Level = level
			state.LevelLimit = levelLimit
			state.Experience = point
			state.LimitCoinQuantity = 0
		} else {
			state.LimitCoinQuantity = coinAfter
		}
		state.UpdatedAt = nowMs
		if err := tx.WithContext(ctx).Save(&state).Error; err != nil {
			return err
		}
		if completed && len(currentByOrder) > 0 {
			ordersToDelete := make([]int32, 0, len(currentByOrder))
			for order := range currentByOrder {
				ordersToDelete = append(ordersToDelete, order)
			}
			if err := tx.WithContext(ctx).
				Where("circle_id = ? AND company_master_id = ? AND material_order IN ?",
					circle.ID, int32(payload.Company), ordersToDelete).
				Delete(&circleSupportCompanyLimitMaterialRecord{}).Error; err != nil {
				return err
			}
		}
		if acceptedCoin > 0 {
			currency, err := c.readCurrencyUpdate(ctx, tx, userID, true)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Key: 128, Value: currency})
		}
		itemIDs := make([]int64, 0, len(itemTotals))
		for itemID := range itemTotals {
			itemIDs = append(itemIDs, itemID)
		}
		sort.Slice(itemIDs, func(i, j int) bool { return itemIDs[i] < itemIDs[j] })
		for _, itemID := range itemIDs {
			var quantity int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT quantity FROM asset_item_stacks
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?
			`, userID, int32(protocol.ThingTypes_Item), itemID).Scan(&quantity).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Key: 27, Value: &protocol.Item{
				Id:           itemID,
				ItemMasterId: itemID,
				Stock:        int32(quantity),
			}})
		}
		if exceeded {
			status = protocol.CircleDonateSupportCompanyResult_ExceededQuantityReturned
		} else {
			status = protocol.CircleDonateSupportCompanyResult_Success
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, rollbackDonation) {
			return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
		}
		return nil, err
	}
	return buildResult(status, updates)
}
