package party

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Reward Support and Granting ///////////////////

// supportsThing reports whether a reward spec is valid and grantable.
func (s *Service) supportsThing(spec thingGrantSpec) bool {
	if spec.Quantity <= 0 || spec.Quantity > math.MaxInt32 {
		return false
	}
	md := s.masterDB()
	switch spec.Type {
	case protocol.ThingTypes_Jewel, protocol.ThingTypes_Coin, protocol.ThingTypes_Stamina:
		return spec.MasterID == 0
	case protocol.ThingTypes_Item:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.ItemMaster != nil {
			_, ok := md.ItemMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Character:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.CharacterMaster != nil {
			_, ok := md.CharacterMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Poster:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.PosterMaster != nil {
			_, ok := md.PosterMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Costume:
		if spec.Quantity != 1 || spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.CostumeMaster != nil {
			_, ok := md.CostumeMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Accessory:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.AccessoryMaster != nil {
			_, ok := md.AccessoryMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Trophy:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.TrophyMaster != nil {
			_, ok := md.TrophyMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Stamp:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.StampMaster != nil {
			_, ok := md.StampMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Nameplate:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.NameplateMaster != nil {
			_, ok := md.NameplateMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_NameColor:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.NameColorMaster != nil {
			_, ok := md.NameColorMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Decoration:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.DecorationMaster != nil {
			_, ok := md.DecorationMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_AlbumTheme:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.AlbumThemeMaster != nil {
			_, ok := md.AlbumThemeMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_NameBaseColor:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.NameBaseColorMaster != nil {
			_, ok := md.NameBaseColorMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_IconFrame:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.IconFrameMaster != nil {
			_, ok := md.IconFrameMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_HomeSkin:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.HomeSkinMaster != nil {
			_, ok := md.HomeSkinMaster.Find(spec.MasterID)
			return ok
		}
		return true
	default:
		return false
	}
}

// newGrantAccumulator constructs an empty reward projection accumulator.
func newGrantAccumulator() *grantAccumulator {
	return &grantAccumulator{
		updateIndex:     map[string]int{},
		typedDirty:      map[protocol.ThingTypes]map[int64]bool{},
		charMasterIDs:   map[int64]bool{},
		posterMasterIDs: map[int64]bool{},
		accMasterIDs:    map[int64]bool{},
		trophyIDs:       map[int64]bool{},
	}
}

// addUpdate adds or replaces an update by its projection key.
func (a *grantAccumulator) addUpdate(key string, update protocol.IDataObjectUnion) {
	if index, ok := a.updateIndex[key]; ok {
		a.updates[index] = update
		return
	}
	a.updateIndex[key] = len(a.updates)
	a.updates = append(a.updates, update)
}

// grantRewards applies all reward specs and flushes their projections.
func (s *Service) grantRewards(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	specs []thingGrantSpec,
	nowMs int64,
) (*grantAccumulator, error) {
	acc := newGrantAccumulator()
	md := s.masterDB()
	for _, spec := range specs {
		if !s.supportsThing(spec) {
			return nil, reject("unsupported_reward", 400)
		}
		switch spec.Type {
		case protocol.ThingTypes_Jewel, protocol.ThingTypes_Coin:
			currencyType := currencyTypeJewel
			limit := int64(math.MaxInt32)
			if spec.Type == protocol.ThingTypes_Coin {
				currencyType = currencyTypeCoin
				limit = 999999999
			}
			credited, err := addWalletCapped(
				ctx,
				tx,
				accountID,
				currencyType,
				spec.Quantity,
				limit,
				nowMs,
			)
			if err != nil {
				return nil, err
			}
			if credited > 0 {
				acc.received = append(
					acc.received,
					receivedThing(spec.Type, spec.MasterID, credited),
				)
			}
			acc.currencyDirty = true
		case protocol.ThingTypes_Stamina:
			credited, err := addStaminaCapped(
				ctx,
				tx,
				accountID,
				spec.Quantity,
				md,
				nowMs,
			)
			if err != nil {
				return nil, err
			}
			if credited > 0 {
				acc.received = append(
					acc.received,
					receivedThing(spec.Type, spec.MasterID, credited),
				)
			}
			acc.userDirty = true
		case protocol.ThingTypes_Item:
			if err := s.grantItemStackWithMeta(
				ctx,
				tx,
				accountID,
				spec.Type,
				spec.MasterID,
				spec.Quantity,
				false,
				nowMs,
			); err != nil {
				return nil, err
			}
			acc.markTyped(spec.Type, spec.MasterID)
			acc.received = append(
				acc.received,
				receivedThing(spec.Type, spec.MasterID, spec.Quantity),
			)
			if spec.MasterID == 610001 {
				if err := s.applyRankLimitItem(
					ctx,
					tx,
					accountID,
					spec.Quantity,
					md,
					nowMs,
				); err != nil {
					return nil, err
				}
				acc.userDirty = true
			}
		case protocol.ThingTypes_Character:
			for index := int64(0); index < spec.Quantity; index++ {
				things, err := s.grantCharacterUnit(
					ctx,
					tx,
					accountID,
					md,
					spec.MasterID,
					nowMs,
				)
				if err != nil {
					return nil, err
				}
				acc.received = append(acc.received, things...)
			}
			acc.charMasterIDs[spec.MasterID] = true
		case protocol.ThingTypes_Poster:
			for index := int64(0); index < spec.Quantity; index++ {
				things, err := s.grantPosterUnit(
					ctx,
					tx,
					accountID,
					md,
					spec.MasterID,
					nowMs,
				)
				if err != nil {
					return nil, err
				}
				acc.received = append(acc.received, things...)
			}
			acc.posterMasterIDs[spec.MasterID] = true
		case protocol.ThingTypes_Costume:
			var newIDs []int64
			if err := tx.WithContext(ctx).Raw(`
				INSERT INTO costume_instances (user_id, costume_master_id, acquired_at, updated_at, revision)
				VALUES (?, ?, ?, ?, 1)
				ON CONFLICT (user_id, costume_master_id) DO NOTHING RETURNING id`,
				accountID,
				spec.MasterID,
				nowMs,
				nowMs,
			).Scan(&newIDs).Error; err != nil {
				return nil, err
			}
			for _, id := range newIDs {
				acc.addUpdate(
					fmt.Sprintf("costume:%d", id),
					protocol.IDataObjectUnion{Value: &protocol.Costume{
						Id:              id,
						CostumeMasterId: spec.MasterID,
					}},
				)
			}
			acc.received = append(
				acc.received,
				receivedThing(spec.Type, spec.MasterID, spec.Quantity),
			)
		case protocol.ThingTypes_Accessory:
			for index := int64(0); index < spec.Quantity; index++ {
				var id int64
				if err := tx.WithContext(ctx).Raw(`
					INSERT INTO accessory_instances (user_id, accessory_master_id, level, experience, locked, acquired_at, updated_at, revision, favorite)
					VALUES (?, ?, 1, 0, false, ?, ?, 1, false) RETURNING id`,
					accountID,
					spec.MasterID,
					nowMs,
					nowMs,
				).Scan(&id).Error; err != nil {
					return nil, err
				}
				acc.addUpdate(
					fmt.Sprintf("accessory:%d", id),
					protocol.IDataObjectUnion{Value: &protocol.Accessory{
						Id:                id,
						AccessoryMasterId: spec.MasterID,
						Level:             1,
					}},
				)
			}
			acc.received = append(
				acc.received,
				receivedThing(spec.Type, spec.MasterID, spec.Quantity),
			)
		case protocol.ThingTypes_Trophy:
			if err := s.grantTrophyRow(
				ctx,
				tx,
				accountID,
				md,
				spec.MasterID,
				nowMs,
			); err != nil {
				return nil, err
			}
			acc.trophyIDs[spec.MasterID] = true
			acc.received = append(
				acc.received,
				receivedThing(spec.Type, spec.MasterID, spec.Quantity),
			)
		default:
			if err := s.grantItemStackWithMeta(
				ctx,
				tx,
				accountID,
				spec.Type,
				spec.MasterID,
				1,
				true,
				nowMs,
			); err != nil {
				return nil, err
			}
			acc.markTyped(spec.Type, spec.MasterID)
			acc.received = append(
				acc.received,
				receivedThing(spec.Type, spec.MasterID, spec.Quantity),
			)
		}
	}

	if err := s.flushGrantProjections(ctx, tx, accountID, acc); err != nil {
		return nil, err
	}
	return acc, nil
}

// markTyped records a projection that must be refreshed by item type.
func (a *grantAccumulator) markTyped(thingType protocol.ThingTypes, masterID int64) {
	if a.typedDirty[thingType] == nil {
		a.typedDirty[thingType] = map[int64]bool{}
	}
	a.typedDirty[thingType][masterID] = true
}

// addWalletCapped credits free currency up to the supplied cap.
func addWalletCapped(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	currencyType int32,
	amount, limit, nowMs int64,
) (int64, error) {
	var freeAmount int64
	err := tx.WithContext(ctx).Raw(`
		SELECT free_amount FROM asset_wallets WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0 FOR UPDATE`,
		accountID,
		currencyType,
	).Scan(&freeAmount).Error
	if err != nil {
		return 0, err
	}
	space := limit - freeAmount
	if space < 0 {
		space = 0
	}
	credited := amount
	if credited > space {
		credited = space
	}
	if credited <= 0 {
		return 0, nil
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO asset_wallets (user_id, currency_type, currency_master_id, paid_amount, free_amount, updated_at, revision)
		VALUES (?, ?, 0, 0, ?, ?, 1)
		ON CONFLICT (user_id, currency_type, currency_master_id) DO UPDATE SET
			free_amount = asset_wallets.free_amount + EXCLUDED.free_amount,
			updated_at = EXCLUDED.updated_at, revision = asset_wallets.revision + 1`,
		accountID,
		currencyType,
		credited,
		nowMs,
	).Error; err != nil {
		return 0, err
	}
	return credited, nil
}

// addStaminaCapped credits stamina up to the system storage limit.
func addStaminaCapped(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	amount int64,
	md *protocol.MasterDatabase,
	nowMs int64,
) (int64, error) {
	var profile struct {
		PlayerRank           int32 `gorm:"column:player_rank"`
		CurrentStamina       int32 `gorm:"column:current_stamina"`
		MaxStaminaRestoredAt int64 `gorm:"column:max_stamina_restored_at"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT player_rank, current_stamina, max_stamina_restored_at FROM user_profiles WHERE user_id = ? FOR UPDATE`,
		accountID,
	).Scan(&profile).Error; err != nil {
		return 0, err
	}
	maxStamina := maxStaminaForRank(md, profile.PlayerRank)
	effectiveCurrent, effectiveMaxAt := resolvePiStamina(
		profile.CurrentStamina,
		maxStamina,
		profile.MaxStaminaRestoredAt,
		nowMs,
	)
	space := int64(maximumStoredStamina) - int64(effectiveCurrent)
	if space < 0 {
		space = 0
	}
	credited := amount
	if credited > space {
		credited = space
	}
	if credited == 0 {
		return 0, nil
	}
	newCurrent := effectiveCurrent + int32(credited)
	newMaxAt := effectiveMaxAt
	if newCurrent >= maxStamina {
		newMaxAt = nowMs
	} else {
		newMaxAt = effectiveMaxAt - credited*80*1000
	}
	if err := tx.WithContext(ctx).Exec(`UPDATE user_profiles SET current_stamina = ?, max_stamina_restored_at = ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ?`,
		newCurrent,
		newMaxAt,
		nowMs,
		accountID,
	).Error; err != nil {
		return 0, err
	}
	return credited, nil
}

// applyRankLimitItem applies the rank-limit item effect.
func (s *Service) applyRankLimitItem(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	quantity int64,
	md *protocol.MasterDatabase,
	nowMs int64,
) error {
	maxLimit := int32(50)
	if md != nil && md.AuditionMaster != nil {
		nowTime := time.UnixMilli(nowMs)
		count := 0
		for _, audition := range md.AuditionMaster.All() {
			if audition.Id <= 0 {
				continue
			}
			if !audition.DisplayStartAt.IsZero() && !audition.DisplayEndAt.IsZero() &&
				(nowTime.Before(audition.DisplayStartAt) ||
					!nowTime.Before(audition.DisplayEndAt)) {
				continue
			}
			count++
		}
		maxLimit = int32(50 + count)
	}
	return tx.WithContext(ctx).Exec(`
		UPDATE user_profiles SET player_rank_limit = LEAST(player_rank_limit + ?, ?),
			is_caped_player_rank = false, require_caped_player_rank_announce = false,
			updated_at = ?, revision = revision + 1
		WHERE user_id = ?`,
		quantity,
		maxLimit,
		nowMs,
		accountID,
	).Error
}

// grantItemStackWithMeta grants a stackable or unique item.
func (s *Service) grantItemStackWithMeta(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	itemType protocol.ThingTypes,
	masterID, quantity int64,
	unique bool,
	nowMs int64,
) error {
	if unique {
		return tx.WithContext(ctx).Exec(`
			INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, acquired_at, updated_at, revision, protocol_object_id)
			VALUES (?, ?, ?, 1, ?, ?, 1, 0)
			ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
				quantity = GREATEST(asset_item_stacks.quantity, 1), updated_at = EXCLUDED.updated_at, revision = asset_item_stacks.revision + 1`,
			accountID,
			int32(itemType),
			masterID,
			nowMs,
			nowMs,
		).Error
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, acquired_at, updated_at, revision, protocol_object_id)
		VALUES (?, ?, ?, ?, ?, ?, 1, 0)
		ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
			quantity = asset_item_stacks.quantity + EXCLUDED.quantity, updated_at = EXCLUDED.updated_at, revision = asset_item_stacks.revision + 1`,
		accountID,
		int32(itemType),
		masterID,
		quantity,
		nowMs,
		nowMs,
	).Error
}
