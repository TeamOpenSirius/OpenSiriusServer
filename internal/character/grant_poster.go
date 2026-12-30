package character

import (
	"context"
	"errors"
	"fmt"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Poster and Trophy Thing Grants ///////////////////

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
			ctx, tx, userID, md, masterID, nowMs,
		)
		if err != nil {
			return nil, err
		}
		out = append(out, primary)
	}
	return out, nil
}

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

	var poster grantPosterRecord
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
		costumeMasterID, err := s.unlockGrantPosterCostumes(
			ctx, tx, userID, &master, 0, nowMs,
		)
		if err != nil {
			return nil, nil, false, nil, err
		}
		return receivedThing(protocol.ThingTypes_Poster, masterID, 1),
			[]*protocol.ReceivedThing{}, true, costumeMasterID, nil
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
		if err := tx.WithContext(ctx).Model(&grantPosterRecord{}).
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
			if _, err := s.grantThing(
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
			additional = append(additional, receivedThingWithOriginal(
				protocol.ThingTypes_Item,
				reward.MasterID,
				reward.Quantity,
				protocol.ThingTypes_Poster,
				masterID,
			))
		}
		costumeMasterID, err := s.unlockGrantPosterCostumes(
			ctx, tx, userID, &master, afterPhase, nowMs,
		)
		if err != nil {
			return nil, nil, false, nil, err
		}
		received := receivedThing(protocol.ThingTypes_Poster, masterID, 1)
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
	if _, err := s.grantThing(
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
	return receivedThingWithOriginal(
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

func (s *Service) unlockGrantPosterCostumes(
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

func (s *Service) grantTrophy(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	trophyMasterID, nowMs int64,
) error {
	if md == nil || md.TrophyMaster == nil {
		return fmt.Errorf("trophy master table missing")
	}
	master, ok := md.TrophyMaster.Find(trophyMasterID)
	if !ok {
		return fmt.Errorf("trophy master missing master_id=%d", trophyMasterID)
	}
	var existing int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT 1
		FROM user_trophies
		WHERE user_id = ? AND trophy_master_id = ?
		LIMIT 1
	`, userID, trophyMasterID).Scan(&existing).Error; err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	var protocolID int64
	if err := tx.WithContext(ctx).Raw(
		"SELECT nextval('protocol_object_id_sequence')",
	).Scan(&protocolID).Error; err != nil {
		return err
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO user_trophies (
			user_id, protocol_object_id, trophy_master_id,
			trophy_group_master_id, current_order,
			acquired_at, updated_at, revision
		) VALUES (?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id, trophy_master_id) DO NOTHING
	`, userID, protocolID, trophyMasterID,
		master.TrophyGroupMasterId, master.Order, nowMs, nowMs).Error
}

func posterPhaseItemGrants(
	master *protocol.PosterMaster,
	previousPhase, phaseTo int32,
) []phaseItemGrant {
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
	out := make([]phaseItemGrant, 0, len(order))
	for _, itemID := range order {
		out = append(out, phaseItemGrant{
			Type:     protocol.ThingTypes_Item,
			MasterID: itemID,
			Quantity: totals[itemID],
		})
	}
	return out
}

func supportsThingGrant(
	md *protocol.MasterDatabase,
	thingType protocol.ThingTypes,
	masterID, quantity int64,
) bool {
	if quantity <= 0 || md == nil {
		return false
	}
	switch thingType {
	case protocol.ThingTypes_Jewel, protocol.ThingTypes_Coin, protocol.ThingTypes_Stamina:
		return masterID == 0
	case protocol.ThingTypes_Item:
		if masterID <= 0 || md.ItemMaster == nil {
			return false
		}
		_, ok := md.ItemMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Character:
		if masterID <= 0 || md.CharacterMaster == nil {
			return false
		}
		_, ok := md.CharacterMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Poster:
		if masterID <= 0 || md.PosterMaster == nil {
			return false
		}
		_, ok := md.PosterMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Costume:
		if masterID <= 0 || quantity != 1 || md.CostumeMaster == nil {
			return false
		}
		_, ok := md.CostumeMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Accessory:
		if masterID <= 0 || md.AccessoryMaster == nil {
			return false
		}
		_, ok := md.AccessoryMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Trophy:
		if masterID <= 0 || md.TrophyMaster == nil {
			return false
		}
		_, ok := md.TrophyMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_NameColor:
		if masterID <= 0 || md.NameColorMaster == nil {
			return false
		}
		_, ok := md.NameColorMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Decoration:
		if masterID <= 0 || md.DecorationMaster == nil {
			return false
		}
		_, ok := md.DecorationMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_AlbumTheme:
		if masterID <= 0 || md.AlbumThemeMaster == nil {
			return false
		}
		_, ok := md.AlbumThemeMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Stamp:
		if masterID <= 0 || md.StampMaster == nil {
			return false
		}
		_, ok := md.StampMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Nameplate:
		if masterID <= 0 || md.NameplateMaster == nil {
			return false
		}
		_, ok := md.NameplateMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_NameBaseColor:
		if masterID <= 0 || md.NameBaseColorMaster == nil {
			return false
		}
		_, ok := md.NameBaseColorMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_IconFrame:
		if masterID <= 0 || md.IconFrameMaster == nil {
			return false
		}
		_, ok := md.IconFrameMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_HomeSkin:
		if masterID <= 0 || md.HomeSkinMaster == nil {
			return false
		}
		_, ok := md.HomeSkinMaster.Find(masterID)
		return ok
	default:
		return false
	}
}

type grantPosterRecord struct {
	ID                int64 `gorm:"column:id;primaryKey"`
	PosterMasterID    int64 `gorm:"column:poster_master_id"`
	BreakthroughPhase int32 `gorm:"column:breakthrough_phase"`
}

type phaseItemGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int64
	LineupID int64
}
