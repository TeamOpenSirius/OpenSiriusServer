package gacha

import (
	"context"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Gacha Reward Planning ///////////////////

// gachaResolveRewardPlan expands master, detail, and roll-count bonuses for one draw.
func gachaResolveRewardPlan(
	master *protocol.GachaMaster,
	detail *protocol.GachaDetailMaster,
	currentRollCount int64,
	prizeCount int32,
) gachaRewardPlan {
	plan := gachaRewardPlan{
		MasterBonuses: make([]ThingGrant, 0, len(master.BonusThings)),
		DetailBonuses: make([]ThingGrant, 0, len(detail.DetailBonusThings)),
		RollBonuses:   make([]ThingGrant, 0, len(master.RollBonuses)),
	}
	for _, bonus := range master.BonusThings {
		if bonus != nil && bonus.ThingQuantity > 0 {
			plan.MasterBonuses = append(plan.MasterBonuses, ThingGrant{
				Type:     bonus.ThingType,
				MasterID: bonus.ThingId,
				Quantity: int64(bonus.ThingQuantity) * int64(prizeCount),
			})
		}
	}
	for _, bonus := range detail.DetailBonusThings {
		if bonus != nil && bonus.ThingQuantity > 0 {
			plan.DetailBonuses = append(plan.DetailBonuses, ThingGrant{
				Type:     bonus.ThingType,
				MasterID: bonus.ThingId,
				Quantity: int64(bonus.ThingQuantity),
			})
		}
	}
	nextRollCount := currentRollCount + int64(prizeCount)
	for _, bonus := range master.RollBonuses {
		if bonus == nil || bonus.RollCount <= 0 ||
			int64(bonus.RollCount) <= currentRollCount ||
			int64(bonus.RollCount) > nextRollCount ||
			bonus.ThingQuantity <= 0 {
			continue
		}
		plan.RollBonuses = append(plan.RollBonuses, ThingGrant{
			Type:     bonus.ThingType,
			MasterID: bonus.ThingId,
			Quantity: int64(bonus.ThingQuantity),
		})
	}
	return plan
}

func (s *Service) grantGachaRewardPlan(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	plan gachaRewardPlan,
	nowMs int64,
) error {
	all := make(
		[]ThingGrant,
		0,
		len(plan.MasterBonuses)+len(plan.DetailBonuses)+len(plan.RollBonuses),
	)
	all = append(all, plan.MasterBonuses...)
	all = append(all, plan.DetailBonuses...)
	all = append(all, plan.RollBonuses...)
	for _, reward := range all {
		if _, err := s.GrantThing(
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
	return nil
}

/////////////////// Gacha Candidate Grants ///////////////////

func (s *Service) grantGachaCandidates(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	catalog *gachaCatalog,
	drawn []gachaDrawCandidate,
	nowMs int64,
) ([]*protocol.GachaThingResult, error) {
	out := make([]*protocol.GachaThingResult, 0, len(drawn))
	for _, entry := range drawn {
		candidate := entry.Candidate
		if candidate.Type == protocol.ThingTypes_Character {
			received, additional, err := s.grantGachaCharacter(
				ctx,
				tx,
				userID,
				md,
				catalog,
				candidate,
				nowMs,
			)
			if err != nil {
				return nil, err
			}
			out = append(out, &protocol.GachaThingResult{
				ReceivedThings:           received,
				AdditionalReceivedThings: additional,
			})
			continue
		}
		if candidate.Type == protocol.ThingTypes_Poster {
			result, err := s.grantGachaPoster(
				ctx,
				tx,
				userID,
				md,
				candidate,
				nowMs,
			)
			if err != nil {
				return nil, err
			}
			out = append(out, result)
			continue
		}
		received, err := s.GrantThing(
			ctx,
			tx,
			userID,
			md,
			candidate.Type,
			candidate.ThingMasterID,
			int64(candidate.Quantity),
			nowMs,
		)
		if err != nil {
			return nil, err
		}
		out = append(out, &protocol.GachaThingResult{
			ReceivedThings:           received,
			AdditionalReceivedThings: []*protocol.ReceivedThing{},
		})
	}
	return out, nil
}

func (s *Service) grantGachaCharacter(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	catalog *gachaCatalog,
	candidate gachaCandidate,
	nowMs int64,
) ([]*protocol.ReceivedThing, []*protocol.ReceivedThing, error) {
	acquired, err := s.acquireCharacterInstance(
		ctx,
		tx,
		userID,
		md,
		candidate.ThingMasterID,
		nowMs,
	)
	if err != nil {
		return nil, nil, err
	}
	received := make([]*protocol.ReceivedThing, 0, 2)
	if acquired {
		received = append(received, ReceivedThing(
			protocol.ThingTypes_Character,
			candidate.ThingMasterID,
			int64(candidate.Quantity),
		))
	} else {
		amount := int64(0)
		switch candidate.Rarity {
		case 2:
			amount = 1
		case 3:
			amount = 10
		case 4:
			amount = 100
		}
		if amount <= 0 {
			return nil, nil, &GachaRejectedError{
				Reason:     "character_duplicate_conversion_missing",
				StatusCode: 400,
			}
		}
		if _, err := s.GrantThing(
			ctx,
			tx,
			userID,
			md,
			protocol.ThingTypes_Item,
			140000,
			amount,
			nowMs,
		); err != nil {
			return nil, nil, err
		}
		received = append(received, ReceivedThingWithOriginal(
			protocol.ThingTypes_Item,
			140000,
			amount,
			protocol.ThingTypes_Character,
			candidate.ThingMasterID,
		))
		if candidate.Rarity == 4 {
			daiPieceID := FindCharacterPieceItemMasterID(
				md,
				candidate.ThingMasterID,
				protocol.TalentBloomItemTypes_ActorDaiPiece,
			)
			if daiPieceID > 0 {
				if _, err := s.GrantThing(
					ctx,
					tx,
					userID,
					md,
					protocol.ThingTypes_Item,
					daiPieceID,
					40,
					nowMs,
				); err != nil {
					return nil, nil, err
				}
				received = append(received, ReceivedThingWithOriginal(
					protocol.ThingTypes_Item,
					daiPieceID,
					40,
					protocol.ThingTypes_Character,
					candidate.ThingMasterID,
				))
			}
		}
	}

	additional := make([]*protocol.ReceivedThing, 0, 1)
	if candidate.Rarity == 4 &&
		catalog.Master.CardType == protocol.GachaCardTypes_Character {
		pieceID := FindCharacterPieceItemMasterID(
			md,
			candidate.ThingMasterID,
			protocol.TalentBloomItemTypes_ActorPiece,
		)
		if pieceID > 0 {
			amount := int64(100)
			if candidate.PickupOrder != nil {
				amount = 400
			}
			items, err := s.GrantThing(
				ctx,
				tx,
				userID,
				md,
				protocol.ThingTypes_Item,
				pieceID,
				amount,
				nowMs,
			)
			if err != nil {
				return nil, nil, err
			}
			additional = append(additional, items...)
		}
	}
	return received, additional, nil
}

func (s *Service) grantGachaPoster(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	candidate gachaCandidate,
	nowMs int64,
) (*protocol.GachaThingResult, error) {
	primary, additional, wasNew, costumeMasterID, err := s.grantPosterCopy(
		ctx,
		tx,
		userID,
		md,
		candidate.ThingMasterID,
		nowMs,
	)
	if err != nil {
		return nil, err
	}
	if wasNew {
		for copyIndex := int64(1); copyIndex < int64(candidate.Quantity); copyIndex++ {
			if _, _, _, _, err := s.grantPosterCopy(
				ctx,
				tx,
				userID,
				md,
				candidate.ThingMasterID,
				nowMs,
			); err != nil {
				return nil, err
			}
		}
		return &protocol.GachaThingResult{
			ReceivedThings: []*protocol.ReceivedThing{
				ReceivedThing(
					protocol.ThingTypes_Poster,
					candidate.ThingMasterID,
					int64(candidate.Quantity),
				),
			},
			AdditionalReceivedThings: []*protocol.ReceivedThing{},
			MovieCostumeMasterId:     costumeMasterID,
		}, nil
	}
	if primary.Type == protocol.ThingTypes_Poster && primary.AfterPhase != nil {
		primary.Quantity = candidate.Quantity
	}
	return &protocol.GachaThingResult{
		ReceivedThings:           []*protocol.ReceivedThing{primary},
		AdditionalReceivedThings: additional,
		MovieCostumeMasterId:     costumeMasterID,
	}, nil
}

/////////////////// Roll Result Construction ///////////////////

func gachaBuildRollResult(
	detailID int64,
	results []*protocol.GachaThingResult,
	plan gachaRewardPlan,
) *protocol.GachaRollResult {
	return &protocol.GachaRollResult{
		MGachaMasterId:            detailID,
		ReceivedThings:            results,
		ReceivedBonusThings:       gachaPlanReceivedThings(plan.MasterBonuses),
		ReceivedDetailBonusThings: gachaPlanReceivedThings(plan.DetailBonuses),
		ReceivedRollBonusThings:   gachaPlanReceivedThings(plan.RollBonuses),
	}
}

func gachaPlanReceivedThings(
	requests []ThingGrant,
) []*protocol.ReceivedThing {
	if len(requests) == 0 {
		return []*protocol.ReceivedThing{}
	}
	type key struct {
		Type     protocol.ThingTypes
		MasterID int64
	}
	order := make([]key, 0, len(requests))
	totals := make(map[key]int64, len(requests))
	for _, request := range requests {
		key := key{Type: request.Type, MasterID: request.MasterID}
		if _, ok := totals[key]; !ok {
			order = append(order, key)
		}
		totals[key] += request.Quantity
	}
	out := make([]*protocol.ReceivedThing, 0, len(order))
	for _, key := range order {
		out = append(out, ReceivedThing(key.Type, key.MasterID, totals[key]))
	}
	return out
}
