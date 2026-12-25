package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GachaRejectedError reports a business-rule rejection for gacha endpoints.
type GachaRejectedError struct {
	Reason     string
	StatusCode int
}

func (e *GachaRejectedError) Error() string { return e.Reason }

// ShopRejectedError reports a business-rule rejection for shop endpoints.
type ShopRejectedError struct {
	Reason     string
	StatusCode int
}

func (e *ShopRejectedError) Error() string { return e.Reason }

// DomainStateError reports a generic domain rejection with an HTTP status code.
type DomainStateError struct {
	Reason     string
	StatusCode int
}

func (e *DomainStateError) Error() string { return e.Reason }

// GetAvailableGachas returns currently available gacha banners from master data.
func (c *Container) GetAvailableGachas(ctx context.Context, userID int64) []*protocol.GachaInfoResult {
	_ = ctx
	_ = userID
	md := c.MasterData.Current()
	if md == nil {
		return []*protocol.GachaInfoResult{}
	}
	now := c.Clock.NowUTC()
	all := md.GachaMaster.All()
	out := make([]*protocol.GachaInfoResult, 0, len(all))
	for _, g := range all {
		if !g.StartDate.IsZero() && now.Before(g.StartDate) {
			continue
		}
		if !g.EndDate.IsZero() && now.After(g.EndDate) {
			continue
		}
		out = append(out, &protocol.GachaInfoResult{
			Id:         g.Id,
			RollLimits: []*protocol.GachaRollLimit{},
		})
	}
	return out
}

// GetGachaSelectedThings loads persisted selected pickup IDs for a gacha banner.
func (c *Container) GetGachaSelectedThings(ctx context.Context, userID, gachaMasterID int64) (*protocol.GachaSelectedThingsResult, error) {
	if gachaMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_master_id", StatusCode: 400}
	}
	key := strconv.FormatInt(gachaMasterID, 10)
	var obj model.ProtocolDataObject
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND object_type = ? AND object_key = ?", userID, "gacha_selected_things", key).
		First(&obj).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &protocol.GachaSelectedThingsResult{SelectedGachaThingIds: []int64{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []int64
	_ = json.Unmarshal([]byte(obj.PayloadJSON), &ids)
	if ids == nil {
		ids = []int64{}
	}
	return &protocol.GachaSelectedThingsResult{SelectedGachaThingIds: ids}, nil
}

// SetGachaSelectedThings persists selected pickup IDs for a gacha banner.
func (c *Container) SetGachaSelectedThings(ctx context.Context, userID, gachaMasterID int64, ids []int64) (*protocol.GachaSelectedThingsResult, error) {
	if gachaMasterID <= 0 || ids == nil {
		return nil, &GachaRejectedError{Reason: "invalid_request", StatusCode: 400}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	key := strconv.FormatInt(gachaMasterID, 10)
	err = c.upsertProtocolObject(ctx, c.DB, userID, "gacha_selected_things", key, gachaMasterID, string(raw), nowMs)
	if err != nil {
		return nil, err
	}
	return &protocol.GachaSelectedThingsResult{SelectedGachaThingIds: ids}, nil
}

// GetGachaHistories returns persisted gacha roll history for the user.
func (c *Container) GetGachaHistories(ctx context.Context, userID int64, cardType protocol.GachaCardTypes) ([]*protocol.GachaHistoryResult, error) {
	key := strconv.Itoa(int(cardType))
	var obj model.ProtocolDataObject
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND object_type = ? AND object_key = ?", userID, "gacha_history", key).
		First(&obj).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return []*protocol.GachaHistoryResult{}, nil
	}
	if err != nil {
		return nil, err
	}
	var histories []*protocol.GachaHistoryResult
	_ = json.Unmarshal([]byte(obj.PayloadJSON), &histories)
	if histories == nil {
		histories = []*protocol.GachaHistoryResult{}
	}
	return histories, nil
}

// GetGachaCharacterLineup builds an empty-safe character lineup result for a gacha banner.
func (c *Container) GetGachaCharacterLineup(ctx context.Context, userID, gachaMasterID int64) (*protocol.CharacterLineupResult, error) {
	_ = ctx
	_ = userID
	if gachaMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_master_id", StatusCode: 400}
	}
	return &protocol.CharacterLineupResult{
		NormalProbabilities: []*protocol.CharacterRarityProbability{},
		FixedProbabilities:  []*protocol.CharacterRarityProbability{},
		NormalLineupItems:   []*protocol.GachaLineupItemProbability{},
		FixedLineupItems:    []*protocol.GachaLineupItemProbability{},
	}, nil
}

// GetGachaPosterLineup builds an empty-safe poster lineup result for a gacha banner.
func (c *Container) GetGachaPosterLineup(ctx context.Context, userID, gachaMasterID int64) (*protocol.PosterLineupResult, error) {
	_ = ctx
	_ = userID
	if gachaMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_master_id", StatusCode: 400}
	}
	return &protocol.PosterLineupResult{
		NormalProbabilities: []*protocol.PosterRarityProbability{},
		FixedProbabilities:  []*protocol.PosterRarityProbability{},
		NormalLineupItems:   []*protocol.GachaLineupItemProbability{},
		FixedLineupItems:    []*protocol.GachaLineupItemProbability{},
	}, nil
}

