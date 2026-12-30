package gacha

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Gacha State Mutations ///////////////////

func (s *Service) ensureGachaStateForUpdate(
	ctx context.Context,
	tx *gorm.DB,
	userID, masterID int64,
	nowMs int64,
) (*gachaStateRecord, error) {
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO gacha_states (
			user_id, gacha_master_id, draw_count, last_draw_at,
			state_json, updated_at, revision
		) VALUES (?, ?, 0, NULL, NULL, ?, 1)
		ON CONFLICT (user_id, gacha_master_id) DO NOTHING
	`, userID, masterID, nowMs).Error; err != nil {
		return nil, err
	}
	var row gachaStateRecord
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND gacha_master_id = ?", userID, masterID).
		First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Service) writeGachaStateAfterDraw(
	ctx context.Context,
	tx *gorm.DB,
	userID, masterID int64,
	state *gachaStateRecord,
	prizeCount int32,
	nowMs int64,
) (int64, error) {
	newCount := state.DrawCount + int64(prizeCount)
	if err := tx.WithContext(ctx).Model(&gachaStateRecord{}).
		Where("user_id = ? AND gacha_master_id = ?", userID, masterID).
		Updates(map[string]any{
			"draw_count":   newCount,
			"last_draw_at": nowMs,
			"updated_at":   nowMs,
			"revision":     gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return 0, err
	}
	return newCount, nil
}

// validateGachaRollLimits enforces daily and overall detail roll limits.
func (s *Service) validateGachaRollLimits(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	detail *protocol.GachaDetailMaster,
	periodKey string,
) error {
	dailyLimit := int64(0)
	if detail.DailyRollLimit != nil && *detail.DailyRollLimit > 0 {
		dailyLimit = int64(*detail.DailyRollLimit)
	}
	overallLimit := int64(0)
	if detail.OverallRollLimit != nil && *detail.OverallRollLimit > 0 {
		overallLimit = int64(*detail.OverallRollLimit)
	}
	if dailyLimit == 0 && overallLimit == 0 {
		return nil
	}
	var state gachaDetailRollStateRecord
	err := tx.WithContext(ctx).
		Where("user_id = ? AND gacha_detail_master_id = ?", userID, detail.Id).
		First(&state).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if dailyLimit > 0 && state.DailyPeriodKey != nil &&
		*state.DailyPeriodKey == periodKey && state.DailyRollCount >= dailyLimit {
		return &GachaRejectedError{Reason: "daily_roll_limit_reached", StatusCode: 400}
	}
	if overallLimit > 0 && state.OverallRollCount >= overallLimit {
		return &GachaRejectedError{Reason: "overall_roll_limit_reached", StatusCode: 400}
	}
	return nil
}

/////////////////// Gacha Cost Handling ///////////////////

// consumeGachaCost deducts the configured ticket or jewel cost atomically.
func (s *Service) consumeGachaCost(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	detail *protocol.GachaDetailMaster,
	nowMs int64,
) (gachaCost, error) {
	if detail.IsFree {
		return gachaCost{}, nil
	}
	ticketID := int64(0)
	if detail.RequiredTicketMItemId != nil {
		ticketID = *detail.RequiredTicketMItemId
	}
	ticketCount := int64(0)
	if detail.RequiredTicketQuantity != nil {
		ticketCount = int64(*detail.RequiredTicketQuantity)
	}
	if ticketID > 0 || ticketCount > 0 {
		if ticketID <= 0 || ticketCount <= 0 {
			return gachaCost{}, &GachaRejectedError{Reason: "ticket_cost_missing", StatusCode: 400}
		}
		var stack gachaShopItemStackRecord
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"user_id = ? AND item_type = ? AND item_master_id = ?",
				userID,
				itemTypeThing,
				ticketID,
			).
			First(&stack).Error
		if errors.Is(err, gorm.ErrRecordNotFound) ||
			err == nil && stack.Quantity < ticketCount {
			return gachaCost{}, &GachaRejectedError{Reason: "insufficient_ticket", StatusCode: 400}
		}
		if err != nil {
			return gachaCost{}, err
		}
		if err := tx.WithContext(ctx).Model(&gachaShopItemStackRecord{}).
			Where(
				"user_id = ? AND item_type = ? AND item_master_id = ?",
				userID,
				itemTypeThing,
				ticketID,
			).
			Updates(map[string]any{
				"quantity":   stack.Quantity - ticketCount,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return gachaCost{}, err
		}
		return gachaCost{TicketMasterID: &ticketID, TicketCount: ticketCount}, nil
	}
	paidAmount := int64(0)
	if detail.PaidJewelAmount != nil && *detail.PaidJewelAmount > 0 {
		paidAmount = int64(*detail.PaidJewelAmount)
	}
	if paidAmount > 0 {
		if err := s.DeductWallet(
			ctx,
			tx,
			userID,
			currencyTypeJewel,
			true,
			paidAmount,
			nowMs,
		); err != nil {
			return gachaCost{}, err
		}
		return gachaCost{PaidUsed: paidAmount}, nil
	}
	freeAmount := int64(0)
	if detail.FreeJewelAmount != nil && *detail.FreeJewelAmount > 0 {
		freeAmount = int64(*detail.FreeJewelAmount)
	}
	if freeAmount <= 0 {
		return gachaCost{}, &GachaRejectedError{Reason: "invalid_jewel_cost", StatusCode: 400}
	}
	var wallet model.AssetWallet
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyTypeJewel).
		First(&wallet).Error
	if errors.Is(err, gorm.ErrRecordNotFound) ||
		err == nil && wallet.PaidAmount+wallet.FreeAmount < freeAmount {
		return gachaCost{}, &GachaRejectedError{Reason: "insufficient_jewel", StatusCode: 400}
	}
	if err != nil {
		return gachaCost{}, err
	}
	freeUsed := minInt64(wallet.FreeAmount, freeAmount)
	paidUsed := freeAmount - freeUsed
	if err := tx.WithContext(ctx).Model(&model.AssetWallet{}).
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyTypeJewel).
		Updates(map[string]any{
			"free_amount": wallet.FreeAmount - freeUsed,
			"paid_amount": wallet.PaidAmount - paidUsed,
			"updated_at":  nowMs,
			"revision":    gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return gachaCost{}, err
	}
	return gachaCost{PaidUsed: paidUsed, FreeUsed: freeUsed}, nil
}

func (s *Service) incrementGachaDetailUsage(
	ctx context.Context,
	tx *gorm.DB,
	userID, detailID int64,
	periodKey string,
	nowMs int64,
) error {
	return tx.WithContext(ctx).Exec(`
		INSERT INTO gacha_detail_roll_states (
			user_id, gacha_detail_master_id, daily_period_key, daily_roll_count,
			overall_roll_count, last_rolled_at, updated_at, revision
		) VALUES (?, ?, ?, 1, 1, ?, ?, 1)
		ON CONFLICT (user_id, gacha_detail_master_id) DO UPDATE SET
			daily_roll_count = CASE
				WHEN gacha_detail_roll_states.daily_period_key = EXCLUDED.daily_period_key
				THEN gacha_detail_roll_states.daily_roll_count + 1
				ELSE 1
			END,
			daily_period_key = EXCLUDED.daily_period_key,
			overall_roll_count = gacha_detail_roll_states.overall_roll_count + 1,
			last_rolled_at = EXCLUDED.last_rolled_at,
			updated_at = EXCLUDED.updated_at,
			revision = gacha_detail_roll_states.revision + 1
	`, userID, detailID, periodKey, nowMs, nowMs).Error
}

/////////////////// Draw Persistence ///////////////////

func (s *Service) insertGachaDraw(
	ctx context.Context,
	tx *gorm.DB,
	operationID string,
	userID, gachaMasterID, detailID int64,
	prizeCount int32,
	cost gachaCost,
	drawn []gachaDrawCandidate,
	result *protocol.GachaRollResult,
	nowMs int64,
) error {
	resultRaw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	requestRaw, _ := json.Marshal(map[string]any{"gachaDetailMasterId": detailID})
	resultJSON := string(resultRaw)
	requestJSON := string(requestRaw)
	draw := gachaDrawRecord{
		OperationID:         operationID,
		UserID:              userID,
		GachaMasterID:       gachaMasterID,
		GachaDetailMasterID: detailID,
		DrawCount:           int64(prizeCount),
		PaidCurrencyUsed:    cost.PaidUsed,
		FreeCurrencyUsed:    cost.FreeUsed,
		TicketMasterID:      cost.TicketMasterID,
		TicketCount:         cost.TicketCount,
		CreatedAt:           nowMs,
		RequestJSON:         &requestJSON,
		ResultJSON:          &resultJSON,
	}
	if err := tx.WithContext(ctx).Create(&draw).Error; err != nil {
		return err
	}
	rows := make([]gachaDrawResultRecord, 0, len(drawn))
	for index, entry := range drawn {
		rarity := int32(entry.Candidate.Rarity)
		rows = append(rows, gachaDrawResultRecord{
			DrawID:         draw.ID,
			Sequence:       int32(index + 1),
			ResultType:     int32(entry.Candidate.Type),
			ResultMasterID: entry.Candidate.ThingMasterID,
			Rarity:         &rarity,
			IsGuaranteed:   entry.IsGuaranteed,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.WithContext(ctx).Create(&rows).Error
}
