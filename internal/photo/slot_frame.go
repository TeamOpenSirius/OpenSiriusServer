// Package photo implements Photo, Photos, and PhotoContent vertical slices.

package photo

import (
	"context"
	"fmt"
	"sort"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Item Rewards and Sell Settlement ///////////////////

func (s *Service) grantItemRewards(ctx context.Context, tx *gorm.DB, accountID int64, rewards map[int64]int64, nowMs int64) ([]protocol.IDataObjectUnion, error) {
	ids := make([]int64, 0, len(rewards))
	for id, qty := range rewards {
		if qty > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		return ids[i] < ids[j]
	})
	updates := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, itemMasterID := range ids {
		qty := rewards[itemMasterID]
		var row struct {
			Quantity int64 `gorm:"column:quantity"`
		}
		res := tx.WithContext(ctx).Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`, accountID, photoItemThingType, itemMasterID).Scan(&row)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			protoID, err := s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return nil, err
			}
			if err := tx.WithContext(ctx).Exec(`INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, protocol_object_id, acquired_at, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, ?, ?, 1)`, accountID, photoItemThingType, itemMasterID, qty, protoID, nowMs, nowMs).Error; err != nil {
				return nil, err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(`UPDATE asset_item_stacks SET quantity = quantity + ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, qty, nowMs, accountID, photoItemThingType, itemMasterID).Error; err != nil {
				return nil, err
			}
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: s.readItem(ctx, tx, accountID, itemMasterID)})
	}
	return updates, nil
}

func (s *Service) resolveSellRewards(photos []photoRow) (map[int64]int64, error) {
	md := s.masterDB()
	if md == nil || md.PhotoLevelUpItemGroupMaster == nil {
		return nil, photoReject(500, "photo_sell_master_not_found")
	}
	type groupKey struct {
		rarity    string
		baseLevel int32
	}
	masters := make(map[groupKey]protocol.PhotoLevelUpItemGroupMaster)
	for _, row := range md.PhotoLevelUpItemGroupMaster.All() {
		if row.BaseLevel <= 0 || row.Rarity < protocol.PhotoRarities_Rare1 || row.Rarity > protocol.PhotoRarities_Rare5 {
			continue
		}
		key := groupKey{rarity: fmt.Sprintf("Rare%d", int32(row.Rarity)), baseLevel: row.BaseLevel}
		if _, ok := masters[key]; !ok {
			masters[key] = row
		}
	}
	type photoGroup struct {
		rarity int32
		level  int32
	}
	counts := make(map[photoGroup]int64)
	for _, p := range photos {
		counts[photoGroup{rarity: p.Rarity, level: p.Level}]++
	}
	rewards := make(map[int64]int64)
	for pg, count := range counts {
		rarityName := fmt.Sprintf("Rare%d", pg.rarity)
		master, found := masters[groupKey{rarity: rarityName, baseLevel: pg.level}]
		if !found {
			var bestLevel int32 = -1
			for k, m := range masters {
				if k.rarity == rarityName && k.baseLevel <= pg.level && k.baseLevel > bestLevel {
					bestLevel = k.baseLevel
					master = m
					found = true
				}
			}
		}
		if !found {
			return nil, photoReject(500, "photo_sell_master_not_found")
		}
		if len(master.Items) == 0 {
			return nil, photoReject(500, "photo_sell_master_invalid")
		}
		for _, item := range master.Items {
			if item == nil || item.ItemMasterId <= 0 || item.RequiredQuantity <= 0 {
				return nil, photoReject(500, "photo_sell_master_invalid")
			}
			rewards[item.ItemMasterId] += int64(item.RequiredQuantity) * count
		}
	}
	return rewards, nil
}

