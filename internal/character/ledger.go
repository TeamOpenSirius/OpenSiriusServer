package character

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Item Stack Ledger Operations ///////////////////

func (s *Service) lockItemStacks(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	itemMasterIDs []int64,
) (map[int64]int64, error) {
	ids := make([]int64, 0, len(itemMasterIDs))
	seen := map[int64]struct{}{}
	for _, id := range itemMasterIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	out := map[int64]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []itemStackRow
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Table("asset_item_stacks").
		Select("user_id, item_type, item_master_id, quantity").
		Where("user_id = ? AND item_type = ? AND item_master_id IN ?", userID, int32(protocol.ThingTypes_Item), ids).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ItemMasterID] = row.Quantity
	}
	return out, nil
}

// ConsumeItemStacks locks and deducts required item stacks, returning updated item objects.
func (s *Service) ConsumeItemStacks(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	required map[int64]int64,
	nowMs int64,
	reason string,
) ([]protocol.IDataObjectUnion, error) {
	if len(required) == 0 {
		return []protocol.IDataObjectUnion{}, nil
	}
	ids := make([]int64, 0, len(required))
	for id, qty := range required {
		if id <= 0 || qty <= 0 {
			return nil, reject(400, "invalid_item")
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	stocks, err := s.lockItemStacks(ctx, tx, userID, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if stocks[id] < required[id] {
			return nil, reject(400, reason)
		}
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, id := range ids {
		qty := stocks[id] - required[id]
		if err := tx.WithContext(ctx).Table("asset_item_stacks").
			Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, int32(protocol.ThingTypes_Item), id).
			Updates(map[string]any{
				"quantity":   qty,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           id,
			ItemMasterId: id,
			Stock:        int32(qty),
		}})
	}
	return updates, nil
}

// ReadItemStock reads the current unowned/owned quantity of an item stack.
func (s *Service) ReadItemStock(
	ctx context.Context,
	tx *gorm.DB,
	userID, itemMasterID int64,
) (int64, error) {
	var row itemStackRow
	err := tx.WithContext(ctx).Table("asset_item_stacks").
		Select("quantity").
		Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, int32(protocol.ThingTypes_Item), itemMasterID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.Quantity, nil
}

/////////////////// Wallet and Currency Operations ///////////////////

func (s *Service) lockWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
) (*walletRow, error) {
	var rows []walletRow
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Table("asset_wallets").
		Select("user_id, currency_type, currency_master_id, paid_amount, free_amount").
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyType).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, reject(409, "insufficient_currency")
	}
	return &rows[0], nil
}

func (s *Service) deductFreeWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
	amount, nowMs int64,
	reason string,
) (*walletRow, error) {
	wallet, err := s.lockWallet(ctx, tx, userID, currencyType)
	if err != nil {
		return nil, err
	}
	if amount < 0 || wallet.FreeAmount < amount {
		return nil, reject(400, reason)
	}
	if amount == 0 {
		return wallet, nil
	}
	wallet.FreeAmount -= amount
	if err := tx.WithContext(ctx).Table("asset_wallets").
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyType).
		Updates(map[string]any{
			"free_amount": wallet.FreeAmount,
			"updated_at":  nowMs,
			"revision":    gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return nil, err
	}
	return wallet, nil
}

