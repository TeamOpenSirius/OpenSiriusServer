package party

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Buff and Stamina Items ///////////////////

// resolveBuffEffectType resolves a buff item's campaign effect type.
func resolveBuffEffectType(
	rows []protocol.BuffItemMaster,
	master *protocol.BuffItemMaster,
) protocol.CampaignEffectTypes {
	isValid := func(effectType int32) bool {
		switch protocol.CampaignEffectTypes(effectType) {
		case protocol.CampaignEffectTypes_LiveReward,
			protocol.CampaignEffectTypes_LessonReward,
			protocol.CampaignEffectTypes_StarPoint,
			protocol.CampaignEffectTypes_RankPoint,
			protocol.CampaignEffectTypes_AccessoryDropRate,
			protocol.CampaignEffectTypes_LessonCount:
			return true
		default:
			return false
		}
	}
	if isValid(master.EffectType) {
		return protocol.CampaignEffectTypes(master.EffectType)
	}
	type typedRow struct{ id, effectType int32 }
	var valid []typedRow
	for _, row := range rows {
		if row.Id > 0 && isValid(row.EffectType) {
			valid = append(valid, typedRow{id: int32(row.Id), effectType: row.EffectType})
		}
	}
	sort.Slice(valid, func(i, j int) bool { return valid[i].id < valid[j].id })
	var before, after *typedRow
	for index := range valid {
		if valid[index].id < int32(master.Id) {
			value := valid[index]
			before = &value
		}
		if valid[index].id > int32(master.Id) && after == nil {
			value := valid[index]
			after = &value
		}
	}
	if before != nil && after != nil && before.effectType == after.effectType {
		return protocol.CampaignEffectTypes(before.effectType)
	}
	return protocol.CampaignEffectTypes_ForDisplay
}

// buffValidUntilMs calculates the buff expiration at the game-day boundary.
func buffValidUntilMs(nowMs int64, validDays int32) int64 {
	return core.GameDayStartJST(time.UnixMilli(nowMs)).
		AddDate(0, 0, int(validDays)).
		UnixMilli()
}

