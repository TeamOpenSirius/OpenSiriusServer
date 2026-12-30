package gacha

import (
	"context"
	"errors"
	"fmt"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Wallet Operations ///////////////////

// DeductWallet subtracts a currency amount from a locked user wallet.
func (s *Service) DeductWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
	paid bool,
	amount int64,
	nowMs int64,
) error {
	if amount < 0 {
		return &GachaRejectedError{Reason: "invalid_cost", StatusCode: 400}
	}
	var wallet model.AssetWallet
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyType).
		First(&wallet).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if paid {
			return &GachaRejectedError{Reason: "insufficient_paid_jewel", StatusCode: 400}
		}
		return &GachaRejectedError{Reason: "insufficient_free_jewel", StatusCode: 400}
	}
	if err != nil {
		return err
	}
	updates := map[string]any{
		"updated_at": nowMs,
		"revision":   gorm.Expr("revision + 1"),
	}
	if paid {
		if wallet.PaidAmount < amount {
			return &GachaRejectedError{Reason: "insufficient_paid_jewel", StatusCode: 400}
		}
		updates["paid_amount"] = wallet.PaidAmount - amount
	} else {
		if wallet.FreeAmount < amount {
			return &GachaRejectedError{Reason: "insufficient_free_jewel", StatusCode: 400}
		}
		updates["free_amount"] = wallet.FreeAmount - amount
	}
	return tx.WithContext(ctx).Model(&model.AssetWallet{}).
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyType).
		Updates(updates).Error
}

