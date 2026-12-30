package party

import (
	"context"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Lesson Party State ///////////////////

// loadCharacterBaseRows loads all owned character instances for a base master.
func (s *Service) loadCharacterBaseRows(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID int64,
) ([]piCharacterRow, error) {
	var rows []piCharacterRow
	err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, character_master_id, character_base_id,
		       character_base_master_id, costume_master_id, level, star_rank,
		       total_star_point, key_mission_level, portal_character_id, portal_display_awakening_status
		FROM character_instances WHERE user_id = ? AND character_base_master_id = ?
		ORDER BY id`, accountID, baseMasterID).Scan(&rows).Error
	return rows, err
}

// representsCharacterBase reports whether a character belongs to the requested base.
func representsCharacterBase(
	row piCharacterRow,
	baseMasterID int64,
	md *protocol.MasterDatabase,
) bool {
	if row.CharacterBaseMasterID != nil && *row.CharacterBaseMasterID == baseMasterID {
		return true
	}
	if md != nil && md.CharacterMaster != nil {
		if master, ok := md.CharacterMaster.Find(row.CharacterMasterID); ok &&
			master.SecondaryCharacterBaseMasterId != nil {
			return *master.SecondaryCharacterBaseMasterId == baseMasterID
		}
	}
	return false
}

// lessonSlotCountForStarRank returns the unlocked lesson slot count.
func lessonSlotCountForStarRank(starRank int32) int32 {
	switch {
	case starRank <= 4:
		return 1
	case starRank <= 14:
		return 2
	case starRank <= 24:
		return 3
	case starRank <= 34:
		return 4
	default:
		return 5
	}
}

// resolveLessonLeader returns a valid stored leader or the first occupied slot.
func resolveLessonLeader(stored int32, occupied []int32) int32 {
	valid := map[int32]bool{}
	for _, position := range occupied {
		if position >= 1 && position <= 5 {
			valid[position] = true
		}
	}
	if valid[stored] {
		return stored
	}
	for position := int32(1); position <= 5; position++ {
		if valid[position] {
			return position
		}
	}
	return 0
}

// loadLessonState loads a character lesson party and normalizes empty slots.
func (s *Service) loadLessonState(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID int64,
) (*protocol.CharacterLesson, bool, error) {
	var lessonRow struct {
		BestScore               int64 `gorm:"column:best_score"`
		LeaderPosition          int32 `gorm:"column:leader_position"`
		RewardReceivedHighScore int64 `gorm:"column:reward_received_high_score"`
	}
	res := tx.WithContext(ctx).Raw(`
		SELECT best_score, leader_position, reward_received_high_score
		FROM user_character_lessons WHERE user_id = ? AND character_base_master_id = ?`,
		accountID, baseMasterID).Scan(&lessonRow)
	if res.Error != nil {
		return nil, false, res.Error
	}
	exists := res.RowsAffected > 0
	byPosition := map[int32]*int64{}
	if exists {
		var slotRows []struct {
			Position         int32  `gorm:"column:position"`
			CharacterProtoID *int64 `gorm:"column:character_protocol_id"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT s.position, c.protocol_object_id AS character_protocol_id
			FROM user_character_lesson_slots s
			LEFT JOIN character_instances c ON c.id = s.character_instance_id AND c.user_id = s.user_id
			WHERE s.user_id = ? AND s.character_base_master_id = ?`,
			accountID, baseMasterID).Scan(&slotRows).Error; err != nil {
			return nil, false, err
		}
		for _, row := range slotRows {
			byPosition[row.Position] = row.CharacterProtoID
		}
	}
	slots := make([]*protocol.CharacterLessonSlot, 0, 5)
	occupied := []int32{}
	for position := int32(1); position <= 5; position++ {
		characterID := byPosition[position]
		if characterID != nil && *characterID > 0 {
			value := *characterID
			characterID = &value
			occupied = append(occupied, position)
		} else {
			characterID = nil
		}
		slots = append(slots, &protocol.CharacterLessonSlot{
			Position:       position,
			SetCharacterId: characterID,
		})
	}
	return &protocol.CharacterLesson{
		CharacterBaseMasterId:   baseMasterID,
		SetCharacters:           slots,
		BestScore:               lessonRow.BestScore,
		LeaderPosition:          resolveLessonLeader(lessonRow.LeaderPosition, occupied),
		RewardReceivedHighScore: lessonRow.RewardReceivedHighScore,
	}, exists, nil
}

// ensureLessonPartySlots creates missing lesson party rows and slots.
func (s *Service) ensureLessonPartySlots(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID, defaultInstanceID int64,
	now int64,
) error {
	res := tx.WithContext(ctx).Exec(`
		INSERT INTO user_character_lessons (user_id, character_base_master_id, best_score, leader_position, reward_received_high_score, created_at, updated_at, revision)
		VALUES (?, ?, 0, 1, 0, ?, ?, 1)
		ON CONFLICT (user_id, character_base_master_id) DO NOTHING`,
		accountID, baseMasterID, now, now)
	if res.Error != nil {
		return res.Error
	}
	for position := int32(1); position <= 5; position++ {
		var characterID *int64
		if position == 1 {
			value := defaultInstanceID
			characterID = &value
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO user_character_lesson_slots (user_id, character_base_master_id, position, character_instance_id, updated_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (user_id, character_base_master_id, position) DO NOTHING`,
			accountID, baseMasterID, position, characterID, now).Error; err != nil {
			return err
		}
	}
	return nil
}

