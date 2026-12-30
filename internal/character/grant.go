package character

import (
	"context"
	"fmt"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Thing Grant Core Operations ///////////////////

func (s *Service) grantThing(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	thingType protocol.ThingTypes,
	masterID int64,
	quantity int64,
	nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	if quantity <= 0 {
		return []*protocol.ReceivedThing{}, nil
	}
	if !supportsThingGrant(md, thingType, masterID, quantity) {
		return nil, fmt.Errorf("unsupported reward type=%d master_id=%d quantity=%d", thingType, masterID, quantity)
	}
	switch thingType {
	case protocol.ThingTypes_Jewel:
		if err := s.addWallet(ctx, tx, userID, currencyTypeJewel, false, quantity, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Coin:
		if err := s.addWallet(ctx, tx, userID, currencyTypeCoin, false, quantity, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Stamina:
		if err := tx.WithContext(ctx).Table("user_profiles").
			Where("user_id = ?", userID).
			Updates(map[string]any{
				"current_stamina": gorm.Expr("current_stamina + ?", quantity),
				"updated_at":      nowMs,
				"revision":        gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Item:
		if err := s.addItemStack(ctx, tx, userID, itemTypeThing, masterID, quantity, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Character:
		return s.grantCharacters(ctx, tx, userID, md, masterID, quantity, nowMs)
	case protocol.ThingTypes_Poster:
		return s.grantPosters(ctx, tx, userID, md, masterID, quantity, nowMs)
	case protocol.ThingTypes_Trophy:
		if err := s.grantTrophy(ctx, tx, userID, md, masterID, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Costume:
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO costume_instances (
				user_id, costume_master_id, acquired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT (user_id, costume_master_id) DO NOTHING
		`, userID, masterID, nowMs, nowMs).Error; err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Accessory:
		for index := int64(0); index < quantity; index++ {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO accessory_instances (
					user_id, accessory_master_id, level, experience, locked,
					acquired_at, updated_at, revision, favorite
				) VALUES (?, ?, 1, 0, false, ?, ?, 1, false)
			`, userID, masterID, nowMs, nowMs).Error; err != nil {
				return nil, err
			}
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	default:
		if err := s.addUniqueItemStack(ctx, tx, userID, int32(thingType), masterID, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	}
}

func (s *Service) addWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
	paid bool,
	amount int64,
	nowMs int64,
) error {
	if amount <= 0 {
		return nil
	}
	paidAmount := int64(0)
	freeAmount := amount
	if paid {
		paidAmount = amount
		freeAmount = 0
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_wallets (
			user_id, currency_type, currency_master_id,
			paid_amount, free_amount, updated_at, revision
		) VALUES (?, ?, 0, ?, ?, ?, 1)
		ON CONFLICT (user_id, currency_type, currency_master_id) DO UPDATE SET
			paid_amount = asset_wallets.paid_amount + EXCLUDED.paid_amount,
			free_amount = asset_wallets.free_amount + EXCLUDED.free_amount,
			updated_at = EXCLUDED.updated_at,
			revision = asset_wallets.revision + 1
	`, userID, currencyType, paidAmount, freeAmount, nowMs).Error
}

func (s *Service) addItemStack(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	itemType int32,
	itemMasterID, quantity, nowMs int64,
) error {
	if itemMasterID <= 0 || quantity <= 0 {
		return fmt.Errorf("invalid item grant item_type=%d item_master_id=%d quantity=%d", itemType, itemMasterID, quantity)
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_item_stacks (
			user_id, item_type, item_master_id, quantity,
			acquired_at, updated_at, revision, protocol_object_id
		) VALUES (?, ?, ?, ?, ?, ?, 1, 0)
		ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
			quantity = asset_item_stacks.quantity + EXCLUDED.quantity,
			updated_at = EXCLUDED.updated_at,
			revision = asset_item_stacks.revision + 1
	`, userID, itemType, itemMasterID, quantity, nowMs, nowMs).Error
}

func (s *Service) addUniqueItemStack(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	itemType int32,
	itemMasterID, nowMs int64,
) error {
	if itemMasterID <= 0 {
		return fmt.Errorf(
			"invalid item grant item_type=%d item_master_id=%d",
			itemType,
			itemMasterID,
		)
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_item_stacks (
			user_id, item_type, item_master_id, quantity,
			acquired_at, updated_at, revision, protocol_object_id
		) VALUES (?, ?, ?, 1, ?, ?, 1, 0)
		ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
			quantity = GREATEST(asset_item_stacks.quantity, 1),
			updated_at = EXCLUDED.updated_at,
			revision = asset_item_stacks.revision + 1
	`, userID, itemType, itemMasterID, nowMs, nowMs).Error
}

/////////////////// Character Thing Grants ///////////////////

func (s *Service) grantCharacters(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	masterID, quantity, nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	out := make([]*protocol.ReceivedThing, 0)
	for index := int64(0); index < quantity; index++ {
		acquired, err := s.acquireCharacterInstance(ctx, tx, userID, md, masterID, nowMs)
		if err != nil {
			return nil, err
		}
		if acquired {
			out = append(out, receivedThing(protocol.ThingTypes_Character, masterID, 1))
			continue
		}
		if md.CharacterMaster == nil {
			return nil, fmt.Errorf("character master missing master_id=%d", masterID)
		}
		characterMaster, ok := md.CharacterMaster.Find(masterID)
		if !ok {
			return nil, fmt.Errorf("character master missing master_id=%d", masterID)
		}
		if characterMaster.Rarity == protocol.CharacterRarities_Rare1 {
			out = append(out, receivedThing(protocol.ThingTypes_Character, masterID, 1))
			continue
		}
		rarity := characterRarityNumber(characterMaster.Rarity)
		amount := int64(0)
		switch rarity {
		case 2:
			amount = 1
		case 3:
			amount = 10
		case 4:
			amount = 100
		}
		if amount <= 0 {
			return nil, fmt.Errorf("character duplicate conversion missing master_id=%d", masterID)
		}
		if err := s.addItemStack(ctx, tx, userID, itemTypeThing, 140000, amount, nowMs); err != nil {
			return nil, err
		}
		out = append(out, receivedThingWithOriginal(
			protocol.ThingTypes_Item, 140000, amount,
			protocol.ThingTypes_Character, masterID,
		))
		if rarity == 4 {
			daiPieceID := findCharacterPieceItemMasterID(md, masterID, protocol.TalentBloomItemTypes_ActorDaiPiece)
			if daiPieceID > 0 {
				if err := s.addItemStack(ctx, tx, userID, itemTypeThing, daiPieceID, 40, nowMs); err != nil {
					return nil, err
				}
				out = append(out, receivedThingWithOriginal(
					protocol.ThingTypes_Item, daiPieceID, 40,
					protocol.ThingTypes_Character, masterID,
				))
			}
		}
	}
	return out, nil
}

func (s *Service) acquireCharacterInstance(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	characterMasterID, nowMs int64,
) (bool, error) {
	if md == nil || md.CharacterMaster == nil {
		return false, fmt.Errorf("character master table missing")
	}
	master, ok := md.CharacterMaster.Find(characterMasterID)
	if !ok || master.CharacterBaseMasterId <= 0 {
		return false, fmt.Errorf("character base master missing character_master_id=%d", characterMasterID)
	}
	defaultCostumeID := int64(0)
	if md.CharacterBaseMaster != nil {
		if baseMaster, ok := md.CharacterBaseMaster.Find(master.CharacterBaseMasterId); ok {
			defaultCostumeID = baseMaster.DefaultCostumeMasterId
		}
	}
	type baseRow struct {
		CharacterBaseID   *int64 `gorm:"column:character_base_id"`
		PortalCharacterID int64  `gorm:"column:portal_character_id"`
		CharacterMasterID int64  `gorm:"column:character_master_id"`
	}
	var existing baseRow
	err := tx.WithContext(ctx).Raw(`
		SELECT character_base_id, portal_character_id, character_master_id
		FROM character_instances
		WHERE user_id = ? AND character_base_master_id = ?
		ORDER BY protocol_object_id
		LIMIT 1
	`, userID, master.CharacterBaseMasterId).Scan(&existing).Error
	if err != nil {
		return false, err
	}
	nextID, err := s.nextProtocolObjectID(ctx, tx, userID)
	if err != nil {
		return false, err
	}
	protocolID := nextID
	costumeID := nextID + 1
	baseID := nextID + 2
	portalCharacterID := characterMasterID
	if existing.CharacterBaseID != nil && *existing.CharacterBaseID > 0 {
		baseID = *existing.CharacterBaseID
		if existing.PortalCharacterID > 0 {
			portalCharacterID = existing.PortalCharacterID
		} else if existing.CharacterMasterID > 0 {
			portalCharacterID = existing.CharacterMasterID
		}
	}
	result := tx.WithContext(ctx).Exec(`
		INSERT INTO character_instances (
			user_id, protocol_object_id, character_master_id,
			character_base_id, character_base_master_id,
			costume_id, costume_master_id, level, experience,
			star_rank, sense_level, portal_character_id, selection_type,
			acquired_at, updated_at, revision
		) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, 0, 1, ?, 1, ?, ?, 1)
		ON CONFLICT (user_id, character_master_id) DO NOTHING
	`, userID, protocolID, characterMasterID, baseID, master.CharacterBaseMasterId,
		costumeID, defaultCostumeID, portalCharacterID, nowMs, nowMs)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

func (s *Service) nextProtocolObjectID(ctx context.Context, tx *gorm.DB, userID int64) (int64, error) {
	var maxID int64
	err := tx.WithContext(ctx).Raw(`
		SELECT GREATEST(
			COALESCE((SELECT MAX(protocol_object_id) FROM character_instances WHERE user_id = ?), 0),
			COALESCE((SELECT MAX(character_base_id) FROM character_instances WHERE user_id = ?), 0),
			COALESCE((SELECT MAX(costume_id) FROM character_instances WHERE user_id = ?), 0)
		)
	`, userID, userID, userID).Scan(&maxID).Error
	if err != nil {
		return 0, err
	}
	return maxID + 1, nil
}

func characterRarityNumber(rarity protocol.CharacterRarities) int {
	switch rarity {
	case protocol.CharacterRarities_Rare2:
		return 2
	case protocol.CharacterRarities_Rare3:
		return 3
	case protocol.CharacterRarities_Rare4:
		return 4
	default:
		return 0
	}
}

func findCharacterPieceItemMasterID(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	kind protocol.TalentBloomItemTypes,
) int64 {
	if md == nil || md.CharacterPieceMaster == nil {
		return 0
	}
	for _, piece := range md.CharacterPieceMaster.All() {
		if piece.CharacterMasterId == characterMasterID && piece.TalentBloomItemType == kind && piece.ItemMasterId > 0 {
			return piece.ItemMasterId
		}
	}
	return 0
}

func receivedThing(thingType protocol.ThingTypes, masterID, quantity int64) *protocol.ReceivedThing {
	out := &protocol.ReceivedThing{
		Type:      thingType,
		Quantity:  int32(quantity),
		SentInbox: false,
	}
	if masterID > 0 {
		id := masterID
		out.Id = &id
	}
	return out
}

func receivedThingWithOriginal(
	thingType protocol.ThingTypes,
	masterID, quantity int64,
	originalType protocol.ThingTypes,
	originalID int64,
) *protocol.ReceivedThing {
	out := receivedThing(thingType, masterID, quantity)
	out.OriginalType = &originalType
	if originalID > 0 {
		id := originalID
		out.OriginalId = &id
	}
	return out
}