// SellPhotos sells up to 10 unlocked photos, granting master-defined rewards.
func (s *Service) SellPhotos(ctx context.Context, accountID int64, photoIDs []int64) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || len(photoIDs) == 0 || len(photoIDs) > maxSellBatch {
		return nil, photoReject(400, "invalid_photo_ids")
	}
	seen := make(map[int64]bool)
	ids := make([]int64, 0, len(photoIDs))
	for _, id := range photoIDs {
		if id <= 0 {
			return nil, photoReject(400, "invalid_photo_ids")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		return ids[i] < ids[j]
	})
	nowMs := s.nowMs()
	deletedFiles := make([]struct {
		id       int64
		fileName string
	}, 0, len(ids))
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		rows := make([]photoRow, 0, len(ids))
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND id IN ?", accountID, ids).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != len(ids) {
			return photoReject(404, "photo_not_found")
		}
		for _, row := range rows {
			if row.Lock {
				return photoReject(409, "photo_locked")
			}
		}
		rewards, err := s.resolveSellRewards(rows)
		if err != nil {
			return err
		}
		grantUpdates, err := s.grantItemRewards(ctx, tx, accountID, rewards, nowMs)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`DELETE FROM photos WHERE user_id = ? AND id IN ?`, accountID, ids).Error; err != nil {
			return err
		}
		album, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		res.Updates = append(grantUpdates, protocol.IDataObjectUnion{Value: album})
		deletes := make([]any, 0, len(rows))
		for _, row := range rows {
			deletes = append(deletes, &protocol.DeletedDataObject{TypeName: "Photo", Id: row.ID})
			fn := ""
			if row.FileName != nil {
				fn = *row.FileName
			}
			deletedFiles = append(deletedFiles, struct {
				id       int64
				fileName string
			}{id: row.ID, fileName: fn})
		}
		res.Deletes = deletes
		bUpdates, _, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, true, false)
		res.Updates = mergePhotoMissionUpdates(res.Updates, bUpdates)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, f := range deletedFiles {
		s.deleteStoredPhoto(accountID, f.id, f.fileName)
	}
	return res, nil
}

/////////////////// Photo Level Up ///////////////////

