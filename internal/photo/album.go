// Package photo implements Photo, Photos, and PhotoContent vertical slices.

package photo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	mastergory "github.com/TeamOpenSirius/MasterGory"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

/////////////////// Simple and Detail Arrangement ///////////////////

func isSupportedArrangementPage(page int32) bool {
	return (page >= 1 && page <= maxArrangementPageNumber) || (page >= 101 && page <= 100+maxArrangementPageNumber)
}

func decodeDetailEditParameters(payload []byte) (*protocol.AlbumDetailEditParameters, error) {
	var params protocol.AlbumDetailEditParameters
	if err := decodeMsgpackPayload(payload, &params); err == nil && params.Items != nil {
		return &params, nil
	}
	raw, err := mastergory.DecompressLz4Ext(payload)
	if err != nil {
		raw = payload
	}
	dec := msgpack.NewDecoder(bytes.NewReader(raw))
	n, err := dec.DecodeArrayLen()
	if err != nil || n < 1 {
		return nil, errors.New("invalid detail parameters")
	}
	itemCount, err := dec.DecodeArrayLen()
	if err != nil {
		return nil, err
	}
	items := make([]*protocol.AlbumDetailEditItem, 0, itemCount)
	for i := 0; i < itemCount; i++ {
		itemBytes, err := dec.DecodeRaw()
		if err != nil {
			return nil, err
		}
		var item protocol.AlbumDetailEditItem
		if err := msgpack.Unmarshal(itemBytes, &item); err == nil {
			items = append(items, &item)
			continue
		}
		var compact protocol.DetailEditItemPayload
		if err := msgpack.Unmarshal(itemBytes, &compact); err != nil {
			return nil, err
		}
		items = append(items, &protocol.AlbumDetailEditItem{ItemId: compact.ItemId, AlbumItemType: compact.AlbumItemType, X: float32(compact.X), Y: float32(compact.Y), Rotate: float32(compact.Rotate), Scale: compact.Scale, Layer: compact.Layer, Visible: compact.Visible, Lock: compact.Lock})
	}
	return &protocol.AlbumDetailEditParameters{Items: items}, nil
}

// ArrangeSimple saves a simple-edit album page arrangement.
func (s *Service) ArrangeSimple(ctx context.Context, accountID int64, payload protocol.AlbumArrangingPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.Page <= 0 || payload.Items == nil {
		return nil, photoReject(400, "invalid_payload")
	}
	var params protocol.AlbumSimpleEditParameters
	if err := decodeMsgpackPayload(payload.Items, &params); err != nil {
		return nil, photoReject(400, "invalid_items_messagepack")
	}
	if params.Photos == nil {
		return nil, photoReject(400, "photos_missing")
	}
	photoIDs := make([]int64, 0, len(params.Photos))
	seenPhoto := make(map[int64]bool)
	seenOrder := make(map[int32]bool)
	for _, item := range params.Photos {
		if item == nil || item.PhotoId <= 0 || item.Order < 0 || seenPhoto[item.PhotoId] || seenOrder[item.Order] {
			return nil, photoReject(400, "invalid_photos")
		}
		seenPhoto[item.PhotoId] = true
		seenOrder[item.Order] = true
		photoIDs = append(photoIDs, item.PhotoId)
	}
	sort.Slice(photoIDs, func(i, j int) bool {
		return photoIDs[i] < photoIDs[j]
	})
	return s.persistArrangement(ctx, accountID, payload, protocol.EditTypes_SimpleEdit, photoIDs, &params, nil)
}

// ArrangeDetail saves a detail-edit album page arrangement.
func (s *Service) ArrangeDetail(ctx context.Context, accountID int64, payload protocol.AlbumArrangingPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.Page <= 0 || payload.Items == nil {
		return nil, photoReject(400, "invalid_payload")
	}
	params, err := decodeDetailEditParameters(payload.Items)
	if err != nil {
		return nil, photoReject(400, "invalid_items_messagepack")
	}
	if params.Items == nil {
		return nil, photoReject(400, "invalid_items")
	}
	photoIDs := make([]int64, 0)
	seen := make(map[int64]bool)
	for _, item := range params.Items {
		if item == nil || item.ItemId <= 0 {
			return nil, photoReject(400, "invalid_items")
		}
		if item.AlbumItemType == protocol.AlbumItemTypes_Photo && !seen[item.ItemId] {
			seen[item.ItemId] = true
			photoIDs = append(photoIDs, item.ItemId)
		}
	}
	sort.Slice(photoIDs, func(i, j int) bool {
		return photoIDs[i] < photoIDs[j]
	})
	return s.persistArrangement(ctx, accountID, payload, protocol.EditTypes_DetailEdit, photoIDs, nil, params)
}

