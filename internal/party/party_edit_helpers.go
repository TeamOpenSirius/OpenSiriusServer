package party

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Party Records and Projections ///////////////////

// findNormalPartyForUpdate loads and locks a normal party by protocol ID.
func (s *Service) findNormalPartyForUpdate(
	ctx context.Context,
	tx *gorm.DB,
	accountID, partyProtocolID int64,
) (*piPartyRow, error) {
	var party piPartyRow
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Raw(`SELECT id, user_id, protocol_object_id, party_type, slot_index, name, leader_position
			FROM parties WHERE user_id = ? AND protocol_object_id = ? AND party_type = 0 FOR UPDATE`,
			accountID, partyProtocolID).
		Scan(&party).Error
	if err != nil {
		return nil, err
	}
	if party.ID <= 0 {
		return nil, reject("party_not_found", 400)
	}
	return &party, nil
}

// loadNormalPartySlots loads normal party slots in position order.
func (s *Service) loadNormalPartySlots(
	ctx context.Context,
	tx *gorm.DB,
	accountID, internalPartyID int64,
) ([]piPartySlotRow, error) {
	var slots []piPartySlotRow
	err := tx.WithContext(ctx).Raw(`
		SELECT ps.protocol_object_id, ps.position, ps.character_instance_id,
		       COALESCE(c.protocol_object_id, 0) AS character_protocol_id,
		       ps.poster_instance_id, ps.accessory_instance_id, ps.costume_master_id,
		       COALESCE(ps.bonus_ability_enable_flags, 0) AS bonus_ability_enable_flags
		FROM party_slots ps
		LEFT JOIN character_instances c ON c.id = ps.character_instance_id AND c.user_id = ?
		WHERE ps.party_id = ?
		ORDER BY ps.position`, accountID, internalPartyID).Scan(&slots).Error
	return slots, err
}

// loadNormalPartyByOrder loads and locks a normal party by display order.
func (s *Service) loadNormalPartyByOrder(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	order int32,
) (*piPartyRow, error) {
	var party piPartyRow
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Raw(`SELECT id, user_id, protocol_object_id, party_type, slot_index, name, leader_position
			FROM parties WHERE user_id = ? AND party_type = 0 AND slot_index = ? FOR UPDATE`,
			accountID, order).
		Scan(&party).Error
	if err != nil {
		return nil, err
	}
	if party.ID <= 0 {
		return nil, reject("party_not_found", 400)
	}
	return &party, nil
}

// partyProtocol converts a normal party row to its protocol representation.
func partyProtocol(party *piPartyRow) *protocol.Party {
	return &protocol.Party{
		Id:             party.ProtocolObjectID,
		Order:          party.SlotIndex,
		Name:           party.Name,
		LeaderPosition: party.LeaderPosition,
	}
}

// partySlotProtocol converts a normal party slot row to its protocol representation.
func partySlotProtocol(partyProtocolID int64, slot *piPartySlotRow) *protocol.PartySlot {
	return &protocol.PartySlot{
		Id:                      slot.ProtocolObjectID,
		PartyId:                 partyProtocolID,
		Position:                slot.Position,
		CharacterId:             slot.CharacterProtocolID,
		PosterId:                slot.PosterInstanceID,
		AccessoryId:             slot.AccessoryInstanceID,
		BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusAbilityEnableFlags),
	}
}

// buildNormalPartyUpdates builds party, slot, and affected accessory updates.
func (s *Service) buildNormalPartyUpdates(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	party *piPartyRow,
	affectedAccessoryInternalIDs []int64,
) ([]protocol.IDataObjectUnion, error) {
	slots, err := s.loadNormalPartySlots(ctx, tx, accountID, party.ID)
	if err != nil {
		return nil, err
	}
	updates := []protocol.IDataObjectUnion{{Value: partyProtocol(party)}}
	for i := range slots {
		updates = append(updates, protocol.IDataObjectUnion{
			Value: partySlotProtocol(party.ProtocolObjectID, &slots[i]),
		})
	}
	accessoryUpdates, err := s.buildAccessoryUpdatesByInternalIDs(
		ctx,
		tx,
		accountID,
		affectedAccessoryInternalIDs,
	)
	if err != nil {
		return nil, err
	}
	return append(updates, accessoryUpdates...), nil
}

