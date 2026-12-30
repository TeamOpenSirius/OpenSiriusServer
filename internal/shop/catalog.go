package shop

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/gacha"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Purchase Definitions And Availability ///////////////////

// resolveShopPurchaseDefinition validates master data and builds a purchasable lineup.
func resolveShopPurchaseDefinition(
	md *protocol.MasterDatabase,
	masterID int64,
) (*shopPurchaseDefinition, error) {
	if md == nil || md.JewelShopItemMaster == nil {
		return nil, &ShopRejectedError{Reason: "shop_item_not_found", StatusCode: 400}
	}
	master, ok := md.JewelShopItemMaster.Find(masterID)
	if !ok || master.Id <= 0 {
		return nil, &ShopRejectedError{Reason: "shop_item_not_found", StatusCode: 400}
	}
	purchaseType := master.PurchaseType
	if purchaseType < protocol.ShopPurchaseTypes_Paid ||
		purchaseType > protocol.ShopPurchaseTypes_FreeJewel {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	replaceType := protocol.ShopReplaceTypes_None
	if master.ReplaceTypes != nil {
		replaceType = *master.ReplaceTypes
	}
	if replaceType < protocol.ShopReplaceTypes_None ||
		replaceType > protocol.ShopReplaceTypes_DailyPassExpired {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	if master.ShopItemType != protocol.ShopItemTypes_None &&
		master.ShopItemType != protocol.ShopItemTypes_MultiLiveDropBoost &&
		master.ShopItemType != protocol.ShopItemTypes_MultiLiveDropLimitUp {
		return nil, &ShopRejectedError{
			Reason:     "unsupported_shop_item_type",
			StatusCode: 400,
		}
	}
	if (master.ShopItemType == protocol.ShopItemTypes_MultiLiveDropBoost ||
		master.ShopItemType == protocol.ShopItemTypes_MultiLiveDropLimitUp) &&
		(master.ShopItemValue == nil || *master.ShopItemValue <= 0 ||
			md.MultiLiveScheduleMaster == nil) {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	if master.ShopItemType == protocol.ShopItemTypes_MultiLiveDropBoost ||
		master.ShopItemType == protocol.ShopItemTypes_MultiLiveDropLimitUp {
		if _, ok := md.MultiLiveScheduleMaster.Find(*master.ShopItemValue); !ok {
			return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
		}
	}
	purchaseValue := int64(0)
	if master.PurchaseValue != nil {
		purchaseValue = int64(*master.PurchaseValue)
	}
	purchaseLimit := int64(0)
	if master.PurchaseLimit != nil {
		purchaseLimit = int64(*master.PurchaseLimit)
	}
	givePaidJewel := int64(0)
	if master.GivePaidJewel != nil {
		givePaidJewel = int64(*master.GivePaidJewel)
	}
	if purchaseValue < 0 || purchaseLimit < 0 || givePaidJewel < 0 {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	lineup := make([]gacha.ThingGrant, 0, len(master.Lineup))
	for _, thing := range master.Lineup {
		if thing == nil || thing.ThingQuantity <= 0 ||
			!gacha.SupportsThing(
				md,
				thing.ThingType,
				thing.ThingId,
				int64(thing.ThingQuantity),
			) {
			return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
		}
		lineup = append(lineup, gacha.ThingGrant{
			Type:     thing.ThingType,
			MasterID: thing.ThingId,
			Quantity: int64(thing.ThingQuantity),
			LineupID: thing.Id,
		})
	}
	sort.SliceStable(lineup, func(i, j int) bool {
		return lineup[i].LineupID < lineup[j].LineupID
	})
	if len(lineup) == 0 && givePaidJewel <= 0 {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	return &shopPurchaseDefinition{
		Master:        &master,
		PurchaseType:  purchaseType,
		PurchaseValue: purchaseValue,
		PurchaseLimit: purchaseLimit,
		ReplaceType:   replaceType,
		Lineup:        lineup,
		GivePaidJewel: givePaidJewel,
	}, nil
}

func validateShopPurchaseAvailability(
	master *protocol.JewelShopItemMaster,
	now time.Time,
) error {
	if master.StartDate != nil && !master.StartDate.IsZero() && now.Before(*master.StartDate) {
		return &ShopRejectedError{Reason: "not_started", StatusCode: 400}
	}
	if master.EndDate != nil && !master.EndDate.IsZero() && !now.Before(*master.EndDate) {
		return &ShopRejectedError{Reason: "expired", StatusCode: 400}
	}
	if strings.TrimSpace(master.CanPurchaseDayOfWeek) == "" {
		return nil
	}
	tokens := strings.FieldsFunc(master.CanPurchaseDayOfWeek, func(r rune) bool {
		return r == ',' || r == '|' || r == ';' || r == ' '
	})
	weekday := now.UTC().Weekday().String()
	for _, token := range tokens {
		if strings.EqualFold(token, weekday) {
			return nil
		}
	}
	return &ShopRejectedError{Reason: "day_of_week", StatusCode: 400}
}

func (s *Service) validateShopPurchaseUnlock(
	ctx context.Context,
	userID int64,
	master *protocol.JewelShopItemMaster,
) error {
	if master.UnlockType == nil || *master.UnlockType == 0 {
		return nil
	}
	if master.UnlockValue == nil || *master.UnlockValue <= 0 {
		return &ShopRejectedError{Reason: "unlock_condition", StatusCode: 400}
	}
	switch *master.UnlockType {
	case protocol.JewelShopUnlockTypes_RateReached:
		var playerRate float64
		if err := s.DB.WithContext(ctx).Table("user_profiles").
			Where("user_id = ?", userID).
			Pluck("player_rate", &playerRate).Error; err != nil {
			return err
		}
		if playerRate < float64(*master.UnlockValue) {
			return &ShopRejectedError{Reason: "unlock_condition", StatusCode: 400}
		}
	case protocol.JewelShopUnlockTypes_PlayerRank:
		var playerRank int32
		if err := s.DB.WithContext(ctx).Table("user_profiles").
			Where("user_id = ?", userID).
			Pluck("player_rank", &playerRank).Error; err != nil {
			return err
		}
		if int64(playerRank) < *master.UnlockValue {
			return &ShopRejectedError{Reason: "unlock_condition", StatusCode: 400}
		}
	default:
		return &ShopRejectedError{Reason: "unsupported_unlock_type", StatusCode: 400}
	}
	return nil
}

// resolveShopPurchasePeriod derives the purchase-limit key and next repurchase instant.
func resolveShopPurchasePeriod(
	replaceType protocol.ShopReplaceTypes,
	now time.Time,
) (shopPurchasePeriod, error) {
	shifted := now.In(core.JST).Add(-5 * time.Hour)
	date := time.Date(
		shifted.Year(),
		shifted.Month(),
		shifted.Day(),
		0,
		0,
		0,
		0,
		core.JST,
	)
	switch replaceType {
	case protocol.ShopReplaceTypes_None:
		return shopPurchasePeriod{PeriodKey: "all"}, nil
	case protocol.ShopReplaceTypes_Daily:
		next := date.AddDate(0, 0, 1).Add(5 * time.Hour).UTC().UnixMilli()
		return shopPurchasePeriod{
			PeriodKey:    "daily:" + date.Format("2006-01-02"),
			RepurchaseAt: &next,
		}, nil
	case protocol.ShopReplaceTypes_Weekly:
		daysSinceMonday := (int(date.Weekday()) + 6) % 7
		start := date.AddDate(0, 0, -daysSinceMonday)
		next := start.AddDate(0, 0, 7).Add(5 * time.Hour).UTC().UnixMilli()
		year, week := date.ISOWeek()
		return shopPurchasePeriod{
			PeriodKey:    fmt.Sprintf("weekly:%04d-W%02d", year, week),
			RepurchaseAt: &next,
		}, nil
	case protocol.ShopReplaceTypes_Monthly:
		monthStart := time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, core.JST)
		next := monthStart.AddDate(0, 1, 0).Add(5 * time.Hour).UTC().UnixMilli()
		return shopPurchasePeriod{
			PeriodKey:    fmt.Sprintf("monthly:%04d-%02d", date.Year(), int(date.Month())),
			RepurchaseAt: &next,
		}, nil
	case protocol.ShopReplaceTypes_DailyPassExpired:
		return shopPurchasePeriod{}, &ShopRejectedError{
			Reason:     "unsupported_replace_type",
			StatusCode: 400,
		}
	default:
		return shopPurchasePeriod{}, &ShopRejectedError{
			Reason:     "unsupported_replace_type",
			StatusCode: 400,
		}
	}
}

/////////////////// Purchase State And Effects ///////////////////

// ensureUserJewelShopState creates, locks, and rolls over one jewel-shop purchase state.
func (s *Service) ensureUserJewelShopState(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	definition *shopPurchaseDefinition,
	period shopPurchasePeriod,
	nowMs int64,
) (*userJewelShopStateRecord, error) {
	protocolID := int64(0)
	if err := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(MAX(protocol_object_id), 0) + 1
		FROM user_jewel_shop_states WHERE user_id = ?
	`, userID).Scan(&protocolID).Error; err != nil {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO user_jewel_shop_states (
			user_id, jewel_shop_item_master_id, protocol_object_id,
			current_period_key, purchase_count, total_purchase_count,
			repurchase_at, updated_at, revision
		) VALUES (?, ?, ?, ?, 0, 0, ?, ?, 1)
		ON CONFLICT (user_id, jewel_shop_item_master_id) DO NOTHING
	`, userID, definition.Master.Id, protocolID, period.PeriodKey,
		period.RepurchaseAt, nowMs).Error; err != nil {
		return nil, err
	}
	var state userJewelShopStateRecord
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where(
			"user_id = ? AND jewel_shop_item_master_id = ?",
			userID,
			definition.Master.Id,
		).
		First(&state).Error; err != nil {
		return nil, err
	}
	if state.CurrentPeriodKey != period.PeriodKey {
		purchaseCount := int32(0)
		if state.RepurchaseAt != nil && *state.RepurchaseAt > nowMs {
			purchaseCount = state.PurchaseCount
		}
		if err := tx.WithContext(ctx).Model(&userJewelShopStateRecord{}).
			Where(
				"user_id = ? AND jewel_shop_item_master_id = ?",
				userID,
				definition.Master.Id,
			).
			Updates(map[string]any{
				"current_period_key": period.PeriodKey,
				"purchase_count":     purchaseCount,
				"repurchase_at":      period.RepurchaseAt,
				"updated_at":         nowMs,
				"revision":           gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, err
		}
		state.CurrentPeriodKey = period.PeriodKey
		state.PurchaseCount = purchaseCount
		state.RepurchaseAt = period.RepurchaseAt
	}
	return &state, nil
}

// applyShopItemEffects applies non-inventory effects owned by special shop products.
func (s *Service) applyShopItemEffects(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	master *protocol.JewelShopItemMaster,
	nowMs int64,
) error {
	if master.ShopItemType != protocol.ShopItemTypes_MultiLiveDropBoost &&
		master.ShopItemType != protocol.ShopItemTypes_MultiLiveDropLimitUp {
		return nil
	}
	if master.ShopItemValue == nil || *master.ShopItemValue <= 0 {
		return &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	scheduleID := *master.ShopItemValue
	if md == nil || md.MultiLiveScheduleMaster == nil {
		return &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	if _, ok := md.MultiLiveScheduleMaster.Find(scheduleID); !ok {
		return &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	switch master.ShopItemType {
	case protocol.ShopItemTypes_MultiLiveDropBoost:
		var expiresAt *int64
		if master.EndDate != nil && !master.EndDate.IsZero() {
			value := master.EndDate.UnixMilli()
			expiresAt = &value
		}
		stateJSON := `{"source":"jewel_shop","effect":"multi_live_drop_boost"}`
		return tx.WithContext(ctx).Exec(`
			INSERT INTO user_bonuses (
				user_id, bonus_type, bonus_master_id, value,
				current_login_count, created_at,
				expires_at, state_json, updated_at, revision
			) VALUES (?, 4, ?, 1, 0, ?, ?, ?::jsonb, ?, 1)
			ON CONFLICT (user_id, bonus_type, bonus_master_id) DO UPDATE SET
				value = GREATEST(user_bonuses.value, 1),
				expires_at = COALESCE(EXCLUDED.expires_at, user_bonuses.expires_at),
				state_json = EXCLUDED.state_json,
				updated_at = EXCLUDED.updated_at,
				revision = user_bonuses.revision + 1
		`, userID, scheduleID, nowMs, expiresAt, stateJSON, nowMs).Error
	case protocol.ShopItemTypes_MultiLiveDropLimitUp:
		periodKey := fmt.Sprintf("schedule:%d", scheduleID)
		return tx.WithContext(ctx).Exec(`
			INSERT INTO live_drop_limits (
				user_id, drop_group_id, period_key, current_count, limit_count, updated_at
			) VALUES (?, ?, ?, 0, 30, ?)
			ON CONFLICT (user_id, drop_group_id, period_key) DO UPDATE SET
				limit_count = GREATEST(live_drop_limits.limit_count, 30),
				updated_at = EXCLUDED.updated_at
		`, userID, scheduleID, periodKey, nowMs).Error
	default:
		return nil
	}
}
