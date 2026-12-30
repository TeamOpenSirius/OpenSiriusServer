package character

import (
	"context"
	"errors"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Character Favorites and Selection ///////////////////

// SetCharacterFavorite executes the SetCharacterFavorite flow.
func (s *Service) SetCharacterFavorite(
	ctx context.Context,
	accountID, characterID int64,
	favorite bool,
) (*Result[*protocol.BooleanResult], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"favorite": favorite,
		}, nowMs); err != nil {
			return err
		}
		character.Favorite = favorite
		update, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: update}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateCharacterSelectionType executes the UpdateCharacterSelectionType flow.
func (s *Service) UpdateCharacterSelectionType(
	ctx context.Context,
	accountID, characterID int64,
	selectionType protocol.CharacterSelectionTypes,
) (*Result[*protocol.BooleanResult], error) {
	if selectionType != protocol.CharacterSelectionTypes_Primary &&
		selectionType != protocol.CharacterSelectionTypes_Secondary &&
		selectionType != protocol.CharacterSelectionTypes_Random {
		return nil, reject(400, "invalid_selection_type")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		master, _ := characterMaster(md, character.CharacterMasterID)
		var secondaryBaseID *int64
		if master != nil && master.SecondaryCharacterBaseMasterId != nil &&
			*master.SecondaryCharacterBaseMasterId > 0 {
			var baseID int64
			if err := tx.WithContext(ctx).Raw(
				`SELECT COALESCE(MIN(character_base_id), 0) FROM character_instances
				 WHERE user_id = ? AND character_base_master_id = ? AND character_base_id > 0`,
				accountID, *master.SecondaryCharacterBaseMasterId,
			).Scan(&baseID).Error; err != nil {
				return err
			}
			if baseID > 0 {
				secondaryBaseID = &baseID
			}
			if (selectionType == protocol.CharacterSelectionTypes_Secondary ||
				selectionType == protocol.CharacterSelectionTypes_Random) && baseID <= 0 {
				return reject(409, "secondary_character_not_owned")
			}
		} else if selectionType == protocol.CharacterSelectionTypes_Secondary ||
			selectionType == protocol.CharacterSelectionTypes_Random {
			return reject(409, "secondary_character_not_available")
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"selection_type":              int32(selectionType),
			"secondary_character_base_id": secondaryBaseID,
		}, nowMs); err != nil {
			return err
		}
		character.SelectionType = int32(selectionType)
		character.SecondaryCharacterBaseID = secondaryBaseID
		update, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: update}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

/////////////////// Portal Character Display ///////////////////

// SetPortalCharacter executes the SetPortalCharacter flow.
func (s *Service) SetPortalCharacter(
	ctx context.Context,
	accountID, baseID, characterID int64,
	isAwakening bool,
) (*Result[*protocol.BooleanResult], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		var userCharacters []characterRow
		if err := tx.WithContext(ctx).Raw(
			`SELECT `+characterSelectColumns+` FROM character_instances
			 WHERE user_id = ? ORDER BY id FOR UPDATE`, accountID,
		).Scan(&userCharacters).Error; err != nil {
			return err
		}
		var targetMasterID int64
		var targetBaseProtocolID int64
		bestExact := false
		for _, row := range userCharacters {
			if row.CharacterBaseMasterID == baseID || row.CharacterBaseID == baseID {
				exact := row.CharacterBaseMasterID == baseID
				if targetMasterID == 0 || (exact && !bestExact) {
					targetMasterID = row.CharacterBaseMasterID
					targetBaseProtocolID = row.CharacterBaseID
					bestExact = exact
				} else if exact == bestExact && row.CharacterBaseMasterID == targetMasterID &&
					row.CharacterBaseID > 0 && (targetBaseProtocolID == 0 || row.CharacterBaseID < targetBaseProtocolID) {
					targetBaseProtocolID = row.CharacterBaseID
				}
			}
		}
		if targetMasterID <= 0 || targetBaseProtocolID <= 0 {
			return reject(404, "character_base_not_found")
		}
		var selected *characterRow
		selectedExact := false
		for i := range userCharacters {
			row := &userCharacters[i]
			if row.CharacterMasterID == characterID || row.ProtocolObjectID == characterID {
				exact := row.CharacterMasterID == characterID
				if selected == nil || (exact && !selectedExact) {
					selected = row
					selectedExact = exact
				}
			}
		}
		if selected == nil {
			return reject(404, "character_not_found")
		}
		selectedMaster, _ := characterMaster(md, selected.CharacterMasterID)
		belongs := selected.CharacterBaseMasterID == targetMasterID ||
			(selectedMaster != nil && selectedMaster.SecondaryCharacterBaseMasterId != nil &&
				*selectedMaster.SecondaryCharacterBaseMasterId == targetMasterID)
		if !belongs {
			return reject(409, "character_actor_mismatch")
		}
		for i := range userCharacters {
			row := &userCharacters[i]
			if row.CharacterBaseMasterID != targetMasterID {
				continue
			}
			if err := s.updateCharacterFields(ctx, tx, row, map[string]any{
				"portal_character_id":             selected.CharacterMasterID,
				"portal_display_awakening_status": isAwakening,
			}, nowMs); err != nil {
				return err
			}
		}
		baseUpdate, err := s.projectPreferenceCharacterBase(
			ctx, tx, accountID, targetMasterID,
		)
		if err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: baseUpdate}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

/////////////////// Character Base Costumes ///////////////////

// SetCharacterBaseCostume executes the SetCharacterBaseCostume flow.
func (s *Service) SetCharacterBaseCostume(
	ctx context.Context,
	accountID, baseMasterID, costumeMasterID int64,
) (*Result[*protocol.BooleanResult], error) {
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	if md.CharacterBaseMaster == nil {
		return nil, reject(404, "character_base_master_not_found")
	}
	if _, ok := md.CharacterBaseMaster.Find(baseMasterID); !ok {
		return nil, reject(404, "character_base_master_not_found")
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		rows, err := s.charactersForBase(ctx, tx, accountID, baseMasterID, true)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return reject(404, "character_not_owned")
		}
		var costume struct {
			ID              int64 `gorm:"column:id"`
			CostumeMasterID int64 `gorm:"column:costume_master_id"`
		}
		err = tx.WithContext(ctx).Table("costume_instances").
			Select("id, costume_master_id").
			Where("user_id = ? AND costume_master_id = ?", accountID, costumeMasterID).
			Take(&costume).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			costumeID, err := AllocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO costume_instances (
					id, user_id, costume_master_id, acquired_at, updated_at, revision
				) VALUES (?, ?, ?, ?, ?, 1)
			`, costumeID, accountID, costumeMasterID, nowMs, nowMs).Error; err != nil {
				return err
			}
			costume.ID = costumeID
			costume.CostumeMasterID = costumeMasterID
		} else if err != nil {
			return err
		}
		for i := range rows {
			if err := s.updateCharacterFields(ctx, tx, &rows[i], map[string]any{
				"costume_id":        costume.ID,
				"costume_master_id": costumeMasterID,
			}, nowMs); err != nil {
				return err
			}
		}
		baseUpdate, err := s.projectCharacterBase(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: baseUpdate}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