// consumePIItem consumes a locked item stack quantity.
func (s *Service) consumePIItem(
	ctx context.Context,
	tx *gorm.DB,
	accountID, itemMasterID, quantity, nowMs int64,
) (int64, error) {
	var current int64
	err := tx.WithContext(ctx).Raw(`
		SELECT quantity FROM asset_item_stacks
		WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`,
		accountID,
		itemTypeThing,
		itemMasterID,
	).Scan(&current).Error
	if err != nil {
		return 0, err
	}
	if current < quantity {
		return 0, reject("insufficient_item", 409)
	}
	remaining := current - quantity
	if err := tx.WithContext(ctx).Exec(`
		UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
		remaining,
		nowMs,
		accountID,
		itemTypeThing,
		itemMasterID,
	).Error; err != nil {
		return 0, err
	}
	return remaining, nil
}

// UseBuffItem consumes one buff item and activates its status row.
func (s *Service) UseBuffItem(
	ctx context.Context,
	accountID, itemMasterID int64,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if itemMasterID <= 0 {
		return nil, reject("invalid_item_master_id", 400)
	}
	md := s.masterDB()
	if md == nil || md.BuffItemMaster == nil {
		return nil, reject(buffItemInvalidMasterCode, 500)
	}
	var matched *protocol.BuffItemMaster
	for _, row := range md.BuffItemMaster.All() {
		if row.ItemMasterId == itemMasterID {
			value := row
			matched = &value
			break
		}
	}
	if matched == nil || matched.Id <= 0 || matched.EffectValue <= 0 || matched.Duration <= 0 {
		return nil, reject("buff_item_master_not_found", 500)
	}
	effectType := resolveBuffEffectType(md.BuffItemMaster.All(), matched)
	if effectType == protocol.CampaignEffectTypes_ForDisplay {
		return nil, reject(buffItemInvalidMasterCode, 500)
	}

	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		stock, err := s.consumePIItem(ctx, tx, accountID, itemMasterID, 1, now)
		if err != nil {
			return err
		}
		validUntil := buffValidUntilMs(now, matched.Duration)
		var rowID int64
		err = tx.WithContext(ctx).Raw(
			`SELECT id FROM user_buff_item_statuses WHERE user_id = ? AND effect_type = ? FOR UPDATE`,
			accountID,
			int32(effectType),
		).Scan(&rowID).Error
		if err != nil {
			return err
		}
		if rowID > 0 {
			if err := tx.WithContext(ctx).Exec(`UPDATE user_buff_item_statuses SET buff_item_master_id = ?, valid_until = ?, updated_at = ?, revision = revision + 1
				WHERE id = ?`, matched.Id, validUntil, now, rowID).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Raw(`
				INSERT INTO user_buff_item_statuses (user_id, effect_type, buff_item_master_id, valid_until, created_at, updated_at, revision)
				VALUES (?, ?, ?, ?, ?, ?, 1) RETURNING id`,
				accountID,
				int32(effectType),
				matched.Id,
				validUntil,
				now,
				now,
			).Scan(&rowID).Error; err != nil {
				return err
			}
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{
				{Value: &protocol.Item{
					Id:           itemMasterID,
					ItemMasterId: itemMasterID,
					Stock:        int32(stock),
				}},
				{Value: &protocol.BuffItemStatus{
					Id:               rowID,
					EffectType:       effectType,
					BuffItemMasterId: matched.Id,
					ValidUntil:       time.UnixMilli(validUntil).UTC(),
				}},
			},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

/////////////////// Stamina Recovery ///////////////////

// assetTxEntry describes one asset ledger entry for an item operation.
type assetTxEntry struct {
	ResourceType     protocol.ThingTypes
	ResourceMasterID int64
	QuantityDelta    int64
	BalanceAfter     int64
}

// addAssetTransaction records an idempotent asset transaction and its entries.
func (s *Service) addAssetTransaction(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	operationID string,
	reasonType int32,
	entityType string,
	metadata map[string]any,
	entries []assetTxEntry,
) error {
	if operationID == "" {
		return nil
	}
	var transactionID int64
	metadataBytes, _ := json.Marshal(metadata)
	if err := tx.WithContext(ctx).Raw(`
		INSERT INTO asset_transactions (operation_id, user_id, reason_type, related_entity_type, created_at, metadata_json)
		VALUES (?, ?, ?, ?, ?, ?::jsonb) ON CONFLICT (operation_id) DO NOTHING RETURNING id`,
		operationID,
		accountID,
		reasonType,
		entityType,
		s.NowMs(),
		string(metadataBytes),
	).Scan(&transactionID).Error; err != nil {
		return err
	}
	if transactionID == 0 {
		_ = tx.WithContext(ctx).Raw(
			`SELECT id FROM asset_transactions WHERE operation_id = ?`,
			operationID,
		).Scan(&transactionID).Error
	}
	if transactionID == 0 {
		return nil
	}
	for _, entry := range entries {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO asset_transaction_entries (transaction_id, resource_type, resource_master_id, quantity_delta, balance_after)
			VALUES (?, ?, ?, ?, ?)`,
			transactionID,
			int32(entry.ResourceType),
			entry.ResourceMasterID,
			entry.QuantityDelta,
			entry.BalanceAfter,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

// piOperationID builds an idempotency key for an item operation.
func piOperationID(prefix string, accountID int64, requestID string) string {
	trimmed := strings.TrimSpace(requestID)
	if trimmed == "" {
		return fmt.Sprintf("%s:%d:%d", prefix, accountID, time.Now().UnixNano())
	}
	if len(trimmed) > 128 {
		return ""
	}
	return prefix + ":" + strconv.FormatInt(accountID, 10) + ":" + trimmed
}

// UseStaminaRecoveryItems consumes recovery items and credits stamina.
func (s *Service) UseStaminaRecoveryItems(
	ctx context.Context,
	accountID int64,
	items []*protocol.UseStaminaRecoveryItem,
	requestID string,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if len(items) == 0 || len(items) > 20 {
		return nil, reject("invalid_recovery_items", 400)
	}
	seen := map[int64]bool{}
	for _, item := range items {
		if item == nil || item.ItemMasterId <= 0 || item.Quantity <= 0 {
			return nil, reject("invalid_recovery_items", 400)
		}
		if seen[item.ItemMasterId] {
			return nil, reject("duplicate_recovery_item", 400)
		}
		seen[item.ItemMasterId] = true
	}
	md := s.masterDB()
	totalRecovery := int64(0)
	for _, item := range items {
		if md == nil || md.StaminaRecoveryItemMaster == nil {
			return nil, reject("stamina_recovery_item_master_not_found", 404)
		}
		master, ok := md.StaminaRecoveryItemMaster.Find(item.ItemMasterId)
		if !ok || master.RecoveryAmount <= 0 {
			return nil, reject("stamina_recovery_item_master_not_found", 404)
		}
		totalRecovery += int64(master.RecoveryAmount) * int64(item.Quantity)
	}
	operationID := piOperationID("item.stamina-recovery", accountID, requestID)
	if strings.TrimSpace(requestID) != "" && operationID == "" {
		return nil, reject("invalid_request_id", 400)
	}

	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		var replayCount int64
		_ = tx.WithContext(ctx).Raw(
			`SELECT COUNT(*) FROM asset_transactions WHERE operation_id = ? AND user_id = ? AND related_entity_type = ?`,
			operationID,
			accountID,
			"StaminaRecoveryItemUse",
		).Scan(&replayCount).Error
		itemIDs := make([]int64, 0, len(items))
		for _, item := range items {
			itemIDs = append(itemIDs, item.ItemMasterId)
		}
		if replayCount > 0 {
			updates, err := s.readStaminaRecoveryUpdates(ctx, tx, accountID, itemIDs)
			if err != nil {
				return err
			}
			out = PartyInboxResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}

		profile, err := s.loadProfileForUpdate(ctx, tx, accountID)
		if err != nil || profile == nil {
			if err != nil {
				return err
			}
			return reject("player_not_found", 404)
		}
		stocks := map[int64]int64{}
		var rows []struct {
			ItemMasterID int64 `gorm:"column:item_master_id"`
			Quantity     int64 `gorm:"column:quantity"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id IN ? FOR UPDATE`,
			accountID,
			itemTypeThing,
			itemIDs,
		).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			stocks[row.ItemMasterID] = row.Quantity
		}
		for _, item := range items {
			if stocks[item.ItemMasterId] < int64(item.Quantity) {
				return reject("insufficient_item", 409)
			}
		}

		maxStamina := maxStaminaForRank(md, profile.PlayerRank)
		effectiveCurrent, effectiveMaxAt := resolvePiStamina(
			profile.CurrentStamina,
			maxStamina,
			profile.MaxStaminaRestoredAt,
			now,
		)
		if effectiveCurrent+int32(totalRecovery) > maximumStoredStamina {
			return reject("stamina_system_limit_exceeded", 409)
		}
		newCurrent := effectiveCurrent + int32(totalRecovery)
		newMaxAt := effectiveMaxAt
		if newCurrent >= maxStamina {
			newMaxAt = now
		} else {
			newMaxAt = effectiveMaxAt - totalRecovery*80*1000
		}
		for _, item := range items {
			remaining := stocks[item.ItemMasterId] - int64(item.Quantity)
			if err := tx.WithContext(ctx).Exec(`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
				remaining,
				now,
				accountID,
				itemTypeThing,
				item.ItemMasterId,
			).Error; err != nil {
				return err
			}
			stocks[item.ItemMasterId] = remaining
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE user_profiles SET current_stamina = ?, max_stamina_restored_at = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ?`,
			newCurrent,
			newMaxAt,
			now,
			accountID,
		).Error; err != nil {
			return err
		}
		entries := make([]assetTxEntry, 0, len(items)+1)
		for _, item := range items {
			entries = append(entries, assetTxEntry{
				ResourceType:     protocol.ThingTypes_Item,
				ResourceMasterID: item.ItemMasterId,
				QuantityDelta:    -int64(item.Quantity),
				BalanceAfter:     stocks[item.ItemMasterId],
			})
		}
		entries = append(entries, assetTxEntry{
			ResourceType:  protocol.ThingTypes_Stamina,
			QuantityDelta: int64(newCurrent - effectiveCurrent),
			BalanceAfter:  int64(newCurrent),
		})
		if err := s.addAssetTransaction(
			ctx,
			tx,
			accountID,
			operationID,
			17,
			"StaminaRecoveryItemUse",
			map[string]any{
				"totalRecovery": totalRecovery,
				"staminaBefore": effectiveCurrent,
				"staminaAfter":  newCurrent,
			},
			entries,
		); err != nil {
			return err
		}
		updates, err := s.readStaminaRecoveryUpdates(ctx, tx, accountID, itemIDs)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// resolvePiStamina resolves stored stamina against its restoration deadline.
func resolvePiStamina(
	storedCurrent, maximum int32,
	storedMaxRestoredAt, nowMs int64,
) (int32, int64) {
	const interval = int64(80 * 1000)
	if storedCurrent >= maximum {
		return storedCurrent, nowMs
	}
	if storedMaxRestoredAt <= nowMs {
		return maximum, nowMs
	}
	remaining := storedMaxRestoredAt - nowMs
	missing := (remaining + interval - 1) / interval
	current := int64(maximum) - missing
	if current < 0 {
		current = 0
	}
	if current > int64(maximum) {
		current = int64(maximum)
	}
	return int32(current), storedMaxRestoredAt
}

// loadProfileForUpdate locks and loads a user profile.
func (s *Service) loadProfileForUpdate(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*model.UserProfile, error) {
	var profile model.UserProfile
	err := tx.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Raw(`SELECT * FROM user_profiles WHERE user_id = ? FOR UPDATE`, accountID).
		Scan(&profile).Error
	if err != nil {
		return nil, err
	}
	if profile.UserID == 0 {
		return nil, nil
	}
	return &profile, nil
}

// readStaminaRecoveryUpdates reads profile and item projections after recovery.
func (s *Service) readStaminaRecoveryUpdates(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	itemIDs []int64,
) ([]protocol.IDataObjectUnion, error) {
	profile, err := s.loadProfileForUpdate(ctx, tx, accountID)
	if err != nil || profile == nil {
		if err != nil {
			return nil, err
		}
		return nil, reject("player_not_found", 404)
	}
	var publicUserID int64
	_ = tx.WithContext(ctx).
		Raw(`SELECT public_user_id FROM auth_accounts WHERE id = ?`, accountID).
		Scan(&publicUserID).Error
	profile.UserID = publicUserID
	var wallets []model.AssetWallet
	_ = tx.WithContext(ctx).
		Raw(`SELECT * FROM asset_wallets WHERE user_id = ?`, accountID).
		Scan(&wallets).Error
	updates := []protocol.IDataObjectUnion{{Value: toProtocolUser(profile, wallets)}}
	stocks := map[int64]int64{}
	if len(itemIDs) > 0 {
		var rows []struct {
			ItemMasterID int64 `gorm:"column:item_master_id"`
			Quantity     int64 `gorm:"column:quantity"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id IN ?`,
			accountID,
			itemTypeThing,
			itemIDs,
		).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			stocks[row.ItemMasterID] = row.Quantity
		}
	}
	for _, id := range itemIDs {
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           id,
			ItemMasterId: id,
			Stock:        int32(stocks[id]),
		}})
	}
	return updates, nil
}