// LevelUpPhoto raises a photo's level to AfterLevel, charging coin and items.
func (s *Service) LevelUpPhoto(ctx context.Context, accountID int64, payload protocol.LevelUpPhotoPayload) (*PhotoResponse[*protocol.LevelUpPhotoResult], error) {
	if accountID <= 0 || payload.PhotoId <= 0 || payload.AfterLevel <= 0 {
		return nil, photoReject(400, "invalid_photo_level_up")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.LevelUpPhotoResult{})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, payload.PhotoId, true)
		if err != nil {
			return err
		}
		beforeLevel := photo.Level
		if beforeLevel < 0 {
			beforeLevel = 0
		}
		if payload.AfterLevel <= beforeLevel {
			return photoReject(409, "photo_level_not_increased")
		}
		md := s.masterDB()
		if md == nil || md.PhotoLevelUpItemGroupMaster == nil {
			return photoReject(500, "photo_level_up_master_not_found")
		}
		masters := md.PhotoLevelUpItemGroupMaster.All()
		var totalCoin int64
		itemCosts := make(map[int64]int64)
		for level := beforeLevel; level < payload.AfterLevel; level++ {
			var step *protocol.PhotoLevelUpItemGroupMaster
			for i := range masters {
				if masters[i].Rarity == protocol.PhotoRarities(photo.Rarity) && masters[i].BaseLevel == level {
					step = &masters[i]
					break
				}
			}
			if step == nil {
				return photoReject(500, "photo_level_up_master_not_found")
			}
			totalCoin += int64(step.RequiredCoin)
			for _, item := range step.Items {
				if item != nil && item.ItemMasterId > 0 && item.RequiredQuantity > 0 {
					itemCosts[item.ItemMasterId] += int64(item.RequiredQuantity)
				}
			}
		}
		if totalCoin > 0 {
			var freeAmount int64
			wres := tx.WithContext(ctx).Raw(`SELECT free_amount FROM asset_wallets WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0 FOR UPDATE`, accountID, photoCoinCurrencyType).Scan(&freeAmount)
			if wres.Error != nil {
				return wres.Error
			}
			if wres.RowsAffected == 0 || freeAmount < totalCoin {
				return photoReject(409, "insufficient_coin")
			}
			if err := tx.WithContext(ctx).Exec(`UPDATE asset_wallets SET free_amount = free_amount - ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0`, totalCoin, nowMs, accountID, photoCoinCurrencyType).Error; err != nil {
				return err
			}
		}
		itemIDs := make([]int64, 0, len(itemCosts))
		for itemID := range itemCosts {
			itemIDs = append(itemIDs, itemID)
		}
		sort.Slice(itemIDs, func(i, j int) bool {
			return itemIDs[i] < itemIDs[j]
		})
		for _, itemID := range itemIDs {
			cost := itemCosts[itemID]
			var qty int64
			ires := tx.WithContext(ctx).Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`, accountID, photoItemThingType, itemID).Scan(&qty)
			if ires.Error != nil {
				return ires.Error
			}
			if ires.RowsAffected == 0 || qty < cost {
				return photoReject(409, "insufficient_item")
			}
			if err := tx.WithContext(ctx).Exec(`UPDATE asset_item_stacks SET quantity = quantity - ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, cost, nowMs, accountID, photoItemThingType, itemID).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE photos SET level = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`, payload.AfterLevel, nowMs, accountID, payload.PhotoId).Error; err != nil {
			return err
		}
		album, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		updatedPhoto := *photo
		updatedPhoto.Level = payload.AfterLevel
		updates := []protocol.IDataObjectUnion{{Value: s.photoToProtocol(&updatedPhoto)}, {Value: album}}
		if totalCoin > 0 {
			currency, err := s.readCurrency(ctx, tx, accountID)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: currency})
		}
		for _, itemID := range itemIDs {
			updates = append(updates, protocol.IDataObjectUnion{Value: s.readItem(ctx, tx, accountID, itemID)})
		}
		progress := make(map[int64]int64)
		var curLevelUp int64
		_ = tx.WithContext(ctx).Raw(`SELECT COALESCE(SUM(progress), 0) FROM mission_progress WHERE user_id = ? AND mission_master_id = 200400`, accountID).Scan(&curLevelUp).Error
		progress[200400] = curLevelUp + int64(payload.AfterLevel-beforeLevel)
		if payload.AfterLevel >= 2 {
			progress[26] = 1
		} else {
			progress[26] = 0
		}
		var comebackID int64
		_ = tx.WithContext(ctx).Raw(`SELECT comeback_campaign_id FROM user_login_states WHERE user_id = ?`, accountID).Scan(&comebackID).Error
		if comebackID == 2 {
			var curComeback int64
			_ = tx.WithContext(ctx).Raw(`SELECT COALESCE(SUM(progress), 0) FROM mission_progress WHERE user_id = ? AND mission_master_id = 300120`, accountID).Scan(&curComeback).Error
			progress[300120] = curComeback + int64(payload.AfterLevel-beforeLevel)
		}
		mUpdates, mEffects, err := s.reconcileMissions(ctx, tx, accountID, progress, nowMs)
		if err != nil {
			return err
		}
		res.Updates = mergePhotoMissionUpdates(updates, mUpdates)
		res.Effects = mEffects
		res.Payload = &protocol.LevelUpPhotoResult{PhotoId: payload.PhotoId, BeforeLevel: beforeLevel, AfterLevel: payload.AfterLevel}
		bUpdates, bEffects, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, true, false)
		res.Updates = mergePhotoMissionUpdates(res.Updates, bUpdates)
		res.Effects = mergePhotoEffects(res.Effects, bEffects)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

/////////////////// Lock and Generation Slot State ///////////////////

// SwitchPhotoLock toggles the lock flag on a photo.
func (s *Service) SwitchPhotoLock(ctx context.Context, accountID, photoID int64) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || photoID <= 0 {
		return nil, photoReject(400, "invalid_photo_id")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, photoID, true)
		if err != nil {
			return err
		}
		photo.Lock = !photo.Lock
		photo.UpdatedAt = nowMs
		photo.Revision++
		if err := tx.WithContext(ctx).Exec(`UPDATE photos SET lock = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`, photo.Lock, nowMs, accountID, photoID).Error; err != nil {
			return err
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: s.photoToProtocol(photo)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// FinishGeneratePhoto completes synchronous generation (idempotent success).
func (s *Service) FinishGeneratePhoto(ctx context.Context, accountID int64) (*protocol.BooleanResult, error) {
	if accountID <= 0 {
		return nil, photoReject(401, "unauthorized")
	}
	return &protocol.BooleanResult{IsSuccess: true}, nil
}

/////////////////// Tags and Ability Growth ///////////////////

// SetCharacterBaseTags updates the character base tags attached to a photo.
func (s *Service) SetCharacterBaseTags(ctx context.Context, accountID int64, payload protocol.SetPhotoTagPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.PhotoId <= 0 {
		return nil, photoReject(400, "invalid_photo_id")
	}
	tagIDs := payload.CharacterBaseIds
	if tagIDs == nil {
		tagIDs = []int64{}
	}
	if len(tagIDs) > maxPhotoTagCount {
		return nil, photoReject(400, "invalid_tags")
	}
	seen := make(map[int64]bool, len(tagIDs))
	for _, id := range tagIDs {
		if id <= 0 || seen[id] {
			return nil, photoReject(400, "invalid_tags")
		}
		seen[id] = true
	}
	md := s.masterDB()
	if md != nil && md.CharacterBaseMaster != nil {
		for _, id := range tagIDs {
			if _, ok := md.CharacterBaseMaster.Find(id); !ok {
				return nil, photoReject(404, "character_base_master_not_found")
			}
		}
	}
	tagBytes, err := msgpack.Marshal(tagIDs)
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err = dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, payload.PhotoId, true)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE photos SET tagged_character_base_master_ids = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`, tagBytes, nowMs, accountID, payload.PhotoId).Error; err != nil {
			return err
		}
		photo.TaggedCharacterIDs = tagBytes
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: s.photoToProtocol(photo)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) consumeItem(ctx context.Context, tx *gorm.DB, accountID, itemMasterID int64, quantity int32, nowMs int64) error {
	if quantity <= 0 {
		return nil
	}
	var stock int64
	res := tx.WithContext(ctx).Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`, accountID, photoItemThingType, itemMasterID).Scan(&stock)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 || stock < int64(quantity) {
		return photoReject(409, "insufficient_item")
	}
	return tx.WithContext(ctx).Exec(`UPDATE asset_item_stacks SET quantity = quantity - ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, quantity, nowMs, accountID, photoItemThingType, itemMasterID).Error
}