func (s *Service) persistArrangement(ctx context.Context, accountID int64, payload protocol.AlbumArrangingPayload, editType protocol.EditTypes, photoIDs []int64, simple *protocol.AlbumSimpleEditParameters, detail *protocol.AlbumDetailEditParameters) (*PhotoResponse[*protocol.BooleanResult], error) {
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		state, err := s.readAlbumState(ctx, tx, accountID, true)
		if err != nil {
			if PhotoStatusCode(err, 0) == 404 {
				return photoReject(400, "album_not_found")
			}
			return err
		}
		if state.CurrentPresetOrder <= 0 {
			return photoReject(400, "invalid_current_preset_order")
		}
		if !isSupportedArrangementPage(payload.Page) {
			return photoReject(400, "album_page_not_unlocked")
		}
		presetIndex := state.CurrentPresetOrder - 1
		var presetCount int64
		if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM album_presets WHERE user_id = ? AND preset_index = ?`, accountID, presetIndex).Scan(&presetCount).Error; err != nil {
			return err
		}
		if presetCount != 1 {
			return photoReject(400, "album_preset_not_found_or_ambiguous")
		}
		photos := make(map[int64]photoRow)
		if len(photoIDs) > 0 {
			var rows []photoRow
			if err := tx.WithContext(ctx).Where("user_id = ? AND id IN ?", accountID, photoIDs).Find(&rows).Error; err != nil {
				return err
			}
			for _, r := range rows {
				photos[r.ID] = r
			}
		}
		if len(photos) != len(photoIDs) {
			return photoReject(400, "photo_not_owned")
		}
		lookupPhoto := func(id int64) (photoRow, error) {
			p, ok := photos[id]
			if !ok || p.FileName == nil || strings.TrimSpace(*p.FileName) == "" {
				return photoRow{}, photoReject(400, "photo_content_not_available")
			}
			return p, nil
		}
		if simple != nil {
			for _, item := range simple.Photos {
				p, err := lookupPhoto(item.PhotoId)
				if err != nil {
					return err
				}
				item.FileName = *p.FileName
				item.SasToken = p.SasToken
				item.SignMasterId = p.SignMasterID
			}
		}
		if detail != nil {
			for _, item := range detail.Items {
				if item != nil && item.AlbumItemType == protocol.AlbumItemTypes_Photo {
					p, err := lookupPhoto(item.ItemId)
					if err != nil {
						return err
					}
					item.FileName = *p.FileName
					item.SasToken = p.SasToken
					item.SignMasterId = p.SignMasterID
				}
			}
		}
		var storedItems []byte
		if simple != nil {
			storedItems, err = msgpack.Marshal(simple)
		} else {
			storedItems, err = msgpack.Marshal(detail)
		}
		if err != nil {
			return err
		}
		_, pageID, err := s.upsertAlbumPage(ctx, tx, accountID, presetIndex, payload.Page, int32(editType), storedItems, payload.Publishing, payload.MAlbumThemeId, nowMs)
		if err != nil {
			return err
		}
		assignments, err := s.readActiveAssignments(ctx, tx, accountID)
		if err != nil {
			return err
		}
		changedIDs, err := s.applyAssignments(ctx, tx, accountID, assignments, nowMs)
		if err != nil {
			return err
		}
		synchronized, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		var pageRow albumPageRow
		if err := tx.WithContext(ctx).Raw(`SELECT id, page_index, layout_type, page_json::text AS page_json, items_msgpack, publishing, album_theme_master_id FROM album_pages WHERE id = ?`, pageID).Scan(&pageRow).Error; err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: synchronized}, {Value: pageRow.toProtocol()}}
		bUpdates, _, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, false, true)
		if err != nil {
			return err
		}
		updates = mergePhotoMissionUpdates(updates, bUpdates)
		if len(changedIDs) > 0 {
			var changedRows []photoRow
			if err := tx.WithContext(ctx).Where("user_id = ? AND id IN ?", accountID, changedIDs).Order("id").Find(&changedRows).Error; err != nil {
				return err
			}
			for i := range changedRows {
				updates = append(updates, protocol.IDataObjectUnion{Value: s.photoToProtocol(&changedRows[i])})
			}
		}
		res.Updates = updates
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

/////////////////// Album Publishing State ///////////////////

type albumStateRow struct {
	ProtocolObjectID          int64 `gorm:"column:protocol_object_id"`
	Level                     int32 `gorm:"column:level"`
	PublishPageNumber         int32 `gorm:"column:publish_page_number"`
	CurrentPresetOrder        int32 `gorm:"column:current_preset_order"`
	AcquirablePhotoLimitPhase int32 `gorm:"column:acquirable_photo_limit_phase"`
}

func (s *Service) readAlbumState(ctx context.Context, db *gorm.DB, accountID int64, forUpdate bool) (*albumStateRow, error) {
	q := `SELECT protocol_object_id, level, publish_page_number, current_preset_order, acquirable_photo_limit_phase FROM user_album_states WHERE user_id = ?`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	var state albumStateRow
	res := db.WithContext(ctx).Raw(q, accountID).Scan(&state)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, photoReject(404, "album_not_found")
	}
	return &state, nil
}

func (s *Service) upsertAlbumPage(ctx context.Context, tx *gorm.DB, accountID int64, presetIndex, pageIndex, layoutType int32, storedItems []byte, publishing bool, themeID *int64, nowMs int64) (int64, int64, error) {
	var albumID int64
	res := tx.WithContext(ctx).Raw(`SELECT id FROM albums WHERE user_id = ? AND slot_index = ? FOR UPDATE`, accountID, presetIndex).Scan(&albumID)
	if res.Error != nil {
		return 0, 0, res.Error
	}
	if res.RowsAffected == 0 {
		var err error
		albumID, err = s.nextProtocolObjectID(ctx, tx)
		if err != nil {
			return 0, 0, err
		}
		if err := tx.WithContext(ctx).Exec(`INSERT INTO albums (id, user_id, slot_index, title, album_theme_master_id, album_effect_master_id, cover_photo_id, updated_at, revision)
			 VALUES (?, ?, ?, '', ?, NULL, NULL, ?, ?)`, albumID, accountID, presetIndex, themeID, nowMs, 1).Error; err != nil {
			return 0, 0, err
		}
	} else {
		if err := tx.WithContext(ctx).Exec(`UPDATE albums SET album_theme_master_id = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`, themeID, nowMs, albumID).Error; err != nil {
			return 0, 0, err
		}
	}
	var pageID int64
	pres := tx.WithContext(ctx).Raw(`SELECT id FROM album_pages WHERE album_id = ? AND page_index = ? FOR UPDATE`, albumID, pageIndex).Scan(&pageID)
	if pres.Error != nil {
		return 0, 0, pres.Error
	}
	pageJSON := "{}"
	if pres.RowsAffected == 0 {
		pageID, err := s.nextProtocolObjectID(ctx, tx)
		if err != nil {
			return 0, 0, err
		}
		if err := tx.WithContext(ctx).Exec(`INSERT INTO album_pages (id, album_id, page_index, layout_type, page_json, items_msgpack, publishing, album_theme_master_id, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?::jsonb, ?, ?, ?, ?, 1)`, pageID, albumID, pageIndex, layoutType, pageJSON, storedItems, publishing, themeID, nowMs).Error; err != nil {
			return 0, 0, err
		}
	} else {
		if err := tx.WithContext(ctx).Exec(`UPDATE album_pages SET layout_type = ?, items_msgpack = ?, publishing = ?, album_theme_master_id = ?, updated_at = ?, revision = revision + 1
			 WHERE id = ?`, layoutType, storedItems, publishing, themeID, nowMs, pageID).Error; err != nil {
			return 0, 0, err
		}
	}
	return albumID, pageID, nil
}

/////////////////// Album Reset, Presets, and Limit ///////////////////

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// AlbumReset deletes arranged pages for the active preset (or all presets) and clears usage flags.
func (s *Service) AlbumReset(ctx context.Context, accountID int64, isAllReset bool) (*protocol.BooleanResult, error) {
	if accountID <= 0 {
		return nil, photoReject(400, "invalid_account")
	}
	nowMs := s.nowMs()
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		state, err := s.readAlbumState(ctx, tx, accountID, true)
		if err != nil {
			return err
		}
		if isAllReset {
			if err := tx.WithContext(ctx).Exec(`DELETE FROM album_pages WHERE album_id IN (SELECT id FROM albums WHERE user_id = ?)`, accountID).Error; err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`UPDATE user_album_states SET publish_page_number = 0, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, nowMs, accountID).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(`DELETE FROM album_pages WHERE album_id IN (SELECT id FROM albums WHERE user_id = ? AND slot_index = ?)`, accountID, state.CurrentPresetOrder-1).Error; err != nil {
				return err
			}
		}
		assignments, err := s.readActiveAssignments(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if _, err := s.applyAssignments(ctx, tx, accountID, assignments, nowMs); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &protocol.BooleanResult{IsSuccess: true}, nil
}

