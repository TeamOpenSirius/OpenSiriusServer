package shop

import (
	"context"
	"errors"
	"net/http"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Shop View Tracking ///////////////////

// UpdateShopLastViewedAt records the user's last viewed timestamp for a shop category.
func (s *Service) UpdateShopLastViewedAt(
	ctx context.Context,
	userID int64,
	payload protocol.UpdateLastViewedAtPayload,
) ([]protocol.IDataObjectUnion, error) {
	category := payload.ViewedShopCategoryTypes
	if category < protocol.ViewedShopCategoryTypes_ExchangeShop ||
		category > protocol.ViewedShopCategoryTypes_Market {
		return nil, &ShopRejectedError{Reason: "invalid_category", StatusCode: 400}
	}
	if category == protocol.ViewedShopCategoryTypes_ExchangeShop {
		if payload.ExchangeShopMasterId == nil || *payload.ExchangeShopMasterId <= 0 {
			return nil, &ShopRejectedError{
				Reason:     "invalid_exchange_shop_master_id",
				StatusCode: 400,
			}
		}
		md := s.MasterData.Current()
		if md == nil || md.ExchangeShopMaster == nil {
			return nil, &ShopRejectedError{
				Reason:     "exchange_shop_not_found",
				StatusCode: 400,
			}
		}
		if _, ok := md.ExchangeShopMaster.Find(*payload.ExchangeShopMasterId); !ok {
			return nil, &ShopRejectedError{
				Reason:     "exchange_shop_not_found",
				StatusCode: 400,
			}
		}
	} else if payload.ExchangeShopMasterId != nil {
		return nil, &ShopRejectedError{
			Reason:     "unexpected_exchange_shop_master_id",
			StatusCode: 400,
		}
	}

	now := s.nowUTC()
	nowMs := now.UnixMilli()
	shopType := int32(category)
	var shopMasterID int64
	if payload.ExchangeShopMasterId != nil {
		shopMasterID = *payload.ExchangeShopMasterId
	}
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var accountID int64
		if err := tx.WithContext(ctx).
			Raw(`SELECT id FROM auth_accounts WHERE id = ?`, userID).
			Scan(&accountID).Error; err != nil {
			return err
		}
		if accountID == 0 {
			return &ShopRejectedError{Reason: "account_not_found", StatusCode: 400}
		}
		return tx.WithContext(ctx).Exec(`
			INSERT INTO shop_view_states (
				user_id, shop_type, shop_master_id,
				first_viewed_at, last_viewed_at, protocol_object_id
			) VALUES (?, ?, ?, ?, ?, 0)
			ON CONFLICT (user_id, shop_type, shop_master_id) DO UPDATE SET
				last_viewed_at = EXCLUDED.last_viewed_at
		`, userID, shopType, shopMasterID, nowMs, nowMs).Error
	})
	if err != nil {
		return nil, err
	}
	var exchangeShopID *int64
	if category == protocol.ViewedShopCategoryTypes_ExchangeShop {
		value := shopMasterID
		exchangeShopID = &value
	}
	lastViewedAt := core.JSTWireTimeFromMs(nowMs)
	return []protocol.IDataObjectUnion{{
		Key: 65,
		Value: &protocol.ViewedShop{
			Id:                   int64(category)*1_000_000_000 + shopMasterID,
			ExchangeShopMasterId: exchangeShopID,
			LastViewedAt:         lastViewedAt,
			ViewedShopCategory:   category,
		},
	}}, nil
}

/////////////////// Music Score Exchange ///////////////////