func (s *Service) readCurrencyUpdate(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
) (*protocol.Currency, error) {
	var profileID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`, userID,
	).Scan(&profileID).Error; err != nil {
		return nil, err
	}
	var wallets []walletRow
	if err := tx.WithContext(ctx).Table("asset_wallets").
		Select("user_id, currency_type, currency_master_id, paid_amount, free_amount").
		Where("user_id = ? AND currency_master_id = 0 AND currency_type IN ?", userID,
			[]int32{currencyTypeJewel, currencyTypeCoin}).
		Find(&wallets).Error; err != nil {
		return nil, err
	}
	var jewel, coin walletRow
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeJewel:
			jewel = wallet
		case currencyTypeCoin:
			coin = wallet
		}
	}
	return &protocol.Currency{
		Id:        profileID,
		Coin:      int32(coin.FreeAmount),
		FreeJewel: int32(jewel.FreeAmount),
		PaidJewel: int32(jewel.PaidAmount),
	}, nil
}

/////////////////// Asset Transactions and Thing Grants ///////////////////

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", unixNow().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func (s *Service) recordAssetTransaction(
	ctx context.Context,
	tx *gorm.DB,
	operationID string,
	userID int64,
	reasonType int32,
	reasonMasterID *int64,
	relatedType, relatedID string,
	metadata any,
	entries []ledgerEntry,
	nowMs int64,
) (int64, error) {
	metaRaw, err := json.Marshal(metadata)
	if err != nil {
		return 0, err
	}
	var transactionID int64
	if err := tx.WithContext(ctx).Raw(`
		INSERT INTO asset_transactions (
			operation_id, user_id, reason_type, reason_master_id,
			related_entity_type, related_entity_id, created_at, metadata_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (operation_id) DO UPDATE SET operation_id = EXCLUDED.operation_id
		RETURNING id
	`, operationID, userID, reasonType, reasonMasterID, relatedType, relatedID, nowMs, string(metaRaw)).
		Scan(&transactionID).Error; err != nil {
		return 0, err
	}
	for _, entry := range entries {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO asset_transaction_entries (
				transaction_id, resource_type, resource_master_id,
				paid_delta, free_delta, quantity_delta, balance_after
			) VALUES (?, ?, ?, ?, ?, ?, ?)
		`, transactionID, entry.ResourceType, entry.ResourceMasterID,
			entry.PaidDelta, entry.FreeDelta, entry.QuantityDelta, entry.BalanceAfter).Error; err != nil {
			return 0, err
		}
	}
	return transactionID, nil
}

// GrantThings grants reward things inside a transaction and returns protocol updates and received items.
func (s *Service) GrantThings(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	grants []ThingGrant,
	nowMs int64,
) ([]protocol.IDataObjectUnion, []*protocol.ReceivedThing, error) {
	updates := make([]protocol.IDataObjectUnion, 0)
	received := make([]*protocol.ReceivedThing, 0)
	itemQuantities := map[int64]int64{}
	currencyChanged := false
	otherUpdates := make([]protocol.IDataObjectUnion, 0)
	for _, grant := range grants {
		if grant.Quantity <= 0 {
			return nil, nil, reject(500, "reward_master_invalid")
		}
		if _, err := s.grantThing(
			ctx, tx, userID, md, grant.Type, grant.MasterID, grant.Quantity, nowMs,
		); err != nil {
			return nil, nil, reject(500, "reward_master_invalid")
		}
		switch grant.Type {
		case protocol.ThingTypes_Item:
			itemQuantities[grant.MasterID] += grant.Quantity
		case protocol.ThingTypes_Coin, protocol.ThingTypes_Jewel:
			currencyChanged = true
		case protocol.ThingTypes_Costume:
			var row struct {
				ID              int64 `gorm:"column:id"`
				CostumeMasterID int64 `gorm:"column:costume_master_id"`
			}
			if err := tx.WithContext(ctx).Table("costume_instances").
				Select("id, costume_master_id").
				Where("user_id = ? AND costume_master_id = ?", userID, grant.MasterID).
				Order("id DESC").Take(&row).Error; err == nil {
				otherUpdates = append(otherUpdates, protocol.IDataObjectUnion{Value: &protocol.Costume{
					Id:              row.ID,
					CostumeMasterId: row.CostumeMasterID,
				}})
			}
		case protocol.ThingTypes_Accessory:
			var rows []accessoryRow
			if err := tx.WithContext(ctx).Table("accessory_instances").
				Select(`id, user_id, accessory_master_id, level, experience, locked, favorite,
					acquired_at, updated_at, revision, effect_ids_msgpack`).
				Where("user_id = ? AND accessory_master_id = ?", userID, grant.MasterID).
				Order("id DESC").Limit(int(grant.Quantity)).Find(&rows).Error; err == nil {
				for i := range rows {
					acc, err := s.projectAccessory(ctx, tx, &rows[i], md)
					if err == nil {
						otherUpdates = append(otherUpdates, protocol.IDataObjectUnion{Value: acc})
					}
				}
			}
		case protocol.ThingTypes_Poster:
			var rows []posterRow
			if err := tx.WithContext(ctx).Table("poster_instances").
				Where("user_id = ? AND poster_master_id = ?", userID, grant.MasterID).
				Order("id DESC").Limit(int(grant.Quantity)).Find(&rows).Error; err == nil {
				for i := range rows {
					otherUpdates = append(otherUpdates, protocol.IDataObjectUnion{Value: s.projectPoster(&rows[i])})
				}
			}
		case protocol.ThingTypes_Character:
			var rows []characterRow
			if err := tx.WithContext(ctx).Raw(
				`SELECT `+characterSelectColumns+` FROM character_instances
				 WHERE user_id = ? AND character_master_id = ?
				 ORDER BY protocol_object_id DESC LIMIT ?`,
				userID, grant.MasterID, grant.Quantity,
			).Scan(&rows).Error; err == nil {
				for i := range rows {
					ch, err := s.projectCharacter(ctx, tx, &rows[i], false, md)
					if err == nil {
						otherUpdates = append(otherUpdates, protocol.IDataObjectUnion{Value: ch})
					}
				}
			}
		}
		id := grant.MasterID
		received = append(received, &protocol.ReceivedThing{
			Type:      grant.Type,
			Id:        &id,
			Quantity:  int32(grant.Quantity),
			SentInbox: false,
		})
	}
	itemIDs := make([]int64, 0, len(itemQuantities))
	for id := range itemQuantities {
		itemIDs = append(itemIDs, id)
	}
	sort.Slice(itemIDs, func(i, j int) bool { return itemIDs[i] < itemIDs[j] })
	for _, id := range itemIDs {
		stock, err := s.ReadItemStock(ctx, tx, userID, id)
		if err != nil {
			return nil, nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           id,
			ItemMasterId: id,
			Stock:        int32(stock),
		}})
	}
	if currencyChanged {
		currency, err := s.readCurrencyUpdate(ctx, tx, userID)
		if err != nil {
			return nil, nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: currency})
	}
	updates = append(updates, otherUpdates...)
	return updates, received, nil
}

