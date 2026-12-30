package userdata

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Initial Characters and Music ///////////////////

func ensureInitialCharacters(ctx context.Context, tx *gorm.DB, accountID, nowMs int64, plan newUserInitializationPlan) error {
	if !plan.masterLoaded || len(plan.characters) == 0 {
		return nil
	}

	costumeIDs := map[int64]int64{}
	var existingCostumes []struct {
		ID              int64 `gorm:"column:id"`
		CostumeMasterID int64 `gorm:"column:costume_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, costume_master_id FROM costume_instances WHERE user_id = ?`, accountID,
	).Scan(&existingCostumes).Error; err != nil {
		return err
	}
	for _, row := range existingCostumes {
		costumeIDs[row.CostumeMasterID] = row.ID
	}
	for _, costumeMasterID := range plan.costumes {
		if costumeMasterID <= 0 || costumeIDs[costumeMasterID] > 0 {
			continue
		}
		costumeID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO costume_instances (id, user_id, costume_master_id, acquired_at, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?, 1)
			 ON CONFLICT (user_id, costume_master_id) DO NOTHING`,
			costumeID, accountID, costumeMasterID, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
		var actualID int64
		if err := tx.WithContext(ctx).Raw(
			`SELECT id FROM costume_instances WHERE user_id = ? AND costume_master_id = ?`,
			accountID, costumeMasterID,
		).Scan(&actualID).Error; err != nil {
			return err
		}
		if actualID > 0 {
			costumeIDs[costumeMasterID] = actualID
		}
	}

	var existingCharacters []struct {
		ID                    int64 `gorm:"column:id"`
		ProtocolObjectID      int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID     int64 `gorm:"column:character_master_id"`
		CharacterBaseID       int64 `gorm:"column:character_base_id"`
		CharacterBaseMasterID int64 `gorm:"column:character_base_master_id"`
		CostumeMasterID       int64 `gorm:"column:costume_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, protocol_object_id, character_master_id,
		        COALESCE(character_base_id, 0) AS character_base_id,
		        COALESCE(character_base_master_id, 0) AS character_base_master_id,
		        COALESCE(costume_master_id, 0) AS costume_master_id
		 FROM character_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&existingCharacters).Error; err != nil {
		return err
	}
	existingByMaster := map[int64]int64{}
	baseIDs := map[int64]int64{}
	for _, row := range existingCharacters {
		existingByMaster[row.CharacterMasterID] = row.ID
		if row.CharacterBaseMasterID > 0 && row.CharacterBaseID > 0 {
			if baseIDs[row.CharacterBaseMasterID] == 0 || row.CharacterBaseID < baseIDs[row.CharacterBaseMasterID] {
				baseIDs[row.CharacterBaseMasterID] = row.CharacterBaseID
			}
		}
	}

	for _, character := range plan.characters {
		baseProtocolID := baseIDs[character.characterBaseID]
		if baseProtocolID == 0 {
			var err error
			baseProtocolID, err = allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			baseIDs[character.characterBaseID] = baseProtocolID
		}
		costumeID := costumeIDs[character.costumeMasterID]
		if existingID := existingByMaster[character.characterMasterID]; existingID > 0 {
			if err := tx.WithContext(ctx).Exec(
				`UPDATE character_instances
				 SET character_base_id = CASE WHEN character_base_id IS NULL OR character_base_id = 0 THEN ? ELSE character_base_id END,
				     character_base_master_id = CASE WHEN character_base_master_id IS NULL OR character_base_master_id = 0 THEN ? ELSE character_base_master_id END,
				     costume_id = CASE WHEN costume_id IS NULL OR costume_id = 0 THEN ? ELSE costume_id END,
				     costume_master_id = CASE WHEN costume_master_id IS NULL OR costume_master_id = 0 THEN ? ELSE costume_master_id END,
				     updated_at = CASE WHEN character_base_id IS NULL OR character_base_id = 0 OR costume_id IS NULL OR costume_id = 0 THEN ? ELSE updated_at END
				 WHERE id = ?`,
				baseProtocolID, character.characterBaseID, costumeID, character.costumeMasterID, nowMs, existingID,
			).Error; err != nil {
				return err
			}
			continue
		}
		protocolID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO character_instances (
				user_id, protocol_object_id, character_master_id, character_base_id,
				character_base_master_id, costume_id, costume_master_id, level, experience,
				star_rank, total_star_point, sense_level, portal_character_id,
				selection_type, acquired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, 0, 0, 1, ?, 1, ?, ?, 1)
			ON CONFLICT (user_id, character_master_id) DO NOTHING`,
			accountID, protocolID, character.characterMasterID, baseProtocolID,
			character.characterBaseID, costumeID, character.costumeMasterID,
			character.characterMasterID, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureInitialMusicStates(ctx context.Context, tx *gorm.DB, accountID, nowMs int64, plan newUserInitializationPlan) error {
	if !plan.masterLoaded || len(plan.musicMasterIDs) == 0 {
		return nil
	}
	existing := map[int64]int64{}
	var rows []struct {
		MusicMasterID    int64 `gorm:"column:music_master_id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT music_master_id, protocol_object_id FROM music_states WHERE user_id = ?`, accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		existing[row.MusicMasterID] = row.ProtocolObjectID
	}
	for _, musicMasterID := range plan.musicMasterIDs {
		protocolID := existing[musicMasterID]
		if protocolID == 0 {
			var err error
			protocolID, err = allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO music_states (
				user_id, music_master_id, protocol_object_id, unlocked, bookmark,
				bookmark_flags, play_count, updated_at, stella_released,
				olivier_release_status, vocal_version, revision
			) VALUES (?, ?, ?, true, false, 0, 0, ?, false, 0, 1, 1)
			ON CONFLICT (user_id, music_master_id) DO UPDATE
			SET protocol_object_id = CASE WHEN music_states.protocol_object_id = 0 THEN EXCLUDED.protocol_object_id ELSE music_states.protocol_object_id END`,
			accountID, musicMasterID, protocolID, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

/////////////////// Initial Parties ///////////////////

func ensureInitialParties(ctx context.Context, tx *gorm.DB, accountID, nowMs int64) error {
	var characterIDs []int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT id FROM character_instances WHERE user_id = ?
		 ORDER BY CASE WHEN protocol_object_id > 0 THEN protocol_object_id ELSE id END, id
		 LIMIT ?`,
		accountID, defaultPartySlotCount,
	).Scan(&characterIDs).Error; err != nil {
		return err
	}

	type partyRow struct {
		ID               int64  `gorm:"column:id"`
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		SlotIndex        int32  `gorm:"column:slot_index"`
		Name             string `gorm:"column:name"`
	}
	var partyRows []partyRow
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, protocol_object_id, slot_index, name FROM parties
		 WHERE user_id = ? AND party_type = 0 ORDER BY slot_index`,
		accountID,
	).Scan(&partyRows).Error; err != nil {
		return err
	}
	partiesByIndex := map[int32]partyRow{}
	for _, row := range partyRows {
		partiesByIndex[row.SlotIndex] = row
	}

	for partyIndex := int32(0); partyIndex < defaultPartyCount; partyIndex++ {
		party, ok := partiesByIndex[partyIndex]
		if !ok {
			protocolID, err := allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			party = partyRow{
				ProtocolObjectID: protocolID,
				SlotIndex:        partyIndex,
				Name:             fmt.Sprintf(defaultPartyNameFormat, partyIndex+1),
			}
			if err := tx.WithContext(ctx).Raw(
				`INSERT INTO parties (
					user_id, protocol_object_id, party_type, slot_index, name,
					leader_position, is_active, updated_at, revision
				) VALUES (?, ?, 0, ?, ?, 1, ?, ?, 1)
				RETURNING id`,
				accountID, protocolID, partyIndex, party.Name, partyIndex == 0, nowMs,
			).Scan(&party.ID).Error; err != nil {
				return err
			}
		} else if party.ProtocolObjectID == 0 {
			protocolID, err := allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`UPDATE parties SET protocol_object_id = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
				protocolID, nowMs, party.ID,
			).Error; err != nil {
				return err
			}
		}

		for position := int32(1); position <= defaultPartySlotCount; position++ {
			var existing struct {
				Position         int32 `gorm:"column:position"`
				ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
			}
			err := tx.WithContext(ctx).Raw(
				`SELECT position, protocol_object_id FROM party_slots WHERE party_id = ? AND position = ?`,
				party.ID, position,
			).Scan(&existing).Error
			if err != nil {
				return err
			}
			protocolID := existing.ProtocolObjectID
			if protocolID == 0 {
				protocolID, err = allocateProtocolObjectID(ctx, tx)
				if err != nil {
					return err
				}
			}
			var characterID *int64
			if int(position-1) < len(characterIDs) {
				id := characterIDs[position-1]
				characterID = &id
			}
			if existing.Position == 0 {
				if err := tx.WithContext(ctx).Exec(
					`INSERT INTO party_slots (
						party_id, position, protocol_object_id, character_instance_id, revision
					) VALUES (?, ?, ?, ?, 1)
					ON CONFLICT (party_id, position) DO NOTHING`,
					party.ID, position, protocolID, characterID,
				).Error; err != nil {
					return err
				}
			} else if existing.ProtocolObjectID == 0 {
				if err := tx.WithContext(ctx).Exec(
					`UPDATE party_slots SET protocol_object_id = ?, revision = revision + 1
					 WHERE party_id = ? AND position = ?`,
					protocolID, party.ID, position,
				).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}

/////////////////// Initial Music, Albums, and Lessons ///////////////////

func buildDefaultMusicMasterIDs(md *protocol.MasterDatabase, now time.Time) []int64 {
	if md.MusicMaster == nil || md.LiveMaster == nil {
		return nil
	}
	playable := map[int64]bool{}
	for _, live := range md.LiveMaster.All() {
		if live.Id > 0 && live.MusicMasterId > 0 {
			playable[live.MusicMasterId] = true
		}
	}
	seen := map[int64]bool{}
	out := make([]int64, 0)
	for _, music := range md.MusicMaster.All() {
		if music.Id <= 0 || music.Invisible || music.IsLongVersion ||
			music.UnlockConditionType != protocol.MusicUnlockConditionTypes_Default ||
			!playable[music.Id] || seen[music.Id] {
			continue
		}
		if music.ReleasedAt != nil && music.ReleasedAt.After(now) {
			continue
		}
		seen[music.Id] = true
		out = append(out, music.Id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func isInitialPossession(unlockText string) bool {
	lower := strings.ToLower(unlockText)
	return strings.TrimSpace(unlockText) != "" &&
		(strings.Contains(unlockText, "初期") ||
			strings.Contains(unlockText, "初始") ||
			strings.Contains(lower, "initial"))
}

func ensureInitialAlbumPresets(ctx context.Context, tx *gorm.DB, accountID, nowMs int64) error {
	for index := 0; index < defaultAlbumPresetCount; index++ {
		var existing struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT protocol_object_id FROM album_presets WHERE user_id = ? AND preset_index = ?`,
			accountID, index,
		).Scan(&existing).Error; err != nil {
			return err
		}
		protocolID := existing.ProtocolObjectID
		if protocolID == 0 {
			var err error
			protocolID, err = allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
		}
		presetJSON := fmt.Sprintf(`{"name":"`+defaultAlbumPresetNameFmt+`","order":%d}`, index+1, index+1)
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO album_presets (
				user_id, preset_index, preset_json, protocol_object_id, updated_at, revision
			) VALUES (?, ?, ?::jsonb, ?, ?, 1)
			ON CONFLICT (user_id, preset_index) DO UPDATE
			SET protocol_object_id = CASE WHEN album_presets.protocol_object_id = 0 THEN EXCLUDED.protocol_object_id ELSE album_presets.protocol_object_id END`,
			accountID, index, presetJSON, protocolID, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureInitialCharacterLessons(ctx context.Context, tx *gorm.DB, accountID, nowMs int64) error {
	var characters []struct {
		ID                    int64 `gorm:"column:id"`
		CharacterBaseMasterID int64 `gorm:"column:character_base_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, COALESCE(character_base_master_id, 0) AS character_base_master_id
		 FROM character_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&characters).Error; err != nil {
		return err
	}
	representatives := map[int64]int64{}
	for _, character := range characters {
		if character.CharacterBaseMasterID > 0 && representatives[character.CharacterBaseMasterID] == 0 {
			representatives[character.CharacterBaseMasterID] = character.ID
		}
	}
	baseIDs := make([]int64, 0, len(representatives))
	for baseID := range representatives {
		baseIDs = append(baseIDs, baseID)
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
	for _, baseID := range baseIDs {
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO user_character_lessons (
				user_id, character_base_master_id, best_score, leader_position,
				reward_received_high_score, created_at, updated_at, revision
			) VALUES (?, ?, 0, 0, 0, ?, ?, 1)
			ON CONFLICT (user_id, character_base_master_id) DO NOTHING`,
			accountID, baseID, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
		for position := int32(1); position <= defaultPartySlotCount; position++ {
			var characterID *int64
			if position == 1 {
				id := representatives[baseID]
				characterID = &id
			}
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO user_character_lesson_slots (
					user_id, character_base_master_id, position, character_instance_id, updated_at
				) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (user_id, character_base_master_id, position) DO NOTHING`,
				accountID, baseID, position, characterID, nowMs,
			).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