// buildAccessoryUpdatesByInternalIDs builds protocol updates for accessory instances.
func (s *Service) buildAccessoryUpdatesByInternalIDs(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	ids []int64,
) ([]protocol.IDataObjectUnion, error) {
	ids = uniqueInt64(ids)
	if len(ids) == 0 {
		return nil, nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var rows []struct {
		ID                        int64  `gorm:"column:id"`
		AccessoryMasterID         int64  `gorm:"column:accessory_master_id"`
		Level                     int32  `gorm:"column:level"`
		Locked                    bool   `gorm:"column:locked"`
		Favorite                  bool   `gorm:"column:favorite"`
		EffectIDsMsgpack          []byte `gorm:"column:effect_ids_msgpack"`
		ImportedReferenceCounting *int32 `gorm:"column:imported_reference_counting"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, accessory_master_id, level, locked, favorite,
		       effect_ids_msgpack, imported_reference_counting
		FROM accessory_instances WHERE user_id = ? AND id IN ? ORDER BY id`,
		accountID, ids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	refCounts := map[int64]int32{}
	var refs []struct {
		ID    int64 `gorm:"column:id"`
		Count int32 `gorm:"column:cnt"`
	}
	_ = tx.WithContext(ctx).Raw(`
		SELECT accessory_instance_id AS id, COUNT(*)::integer AS cnt FROM (
			SELECT ps.accessory_instance_id FROM party_slots ps
			JOIN parties p ON p.id = ps.party_id WHERE p.user_id = ? AND ps.accessory_instance_id IS NOT NULL
			UNION ALL
			SELECT ts.accessory_instance_id FROM triple_cast_party_slots ts
			JOIN triple_cast_parties tp ON tp.id = ts.party_id WHERE tp.user_id = ? AND ts.accessory_instance_id IS NOT NULL
		) t GROUP BY accessory_instance_id`, accountID, accountID).Scan(&refs).Error
	for _, ref := range refs {
		refCounts[ref.ID] += ref.Count
	}
	out := make([]protocol.IDataObjectUnion, 0, len(rows))
	for _, row := range rows {
		var effects []int64
		if len(row.EffectIDsMsgpack) > 0 {
			_ = msgpack.Unmarshal(row.EffectIDsMsgpack, &effects)
		}
		refCount := refCounts[row.ID]
		if row.ImportedReferenceCounting != nil {
			refCount = *row.ImportedReferenceCounting
		}
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Accessory{
			Id:                row.ID,
			AccessoryMasterId: row.AccessoryMasterID,
			Level:             row.Level,
			Locked:            row.Locked,
			AccessoryEffects:  effects,
			ReferenceCounting: refCount,
			IsFavorite:        row.Favorite,
		}})
	}
	return out, nil
}