// ExchangeMusicScore unlocks an Olivier chart using a music score unlock item.
func (s *Service) ExchangeMusicScore(
	ctx context.Context,
	userID, liveMasterID int64,
) ([]protocol.IDataObjectUnion, int, error) {
	if userID <= 0 || liveMasterID <= 0 {
		return nil, http.StatusBadRequest, &ShopRejectedError{
			Reason:     "invalid_live",
			StatusCode: 400,
		}
	}
	md := s.MasterData.Current()
	if md == nil || md.LiveMaster == nil {
		return nil, http.StatusBadRequest, &ShopRejectedError{
			Reason:     "master_not_found",
			StatusCode: 400,
		}
	}
	live, ok := md.LiveMaster.Find(liveMasterID)
	if !ok {
		return nil, http.StatusBadRequest, &ShopRejectedError{
			Reason:     "master_not_found",
			StatusCode: 400,
		}
	}
	if live.Difficulty != protocol.MusicDifficulties_Olivier ||
		live.MusicMasterId <= 0 ||
		live.Level <= 0 {
		return nil, http.StatusBadRequest, &ShopRejectedError{
			Reason:     "not_olivier",
			StatusCode: 400,
		}
	}

	nowMs := s.nowUTC().UnixMilli()
	var updates []protocol.IDataObjectUnion
	err := s.withTx(ctx, func(tx *gorm.DB) error {
		var existing struct {
			ProtocolObjectID     int64 `gorm:"column:protocol_object_id"`
			OlivierReleaseStatus int32 `gorm:"column:olivier_release_status"`
			StellaReleased       bool  `gorm:"column:stella_released"`
			VocalVersion         int32 `gorm:"column:vocal_version"`
		}
		rowErr := tx.WithContext(ctx).Raw(`
			SELECT protocol_object_id, olivier_release_status, stella_released, vocal_version
			FROM music_states WHERE user_id = ? AND music_master_id = ? LIMIT 1
		`, userID, live.MusicMasterId).Scan(&existing).Error
		if rowErr != nil {
			return rowErr
		}
		replayed := existing.OlivierReleaseStatus ==
			int32(protocol.OlivierReleaseStatuses_Released)
		if !replayed {
			highestLevel, err := resolveHighestPurchasableOlivierLevel(
				ctx,
				tx,
				md,
				userID,
			)
			if err != nil {
				return err
			}
			if int64(live.Level) > highestLevel {
				return &ShopRejectedError{Reason: "score_not_purchasable", StatusCode: 400}
			}
			res := tx.WithContext(ctx).Exec(`
				UPDATE asset_item_stacks SET quantity = quantity - ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND item_type = ? AND item_master_id = ? AND quantity >= ?
			`, musicScoreUnlockCost, nowMs, userID, itemTypeThing,
				musicScoreUnlockItemMasterID, musicScoreUnlockCost)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return &ShopRejectedError{Reason: "not_enough_thing", StatusCode: 400}
			}
		}

		protocolObjectID := existing.ProtocolObjectID
		if protocolObjectID <= 0 {
			var err error
			protocolObjectID, err = db.NextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
		}
		vocalVersion := existing.VocalVersion
		if vocalVersion <= 0 {
			vocalVersion = 1
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO music_states (
				user_id, music_master_id, protocol_object_id, unlocked,
				stella_released, olivier_release_status, vocal_version,
				updated_at, revision
			) VALUES (?, ?, ?, true, true, ?, ?, ?, 1)
			ON CONFLICT (user_id, music_master_id) DO UPDATE SET
				unlocked = true,
				stella_released = true,
				olivier_release_status = EXCLUDED.olivier_release_status,
				updated_at = EXCLUDED.updated_at,
				revision = music_states.revision + CASE WHEN music_states.protocol_object_id > 0 THEN 1 ELSE 0 END
		`, userID, live.MusicMasterId, protocolObjectID,
			int32(protocol.OlivierReleaseStatuses_Released), vocalVersion, nowMs).Error; err != nil {
			return err
		}

		var stock int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COALESCE(quantity, 0) FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id = ? LIMIT 1
		`, userID, itemTypeThing, musicScoreUnlockItemMasterID).Scan(&stock).Error; err != nil {
			return err
		}
		var stellaReleased bool
		var finalOlivier int32
		var finalVocal int32
		if err := tx.WithContext(ctx).Raw(`
			SELECT stella_released, olivier_release_status, vocal_version
			FROM music_states WHERE user_id = ? AND music_master_id = ? LIMIT 1
		`, userID, live.MusicMasterId).Row().Scan(
			&stellaReleased,
			&finalOlivier,
			&finalVocal,
		); err != nil {
			return err
		}
		updates = []protocol.IDataObjectUnion{
			{Key: 27, Value: &protocol.Item{
				Id:           musicScoreUnlockItemMasterID,
				ItemMasterId: musicScoreUnlockItemMasterID,
				Stock:        int32(stock),
			}},
			{Key: 25, Value: &protocol.Music{
				Id:                   protocolObjectID,
				MusicMasterId:        live.MusicMasterId,
				StellaReleased:       stellaReleased,
				VocalVersion:         finalVocal,
				OlivierReleaseStatus: protocol.OlivierReleaseStatuses(finalOlivier),
				IsPossession:         true,
			}},
		}
		return nil
	})
	if err != nil {
		var rejected *ShopRejectedError
		if errors.As(err, &rejected) {
			return nil, http.StatusBadRequest, err
		}
		return nil, http.StatusInternalServerError, err
	}
	return updates, http.StatusOK, nil
}

/////////////////// Olivier Purchase Eligibility ///////////////////

func resolveHighestPurchasableOlivierLevel(
	ctx context.Context,
	tx *gorm.DB,
	md *protocol.MasterDatabase,
	userID int64,
) (int64, error) {
	var clearedLiveIDs []int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT live_master_id FROM live_stage_states
		WHERE user_id = ? AND difficulty = ? AND clear_count > 0
	`, userID, int32(protocol.MusicDifficulties_Olivier)).Scan(&clearedLiveIDs).Error; err != nil {
		return 0, err
	}
	var eligibleMusicIDs []int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT music_master_id FROM music_states
		WHERE user_id = ? AND olivier_release_status >= ?
	`, userID, int32(protocol.OlivierReleaseStatuses_Purchasable)).Scan(&eligibleMusicIDs).Error; err != nil {
		return 0, err
	}
	clearedSet := make(map[int64]struct{}, len(clearedLiveIDs))
	for _, id := range clearedLiveIDs {
		clearedSet[id] = struct{}{}
	}
	eligibleSet := make(map[int64]struct{}, len(eligibleMusicIDs))
	for _, id := range eligibleMusicIDs {
		eligibleSet[id] = struct{}{}
	}
	var highest int64
	for _, live := range md.LiveMaster.All() {
		if live.Id <= 0 || live.Level <= 0 ||
			live.Difficulty != protocol.MusicDifficulties_Olivier {
			continue
		}
		_, cleared := clearedSet[live.Id]
		_, eligible := eligibleSet[live.MusicMasterId]
		if (cleared || eligible) && int64(live.Level) > highest {
			highest = int64(live.Level)
		}
	}
	var importedLevel int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(olivier_cleared_level, 0) FROM live_achievement_summaries
		WHERE user_id = ? LIMIT 1
	`, userID).Scan(&importedLevel).Error; err == nil {
		if importedLevel > 0 && importedLevel < 100 {
			importedLevel += 100
		}
		if importedLevel > highest {
			highest = importedLevel
		}
	}
	return highest, nil
}