func aggregateReceivedThings(received []*protocol.ReceivedThing) []*protocol.ReceivedThing {
	type key struct {
		Type protocol.ThingTypes
		ID   int64
	}
	out := make([]*protocol.ReceivedThing, 0, len(received))
	index := map[key]int{}
	for _, reward := range received {
		if reward == nil || reward.Id == nil {
			continue
		}
		rewardKey := key{Type: reward.Type, ID: *reward.Id}
		if existing, ok := index[rewardKey]; ok {
			out[existing].Quantity += reward.Quantity
			continue
		}
		index[rewardKey] = len(out)
		out = append(out, &protocol.ReceivedThing{
			Type:      reward.Type,
			Id:        reward.Id,
			Quantity:  reward.Quantity,
			SentInbox: false,
		})
	}
	return out
}

func mergeUpdates(base []protocol.IDataObjectUnion, additions ...[]protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	out := append([]protocol.IDataObjectUnion{}, base...)
	for _, group := range additions {
		out = append(out, group...)
	}
	return out
}

func dedupeMissionUpdates(updates []protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	other := make([]protocol.IDataObjectUnion, 0, len(updates))
	missions := make([]*protocol.CharacterMission, 0)
	index := map[string]int{}
	for _, update := range updates {
		mission, ok := update.Value.(*protocol.CharacterMission)
		if !ok {
			other = append(other, update)
			continue
		}
		key := fmt.Sprintf("%d:%d", mission.CharacterBaseMasterId, mission.CharacterMissionMasterId)
		if existing, exists := index[key]; exists {
			missions[existing] = mission
		} else {
			index[key] = len(missions)
			missions = append(missions, mission)
		}
	}
	for _, mission := range missions {
		other = append(other, protocol.IDataObjectUnion{Value: mission})
	}
	return other
}

/////////////////// Protocol Object ID Allocation ///////////////////

// AllocateProtocolObjectID allocates the next protocol object ID from PostgreSQL.
func AllocateProtocolObjectID(ctx context.Context, tx *gorm.DB) (int64, error) {
	var id int64
	if err := tx.WithContext(ctx).Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&id).Error; err != nil {
		return 0, err
	}
	return id, nil
}
