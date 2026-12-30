package party

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// TripleCast Provisioning ///////////////////

// ensureTripleCastParties provisions missing TripleCast parties and slots.
func (s *Service) ensureTripleCastParties(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	now int64,
) error {
	var characters []struct {
		ID               int64 `gorm:"column:id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id FROM character_instances
		WHERE user_id = ? ORDER BY character_master_id, protocol_object_id`,
		accountID).Scan(&characters).Error; err != nil {
		return err
	}
	if len(characters) == 0 {
		return reject("triple_cast_characters_missing", 400)
	}
	type partyBrief struct {
		ID         int64 `gorm:"column:id"`
		PartyOrder int32 `gorm:"column:party_order"`
	}
	var parties []partyBrief
	if err := tx.WithContext(ctx).
		Raw(`SELECT id, party_order FROM triple_cast_parties WHERE user_id = ?`, accountID).
		Scan(&parties).Error; err != nil {
		return err
	}
	existingByOrder := map[int32]int64{}
	for _, party := range parties {
		existingByOrder[party.PartyOrder] = party.ID
	}
	type slotBrief struct {
		PartyID  int64 `gorm:"column:party_id"`
		Position int32 `gorm:"column:position"`
	}
	var existingSlots []slotBrief
	if err := tx.WithContext(ctx).Raw(`
		SELECT ts.party_id, ts.position FROM triple_cast_party_slots ts
		JOIN triple_cast_parties tp ON tp.id = ts.party_id WHERE tp.user_id = ?`,
		accountID).Scan(&existingSlots).Error; err != nil {
		return err
	}
	occupied := map[int64]map[int32]bool{}
	for _, slot := range existingSlots {
		if occupied[slot.PartyID] == nil {
			occupied[slot.PartyID] = map[int32]bool{}
		}
		occupied[slot.PartyID][slot.Position] = true
	}

	missingPartyOrders := []int32{}
	missingSlotCount := 0
	for order := int32(0); order < tripleCastPartyCount; order++ {
		partyID, ok := existingByOrder[order]
		if !ok {
			missingPartyOrders = append(missingPartyOrders, order)
			missingSlotCount += partySlotCount
			continue
		}
		for position := int32(1); position <= partySlotCount; position++ {
			if !occupied[partyID][position] {
				missingSlotCount++
			}
		}
	}
	totalIDs := len(missingPartyOrders) + missingSlotCount
	ids, err := allocateProtocolIDs(tx, totalIDs)
	if err != nil {
		return err
	}
	idIndex := 0
	for _, order := range missingPartyOrders {
		protocolID := ids[idIndex]
		idIndex++
		name := fmt.Sprintf("グループ%d", order+1)
		var partyID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO triple_cast_parties (user_id, protocol_object_id, party_order, name, leader_position, created_at, updated_at, revision)
			VALUES (?, ?, ?, ?, 1, ?, ?, 1) RETURNING id`,
			accountID, protocolID, order, name, now, now).Scan(&partyID).Error; err != nil {
			return err
		}
		existingByOrder[order] = partyID
	}
	for order := int32(0); order < tripleCastPartyCount; order++ {
		partyID := existingByOrder[order]
		for position := int32(1); position <= partySlotCount; position++ {
			if occupied[partyID][position] {
				continue
			}
			slotProtocolID := ids[idIndex]
			idIndex++
			characterID := characters[(int(order)*5+int(position)-1)%len(characters)].ID
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_party_slots (party_id, protocol_object_id, position, character_instance_id, bonus_ability_enable_flags, created_at, updated_at, revision)
				VALUES (?, ?, ?, ?, 0, ?, ?, 1)`,
				partyID, slotProtocolID, position, characterID, now, now).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// loadTripleCastParty loads a TripleCast party and its slots.
func (s *Service) loadTripleCastParty(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	partyOrder int32,
	forUpdate bool,
) (*piPartyRow, []piPartySlotRow, error) {
	lockSQL := ""
	if forUpdate {
		lockSQL = " FOR UPDATE"
	}
	var party piPartyRow
	err := tx.WithContext(ctx).Raw(`
		SELECT id, user_id, protocol_object_id, 0 AS party_type, party_order AS slot_index, name, leader_position
		FROM triple_cast_parties WHERE user_id = ? AND party_order = ?`+lockSQL,
		accountID, partyOrder).Scan(&party).Error
	if err != nil {
		return nil, nil, err
	}
	if party.ID <= 0 {
		return nil, nil, reject("party_not_found", 400)
	}
	var slots []piPartySlotRow
	err = tx.WithContext(ctx).Raw(`
		SELECT ts.id AS internal_slot_id, ts.protocol_object_id, ts.position, ts.character_instance_id,
		       COALESCE(c.protocol_object_id, 0) AS character_protocol_id,
		       ts.poster_instance_id, ts.accessory_instance_id, NULL::bigint AS costume_master_id,
		       COALESCE(ts.bonus_ability_enable_flags, 0) AS bonus_ability_enable_flags
		FROM triple_cast_party_slots ts
		JOIN character_instances c ON c.id = ts.character_instance_id AND c.user_id = ?
		WHERE ts.party_id = ?
		ORDER BY ts.position`, accountID, party.ID).Scan(&slots).Error
	if err != nil {
		return nil, nil, err
	}
	return &party, slots, nil
}

// buildTripleCastPartyUpdates builds party and slot protocol updates.
func (s *Service) buildTripleCastPartyUpdates(
	party *piPartyRow,
	slots []piPartySlotRow,
) []protocol.IDataObjectUnion {
	out := []protocol.IDataObjectUnion{{Value: &protocol.TripleCastParty{
		Id:             party.ProtocolObjectID,
		Order:          party.SlotIndex,
		Name:           party.Name,
		LeaderPosition: party.LeaderPosition,
	}}}
	sorted := append([]piPartySlotRow(nil), slots...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Position < sorted[j].Position })
	for i := range sorted {
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.TripleCastPartySlot{
			Id:                      sorted[i].ProtocolObjectID,
			PartyId:                 party.ProtocolObjectID,
			Position:                sorted[i].Position,
			CharacterId:             sorted[i].CharacterProtocolID,
			PosterId:                sorted[i].PosterInstanceID,
			AccessoryId:             sorted[i].AccessoryInstanceID,
			BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(sorted[i].BonusAbilityEnableFlags),
		}})
	}
	return out
}