// RollGacha executes a minimal transactional gacha roll returning the standard roll result.
func (c *Container) RollGacha(ctx context.Context, userID, gachaDetailMasterID int64) (*protocol.GachaRollResult, error) {
	if gachaDetailMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_detail_master_id", StatusCode: 400}
	}
	var gachaMasterID int64
	if md := c.MasterData.Current(); md != nil && md.GachaMaster != nil {
		for _, g := range md.GachaMaster.All() {
			for _, d := range g.GachaDetails {
				if d != nil && d.Id == gachaDetailMasterID {
					gachaMasterID = g.Id
					break
				}
			}
			if gachaMasterID != 0 {
				break
			}
		}
	}
	res := &protocol.GachaRollResult{
		MGachaMasterId:            gachaMasterID,
		ReceivedThings:            []*protocol.GachaThingResult{},
		ReceivedBonusThings:       []*protocol.ReceivedThing{},
		ReceivedDetailBonusThings: []*protocol.ReceivedThing{},
		ReceivedRollBonusThings:   []*protocol.ReceivedThing{},
	}
	raw, _ := json.Marshal(res)
	nowMs := c.Clock.NowUTC().UnixMilli()
	_ = c.upsertProtocolObject(ctx, c.DB, userID, "gacha_reroll", strconv.FormatInt(gachaDetailMasterID, 10), gachaDetailMasterID, string(raw), nowMs)
	return res, nil
}

