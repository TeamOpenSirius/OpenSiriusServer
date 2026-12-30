package party

import (
	"context"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Initialization Hook ///////////////////

// ensureInitialized invokes the injected account initialization callback.
func (s *Service) ensureInitialized(ctx context.Context, accountID int64) error {
	if s == nil || s.hooks.EnsureInitialized == nil {
		return nil
	}
	return s.hooks.EnsureInitialized(ctx, accountID)
}

/////////////////// Normal Party Editing ///////////////////

// ChangePartyName renames a normal party.
func (s *Service) ChangePartyName(
	ctx context.Context,
	accountID, partyID int64,
	name string,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || partyID <= 0 {
		return nil, reject("party_not_found", 400)
	}
	if strings.TrimSpace(name) == "" {
		return nil, reject("invalid_name", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		party, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID)
		if err != nil {
			return err
		}
		res := tx.WithContext(ctx).Exec(`UPDATE parties SET name = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0`, name, s.NowMs(), party.ID, accountID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return reject("party_not_found", 400)
		}
		party.Name = name
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         []protocol.IDataObjectUnion{{Value: partyProtocol(party)}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// applyNormalPartyEdit applies a validated full normal-party edit.
func (s *Service) applyNormalPartyEdit(
	ctx context.Context,
	accountID, partyID int64,
	payload *protocol.EditPartyPayload,
	recommended bool,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		var exists int64
		if err := tx.WithContext(ctx).
			Raw(`SELECT id FROM auth_accounts WHERE id = ?`, accountID).
			Scan(&exists).Error; err != nil || exists == 0 {
			if err != nil {
				return err
			}
			return reject("party_not_found", 400)
		}
		party, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID)
		if err != nil {
			return err
		}
		beforeSlots, err := s.loadNormalPartySlots(ctx, tx, accountID, party.ID)
		if err != nil {
			return err
		}
		charInternal, posterInternal, accessoryInternal, err := s.validateNormalPartyEdit(
			ctx,
			tx,
			accountID,
			party,
			beforeSlots,
			payload,
			recommended,
		)
		if err != nil {
			return err
		}

		previousByProtocol := map[int64]piPartySlotRow{}
		for _, slot := range beforeSlots {
			previousByProtocol[slot.ProtocolObjectID] = slot
		}
		changedSlotCount := 0
		var affectedAccessoryInternalIDs []int64
		for _, request := range payload.PartySlots {
			before := previousByProtocol[request.UPartySlotId]
			beforeAccessory := before.AccessoryInstanceID
			afterAccessory := accInternalPtr(accessoryInternal, request.UAccessoryId)
			if !ptrInt64Eq(beforeAccessory, afterAccessory) {
				if beforeAccessory != nil {
					affectedAccessoryInternalIDs = append(
						affectedAccessoryInternalIDs,
						*beforeAccessory,
					)
				}
				if afterAccessory != nil {
					affectedAccessoryInternalIDs = append(
						affectedAccessoryInternalIDs,
						*afterAccessory,
					)
				}
			}
			bonusBefore := protocol.BonusAbilityEnableFlags(before.BonusAbilityEnableFlags)
			if before.CharacterProtocolID != request.UCharacterId ||
				!ptrInt64Eq(before.PosterInstanceID, request.UPosterId) ||
				!ptrInt64Eq(beforeAccessory, request.UAccessoryId) ||
				bonusBefore != request.BonusAbilityEnableFlags {
				changedSlotCount++
			}
		}
		leaderChanged := payload.LeaderPosition != nil &&
			*payload.LeaderPosition != party.LeaderPosition

		now := s.NowMs()
		if !recommended && changedSlotCount == 0 && !leaderChanged {
			updates, err := s.buildNormalPartyUpdates(ctx, tx, accountID, party, nil)
			if err != nil {
				return err
			}
			out = PartyInboxResult[*protocol.BooleanResult]{
				Payload:         &protocol.BooleanResult{IsSuccess: true},
				Updates:         updates,
				CompressUpdates: false,
			}
			return nil
		}

		for _, request := range payload.PartySlots {
			characterID := charInternal[request.UCharacterId]
			posterID := posterInternalPtr(posterInternal, request.UPosterId)
			accessoryID := accInternalPtr(accessoryInternal, request.UAccessoryId)
			if err := tx.WithContext(ctx).Exec(`
				UPDATE party_slots SET character_instance_id = ?, poster_instance_id = ?,
					accessory_instance_id = ?, bonus_ability_enable_flags = ?, revision = revision + 1
				WHERE party_id = ? AND protocol_object_id = ?`,
				characterID,
				posterID,
				accessoryID,
				int64(request.BonusAbilityEnableFlags),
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
		if err := tx.WithContext(ctx).Exec(`UPDATE parties SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0`,
			leaderPosition, now, party.ID, accountID).Error; err != nil {
			return err
		}
		party.LeaderPosition = leaderPosition
		updates, err := s.buildNormalPartyUpdates(
			ctx,
			tx,
			accountID,
			party,
			affectedAccessoryInternalIDs,
		)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         updates,
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// EditParty applies a manual or recommended normal-party edit.
func (s *Service) EditParty(
	ctx context.Context,
	accountID, partyID int64,
	payload *protocol.EditPartyPayload,
	recommended bool,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	return s.applyNormalPartyEdit(ctx, accountID, partyID, payload, recommended)
}

// CopyParty copies one normal party to another normal party order.
func (s *Service) CopyParty(
	ctx context.Context,
	accountID int64,
	srcOrder, destOrder int32,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if srcOrder < 0 || srcOrder >= normalPartyCount ||
		destOrder < 0 || destOrder >= normalPartyCount {
		return nil, reject("invalid_order", 400)
	}
	if srcOrder == destOrder {
		return nil, reject("same_party", 400)
	}
	// C# provisions default characters and 12 normal parties (orders 0..11) at
	// account registration; ensure Go's deferred initialization has run first.
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		first, second := srcOrder, destOrder
		if first > second {
			first, second = second, first
		}
		if _, err := s.loadNormalPartyByOrder(ctx, tx, accountID, first); err != nil {
			return err
		}
		if _, err := s.loadNormalPartyByOrder(ctx, tx, accountID, second); err != nil {
			return err
		}
		source, err := s.loadNormalPartyByOrder(ctx, tx, accountID, srcOrder)
		if err != nil {
			return err
		}
		destination, err := s.loadNormalPartyByOrder(ctx, tx, accountID, destOrder)
		if err != nil {
			return err
		}
		sourceSlots, err := s.loadNormalPartySlots(ctx, tx, accountID, source.ID)
		if err != nil {
			return err
		}
		destinationBefore, err := s.loadNormalPartySlots(ctx, tx, accountID, destination.ID)
		if err != nil {
			return err
		}
		if len(sourceSlots) != partySlotCount || len(destinationBefore) != partySlotCount {
			return reject("slot_set_mismatch", 400)
		}
		sourceByPosition := map[int32]piPartySlotRow{}
		for _, slot := range sourceSlots {
			sourceByPosition[slot.Position] = slot
		}
		var affectedAccessories []int64
		for _, destinationSlot := range destinationBefore {
			sourceSlot, ok := sourceByPosition[destinationSlot.Position]
			if !ok {
				return reject("slot_set_mismatch", 400)
			}
			if destinationSlot.AccessoryInstanceID != nil {
				affectedAccessories = append(
					affectedAccessories,
					*destinationSlot.AccessoryInstanceID,
				)
			}
			if sourceSlot.AccessoryInstanceID != nil {
				affectedAccessories = append(
					affectedAccessories,
					*sourceSlot.AccessoryInstanceID,
				)
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE party_slots SET character_instance_id = ?, poster_instance_id = ?,
					accessory_instance_id = ?, costume_master_id = ?, bonus_ability_enable_flags = ?,
					revision = revision + 1
				WHERE party_id = ? AND position = ?`,
				sourceSlot.CharacterInstanceID,
				sourceSlot.PosterInstanceID,
				sourceSlot.AccessoryInstanceID,
				sourceSlot.CostumeMasterID,
				sourceSlot.BonusAbilityEnableFlags,
				destination.ID,
				destinationSlot.Position,
			).Error; err != nil {
				return err
			}
		}
		now := s.NowMs()
		if err := tx.WithContext(ctx).Exec(`UPDATE parties SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0`,
			source.LeaderPosition, now, destination.ID, accountID).Error; err != nil {
			return err
		}
		destination.LeaderPosition = source.LeaderPosition
		updates, err := s.buildNormalPartyUpdates(
			ctx,
			tx,
			accountID,
			destination,
			affectedAccessories,
		)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         updates,
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// EditPartyPosition updates normal-party slot positions after full validation.
func (s *Service) EditPartyPosition(
	ctx context.Context,
	accountID, partyID int64,
	slots []*protocol.EditPositionSlotPayload,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		party, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID)
		if err != nil {
			return err
		}
		before, err := s.loadNormalPartySlots(ctx, tx, accountID, party.ID)
		if err != nil {
			return err
		}
		positions, err := validatePositionSet(before, slots)
		if err != nil {
			return err
		}
		now := s.NowMs()
		caseSQL, caseArgs := buildPositionCaseSQL(positions)
		if err := tx.WithContext(ctx).Exec(
			`UPDATE party_slots SET position = CASE protocol_object_id `+caseSQL+
				` END, revision = revision + 1 WHERE party_id = ?`,
			append(caseArgs, party.ID)...,
		).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE parties SET updated_at = ?, revision = revision + 1
			 WHERE id = ? AND user_id = ? AND party_type = 0`,
			now,
			party.ID,
			accountID,
		).Error; err != nil {
			return err
		}
		updates, err := s.buildNormalPartyUpdates(ctx, tx, accountID, party, nil)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         updates,
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetPartyLeader updates a normal party's leader position.
func (s *Service) SetPartyLeader(
	ctx context.Context,
	accountID, partyID int64,
	leaderPosition int32,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		party, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID)
		if err != nil {
			return err
		}
		if leaderPosition < 1 || leaderPosition > partySlotCount {
			return reject("invalid_leader", 400)
		}
		var occupied int64
		if err := tx.WithContext(ctx).Raw(
			`SELECT COUNT(*) FROM party_slots WHERE party_id = ? AND position = ?`,
			party.ID,
			leaderPosition,
		).Scan(&occupied).Error; err != nil {
			return err
		}
		if occupied != 1 {
			return reject("invalid_leader", 400)
		}
		res := tx.WithContext(ctx).Exec(`UPDATE parties SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0`,
			leaderPosition, s.NowMs(), party.ID, accountID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return reject("party_not_found", 400)
		}
		party.LeaderPosition = leaderPosition
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         []protocol.IDataObjectUnion{{Value: partyProtocol(party)}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetMultiParty sets the user's multi-party preference to a normal party.
func (s *Service) SetMultiParty(
	ctx context.Context,
	accountID, partyID int64,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		if _, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID); err != nil {
			return err
		}
		now := s.NowMs()
		res := tx.WithContext(ctx).Exec(
			`UPDATE user_preferences SET multi_party_id = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
			partyID,
			now,
			accountID,
		)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return reject("party_not_found", 400)
		}
		var row struct {
			ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
			BirthDate        *int64 `gorm:"column:birth_date"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT pref.protocol_object_id, up.birth_date
			FROM user_preferences pref
			JOIN user_profiles up ON up.user_id = pref.user_id
			WHERE pref.user_id = ?`, accountID).Scan(&row).Error; err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.UserPreference{
				Id:           row.ProtocolObjectID,
				MultiPartyId: partyID,
				BirthDate:    timePtr(row.BirthDate),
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