// buildPositionCaseSQL builds the deterministic CASE expression used for slot reordering.
func buildPositionCaseSQL(positions map[int64]int32) (string, []any) {
	keys := make([]int64, 0, len(positions))
	for key := range positions {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var builder strings.Builder
	args := make([]any, 0, len(keys)*2)
	for _, key := range keys {
		builder.WriteString(" WHEN ? THEN ?")
		args = append(args, key, positions[key])
	}
	return builder.String(), args
}

/////////////////// Party Edit Validation ///////////////////

// validateNormalPartyEdit validates ownership, slot identity, and party payload constraints.
func (s *Service) validateNormalPartyEdit(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	party *piPartyRow,
	current []piPartySlotRow,
	payload *protocol.EditPartyPayload,
	recommended bool,
) (map[int64]int64, map[int64]*int64, map[int64]*int64, error) {
	if payload == nil || payload.PartySlots == nil {
		return nil, nil, nil, reject("slot_set_mismatch", 400)
	}
	if recommended {
		if len(payload.PartySlots) != partySlotCount {
			return nil, nil, nil, reject("slot_set_mismatch", 400)
		}
		if payload.SenseNotationMasterId != nil && *payload.SenseNotationMasterId <= 0 {
			return nil, nil, nil, reject("invalid_sense_notation_master", 400)
		}
		if payload.MusicMasterId != nil && *payload.MusicMasterId <= 0 {
			return nil, nil, nil, reject("invalid_music_master", 400)
		}
		md := s.masterDB()
		if md != nil && payload.SenseNotationMasterId != nil && md.SenseNotationMaster != nil {
			if _, ok := md.SenseNotationMaster.Find(*payload.SenseNotationMasterId); !ok {
				return nil, nil, nil, reject("sense_notation_master_not_found", 400)
			}
		}
		if md != nil && payload.MusicMasterId != nil && md.MusicMaster != nil {
			musicRow, ok := md.MusicMaster.Find(*payload.MusicMasterId)
			if !ok {
				return nil, nil, nil, reject("music_master_not_found", 400)
			}
			if payload.VocalVersion != nil {
				indexed := map[int32]bool{}
				if md.MusicVocalVersionMaster != nil {
					for _, version := range md.MusicVocalVersionMaster.All() {
						if version.MusicMasterId == *payload.MusicMasterId {
							indexed[version.VocalVersion] = true
						}
					}
				}
				for _, version := range musicRow.VocalVersions {
					if version != nil {
						indexed[version.VocalVersion] = true
					}
				}
				if len(indexed) > 0 && !indexed[*payload.VocalVersion] {
					return nil, nil, nil, reject("invalid_vocal_version", 400)
				}
			}
		}
	} else if len(current) != partySlotCount || len(payload.PartySlots) != partySlotCount {
		return nil, nil, nil, reject("slot_set_mismatch", 400)
	}

	positions := map[int32]bool{}
	currentByProtocol := map[int64]piPartySlotRow{}
	for _, slot := range current {
		positions[slot.Position] = true
		currentByProtocol[slot.ProtocolObjectID] = slot
	}
	if !recommended {
		for position := int32(1); position <= partySlotCount; position++ {
			if !positions[position] {
				return nil, nil, nil, reject("slot_set_mismatch", 400)
			}
		}
	}

	slotIDs := map[int64]bool{}
	charIDs := map[int64]bool{}
	posterIDs := map[int64]bool{}
	accessoryIDs := map[int64]bool{}
	for _, request := range payload.PartySlots {
		if request == nil {
			return nil, nil, nil, reject("slot_set_mismatch", 400)
		}
		if slotIDs[request.UPartySlotId] {
			return nil, nil, nil, reject("slot_set_mismatch", 400)
		}
		slotIDs[request.UPartySlotId] = true
		if _, ok := currentByProtocol[request.UPartySlotId]; !ok {
			if recommended {
				return nil, nil, nil, reject("foreign_slot", 400)
			}
			return nil, nil, nil, reject("foreign_slot", 400)
		}
		if request.UCharacterId <= 0 {
			return nil, nil, nil, reject("character_not_owned", 400)
		}
		if charIDs[request.UCharacterId] {
			return nil, nil, nil, reject("duplicate_character", 400)
		}
		charIDs[request.UCharacterId] = true
		if request.UPosterId != nil {
			if recommended && posterIDs[*request.UPosterId] {
				return nil, nil, nil, reject("duplicate_poster", 400)
			}
			posterIDs[*request.UPosterId] = true
		}
		if request.UAccessoryId != nil {
			if recommended && accessoryIDs[*request.UAccessoryId] {
				return nil, nil, nil, reject("duplicate_accessory", 400)
			}
			accessoryIDs[*request.UAccessoryId] = true
		}
		if int64(request.BonusAbilityEnableFlags)&^int64(protocol.BonusAbilityEnableFlags_All) != 0 {
			return nil, nil, nil, reject("invalid_bonus_flags", 400)
		}
	}
	for id := range currentByProtocol {
		if !slotIDs[id] {
			return nil, nil, nil, reject("slot_set_mismatch", 400)
		}
	}

	if payload.LeaderPosition != nil {
		if *payload.LeaderPosition < 1 || *payload.LeaderPosition > partySlotCount ||
			!positions[*payload.LeaderPosition] {
			return nil, nil, nil, reject("invalid_leader", 400)
		}
	}

	charInternal := map[int64]int64{}
	if len(charIDs) > 0 {
		keys := make([]int64, 0, len(charIDs))
		for key := range charIDs {
			keys = append(keys, key)
		}
		var rows []struct {
			ID               int64 `gorm:"column:id"`
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT id, protocol_object_id FROM character_instances WHERE user_id = ? AND protocol_object_id IN ?`,
			accountID,
			keys,
		).Scan(&rows).Error; err != nil {
			return nil, nil, nil, err
		}
		for _, row := range rows {
			charInternal[row.ProtocolObjectID] = row.ID
		}
	}
	if len(charInternal) != len(charIDs) {
		return nil, nil, nil, reject("character_not_owned", 400)
	}

	resolveOwned := func(table string, ids map[int64]bool, reason string) (map[int64]*int64, error) {
		out := map[int64]*int64{}
		if len(ids) == 0 {
			return out, nil
		}
		keys := make([]int64, 0, len(ids))
		for key := range ids {
			keys = append(keys, key)
		}
		var found []int64
		query := fmt.Sprintf("SELECT id FROM %s WHERE user_id = ? AND id IN ?", table)
		if err := tx.WithContext(ctx).Raw(query, accountID, keys).Scan(&found).Error; err != nil {
			return nil, err
		}
		for _, id := range found {
			value := id
			out[id] = &value
		}
		if len(out) != len(ids) {
			return nil, reject(reason, 400)
		}
		return out, nil
	}
	posterMap, err := resolveOwned("poster_instances", posterIDs, "poster_not_owned")
	if err != nil {
		return nil, nil, nil, err
	}
	accessoryMap, err := resolveOwned("accessory_instances", accessoryIDs, "accessory_not_owned")
	if err != nil {
		return nil, nil, nil, err
	}
	return charInternal, posterMap, accessoryMap, nil
}

// validatePositionSet validates a complete slot-position permutation.
func validatePositionSet(
	current []piPartySlotRow,
	requested []*protocol.EditPositionSlotPayload,
) (map[int64]int32, error) {
	if len(current) != partySlotCount || len(requested) != partySlotCount {
		return nil, reject("slot_set_mismatch", 400)
	}
	currentPositions := map[int32]bool{}
	currentIDs := map[int64]bool{}
	for _, slot := range current {
		if currentPositions[slot.Position] || slot.Position < 1 || slot.Position > partySlotCount {
			return nil, reject("slot_set_mismatch", 400)
		}
		currentPositions[slot.Position] = true
		currentIDs[slot.ProtocolObjectID] = true
	}
	seenIDs := map[int64]bool{}
	positionCounts := map[int32]int{}
	out := make(map[int64]int32, len(requested))
	for _, request := range requested {
		if request == nil || seenIDs[request.UPartySlotId] {
			return nil, reject("slot_set_mismatch", 400)
		}
		seenIDs[request.UPartySlotId] = true
		if !currentIDs[request.UPartySlotId] {
			return nil, reject("foreign_slot", 400)
		}
		if request.Position < 1 || request.Position > partySlotCount {
			return nil, reject("invalid_position", 400)
		}
		positionCounts[request.Position]++
		out[request.UPartySlotId] = request.Position
	}
	for position := int32(1); position <= partySlotCount; position++ {
		if positionCounts[position] != 1 {
			return nil, reject("invalid_position", 400)
		}
	}
	return out, nil
}