// validateLessonBaseMaster validates a character base master when data is loaded.
func (s *Service) validateLessonBaseMaster(baseMasterID int64) error {
	md := s.masterDB()
	if md != nil && md.CharacterBaseMaster != nil {
		if _, ok := md.CharacterBaseMaster.Find(baseMasterID); !ok {
			return reject("character_base_master_not_found", 404)
		}
	}
	return nil
}

/////////////////// Lesson Party Commands ///////////////////

// CreateLessonParty creates or backfills a lesson party without overwriting edits.
func (s *Service) CreateLessonParty(
	ctx context.Context,
	accountID, baseMasterID int64,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || baseMasterID <= 0 {
		return nil, reject("invalid_character_base_master_id", 400)
	}
	if err := s.validateLessonBaseMaster(baseMasterID); err != nil {
		return nil, err
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		state, exists, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		var fallbackID *int64
		for _, slot := range state.SetCharacters {
			if slot.SetCharacterId == nil {
				continue
			}
			var internalID int64
			if err := tx.WithContext(ctx).Raw(
				`SELECT id FROM character_instances WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`,
				accountID,
				*slot.SetCharacterId,
			).Scan(&internalID).Error; err != nil {
				return err
			}
			if internalID > 0 {
				fallbackID = &internalID
				break
			}
		}
		if fallbackID == nil || !exists {
			var selected []struct{ ID int64 }
			if err := tx.WithContext(ctx).Raw(`SELECT id FROM character_instances WHERE user_id = ? AND character_base_master_id = ?
				ORDER BY character_master_id, protocol_object_id LIMIT 1`,
				accountID, baseMasterID).Scan(&selected).Error; err != nil {
				return err
			}
			if len(selected) == 0 {
				return reject("no_owned_character_for_base", 400)
			}
			fallbackID = &selected[0].ID
		}
		if err := s.ensureLessonPartySlots(
			ctx,
			tx,
			accountID,
			baseMasterID,
			*fallbackID,
			now,
		); err != nil {
			return err
		}
		updated, _, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: updated}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetLessonParty sets unlocked lesson slots with ownership and leader validation.
func (s *Service) SetLessonParty(
	ctx context.Context,
	accountID, baseMasterID int64,
	payload *protocol.SetLessonPartyPayload,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, reject("invalid_account", 400)
	}
	if err := s.validateLessonBaseMaster(baseMasterID); err != nil {
		return nil, err
	}
	if payload == nil || payload.Slots == nil {
		return nil, reject("lesson_party_slots_missing", 400)
	}
	slots := payload.Slots
	orders := map[int32]bool{}
	characterProtocolIDs := map[int64]bool{}
	for _, slot := range slots {
		if slot == nil || slot.CharacterId <= 0 {
			return nil, reject("lesson_party_character_id_invalid", 400)
		}
		if orders[slot.Order] {
			return nil, reject("lesson_party_position_duplicated", 400)
		}
		orders[slot.Order] = true
		if characterProtocolIDs[slot.CharacterId] {
			return nil, reject("lesson_party_character_duplicated", 400)
		}
		characterProtocolIDs[slot.CharacterId] = true
	}

	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		baseRows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		if len(baseRows) == 0 {
			return reject("no_owned_character_for_base", 400)
		}
		maxStarRank := int32(0)
		for _, row := range baseRows {
			if row.StarRank > maxStarRank {
				maxStarRank = row.StarRank
			}
		}
		unlockedCount := lessonSlotCountForStarRank(maxStarRank)
		if int32(len(slots)) > unlockedCount {
			return reject("lesson_party_position_locked", 400)
		}
		for _, slot := range slots {
			if slot.Order < 1 || slot.Order > unlockedCount {
				return reject("lesson_party_position_locked", 400)
			}
		}
		ownedByProtocol := map[int64]piCharacterRow{}
		for _, row := range baseRows {
			ownedByProtocol[row.ProtocolObjectID] = row
		}
		if len(characterProtocolIDs) > 0 {
			ids := make([]int64, 0, len(characterProtocolIDs))
			for id := range characterProtocolIDs {
				ids = append(ids, id)
			}
			var extra []piCharacterRow
			if err := tx.WithContext(ctx).Raw(`
				SELECT id, protocol_object_id, character_master_id, character_base_id,
				       character_base_master_id, costume_master_id, level, star_rank,
				       total_star_point, key_mission_level, portal_character_id, portal_display_awakening_status
				FROM character_instances WHERE user_id = ? AND protocol_object_id IN ?`,
				accountID,
				ids,
			).Scan(&extra).Error; err != nil {
				return err
			}
			for _, row := range extra {
				ownedByProtocol[row.ProtocolObjectID] = row
			}
		}
		md := s.masterDB()
		hasTarget := false
		for _, slot := range slots {
			row, ok := ownedByProtocol[slot.CharacterId]
			if !ok {
				return reject("lesson_party_character_not_owned", 400)
			}
			if representsCharacterBase(row, baseMasterID, md) {
				hasTarget = true
			}
		}
		if !hasTarget {
			return reject("lesson_target_character_missing", 400)
		}

		_, exists, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		if !exists {
			var defaultID int64
			for _, row := range baseRows {
				if representsCharacterBase(row, baseMasterID, md) {
					defaultID = row.ID
					break
				}
			}
			if err := s.ensureLessonPartySlots(
				ctx,
				tx,
				accountID,
				baseMasterID,
				defaultID,
				now,
			); err != nil {
				return err
			}
		}

		replaceMap := map[int32]int64{}
		for _, slot := range slots {
			replaceMap[slot.Order] = ownedByProtocol[slot.CharacterId].ID
		}
		changed := false
		for position := int32(1); position <= unlockedCount; position++ {
			var wanted *int64
			if id, ok := replaceMap[position]; ok {
				value := id
				wanted = &value
			}
			var currentID *int64
			err := tx.WithContext(ctx).Raw(`SELECT character_instance_id FROM user_character_lesson_slots
				WHERE user_id = ? AND character_base_master_id = ? AND position = ?`,
				accountID,
				baseMasterID,
				position,
			).Scan(&currentID).Error
			if err != nil {
				return err
			}
			if !ptrInt64Eq(currentID, wanted) {
				changed = true
			}
			if err := tx.WithContext(ctx).Exec(`UPDATE user_character_lesson_slots SET character_instance_id = ?, updated_at = ?
				WHERE user_id = ? AND character_base_master_id = ? AND position = ?`,
				wanted,
				now,
				accountID,
				baseMasterID,
				position,
			).Error; err != nil {
				return err
			}
		}
		if changed {
			if err := tx.WithContext(ctx).Exec(`UPDATE user_character_lessons SET updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND character_base_master_id = ?`,
				now,
				accountID,
				baseMasterID,
			).Error; err != nil {
				return err
			}
		}
		updated, _, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: updated}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetLessonPartyLeader updates the leader position of a character lesson party.
