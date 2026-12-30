package gacha

import (
	"context"
	"errors"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RollRoulette executes a transactional roulette spin and persists its state.
func (s *Service) RollRoulette(
	ctx context.Context,
	userID, rouletteMasterID int64,
	rollCount int32,
) (*protocol.RouletteRollResult, error) {
	if userID <= 0 {
		return nil, &DomainStateError{Reason: "invalid_user_id", StatusCode: 400}
	}
	if rouletteMasterID <= 0 {
		return nil, &DomainStateError{Reason: "invalid_request", StatusCode: 400}
	}
	if rollCount <= 0 || rollCount > rouletteMaxRollCount {
		return nil, &DomainStateError{Reason: "invalid_roll_count", StatusCode: 400}
	}
	md := s.MasterData.Current()
	if md == nil || md.RouletteMaster == nil {
		return nil, &DomainStateError{
			Reason:     "roulette_master_not_found",
			StatusCode: 404,
		}
	}
	master, ok := md.RouletteMaster.Find(rouletteMasterID)
	if !ok || master.Id <= 0 {
		return nil, &DomainStateError{
			Reason:     "roulette_master_not_found",
			StatusCode: 404,
		}
	}
	prizes := make([]*protocol.RoulettePrizeMaster, 0, len(master.Prizes))
	for _, prize := range master.Prizes {
		if prize != nil && prize.Id > 0 {
			prizes = append(prizes, prize)
		}
	}
	if len(prizes) == 0 {
		return nil, &DomainStateError{Reason: "roulette_prizes_missing", StatusCode: 422}
	}
	sort.Slice(prizes, func(i, j int) bool { return prizes[i].Slot < prizes[j].Slot })
	if master.RouletteTicketItemMasterId <= 0 || master.RequiredTicketQuantity <= 0 {
		return nil, &DomainStateError{
			Reason:     "roulette_ticket_cost_missing",
			StatusCode: 422,
		}
	}
	totalTicketCost := int64(master.RequiredTicketQuantity) * int64(rollCount)
	var pointItemMasterID int64
	if master.RouletteEventMasterId > 0 && md.RouletteEventMaster != nil {
		if event, ok := md.RouletteEventMaster.Find(master.RouletteEventMasterId); ok {
			pointItemMasterID = event.RoulettePointItemMasterId
		}
	}
	nowMs := s.nowUTC().UnixMilli()
	results := make([]*protocol.RollResult, 0, rollCount)
	err := s.withTx(ctx, func(tx *gorm.DB) error {
		var ticket gachaShopItemStackRecord
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"user_id = ? AND item_type = ? AND item_master_id = ?",
				userID,
				itemTypeThing,
				master.RouletteTicketItemMasterId,
			).
			First(&ticket).Error
		if errors.Is(err, gorm.ErrRecordNotFound) ||
			err == nil && ticket.Quantity < totalTicketCost {
			return &DomainStateError{Reason: "insufficient_ticket", StatusCode: 409}
		}
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&gachaShopItemStackRecord{}).
			Where(
				"user_id = ? AND item_type = ? AND item_master_id = ?",
				userID,
				itemTypeThing,
				master.RouletteTicketItemMasterId,
			).
			Updates(map[string]any{
				"quantity":   ticket.Quantity - totalTicketCost,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		state, err := s.ensureRouletteStateForUpdate(
			ctx,
			tx,
			userID,
			rouletteMasterID,
			nowMs,
		)
		if err != nil {
			return err
		}
		beforeCount := state.RollCount
		afterCount := beforeCount + int64(rollCount)
		grantRequests := make(
			[]ThingGrant,
			0,
			int(rollCount)+len(master.RollRewards),
		)
		for index := int32(0); index < rollCount; index++ {
			prize := prizes[randomIndex(len(prizes))]
			results = append(results, &protocol.RollResult{
				RollOrder:             index,
				SelectedSlot:          prize.Slot,
				RoulettePrizeMasterId: prize.Id,
			})
			if prize.AcquirePrizeThing != nil && prize.AcquirePrizeThing.ThingQuantity > 0 {
				grantRequests = append(grantRequests, ThingGrant{
					Type:     prize.AcquirePrizeThing.ThingType,
					MasterID: prize.AcquirePrizeThing.ThingId,
					Quantity: int64(prize.AcquirePrizeThing.ThingQuantity),
				})
			} else if prize.AcquirePointQuantity != nil &&
				*prize.AcquirePointQuantity > 0 &&
				pointItemMasterID > 0 {
				grantRequests = append(grantRequests, ThingGrant{
					Type:     protocol.ThingTypes_Item,
					MasterID: pointItemMasterID,
					Quantity: int64(*prize.AcquirePointQuantity),
				})
			}
		}
		for _, tier := range master.RollRewards {
			if tier == nil || tier.RollCount <= 0 {
				continue
			}
			threshold := int64(tier.RollCount)
			if threshold <= beforeCount || threshold > afterCount {
				continue
			}
			for _, reward := range tier.Rewards {
				if reward != nil && reward.ThingQuantity > 0 {
					grantRequests = append(grantRequests, ThingGrant{
						Type:     reward.ThingType,
						MasterID: reward.ThingId,
						Quantity: int64(reward.ThingQuantity),
					})
				}
			}
		}
		for _, request := range grantRequests {
			if _, err := s.GrantThing(
				ctx,
				tx,
				userID,
				md,
				request.Type,
				request.MasterID,
				request.Quantity,
				nowMs,
			); err != nil {
				return err
			}
		}
		return tx.WithContext(ctx).Model(&userRouletteStateRecord{}).
			Where("user_id = ? AND roulette_master_id = ?", userID, rouletteMasterID).
			Updates(map[string]any{
				"roll_count": afterCount,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error
	})
	if err != nil {
		return nil, err
	}
	return &protocol.RouletteRollResult{RollResults: results}, nil
}

/////////////////// Roulette State ///////////////////

// ensureRouletteStateForUpdate creates and locks the per-banner roulette state.
func (s *Service) ensureRouletteStateForUpdate(
	ctx context.Context,
	tx *gorm.DB,
	userID, rouletteMasterID, nowMs int64,
) (*userRouletteStateRecord, error) {
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO user_roulette_states (
			user_id, roulette_master_id, roll_count, updated_at, revision
		) VALUES (?, ?, 0, ?, 1)
		ON CONFLICT (user_id, roulette_master_id) DO NOTHING
	`, userID, rouletteMasterID, nowMs).Error; err != nil {
		return nil, err
	}
	var row userRouletteStateRecord
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND roulette_master_id = ?", userID, rouletteMasterID).
		First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}
