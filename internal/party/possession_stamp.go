package party

import (
	"context"
	"database/sql"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Costume Favorites ///////////////////

// SetCostumeFavorite sets or clears a costume favorite for a character base.
func (s *Service) SetCostumeFavorite(
	ctx context.Context,
	accountID, costumeMasterID, baseMasterID int64,
	favorite bool,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if costumeMasterID <= 0 || baseMasterID <= 0 {
		return nil, reject("invalid_costume_favorite_request", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		md := s.masterDB()
		costumeID := costumeMasterID
		if md != nil && md.CostumeMaster != nil {
			if _, ok := md.CostumeMaster.Find(costumeID); !ok {
				var resolved int64
				if err := tx.WithContext(ctx).Raw(
					`SELECT costume_master_id FROM costume_instances WHERE user_id = ? AND id = ? LIMIT 1`,
					accountID,
					costumeID,
				).Scan(&resolved).Error; err != nil {
					return err
				}
				if resolved <= 0 {
					return reject("costume_master_not_found", 404)
				}
				if _, ok := md.CostumeMaster.Find(resolved); !ok {
					return reject("costume_master_not_found", 404)
				}
				costumeID = resolved
			}
		} else {
			var existingCostume int64
			if err := tx.WithContext(ctx).Raw(
				`SELECT COUNT(*) FROM costume_instances WHERE user_id = ? AND (costume_master_id = ? OR id = ?)`,
				accountID,
				costumeID,
				costumeID,
			).Scan(&existingCostume).Error; err != nil {
				return err
			}
			if existingCostume == 0 {
				return reject("costume_master_not_found", 404)
			}
		}

		baseID := baseMasterID
		if md != nil && md.CharacterBaseMaster != nil {
			if _, ok := md.CharacterBaseMaster.Find(baseID); !ok {
				var resolved int64
				if err := tx.WithContext(ctx).Raw(`SELECT character_base_master_id FROM character_instances
					WHERE user_id = ? AND character_base_id = ? AND character_base_master_id IS NOT NULL LIMIT 1`,
					accountID,
					baseID,
				).Scan(&resolved).Error; err != nil {
					return err
				}
				if resolved <= 0 {
					return reject("character_base_master_not_found", 404)
				}
				if _, ok := md.CharacterBaseMaster.Find(resolved); !ok {
					return reject("character_base_master_not_found", 404)
				}
				baseID = resolved
			}
		}

		now := s.NowMs()
		if favorite {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO costume_favorites (user_id, costume_master_id, character_base_master_id, updated_at)
				VALUES (?, ?, ?, ?)
				ON CONFLICT (user_id, costume_master_id, character_base_master_id) DO UPDATE SET updated_at = EXCLUDED.updated_at`,
				accountID,
				costumeID,
				baseID,
				now,
			).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(`
				DELETE FROM costume_favorites WHERE user_id = ? AND costume_master_id = ? AND character_base_master_id = ?`,
				accountID,
				costumeID,
				baseID,
			).Error; err != nil {
				return err
			}
		}
		var ids []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT costume_master_id FROM costume_favorites
			WHERE user_id = ? AND character_base_master_id = ? ORDER BY costume_master_id`,
			accountID,
			baseID,
		).Scan(&ids).Error; err != nil {
			return err
		}
		if ids == nil {
			ids = []int64{}
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.FavoriteCostume{
				Id:                       baseID,
				CharacterBaseMasterId:    baseID,
				FavoriteCostumeMasterIds: ids,
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

/////////////////// Stamp State and Ordering ///////////////////

// readStampState loads owned and favorite stamps.
func (s *Service) readStampState(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*protocol.Stamp, error) {
	var publicUserID int64
	if err := tx.WithContext(ctx).
		Raw(`SELECT public_user_id FROM auth_accounts WHERE id = ?`, accountID).
		Scan(&publicUserID).Error; err != nil {
		return nil, err
	}
	objectID := publicUserID
	var importedStampObjectID *int64
	_ = tx.WithContext(ctx).
		Raw(`SELECT stamp_object_id FROM official_user_imports WHERE account_id = ? LIMIT 1`, accountID).
		Scan(&importedStampObjectID).Error
	if importedStampObjectID != nil && *importedStampObjectID > 0 {
		objectID = *importedStampObjectID
	}
	owned := []int64{}
	if err := tx.WithContext(ctx).Raw(`
		SELECT item_master_id FROM asset_item_stacks
		WHERE user_id = ? AND item_type = ? AND quantity > 0 ORDER BY item_master_id`,
		accountID,
		int32(protocol.ThingTypes_Stamp),
	).Scan(&owned).Error; err != nil {
		return nil, err
	}
	favorites := []int64{}
	if err := tx.WithContext(ctx).Raw(`
		SELECT stamp_master_id FROM favorite_stamps WHERE user_id = ? ORDER BY ordinal, stamp_master_id`,
		accountID).Scan(&favorites).Error; err != nil {
		return nil, err
	}
	return &protocol.Stamp{
		Id:                     objectID,
		StampMasterIds:         uniqueInt64(owned),
		FavoriteStampMasterIds: favorites,
	}, nil
}

// AddFavoriteStamp adds an owned or default stamp to favorites.
func (s *Service) AddFavoriteStamp(
	ctx context.Context,
	accountID, stampID int64,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || stampID <= 0 {
		return nil, reject("invalid_stamp_master_id", 400)
	}
	md := s.masterDB()
	isDefault := false
	if md != nil && md.StampMaster != nil {
		master, ok := md.StampMaster.Find(stampID)
		if !ok {
			return nil, reject("stamp_master_not_found", 404)
		}
		isDefault = master.IsDefault
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		if md == nil || md.StampMaster == nil {
			var stampExists int64
			_ = tx.WithContext(ctx).Raw(
				`SELECT COUNT(*) FROM asset_item_stacks WHERE user_id = ? AND item_master_id = ? AND item_type = ?`,
				accountID,
				stampID,
				int32(protocol.ThingTypes_Stamp),
			).Scan(&stampExists).Error
			if stampExists > 0 {
				isDefault = true
			}
		}
		owned := isDefault
		if !owned {
			var quantity int64
			if err := tx.WithContext(ctx).Raw(`SELECT COALESCE(quantity, 0) FROM asset_item_stacks
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
				accountID,
				int32(protocol.ThingTypes_Stamp),
				stampID,
			).Scan(&quantity).Error; err != nil {
				return err
			}
			owned = quantity > 0
		}
		if !owned {
			return reject("stamp_not_owned", 409)
		}
		var maxOrdinal sql.NullInt64
		if err := tx.WithContext(ctx).Raw(
			`SELECT MAX(ordinal) FROM favorite_stamps WHERE user_id = ?`,
			accountID,
		).Scan(&maxOrdinal).Error; err != nil {
			return err
		}
		nextOrdinal := int64(1)
		if maxOrdinal.Valid {
			nextOrdinal = maxOrdinal.Int64 + 1
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO favorite_stamps (user_id, stamp_master_id, ordinal, updated_at)
			VALUES (?, ?, ?, ?) ON CONFLICT (user_id, stamp_master_id) DO NOTHING`,
			accountID,
			stampID,
			nextOrdinal,
			now,
		).Error; err != nil {
			return err
		}
		missionUpdates, missionEffects, err := s.reconcileStampMissions(
			ctx,
			tx,
			accountID,
			now,
		)
		if err != nil {
			return err
		}
		stamp, err := s.readStampState(ctx, tx, accountID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: append(
				[]protocol.IDataObjectUnion{{Value: stamp}},
				missionUpdates...,
			),
			Effects: missionEffects,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// RemoveFavoriteStamp removes a stamp from favorites.
func (s *Service) RemoveFavoriteStamp(
	ctx context.Context,
	accountID, stampID int64,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || stampID <= 0 {
		return nil, reject("invalid_stamp_master_id", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Exec(
			`DELETE FROM favorite_stamps WHERE user_id = ? AND stamp_master_id = ?`,
			accountID,
			stampID,
		).Error; err != nil {
			return err
		}
		rows, err := s.readStampOrderRows(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if err := s.normalizeStampOrdinals(ctx, tx, accountID, rows, s.NowMs()); err != nil {
			return err
		}
		missionUpdates, missionEffects, err := s.reconcileStampMissions(
			ctx,
			tx,
			accountID,
			s.NowMs(),
		)
		if err != nil {
			return err
		}
		stamp, err := s.readStampState(ctx, tx, accountID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: append(
				[]protocol.IDataObjectUnion{{Value: stamp}},
				missionUpdates...,
			),
			Effects: missionEffects,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// readStampOrderRows loads favorite stamps ordered by ordinal.
func (s *Service) readStampOrderRows(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) ([]struct {
	StampMasterID int64 `gorm:"column:stamp_master_id"`
	Ordinal       int32 `gorm:"column:ordinal"`
}, error) {
	var rows []struct {
		StampMasterID int64 `gorm:"column:stamp_master_id"`
		Ordinal       int32 `gorm:"column:ordinal"`
	}
	err := tx.WithContext(ctx).Raw(
		`SELECT stamp_master_id, ordinal FROM favorite_stamps WHERE user_id = ? ORDER BY ordinal`,
		accountID,
	).Scan(&rows).Error
	return rows, err
}

// normalizeStampOrdinals compacts favorite stamp ordinals without collisions.
func (s *Service) normalizeStampOrdinals(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	rows []struct {
		StampMasterID int64 `gorm:"column:stamp_master_id"`
		Ordinal       int32 `gorm:"column:ordinal"`
	},
	nowMs int64,
) error {
	if len(rows) == 0 {
		return nil
	}
	maxOrdinal := int32(0)
	for _, row := range rows {
		if row.Ordinal > maxOrdinal {
			maxOrdinal = row.Ordinal
		}
	}
	for index, row := range rows {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE favorite_stamps SET ordinal = ?, updated_at = ? WHERE user_id = ? AND stamp_master_id = ?`,
			maxOrdinal+int32(index)+1,
			nowMs,
			accountID,
			row.StampMasterID,
		).Error; err != nil {
			return err
		}
	}
	for index, row := range rows {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE favorite_stamps SET ordinal = ? WHERE user_id = ? AND stamp_master_id = ?`,
			index+1,
			accountID,
			row.StampMasterID,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

// SortFavoriteStamps reorders favorite stamps matching the exact favorite set.
func (s *Service) SortFavoriteStamps(
	ctx context.Context,
	accountID int64,
	stampMasterIDs []int64,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if stampMasterIDs == nil ||
		len(uniqueInt64(stampMasterIDs)) != len(stampMasterIDs) {
		return nil, reject("invalid_favorite_stamp_order", 400)
	}
	for _, id := range stampMasterIDs {
		if id <= 0 {
			return nil, reject("invalid_favorite_stamp_order", 400)
		}
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		rows, err := s.readStampOrderRows(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if len(rows) != len(stampMasterIDs) {
			return reject("favorite_stamp_set_mismatch", 409)
		}
		currentSet := map[int64]bool{}
		maxOrdinal := int32(0)
		for _, row := range rows {
			currentSet[row.StampMasterID] = true
			if row.Ordinal > maxOrdinal {
				maxOrdinal = row.Ordinal
			}
		}
		for _, id := range stampMasterIDs {
			if !currentSet[id] {
				return reject("favorite_stamp_set_mismatch", 409)
			}
		}
		now := s.NowMs()
		for index, id := range stampMasterIDs {
			if err := tx.WithContext(ctx).Exec(
				`UPDATE favorite_stamps SET ordinal = ?, updated_at = ? WHERE user_id = ? AND stamp_master_id = ?`,
				maxOrdinal+int32(index)+1,
				now,
				accountID,
				id,
			).Error; err != nil {
				return err
			}
		}
		for index, id := range stampMasterIDs {
			if err := tx.WithContext(ctx).Exec(
				`UPDATE favorite_stamps SET ordinal = ? WHERE user_id = ? AND stamp_master_id = ?`,
				index+1,
				accountID,
				id,
			).Error; err != nil {
				return err
			}
		}
		missionUpdates, missionEffects, err := s.reconcileStampMissions(
			ctx,
			tx,
			accountID,
			now,
		)
		if err != nil {
			return err
		}
		stamp, err := s.readStampState(ctx, tx, accountID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: append(
				[]protocol.IDataObjectUnion{{Value: stamp}},
				missionUpdates...,
			),
			Effects: missionEffects,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

/////////////////// Stamp Mission Reconciliation Hook ///////////////////

// reconcileStampMissions delegates beginner stamp mission reconciliation to Hooks.
func (s *Service) reconcileStampMissions(
	ctx context.Context,
	tx *gorm.DB,
	accountID, nowMs int64,
) ([]protocol.IDataObjectUnion, []any, error) {
	if s == nil || s.hooks.ReconcileStampMissions == nil {
		return nil, nil, nil
	}
	return s.hooks.ReconcileStampMissions(ctx, tx, accountID, nowMs)
}