// validateTripleCastOrder validates the account and party order.
func validateTripleCastOrder(accountID int64, partyOrder int32) error {
	if accountID <= 0 || partyOrder < 0 || partyOrder >= tripleCastPartyCount {
		return reject("invalid_order", 400)
	}
	return nil
}

/////////////////// TripleCast Editing ///////////////////

// TripleCastEditParty applies a full five-slot edit to a TripleCast party.
func (s *Service) TripleCastEditParty(
	ctx context.Context,
	accountID int64,
	partyOrder int32,
	payload *protocol.EditPartyPayload,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if payload == nil || payload.PartySlots == nil || len(payload.PartySlots) != partySlotCount {
		return nil, reject("slot_set_mismatch", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		if err := s.ensureTripleCastParties(ctx, tx, accountID, now); err != nil {
			return err
		}
		party, before, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, true)
		if err != nil {
			return err
		}
		currentByProtocol := map[int64]piPartySlotRow{}
		positions := map[int32]bool{}
		for _, slot := range before {
			currentByProtocol[slot.ProtocolObjectID] = slot
			positions[slot.Position] = true
		}
		seenSlots := map[int64]bool{}
		charIDs := map[int64]bool{}
		posterIDs := map[int64]bool{}
		accessoryIDs := map[int64]bool{}
		for _, request := range payload.PartySlots {
			if request == nil || seenSlots[request.UPartySlotId] {
				return reject("slot_set_mismatch", 400)
			}
			seenSlots[request.UPartySlotId] = true
			if _, ok := currentByProtocol[request.UPartySlotId]; !ok {
				return reject("foreign_slot", 400)
			}
			if request.UCharacterId <= 0 {
				return reject("character_not_owned", 400)
			}
			charIDs[request.UCharacterId] = true
			if request.UPosterId != nil {
				if posterIDs[*request.UPosterId] {
					return reject("duplicate_poster", 400)
				}
				posterIDs[*request.UPosterId] = true
			}
			if request.UAccessoryId != nil {
				if accessoryIDs[*request.UAccessoryId] {
					return reject("duplicate_accessory", 400)
				}
				accessoryIDs[*request.UAccessoryId] = true
			}
			if int64(request.BonusAbilityEnableFlags)&^int64(protocol.BonusAbilityEnableFlags_All) != 0 {
				return reject("invalid_bonus_flags", 400)
			}
		}
		if len(charIDs) != partySlotCount {
			return reject("duplicate_character", 400)
		}
		if payload.LeaderPosition != nil &&
			(*payload.LeaderPosition < 1 || *payload.LeaderPosition > partySlotCount ||
				!positions[*payload.LeaderPosition]) {
			return reject("invalid_leader", 400)
		}

		charMap := map[int64]int64{}
		keys := make([]int64, 0, len(charIDs))
		for key := range charIDs {
			keys = append(keys, key)
		}
		var charRows []struct {
			ID               int64 `gorm:"column:id"`
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT id, protocol_object_id FROM character_instances WHERE user_id = ? AND protocol_object_id IN ?`,
			accountID,
			keys,
		).Scan(&charRows).Error; err != nil {
			return err
		}
		for _, row := range charRows {
			charMap[row.ProtocolObjectID] = row.ID
		}
		if len(charMap) != len(charIDs) {
			return reject("character_not_owned", 400)
		}
		checkOwned := func(table string, idSet map[int64]bool, reason string) error {
			if len(idSet) == 0 {
				return nil
			}
			ids := make([]int64, 0, len(idSet))
			for key := range idSet {
				ids = append(ids, key)
			}
			var count int64
			if err := tx.WithContext(ctx).Raw(
				fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE user_id = ? AND id IN ?`, table),
				accountID,
				ids,
			).Scan(&count).Error; err != nil {
				return err
			}
			if int(count) != len(idSet) {
				return reject(reason, 400)
			}
			return nil
		}
		if err := checkOwned("poster_instances", posterIDs, "poster_not_owned"); err != nil {
			return err
		}
		if err := checkOwned("accessory_instances", accessoryIDs, "accessory_not_owned"); err != nil {
			return err
		}

		for _, request := range payload.PartySlots {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE triple_cast_party_slots SET character_instance_id = ?, poster_instance_id = ?,
					accessory_instance_id = ?, bonus_ability_enable_flags = ?, updated_at = ?, revision = revision + 1
				WHERE party_id = ? AND protocol_object_id = ?`,
				charMap[request.UCharacterId],
				request.UPosterId,
				request.UAccessoryId,
				int64(request.BonusAbilityEnableFlags),
				now,
				party.ID,
				request.UPartySlotId,
			).Error; err != nil {
				return err
			}
		}
		leaderPosition := party.LeaderPosition
		if payload.LeaderPosition != nil {
			leaderPosition = *payload.LeaderPosition
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE triple_cast_parties SET leader_position = ?, updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ?`,
			leaderPosition,
			now,
			party.ID,
			accountID,
		).Error; err != nil {
			return err
		}
		_, after, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, false)
		if err != nil {
			return err
		}
		party.LeaderPosition = leaderPosition
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         s.buildTripleCastPartyUpdates(party, after),
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TripleCastEditBasic assigns a TripleCast party to one of three group slots.
func (s *Service) TripleCastEditBasic(
	ctx context.Context,
	accountID int64,
	partyOrder int32,
	groupOrder protocol.TripleCastGroupOrder,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if groupOrder < protocol.TripleCastGroupOrder_First ||
		groupOrder > protocol.TripleCastGroupOrder_Third {
		return nil, reject("invalid_order", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		var count int64
		if err := tx.WithContext(ctx).Raw(
			`SELECT COUNT(*) FROM triple_cast_parties WHERE user_id = ? AND party_order = ?`,
			accountID,
			partyOrder,
		).Scan(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return reject("party_not_found", 400)
		}
		var row struct {
			ProtocolObjectID   int64  `gorm:"column:protocol_object_id"`
			StarEnrollCount    int32  `gorm:"column:star_enroll_count"`
			DaiStarEnrollCount int32  `gorm:"column:dai_star_enroll_count"`
			CurrentClassType   int32  `gorm:"column:current_class_type"`
			BestClassType      int32  `gorm:"column:best_class_type"`
			LastSeasonID       *int64 `gorm:"column:last_joined_triple_cast_season_master_id"`
			Order1             *int32 `gorm:"column:party_order_1"`
			Order2             *int32 `gorm:"column:party_order_2"`
			Order3             *int32 `gorm:"column:party_order_3"`
		}
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(`
			SELECT protocol_object_id, star_enroll_count, dai_star_enroll_count, current_class_type, best_class_type,
			       last_joined_triple_cast_season_master_id, party_order_1, party_order_2, party_order_3
			FROM triple_cast_user_basics WHERE user_id = ? FOR UPDATE`,
			accountID).Scan(&row).Error
		if err != nil {
			return err
		}
		if row.ProtocolObjectID == 0 {
			return reject("triple_cast_basic_not_found", 400)
		}
		orders := []*int32{row.Order1, row.Order2, row.Order3}
		target := int(groupOrder)
		for index := 0; index < 3; index++ {
			if index != target && orders[index] != nil && *orders[index] == partyOrder {
				orders[index] = nil
			}
		}
		value := partyOrder
		orders[target] = &value
		now := s.NowMs()
		if err := tx.WithContext(ctx).Exec(`
			UPDATE triple_cast_user_basics SET party_order_1 = ?, party_order_2 = ?, party_order_3 = ?,
				updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
			orders[0], orders[1], orders[2], now, accountID).Error; err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.TripleCastBasic{
				Id:                                 row.ProtocolObjectID,
				StarEnrollCount:                    row.StarEnrollCount,
				DaiStarEnrollCount:                 row.DaiStarEnrollCount,
				CurrentClassType:                   protocol.LeagueClassTypes(row.CurrentClassType),
				BestClassType:                      protocol.LeagueClassTypes(row.BestClassType),
				LastJoinedTripleCastSeasonMasterId: row.LastSeasonID,
				PartyOrder1:                        orders[0],
				PartyOrder2:                        orders[1],
				PartyOrder3:                        orders[2],
			}}},
			CompressUpdates: false,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TripleCastEditSlotPosition updates TripleCast party slot positions.
func (s *Service) TripleCastEditSlotPosition(
	ctx context.Context,
	accountID int64,
	partyOrder int32,
	slots []*protocol.EditPositionSlotPayload,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if slots == nil {
		return nil, reject("slot_set_mismatch", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		if err := s.ensureTripleCastParties(ctx, tx, accountID, now); err != nil {
			return err
		}
		party, before, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, true)
		if err != nil {
			return err
		}
		positions, err := validatePositionSet(before, slots)
		if err != nil {
			return err
		}
		caseSQL, caseArgs := buildPositionCaseSQL(positions)
		if err := tx.WithContext(ctx).Exec(
			`UPDATE triple_cast_party_slots SET position = CASE protocol_object_id `+caseSQL+
				` END, updated_at = ?, revision = revision + 1 WHERE party_id = ?`,
			append(append([]any{}, caseArgs...), now, party.ID)...,
		).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE triple_cast_parties SET updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ?`,
			now,
			party.ID,
			accountID,
		).Error; err != nil {
			return err
		}
		_, after, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, false)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         s.buildTripleCastPartyUpdates(party, after),
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TripleCastSetLeaderPosition sets a TripleCast party's leader position.
func (s *Service) TripleCastSetLeaderPosition(
	ctx context.Context,
	accountID int64,
	partyOrder, leaderPosition int32,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if leaderPosition < 1 || leaderPosition > partySlotCount {
		return nil, reject("invalid_leader", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		if err := s.ensureTripleCastParties(ctx, tx, accountID, now); err != nil {
			return err
		}
		party, before, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, true)
		if err != nil {
			return err
		}
		found := false
		for _, slot := range before {
			if slot.Position == leaderPosition {
				found = true
				break
			}
		}
		if !found {
			return reject("invalid_leader", 400)
		}
		res := tx.WithContext(ctx).Exec(
			`UPDATE triple_cast_parties SET leader_position = ?, updated_at = ?, revision = revision + 1
			 WHERE id = ? AND user_id = ?`,
			leaderPosition,
			now,
			party.ID,
			accountID,
		)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return reject("invalid_leader", 400)
		}
		party.LeaderPosition = leaderPosition
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.TripleCastParty{
				Id:             party.ProtocolObjectID,
				Order:          party.SlotIndex,
				Name:           party.Name,
				LeaderPosition: leaderPosition,
			}}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TripleCastChangeName renames a TripleCast party.
func (s *Service) TripleCastChangeName(
	ctx context.Context,
	accountID int64,
	partyOrder int32,
	name string,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, reject("invalid_name", 400)
	}
	// TripleCastPartyInitializer needs owned characters; C# accounts receive the
	// default character roster at registration.
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		if err := s.ensureTripleCastParties(ctx, tx, accountID, now); err != nil {
			return err
		}
		res := tx.WithContext(ctx).Exec(
			`UPDATE triple_cast_parties SET name = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND party_order = ?`,
			name,
			now,
			accountID,
			partyOrder,
		)
		if res.Error != nil {
			return res.Error
		}
		party, _, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, false)
		if err != nil {
			return err
		}
		party.Name = name
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.TripleCastParty{
				Id:             party.ProtocolObjectID,
				Order:          party.SlotIndex,
				Name:           party.Name,
				LeaderPosition: party.LeaderPosition,
			}}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