func (s *Service) SetLessonPartyLeader(
	ctx context.Context,
	accountID, baseMasterID int64,
	leaderPosition int32,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, reject("invalid_account", 400)
	}
	if err := s.validateLessonBaseMaster(baseMasterID); err != nil {
		return nil, err
	}
	if leaderPosition < 1 || leaderPosition > 5 {
		return nil, reject("lesson_leader_position_invalid", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		_, exists, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		if !exists {
			return reject("lesson_party_not_found", 404)
		}
		var occupied int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM user_character_lesson_slots s
			JOIN character_instances c ON c.id = s.character_instance_id AND c.user_id = s.user_id
			WHERE s.user_id = ? AND s.character_base_master_id = ? AND s.position = ?`,
			accountID,
			baseMasterID,
			leaderPosition,
		).Scan(&occupied).Error; err != nil {
			return err
		}
		if occupied == 0 {
			return reject("lesson_leader_slot_empty", 400)
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE user_character_lessons SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND character_base_master_id = ?`,
			leaderPosition,
			now,
			accountID,
			baseMasterID,
		).Error; err != nil {
			return err
		}
		updated, _, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: updated}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SkipLesson retires the caller's active lesson session without granting rewards.
func (s *Service) SkipLesson(
	ctx context.Context,
	accountID int64,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, reject("invalid_account", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		if err := tx.WithContext(ctx).Exec(`
			UPDATE live_sessions SET state = ?, completed_at = ?, retired_at = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND state = ? AND mode IN (?, ?)`,
			liveSessionStateRetired,
			now,
			now,
			now,
			accountID,
			liveSessionStateStarted,
			csLiveModeLesson,
			liveModeLesson,
		).Error; err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
