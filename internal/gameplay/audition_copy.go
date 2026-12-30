package gameplay

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

/////////////////// Audition High-Score Party Copy ///////////////////

// CopyAuditionHighScoreParty copies an audition high-score party into one of the user's parties.
func (s *GameplayModesService) CopyAuditionHighScoreParty(
	ctx context.Context,
	accountID, auditionMasterID, targetPartyID int64,
) (*AuditionCopyResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if targetPartyID <= 0 {
		return nil, gameplayError(http.StatusBadRequest, "party_not_found")
	}
	if _, err := gameplayAuditionPhases(s.masterDB(), auditionMasterID); err != nil {
		return nil, err
	}
	row, err := s.loadBestAuditionSnapshot(ctx, accountID, auditionMasterID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, gameplayError(http.StatusBadRequest, "audition_high_score_not_found")
	}
	var snapshot gameplayAuditionPartySnapshot
	if err := json.Unmarshal([]byte(row.SnapshotJSON), &snapshot); err != nil || !gameplayValidAuditionSnapshot(&snapshot) {
		return nil, gameplayError(http.StatusInternalServerError, "audition_high_score_snapshot_invalid")
	}

	var party struct {
		ID               int64  `gorm:"column:id"`
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		SlotIndex        int32  `gorm:"column:slot_index"`
		Name             string `gorm:"column:name"`
		LeaderPosition   int32  `gorm:"column:leader_position"`
	}
	result := s.d.DB.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, slot_index, name, leader_position
		FROM parties
		WHERE user_id = ? AND protocol_object_id = ? AND party_type = 0
	`, accountID, targetPartyID).Scan(&party)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 || party.ID == 0 {
		return nil, gameplayError(http.StatusBadRequest, "party_not_found")
	}
	targetSlots, err := gameplayTargetPartySlots(ctx, s.d.DB, accountID, party.ID)
	if err != nil {
		return nil, err
	}
	if !gameplayValidatePartySlots(targetSlots) {
		return nil, gameplayError(http.StatusBadRequest, "party_slot_set_invalid")
	}
	slotByPosition := make(map[int32]gameplayTargetPartySlot, 5)
	for _, slot := range targetSlots {
		slotByPosition[slot.Position] = slot
	}

	var characters []struct {
		ID                int64 `gorm:"column:id"`
		ProtocolObjectID  int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID int64 `gorm:"column:character_master_id"`
		Level             int32 `gorm:"column:level"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, character_master_id, level
		FROM character_instances
		WHERE user_id = ?
		ORDER BY level DESC, protocol_object_id
	`, accountID).Scan(&characters).Error; err != nil {
		return nil, err
	}
	var posters []struct {
		ID             int64 `gorm:"column:id"`
		PosterMasterID int64 `gorm:"column:poster_master_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT id, poster_master_id FROM poster_instances
		WHERE user_id = ? ORDER BY level DESC, id
	`, accountID).Scan(&posters).Error; err != nil {
		return nil, err
	}
	var accessories []struct {
		ID                int64 `gorm:"column:id"`
		AccessoryMasterID int64 `gorm:"column:accessory_master_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT id, accessory_master_id FROM accessory_instances
		WHERE user_id = ? ORDER BY level DESC, id
	`, accountID).Scan(&accessories).Error; err != nil {
		return nil, err
	}

	resolveCharacter := func(source *gameplayAuditionSlotSnapshot) (int64, bool) {
		for _, character := range characters {
			if character.ProtocolObjectID == source.CharacterID && character.CharacterMasterID == source.CharacterMasterID {
				return character.ID, true
			}
		}
		for _, character := range characters {
			if character.CharacterMasterID == source.CharacterMasterID {
				return character.ID, true
			}
		}
		return 0, false
	}
	resolvePoster := func(sourceID, masterID *int64) *int64 {
		if masterID == nil || *masterID <= 0 {
			return nil
		}
		for _, poster := range posters {
			if sourceID != nil && poster.ID == *sourceID && poster.PosterMasterID == *masterID {
				value := poster.ID
				return &value
			}
		}
		for _, poster := range posters {
			if poster.PosterMasterID == *masterID {
				value := poster.ID
				return &value
			}
		}
		return nil
	}
	resolveAccessory := func(sourceID, masterID *int64) *int64 {
		if masterID == nil || *masterID <= 0 {
			return nil
		}
		for _, accessory := range accessories {
			if sourceID != nil && accessory.ID == *sourceID && accessory.AccessoryMasterID == *masterID {
				value := accessory.ID
				return &value
			}
		}
		for _, accessory := range accessories {
			if accessory.AccessoryMasterID == *masterID {
				value := accessory.ID
				return &value
			}
		}
		return nil
	}

	type resolvedSlot struct {
		Position       int32
		CharacterID    int64
		PosterID       *int64
		AccessoryID    *int64
		BonusFlags     int64
		ProtocolSlotID int64
	}
	resolved := make([]resolvedSlot, 0, 5)
	alreadyApplied := party.LeaderPosition == snapshot.LeaderPosition
	for _, source := range snapshot.Slots {
		target, ok := slotByPosition[source.Position]
		if !ok {
			return nil, gameplayError(http.StatusBadRequest, "party_slot_set_invalid")
		}
		characterID, ok := resolveCharacter(source)
		if !ok {
			return nil, gameplayError(http.StatusBadRequest, "audition_copy_character_not_owned")
		}
		posterID := resolvePoster(source.PosterID, source.PosterMasterID)
		accessoryID := resolveAccessory(source.AccessoryID, source.AccessoryMasterID)
		resolved = append(resolved, resolvedSlot{
			Position:       source.Position,
			CharacterID:    characterID,
			PosterID:       posterID,
			AccessoryID:    accessoryID,
			BonusFlags:     target.BonusAbilityEnableFlags,
			ProtocolSlotID: target.ProtocolObjectID,
		})
		if target.CharacterInstanceID == nil || *target.CharacterInstanceID != characterID ||
			!gameplayOptionalInt64Equal(target.PosterInstanceID, posterID) ||
			!gameplayOptionalInt64Equal(target.AccessoryInstanceID, accessoryID) {
			alreadyApplied = false
		}
	}
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].Position < resolved[j].Position })
	if alreadyApplied {
		return &AuditionCopyResult{Result: &protocol.BooleanResult{IsSuccess: true}, Updates: []protocol.IDataObjectUnion{}}, nil
	}

	updates := make([]protocol.IDataObjectUnion, 0, 7)
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if err := tx.WithContext(ctx).Exec(`
			UPDATE parties
			SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0
		`, snapshot.LeaderPosition, now, party.ID, accountID).Error; err != nil {
			return err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Party{
			Id:             party.ProtocolObjectID,
			Order:          party.SlotIndex,
			Name:           party.Name,
			LeaderPosition: snapshot.LeaderPosition,
		}})
		affectedAccessories := make(map[int64]bool)
		for index, slot := range resolved {
			oldAccessory := targetSlots[index].AccessoryInstanceID
			if !gameplayOptionalInt64Equal(oldAccessory, slot.AccessoryID) {
				if oldAccessory != nil {
					affectedAccessories[*oldAccessory] = true
				}
				if slot.AccessoryID != nil {
					affectedAccessories[*slot.AccessoryID] = true
				}
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE party_slots
				SET character_instance_id = ?, poster_instance_id = ?, accessory_instance_id = ?,
				    revision = revision + 1
				WHERE party_id = ? AND position = ?
			`, slot.CharacterID, slot.PosterID, slot.AccessoryID, party.ID, slot.Position).Error; err != nil {
				return err
			}
			var characterProtocolID int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT protocol_object_id FROM character_instances WHERE id = ? AND user_id = ?
			`, slot.CharacterID, accountID).Scan(&characterProtocolID).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.PartySlot{
				Id:                      slot.ProtocolSlotID,
				PartyId:                 party.ProtocolObjectID,
				Position:                slot.Position,
				CharacterId:             characterProtocolID,
				PosterId:                slot.PosterID,
				AccessoryId:             slot.AccessoryID,
				BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusFlags),
			}})
		}
		if len(affectedAccessories) > 0 {
			accessoryUpdates, err := s.buildAccessoryUpdates(ctx, tx, accountID, affectedAccessories)
			if err != nil {
				return err
			}
			updates = append(updates, accessoryUpdates...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &AuditionCopyResult{
		Result:  &protocol.BooleanResult{IsSuccess: true},
		Updates: updates,
	}, nil
}

func gameplayOptionalInt64Equal(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func (s *GameplayModesService) buildAccessoryUpdates(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	ids map[int64]bool,
) ([]protocol.IDataObjectUnion, error) {
	var rows []struct {
		ID                 int64  `gorm:"column:id"`
		AccessoryMasterID  int64  `gorm:"column:accessory_master_id"`
		Level              int32  `gorm:"column:level"`
		Locked             bool   `gorm:"column:locked"`
		Favorite           bool   `gorm:"column:favorite"`
		EffectsMessagePack []byte `gorm:"column:effect_ids_msgpack"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, accessory_master_id, level, locked, favorite, effect_ids_msgpack
		FROM accessory_instances WHERE user_id = ? ORDER BY id
	`, accountID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	var counts []struct {
		AccessoryID int64 `gorm:"column:accessory_instance_id"`
		Count       int32 `gorm:"column:count"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT ps.accessory_instance_id, COUNT(*)::integer AS count
		FROM party_slots ps
		JOIN parties p ON p.id = ps.party_id
		WHERE p.user_id = ? AND ps.accessory_instance_id IS NOT NULL
		GROUP BY ps.accessory_instance_id
	`, accountID).Scan(&counts).Error; err != nil {
		return nil, err
	}
	referenceCounts := make(map[int64]int32, len(counts))
	for _, count := range counts {
		referenceCounts[count.AccessoryID] = count.Count
	}
	out := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, row := range rows {
		if !ids[row.ID] {
			continue
		}
		var effects []int64
		if len(row.EffectsMessagePack) > 0 {
			_ = msgpack.Unmarshal(row.EffectsMessagePack, &effects)
		}
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Accessory{
			Id:                row.ID,
			AccessoryMasterId: row.AccessoryMasterID,
			Level:             row.Level,
			Locked:            row.Locked,
			AccessoryEffects:  effects,
			ReferenceCounting: referenceCounts[row.ID],
			IsFavorite:        row.Favorite,
		}})
	}
	return out, nil
}
