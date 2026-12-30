package poster

import (
	"context"
	"errors"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/character"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Accessory Queries and Projections ///////////////////

func (s *Service) findAccessoryByID(
	ctx context.Context,
	tx *gorm.DB,
	userID, accessoryID int64,
	lock bool,
) (*accessoryRow, error) {
	query := tx.WithContext(ctx)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []accessoryRow
	if err := query.Table("accessory_instances").
		Select(`id, user_id, accessory_master_id, level, experience, locked, favorite,
			acquired_at, updated_at, revision, effect_ids_msgpack`).
		Where("user_id = ? AND id = ?", userID, accessoryID).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, reject(404, "accessory_not_found")
	}
	return &rows[0], nil
}

func decodeEffectIDs(payload []byte) []int64 {
	if len(payload) == 0 {
		return nil
	}
	var decoded []int64
	if err := msgpack.Unmarshal(payload, &decoded); err != nil {
		return nil
	}
	out := make([]int64, 0, len(decoded))
	for _, id := range decoded {
		if id > 0 {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func resolveAccessoryEffects(md *protocol.MasterDatabase, masterID, instanceID int64) []int64 {
	if md == nil || md.AccessoryMaster == nil || md.RandomEffectGroupMaster == nil {
		return []int64{}
	}
	master, ok := md.AccessoryMaster.Find(masterID)
	if !ok {
		return []int64{}
	}
	out := make([]int64, 0)
	seen := map[int64]struct{}{}
	groupIndex := 0
	for _, groupID := range master.RandomEffectGroups {
		if groupID <= 0 {
			continue
		}
		group, ok := md.RandomEffectGroupMaster.Find(groupID)
		if !ok {
			continue
		}
		effects := make([]int64, 0, len(group.AccessoryEffects))
		for _, effectID := range group.AccessoryEffects {
			if effectID > 0 {
				effects = append(effects, effectID)
			}
		}
		if len(effects) > 0 {
			index := (instanceID + int64(groupIndex)) % int64(len(effects))
			if index < 0 {
				index += int64(len(effects))
			}
			effectID := effects[index]
			if _, exists := seen[effectID]; !exists {
				seen[effectID] = struct{}{}
				out = append(out, effectID)
			}
		}
		groupIndex++
	}
	return out
}

func (s *Service) accessoryReferenceCount(
	ctx context.Context,
	tx *gorm.DB,
	accessoryID int64,
) (int32, error) {
	var normal int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM party_slots WHERE accessory_instance_id = ?`, accessoryID,
	).Scan(&normal).Error; err != nil {
		return 0, err
	}
	var triple int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM triple_cast_party_slots WHERE accessory_instance_id = ?`, accessoryID,
	).Scan(&triple).Error; err != nil {
		return 0, err
	}
	return int32(normal + triple), nil
}

func (s *Service) projectAccessory(
	ctx context.Context,
	tx *gorm.DB,
	row *accessoryRow,
	md *protocol.MasterDatabase,
) (*protocol.Accessory, error) {
	refs, err := s.accessoryReferenceCount(ctx, tx, row.ID)
	if err != nil {
		return nil, err
	}
	effects := decodeEffectIDs(row.EffectIDsMsgpack)
	if effects == nil {
		effects = resolveAccessoryEffects(md, row.AccessoryMasterID, row.ID)
	}
	return &protocol.Accessory{
		Id:                row.ID,
		AccessoryMasterId: row.AccessoryMasterID,
		Level:             row.Level,
		Locked:            row.Locked,
		AccessoryEffects:  effects,
		ReferenceCounting: refs,
		IsFavorite:        row.Favorite,
	}, nil
}

/////////////////// Accessory Auto-Sell and Preferences ///////////////////

// SetAccessoryAutoSell executes the SetAccessoryAutoSell domain flow.
func (s *Service) SetAccessoryAutoSell(
	ctx context.Context,
	accountID int64,
	rarityFlag protocol.PossessionRarityFlag,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, reject(400, "invalid_request")
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err := s.d.WithTx(ctx, func(tx *gorm.DB) error {
		var row struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
			AutoSellRarity   int32 `gorm:"column:auto_sell_rarity"`
		}
		err := tx.WithContext(ctx).Table("user_accessory_auto_sell_settings").
			Select("protocol_object_id, auto_sell_rarity").
			Where("user_id = ?", accountID).
			Take(&row).Error
		created := errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && !created {
			return err
		}
		changed := created || row.AutoSellRarity != int32(rarityFlag)
		if created {
			protocolID, err := character.AllocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			row.ProtocolObjectID = protocolID
			row.AutoSellRarity = int32(rarityFlag)
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO user_accessory_auto_sell_settings (
					user_id, protocol_object_id, auto_sell_rarity,
					created_at, updated_at, revision
				) VALUES (?, ?, ?, ?, ?, 1)
			`, accountID, protocolID, int32(rarityFlag), nowMs, nowMs).Error; err != nil {
				return err
			}
		} else if changed {
			if err := tx.WithContext(ctx).Table("user_accessory_auto_sell_settings").
				Where("user_id = ?", accountID).
				Updates(map[string]any{
					"auto_sell_rarity": int32(rarityFlag),
					"updated_at":       nowMs,
					"revision":         gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			row.AutoSellRarity = int32(rarityFlag)
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.AccessoryAutoSell{
				Id:             row.ProtocolObjectID,
				AutoSellRarity: protocol.PossessionRarityFlag(row.AutoSellRarity),
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) updateAccessoryPreference(
	ctx context.Context,
	accountID, accessoryID int64,
	favorite *bool,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || accessoryID <= 0 {
		return nil, reject(400, "invalid_accessory_id")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		accessory, err := s.findAccessoryByID(ctx, tx, accountID, accessoryID, true)
		if err != nil {
			return err
		}
		fields := map[string]any{
			"updated_at": nowMs,
			"revision":   gorm.Expr("revision + 1"),
		}
		if favorite == nil {
			accessory.Locked = !accessory.Locked
			fields["locked"] = accessory.Locked
		} else {
			accessory.Favorite = *favorite
			fields["favorite"] = accessory.Favorite
		}
		if err := tx.WithContext(ctx).Table("accessory_instances").
			Where("id = ?", accessory.ID).Updates(fields).Error; err != nil {
			return err
		}
		accessory.UpdatedAt = nowMs
		accessory.Revision++
		update, err := s.projectAccessory(ctx, tx, accessory, md)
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

// SwitchAccessoryLock executes the SwitchAccessoryLock domain flow.
func (s *Service) SwitchAccessoryLock(
	ctx context.Context,
	accountID, accessoryID int64,
) (*Result[*protocol.BooleanResult], error) {
	return s.updateAccessoryPreference(ctx, accountID, accessoryID, nil)
}

// SetAccessoryFavorite executes the SetAccessoryFavorite domain flow.
func (s *Service) SetAccessoryFavorite(
	ctx context.Context,
	accountID, accessoryID int64,
	setFavorite bool,
) (*Result[*protocol.BooleanResult], error) {
	return s.updateAccessoryPreference(ctx, accountID, accessoryID, &setFavorite)
}
