package gacha

import (
	"context"
	"fmt"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Character Grants ///////////////////

// grantCharacters materializes new characters or converts duplicates into pieces.
func (s *Service) grantCharacters(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	masterID, quantity, nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	out := make([]*protocol.ReceivedThing, 0)
	for index := int64(0); index < quantity; index++ {
		acquired, err := s.acquireCharacterInstance(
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
		if acquired {
			out = append(out, ReceivedThing(protocol.ThingTypes_Character, masterID, 1))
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
			out = append(out, ReceivedThing(protocol.ThingTypes_Character, masterID, 1))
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
			return nil, fmt.Errorf(
				"character duplicate conversion missing master_id=%d",
				masterID,
			)
		}
		if err := s.addItemStack(
			ctx,
			tx,
			userID,
			itemTypeThing,
			140000,
			amount,
			nowMs,
		); err != nil {
			return nil, err
		}
		out = append(out, ReceivedThingWithOriginal(
			protocol.ThingTypes_Item,
			140000,
			amount,
			protocol.ThingTypes_Character,
			masterID,
		))
		if rarity == 4 {
			daiPieceID := FindCharacterPieceItemMasterID(
				md,
				masterID,
				protocol.TalentBloomItemTypes_ActorDaiPiece,
			)
			if daiPieceID > 0 {
				if err := s.addItemStack(
					ctx,
					tx,
					userID,
					itemTypeThing,
					daiPieceID,
					40,
					nowMs,
				); err != nil {
					return nil, err
				}
				out = append(out, ReceivedThingWithOriginal(
					protocol.ThingTypes_Item,
					daiPieceID,
					40,
					protocol.ThingTypes_Character,
					masterID,
				))
			}
		}
	}
	return out, nil
}

// acquireCharacterInstance inserts a character instance and reports whether it was new.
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
		return false, fmt.Errorf(
			"character base master missing character_master_id=%d",
			characterMasterID,
		)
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
	nextID, err := nextCharacterProtocolID(ctx, tx, userID)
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

// nextCharacterProtocolID reserves the next ID above all character-owned identifiers.
func nextCharacterProtocolID(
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