// AddWallet credits a currency amount to a user wallet.
func (s *Service) AddWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
	paid bool,
	amount int64,
	nowMs int64,
) error {
	if amount <= 0 {
		return nil
	}
	paidAmount := int64(0)
	freeAmount := amount
	if paid {
		paidAmount = amount
		freeAmount = 0
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_wallets (
			user_id, currency_type, currency_master_id,
			paid_amount, free_amount, updated_at, revision
		) VALUES (?, ?, 0, ?, ?, ?, 1)
		ON CONFLICT (user_id, currency_type, currency_master_id) DO UPDATE SET
			paid_amount = asset_wallets.paid_amount + EXCLUDED.paid_amount,
			free_amount = asset_wallets.free_amount + EXCLUDED.free_amount,
			updated_at = EXCLUDED.updated_at,
			revision = asset_wallets.revision + 1
	`, userID, currencyType, paidAmount, freeAmount, nowMs).Error
}

/////////////////// Generic Thing Grants ///////////////////

// GrantThing materializes a supported protocol thing into persistent user state.
func (s *Service) GrantThing(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	thingType protocol.ThingTypes,
	masterID int64,
	quantity int64,
	nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	if quantity <= 0 {
		return []*protocol.ReceivedThing{}, nil
	}
	if !SupportsThing(md, thingType, masterID, quantity) {
		return nil, fmt.Errorf(
			"unsupported reward type=%d master_id=%d quantity=%d",
			thingType,
			masterID,
			quantity,
		)
	}
	switch thingType {
	case protocol.ThingTypes_Jewel:
		if err := s.AddWallet(
			ctx,
			tx,
			userID,
			currencyTypeJewel,
			false,
			quantity,
			nowMs,
		); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{ReceivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Coin:
		if err := s.AddWallet(
			ctx,
			tx,
			userID,
			currencyTypeCoin,
			false,
			quantity,
			nowMs,
		); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{ReceivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Stamina:
		if err := tx.WithContext(ctx).Table("user_profiles").
			Where("user_id = ?", userID).
			Updates(map[string]any{
				"current_stamina": gorm.Expr("current_stamina + ?", quantity),
				"updated_at":      nowMs,
				"revision":        gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{ReceivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Item:
		if err := s.addItemStack(
			ctx,
			tx,
			userID,
			itemTypeThing,
			masterID,
			quantity,
			nowMs,
		); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{ReceivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Character:
		return s.grantCharacters(ctx, tx, userID, md, masterID, quantity, nowMs)
	case protocol.ThingTypes_Poster:
		return s.grantPosters(ctx, tx, userID, md, masterID, quantity, nowMs)
	case protocol.ThingTypes_Trophy:
		if err := s.grantTrophy(ctx, tx, userID, md, masterID, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{ReceivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Costume:
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO costume_instances (
				user_id, costume_master_id, acquired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT (user_id, costume_master_id) DO NOTHING
		`, userID, masterID, nowMs, nowMs).Error; err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{ReceivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Accessory:
		for index := int64(0); index < quantity; index++ {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO accessory_instances (
					user_id, accessory_master_id, level, experience, locked,
					acquired_at, updated_at, revision, favorite
				) VALUES (?, ?, 1, 0, false, ?, ?, 1, false)
			`, userID, masterID, nowMs, nowMs).Error; err != nil {
				return nil, err
			}
		}
		return []*protocol.ReceivedThing{ReceivedThing(thingType, masterID, quantity)}, nil
	default:
		if err := s.addUniqueItemStack(
			ctx,
			tx,
			userID,
			int32(thingType),
			masterID,
			nowMs,
		); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{ReceivedThing(thingType, masterID, quantity)}, nil
	}
}

// grantTrophy inserts a missing trophy while preserving idempotent ownership.
func (s *Service) grantTrophy(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	trophyMasterID, nowMs int64,
) error {
	if md == nil || md.TrophyMaster == nil {
		return fmt.Errorf("trophy master table missing")
	}
	master, ok := md.TrophyMaster.Find(trophyMasterID)
	if !ok {
		return fmt.Errorf("trophy master missing master_id=%d", trophyMasterID)
	}
	var existing int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT 1
		FROM user_trophies
		WHERE user_id = ? AND trophy_master_id = ?
		LIMIT 1
	`, userID, trophyMasterID).Scan(&existing).Error; err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	protocolID, err := db.NextProtocolObjectID(ctx, tx)
	if err != nil {
		return err
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO user_trophies (
			user_id, protocol_object_id, trophy_master_id,
			trophy_group_master_id, current_order,
			acquired_at, updated_at, revision
		) VALUES (?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id, trophy_master_id) DO NOTHING
	`, userID, protocolID, trophyMasterID,
		master.TrophyGroupMasterId, master.Order, nowMs, nowMs).Error
}

// addItemStack increments or creates a stackable item balance.
func (s *Service) addItemStack(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	itemType int32,
	itemMasterID, quantity, nowMs int64,
) error {
	if itemMasterID <= 0 || quantity <= 0 {
		return fmt.Errorf(
			"invalid item grant item_type=%d item_master_id=%d quantity=%d",
			itemType,
			itemMasterID,
			quantity,
		)
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_item_stacks (
			user_id, item_type, item_master_id, quantity,
			acquired_at, updated_at, revision, protocol_object_id
		) VALUES (?, ?, ?, ?, ?, ?, 1, 0)
		ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
			quantity = asset_item_stacks.quantity + EXCLUDED.quantity,
			updated_at = EXCLUDED.updated_at,
			revision = asset_item_stacks.revision + 1
	`, userID, itemType, itemMasterID, quantity, nowMs, nowMs).Error
}

// addUniqueItemStack grants one copy of a unique item without reducing an existing count.
func (s *Service) addUniqueItemStack(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	itemType int32,
	itemMasterID, nowMs int64,
) error {
	if itemMasterID <= 0 {
		return fmt.Errorf(
			"invalid item grant item_type=%d item_master_id=%d",
			itemType,
			itemMasterID,
		)
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_item_stacks (
			user_id, item_type, item_master_id, quantity,
			acquired_at, updated_at, revision, protocol_object_id
		) VALUES (?, ?, ?, 1, ?, ?, 1, 0)
		ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
			quantity = GREATEST(asset_item_stacks.quantity, 1),
			updated_at = EXCLUDED.updated_at,
			revision = asset_item_stacks.revision + 1
	`, userID, itemType, itemMasterID, nowMs, nowMs).Error
}

/////////////////// Master Validation And Payload Helpers ///////////////////

// SupportsThing reports whether a master-backed thing can be granted in the given quantity.
func SupportsThing(
	md *protocol.MasterDatabase,
	thingType protocol.ThingTypes,
	masterID, quantity int64,
) bool {
	if quantity <= 0 || md == nil {
		return false
	}
	switch thingType {
	case protocol.ThingTypes_Jewel, protocol.ThingTypes_Coin, protocol.ThingTypes_Stamina:
		return masterID == 0
	case protocol.ThingTypes_Item:
		if masterID <= 0 || md.ItemMaster == nil {
			return false
		}
		_, ok := md.ItemMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Character:
		if masterID <= 0 || md.CharacterMaster == nil {
			return false
		}
		_, ok := md.CharacterMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Poster:
		if masterID <= 0 || md.PosterMaster == nil {
			return false
		}
		_, ok := md.PosterMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Costume:
		if masterID <= 0 || quantity != 1 || md.CostumeMaster == nil {
			return false
		}
		_, ok := md.CostumeMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Accessory:
		if masterID <= 0 || md.AccessoryMaster == nil {
			return false
		}
		_, ok := md.AccessoryMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Trophy:
		if masterID <= 0 || md.TrophyMaster == nil {
			return false
		}
		_, ok := md.TrophyMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_NameColor:
		if masterID <= 0 || md.NameColorMaster == nil {
			return false
		}
		_, ok := md.NameColorMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Decoration:
		if masterID <= 0 || md.DecorationMaster == nil {
			return false
		}
		_, ok := md.DecorationMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_AlbumTheme:
		if masterID <= 0 || md.AlbumThemeMaster == nil {
			return false
		}
		_, ok := md.AlbumThemeMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Stamp:
		if masterID <= 0 || md.StampMaster == nil {
			return false
		}
		_, ok := md.StampMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Nameplate:
		if masterID <= 0 || md.NameplateMaster == nil {
			return false
		}
		_, ok := md.NameplateMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_NameBaseColor:
		if masterID <= 0 || md.NameBaseColorMaster == nil {
			return false
		}
		_, ok := md.NameBaseColorMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_IconFrame:
		if masterID <= 0 || md.IconFrameMaster == nil {
			return false
		}
		_, ok := md.IconFrameMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_HomeSkin:
		if masterID <= 0 || md.HomeSkinMaster == nil {
			return false
		}
		_, ok := md.HomeSkinMaster.Find(masterID)
		return ok
	default:
		return false
	}
}

// FindCharacterPieceItemMasterID resolves a character piece item by character and bloom kind.
func FindCharacterPieceItemMasterID(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	kind protocol.TalentBloomItemTypes,
) int64 {
	if md == nil || md.CharacterPieceMaster == nil {
		return 0
	}
	for _, piece := range md.CharacterPieceMaster.All() {
		if piece.CharacterMasterId == characterMasterID &&
			piece.TalentBloomItemType == kind &&
			piece.ItemMasterId > 0 {
			return piece.ItemMasterId
		}
	}
	return 0
}

func characterRarityNumber(rarity protocol.CharacterRarities) int {
	switch rarity {
	case protocol.CharacterRarities_Rare2:
		return 2
	case protocol.CharacterRarities_Rare3:
		return 3
	case protocol.CharacterRarities_Rare4:
		return 4
	default:
		return 0
	}
}

// ReceivedThing builds a received-thing payload while preserving omitted IDs for currency types.
func ReceivedThing(
	thingType protocol.ThingTypes,
	masterID, quantity int64,
) *protocol.ReceivedThing {
	out := &protocol.ReceivedThing{
		Type:      thingType,
		Quantity:  int32(quantity),
		SentInbox: false,
	}
	if masterID > 0 {
		id := masterID
		out.Id = &id
	}
	return out
}

// ReceivedThingWithOriginal records duplicate-conversion source metadata.
func ReceivedThingWithOriginal(
	thingType protocol.ThingTypes,
	masterID, quantity int64,
	originalType protocol.ThingTypes,
	originalID int64,
) *protocol.ReceivedThing {
	out := ReceivedThing(thingType, masterID, quantity)
	out.OriginalType = &originalType
	if originalID > 0 {
		id := originalID
		out.OriginalId = &id
	}
	return out
}
