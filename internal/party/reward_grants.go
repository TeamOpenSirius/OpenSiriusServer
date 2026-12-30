package party

import (
	"context"
	"fmt"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Reward and Character Helpers ///////////////////

// receivedThing builds a ReceivedThing value.
func receivedThing(
	thingType protocol.ThingTypes,
	masterID, quantity int64,
) *protocol.ReceivedThing {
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

// receivedThingWithOriginal builds a ReceivedThing with conversion metadata.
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

// characterRarityNumber converts character rarity to its numeric tier.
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

// findCharacterPieceItemMasterID finds a character piece item master.
func findCharacterPieceItemMasterID(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	kind protocol.TalentBloomItemTypes,
) int64 {
	if md == nil || md.CharacterPieceMaster == nil {
		return 0
	}
	for _, piece := range md.CharacterPieceMaster.All() {
		if piece.CharacterMasterId == characterMasterID &&
			piece.TalentBloomItemType == kind &&
			piece.ItemMasterId > 0 {
			return piece.ItemMasterId
		}
	}
	return 0
}

// nextProtocolObjectID allocates the next character-local protocol object ID.
func (s *Service) nextProtocolObjectID(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
) (int64, error) {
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

// acquireCharacterInstance inserts a missing character instance.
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

// addItemStack grants a positive quantity to an item stack.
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

/////////////////// Character Grants ///////////////////

// grantCharacterUnit grants one character or its duplicate conversion.
func (s *Service) grantCharacterUnit(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	md *protocol.MasterDatabase,
	masterID, nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	acquired, err := s.acquireCharacterInstance(
		ctx,
		tx,
		accountID,
		md,
		masterID,
		nowMs,
	)
	if err != nil {
		return nil, err
	}
	if acquired {
		return []*protocol.ReceivedThing{
			receivedThing(protocol.ThingTypes_Character, masterID, 1),
		}, nil
	}
	if md == nil || md.CharacterMaster == nil {
		return nil, reject("character_master_not_found", 500)
	}
	characterMaster, ok := md.CharacterMaster.Find(masterID)
	if !ok {
		return nil, reject("character_master_not_found", 500)
	}
	if characterMaster.Rarity == protocol.CharacterRarities_Rare1 {
		return []*protocol.ReceivedThing{
			receivedThing(protocol.ThingTypes_Character, masterID, 1),
		}, nil
	}
	amount := int64(0)
	switch characterRarityNumber(characterMaster.Rarity) {
	case 2:
		amount = 1
	case 3:
		amount = 10
	case 4:
		amount = 100
	}
	if amount <= 0 {
		return nil, reject("character_duplicate_conversion_missing", 500)
	}
	if err := s.addItemStack(
		ctx,
		tx,
		accountID,
		itemTypeThing,
		140000,
		amount,
		nowMs,
	); err != nil {
		return nil, err
	}
	out := []*protocol.ReceivedThing{receivedThingWithOriginal(
		protocol.ThingTypes_Item,
		140000,
		amount,
		protocol.ThingTypes_Character,
		masterID,
	)}
	if characterRarityNumber(characterMaster.Rarity) == 4 {
		daiPieceID := findCharacterPieceItemMasterID(
			md,
			masterID,
			protocol.TalentBloomItemTypes_ActorDaiPiece,
		)
		if daiPieceID > 0 {
			if err := s.addItemStack(
				ctx,
				tx,
				accountID,
				itemTypeThing,
				daiPieceID,
				40,
				nowMs,
			); err != nil {
				return nil, err
			}
			out = append(out, receivedThingWithOriginal(
				protocol.ThingTypes_Item,
				daiPieceID,
				40,
				protocol.ThingTypes_Character,
				masterID,
			))
		}
	}
	return out, nil
}

// grantPosterUnit grants one poster and returns all received things.
func (s *Service) grantPosterUnit(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	md *protocol.MasterDatabase,
	masterID, nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	primary, additional, _, _, err := s.grantPosterCopy(
		ctx,
		tx,
		accountID,
		md,
		masterID,
		nowMs,
	)
	if err != nil {
		return nil, err
	}
	out := []*protocol.ReceivedThing{primary}
	out = append(out, additional...)
	return out, nil
}

// grantTrophyRow grants a trophy row if it does not already exist.
func (s *Service) grantTrophyRow(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	md *protocol.MasterDatabase,
	trophyID, nowMs int64,
) error {
	if md == nil || md.TrophyMaster == nil {
		return reject("trophy_master_not_found", 500)
	}
	master, ok := md.TrophyMaster.Find(trophyID)
	if !ok {
		return reject("trophy_master_not_found", 500)
	}
	protocolID, err := nextProtocolID(ctx, tx)
	if err != nil {
		return err
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO user_trophies (user_id, protocol_object_id, trophy_master_id, trophy_group_master_id, current_order, acquired_at, updated_at, revision)
		VALUES (?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id, trophy_master_id) DO NOTHING`,
		accountID,
		protocolID,
		trophyID,
		master.TrophyGroupMasterId,
		master.Order,
		nowMs,
		nowMs,
	).Error
}

// readAllMasterIDsForItemType returns all owned master IDs for an item type.
func (s *Service) readAllMasterIDsForItemType(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	itemType protocol.ThingTypes,
) ([]int64, error) {
	var ids []int64
	if err := tx.WithContext(ctx).Raw(`SELECT DISTINCT item_master_id FROM asset_item_stacks
		WHERE user_id = ? AND item_type = ? AND quantity > 0 ORDER BY item_master_id`,
		accountID,
		int32(itemType),
	).Scan(&ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// readWalletTotals reads paid and free balances by currency type.
func readWalletTotals(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) map[int32][2]int64 {
	out := map[int32][2]int64{}
	var rows []model.AssetWallet
	_ = tx.WithContext(ctx).Raw(
		`SELECT * FROM asset_wallets WHERE user_id = ? AND currency_master_id = 0`,
		accountID,
	).Scan(&rows).Error
	for _, row := range rows {
		out[row.CurrencyType] = [2]int64{row.PaidAmount, row.FreeAmount}
	}
	return out
}