/////////////////// Player and Stamina Projection Helpers ///////////////////

// maxStaminaForRank returns the rank-specific stamina cap.
func maxStaminaForRank(md *protocol.MasterDatabase, rank int32) int32 {
	maxStamina := int32(100)
	if md != nil && md.PlayerRankMaster != nil {
		if row, ok := md.PlayerRankMaster.Find(rank); ok && row.MaxStamina > 0 {
			return row.MaxStamina
		}
	}
	return maxStamina
}

// toProtocolUser projects a profile into the protocol user object.
func toProtocolUser(
	profile *model.UserProfile,
	_ []model.AssetWallet,
) *protocol.User {
	circleID := ""
	if profile.CircleID != nil {
		circleID = fmt.Sprintf("%d", *profile.CircleID)
	}
	var circleRestrictionEnd time.Time
	if profile.CircleUsageRestrictionsEndAt != nil {
		circleRestrictionEnd = core.JSTWireTimeFromMs(*profile.CircleUsageRestrictionsEndAt)
	}
	var splashAt time.Time
	if profile.SplashLastDisplayedAt != nil {
		splashAt = core.JSTWireTimeFromMs(*profile.SplashLastDisplayedAt)
	}
	return &protocol.User{
		Id:                             profile.UserID,
		PlayerRank:                     profile.PlayerRank,
		CurrentRankPoint:               int32(profile.CurrentRankPoint),
		CurrentStamina:                 profile.CurrentStamina,
		MaxStaminaRestoredAt:           core.JSTWireTimeFromMs(profile.MaxStaminaRestoredAt),
		PaidJewel:                      0,
		FreeJewel:                      0,
		Coin:                           0,
		PlayerRankLimit:                profile.PlayerRankLimit,
		StaminaRecoverTimesWithJewel:   profile.StaminaRecoverTimesWithJewel,
		CircleUsageRestrictionsEndTime: circleRestrictionEnd,
		CircleId:                       circleID,
		GameStartAt:                    core.JSTWireTimeFromMs(profile.GameStartAt),
		HashUserId:                     profile.HashUserID,
		BanLevel:                       protocol.BanLevels(profile.BanLevel),
		TutorialStatus:                 protocol.TutorialStatus(profile.TutorialStatus),
		MonthlyPayment:                 int32(profile.MonthlyPayment),
		SplashLastDisplayedAt:          splashAt,
		IsCapedPlayerRank:              profile.IsCapedPlayerRank,
		RequireCapedPlayerRankAnnounce: profile.RequireCapedPlayerRankAnnounce,
	}
}
