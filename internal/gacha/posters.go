package gacha

import (
	"context"
	"errors"
	"fmt"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Poster Grants ///////////////////

// grantPosters grants a quantity of poster copies through the normal phase rules.
func (s *Service) grantPosters(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	masterID, quantity, nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	if md == nil || md.PosterMaster == nil {
		return nil, fmt.Errorf("poster master table missing")
	}
	out := make([]*protocol.ReceivedThing, 0)
	for index := int64(0); index < quantity; index++ {
		primary, _, _, _, err := s.grantPosterCopy(
			ctx,
			tx,
			userID,
			md,
			masterID,
			nowMs,
		)
		if err != nil {
			return nil, err
		}
		out = append(out, primary)
	}
	return out, nil
}

// grantPosterCopy grants one poster, breakthrough, duplicate conversion, or costume unlock.
func (s *Service) grantPosterCopy(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	masterID, nowMs int64,
) (*protocol.ReceivedThing, []*protocol.ReceivedThing, bool, *int64, error) {
	if md == nil || md.PosterMaster == nil {
		return nil, nil, false, nil, fmt.Errorf("poster master table missing")
	}
	master, ok := md.PosterMaster.Find(masterID)
	if !ok {
		return nil, nil, false, nil, fmt.Errorf("poster master missing master_id=%d", masterID)
	}

	var poster gachaShopPosterInstanceRecord
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND poster_master_id = ?", userID, masterID).
		Order("id").
		First(&poster).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO poster_instances (
				user_id, poster_master_id, level, experience,
				acquired_at, updated_at, revision
			) VALUES (?, ?, 1, 0, ?, ?, 1)
		`, userID, masterID, nowMs, nowMs).Error; err != nil {
			return nil, nil, false, nil, err
		}
		costumeMasterID, err := s.unlockPosterCostumes(
			ctx,
			tx,
			userID,
			&master,
			0,
			nowMs,
		)
		if err != nil {
			return nil, nil, false, nil, err
		}
		return ReceivedThing(protocol.ThingTypes_Poster, masterID, 1),
			[]*protocol.ReceivedThing{},
			true,
			costumeMasterID,
			nil
	}
	if err != nil {
		return nil, nil, false, nil, err
	}

	maxPhase := int32(4)
	if master.PosterBreakthroughMaxPhase != nil {
		maxPhase = *master.PosterBreakthroughMaxPhase
	}
	if poster.BreakthroughPhase < maxPhase {
		previousPhase := poster.BreakthroughPhase
		afterPhase := previousPhase + 1
		if err := tx.WithContext(ctx).Model(&gachaShopPosterInstanceRecord{}).
			Where("id = ?", poster.ID).
			Updates(map[string]any{
				"breakthrough_phase": afterPhase,
				"updated_at":         nowMs,
				"revision":           gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, nil, false, nil, err
		}
		additional := make([]*protocol.ReceivedThing, 0)
		for _, reward := range posterPhaseItemGrants(&master, previousPhase, afterPhase) {
			if _, err := s.GrantThing(
				ctx,
				tx,
				userID,
				md,
				protocol.ThingTypes_Item,
				reward.MasterID,
				reward.Quantity,
				nowMs,
			); err != nil {
				return nil, nil, false, nil, err
			}
			additional = append(additional, ReceivedThingWithOriginal(
				protocol.ThingTypes_Item,
				reward.MasterID,
				reward.Quantity,
				protocol.ThingTypes_Poster,
				masterID,
			))
		}
		costumeMasterID, err := s.unlockPosterCostumes(
			ctx,
			tx,
			userID,
			&master,
			afterPhase,
			nowMs,
		)
		if err != nil {
			return nil, nil, false, nil, err
		}
		received := ReceivedThing(protocol.ThingTypes_Poster, masterID, 1)
		received.AfterPhase = &afterPhase
		return received, additional, false, costumeMasterID, nil
	}

	var itemID, amount int64
	switch master.Rarity {
	case protocol.PossessionRarities_R:
		itemID, amount = 130063, 5
	case protocol.PossessionRarities_SR:
		itemID, amount = 130064, 5
	case protocol.PossessionRarities_SSR:
		itemID, amount = 130064, 50
	}
	if itemID <= 0 {
		return nil, nil, false, nil, fmt.Errorf(
			"poster duplicate conversion missing poster_master_id=%d",
			masterID,
		)
	}
	if _, err := s.GrantThing(
		ctx,
		tx,
		userID,
		md,
		protocol.ThingTypes_Item,
		itemID,
		amount,
		nowMs,
	); err != nil {
		return nil, nil, false, nil, err
	}
	return ReceivedThingWithOriginal(
			protocol.ThingTypes_Item,
			itemID,
			amount,
			protocol.ThingTypes_Poster,
			masterID,
		),
		[]*protocol.ReceivedThing{},
		false,
		nil,
		nil
}

/////////////////// Poster Phase And Costume Rewards ///////////////////

// posterPhaseItemGrants aggregates item rewards crossed by a breakthrough phase change.
func posterPhaseItemGrants(
	master *protocol.PosterMaster,
	previousPhase, phaseTo int32,
) []ThingGrant {
	if master == nil {
		return nil
	}
	order := make([]int64, 0)
	totals := make(map[int64]int64)
	for _, costume := range master.Costumes {
		if costume == nil ||
			costume.Phase <= previousPhase ||
			costume.Phase > phaseTo ||
			costume.ItemMasterId == nil ||
			*costume.ItemMasterId <= 0 ||
			costume.Quantity <= 0 {
			continue
		}
		itemID := *costume.ItemMasterId
		if _, ok := totals[itemID]; !ok {
			order = append(order, itemID)
		}
		totals[itemID] += int64(costume.Quantity)
	}
	out := make([]ThingGrant, 0, len(order))
	for _, itemID := range order {
		out = append(out, ThingGrant{
			Type:     protocol.ThingTypes_Item,
			MasterID: itemID,
			Quantity: totals[itemID],
		})
	}
	return out
}

func (s *Service) unlockPosterCostumes(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	master *protocol.PosterMaster,
	phase int32,
	nowMs int64,
) (*int64, error) {
	if master == nil {
		return nil, nil
	}
	seen := make(map[int64]struct{})
	var first *int64
	for _, costume := range master.Costumes {
		if costume == nil ||
			costume.Phase > phase ||
			costume.CostumeMasterId == nil ||
			*costume.CostumeMasterId <= 0 {
			continue
		}
		costumeMasterID := *costume.CostumeMasterId
		if _, ok := seen[costumeMasterID]; ok {
			continue
		}
		seen[costumeMasterID] = struct{}{}
		if first == nil {
			value := costumeMasterID
			first = &value
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO costume_instances (
				user_id, costume_master_id, acquired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT (user_id, costume_master_id) DO NOTHING
		`, userID, costumeMasterID, nowMs, nowMs).Error; err != nil {
			return nil, err
		}
	}
	return first, nil
}