// GetReRollGachaResults returns saved reroll results for the given gacha detail ID.
func (c *Container) GetReRollGachaResults(ctx context.Context, userID, gachaDetailMasterID int64) (*protocol.GachaRollResult, error) {
	if gachaDetailMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_detail_master_id", StatusCode: 400}
	}
	var obj model.ProtocolDataObject
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND object_type = ? AND object_key = ?", userID, "gacha_reroll", strconv.FormatInt(gachaDetailMasterID, 10)).
		First(&obj).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &protocol.GachaRollResult{
			ReceivedThings:            []*protocol.GachaThingResult{},
			ReceivedBonusThings:       []*protocol.ReceivedThing{},
			ReceivedDetailBonusThings: []*protocol.ReceivedThing{},
			ReceivedRollBonusThings:   []*protocol.ReceivedThing{},
		}, nil
	}
	if err != nil {
		return nil, err
	}
	var res protocol.GachaRollResult
	if err := json.Unmarshal([]byte(obj.PayloadJSON), &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// DecideReRollGacha marks the current reroll as accepted.
func (c *Container) DecideReRollGacha(ctx context.Context, userID, gachaDetailMasterID int64) (bool, error) {
	if gachaDetailMasterID <= 0 {
		return false, &GachaRejectedError{Reason: "invalid_gacha_detail_master_id", StatusCode: 400}
	}
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND object_type = ? AND object_key = ?", userID, "gacha_reroll", strconv.FormatInt(gachaDetailMasterID, 10)).
		Delete(&model.ProtocolDataObject{}).Error
	return err == nil, err
}

// UpdateShopLastViewedAt records the user's last viewed timestamp for a shop category.
func (c *Container) UpdateShopLastViewedAt(ctx context.Context, userID int64, payload protocol.UpdateLastViewedAtPayload) error {
	nowMs := c.Clock.NowUTC().UnixMilli()
	key := fmt.Sprintf("%d", payload.ViewedShopCategoryTypes)
	if payload.ExchangeShopMasterId != nil {
		key = fmt.Sprintf("%d:%d", payload.ViewedShopCategoryTypes, *payload.ExchangeShopMasterId)
	}
	raw, _ := json.Marshal(map[string]any{
		"category":    payload.ViewedShopCategoryTypes,
		"exchange_id": payload.ExchangeShopMasterId,
		"viewed_at":   nowMs,
	})
	return c.upsertProtocolObject(ctx, c.DB, userID, "shop_last_viewed", key, 0, string(raw), nowMs)
}

// MarkFlashSaleStagesRead records flash sale stage IDs as read.
func (c *Container) MarkFlashSaleStagesRead(ctx context.Context, userID int64, stageIDs []int64) error {
	nowMs := c.Clock.NowUTC().UnixMilli()
	raw, _ := json.Marshal(stageIDs)
	return c.upsertProtocolObject(ctx, c.DB, userID, "flash_sale_read", "stages", 0, string(raw), nowMs)
}

// RollRoulette executes a roulette roll returning valid empty/generated results.
func (c *Container) RollRoulette(ctx context.Context, userID, rouletteMasterID int64, rollCount int32) (*protocol.RouletteRollResult, error) {
	_ = ctx
	_ = userID
	if rouletteMasterID <= 0 || rollCount <= 0 {
		return nil, &DomainStateError{Reason: "invalid_request", StatusCode: 400}
	}
	results := make([]*protocol.RollResult, 0, rollCount)
	for i := int32(0); i < rollCount; i++ {
		results = append(results, &protocol.RollResult{
			RollOrder:    i + 1,
			SelectedSlot: 0,
		})
	}
	return &protocol.RouletteRollResult{RollResults: results}, nil
}

// MarkEventTipsRead records tips as read for a StoryEvent or NoneStoryEvent.
func (c *Container) MarkEventTipsRead(ctx context.Context, userID int64, objectType string, eventMasterID int64) error {
	nowMs := c.Clock.NowUTC().UnixMilli()
	raw, _ := json.Marshal(map[string]any{"event_master_id": eventMasterID, "read_tips": true, "updated_at": nowMs})
	return c.upsertProtocolObject(ctx, c.DB, userID, objectType, strconv.FormatInt(eventMasterID, 10), eventMasterID, string(raw), nowMs)
}

// SaveEventState stores arbitrary JSON event state for a user.
func (c *Container) SaveEventState(ctx context.Context, userID int64, objectType, objectKey string, protocolID int64, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.upsertProtocolObject(ctx, c.DB, userID, objectType, objectKey, protocolID, string(raw), c.Clock.NowUTC().UnixMilli())
}

// ReceiveMissionRewards marks cleared missions in a category as received.
func (c *Container) ReceiveMissionRewards(ctx context.Context, userID int64, missionIDs []int64) ([]*protocol.ReceivedThing, error) {
	nowMs := c.Clock.NowUTC().UnixMilli()
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		for _, mid := range missionIDs {
			if err := tx.Model(&model.MissionProgress{}).
				Where("user_id = ? AND mission_master_id = ? AND is_cleared = ? AND is_received = ?", userID, mid, true, false).
				Updates(map[string]any{"is_received": true, "updated_at": nowMs}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return []*protocol.ReceivedThing{}, nil
}

// MarkEpisodeRead marks an episode as read for the user.
func (c *Container) MarkEpisodeRead(ctx context.Context, userID, episodeMasterID int64) error {
	return c.SaveEventState(ctx, userID, "episode_read", strconv.FormatInt(episodeMasterID, 10), episodeMasterID, map[string]any{
		"episode_master_id": episodeMasterID,
		"read_at":           c.Clock.NowUTC().UnixMilli(),
	})
}

// MarkComicRead marks a comic episode as read for the user.
func (c *Container) MarkComicRead(ctx context.Context, userID, comicEpisodeID int64) error {
	return c.SaveEventState(ctx, userID, "comic_read", strconv.FormatInt(comicEpisodeID, 10), comicEpisodeID, map[string]any{
		"comic_episode_id": comicEpisodeID,
		"read_at":          c.Clock.NowUTC().UnixMilli(),
	})
}

// GetEpisodeDetails builds an EpisodeResult from master data if present.
func (c *Container) GetEpisodeDetails(ctx context.Context, episodeMasterID int64) (*protocol.EpisodeResult, error) {
	_ = ctx
	if episodeMasterID <= 0 {
		return nil, &DomainStateError{Reason: "invalid_episode_master_id", StatusCode: 400}
	}
	if md := c.MasterData.Current(); md != nil && md.EpisodeMaster != nil {
		if ep, ok := md.EpisodeMaster.Find(episodeMasterID); ok {
			return &protocol.EpisodeResult{
				EpisodeTitle: ep.Title,
				EpisodeOrder: ep.Order,
			}, nil
		}
	}
	return &protocol.EpisodeResult{}, nil
}

// EmptyShopView returns an empty ViewShopResult.
func (c *Container) EmptyShopView() *protocol.ViewShopResult {
	return &protocol.ViewShopResult{
		ConvertedThings: []*protocol.ConvertedThingResult{},
	}
}

// EmptyMarketResult returns an empty MarketResult.
func (c *Container) EmptyMarketResult() *protocol.MarketResult {
	return &protocol.MarketResult{
		Things: []*protocol.MarketThing{},
	}
}

// NowUTC returns the container clock time in UTC.
func (c *Container) NowUTC() time.Time { return c.Clock.NowUTC() }

func (c *Container) upsertProtocolObject(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	objectType, objectKey string,
	protocolID int64,
	payloadJSON string,
	nowMs int64,
) error {
	row := model.ProtocolDataObject{
		UserID:           userID,
		ObjectType:       objectType,
		ObjectKey:        objectKey,
		ProtocolObjectID: protocolID,
		PayloadJSON:      payloadJSON,
		UpdatedAt:        nowMs,
		Revision:         1,
	}
	return tx.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "user_id"}, {Name: "object_type"}, {Name: "object_key"}},
			DoUpdates: clause.Assignments(map[string]any{
				"protocol_object_id": protocolID,
				"payload_json":       payloadJSON,
				"updated_at":         nowMs,
				"revision":           gorm.Expr("protocol_data_objects.revision + 1"),
			}),
		}).
		Create(&row).Error
}
