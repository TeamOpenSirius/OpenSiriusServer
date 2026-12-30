package shop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/gacha"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Jewel Shop Purchases ///////////////////

// PurchaseShopItem buys one JewelShop item with a real wallet deduction and grant.
func (s *Service) PurchaseShopItem(
	ctx context.Context,
	userID, jewelShopItemMasterID int64,
) ([]*protocol.ReceivedThing, error) {
	received, _, err := s.PurchaseShopItemWithUpdates(
		ctx,
		userID,
		jewelShopItemMasterID,
	)
	return received, err
}

// PurchaseShopItemWithUpdates buys one JewelShop item and returns protocol updates.
func (s *Service) PurchaseShopItemWithUpdates(
	ctx context.Context,
	userID, jewelShopItemMasterID int64,
) ([]*protocol.ReceivedThing, []protocol.IDataObjectUnion, error) {
	if userID <= 0 {
		return nil, nil, &ShopRejectedError{Reason: "invalid_user_id", StatusCode: 400}
	}
	if jewelShopItemMasterID <= 0 {
		return nil, nil, &ShopRejectedError{Reason: "invalid_shop_item", StatusCode: 400}
	}
	md := s.MasterData.Current()
	definition, err := resolveShopPurchaseDefinition(md, jewelShopItemMasterID)
	if err != nil {
		return nil, nil, err
	}
	nowTime := s.nowUTC()
	nowMs := nowTime.UnixMilli()
	if err := validateShopPurchaseAvailability(definition.Master, nowTime); err != nil {
		return nil, nil, err
	}
	if err := s.validateShopPurchaseUnlock(ctx, userID, definition.Master); err != nil {
		return nil, nil, err
	}
	period, err := resolveShopPurchasePeriod(definition.ReplaceType, nowTime)
	if err != nil {
		return nil, nil, err
	}

	received := make([]*protocol.ReceivedThing, 0, len(definition.Lineup))
	for _, reward := range definition.Lineup {
		received = append(received, shopLineupReceivedThing(
			reward.Type,
			reward.MasterID,
			reward.Quantity,
		))
	}
	var updates []protocol.IDataObjectUnion
	err = s.withTx(ctx, func(tx *gorm.DB) error {
		state, err := s.ensureUserJewelShopState(
			ctx,
			tx,
			userID,
			definition,
			period,
			nowMs,
		)
		if err != nil {
			return err
		}
		var limitRow shopPurchaseLimitRecord
		limitErr := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"user_id = ? AND shop_type = ? AND product_master_id = ? AND period_key = ?",
				userID,
				shopTypeJewel,
				definition.Master.Id,
				period.PeriodKey,
			).
			First(&limitRow).Error
		if limitErr != nil && !errors.Is(limitErr, gorm.ErrRecordNotFound) {
			return limitErr
		}
		if definition.PurchaseLimit > 0 &&
			int64(state.PurchaseCount) >= definition.PurchaseLimit {
			return &ShopRejectedError{Reason: "purchase_limit", StatusCode: 400}
		}

		switch definition.PurchaseType {
		case protocol.ShopPurchaseTypes_Paid:
			if err := s.deductShopWallet(
				ctx,
				tx,
				userID,
				true,
				definition.PurchaseValue,
				nowMs,
			); err != nil {
				return err
			}
		case protocol.ShopPurchaseTypes_FreeJewel:
			if err := s.deductShopWallet(
				ctx,
				tx,
				userID,
				false,
				definition.PurchaseValue,
				nowMs,
			); err != nil {
				return err
			}
		case protocol.ShopPurchaseTypes_Free:
		case protocol.ShopPurchaseTypes_Money:
		default:
			return &ShopRejectedError{
				Reason:     "unsupported_purchase_type",
				StatusCode: 400,
			}
		}

		for _, reward := range definition.Lineup {
			if _, err := s.rewards.GrantThing(
				ctx,
				tx,
				userID,
				md,
				reward.Type,
				reward.MasterID,
				reward.Quantity,
				nowMs,
			); err != nil {
				return err
			}
		}
		if definition.PurchaseType == protocol.ShopPurchaseTypes_Money &&
			definition.GivePaidJewel > 0 {
			if err := s.rewards.AddWallet(
				ctx,
				tx,
				userID,
				currencyTypeJewel,
				true,
				definition.GivePaidJewel,
				nowMs,
			); err != nil {
				return err
			}
		}
		if err := s.applyShopItemEffects(
			ctx,
			tx,
			userID,
			md,
			definition.Master,
			nowMs,
		); err != nil {
			return err
		}

		newCount := state.PurchaseCount + 1
		newTotalCount := state.TotalPurchaseCount + 1
		if err := tx.WithContext(ctx).Model(&userJewelShopStateRecord{}).
			Where(
				"user_id = ? AND jewel_shop_item_master_id = ?",
				userID,
				definition.Master.Id,
			).
			Updates(map[string]any{
				"purchase_count":       newCount,
				"total_purchase_count": gorm.Expr("total_purchase_count + 1"),
				"repurchase_at":        period.RepurchaseAt,
				"first_purchased_at":   gorm.Expr("COALESCE(first_purchased_at, ?)", nowMs),
				"last_purchased_at":    nowMs,
				"updated_at":           nowMs,
				"revision":             gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		var limitCount *int32
		if definition.PurchaseLimit > 0 {
			value := int32(definition.PurchaseLimit)
			limitCount = &value
		}
		if errors.Is(limitErr, gorm.ErrRecordNotFound) {
			if err := tx.WithContext(ctx).Create(&shopPurchaseLimitRecord{
				UserID:          userID,
				ShopType:        shopTypeJewel,
				ProductMasterID: definition.Master.Id,
				PeriodKey:       period.PeriodKey,
				PurchaseCount:   newCount,
				LimitCount:      limitCount,
				UpdatedAt:       nowMs,
			}).Error; err != nil {
				return err
			}
		} else if err := tx.WithContext(ctx).Model(&shopPurchaseLimitRecord{}).
			Where(
				"user_id = ? AND shop_type = ? AND product_master_id = ? AND period_key = ?",
				userID,
				shopTypeJewel,
				definition.Master.Id,
				period.PeriodKey,
			).
			Updates(map[string]any{
				"purchase_count": newCount,
				"limit_count":    limitCount,
				"updated_at":     nowMs,
			}).Error; err != nil {
			return err
		}

		currency, err := readShopCurrencyUpdate(ctx, tx, userID)
		if err != nil {
			return err
		}
		var rePurchaseDate *time.Time
		if period.RepurchaseAt != nil {
			value := time.UnixMilli(*period.RepurchaseAt).UTC()
			rePurchaseDate = &value
		}
		currentCount := newCount
		if state.CurrentPeriodKey != period.PeriodKey {
			currentCount = 0
		}
		shopUpdate := protocol.IDataObjectUnion{
			Key: 108,
			Value: &protocol.JewelShop{
				Id:                    state.ProtocolObjectID,
				JewelShopItemMasterId: definition.Master.Id,
				PurchaseCount:         currentCount,
				TotalPurchaseCount:    newTotalCount,
				RePurchaseDate:        rePurchaseDate,
			},
		}
		affectsCurrency := definition.PurchaseType == protocol.ShopPurchaseTypes_Paid ||
			definition.PurchaseType == protocol.ShopPurchaseTypes_FreeJewel ||
			definition.PurchaseType == protocol.ShopPurchaseTypes_Money
		if !affectsCurrency {
			for _, reward := range definition.Lineup {
				if reward.Type == protocol.ThingTypes_Jewel ||
					reward.Type == protocol.ThingTypes_Coin {
					affectsCurrency = true
					break
				}
			}
		}
		updates = make([]protocol.IDataObjectUnion, 0, 2)
		if affectsCurrency {
			updates = append(updates, currency)
		}
		updates = append(updates, shopUpdate)

		operationID := fmt.Sprintf(
			"shop:%d:%d:%s",
			userID,
			definition.Master.Id,
			randomHex(16),
		)
		var priceType *int32
		zero := int64(0)
		priceID := &zero
		amount := int32(definition.PurchaseValue)
		priceAmount := &amount
		if definition.PurchaseType == protocol.ShopPurchaseTypes_Paid ||
			definition.PurchaseType == protocol.ShopPurchaseTypes_FreeJewel {
			valueType := int32(protocol.ThingTypes_Jewel)
			priceType = &valueType
		}
		metadataRaw, _ := json.Marshal(map[string]any{
			"purchaseType":              shopPurchaseTypeName(definition.PurchaseType),
			"replaceType":               shopReplaceTypeName(definition.ReplaceType),
			"preservationPaymentBypass": definition.PurchaseType == protocol.ShopPurchaseTypes_Money,
		})
		metadata := string(metadataRaw)
		return tx.WithContext(ctx).Create(&shopPurchaseRecord{
			OperationID:       operationID,
			UserID:            userID,
			ShopType:          shopTypeJewel,
			ProductMasterID:   definition.Master.Id,
			Quantity:          1,
			PriceResourceType: priceType,
			PriceResourceID:   priceID,
			PriceAmount:       priceAmount,
			PurchasedAt:       nowMs,
			MetadataJSON:      &metadata,
		}).Error
	})
	if err != nil {
		return nil, nil, err
	}
	return received, updates, nil
}

// PurchaseShop is a payload-shaped compatibility wrapper for PurchaseShopItem.
func (s *Service) PurchaseShop(
	ctx context.Context,
	userID int64,
	payload protocol.PurchaseItemPayload,
) ([]*protocol.ReceivedThing, error) {
	return s.PurchaseShopItem(ctx, userID, payload.MJewelShopItemId)
}

// PurchaseItem is a payload-shaped compatibility wrapper for PurchaseShopItem.
func (s *Service) PurchaseItem(
	ctx context.Context,
	userID int64,
	payload protocol.PurchaseItemPayload,
) ([]*protocol.ReceivedThing, error) {
	return s.PurchaseShopItem(ctx, userID, payload.MJewelShopItemId)
}

// PurchaseShopItemPayload is a payload-shaped compatibility wrapper for PurchaseShopItem.
func (s *Service) PurchaseShopItemPayload(
	ctx context.Context,
	userID int64,
	payload protocol.PurchaseItemPayload,
) ([]*protocol.ReceivedThing, error) {
	return s.PurchaseShopItem(ctx, userID, payload.MJewelShopItemId)
}

/////////////////// Purchase Updates And Helpers ///////////////////

func readShopCurrencyUpdate(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
) (protocol.IDataObjectUnion, error) {
	var profileID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id FROM user_profiles WHERE user_id = ? LIMIT 1`,
		userID,
	).Scan(&profileID).Error; err != nil {
		return protocol.IDataObjectUnion{}, err
	}
	var wallets []model.AssetWallet
	if err := tx.WithContext(ctx).
		Where("user_id = ? AND currency_master_id = 0", userID).
		Find(&wallets).Error; err != nil {
		return protocol.IDataObjectUnion{}, err
	}
	currency := &protocol.Currency{Id: profileID}
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeJewel:
			currency.FreeJewel = int32(wallet.FreeAmount)
			currency.PaidJewel = int32(wallet.PaidAmount)
		case currencyTypeCoin:
			currency.Coin = int32(wallet.FreeAmount)
		}
	}
	return protocol.IDataObjectUnion{Key: 128, Value: currency}, nil
}

func (s *Service) deductShopWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	paid bool,
	amount, nowMs int64,
) error {
	err := s.rewards.DeductWallet(
		ctx,
		tx,
		userID,
		currencyTypeJewel,
		paid,
		amount,
		nowMs,
	)
	var rejected *gacha.GachaRejectedError
	if errors.As(err, &rejected) {
		return &ShopRejectedError{
			Reason:     rejected.Reason,
			StatusCode: rejected.StatusCode,
		}
	}
	return err
}

func shopLineupReceivedThing(
	thingType protocol.ThingTypes,
	masterID, quantity int64,
) *protocol.ReceivedThing {
	out := gacha.ReceivedThing(thingType, masterID, quantity)
	id := masterID
	out.Id = &id
	return out
}

// EmptyShopView returns an empty ViewShopResult.
func (s *Service) EmptyShopView() *protocol.ViewShopResult {
	return &protocol.ViewShopResult{
		ConvertedThings: []*protocol.ConvertedThingResult{},
	}
}

func shopPurchaseTypeName(value protocol.ShopPurchaseTypes) string {
	switch value {
	case protocol.ShopPurchaseTypes_Paid:
		return "Paid"
	case protocol.ShopPurchaseTypes_Money:
		return "Money"
	case protocol.ShopPurchaseTypes_Free:
		return "Free"
	case protocol.ShopPurchaseTypes_FreeJewel:
		return "FreeJewel"
	default:
		return "Unknown"
	}
}

func shopReplaceTypeName(value protocol.ShopReplaceTypes) string {
	switch value {
	case protocol.ShopReplaceTypes_None:
		return "None"
	case protocol.ShopReplaceTypes_Daily:
		return "Daily"
	case protocol.ShopReplaceTypes_Weekly:
		return "Weekly"
	case protocol.ShopReplaceTypes_Monthly:
		return "Monthly"
	case protocol.ShopReplaceTypes_DailyPassExpired:
		return "DailyPassExpired"
	default:
		return "Unknown"
	}
}