// ChangeAlbumPreset switches the active preset and returns client cache updates and deletes.
func (s *Service) ChangeAlbumPreset(ctx context.Context, accountID int64, presetOrder int32) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || presetOrder <= 0 {
		return nil, photoReject(400, "invalid_preset_order")
	}
	var res *PhotoResponse[*protocol.BooleanResult]
	err := s.withSerializableRetry(ctx, func(tx *gorm.DB) error {
		nowMs := s.nowMs()
		var presetCount int64
		if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM album_presets WHERE user_id = ? AND preset_index = ?`, accountID, presetOrder-1).Scan(&presetCount).Error; err != nil {
			return err
		}
		if presetCount != 1 {
			return photoReject(404, "preset_not_found")
		}
		_, err := s.readAlbumState(ctx, tx, accountID, true)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE user_album_states SET current_preset_order = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, presetOrder, nowMs, accountID).Error; err != nil {
			return err
		}
		assignments, err := s.readActiveAssignments(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if _, err := s.applyAssignments(ctx, tx, accountID, assignments, nowMs); err != nil {
			return err
		}
		synchronized, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		synchronized.CurrentPresetOrder = presetOrder
		var pages []albumPageRow
		if err := tx.WithContext(ctx).Raw(`SELECT p.id, p.album_id, p.page_index, p.layout_type, p.page_json::text AS page_json,
			        p.items_msgpack, p.publishing, p.album_theme_master_id, a.slot_index
			 FROM album_pages p JOIN albums a ON a.id = p.album_id
			 WHERE a.user_id = ? ORDER BY p.page_index, p.id`, accountID).Scan(&pages).Error; err != nil {
			return err
		}
		out := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
		out.Updates = append(out.Updates, protocol.IDataObjectUnion{Value: synchronized})
		deletes := make([]protocol.IDataObjectUnion, 0)
		for i := range pages {
			obj := pages[i].toProtocol()
			if pages[i].SlotIndex == presetOrder-1 {
				out.Updates = append(out.Updates, protocol.IDataObjectUnion{Value: obj})
			} else {
				deletes = append(deletes, protocol.IDataObjectUnion{Value: obj})
			}
		}
		photos, err := s.readOwnedPhotosProtocol(ctx, tx, accountID)
		if err != nil {
			return err
		}
		for _, p := range photos {
			out.Updates = append(out.Updates, protocol.IDataObjectUnion{Value: p})
		}
		bUpdates, _, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, false, true)
		if err != nil {
			return err
		}
		out.Updates = mergePhotoMissionUpdates(out.Updates, bUpdates)
		out.Deletes = deletes
		res = out
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// SetAlbumPresetName renames a preset (max 64 UTF-16 code units, matching C# string.Length).
func (s *Service) SetAlbumPresetName(ctx context.Context, accountID int64, presetOrder int32, name string) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || presetOrder <= 0 {
		return nil, photoReject(400, "invalid_preset_order")
	}
	trimmed := strings.TrimSpace(name)
	if utf16Len(trimmed) > maxPresetNameLength {
		return nil, photoReject(400, "preset_name_too_long")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.withSerializableRetry(ctx, func(tx *gorm.DB) error {
		var row struct {
			PresetJSON       string `gorm:"column:preset_json"`
			ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		}
		pres := tx.WithContext(ctx).Raw(`SELECT preset_json::text AS preset_json, protocol_object_id FROM album_presets WHERE user_id = ? AND preset_index = ? FOR UPDATE`, accountID, presetOrder-1).Scan(&row)
		if pres.Error != nil {
			return pres.Error
		}
		if pres.RowsAffected == 0 {
			return photoReject(404, "preset_not_found")
		}
		values := make(map[string]any)
		if err := json.Unmarshal([]byte(row.PresetJSON), &values); err != nil || values == nil {
			values = make(map[string]any)
		}
		values["name"] = trimmed
		encoded, err := json.Marshal(values)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE album_presets SET preset_json = ?::jsonb, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND preset_index = ?`, string(encoded), nowMs, accountID, presetOrder-1).Error; err != nil {
			return err
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.AlbumPreset{Id: row.ProtocolObjectID, Order: presetOrder, Name: trimmed}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// MaxPhotoLimitIncreaseTimes is the maximum photo limit increase phase (C# MaximumPhotoLimitIncreaseTimes).
const MaxPhotoLimitIncreaseTimes = maxPhotoLimitIncreaseTimes

// IncreaseAcquirablePhotoLimit raises the photo possession limit using jewels (10 per phase, +20 cap).
func (s *Service) IncreaseAcquirablePhotoLimit(ctx context.Context, accountID int64, toPhase int32) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || toPhase <= 0 || toPhase > maxPhotoLimitIncreaseTimes {
		return nil, photoReject(400, "invalid_phase")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		var currentTimes int64
		lres := tx.WithContext(ctx).Raw(`SELECT current_value FROM user_limits WHERE user_id = ? AND limit_type = ? AND limit_master_id = 0 AND period_key = 'lifetime' FOR UPDATE`, accountID, photoLimitType).Scan(&currentTimes)
		if lres.Error != nil {
			return lres.Error
		}
		limitExists := lres.RowsAffected > 0
		if toPhase > int32(currentTimes) {
			increaseTimes := int64(toPhase) - currentTimes
			requiredJewel := increaseTimes * photoLimitIncreaseJewelCost
			var wallet struct {
				FreeAmount int64 `gorm:"column:free_amount"`
				PaidAmount int64 `gorm:"column:paid_amount"`
			}
			wres := tx.WithContext(ctx).Raw(`SELECT free_amount, paid_amount FROM asset_wallets WHERE user_id = ? AND currency_type = 1 AND currency_master_id = 0 FOR UPDATE`, accountID).Scan(&wallet)
			if wres.Error != nil {
				return wres.Error
			}
			if wres.RowsAffected == 0 || wallet.FreeAmount+wallet.PaidAmount < requiredJewel {
				return photoReject(409, "insufficient_jewel")
			}
			freeUsed := wallet.FreeAmount
			if freeUsed > requiredJewel {
				freeUsed = requiredJewel
			}
			paidUsed := requiredJewel - freeUsed
			if err := tx.WithContext(ctx).Exec(`UPDATE asset_wallets SET free_amount = free_amount - ?, paid_amount = paid_amount - ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND currency_type = 1 AND currency_master_id = 0`, freeUsed, paidUsed, nowMs, accountID).Error; err != nil {
				return err
			}
			maximumValue := int64(toPhase) * photoLimitIncreasePerPhase
			if !limitExists {
				if err := tx.WithContext(ctx).Exec(`INSERT INTO user_limits (user_id, limit_type, limit_master_id, period_key, current_value, maximum_value, updated_at, revision)
					 VALUES (?, ?, 0, 'lifetime', ?, ?, ?, 1)`, accountID, photoLimitType, toPhase, maximumValue, nowMs).Error; err != nil {
					return err
				}
			} else {
				if err := tx.WithContext(ctx).Exec(`UPDATE user_limits SET current_value = ?, maximum_value = ?, updated_at = ?, revision = revision + 1
					 WHERE user_id = ? AND limit_type = ? AND limit_master_id = 0 AND period_key = 'lifetime'`, toPhase, maximumValue, nowMs, accountID, photoLimitType).Error; err != nil {
					return err
				}
			}
			if _, err := s.readAlbumState(ctx, tx, accountID, true); err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`UPDATE user_album_states SET acquirable_photo_limit_phase = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, toPhase, nowMs, accountID).Error; err != nil {
				return err
			}
			metaJSON, _ := json.Marshal(map[string]any{"increasedTimesBefore": currentTimes, "increasedTimesAfter": toPhase, "increaseTimes": increaseTimes, "additionalLimit": maximumValue, "freeJewelUsed": freeUsed, "paidJewelUsed": paidUsed})
			operationID := fmt.Sprintf("photo.limit-increase:%d:%d", accountID, toPhase)
			var txID int64
			if err := tx.WithContext(ctx).Raw(`INSERT INTO asset_transactions (operation_id, user_id, reason_type, related_entity_type, related_entity_id, created_at, metadata_json)
				 VALUES (?, ?, ?, 'PhotoLimitIncrease', ?, ?, ?::jsonb)
				 ON CONFLICT (operation_id) DO UPDATE SET metadata_json = EXCLUDED.metadata_json
				 RETURNING id`, operationID, accountID, photoLimitAssetReason, strconv.FormatInt(int64(toPhase), 10), nowMs, string(metaJSON)).Scan(&txID).Error; err != nil {
				return err
			}
			if txID > 0 {
				_ = tx.WithContext(ctx).Exec(`DELETE FROM asset_transaction_entries WHERE transaction_id = ?`, txID).Error
				if err := tx.WithContext(ctx).Exec(`INSERT INTO asset_transaction_entries (transaction_id, resource_type, resource_master_id, paid_delta, free_delta)
					 VALUES (?, 13, 0, ?, ?)`, txID, -paidUsed, -freeUsed).Error; err != nil {
					return err
				}
			}
		}
		currency, limitObj, err := s.readPhotoLimitResult(ctx, tx, accountID)
		if err != nil {
			return err
		}
		res.Updates = []protocol.IDataObjectUnion{{Value: currency}, {Value: limitObj}}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) readPhotoLimitResult(ctx context.Context, db *gorm.DB, accountID int64) (*protocol.Currency, *protocol.Limit, error) {
	currency, err := s.readCurrency(ctx, db, accountID)
	if err != nil {
		return nil, nil, err
	}
	limitObjID := currency.Id
	var importedLimitID int64
	_ = db.WithContext(ctx).Raw(`SELECT COALESCE(MAX(limit_object_id), 0) FROM official_user_imports WHERE account_id = ?`, accountID).Scan(&importedLimitID).Error
	if importedLimitID > 0 {
		limitObjID = importedLimitID
	}
	var rows []struct {
		LimitType    int32 `gorm:"column:limit_type"`
		CurrentValue int64 `gorm:"column:current_value"`
		MaximumValue int64 `gorm:"column:maximum_value"`
	}
	if err := db.WithContext(ctx).Raw(`SELECT limit_type, current_value, COALESCE(maximum_value, 0) AS maximum_value
		 FROM user_limits WHERE user_id = ? AND limit_master_id = 0 AND period_key = 'lifetime' AND limit_type IN (?, ?)`, accountID, photoLimitType, accessoryLimitType).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	out := &protocol.Limit{Id: limitObjID}
	for _, r := range rows {
		switch r.LimitType {
		case photoLimitType:
			out.AdditionalAcquirablePhotoLimit = int32(r.MaximumValue)
			out.AcquirablePhotoLimitIncreasedTimes = int32(r.CurrentValue)
		case accessoryLimitType:
			out.AdditionalAcquirableAccessoryLimit = int32(r.MaximumValue)
			out.AcquirableAccessoryLimitIncreasedTimes = int32(r.CurrentValue)
		}
	}
	return currency, out, nil
}

func (s *Service) withSerializableRetry(ctx context.Context, fn func(tx *gorm.DB) error) error {
	const maxAttempts = 5
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		lastErr = dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
			if err := tx.WithContext(ctx).Exec(`SET TRANSACTION ISOLATION LEVEL SERIALIZABLE`).Error; err != nil {
				return err
			}
			return fn(tx)
		})
		if lastErr == nil || !isPhotoSerializationFailure(lastErr) || ctx.Err() != nil {
			return lastErr
		}
		time.Sleep(time.Duration(10*(attempt+1)) * time.Millisecond)
	}
	return lastErr
}