// ChangePhotoAbility consumes a change item to switch the photo's ability type group.
func (s *Service) ChangePhotoAbility(ctx context.Context, accountID int64, payload protocol.ChangePhotoAbilityPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.PhotoId <= 0 || payload.ItemMasterId <= 0 || payload.PhotoEffectTypeGroupMasterId <= 0 {
		return nil, photoReject(400, "invalid_change_ability_request")
	}
	md := s.masterDB()
	if md == nil || md.PhotoEffectTypeGroupMaster == nil {
		return nil, photoReject(404, "photo_effect_type_group_not_found")
	}
	var typeGroup *protocol.PhotoEffectTypeGroupMaster
	for _, row := range md.PhotoEffectTypeGroupMaster.All() {
		if row.Id == payload.PhotoEffectTypeGroupMasterId {
			copyRow := row
			typeGroup = &copyRow
			break
		}
	}
	if typeGroup == nil {
		return nil, photoReject(404, "photo_effect_type_group_not_found")
	}
	if !typeGroup.CanUseItem {
		return nil, photoReject(409, "photo_effect_type_group_not_changeable")
	}
	var changeItem *protocol.PhotoEffectChangeItemMaster
	if md.PhotoEffectChangeItemMaster != nil {
		for _, row := range md.PhotoEffectChangeItemMaster.All() {
			if row.ItemMasterId == payload.ItemMasterId && row.PhotoEffectTypeGroupMasterId == payload.PhotoEffectTypeGroupMasterId && row.RequiredQuantity > 0 {
				copyRow := row
				changeItem = &copyRow
				break
			}
		}
	}
	if changeItem == nil {
		return nil, photoReject(400, "invalid_change_item")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, payload.PhotoId, true)
		if err != nil {
			return err
		}
		current, err := s.getCurrentPhotoEffect(photo)
		if err != nil {
			return err
		}
		candidates := make([]protocol.PhotoEffectMaster, 0)
		for _, row := range md.PhotoEffectMaster.All() {
			if row.Id > 0 && row.PhotoEffectGroupMasterId == current.PhotoEffectGroupMasterId && row.PhotoEffectTypeGroupMasterId != nil && *row.PhotoEffectTypeGroupMasterId == payload.PhotoEffectTypeGroupMasterId {
				candidates = append(candidates, row)
			}
		}
		if len(candidates) == 0 {
			return photoReject(409, "photo_effect_not_available_for_character")
		}
		sort.Slice(candidates, func(i, j int) bool {
			vi, vj := int32(0), int32(0)
			if candidates[i].Variety != nil {
				vi = *candidates[i].Variety
			}
			if candidates[j].Variety != nil {
				vj = *candidates[j].Variety
			}
			if vi != vj {
				return vi < vj
			}
			return candidates[i].Id < candidates[j].Id
		})
		newEffectID := candidates[0].Id
		if err := s.consumeItem(ctx, tx, accountID, payload.ItemMasterId, changeItem.RequiredQuantity, nowMs); err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE photos SET photo_effect_master_id = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`, newEffectID, nowMs, accountID, payload.PhotoId).Error; err != nil {
			return err
		}
		photo.PhotoEffectMasterID = &newEffectID
		res.Updates = []protocol.IDataObjectUnion{{Value: s.photoToProtocol(photo)}, {Value: s.readItem(ctx, tx, accountID, payload.ItemMasterId)}}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) getCurrentPhotoEffect(photo *photoRow) (*protocol.PhotoEffectMaster, error) {
	if photo.PhotoEffectMasterID == nil {
		return nil, photoReject(409, "photo_has_no_effect")
	}
	md := s.masterDB()
	if md == nil || md.PhotoEffectMaster == nil {
		return nil, photoReject(500, "photo_effect_master_missing")
	}
	effect, ok := md.PhotoEffectMaster.Find(*photo.PhotoEffectMasterID)
	if !ok {
		return nil, photoReject(500, "photo_effect_master_missing")
	}
	return &effect, nil
}

// AbilityVarietyUp raises a photo ability's variety level using item 130306.
func (s *Service) AbilityVarietyUp(ctx context.Context, accountID int64, payload protocol.AbilityVarietyUpPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.PhotoId <= 0 || payload.VarietyTo <= 0 || payload.ItemMasterId <= 0 {
		return nil, photoReject(400, "invalid_variety_up_request")
	}
	if payload.ItemMasterId != varietyUpItemMasterID {
		return nil, photoReject(400, "invalid_variety_up_item")
	}
	md := s.masterDB()
	if md == nil || md.PhotoEffectMaster == nil {
		return nil, photoReject(500, "photo_effect_master_missing")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, payload.PhotoId, true)
		if err != nil {
			return err
		}
		current, err := s.getCurrentPhotoEffect(photo)
		if err != nil {
			return err
		}
		if current.Variety == nil || *current.Variety <= 0 {
			return photoReject(409, "photo_effect_has_no_variety")
		}
		currentVariety := *current.Variety
		if payload.VarietyTo <= currentVariety {
			res.Updates = []protocol.IDataObjectUnion{{Value: s.photoToProtocol(photo)}}
			return nil
		}
		if md.PhotoEffectTypeGroupMaster == nil || current.PhotoEffectTypeGroupMasterId == nil {
			return photoReject(500, "photo_effect_type_group_not_found")
		}
		tg, ok := md.PhotoEffectTypeGroupMaster.Find(*current.PhotoEffectTypeGroupMasterId)
		if !ok {
			return photoReject(500, "photo_effect_type_group_not_found")
		}
		if tg.PhotoEffectMaxVariety <= 0 || payload.VarietyTo > tg.PhotoEffectMaxVariety {
			return photoReject(400, "variety_exceeds_max")
		}
		var totalCost int64
		stepCount := 0
		if md.PhotoEffectVarietyUpDetailMaster != nil {
			for _, row := range md.PhotoEffectVarietyUpDetailMaster.All() {
				if row.PhotoEffectTypeGroupMasterId == *current.PhotoEffectTypeGroupMasterId && row.CurrentVariety >= currentVariety && row.CurrentVariety < payload.VarietyTo && row.RequiredQuantity > 0 {
					totalCost += int64(row.RequiredQuantity)
					stepCount++
				}
			}
		}
		if int32(stepCount) != payload.VarietyTo-currentVariety {
			return photoReject(500, "variety_up_master_incomplete")
		}
		var newEffectID int64
		for _, row := range md.PhotoEffectMaster.All() {
			if row.Id > 0 && row.PhotoEffectGroupMasterId == current.PhotoEffectGroupMasterId && row.PhotoEffectTypeGroupMasterId != nil && *row.PhotoEffectTypeGroupMasterId == *current.PhotoEffectTypeGroupMasterId && row.Variety != nil && *row.Variety == payload.VarietyTo {
				newEffectID = row.Id
				break
			}
		}
		if newEffectID == 0 {
			return photoReject(409, "photo_effect_variety_not_available")
		}
		if err := s.consumeItem(ctx, tx, accountID, payload.ItemMasterId, int32(totalCost), nowMs); err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE photos SET photo_effect_master_id = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`, newEffectID, nowMs, accountID, payload.PhotoId).Error; err != nil {
			return err
		}
		photo.PhotoEffectMasterID = &newEffectID
		res.Updates = []protocol.IDataObjectUnion{{Value: s.photoToProtocol(photo)}, {Value: s.readItem(ctx, tx, accountID, payload.ItemMasterId)}}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
