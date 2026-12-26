package service

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	gachaPickupGuaranteeRollCount = int64(200)
	rouletteMaxRollCount          = int32(1000)
	shopTypeJewel                 = int32(1)
	itemTypeThing                 = int32(protocol.ThingTypes_Item)
	musicScoreUnlockItemMasterID  = int64(130001)
	musicScoreUnlockCost          = int64(1)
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

type gachaStateRecord struct {
	UserID        int64   `gorm:"column:user_id;primaryKey"`
	GachaMasterID int64   `gorm:"column:gacha_master_id;primaryKey"`
	DrawCount     int64   `gorm:"column:draw_count;not null"`
	LastDrawAt    *int64  `gorm:"column:last_draw_at"`
	StateJSON     *string `gorm:"column:state_json;type:jsonb"`
	UpdatedAt     int64   `gorm:"column:updated_at;not null"`
	Revision      int64   `gorm:"column:revision;not null"`
}

func (gachaStateRecord) TableName() string { return "gacha_states" }

type gachaDetailRollStateRecord struct {
	UserID              int64   `gorm:"column:user_id;primaryKey"`
	GachaDetailMasterID int64   `gorm:"column:gacha_detail_master_id;primaryKey"`
	DailyPeriodKey      *string `gorm:"column:daily_period_key"`
	DailyRollCount      int64   `gorm:"column:daily_roll_count;not null"`
	OverallRollCount    int64   `gorm:"column:overall_roll_count;not null"`
	LastRolledAt        *int64  `gorm:"column:last_rolled_at"`
	UpdatedAt           int64   `gorm:"column:updated_at;not null"`
	Revision            int64   `gorm:"column:revision;not null"`
}

func (gachaDetailRollStateRecord) TableName() string { return "gacha_detail_roll_states" }

type gachaDrawRecord struct {
	ID                  int64   `gorm:"column:id;primaryKey;autoIncrement"`
	OperationID         string  `gorm:"column:operation_id;not null"`
	UserID              int64   `gorm:"column:user_id;not null"`
	GachaMasterID       int64   `gorm:"column:gacha_master_id;not null"`
	GachaDetailMasterID int64   `gorm:"column:gacha_detail_master_id"`
	DrawCount           int64   `gorm:"column:draw_count;not null"`
	PaidCurrencyUsed    int64   `gorm:"column:paid_currency_used;not null"`
	FreeCurrencyUsed    int64   `gorm:"column:free_currency_used;not null"`
	TicketMasterID      *int64  `gorm:"column:ticket_master_id"`
	TicketCount         int64   `gorm:"column:ticket_count;not null"`
	CreatedAt           int64   `gorm:"column:created_at;not null"`
	RequestJSON         *string `gorm:"column:request_json;type:jsonb"`
	ResultJSON          *string `gorm:"column:result_json;type:jsonb"`
}

func (gachaDrawRecord) TableName() string { return "gacha_draws" }

type gachaDrawResultRecord struct {
	ID                    int64  `gorm:"column:id;primaryKey;autoIncrement"`
	DrawID                int64  `gorm:"column:draw_id;not null"`
	Sequence              int32  `gorm:"column:sequence;not null"`
	ResultType            int32  `gorm:"column:result_type;not null"`
	ResultMasterID        int64  `gorm:"column:result_master_id;not null"`
	Rarity                *int32 `gorm:"column:rarity"`
	ConvertedResourceType *int32 `gorm:"column:converted_resource_type"`
	ConvertedResourceID   *int64 `gorm:"column:converted_resource_id"`
	ConvertedQuantity     *int64 `gorm:"column:converted_quantity"`
	IsGuaranteed          bool   `gorm:"column:is_guaranteed;not null"`
}

func (gachaDrawResultRecord) TableName() string { return "gacha_draw_results" }

type gachaRerollSessionRecord struct {
	UserID              int64  `gorm:"column:user_id;primaryKey"`
	GachaMasterID       int64  `gorm:"column:gacha_master_id;primaryKey"`
	GachaDetailMasterID int64  `gorm:"column:gacha_detail_master_id;not null"`
	RerollCount         int64  `gorm:"column:reroll_count;not null"`
	IsDecided           bool   `gorm:"column:is_decided;not null"`
	InitialOperationID  string `gorm:"column:initial_operation_id;not null"`
	TicketMasterID      *int64 `gorm:"column:ticket_master_id"`
	TicketQuantity      int64  `gorm:"column:ticket_quantity;not null"`
	CurrentResultJSON   string `gorm:"column:current_result_json;type:jsonb;not null"`
	CreatedAt           int64  `gorm:"column:created_at;not null"`
	UpdatedAt           int64  `gorm:"column:updated_at;not null"`
	DecidedAt           *int64 `gorm:"column:decided_at"`
	Revision            int64  `gorm:"column:revision;not null"`
}

func (gachaRerollSessionRecord) TableName() string { return "gacha_reroll_sessions" }

type gachaRerollCandidateRecord struct {
	UserID         int64  `gorm:"column:user_id"`
	GachaMasterID  int64  `gorm:"column:gacha_master_id"`
	Sequence       int32  `gorm:"column:sequence"`
	ResultType     int32  `gorm:"column:result_type"`
	ResultMasterID int64  `gorm:"column:result_master_id"`
	Quantity       int64  `gorm:"column:quantity"`
	Rarity         *int32 `gorm:"column:rarity"`
	IsGuaranteed   bool   `gorm:"column:is_guaranteed"`
}

func (gachaRerollCandidateRecord) TableName() string { return "gacha_reroll_candidates" }

type shopPurchaseLimitRecord struct {
	UserID                        int64  `gorm:"column:user_id;primaryKey"`
	ShopType                      int32  `gorm:"column:shop_type;primaryKey"`
	ProductMasterID               int64  `gorm:"column:product_master_id;primaryKey"`
	PeriodKey                     string `gorm:"column:period_key;primaryKey"`
	PurchaseCount                 int32  `gorm:"column:purchase_count;not null"`
	LimitCount                    *int32 `gorm:"column:limit_count"`
	ProtocolObjectID              int64  `gorm:"column:protocol_object_id;not null"`
	ImportedReplaceType           *int32 `gorm:"column:imported_replace_type"`
	ImportedSpecifiedNumberOfDays *int32 `gorm:"column:imported_specified_number_of_days_limit"`
	ImportedUntil                 *int64 `gorm:"column:imported_until"`
	UpdatedAt                     int64  `gorm:"column:updated_at;not null"`
}

func (shopPurchaseLimitRecord) TableName() string { return "shop_purchase_limits" }

type shopPurchaseRecord struct {
	ID                int64   `gorm:"column:id;primaryKey;autoIncrement"`
	OperationID       string  `gorm:"column:operation_id;not null"`
	UserID            int64   `gorm:"column:user_id;not null"`
	ShopType          int32   `gorm:"column:shop_type;not null"`
	ProductMasterID   int64   `gorm:"column:product_master_id;not null"`
	Quantity          int32   `gorm:"column:quantity;not null"`
	PriceResourceType *int32  `gorm:"column:price_resource_type"`
	PriceResourceID   *int64  `gorm:"column:price_resource_id"`
	PriceAmount       *int32  `gorm:"column:price_amount"`
	PurchasedAt       int64   `gorm:"column:purchased_at;not null"`
	MetadataJSON      *string `gorm:"column:metadata_json"`
}

func (shopPurchaseRecord) TableName() string { return "shop_purchases" }

type userJewelShopStateRecord struct {
	UserID                int64  `gorm:"column:user_id;primaryKey"`
	JewelShopItemMasterID int64  `gorm:"column:jewel_shop_item_master_id;primaryKey"`
	ProtocolObjectID      int64  `gorm:"column:protocol_object_id;not null"`
	CurrentPeriodKey      string `gorm:"column:current_period_key;not null"`
	PurchaseCount         int32  `gorm:"column:purchase_count;not null"`
	TotalPurchaseCount    int32  `gorm:"column:total_purchase_count;not null"`
	RepurchaseAt          *int64 `gorm:"column:repurchase_at"`
	FirstPurchasedAt      *int64 `gorm:"column:first_purchased_at"`
	LastPurchasedAt       *int64 `gorm:"column:last_purchased_at"`
	UpdatedAt             int64  `gorm:"column:updated_at;not null"`
	Revision              int64  `gorm:"column:revision;not null"`
}

func (userJewelShopStateRecord) TableName() string { return "user_jewel_shop_states" }

type flashSaleStageStateRecord struct {
	UserID                 int64  `gorm:"column:user_id;primaryKey"`
	FlashSaleStageMasterID int64  `gorm:"column:flash_sale_stage_master_id;primaryKey"`
	IsCompleted            bool   `gorm:"column:is_completed;not null"`
	ReadAt                 *int64 `gorm:"column:read_at"`
	Revision               int64  `gorm:"column:revision;not null"`
	ProtocolObjectID       int64  `gorm:"column:protocol_object_id;not null"`
	IsDefault              bool   `gorm:"column:is_default;not null"`
}

func (flashSaleStageStateRecord) TableName() string { return "user_flash_sale_stage_states" }

type userRouletteStateRecord struct {
	UserID           int64 `gorm:"column:user_id;primaryKey"`
	RouletteMasterID int64 `gorm:"column:roulette_master_id;primaryKey"`
	RollCount        int64 `gorm:"column:roll_count;not null"`
	UpdatedAt        int64 `gorm:"column:updated_at;not null"`
	Revision         int64 `gorm:"column:revision;not null"`
}

func (userRouletteStateRecord) TableName() string { return "user_roulette_states" }

type userMarketStateRecord struct {
	UserID           int64 `gorm:"column:user_id;primaryKey"`
	ProtocolObjectID int64 `gorm:"column:protocol_object_id;not null"`
	Generation       int64 `gorm:"column:generation;not null"`
	LastRefreshedAt  int64 `gorm:"column:last_refreshed_at;not null"`
	RefreshTimes     int32 `gorm:"column:refresh_times;not null"`
	UpdatedAt        int64 `gorm:"column:updated_at;not null"`
	Revision         int64 `gorm:"column:revision;not null"`
}

func (userMarketStateRecord) TableName() string { return "user_markets" }

type userMarketSlotRecord struct {
	UserID                   int64  `gorm:"column:user_id;primaryKey"`
	Generation               int64  `gorm:"column:generation;primaryKey"`
	FrameNumber              int64  `gorm:"column:frame_number;primaryKey"`
	MarketFrameThingMasterID int64  `gorm:"column:market_frame_thing_master_id;not null"`
	HasPurchased             bool   `gorm:"column:has_purchased;not null"`
	DiscountPercent          *int32 `gorm:"column:discount_percent"`
	CreatedAt                int64  `gorm:"column:created_at;not null"`
	UpdatedAt                int64  `gorm:"column:updated_at;not null"`
	Revision                 int64  `gorm:"column:revision;not null"`
}

func (userMarketSlotRecord) TableName() string { return "user_market_slots" }

type gachaShopItemStackRecord struct {
	UserID       int64 `gorm:"column:user_id;primaryKey"`
	ItemType     int32 `gorm:"column:item_type;primaryKey"`
	ItemMasterID int64 `gorm:"column:item_master_id;primaryKey"`
	Quantity     int64 `gorm:"column:quantity;not null"`
	UpdatedAt    int64 `gorm:"column:updated_at;not null"`
	Revision     int64 `gorm:"column:revision;not null"`
}

func (gachaShopItemStackRecord) TableName() string { return "asset_item_stacks" }

type gachaShopPosterInstanceRecord struct {
	ID                int64 `gorm:"column:id;primaryKey"`
	PosterMasterID    int64 `gorm:"column:poster_master_id"`
	BreakthroughPhase int32 `gorm:"column:breakthrough_phase"`
}

func (gachaShopPosterInstanceRecord) TableName() string { return "poster_instances" }

type gachaCandidate struct {
	GachaThingID  int64
	ThingMasterID int64
	Type          protocol.ThingTypes
	Quantity      int32
	Rarity        int
	PickupOrder   *int32
	IsFes         bool
}

type gachaDrawCandidate struct {
	Candidate    gachaCandidate
	IsGuaranteed bool
}

type gachaCandidateProbability struct {
	Candidate   gachaCandidate
	Probability float64
}

type gachaCatalog struct {
	Master          *protocol.GachaMaster
	Candidates      []gachaCandidate
	FixedFlags      protocol.GachaEmissionFlags
	ExcludedFixed   map[int64]struct{}
	PickupSelection *protocol.PickupSelectionGachaMaster
	SelectedThings  map[int64]struct{}
}

type gachaShopThingGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int64
	LineupID int64
}

type gachaRewardPlan struct {
	MasterBonuses []gachaShopThingGrant
	DetailBonuses []gachaShopThingGrant
	RollBonuses   []gachaShopThingGrant
}

type gachaCost struct {
	PaidUsed       int64
	FreeUsed       int64
	TicketMasterID *int64
	TicketCount    int64
}

type shopPurchasePeriod struct {
	PeriodKey    string
	RepurchaseAt *int64
}

type shopPurchaseDefinition struct {
	Master        *protocol.JewelShopItemMaster
	PurchaseType  protocol.ShopPurchaseTypes
	PurchaseValue int64
	PurchaseLimit int64
	ReplaceType   protocol.ShopReplaceTypes
	Lineup        []gachaShopThingGrant
	GivePaidJewel int64
}

func (c *Container) gachaShopNowUTC() time.Time {
	if c.Clock != nil {
		return c.Clock.NowUTC()
	}
	return time.Now().UTC()
}

// GetAvailableGachas returns currently available gacha banners from master data.
func (c *Container) GetAvailableGachas(ctx context.Context, userID int64) []*protocol.GachaInfoResult {
	md := c.MasterData.Current()
	if md == nil || md.GachaMaster == nil {
		return []*protocol.GachaInfoResult{}
	}
	now := c.gachaShopNowUTC()
	nowMs := now.UnixMilli()
	periodKey := gachaDailyPeriodKey(now)
	activeMasters := make(map[int64]*protocol.GachaMaster)
	all := md.GachaMaster.All()
	for i := range all {
		master := &all[i]
		if master.Id > 0 && gachaMasterDateActive(master, now) {
			activeMasters[master.Id] = master
		}
	}

	groupedIDs, currentStepIDs := c.gachaCurrentStepMasters(ctx, userID, md, activeMasters)
	out := make([]*protocol.GachaInfoResult, 0, len(activeMasters))
	ids := make([]int64, 0, len(activeMasters))
	for id := range activeMasters {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		master := activeMasters[id]
		if groupedIDs[id] && !currentStepIDs[id] {
			continue
		}
		available, err := c.gachaMasterAvailable(ctx, userID, md, master, nowMs)
		if err != nil || !available {
			continue
		}
		rollLimits := make([]*protocol.GachaRollLimit, 0)
		for _, detail := range master.GachaDetails {
			if detail == nil || detail.Id <= 0 ||
				(detail.DailyRollLimit == nil || *detail.DailyRollLimit <= 0) &&
					(detail.OverallRollLimit == nil || *detail.OverallRollLimit <= 0) {
				continue
			}
			left := int32(math.MaxInt32)
			if detail.DailyRollLimit != nil && *detail.DailyRollLimit > 0 {
				daily, err := c.gachaDailyRollCount(ctx, userID, detail.Id, periodKey)
				if err == nil {
					left = minInt32(left, clampInt32(int64(*detail.DailyRollLimit)-daily))
				}
			}
			if detail.OverallRollLimit != nil && *detail.OverallRollLimit > 0 {
				overall, err := c.gachaOverallRollCount(ctx, userID, detail.Id)
				if err == nil {
					left = minInt32(left, clampInt32(int64(*detail.OverallRollLimit)-overall))
				}
			}
			rollLimits = append(rollLimits, &protocol.GachaRollLimit{
				GachaDetailMasterId: detail.Id,
				RollLeft:            left,
			})
		}
		sort.Slice(rollLimits, func(i, j int) bool {
			return rollLimits[i].GachaDetailMasterId < rollLimits[j].GachaDetailMasterId
		})
		normalFlags := gachaNormalEmissionFlags(master, md)
		fixedFlags := gachaFixedEmissionFlags(md, master, normalFlags)
		out = append(out, &protocol.GachaInfoResult{
			Id:                  master.Id,
			RollLimits:          rollLimits,
			NormalEmissionFlags: normalFlags,
			FixedEmissionFlags:  fixedFlags,
		})
	}
	return out
}

// GetGachaSelectedThings loads persisted selected pickup IDs for a gacha banner.
func (c *Container) GetGachaSelectedThings(ctx context.Context, userID, gachaMasterID int64) (*protocol.GachaSelectedThingsResult, error) {
	md := c.MasterData.Current()
	master, config, err := gachaRequirePickupSelection(md, gachaMasterID)
	if err != nil {
		return nil, err
	}
	available, err := c.gachaMasterAvailable(ctx, userID, md, master, c.gachaShopNowUTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	if !available {
		return nil, &GachaRejectedError{Reason: "gacha_not_available", StatusCode: 400}
	}
	_ = config
	raw, err := c.gachaStateJSON(ctx, userID, gachaMasterID)
	if err != nil {
		return nil, err
	}
	ids := gachaSelectedThingIDs(raw)
	if len(ids) == 0 {
		legacy, err := c.readLegacySelectedThings(ctx, userID, gachaMasterID)
		if err == nil && len(legacy) > 0 {
			ids = legacy
		}
	}
	if ids == nil {
		ids = []int64{}
	}
	return &protocol.GachaSelectedThingsResult{SelectedGachaThingIds: ids}, nil
}

// SetGachaSelectedThings persists selected pickup IDs for a gacha banner.
func (c *Container) SetGachaSelectedThings(ctx context.Context, userID, gachaMasterID int64, ids []int64) (*protocol.GachaSelectedThingsResult, error) {
	if ids == nil {
		return nil, &GachaRejectedError{Reason: "selected_things_missing", StatusCode: 400}
	}
	md := c.MasterData.Current()
	master, config, err := gachaRequirePickupSelection(md, gachaMasterID)
	if err != nil {
		return nil, err
	}
	if config.MaxSelectCount <= 0 {
		return nil, &GachaRejectedError{Reason: "pickup_selection_config_invalid", StatusCode: 400}
	}
	if len(ids) != int(config.MaxSelectCount) {
		return nil, &GachaRejectedError{Reason: "selected_thing_count_invalid", StatusCode: 400}
	}
	selectable := make(map[int64]struct{})
	for _, thing := range master.Things {
		if thing != nil && thing.Id > 0 && thing.IsSelectable {
			selectable[thing.Id] = struct{}{}
		}
	}
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, &GachaRejectedError{Reason: "selected_thing_id_invalid", StatusCode: 400}
		}
		if _, ok := seen[id]; ok {
			return nil, &GachaRejectedError{Reason: "selected_thing_duplicate", StatusCode: 400}
		}
		if _, ok := selectable[id]; !ok {
			return nil, &GachaRejectedError{Reason: "selected_thing_not_selectable", StatusCode: 400}
		}
		seen[id] = struct{}{}
	}

	nowMs := c.gachaShopNowUTC().UnixMilli()
	err = c.WithTx(ctx, func(tx *gorm.DB) error {
		row, err := c.ensureGachaStateForUpdate(ctx, tx, userID, gachaMasterID, nowMs)
		if err != nil {
			return err
		}
		state := gachaStateMap(row.StateJSON)
		state["selectedGachaThingIds"] = ids
		raw, err := json.Marshal(state)
		if err != nil {
			return err
		}
		rawText := string(raw)
		return tx.WithContext(ctx).Model(&gachaStateRecord{}).
			Where("user_id = ? AND gacha_master_id = ?", userID, gachaMasterID).
			Updates(map[string]any{
				"state_json": rawText,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error
	})
	if err != nil {
		return nil, err
	}
	return &protocol.GachaSelectedThingsResult{SelectedGachaThingIds: append([]int64(nil), ids...)}, nil
}

// GetGachaHistories returns persisted gacha roll history for the user.
func (c *Container) GetGachaHistories(ctx context.Context, userID int64, cardType protocol.GachaCardTypes) ([]*protocol.GachaHistoryResult, error) {
	if cardType != protocol.GachaCardTypes_Character && cardType != protocol.GachaCardTypes_Poster {
		return nil, &GachaRejectedError{Reason: "invalid_card_type", StatusCode: 400}
	}
	md := c.MasterData.Current()
	if md == nil || md.GachaMaster == nil {
		return []*protocol.GachaHistoryResult{}, nil
	}
	masterIDs := make([]int64, 0)
	for _, master := range md.GachaMaster.All() {
		if master.Id > 0 && master.CardType == cardType {
			masterIDs = append(masterIDs, master.Id)
		}
	}
	if len(masterIDs) == 0 {
		return []*protocol.GachaHistoryResult{}, nil
	}
	type historyRow struct {
		MasterID  int64 `gorm:"column:master_id"`
		CreatedAt int64 `gorm:"column:created_at"`
	}
	var rows []historyRow
	err := c.DB.WithContext(ctx).
		Table("gacha_draw_results AS result").
		Select("result.result_master_id AS master_id, draw.created_at AS created_at").
		Joins("JOIN gacha_draws AS draw ON draw.id = result.draw_id").
		Where("draw.user_id = ? AND draw.gacha_master_id IN ?", userID, masterIDs).
		Order("draw.created_at DESC, result.sequence DESC").
		Limit(200).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]*protocol.GachaHistoryResult, 0, len(rows))
	for _, row := range rows {
		out = append(out, &protocol.GachaHistoryResult{
			MasterId:  row.MasterID,
			CreatedAt: time.UnixMilli(row.CreatedAt).UTC(),
		})
	}
	return out, nil
}

// GetGachaCharacterLineup builds the real probability lineup for a gacha banner.
func (c *Container) GetGachaCharacterLineup(ctx context.Context, userID, gachaMasterID int64) (*protocol.CharacterLineupResult, error) {
	catalog, err := c.requireGachaCatalog(ctx, userID, gachaMasterID)
	if err != nil {
		return nil, err
	}
	hasCharacter := false
	for _, candidate := range catalog.Candidates {
		if candidate.Type == protocol.ThingTypes_Character {
			hasCharacter = true
			break
		}
	}
	if !hasCharacter {
		return nil, &GachaRejectedError{Reason: "character_lineup_missing", StatusCode: 400}
	}
	normal, err := gachaCreateProbabilityDistribution(catalog, false)
	if err != nil {
		return nil, err
	}
	fixed, err := gachaCreateProbabilityDistribution(catalog, true)
	if err != nil {
		return nil, err
	}
	normal = filterGachaDistributionByType(normal, protocol.ThingTypes_Character)
	fixed = filterGachaDistributionByType(fixed, protocol.ThingTypes_Character)
	return &protocol.CharacterLineupResult{
		NormalProbabilities: gachaCharacterRarityProbabilities(normal),
		FixedProbabilities:  gachaCharacterRarityProbabilities(fixed),
		NormalLineupItems:   gachaLineupItemProbabilities(normal),
		FixedLineupItems:    gachaLineupItemProbabilities(fixed),
	}, nil
}

// GetGachaPosterLineup builds the real probability lineup for a gacha banner.
func (c *Container) GetGachaPosterLineup(ctx context.Context, userID, gachaMasterID int64) (*protocol.PosterLineupResult, error) {
	catalog, err := c.requireGachaCatalog(ctx, userID, gachaMasterID)
	if err != nil {
		return nil, err
	}
	hasPoster := false
	for _, candidate := range catalog.Candidates {
		if candidate.Type == protocol.ThingTypes_Poster {
			hasPoster = true
			break
		}
	}
	if !hasPoster {
		return nil, &GachaRejectedError{Reason: "poster_lineup_missing", StatusCode: 400}
	}
	normal, err := gachaCreateProbabilityDistribution(catalog, false)
	if err != nil {
		return nil, err
	}
	fixed, err := gachaCreateProbabilityDistribution(catalog, true)
	if err != nil {
		return nil, err
	}
	normal = filterGachaDistributionByType(normal, protocol.ThingTypes_Poster)
	fixed = filterGachaDistributionByType(fixed, protocol.ThingTypes_Poster)
	return &protocol.PosterLineupResult{
		NormalProbabilities: gachaPosterRarityProbabilities(normal),
		FixedProbabilities:  gachaPosterRarityProbabilities(fixed),
		NormalLineupItems:   gachaLineupItemProbabilities(normal),
		FixedLineupItems:    gachaLineupItemProbabilities(fixed),
	}, nil
}

// RollGacha executes a transactional MasterMemory-driven gacha roll.
func (c *Container) RollGacha(ctx context.Context, userID, gachaDetailMasterID int64) (*protocol.GachaRollResult, error) {
	if userID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_user_id", StatusCode: 400}
	}
	if gachaDetailMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_detail", StatusCode: 400}
	}
	md := c.MasterData.Current()
	master, detail, ok := findGachaDetail(md, gachaDetailMasterID)
	if !ok {
		return nil, &GachaRejectedError{Reason: "gacha_detail_not_found", StatusCode: 400}
	}
	if master.GachaType == protocol.GachaTypes_ReRoll {
		return c.rollGachaReroll(ctx, userID, md, master, detail)
	}
	catalog, err := c.requireGachaCatalog(ctx, userID, master.Id)
	if err != nil {
		return nil, err
	}
	prizeCount := detail.PrizeCount
	if prizeCount <= 0 || len(catalog.Candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_lineup", StatusCode: 400}
	}

	nowTime := c.gachaShopNowUTC()
	nowMs := nowTime.UnixMilli()
	periodKey := gachaDailyPeriodKey(nowTime)
	var result *protocol.GachaRollResult
	err = c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := c.validateGachaRollLimits(ctx, tx, userID, detail, periodKey); err != nil {
			return err
		}
		cost, err := c.consumeGachaCost(ctx, tx, userID, detail, nowMs)
		if err != nil {
			return err
		}
		state, err := c.ensureGachaStateForUpdate(ctx, tx, userID, master.Id, nowMs)
		if err != nil {
			return err
		}
		currentRollCount := state.DrawCount
		drawn, err := gachaDrawCandidates(catalog, detail, currentRollCount)
		if err != nil {
			return err
		}
		rewardPlan := gachaResolveRewardPlan(master, detail, currentRollCount, prizeCount)
		results, err := c.grantGachaCandidates(ctx, tx, userID, md, catalog, drawn, nowMs)
		if err != nil {
			return err
		}
		if err := c.grantGachaRewardPlan(ctx, tx, userID, md, rewardPlan, nowMs); err != nil {
			return err
		}
		newRollCount, err := c.writeGachaStateAfterDraw(ctx, tx, userID, master.Id, state, prizeCount, nowMs)
		if err != nil {
			return err
		}
		if err := c.incrementGachaDetailUsage(ctx, tx, userID, detail.Id, periodKey, nowMs); err != nil {
			return err
		}
		result = gachaBuildRollResult(gachaDetailMasterID, results, rewardPlan)
		operationID := fmt.Sprintf("gacha:%d:%s", userID, randomHex(16))
		if err := c.insertGachaDraw(ctx, tx, operationID, userID, master.Id, gachaDetailMasterID, prizeCount, cost, drawn, result, nowMs); err != nil {
			return err
		}
		_ = newRollCount
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// GetReRollGachaResults returns saved reroll results for the given gacha detail ID.
func (c *Container) GetReRollGachaResults(ctx context.Context, userID, gachaDetailMasterID int64) (*protocol.GachaRollResult, error) {
	if gachaDetailMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_detail", StatusCode: 400}
	}
	md := c.MasterData.Current()
	master, _, ok := findGachaDetail(md, gachaDetailMasterID)
	if !ok || master.GachaType != protocol.GachaTypes_ReRoll {
		return nil, &GachaRejectedError{Reason: "not_reroll_gacha", StatusCode: 400}
	}
	var session gachaRerollSessionRecord
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND gacha_detail_master_id = ?", userID, gachaDetailMasterID).
		First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		var obj model.ProtocolDataObject
		legacyErr := c.DB.WithContext(ctx).
			Where("user_id = ? AND object_type = ? AND object_key = ?", userID, "gacha_reroll", strconv.FormatInt(gachaDetailMasterID, 10)).
			First(&obj).Error
		if errors.Is(legacyErr, gorm.ErrRecordNotFound) {
			return nil, &GachaRejectedError{Reason: "reroll_not_started", StatusCode: 400}
		}
		if legacyErr != nil {
			return nil, legacyErr
		}
		var result protocol.GachaRollResult
		if err := json.Unmarshal([]byte(obj.PayloadJSON), &result); err != nil {
			return nil, err
		}
		return &result, nil
	}
	if err != nil {
		return nil, err
	}
	var candidateCount int64
	if err := c.DB.WithContext(ctx).Model(&gachaRerollCandidateRecord{}).
		Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
		Count(&candidateCount).Error; err != nil {
		return nil, err
	}
	if candidateCount == 0 {
		return nil, &GachaRejectedError{Reason: "reroll_result_not_found", StatusCode: 400}
	}
	var result protocol.GachaRollResult
	if err := json.Unmarshal([]byte(session.CurrentResultJSON), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// DecideReRollGacha commits the current reroll candidates.
func (c *Container) DecideReRollGacha(ctx context.Context, userID, gachaDetailMasterID int64) (bool, error) {
	if gachaDetailMasterID <= 0 {
		return false, &GachaRejectedError{Reason: "invalid_gacha_detail", StatusCode: 400}
	}
	md := c.MasterData.Current()
	master, detail, ok := findGachaDetail(md, gachaDetailMasterID)
	if !ok || master.GachaType != protocol.GachaTypes_ReRoll {
		return false, &GachaRejectedError{Reason: "not_reroll_gacha", StatusCode: 400}
	}
	catalog, err := c.requireGachaCatalog(ctx, userID, master.Id)
	if err != nil {
		return false, err
	}
	nowMs := c.gachaShopNowUTC().UnixMilli()
	err = c.WithTx(ctx, func(tx *gorm.DB) error {
		var session gachaRerollSessionRecord
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND gacha_detail_master_id = ?", userID, gachaDetailMasterID).
			First(&session).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return &GachaRejectedError{Reason: "reroll_not_started", StatusCode: 400}
		}
		if err != nil {
			return err
		}
		if session.IsDecided {
			return nil
		}
		var candidateRows []gachaRerollCandidateRecord
		if err := tx.WithContext(ctx).
			Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
			Order("sequence").
			Find(&candidateRows).Error; err != nil {
			return err
		}
		if len(candidateRows) == 0 || len(candidateRows) != int(detail.PrizeCount) {
			return &GachaRejectedError{Reason: "reroll_result_not_found", StatusCode: 400}
		}
		drawn := make([]gachaDrawCandidate, 0, len(candidateRows))
		for _, row := range candidateRows {
			var pickup *int32
			for _, thing := range master.Things {
				if thing != nil && thing.ThingId == row.ResultMasterID &&
					thing.ThingType == protocol.ThingTypes(row.ResultType) {
					if thing.PickupOrder != nil {
						value := *thing.PickupOrder
						pickup = &value
					}
					break
				}
			}
			rarity := 0
			if row.Rarity != nil {
				rarity = int(*row.Rarity)
			}
			drawn = append(drawn, gachaDrawCandidate{
				Candidate: gachaCandidate{
					ThingMasterID: row.ResultMasterID,
					Type:          protocol.ThingTypes(row.ResultType),
					Quantity:      int32(row.Quantity),
					Rarity:        rarity,
					PickupOrder:   pickup,
				},
				IsGuaranteed: row.IsGuaranteed,
			})
		}
		state, err := c.ensureGachaStateForUpdate(ctx, tx, userID, master.Id, nowMs)
		if err != nil {
			return err
		}
		currentRollCount := state.DrawCount
		rewardPlan := gachaResolveRewardPlan(master, detail, currentRollCount, detail.PrizeCount)
		results, err := c.grantGachaCandidates(ctx, tx, userID, md, catalog, drawn, nowMs)
		if err != nil {
			return err
		}
		if err := c.grantGachaRewardPlan(ctx, tx, userID, md, rewardPlan, nowMs); err != nil {
			return err
		}
		if _, err := c.writeGachaStateAfterDraw(ctx, tx, userID, master.Id, state, detail.PrizeCount, nowMs); err != nil {
			return err
		}
		result := gachaBuildRollResult(gachaDetailMasterID, results, rewardPlan)
		operationID := fmt.Sprintf("gacha-reroll-decide:%d:%s", userID, randomHex(16))
		cost := gachaCost{
			TicketMasterID: session.TicketMasterID,
			TicketCount:    session.TicketQuantity,
		}
		if err := c.insertGachaDraw(ctx, tx, operationID, userID, master.Id, gachaDetailMasterID, detail.PrizeCount, cost, drawn, result, nowMs); err != nil {
			return err
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return tx.WithContext(ctx).Model(&gachaRerollSessionRecord{}).
			Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
			Updates(map[string]any{
				"is_decided":          true,
				"current_result_json": string(raw),
				"decided_at":          nowMs,
				"updated_at":          nowMs,
				"revision":            gorm.Expr("revision + 1"),
			}).Error
	})
	if err != nil {
		return false, err
	}
	_ = c.DB.WithContext(ctx).
		Where("user_id = ? AND object_type = ? AND object_key = ?", userID, "gacha_reroll", strconv.FormatInt(gachaDetailMasterID, 10)).
		Delete(&model.ProtocolDataObject{}).Error
	return true, nil
}

func (c *Container) rollGachaReroll(
	ctx context.Context,
	userID int64,
	md *protocol.MasterDatabase,
	master *protocol.GachaMaster,
	detail *protocol.GachaDetailMaster,
) (*protocol.GachaRollResult, error) {
	catalog, err := c.requireGachaCatalog(ctx, userID, master.Id)
	if err != nil {
		return nil, err
	}
	prizeCount := detail.PrizeCount
	if prizeCount <= 0 || len(catalog.Candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_lineup", StatusCode: 400}
	}
	nowTime := c.gachaShopNowUTC()
	nowMs := nowTime.UnixMilli()
	periodKey := gachaDailyPeriodKey(nowTime)
	var result *protocol.GachaRollResult
	err = c.WithTx(ctx, func(tx *gorm.DB) error {
		var session gachaRerollSessionRecord
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
			First(&session).Error
		sessionExists := err == nil
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if sessionExists && session.IsDecided {
			return &GachaRejectedError{Reason: "reroll_already_decided", StatusCode: 400}
		}
		if !sessionExists {
			var formalDrawCount int64
			if err := tx.WithContext(ctx).Model(&gachaDrawRecord{}).
				Where("user_id = ? AND gacha_detail_master_id = ?", userID, detail.Id).
				Count(&formalDrawCount).Error; err != nil {
				return err
			}
			if formalDrawCount > 0 {
				return &GachaRejectedError{Reason: "reroll_legacy_already_committed", StatusCode: 400}
			}
			if err := c.validateGachaRollLimits(ctx, tx, userID, detail, periodKey); err != nil {
				return err
			}
			cost, err := c.consumeGachaCost(ctx, tx, userID, detail, nowMs)
			if err != nil {
				return err
			}
			currentRollCount, err := c.currentGachaDrawCount(ctx, tx, userID, master.Id)
			if err != nil {
				return err
			}
			drawn, err := gachaDrawCandidates(catalog, detail, currentRollCount)
			if err != nil {
				return err
			}
			rewardPlan := gachaResolveRewardPlan(master, detail, currentRollCount, prizeCount)
			result = gachaBuildRollResult(detail.Id, emptyGachaCandidateResults(drawn), rewardPlan)
			raw, err := json.Marshal(result)
			if err != nil {
				return err
			}
			operationID := fmt.Sprintf("gacha-reroll-start:%d:%s", userID, randomHex(16))
			session = gachaRerollSessionRecord{
				UserID:              userID,
				GachaMasterID:       master.Id,
				GachaDetailMasterID: detail.Id,
				InitialOperationID:  operationID,
				TicketMasterID:      cost.TicketMasterID,
				TicketQuantity:      cost.TicketCount,
				CurrentResultJSON:   string(raw),
				CreatedAt:           nowMs,
				UpdatedAt:           nowMs,
				Revision:            1,
			}
			if err := tx.WithContext(ctx).Create(&session).Error; err != nil {
				return err
			}
			if err := c.replaceGachaRerollCandidates(ctx, tx, userID, master.Id, drawn); err != nil {
				return err
			}
			if err := c.incrementGachaDetailUsage(ctx, tx, userID, detail.Id, periodKey, nowMs); err != nil {
				return err
			}
			_ = c.upsertProtocolObject(ctx, tx, userID, "gacha_reroll", strconv.FormatInt(detail.Id, 10), detail.Id, string(raw), nowMs)
			return nil
		}

		if master.ReRollLimit != nil {
			if *master.ReRollLimit < 0 {
				return &GachaRejectedError{Reason: "invalid_reroll_limit", StatusCode: 400}
			}
			if session.RerollCount >= int64(*master.ReRollLimit) {
				return &GachaRejectedError{Reason: "reroll_limit_reached", StatusCode: 400}
			}
		}
		currentRollCount, err := c.currentGachaDrawCount(ctx, tx, userID, master.Id)
		if err != nil {
			return err
		}
		drawn, err := gachaDrawCandidates(catalog, detail, currentRollCount)
		if err != nil {
			return err
		}
		rewardPlan := gachaResolveRewardPlan(master, detail, currentRollCount, prizeCount)
		result = gachaBuildRollResult(session.GachaDetailMasterID, emptyGachaCandidateResults(drawn), rewardPlan)
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if err := c.replaceGachaRerollCandidates(ctx, tx, userID, master.Id, drawn); err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&gachaRerollSessionRecord{}).
			Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
			Updates(map[string]any{
				"reroll_count":        gorm.Expr("reroll_count + 1"),
				"current_result_json": string(raw),
				"updated_at":          nowMs,
				"revision":            gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		_ = c.upsertProtocolObject(ctx, tx, userID, "gacha_reroll", strconv.FormatInt(detail.Id, 10), detail.Id, string(raw), nowMs)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func emptyGachaCandidateResults(drawn []gachaDrawCandidate) []*protocol.GachaThingResult {
	out := make([]*protocol.GachaThingResult, 0, len(drawn))
	for _, entry := range drawn {
		out = append(out, &protocol.GachaThingResult{
			ReceivedThings:           []*protocol.ReceivedThing{receivedThing(entry.Candidate.Type, entry.Candidate.ThingMasterID, int64(entry.Candidate.Quantity))},
			AdditionalReceivedThings: []*protocol.ReceivedThing{},
		})
	}
	return out
}

func (c *Container) replaceGachaRerollCandidates(
	ctx context.Context,
	tx *gorm.DB,
	userID, masterID int64,
	drawn []gachaDrawCandidate,
) error {
	if err := tx.WithContext(ctx).
		Where("user_id = ? AND gacha_master_id = ?", userID, masterID).
		Delete(&gachaRerollCandidateRecord{}).Error; err != nil {
		return err
	}
	rows := make([]gachaRerollCandidateRecord, 0, len(drawn))
	for index, entry := range drawn {
		rarity := int32(entry.Candidate.Rarity)
		rows = append(rows, gachaRerollCandidateRecord{
			UserID:         userID,
			GachaMasterID:  masterID,
			Sequence:       int32(index + 1),
			ResultType:     int32(entry.Candidate.Type),
			ResultMasterID: entry.Candidate.ThingMasterID,
			Quantity:       int64(entry.Candidate.Quantity),
			Rarity:         &rarity,
			IsGuaranteed:   entry.IsGuaranteed,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.WithContext(ctx).Create(&rows).Error
}

// GetOrRefreshMarket initializes or refreshes the user's daily market slots.
func (c *Container) GetOrRefreshMarket(
	ctx context.Context,
	userID int64,
) (*protocol.MarketResult, []protocol.IDataObjectUnion, error) {
	if userID <= 0 {
		return nil, nil, &ShopRejectedError{Reason: "invalid_user_id", StatusCode: 400}
	}

	now := c.gachaShopNowUTC()
	nowMs := now.UnixMilli()
	refreshBoundaryMs := marketAutomaticRefreshBoundary(now).UnixMilli()
	groups := marketMasterGroups(c.MasterData.Current())

	var result *protocol.MarketResult
	var updates []protocol.IDataObjectUnion
	err := c.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var accountID int64
		if err := tx.WithContext(ctx).
			Raw(`SELECT id FROM auth_accounts WHERE id = ?`, userID).
			Scan(&accountID).Error; err != nil {
			return err
		}
		if accountID == 0 {
			return fmt.Errorf("market account does not exist account_id=%d", userID)
		}

		var state userMarketStateRecord
		stateErr := tx.WithContext(ctx).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ?", userID).
			Take(&state).Error
		if stateErr != nil && !errors.Is(stateErr, gorm.ErrRecordNotFound) {
			return stateErr
		}

		if errors.Is(stateErr, gorm.ErrRecordNotFound) {
			var protocolObjectID int64
			if err := tx.WithContext(ctx).
				Raw("SELECT nextval('protocol_object_id_sequence')").
				Scan(&protocolObjectID).Error; err != nil {
				return err
			}
			if protocolObjectID <= 0 {
				return fmt.Errorf("allocate market protocol_object_id failed")
			}
			state = userMarketStateRecord{
				UserID:           userID,
				ProtocolObjectID: protocolObjectID,
				Generation:       1,
				LastRefreshedAt:  nowMs,
				RefreshTimes:     0,
				UpdatedAt:        nowMs,
				Revision:         1,
			}
			if err := tx.WithContext(ctx).Create(&state).Error; err != nil {
				return err
			}
			if err := replaceMarketSlots(ctx, tx, userID, state.Generation, groups, nowMs); err != nil {
				return err
			}
		} else {
			slots, err := readMarketSlots(ctx, tx, userID, state.Generation)
			if err != nil {
				return err
			}
			automaticRefresh := state.LastRefreshedAt < refreshBoundaryMs
			invalidSlots := !marketSlotsValid(slots, groups)
			dailyRefreshReset := marketDailyPeriodKey(time.UnixMilli(state.LastRefreshedAt)) !=
				marketDailyPeriodKey(now)
			if automaticRefresh || invalidSlots || dailyRefreshReset {
				previousGeneration := state.Generation
				if automaticRefresh || invalidSlots {
					state.Generation++
				}
				if automaticRefresh || dailyRefreshReset {
					state.LastRefreshedAt = nowMs
				}
				if dailyRefreshReset {
					state.RefreshTimes = 0
				}
				state.UpdatedAt = nowMs
				update := tx.WithContext(ctx).
					Model(&userMarketStateRecord{}).
					Where("user_id = ? AND generation = ?", userID, previousGeneration).
					Updates(map[string]any{
						"generation":        state.Generation,
						"last_refreshed_at": state.LastRefreshedAt,
						"refresh_times":     state.RefreshTimes,
						"updated_at":        nowMs,
						"revision":          gorm.Expr("revision + 1"),
					})
				if update.Error != nil {
					return update.Error
				}
				if update.RowsAffected != 1 {
					return fmt.Errorf("concurrent market generation update was rejected")
				}
				if automaticRefresh || invalidSlots {
					if err := tx.WithContext(ctx).
						Where("user_id = ?", userID).
						Delete(&userMarketSlotRecord{}).Error; err != nil {
						return err
					}
					if err := replaceMarketSlots(ctx, tx, userID, state.Generation, groups, nowMs); err != nil {
						return err
					}
				}
			}
		}

		finalSlots, err := readMarketSlots(ctx, tx, userID, state.Generation)
		if err != nil {
			return err
		}
		things := make([]*protocol.MarketThing, 0, len(finalSlots))
		for _, slot := range finalSlots {
			var discountPercent *int32
			if slot.DiscountPercent != nil {
				value := *slot.DiscountPercent
				discountPercent = &value
			}
			things = append(things, &protocol.MarketThing{
				FrameNumber:              slot.FrameNumber,
				MarketFrameThingMasterId: slot.MarketFrameThingMasterID,
				HasPurchased:             slot.HasPurchased,
				DiscountPercent:          discountPercent,
			})
		}
		result = &protocol.MarketResult{
			Things:                  things,
			RequiredJewelForRefresh: marketRequiredJewelForRefresh(state.RefreshTimes),
		}
		updates = []protocol.IDataObjectUnion{{
			Key: 64,
			Value: &protocol.Market{
				Id:              state.ProtocolObjectID,
				LastRefreshedAt: marketJSTWireTime(state.LastRefreshedAt),
				RefreshTimes:    state.RefreshTimes,
			},
		}}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return result, updates, nil
}

// PurchaseShopItem buys one JewelShop item with a real wallet deduction and grant.
func (c *Container) PurchaseShopItem(ctx context.Context, userID, jewelShopItemMasterID int64) ([]*protocol.ReceivedThing, error) {
	received, _, err := c.PurchaseShopItemWithUpdates(ctx, userID, jewelShopItemMasterID)
	return received, err
}

// PurchaseShopItemWithUpdates buys one JewelShop item and returns protocol updates matching C#.
func (c *Container) PurchaseShopItemWithUpdates(ctx context.Context, userID, jewelShopItemMasterID int64) ([]*protocol.ReceivedThing, []protocol.IDataObjectUnion, error) {
	if userID <= 0 {
		return nil, nil, &ShopRejectedError{Reason: "invalid_user_id", StatusCode: 400}
	}
	if jewelShopItemMasterID <= 0 {
		return nil, nil, &ShopRejectedError{Reason: "invalid_shop_item", StatusCode: 400}
	}
	md := c.MasterData.Current()
	definition, err := resolveShopPurchaseDefinition(md, jewelShopItemMasterID)
	if err != nil {
		return nil, nil, err
	}
	nowTime := c.gachaShopNowUTC()
	nowMs := nowTime.UnixMilli()
	if err := validateShopPurchaseAvailability(definition.Master, nowTime); err != nil {
		return nil, nil, err
	}
	if err := c.validateShopPurchaseUnlock(ctx, userID, definition.Master); err != nil {
		return nil, nil, err
	}
	period, err := resolveShopPurchasePeriod(definition.ReplaceType, nowTime)
	if err != nil {
		return nil, nil, err
	}

	received := make([]*protocol.ReceivedThing, 0, len(definition.Lineup))
	for _, reward := range definition.Lineup {
		received = append(received, shopLineupReceivedThing(reward.Type, reward.MasterID, reward.Quantity))
	}
	var updates []protocol.IDataObjectUnion
	err = c.WithTx(ctx, func(tx *gorm.DB) error {
		state, err := c.ensureUserJewelShopState(ctx, tx, userID, definition, period, nowMs)
		if err != nil {
			return err
		}
		var limitRow shopPurchaseLimitRecord
		limitErr := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND shop_type = ? AND product_master_id = ? AND period_key = ?",
				userID, shopTypeJewel, definition.Master.Id, period.PeriodKey).
			First(&limitRow).Error
		if limitErr != nil && !errors.Is(limitErr, gorm.ErrRecordNotFound) {
			return limitErr
		}
		if definition.PurchaseLimit > 0 && int64(state.PurchaseCount) >= definition.PurchaseLimit {
			return &ShopRejectedError{Reason: "purchase_limit", StatusCode: 400}
		}

		switch definition.PurchaseType {
		case protocol.ShopPurchaseTypes_Paid:
			if err := c.deductShopWallet(ctx, tx, userID, true, definition.PurchaseValue, nowMs); err != nil {
				return err
			}
		case protocol.ShopPurchaseTypes_FreeJewel:
			if err := c.deductShopWallet(ctx, tx, userID, false, definition.PurchaseValue, nowMs); err != nil {
				return err
			}
		case protocol.ShopPurchaseTypes_Free:
		case protocol.ShopPurchaseTypes_Money:
		default:
			return &ShopRejectedError{Reason: "unsupported_purchase_type", StatusCode: 400}
		}

		for _, reward := range definition.Lineup {
			if _, err := c.grantThing(ctx, tx, userID, md, reward.Type, reward.MasterID, reward.Quantity, nowMs); err != nil {
				return err
			}
		}
		if definition.PurchaseType == protocol.ShopPurchaseTypes_Money && definition.GivePaidJewel > 0 {
			if err := c.addWallet(ctx, tx, userID, currencyTypeJewel, true, definition.GivePaidJewel, nowMs); err != nil {
				return err
			}
		}
		if err := c.applyShopItemEffects(ctx, tx, userID, md, definition.Master, nowMs); err != nil {
			return err
		}

		newCount := state.PurchaseCount + 1
		newTotalCount := state.TotalPurchaseCount + 1
		if err := tx.WithContext(ctx).Model(&userJewelShopStateRecord{}).
			Where("user_id = ? AND jewel_shop_item_master_id = ?", userID, definition.Master.Id).
			Updates(map[string]any{
				"purchase_count":       newCount,
				"total_purchase_count": gorm.Expr("total_purchase_count + 1"),
				"repurchase_at":        period.RepurchaseAt,
				"first_purchased_at":   gorm.Expr("COALESCE(first_purchased_at, ?)", nowMs),
				"last_purchased_at":    nowMs,
				"updated_at":           nowMs,
				"revision":             gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		var limitCount *int32
		if definition.PurchaseLimit > 0 {
			value := int32(definition.PurchaseLimit)
			limitCount = &value
		}
		if errors.Is(limitErr, gorm.ErrRecordNotFound) {
			if err := tx.WithContext(ctx).Create(&shopPurchaseLimitRecord{
				UserID:          userID,
				ShopType:        shopTypeJewel,
				ProductMasterID: definition.Master.Id,
				PeriodKey:       period.PeriodKey,
				PurchaseCount:   newCount,
				LimitCount:      limitCount,
				UpdatedAt:       nowMs,
			}).Error; err != nil {
				return err
			}
		} else if err := tx.WithContext(ctx).Model(&shopPurchaseLimitRecord{}).
			Where("user_id = ? AND shop_type = ? AND product_master_id = ? AND period_key = ?",
				userID, shopTypeJewel, definition.Master.Id, period.PeriodKey).
			Updates(map[string]any{
				"purchase_count": newCount,
				"limit_count":    limitCount,
				"updated_at":     nowMs,
			}).Error; err != nil {
			return err
		}

		currency, err := readShopCurrencyUpdate(ctx, tx, userID)
		if err != nil {
			return err
		}
		var rePurchaseDate *time.Time
		if period.RepurchaseAt != nil {
			t := time.UnixMilli(*period.RepurchaseAt).UTC()
			rePurchaseDate = &t
		}
		currentCount := newCount
		if state.CurrentPeriodKey != period.PeriodKey {
			currentCount = 0
		}
		shopUpdate := protocol.IDataObjectUnion{
			Key: 108,
			Value: &protocol.JewelShop{
				Id:                    state.ProtocolObjectID,
				JewelShopItemMasterId: definition.Master.Id,
				PurchaseCount:         currentCount,
				TotalPurchaseCount:    newTotalCount,
				RePurchaseDate:        rePurchaseDate,
			},
		}
		affectsCurrency := definition.PurchaseType == protocol.ShopPurchaseTypes_Paid ||
			definition.PurchaseType == protocol.ShopPurchaseTypes_FreeJewel ||
			definition.PurchaseType == protocol.ShopPurchaseTypes_Money
		if !affectsCurrency {
			for _, reward := range definition.Lineup {
				if reward.Type == protocol.ThingTypes_Jewel || reward.Type == protocol.ThingTypes_Coin {
					affectsCurrency = true
					break
				}
			}
		}
		updates = make([]protocol.IDataObjectUnion, 0, 2)
		if affectsCurrency {
			updates = append(updates, currency)
		}
		updates = append(updates, shopUpdate)

		operationID := fmt.Sprintf("shop:%d:%d:%s", userID, definition.Master.Id, randomHex(16))
		var priceType *int32
		zero := int64(0)
		priceID := &zero
		amount := int32(definition.PurchaseValue)
		priceAmount := &amount
		if definition.PurchaseType == protocol.ShopPurchaseTypes_Paid ||
			definition.PurchaseType == protocol.ShopPurchaseTypes_FreeJewel {
			valueType := int32(protocol.ThingTypes_Jewel)
			priceType = &valueType
		}
		metadataRaw, _ := json.Marshal(map[string]any{
			"purchaseType":              shopPurchaseTypeName(definition.PurchaseType),
			"replaceType":               shopReplaceTypeName(definition.ReplaceType),
			"preservationPaymentBypass": definition.PurchaseType == protocol.ShopPurchaseTypes_Money,
		})
		metadata := string(metadataRaw)
		return tx.WithContext(ctx).Create(&shopPurchaseRecord{
			OperationID:       operationID,
			UserID:            userID,
			ShopType:          shopTypeJewel,
			ProductMasterID:   definition.Master.Id,
			Quantity:          1,
			PriceResourceType: priceType,
			PriceResourceID:   priceID,
			PriceAmount:       priceAmount,
			PurchasedAt:       nowMs,
			MetadataJSON:      &metadata,
		}).Error
	})
	if err != nil {
		return nil, nil, err
	}
	return received, updates, nil
}

func readShopCurrencyUpdate(ctx context.Context, tx *gorm.DB, userID int64) (protocol.IDataObjectUnion, error) {
	var profileID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id FROM user_profiles WHERE user_id = ? LIMIT 1`, userID,
	).Scan(&profileID).Error; err != nil {
		return protocol.IDataObjectUnion{}, err
	}
	var wallets []model.AssetWallet
	if err := tx.WithContext(ctx).
		Where("user_id = ? AND currency_master_id = 0", userID).
		Find(&wallets).Error; err != nil {
		return protocol.IDataObjectUnion{}, err
	}
	currency := &protocol.Currency{Id: profileID}
	for _, w := range wallets {
		switch w.CurrencyType {
		case currencyTypeJewel:
			currency.FreeJewel = int32(w.FreeAmount)
			currency.PaidJewel = int32(w.PaidAmount)
		case currencyTypeCoin:
			currency.Coin = int32(w.FreeAmount)
		}
	}
	return protocol.IDataObjectUnion{Key: 128, Value: currency}, nil
}

// PurchaseShop is a payload-shaped compatibility wrapper for PurchaseShopItem.
func (c *Container) PurchaseShop(ctx context.Context, userID int64, payload protocol.PurchaseItemPayload) ([]*protocol.ReceivedThing, error) {
	return c.PurchaseShopItem(ctx, userID, payload.MJewelShopItemId)
}

// PurchaseItem is a payload-shaped compatibility wrapper for PurchaseShopItem.
func (c *Container) PurchaseItem(ctx context.Context, userID int64, payload protocol.PurchaseItemPayload) ([]*protocol.ReceivedThing, error) {
	return c.PurchaseShopItem(ctx, userID, payload.MJewelShopItemId)
}

// PurchaseShopItemPayload is a payload-shaped compatibility wrapper for PurchaseShopItem.
func (c *Container) PurchaseShopItemPayload(ctx context.Context, userID int64, payload protocol.PurchaseItemPayload) ([]*protocol.ReceivedThing, error) {
	return c.PurchaseShopItem(ctx, userID, payload.MJewelShopItemId)
}

// UpdateShopLastViewedAt records the user's last viewed timestamp for a shop category.
func (c *Container) UpdateShopLastViewedAt(ctx context.Context, userID int64, payload protocol.UpdateLastViewedAtPayload) ([]protocol.IDataObjectUnion, error) {
	category := payload.ViewedShopCategoryTypes
	if category < protocol.ViewedShopCategoryTypes_ExchangeShop ||
		category > protocol.ViewedShopCategoryTypes_Market {
		return nil, &ShopRejectedError{Reason: "invalid_category", StatusCode: 400}
	}
	if category == protocol.ViewedShopCategoryTypes_ExchangeShop {
		if payload.ExchangeShopMasterId == nil || *payload.ExchangeShopMasterId <= 0 {
			return nil, &ShopRejectedError{Reason: "invalid_exchange_shop_master_id", StatusCode: 400}
		}
		md := c.MasterData.Current()
		if md == nil || md.ExchangeShopMaster == nil {
			return nil, &ShopRejectedError{Reason: "exchange_shop_not_found", StatusCode: 400}
		}
		if _, ok := md.ExchangeShopMaster.Find(*payload.ExchangeShopMasterId); !ok {
			return nil, &ShopRejectedError{Reason: "exchange_shop_not_found", StatusCode: 400}
		}
	} else if payload.ExchangeShopMasterId != nil {
		return nil, &ShopRejectedError{Reason: "unexpected_exchange_shop_master_id", StatusCode: 400}
	}

	now := c.gachaShopNowUTC()
	nowMs := now.UnixMilli()
	shopType := int32(category)
	var shopMasterID int64
	if payload.ExchangeShopMasterId != nil {
		shopMasterID = *payload.ExchangeShopMasterId
	}
	err := c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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
	jst := now.In(core.JST)
	lastViewedAt := time.Date(
		jst.Year(),
		jst.Month(),
		jst.Day(),
		jst.Hour(),
		jst.Minute(),
		jst.Second(),
		jst.Nanosecond(),
		time.UTC,
	)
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

// MarkFlashSaleStagesRead persists completed/read flash sale stage state.
func (c *Container) MarkFlashSaleStagesRead(ctx context.Context, userID int64, stageIDs []int64) ([]protocol.IDataObjectUnion, error) {
	ids := make([]int64, 0, len(stageIDs))
	seen := make(map[int64]struct{}, len(stageIDs))
	for _, id := range stageIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(ids))
	if len(ids) == 0 {
		return updates, nil
	}
	nowMs := c.gachaShopNowUTC().UnixMilli()
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		for _, id := range ids {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO user_flash_sale_stage_states (
					user_id, flash_sale_stage_master_id, is_completed, read_at,
					revision, protocol_object_id, is_default
				) VALUES (?, ?, true, ?, 1, 0, false)
				ON CONFLICT (user_id, flash_sale_stage_master_id) DO UPDATE SET
					is_completed = true,
					read_at = EXCLUDED.read_at,
					revision = user_flash_sale_stage_states.revision + 1
			`, userID, id, nowMs).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		updates = append(updates, protocol.IDataObjectUnion{
			Key: 151,
			Value: &protocol.FlashSaleStage{
				Id:                     id,
				FlashSaleStageMasterId: id,
				PurchaseLimitedAt:      nil,
				IsDefault:              false,
				IsCompleted:            true,
			},
		})
	}
	return updates, nil
}

// RollRoulette executes a transactional roulette spin and persists its state.
func (c *Container) RollRoulette(ctx context.Context, userID, rouletteMasterID int64, rollCount int32) (*protocol.RouletteRollResult, error) {
	if userID <= 0 {
		return nil, &DomainStateError{Reason: "invalid_user_id", StatusCode: 400}
	}
	if rouletteMasterID <= 0 {
		return nil, &DomainStateError{Reason: "invalid_request", StatusCode: 400}
	}
	if rollCount <= 0 || rollCount > rouletteMaxRollCount {
		return nil, &DomainStateError{Reason: "invalid_roll_count", StatusCode: 400}
	}
	md := c.MasterData.Current()
	if md == nil || md.RouletteMaster == nil {
		return nil, &DomainStateError{Reason: "roulette_master_not_found", StatusCode: 404}
	}
	master, ok := md.RouletteMaster.Find(rouletteMasterID)
	if !ok || master.Id <= 0 {
		return nil, &DomainStateError{Reason: "roulette_master_not_found", StatusCode: 404}
	}
	prizes := make([]*protocol.RoulettePrizeMaster, 0, len(master.Prizes))
	for _, prize := range master.Prizes {
		if prize != nil && prize.Id > 0 {
			prizes = append(prizes, prize)
		}
	}
	if len(prizes) == 0 {
		return nil, &DomainStateError{Reason: "roulette_prizes_missing", StatusCode: 422}
	}
	sort.Slice(prizes, func(i, j int) bool { return prizes[i].Slot < prizes[j].Slot })
	if master.RouletteTicketItemMasterId <= 0 || master.RequiredTicketQuantity <= 0 {
		return nil, &DomainStateError{Reason: "roulette_ticket_cost_missing", StatusCode: 422}
	}
	totalTicketCost := int64(master.RequiredTicketQuantity) * int64(rollCount)
	var pointItemMasterID int64
	if master.RouletteEventMasterId > 0 && md.RouletteEventMaster != nil {
		if event, ok := md.RouletteEventMaster.Find(master.RouletteEventMasterId); ok {
			pointItemMasterID = event.RoulettePointItemMasterId
		}
	}
	nowMs := c.gachaShopNowUTC().UnixMilli()
	results := make([]*protocol.RollResult, 0, rollCount)
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		var ticket gachaShopItemStackRecord
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND item_type = ? AND item_master_id = ?",
				userID, itemTypeThing, master.RouletteTicketItemMasterId).
			First(&ticket).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && ticket.Quantity < totalTicketCost {
			return &DomainStateError{Reason: "insufficient_ticket", StatusCode: 409}
		}
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&gachaShopItemStackRecord{}).
			Where("user_id = ? AND item_type = ? AND item_master_id = ?",
				userID, itemTypeThing, master.RouletteTicketItemMasterId).
			Updates(map[string]any{
				"quantity":   ticket.Quantity - totalTicketCost,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		state, err := c.ensureRouletteStateForUpdate(ctx, tx, userID, rouletteMasterID, nowMs)
		if err != nil {
			return err
		}
		beforeCount := state.RollCount
		afterCount := beforeCount + int64(rollCount)
		grantRequests := make([]gachaShopThingGrant, 0, int(rollCount)+len(master.RollRewards))
		for index := int32(0); index < rollCount; index++ {
			prize := prizes[randomIndex(len(prizes))]
			results = append(results, &protocol.RollResult{
				RollOrder:             index,
				SelectedSlot:          prize.Slot,
				RoulettePrizeMasterId: prize.Id,
			})
			if prize.AcquirePrizeThing != nil && prize.AcquirePrizeThing.ThingQuantity > 0 {
				grantRequests = append(grantRequests, gachaShopThingGrant{
					Type:     prize.AcquirePrizeThing.ThingType,
					MasterID: prize.AcquirePrizeThing.ThingId,
					Quantity: int64(prize.AcquirePrizeThing.ThingQuantity),
				})
			} else if prize.AcquirePointQuantity != nil && *prize.AcquirePointQuantity > 0 && pointItemMasterID > 0 {
				grantRequests = append(grantRequests, gachaShopThingGrant{
					Type:     protocol.ThingTypes_Item,
					MasterID: pointItemMasterID,
					Quantity: int64(*prize.AcquirePointQuantity),
				})
			}
		}
		for _, tier := range master.RollRewards {
			if tier == nil || tier.RollCount <= 0 {
				continue
			}
			threshold := int64(tier.RollCount)
			if threshold <= beforeCount || threshold > afterCount {
				continue
			}
			for _, reward := range tier.Rewards {
				if reward != nil && reward.ThingQuantity > 0 {
					grantRequests = append(grantRequests, gachaShopThingGrant{
						Type:     reward.ThingType,
						MasterID: reward.ThingId,
						Quantity: int64(reward.ThingQuantity),
					})
				}
			}
		}
		for _, request := range grantRequests {
			if _, err := c.grantThing(ctx, tx, userID, md, request.Type, request.MasterID, request.Quantity, nowMs); err != nil {
				return err
			}
		}
		return tx.WithContext(ctx).Model(&userRouletteStateRecord{}).
			Where("user_id = ? AND roulette_master_id = ?", userID, rouletteMasterID).
			Updates(map[string]any{
				"roll_count": afterCount,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error
	})
	if err != nil {
		return nil, err
	}
	return &protocol.RouletteRollResult{RollResults: results}, nil
}

// MarkEventTipsRead records tips as read for a StoryEvent or NoneStoryEvent.
func (c *Container) MarkEventTipsRead(ctx context.Context, userID int64, objectType string, eventMasterID int64) error {
	nowMs := c.gachaShopNowUTC().UnixMilli()
	raw, _ := json.Marshal(map[string]any{"event_master_id": eventMasterID, "read_tips": true, "updated_at": nowMs})
	return c.upsertProtocolObject(ctx, c.DB, userID, objectType, strconv.FormatInt(eventMasterID, 10), eventMasterID, string(raw), nowMs)
}

// SaveEventState stores arbitrary JSON event state for a user.
func (c *Container) SaveEventState(ctx context.Context, userID int64, objectType, objectKey string, protocolID int64, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.upsertProtocolObject(ctx, c.DB, userID, objectType, objectKey, protocolID, string(raw), c.gachaShopNowUTC().UnixMilli())
}

// ReceiveMissionRewards marks cleared missions in a category as received.
func (c *Container) ReceiveMissionRewards(ctx context.Context, userID int64, missionIDs []int64) ([]*protocol.ReceivedThing, error) {
	nowMs := c.gachaShopNowUTC().UnixMilli()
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
		"read_at":           c.gachaShopNowUTC().UnixMilli(),
	})
}

// MarkComicRead marks a comic episode as read for the user.
func (c *Container) MarkComicRead(ctx context.Context, userID, comicEpisodeID int64) error {
	return c.SaveEventState(ctx, userID, "comic_read", strconv.FormatInt(comicEpisodeID, 10), comicEpisodeID, map[string]any{
		"comic_episode_id": comicEpisodeID,
		"read_at":          c.gachaShopNowUTC().UnixMilli(),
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

// ExchangeMusicScore unlocks an Olivier chart using a music score unlock item.
func (c *Container) ExchangeMusicScore(ctx context.Context, userID, liveMasterID int64) ([]protocol.IDataObjectUnion, int, error) {
	if userID <= 0 || liveMasterID <= 0 {
		return nil, http.StatusBadRequest, &ShopRejectedError{Reason: "invalid_live", StatusCode: 400}
	}
	md := c.MasterData.Current()
	if md == nil || md.LiveMaster == nil {
		return nil, http.StatusBadRequest, &ShopRejectedError{Reason: "master_not_found", StatusCode: 400}
	}
	live, ok := md.LiveMaster.Find(liveMasterID)
	if !ok {
		return nil, http.StatusBadRequest, &ShopRejectedError{Reason: "master_not_found", StatusCode: 400}
	}
	if live.Difficulty != protocol.MusicDifficulties_Olivier || live.MusicMasterId <= 0 || live.Level <= 0 {
		return nil, http.StatusBadRequest, &ShopRejectedError{Reason: "not_olivier", StatusCode: 400}
	}

	nowMs := c.gachaShopNowUTC().UnixMilli()
	var updates []protocol.IDataObjectUnion
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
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
		replayed := existing.OlivierReleaseStatus == int32(protocol.OlivierReleaseStatuses_Released)
		if !replayed {
			highestLevel, err := resolveHighestPurchasableOlivierLevel(ctx, tx, md, userID)
			if err != nil {
				return err
			}
			if int64(live.Level) > highestLevel {
				return &ShopRejectedError{Reason: "score_not_purchasable", StatusCode: 400}
			}
			res := tx.WithContext(ctx).Exec(`
				UPDATE asset_item_stacks SET quantity = quantity - ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND item_type = ? AND item_master_id = ? AND quantity >= ?
			`, musicScoreUnlockCost, nowMs, userID, itemTypeThing, musicScoreUnlockItemMasterID, musicScoreUnlockCost)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return &ShopRejectedError{Reason: "not_enough_thing", StatusCode: 400}
			}
		}

		protocolObjectID := existing.ProtocolObjectID
		if protocolObjectID <= 0 {
			if err := tx.WithContext(ctx).Raw(
				"SELECT nextval('protocol_object_id_sequence')",
			).Scan(&protocolObjectID).Error; err != nil {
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
		`, userID, live.MusicMasterId).Row().Scan(&stellaReleased, &finalOlivier, &finalVocal); err != nil {
			return err
		}
		updates = []protocol.IDataObjectUnion{
			{Key: 27, Value: &protocol.Item{
				Id: musicScoreUnlockItemMasterID, ItemMasterId: musicScoreUnlockItemMasterID, Stock: int32(stock),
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

func resolveHighestPurchasableOlivierLevel(ctx context.Context, tx *gorm.DB, md *protocol.MasterDatabase, userID int64) (int64, error) {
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
		if live.Id <= 0 || live.Level <= 0 || live.Difficulty != protocol.MusicDifficulties_Olivier {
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

type marketMasterGroup struct {
	frameNumber int64
	candidates  []protocol.MarketFrameThingMaster
}

func marketMasterGroups(md *protocol.MasterDatabase) []marketMasterGroup {
	if md == nil || md.MarketFrameThingMaster == nil {
		return []marketMasterGroup{}
	}
	grouped := make(map[int64][]protocol.MarketFrameThingMaster)
	for _, master := range md.MarketFrameThingMaster.All() {
		if master.Id <= 0 {
			continue
		}
		frameNumber := master.Id / 100
		if frameNumber <= 0 {
			continue
		}
		grouped[frameNumber] = append(grouped[frameNumber], master)
	}
	frameNumbers := make([]int64, 0, len(grouped))
	for frameNumber := range grouped {
		frameNumbers = append(frameNumbers, frameNumber)
	}
	sort.Slice(frameNumbers, func(i, j int) bool { return frameNumbers[i] < frameNumbers[j] })
	groups := make([]marketMasterGroup, 0, len(frameNumbers))
	for _, frameNumber := range frameNumbers {
		candidates := grouped[frameNumber]
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].Id < candidates[j].Id })
		groups = append(groups, marketMasterGroup{
			frameNumber: frameNumber,
			candidates:  candidates,
		})
	}
	return groups
}

func marketSlotsValid(slots []userMarketSlotRecord, groups []marketMasterGroup) bool {
	if len(slots) != len(groups) {
		return false
	}
	validMasters := make(map[int64]map[int64]struct{}, len(groups))
	for _, group := range groups {
		masters := make(map[int64]struct{}, len(group.candidates))
		for _, candidate := range group.candidates {
			masters[candidate.Id] = struct{}{}
		}
		validMasters[group.frameNumber] = masters
	}
	for _, slot := range slots {
		masters, ok := validMasters[slot.FrameNumber]
		if !ok {
			return false
		}
		if _, ok := masters[slot.MarketFrameThingMasterID]; !ok {
			return false
		}
	}
	return true
}

func replaceMarketSlots(
	ctx context.Context,
	tx *gorm.DB,
	userID, generation int64,
	groups []marketMasterGroup,
	nowMs int64,
) error {
	if len(groups) == 0 {
		return nil
	}
	rows := make([]userMarketSlotRecord, 0, len(groups))
	for _, group := range groups {
		if len(group.candidates) == 0 {
			continue
		}
		candidateIndex := resolveMarketCandidateIndex(
			userID,
			generation,
			group.frameNumber,
			len(group.candidates),
		)
		rows = append(rows, userMarketSlotRecord{
			UserID:                   userID,
			Generation:               generation,
			FrameNumber:              group.frameNumber,
			MarketFrameThingMasterID: group.candidates[candidateIndex].Id,
			CreatedAt:                nowMs,
			UpdatedAt:                nowMs,
			Revision:                 1,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.WithContext(ctx).Create(&rows).Error
}

func readMarketSlots(
	ctx context.Context,
	tx *gorm.DB,
	userID, generation int64,
) ([]userMarketSlotRecord, error) {
	slots := make([]userMarketSlotRecord, 0)
	err := tx.WithContext(ctx).
		Where("user_id = ? AND generation = ?", userID, generation).
		Order("frame_number ASC").
		Find(&slots).Error
	return slots, err
}

func resolveMarketCandidateIndex(
	userID, generation, frameNumber int64,
	candidateCount int,
) int {
	value := uint64(userID)
	value ^= uint64(generation) * uint64(0x9E3779B97F4A7C15)
	value ^= uint64(frameNumber) * uint64(0xBF58476D1CE4E5B9)
	value = (value ^ (value >> 30)) * uint64(0xBF58476D1CE4E5B9)
	value = (value ^ (value >> 27)) * uint64(0x94D049BB133111EB)
	value ^= value >> 31
	return int(value % uint64(candidateCount))
}

func marketAutomaticRefreshBoundary(now time.Time) time.Time {
	jst := now.In(core.JST)
	date := time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, core.JST)
	switch {
	case jst.Hour() >= 23:
		return date.Add(23 * time.Hour)
	case jst.Hour() >= 11:
		return date.Add(11 * time.Hour)
	default:
		return date.AddDate(0, 0, -1).Add(23 * time.Hour)
	}
}

func marketDailyPeriodKey(now time.Time) string {
	return "daily:" + now.In(core.JST).Add(-5*time.Hour).Format("2006-01-02")
}

func marketRequiredJewelForRefresh(refreshTimes int32) *int32 {
	prices := [...]int32{10, 20, 30, 30, 30, 50, 50, 50, 50, 50}
	if refreshTimes < 0 || refreshTimes >= int32(len(prices)) {
		return nil
	}
	value := prices[refreshTimes]
	return &value
}

func marketJSTWireTime(ms int64) time.Time {
	jst := time.UnixMilli(ms).In(core.JST)
	return time.Date(
		jst.Year(),
		jst.Month(),
		jst.Day(),
		jst.Hour(),
		jst.Minute(),
		jst.Second(),
		jst.Nanosecond(),
		time.UTC,
	)
}

// NowUTC returns the container clock time in UTC.
func (c *Container) NowUTC() time.Time { return c.gachaShopNowUTC() }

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

func findGachaDetail(md *protocol.MasterDatabase, detailID int64) (*protocol.GachaMaster, *protocol.GachaDetailMaster, bool) {
	if md == nil || md.GachaMaster == nil {
		return nil, nil, false
	}
	for _, master := range md.GachaMaster.All() {
		for _, detail := range master.GachaDetails {
			if detail != nil && detail.Id == detailID {
				copy := master
				return &copy, detail, true
			}
		}
	}
	return nil, nil, false
}

func gachaRequirePickupSelection(
	md *protocol.MasterDatabase,
	gachaMasterID int64,
) (*protocol.GachaMaster, *protocol.PickupSelectionGachaMaster, error) {
	if gachaMasterID <= 0 {
		return nil, nil, &GachaRejectedError{Reason: "invalid_gacha_master", StatusCode: 400}
	}
	if md == nil || md.GachaMaster == nil {
		return nil, nil, &GachaRejectedError{Reason: "gacha_master_not_found", StatusCode: 400}
	}
	master, ok := md.GachaMaster.Find(gachaMasterID)
	if !ok || master.Id <= 0 {
		return nil, nil, &GachaRejectedError{Reason: "gacha_master_not_found", StatusCode: 400}
	}
	if master.GachaType != protocol.GachaTypes_PickupSelection {
		return nil, nil, &GachaRejectedError{Reason: "gacha_not_pickup_selection", StatusCode: 400}
	}
	configs := make([]*protocol.PickupSelectionGachaMaster, 0)
	if md.PickupSelectionGachaMaster != nil {
		for _, config := range md.PickupSelectionGachaMaster.All() {
			if config.GachaMasterId == gachaMasterID {
				copy := config
				configs = append(configs, &copy)
			}
		}
	}
	if len(configs) != 1 {
		return nil, nil, &GachaRejectedError{Reason: "pickup_selection_config_not_found", StatusCode: 400}
	}
	return &master, configs[0], nil
}

func (c *Container) requireGachaCatalog(ctx context.Context, userID, gachaMasterID int64) (*gachaCatalog, error) {
	if userID <= 0 || gachaMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_master", StatusCode: 400}
	}
	md := c.MasterData.Current()
	if md == nil || md.GachaMaster == nil {
		return nil, &GachaRejectedError{Reason: "gacha_master_not_found", StatusCode: 400}
	}
	master, ok := md.GachaMaster.Find(gachaMasterID)
	if !ok || master.Id <= 0 {
		return nil, &GachaRejectedError{Reason: "gacha_master_not_found", StatusCode: 400}
	}
	nowMs := c.gachaShopNowUTC().UnixMilli()
	available, err := c.gachaMasterAvailable(ctx, userID, md, &master, nowMs)
	if err != nil {
		return nil, err
	}
	if !available {
		return nil, &GachaRejectedError{Reason: "gacha_not_available", StatusCode: 400}
	}
	candidates := make([]gachaCandidate, 0, len(master.Things))
	for _, thing := range master.Things {
		if thing == nil || thing.Id <= 0 || thing.ThingId <= 0 {
			continue
		}
		candidate, ok := gachaCandidateFromThing(md, thing)
		if ok {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_lineup", StatusCode: 400}
	}
	normalFlags := gachaNormalEmissionFlags(&master, md)
	fixedFlags := gachaFixedEmissionFlags(md, &master, normalFlags)
	excluded, err := c.loadExcludedFixedThingMasterIDs(ctx, userID, &master)
	if err != nil {
		return nil, err
	}
	var pickupSelection *protocol.PickupSelectionGachaMaster
	selected := make(map[int64]struct{})
	if master.GachaType == protocol.GachaTypes_PickupSelection {
		_, config, err := gachaRequirePickupSelection(md, master.Id)
		if err != nil {
			return nil, err
		}
		pickupSelection = config
		raw, err := c.gachaStateJSON(ctx, userID, master.Id)
		if err != nil {
			return nil, err
		}
		for _, id := range gachaSelectedThingIDs(raw) {
			selected[id] = struct{}{}
		}
	}
	return &gachaCatalog{
		Master:          &master,
		Candidates:      candidates,
		FixedFlags:      fixedFlags,
		ExcludedFixed:   excluded,
		PickupSelection: pickupSelection,
		SelectedThings:  selected,
	}, nil
}

func gachaCandidateFromThing(md *protocol.MasterDatabase, thing *protocol.GachaThing) (gachaCandidate, bool) {
	var rarity int
	var isFes bool
	switch thing.ThingType {
	case protocol.ThingTypes_Character:
		if md.CharacterMaster == nil {
			return gachaCandidate{}, false
		}
		master, ok := md.CharacterMaster.Find(thing.ThingId)
		if !ok {
			return gachaCandidate{}, false
		}
		switch master.Rarity {
		case protocol.CharacterRarities_Rare2:
			rarity = 2
		case protocol.CharacterRarities_Rare3:
			rarity = 3
		case protocol.CharacterRarities_Rare4:
			rarity = 4
		}
		isFes = strings.Contains(strings.ToLower(master.UnlockText), "ユメフェス")
	case protocol.ThingTypes_Poster:
		if md.PosterMaster == nil {
			return gachaCandidate{}, false
		}
		master, ok := md.PosterMaster.Find(thing.ThingId)
		if !ok {
			return gachaCandidate{}, false
		}
		switch master.Rarity {
		case protocol.PossessionRarities_R:
			rarity = 2
		case protocol.PossessionRarities_SR:
			rarity = 3
		case protocol.PossessionRarities_SSR:
			rarity = 4
		}
	default:
		return gachaCandidate{}, false
	}
	if rarity == 0 {
		return gachaCandidate{}, false
	}
	quantity := thing.ThingQuantity
	if quantity <= 0 {
		quantity = 1
	}
	var pickup *int32
	if thing.PickupOrder != nil {
		value := *thing.PickupOrder
		pickup = &value
	}
	return gachaCandidate{
		GachaThingID:  thing.Id,
		ThingMasterID: thing.ThingId,
		Type:          thing.ThingType,
		Quantity:      quantity,
		Rarity:        rarity,
		PickupOrder:   pickup,
		IsFes:         isFes,
	}, true
}

func (c *Container) loadExcludedFixedThingMasterIDs(
	ctx context.Context,
	userID int64,
	master *protocol.GachaMaster,
) (map[int64]struct{}, error) {
	out := make(map[int64]struct{})
	if master.GachaType != protocol.GachaTypes_NotPossessedRare4Fixed {
		return out, nil
	}
	var ids []int64
	var err error
	switch master.CardType {
	case protocol.GachaCardTypes_Character:
		err = c.DB.WithContext(ctx).Table("character_instances").
			Where("user_id = ?", userID).
			Distinct("character_master_id").
			Pluck("character_master_id", &ids).Error
	case protocol.GachaCardTypes_Poster:
		err = c.DB.WithContext(ctx).Table("poster_instances").
			Where("user_id = ?", userID).
			Distinct("poster_master_id").
			Pluck("poster_master_id", &ids).Error
	default:
		return nil, &GachaRejectedError{Reason: "invalid_gacha_card_type", StatusCode: 400}
	}
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out, nil
}

func gachaNormalEmissionFlags(master *protocol.GachaMaster, md *protocol.MasterDatabase) protocol.GachaEmissionFlags {
	var flags protocol.GachaEmissionFlags
	for _, thing := range master.Things {
		if thing == nil || thing.ThingId <= 0 {
			continue
		}
		candidate, ok := gachaCandidateFromThing(md, thing)
		if !ok {
			continue
		}
		switch candidate.Rarity {
		case 2:
			flags |= protocol.GachaEmissionFlags_Rare2
		case 3:
			flags |= protocol.GachaEmissionFlags_Rare3
		case 4:
			flags |= protocol.GachaEmissionFlags_Rare4
		}
	}
	return flags
}

func gachaFixedEmissionFlags(
	md *protocol.MasterDatabase,
	master *protocol.GachaMaster,
	normal protocol.GachaEmissionFlags,
) protocol.GachaEmissionFlags {
	includesRare2 := normal&protocol.GachaEmissionFlags_Rare2 != 0
	hasFixedDetail := false
	for _, detail := range master.GachaDetails {
		if detail != nil && detail.FixedPrizeCount > 0 {
			hasFixedDetail = true
			break
		}
	}
	if gachaIsHighestRarityFixed(master) || gachaIsStepFiveMaster(md, master.Id) {
		return normal & protocol.GachaEmissionFlags_Rare4
	}
	if includesRare2 && hasFixedDetail {
		return normal & (protocol.GachaEmissionFlags_Rare3 | protocol.GachaEmissionFlags_Rare4)
	}
	return normal
}

func gachaIsHighestRarityFixed(master *protocol.GachaMaster) bool {
	return master.GachaType == protocol.GachaTypes_Rare4Fixed ||
		master.GachaType == protocol.GachaTypes_NotPossessedRare4Fixed ||
		master.GachaType == protocol.GachaTypes_ReRoll
}

func gachaIsHighestRarityRateDoubled(master *protocol.GachaMaster) bool {
	return master.GachaType == protocol.GachaTypes_SpecialTicket &&
		strings.Contains(master.Name, "確率2倍")
}

func gachaForcesSingleGuarantee(master *protocol.GachaMaster) bool {
	return gachaIsHighestRarityFixed(master)
}

func gachaIsStepFiveMaster(md *protocol.MasterDatabase, gachaMasterID int64) bool {
	if md == nil || md.StepupGachaGroupMaster == nil {
		return false
	}
	for _, group := range md.StepupGachaGroupMaster.All() {
		for _, entry := range group.StepupGachas {
			if entry != nil && entry.Step == 5 && entry.GachaMasterId == gachaMasterID {
				return true
			}
		}
	}
	return false
}

func gachaIncludesRarity(flags protocol.GachaEmissionFlags, rarity int) bool {
	switch rarity {
	case 2:
		return flags&protocol.GachaEmissionFlags_Rare2 != 0
	case 3:
		return flags&protocol.GachaEmissionFlags_Rare3 != 0
	case 4:
		return flags&protocol.GachaEmissionFlags_Rare4 != 0
	default:
		return false
	}
}

func gachaIsPickup(catalog *gachaCatalog, candidate gachaCandidate) bool {
	if candidate.PickupOrder != nil {
		return true
	}
	_, ok := catalog.SelectedThings[candidate.GachaThingID]
	return ok
}

func gachaResolveFixedCandidates(catalog *gachaCatalog, candidates []gachaCandidate) []gachaCandidate {
	fixed := make([]gachaCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if !gachaIncludesRarity(catalog.FixedFlags, candidate.Rarity) {
			continue
		}
		if _, excluded := catalog.ExcludedFixed[candidate.ThingMasterID]; excluded {
			continue
		}
		if catalog.PickupSelection != nil && catalog.PickupSelection.FixedPrizePickupOnly {
			if _, selected := catalog.SelectedThings[candidate.GachaThingID]; !selected {
				continue
			}
		}
		fixed = append(fixed, candidate)
	}
	if len(fixed) == 0 && len(catalog.ExcludedFixed) > 0 {
		for _, candidate := range candidates {
			if gachaIncludesRarity(catalog.FixedFlags, candidate.Rarity) {
				fixed = append(fixed, candidate)
			}
		}
	}
	if len(fixed) == 0 {
		return append([]gachaCandidate(nil), candidates...)
	}
	return fixed
}

func gachaBaseRarityProbability(master *protocol.GachaMaster, cardType protocol.GachaCardTypes, rarity int) float64 {
	doubled := gachaIsHighestRarityRateDoubled(master)
	switch cardType {
	case protocol.GachaCardTypes_Character:
		if doubled {
			switch rarity {
			case 2:
				return 70
			case 3:
				return 20
			case 4:
				return 10
			}
		}
		switch rarity {
		case 2:
			return 75
		case 3:
			return 20
		case 4:
			return 5
		}
	case protocol.GachaCardTypes_Poster:
		if doubled {
			switch rarity {
			case 2:
				return 76
			case 3:
				return 16
			case 4:
				return 8
			}
		}
		switch rarity {
		case 2:
			return 80
		case 3:
			return 16
		case 4:
			return 4
		}
	}
	return 0
}

func gachaPickupProbability(cardType protocol.GachaCardTypes) float64 {
	switch cardType {
	case protocol.GachaCardTypes_Character:
		return 1.5
	case protocol.GachaCardTypes_Poster:
		return 1.2
	default:
		return 0
	}
}

func gachaCreateProbabilityDistribution(catalog *gachaCatalog, guaranteed bool) ([]gachaCandidateProbability, error) {
	candidates := catalog.Candidates
	if guaranteed {
		candidates = gachaResolveFixedCandidates(catalog, candidates)
		if catalog.Master.GachaType == protocol.GachaTypes_Rare4Fixed ||
			catalog.Master.GachaType == protocol.GachaTypes_NotPossessedRare4Fixed {
			rare4 := make([]gachaCandidate, 0)
			for _, candidate := range candidates {
				if candidate.Rarity == 4 {
					rare4 = append(rare4, candidate)
				}
			}
			if len(rare4) > 0 {
				candidates = rare4
			}
		}
	}
	if len(candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_probability", StatusCode: 400}
	}
	if catalog.Master.CardType != protocol.GachaCardTypes_Character &&
		catalog.Master.CardType != protocol.GachaCardTypes_Poster {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_card_type", StatusCode: 400}
	}
	groups := make(map[int][]gachaCandidate)
	rarityProbability := make(map[int]float64)
	for _, candidate := range candidates {
		groups[candidate.Rarity] = append(groups[candidate.Rarity], candidate)
		rarityProbability[candidate.Rarity] = gachaBaseRarityProbability(catalog.Master, catalog.Master.CardType, candidate.Rarity)
	}
	if guaranteed && len(rarityProbability) > 0 {
		sum := 0.0
		minimumRarity := math.MaxInt
		for rarity, probability := range rarityProbability {
			sum += probability
			if rarity < minimumRarity {
				minimumRarity = rarity
			}
		}
		if missing := math.Max(0, 100-sum); missing > 0 {
			rarityProbability[minimumRarity] += missing
		}
	}
	rawWeights := make(map[int64]float64, len(candidates))
	byThingID := make(map[int64]gachaCandidate, len(candidates))
	for rarity, group := range groups {
		probability := rarityProbability[rarity]
		pickupCandidates := make([]gachaCandidate, 0)
		ordinaryCandidates := make([]gachaCandidate, 0)
		for _, candidate := range group {
			byThingID[candidate.GachaThingID] = candidate
			if gachaIsPickup(catalog, candidate) {
				pickupCandidates = append(pickupCandidates, candidate)
			} else {
				ordinaryCandidates = append(ordinaryCandidates, candidate)
			}
		}
		pickupProbability := 0.0
		if rarity == 4 && len(pickupCandidates) > 0 {
			pickupProbability = math.Min(probability, gachaPickupProbability(catalog.Master.CardType))
		}
		ordinaryProbability := probability - pickupProbability
		if len(pickupCandidates) > 0 {
			weight := pickupProbability / float64(len(pickupCandidates))
			if len(ordinaryCandidates) == 0 {
				weight = probability / float64(len(pickupCandidates))
			}
			for _, candidate := range pickupCandidates {
				rawWeights[candidate.GachaThingID] = weight
			}
		}
		if len(ordinaryCandidates) > 0 {
			weight := ordinaryProbability / float64(len(ordinaryCandidates))
			for _, candidate := range ordinaryCandidates {
				rawWeights[candidate.GachaThingID] = weight
			}
		}
	}
	totalWeight := 0.0
	for _, weight := range rawWeights {
		totalWeight += weight
	}
	if totalWeight <= 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_probability", StatusCode: 400}
	}
	out := make([]gachaCandidateProbability, 0, len(rawWeights))
	for id, weight := range rawWeights {
		out = append(out, gachaCandidateProbability{
			Candidate:   byThingID[id],
			Probability: weight * 100 / totalWeight,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Candidate.GachaThingID < out[j].Candidate.GachaThingID
	})
	return out, nil
}

func gachaDrawCandidateFromDistribution(distribution []gachaCandidateProbability) gachaCandidate {
	roll := randomUnitFloat() * 100
	cumulative := 0.0
	for _, entry := range distribution {
		cumulative += entry.Probability
		if roll < cumulative {
			return entry.Candidate
		}
	}
	return distribution[len(distribution)-1].Candidate
}

func gachaDrawCandidates(catalog *gachaCatalog, detail *protocol.GachaDetailMaster, currentRollCount int64) ([]gachaDrawCandidate, error) {
	prizeCount := int(detail.PrizeCount)
	if prizeCount <= 0 || len(catalog.Candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_lineup", StatusCode: 400}
	}
	if catalog.PickupSelection != nil {
		selectedCount := len(catalog.SelectedThings)
		minimum := int(catalog.PickupSelection.MinSelectCount)
		maximum := int(catalog.PickupSelection.MaxSelectCount)
		if minimum <= 0 || maximum < minimum || selectedCount < minimum || selectedCount > maximum {
			return nil, &GachaRejectedError{Reason: "pickup_selection_required", StatusCode: 400}
		}
		for selectedID := range catalog.SelectedThings {
			found := false
			for _, candidate := range catalog.Candidates {
				if candidate.GachaThingID == selectedID {
					found = true
					break
				}
			}
			if !found {
				return nil, &GachaRejectedError{Reason: "pickup_selection_required", StatusCode: 400}
			}
		}
	}
	fixedCount := int(detail.FixedPrizeCount)
	if fixedCount == 0 && prizeCount == 1 && gachaForcesSingleGuarantee(catalog.Master) {
		fixedCount = 1
	}
	if fixedCount < 0 {
		fixedCount = 0
	}
	if fixedCount > prizeCount {
		fixedCount = prizeCount
	}
	normal, err := gachaCreateProbabilityDistribution(catalog, false)
	if err != nil {
		return nil, err
	}
	fixed, err := gachaCreateProbabilityDistribution(catalog, true)
	if err != nil {
		return nil, err
	}
	drawn := make([]gachaDrawCandidate, 0, prizeCount)
	for index := 0; index < prizeCount; index++ {
		isGuaranteed := index >= prizeCount-fixedCount
		distribution := normal
		if isGuaranteed {
			distribution = fixed
		}
		candidate := gachaDrawCandidateFromDistribution(distribution)
		if gachaIsPickup(catalog, candidate) && candidate.PickupOrder == nil {
			zero := int32(0)
			candidate.PickupOrder = &zero
		}
		drawn = append(drawn, gachaDrawCandidate{Candidate: candidate, IsGuaranteed: isGuaranteed})
	}
	cycleRollCount := currentRollCount % gachaPickupGuaranteeRollCount
	if cycleRollCount+int64(prizeCount) >= gachaPickupGuaranteeRollCount {
		pickupCandidates := gachaResolvePickupGuaranteeCandidates(catalog)
		if len(pickupCandidates) > 0 {
			candidate := pickupCandidates[randomIndex(len(pickupCandidates))]
			if candidate.PickupOrder == nil {
				zero := int32(0)
				candidate.PickupOrder = &zero
			}
			drawn[len(drawn)-1] = gachaDrawCandidate{Candidate: candidate, IsGuaranteed: true}
		}
	}
	return drawn, nil
}

func gachaResolvePickupGuaranteeCandidates(catalog *gachaCatalog) []gachaCandidate {
	pickupCandidates := make([]gachaCandidate, 0)
	if len(catalog.SelectedThings) > 0 {
		for _, candidate := range catalog.Candidates {
			if _, selected := catalog.SelectedThings[candidate.GachaThingID]; selected {
				pickupCandidates = append(pickupCandidates, candidate)
			}
		}
	} else {
		for _, candidate := range catalog.Candidates {
			if candidate.PickupOrder != nil {
				pickupCandidates = append(pickupCandidates, candidate)
			}
		}
	}
	if catalog.Master.GachaType == protocol.GachaTypes_Pickup &&
		catalog.Master.CardType == protocol.GachaCardTypes_Character {
		fesCandidates := make([]gachaCandidate, 0)
		for _, candidate := range catalog.Candidates {
			if candidate.Type == protocol.ThingTypes_Character && candidate.IsFes {
				fesCandidates = append(fesCandidates, candidate)
			}
		}
		if len(fesCandidates) > 0 {
			filtered := make([]gachaCandidate, 0)
			for _, candidate := range pickupCandidates {
				if candidate.IsFes {
					filtered = append(filtered, candidate)
				}
			}
			if len(filtered) == 0 {
				filtered = fesCandidates
			}
			pickupCandidates = filtered
		}
	}
	if len(pickupCandidates) == 0 {
		return nil
	}
	maxRarity := 0
	for _, candidate := range pickupCandidates {
		if candidate.Rarity > maxRarity {
			maxRarity = candidate.Rarity
		}
	}
	out := make([]gachaCandidate, 0, len(pickupCandidates))
	for _, candidate := range pickupCandidates {
		if candidate.Rarity == maxRarity {
			out = append(out, candidate)
		}
	}
	return out
}

func filterGachaDistributionByType(
	distribution []gachaCandidateProbability,
	thingType protocol.ThingTypes,
) []gachaCandidateProbability {
	out := make([]gachaCandidateProbability, 0, len(distribution))
	for _, entry := range distribution {
		if entry.Candidate.Type == thingType {
			out = append(out, entry)
		}
	}
	return out
}

func gachaCharacterRarityProbabilities(distribution []gachaCandidateProbability) []*protocol.CharacterRarityProbability {
	grouped := make(map[protocol.CharacterRarities]float64)
	for _, entry := range distribution {
		grouped[protocol.CharacterRarities(entry.Candidate.Rarity)] += entry.Probability
	}
	rarities := make([]protocol.CharacterRarities, 0, len(grouped))
	for rarity := range grouped {
		rarities = append(rarities, rarity)
	}
	sort.Slice(rarities, func(i, j int) bool { return rarities[i] < rarities[j] })
	out := make([]*protocol.CharacterRarityProbability, 0, len(rarities))
	for _, rarity := range rarities {
		out = append(out, &protocol.CharacterRarityProbability{
			Rarity:      rarity,
			Probability: grouped[rarity] / 100,
		})
	}
	return out
}

func gachaPosterRarityProbabilities(distribution []gachaCandidateProbability) []*protocol.PosterRarityProbability {
	grouped := make(map[protocol.PossessionRarities]float64)
	for _, entry := range distribution {
		grouped[protocol.PossessionRarities(entry.Candidate.Rarity-1)] += entry.Probability
	}
	rarities := make([]protocol.PossessionRarities, 0, len(grouped))
	for rarity := range grouped {
		rarities = append(rarities, rarity)
	}
	sort.Slice(rarities, func(i, j int) bool { return rarities[i] < rarities[j] })
	out := make([]*protocol.PosterRarityProbability, 0, len(rarities))
	for _, rarity := range rarities {
		out = append(out, &protocol.PosterRarityProbability{
			Rarity:      rarity,
			Probability: grouped[rarity] / 100,
		})
	}
	return out
}

func gachaLineupItemProbabilities(distribution []gachaCandidateProbability) []*protocol.GachaLineupItemProbability {
	items := make([]*protocol.GachaLineupItemProbability, 0, len(distribution))
	for _, entry := range distribution {
		items = append(items, &protocol.GachaLineupItemProbability{
			Id:          entry.Candidate.GachaThingID,
			Probability: entry.Probability / 100,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Id < items[j].Id })
	return items
}

func (c *Container) gachaStateJSON(ctx context.Context, userID, masterID int64) (*string, error) {
	var row gachaStateRecord
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND gacha_master_id = ?", userID, masterID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row.StateJSON, nil
}

func (c *Container) ensureGachaStateForUpdate(
	ctx context.Context,
	tx *gorm.DB,
	userID, masterID int64,
	nowMs int64,
) (*gachaStateRecord, error) {
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO gacha_states (
			user_id, gacha_master_id, draw_count, last_draw_at,
			state_json, updated_at, revision
		) VALUES (?, ?, 0, NULL, NULL, ?, 1)
		ON CONFLICT (user_id, gacha_master_id) DO NOTHING
	`, userID, masterID, nowMs).Error; err != nil {
		return nil, err
	}
	var row gachaStateRecord
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND gacha_master_id = ?", userID, masterID).
		First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (c *Container) writeGachaStateAfterDraw(
	ctx context.Context,
	tx *gorm.DB,
	userID, masterID int64,
	state *gachaStateRecord,
	prizeCount int32,
	nowMs int64,
) (int64, error) {
	newCount := state.DrawCount + int64(prizeCount)
	if err := tx.WithContext(ctx).Model(&gachaStateRecord{}).
		Where("user_id = ? AND gacha_master_id = ?", userID, masterID).
		Updates(map[string]any{
			"draw_count":   newCount,
			"last_draw_at": nowMs,
			"updated_at":   nowMs,
			"revision":     gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return 0, err
	}
	return newCount, nil
}

func gachaStateMap(raw *string) map[string]any {
	out := make(map[string]any)
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(*raw), &out); err != nil || out == nil {
		return make(map[string]any)
	}
	return out
}

func gachaSelectedThingIDs(raw *string) []int64 {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*raw), &values); err != nil {
		return nil
	}
	for key, value := range values {
		normalized := strings.ToLower(strings.ReplaceAll(key, "_", ""))
		if normalized != "selectedgachathingids" {
			continue
		}
		var ids []int64
		if err := json.Unmarshal(value, &ids); err == nil {
			return ids
		}
	}
	return nil
}

func (c *Container) readLegacySelectedThings(ctx context.Context, userID, masterID int64) ([]int64, error) {
	var obj model.ProtocolDataObject
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND object_type = ? AND object_key = ?", userID, "gacha_selected_things", strconv.FormatInt(masterID, 10)).
		First(&obj).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []int64
	if err := json.Unmarshal([]byte(obj.PayloadJSON), &ids); err != nil {
		return nil, err
	}
	return ids, nil
}

func (c *Container) currentGachaDrawCount(ctx context.Context, tx *gorm.DB, userID, masterID int64) (int64, error) {
	var row gachaStateRecord
	err := tx.WithContext(ctx).
		Where("user_id = ? AND gacha_master_id = ?", userID, masterID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.DrawCount, nil
}

func (c *Container) validateGachaRollLimits(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	detail *protocol.GachaDetailMaster,
	periodKey string,
) error {
	dailyLimit := int64(0)
	if detail.DailyRollLimit != nil && *detail.DailyRollLimit > 0 {
		dailyLimit = int64(*detail.DailyRollLimit)
	}
	overallLimit := int64(0)
	if detail.OverallRollLimit != nil && *detail.OverallRollLimit > 0 {
		overallLimit = int64(*detail.OverallRollLimit)
	}
	if dailyLimit == 0 && overallLimit == 0 {
		return nil
	}
	var state gachaDetailRollStateRecord
	err := tx.WithContext(ctx).
		Where("user_id = ? AND gacha_detail_master_id = ?", userID, detail.Id).
		First(&state).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if dailyLimit > 0 && state.DailyPeriodKey != nil && *state.DailyPeriodKey == periodKey && state.DailyRollCount >= dailyLimit {
		return &GachaRejectedError{Reason: "daily_roll_limit_reached", StatusCode: 400}
	}
	if overallLimit > 0 && state.OverallRollCount >= overallLimit {
		return &GachaRejectedError{Reason: "overall_roll_limit_reached", StatusCode: 400}
	}
	return nil
}

func (c *Container) consumeGachaCost(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	detail *protocol.GachaDetailMaster,
	nowMs int64,
) (gachaCost, error) {
	if detail.IsFree {
		return gachaCost{}, nil
	}
	ticketID := int64(0)
	if detail.RequiredTicketMItemId != nil {
		ticketID = *detail.RequiredTicketMItemId
	}
	ticketCount := int64(0)
	if detail.RequiredTicketQuantity != nil {
		ticketCount = int64(*detail.RequiredTicketQuantity)
	}
	if ticketID > 0 || ticketCount > 0 {
		if ticketID <= 0 || ticketCount <= 0 {
			return gachaCost{}, &GachaRejectedError{Reason: "ticket_cost_missing", StatusCode: 400}
		}
		var stack gachaShopItemStackRecord
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, itemTypeThing, ticketID).
			First(&stack).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && stack.Quantity < ticketCount {
			return gachaCost{}, &GachaRejectedError{Reason: "insufficient_ticket", StatusCode: 400}
		}
		if err != nil {
			return gachaCost{}, err
		}
		if err := tx.WithContext(ctx).Model(&gachaShopItemStackRecord{}).
			Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, itemTypeThing, ticketID).
			Updates(map[string]any{
				"quantity":   stack.Quantity - ticketCount,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return gachaCost{}, err
		}
		return gachaCost{TicketMasterID: &ticketID, TicketCount: ticketCount}, nil
	}
	paidAmount := int64(0)
	if detail.PaidJewelAmount != nil && *detail.PaidJewelAmount > 0 {
		paidAmount = int64(*detail.PaidJewelAmount)
	}
	if paidAmount > 0 {
		if err := c.deductWallet(ctx, tx, userID, currencyTypeJewel, true, paidAmount, nowMs); err != nil {
			return gachaCost{}, err
		}
		return gachaCost{PaidUsed: paidAmount}, nil
	}
	freeAmount := int64(0)
	if detail.FreeJewelAmount != nil && *detail.FreeJewelAmount > 0 {
		freeAmount = int64(*detail.FreeJewelAmount)
	}
	if freeAmount <= 0 {
		return gachaCost{}, &GachaRejectedError{Reason: "invalid_jewel_cost", StatusCode: 400}
	}
	var wallet model.AssetWallet
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyTypeJewel).
		First(&wallet).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && wallet.PaidAmount+wallet.FreeAmount < freeAmount {
		return gachaCost{}, &GachaRejectedError{Reason: "insufficient_jewel", StatusCode: 400}
	}
	if err != nil {
		return gachaCost{}, err
	}
	freeUsed := minInt64(wallet.FreeAmount, freeAmount)
	paidUsed := freeAmount - freeUsed
	if err := tx.WithContext(ctx).Model(&model.AssetWallet{}).
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyTypeJewel).
		Updates(map[string]any{
			"free_amount": wallet.FreeAmount - freeUsed,
			"paid_amount": wallet.PaidAmount - paidUsed,
			"updated_at":  nowMs,
			"revision":    gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return gachaCost{}, err
	}
	return gachaCost{PaidUsed: paidUsed, FreeUsed: freeUsed}, nil
}

func (c *Container) incrementGachaDetailUsage(
	ctx context.Context,
	tx *gorm.DB,
	userID, detailID int64,
	periodKey string,
	nowMs int64,
) error {
	return tx.WithContext(ctx).Exec(`
		INSERT INTO gacha_detail_roll_states (
			user_id, gacha_detail_master_id, daily_period_key, daily_roll_count,
			overall_roll_count, last_rolled_at, updated_at, revision
		) VALUES (?, ?, ?, 1, 1, ?, ?, 1)
		ON CONFLICT (user_id, gacha_detail_master_id) DO UPDATE SET
			daily_roll_count = CASE
				WHEN gacha_detail_roll_states.daily_period_key = EXCLUDED.daily_period_key
				THEN gacha_detail_roll_states.daily_roll_count + 1
				ELSE 1
			END,
			daily_period_key = EXCLUDED.daily_period_key,
			overall_roll_count = gacha_detail_roll_states.overall_roll_count + 1,
			last_rolled_at = EXCLUDED.last_rolled_at,
			updated_at = EXCLUDED.updated_at,
			revision = gacha_detail_roll_states.revision + 1
	`, userID, detailID, periodKey, nowMs, nowMs).Error
}

func gachaResolveRewardPlan(
	master *protocol.GachaMaster,
	detail *protocol.GachaDetailMaster,
	currentRollCount int64,
	prizeCount int32,
) gachaRewardPlan {
	plan := gachaRewardPlan{
		MasterBonuses: make([]gachaShopThingGrant, 0, len(master.BonusThings)),
		DetailBonuses: make([]gachaShopThingGrant, 0, len(detail.DetailBonusThings)),
		RollBonuses:   make([]gachaShopThingGrant, 0, len(master.RollBonuses)),
	}
	for _, bonus := range master.BonusThings {
		if bonus != nil && bonus.ThingQuantity > 0 {
			plan.MasterBonuses = append(plan.MasterBonuses, gachaShopThingGrant{
				Type:     bonus.ThingType,
				MasterID: bonus.ThingId,
				Quantity: int64(bonus.ThingQuantity) * int64(prizeCount),
			})
		}
	}
	for _, bonus := range detail.DetailBonusThings {
		if bonus != nil && bonus.ThingQuantity > 0 {
			plan.DetailBonuses = append(plan.DetailBonuses, gachaShopThingGrant{
				Type:     bonus.ThingType,
				MasterID: bonus.ThingId,
				Quantity: int64(bonus.ThingQuantity),
			})
		}
	}
	nextRollCount := currentRollCount + int64(prizeCount)
	for _, bonus := range master.RollBonuses {
		if bonus == nil || bonus.RollCount <= 0 ||
			int64(bonus.RollCount) <= currentRollCount || int64(bonus.RollCount) > nextRollCount ||
			bonus.ThingQuantity <= 0 {
			continue
		}
		plan.RollBonuses = append(plan.RollBonuses, gachaShopThingGrant{
			Type:     bonus.ThingType,
			MasterID: bonus.ThingId,
			Quantity: int64(bonus.ThingQuantity),
		})
	}
	return plan
}

func (c *Container) grantGachaRewardPlan(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	plan gachaRewardPlan,
	nowMs int64,
) error {
	all := make([]gachaShopThingGrant, 0, len(plan.MasterBonuses)+len(plan.DetailBonuses)+len(plan.RollBonuses))
	all = append(all, plan.MasterBonuses...)
	all = append(all, plan.DetailBonuses...)
	all = append(all, plan.RollBonuses...)
	for _, reward := range all {
		if _, err := c.grantThing(ctx, tx, userID, md, reward.Type, reward.MasterID, reward.Quantity, nowMs); err != nil {
			return err
		}
	}
	return nil
}

func (c *Container) grantGachaCandidates(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	catalog *gachaCatalog,
	drawn []gachaDrawCandidate,
	nowMs int64,
) ([]*protocol.GachaThingResult, error) {
	out := make([]*protocol.GachaThingResult, 0, len(drawn))
	for _, entry := range drawn {
		candidate := entry.Candidate
		if candidate.Type == protocol.ThingTypes_Character {
			received, additional, err := c.grantGachaCharacter(
				ctx, tx, userID, md, catalog, candidate, nowMs,
			)
			if err != nil {
				return nil, err
			}
			out = append(out, &protocol.GachaThingResult{
				ReceivedThings:           received,
				AdditionalReceivedThings: additional,
			})
			continue
		}
		if candidate.Type == protocol.ThingTypes_Poster {
			result, err := c.grantGachaPoster(
				ctx, tx, userID, md, candidate, nowMs,
			)
			if err != nil {
				return nil, err
			}
			out = append(out, result)
			continue
		}
		received, err := c.grantThing(ctx, tx, userID, md, candidate.Type, candidate.ThingMasterID, int64(candidate.Quantity), nowMs)
		if err != nil {
			return nil, err
		}
		out = append(out, &protocol.GachaThingResult{
			ReceivedThings:           received,
			AdditionalReceivedThings: []*protocol.ReceivedThing{},
		})
	}
	return out, nil
}

func (c *Container) grantGachaCharacter(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	catalog *gachaCatalog,
	candidate gachaCandidate,
	nowMs int64,
) ([]*protocol.ReceivedThing, []*protocol.ReceivedThing, error) {
	acquired, err := c.acquireCharacterInstance(
		ctx, tx, userID, md, candidate.ThingMasterID, nowMs,
	)
	if err != nil {
		return nil, nil, err
	}
	received := make([]*protocol.ReceivedThing, 0, 2)
	if acquired {
		received = append(received, receivedThing(
			protocol.ThingTypes_Character,
			candidate.ThingMasterID,
			int64(candidate.Quantity),
		))
	} else {
		amount := int64(0)
		switch candidate.Rarity {
		case 2:
			amount = 1
		case 3:
			amount = 10
		case 4:
			amount = 100
		}
		if amount <= 0 {
			return nil, nil, &GachaRejectedError{
				Reason:     "character_duplicate_conversion_missing",
				StatusCode: 400,
			}
		}
		if _, err := c.grantThing(
			ctx,
			tx,
			userID,
			md,
			protocol.ThingTypes_Item,
			140000,
			amount,
			nowMs,
		); err != nil {
			return nil, nil, err
		}
		received = append(received, receivedThingWithOriginal(
			protocol.ThingTypes_Item,
			140000,
			amount,
			protocol.ThingTypes_Character,
			candidate.ThingMasterID,
		))
		if candidate.Rarity == 4 {
			daiPieceID := findCharacterPieceItemMasterID(
				md,
				candidate.ThingMasterID,
				protocol.TalentBloomItemTypes_ActorDaiPiece,
			)
			if daiPieceID > 0 {
				if _, err := c.grantThing(
					ctx,
					tx,
					userID,
					md,
					protocol.ThingTypes_Item,
					daiPieceID,
					40,
					nowMs,
				); err != nil {
					return nil, nil, err
				}
				received = append(received, receivedThingWithOriginal(
					protocol.ThingTypes_Item,
					daiPieceID,
					40,
					protocol.ThingTypes_Character,
					candidate.ThingMasterID,
				))
			}
		}
	}

	additional := make([]*protocol.ReceivedThing, 0, 1)
	if candidate.Rarity == 4 &&
		catalog.Master.CardType == protocol.GachaCardTypes_Character {
		pieceID := findCharacterPieceItemMasterID(
			md,
			candidate.ThingMasterID,
			protocol.TalentBloomItemTypes_ActorPiece,
		)
		if pieceID > 0 {
			amount := int64(100)
			if candidate.PickupOrder != nil {
				amount = 400
			}
			items, err := c.grantThing(
				ctx,
				tx,
				userID,
				md,
				protocol.ThingTypes_Item,
				pieceID,
				amount,
				nowMs,
			)
			if err != nil {
				return nil, nil, err
			}
			additional = append(additional, items...)
		}
	}
	return received, additional, nil
}

func (c *Container) grantGachaPoster(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	candidate gachaCandidate,
	nowMs int64,
) (*protocol.GachaThingResult, error) {
	primary, additional, wasNew, costumeMasterID, err := c.grantPosterCopy(
		ctx, tx, userID, md, candidate.ThingMasterID, nowMs,
	)
	if err != nil {
		return nil, err
	}
	if wasNew {
		for copyIndex := int64(1); copyIndex < int64(candidate.Quantity); copyIndex++ {
			if _, _, _, _, err := c.grantPosterCopy(
				ctx, tx, userID, md, candidate.ThingMasterID, nowMs,
			); err != nil {
				return nil, err
			}
		}
		return &protocol.GachaThingResult{
			ReceivedThings: []*protocol.ReceivedThing{
				receivedThing(
					protocol.ThingTypes_Poster,
					candidate.ThingMasterID,
					int64(candidate.Quantity),
				),
			},
			AdditionalReceivedThings: []*protocol.ReceivedThing{},
			MovieCostumeMasterId:     costumeMasterID,
		}, nil
	}
	if primary.Type == protocol.ThingTypes_Poster && primary.AfterPhase != nil {
		primary.Quantity = candidate.Quantity
	}
	return &protocol.GachaThingResult{
		ReceivedThings:           []*protocol.ReceivedThing{primary},
		AdditionalReceivedThings: additional,
		MovieCostumeMasterId:     costumeMasterID,
	}, nil
}

func gachaBuildRollResult(
	detailID int64,
	results []*protocol.GachaThingResult,
	plan gachaRewardPlan,
) *protocol.GachaRollResult {
	return &protocol.GachaRollResult{
		MGachaMasterId:            detailID,
		ReceivedThings:            results,
		ReceivedBonusThings:       gachaPlanReceivedThings(plan.MasterBonuses),
		ReceivedDetailBonusThings: gachaPlanReceivedThings(plan.DetailBonuses),
		ReceivedRollBonusThings:   gachaPlanReceivedThings(plan.RollBonuses),
	}
}

func gachaPlanReceivedThings(requests []gachaShopThingGrant) []*protocol.ReceivedThing {
	if len(requests) == 0 {
		return []*protocol.ReceivedThing{}
	}
	type key struct {
		Type     protocol.ThingTypes
		MasterID int64
	}
	order := make([]key, 0, len(requests))
	totals := make(map[key]int64, len(requests))
	for _, request := range requests {
		key := key{Type: request.Type, MasterID: request.MasterID}
		if _, ok := totals[key]; !ok {
			order = append(order, key)
		}
		totals[key] += request.Quantity
	}
	out := make([]*protocol.ReceivedThing, 0, len(order))
	for _, key := range order {
		out = append(out, receivedThing(key.Type, key.MasterID, totals[key]))
	}
	return out
}

func (c *Container) insertGachaDraw(
	ctx context.Context,
	tx *gorm.DB,
	operationID string,
	userID, gachaMasterID, detailID int64,
	prizeCount int32,
	cost gachaCost,
	drawn []gachaDrawCandidate,
	result *protocol.GachaRollResult,
	nowMs int64,
) error {
	resultRaw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	requestRaw, _ := json.Marshal(map[string]any{"gachaDetailMasterId": detailID})
	resultJSON := string(resultRaw)
	requestJSON := string(requestRaw)
	draw := gachaDrawRecord{
		OperationID:         operationID,
		UserID:              userID,
		GachaMasterID:       gachaMasterID,
		GachaDetailMasterID: detailID,
		DrawCount:           int64(prizeCount),
		PaidCurrencyUsed:    cost.PaidUsed,
		FreeCurrencyUsed:    cost.FreeUsed,
		TicketMasterID:      cost.TicketMasterID,
		TicketCount:         cost.TicketCount,
		CreatedAt:           nowMs,
		RequestJSON:         &requestJSON,
		ResultJSON:          &resultJSON,
	}
	if err := tx.WithContext(ctx).Create(&draw).Error; err != nil {
		return err
	}
	rows := make([]gachaDrawResultRecord, 0, len(drawn))
	for index, entry := range drawn {
		rarity := int32(entry.Candidate.Rarity)
		rows = append(rows, gachaDrawResultRecord{
			DrawID:         draw.ID,
			Sequence:       int32(index + 1),
			ResultType:     int32(entry.Candidate.Type),
			ResultMasterID: entry.Candidate.ThingMasterID,
			Rarity:         &rarity,
			IsGuaranteed:   entry.IsGuaranteed,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.WithContext(ctx).Create(&rows).Error
}

func (c *Container) gachaMasterAvailable(
	ctx context.Context,
	userID int64,
	md *protocol.MasterDatabase,
	master *protocol.GachaMaster,
	nowMs int64,
) (bool, error) {
	if !gachaMasterDateActive(master, time.UnixMilli(nowMs).UTC()) {
		return false, nil
	}
	switch master.UnlockType {
	case protocol.GachaUnlockTypes_None:
		return true, nil
	case protocol.GachaUnlockTypes_TimeLimitedControl:
		if master.UnlockValue == nil || *master.UnlockValue <= 0 {
			return false, nil
		}
		var active bool
		if err := c.DB.WithContext(ctx).Raw(`
			SELECT EXISTS (
				SELECT 1 FROM user_time_limited_controls
				WHERE user_id = ? AND control_master_id = ? AND expired_at > ?
			)
		`, userID, *master.UnlockValue, nowMs).Scan(&active).Error; err != nil {
			return false, err
		}
		return active, nil
	case protocol.GachaUnlockTypes_GachaComplete:
		if master.UnlockValue == nil || *master.UnlockValue <= 0 || md.GachaMaster == nil {
			return false, nil
		}
		prerequisite, ok := md.GachaMaster.Find(*master.UnlockValue)
		if !ok {
			return false, nil
		}
		hasOverallLimit := false
		for _, detail := range prerequisite.GachaDetails {
			if detail == nil || detail.OverallRollLimit == nil || *detail.OverallRollLimit <= 0 {
				continue
			}
			hasOverallLimit = true
			count, err := c.gachaOverallRollCount(ctx, userID, detail.Id)
			if err != nil {
				return false, err
			}
			if count < int64(*detail.OverallRollLimit) {
				return false, nil
			}
		}
		if hasOverallLimit {
			return true, nil
		}
		raw, err := c.gachaStateJSON(ctx, userID, prerequisite.Id)
		if err != nil {
			return false, err
		}
		return gachaStateHasCompletion(raw), nil
	default:
		return false, nil
	}
}

func gachaMasterDateActive(master *protocol.GachaMaster, now time.Time) bool {
	if !master.StartDate.IsZero() && now.Before(master.StartDate) {
		return false
	}
	if master.EndDate.IsZero() || !now.Before(master.EndDate) {
		return false
	}
	return true
}

func gachaStateHasCompletion(raw *string) bool {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return false
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(*raw), &values); err != nil {
		return false
	}
	for key, value := range values {
		normalized := strings.ToLower(strings.ReplaceAll(key, "_", ""))
		switch normalized {
		case "completed", "iscompleted", "gachacompleted":
			switch completed := value.(type) {
			case bool:
				if completed {
					return true
				}
			case float64:
				if completed == 1 {
					return true
				}
			}
		case "status", "state":
			if text, ok := value.(string); ok &&
				(strings.EqualFold(text, "complete") || strings.EqualFold(text, "completed")) {
				return true
			}
		}
	}
	return false
}

func (c *Container) gachaDailyRollCount(ctx context.Context, userID, detailID int64, periodKey string) (int64, error) {
	var row gachaDetailRollStateRecord
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND gacha_detail_master_id = ?", userID, detailID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if row.DailyPeriodKey == nil || *row.DailyPeriodKey != periodKey {
		return 0, nil
	}
	return row.DailyRollCount, nil
}

func (c *Container) gachaOverallRollCount(ctx context.Context, userID, detailID int64) (int64, error) {
	var row gachaDetailRollStateRecord
	err := c.DB.WithContext(ctx).
		Where("user_id = ? AND gacha_detail_master_id = ?", userID, detailID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.OverallRollCount, nil
}

func (c *Container) gachaCurrentStepMasters(
	ctx context.Context,
	userID int64,
	md *protocol.MasterDatabase,
	active map[int64]*protocol.GachaMaster,
) (map[int64]bool, map[int64]bool) {
	groupedIDs := make(map[int64]bool)
	currentIDs := make(map[int64]bool)
	if md == nil || md.StepupGachaGroupMaster == nil {
		return groupedIDs, currentIDs
	}
	entries := make([]*protocol.StepupGachaMaster, 0)
	for _, group := range md.StepupGachaGroupMaster.All() {
		for _, entry := range group.StepupGachas {
			if entry != nil && entry.GachaMasterId > 0 && entry.Step > 0 {
				entries = append(entries, entry)
			}
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Step < entries[j].Step
	})
	for _, entry := range entries {
		groupedIDs[entry.GachaMasterId] = true
	}
	for _, entry := range entries {
		master, ok := active[entry.GachaMasterId]
		if !ok {
			continue
		}
		hasCompletionLimit := false
		completed := true
		for _, detail := range master.GachaDetails {
			if detail == nil || detail.OverallRollLimit == nil || *detail.OverallRollLimit <= 0 {
				continue
			}
			hasCompletionLimit = true
			count, err := c.gachaOverallRollCount(ctx, userID, detail.Id)
			if err != nil || count < int64(*detail.OverallRollLimit) {
				completed = false
				break
			}
		}
		if !hasCompletionLimit || !completed {
			currentIDs[entry.GachaMasterId] = true
			break
		}
	}
	return groupedIDs, currentIDs
}

func gachaDailyPeriodKey(now time.Time) string {
	return "daily:" + now.UTC().Add(-5*time.Hour).Format("2006-01-02")
}

func resolveShopPurchaseDefinition(md *protocol.MasterDatabase, masterID int64) (*shopPurchaseDefinition, error) {
	if md == nil || md.JewelShopItemMaster == nil {
		return nil, &ShopRejectedError{Reason: "shop_item_not_found", StatusCode: 400}
	}
	master, ok := md.JewelShopItemMaster.Find(masterID)
	if !ok || master.Id <= 0 {
		return nil, &ShopRejectedError{Reason: "shop_item_not_found", StatusCode: 400}
	}
	purchaseType := master.PurchaseType
	if purchaseType < protocol.ShopPurchaseTypes_Paid || purchaseType > protocol.ShopPurchaseTypes_FreeJewel {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	replaceType := protocol.ShopReplaceTypes_None
	if master.ReplaceTypes != nil {
		replaceType = *master.ReplaceTypes
	}
	if replaceType < protocol.ShopReplaceTypes_None || replaceType > protocol.ShopReplaceTypes_DailyPassExpired {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	if master.ShopItemType != protocol.ShopItemTypes_None &&
		master.ShopItemType != protocol.ShopItemTypes_MultiLiveDropBoost &&
		master.ShopItemType != protocol.ShopItemTypes_MultiLiveDropLimitUp {
		return nil, &ShopRejectedError{Reason: "unsupported_shop_item_type", StatusCode: 400}
	}
	if (master.ShopItemType == protocol.ShopItemTypes_MultiLiveDropBoost ||
		master.ShopItemType == protocol.ShopItemTypes_MultiLiveDropLimitUp) &&
		(master.ShopItemValue == nil || *master.ShopItemValue <= 0 ||
			md.MultiLiveScheduleMaster == nil) {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	if master.ShopItemType == protocol.ShopItemTypes_MultiLiveDropBoost ||
		master.ShopItemType == protocol.ShopItemTypes_MultiLiveDropLimitUp {
		if _, ok := md.MultiLiveScheduleMaster.Find(*master.ShopItemValue); !ok {
			return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
		}
	}
	purchaseValue := int64(0)
	if master.PurchaseValue != nil {
		purchaseValue = int64(*master.PurchaseValue)
	}
	purchaseLimit := int64(0)
	if master.PurchaseLimit != nil {
		purchaseLimit = int64(*master.PurchaseLimit)
	}
	givePaidJewel := int64(0)
	if master.GivePaidJewel != nil {
		givePaidJewel = int64(*master.GivePaidJewel)
	}
	if purchaseValue < 0 || purchaseLimit < 0 || givePaidJewel < 0 {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	lineup := make([]gachaShopThingGrant, 0, len(master.Lineup))
	for _, thing := range master.Lineup {
		if thing == nil || thing.ThingQuantity <= 0 ||
			!gachaShopSupportsThing(md, thing.ThingType, thing.ThingId, int64(thing.ThingQuantity)) {
			return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
		}
		lineup = append(lineup, gachaShopThingGrant{
			Type:     thing.ThingType,
			MasterID: thing.ThingId,
			Quantity: int64(thing.ThingQuantity),
			LineupID: thing.Id,
		})
	}
	sort.SliceStable(lineup, func(i, j int) bool {
		return lineup[i].LineupID < lineup[j].LineupID
	})
	if len(lineup) == 0 && givePaidJewel <= 0 {
		return nil, &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	return &shopPurchaseDefinition{
		Master:        &master,
		PurchaseType:  purchaseType,
		PurchaseValue: purchaseValue,
		PurchaseLimit: purchaseLimit,
		ReplaceType:   replaceType,
		Lineup:        lineup,
		GivePaidJewel: givePaidJewel,
	}, nil
}

func validateShopPurchaseAvailability(master *protocol.JewelShopItemMaster, now time.Time) error {
	if master.StartDate != nil && !master.StartDate.IsZero() && now.Before(*master.StartDate) {
		return &ShopRejectedError{Reason: "not_started", StatusCode: 400}
	}
	if master.EndDate != nil && !master.EndDate.IsZero() && !now.Before(*master.EndDate) {
		return &ShopRejectedError{Reason: "expired", StatusCode: 400}
	}
	if strings.TrimSpace(master.CanPurchaseDayOfWeek) == "" {
		return nil
	}
	tokens := strings.FieldsFunc(master.CanPurchaseDayOfWeek, func(r rune) bool {
		return r == ',' || r == '|' || r == ';' || r == ' '
	})
	weekday := now.UTC().Weekday().String()
	for _, token := range tokens {
		if strings.EqualFold(token, weekday) {
			return nil
		}
	}
	return &ShopRejectedError{Reason: "day_of_week", StatusCode: 400}
}

func (c *Container) validateShopPurchaseUnlock(
	ctx context.Context,
	userID int64,
	master *protocol.JewelShopItemMaster,
) error {
	if master.UnlockType == nil || *master.UnlockType == 0 {
		return nil
	}
	if master.UnlockValue == nil || *master.UnlockValue <= 0 {
		return &ShopRejectedError{Reason: "unlock_condition", StatusCode: 400}
	}
	switch *master.UnlockType {
	case protocol.JewelShopUnlockTypes_RateReached:
		var playerRate float64
		if err := c.DB.WithContext(ctx).Table("user_profiles").
			Where("user_id = ?", userID).
			Pluck("player_rate", &playerRate).Error; err != nil {
			return err
		}
		if playerRate < float64(*master.UnlockValue) {
			return &ShopRejectedError{Reason: "unlock_condition", StatusCode: 400}
		}
	case protocol.JewelShopUnlockTypes_PlayerRank:
		var playerRank int32
		if err := c.DB.WithContext(ctx).Table("user_profiles").
			Where("user_id = ?", userID).
			Pluck("player_rank", &playerRank).Error; err != nil {
			return err
		}
		if int64(playerRank) < *master.UnlockValue {
			return &ShopRejectedError{Reason: "unlock_condition", StatusCode: 400}
		}
	default:
		return &ShopRejectedError{Reason: "unsupported_unlock_type", StatusCode: 400}
	}
	return nil
}

func resolveShopPurchasePeriod(replaceType protocol.ShopReplaceTypes, now time.Time) (shopPurchasePeriod, error) {
	shifted := now.In(core.JST).Add(-5 * time.Hour)
	date := time.Date(shifted.Year(), shifted.Month(), shifted.Day(), 0, 0, 0, 0, core.JST)
	switch replaceType {
	case protocol.ShopReplaceTypes_None:
		return shopPurchasePeriod{PeriodKey: "all"}, nil
	case protocol.ShopReplaceTypes_Daily:
		next := date.AddDate(0, 0, 1).Add(5 * time.Hour).UTC().UnixMilli()
		return shopPurchasePeriod{PeriodKey: "daily:" + date.Format("2006-01-02"), RepurchaseAt: &next}, nil
	case protocol.ShopReplaceTypes_Weekly:
		daysSinceMonday := (int(date.Weekday()) + 6) % 7
		start := date.AddDate(0, 0, -daysSinceMonday)
		next := start.AddDate(0, 0, 7).Add(5 * time.Hour).UTC().UnixMilli()
		year, week := date.ISOWeek()
		return shopPurchasePeriod{
			PeriodKey:    fmt.Sprintf("weekly:%04d-W%02d", year, week),
			RepurchaseAt: &next,
		}, nil
	case protocol.ShopReplaceTypes_Monthly:
		monthStart := time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, core.JST)
		next := monthStart.AddDate(0, 1, 0).Add(5 * time.Hour).UTC().UnixMilli()
		return shopPurchasePeriod{
			PeriodKey:    fmt.Sprintf("monthly:%04d-%02d", date.Year(), int(date.Month())),
			RepurchaseAt: &next,
		}, nil
	case protocol.ShopReplaceTypes_DailyPassExpired:
		return shopPurchasePeriod{}, &ShopRejectedError{Reason: "unsupported_replace_type", StatusCode: 400}
	default:
		return shopPurchasePeriod{}, &ShopRejectedError{Reason: "unsupported_replace_type", StatusCode: 400}
	}
}

func (c *Container) ensureUserJewelShopState(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	definition *shopPurchaseDefinition,
	period shopPurchasePeriod,
	nowMs int64,
) (*userJewelShopStateRecord, error) {
	protocolID := int64(0)
	if err := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(MAX(protocol_object_id), 0) + 1
		FROM user_jewel_shop_states WHERE user_id = ?
	`, userID).Scan(&protocolID).Error; err != nil {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO user_jewel_shop_states (
			user_id, jewel_shop_item_master_id, protocol_object_id,
			current_period_key, purchase_count, total_purchase_count,
			repurchase_at, updated_at, revision
		) VALUES (?, ?, ?, ?, 0, 0, ?, ?, 1)
		ON CONFLICT (user_id, jewel_shop_item_master_id) DO NOTHING
	`, userID, definition.Master.Id, protocolID, period.PeriodKey, period.RepurchaseAt, nowMs).Error; err != nil {
		return nil, err
	}
	var state userJewelShopStateRecord
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND jewel_shop_item_master_id = ?", userID, definition.Master.Id).
		First(&state).Error; err != nil {
		return nil, err
	}
	if state.CurrentPeriodKey != period.PeriodKey {
		purchaseCount := int32(0)
		if state.RepurchaseAt != nil && *state.RepurchaseAt > nowMs {
			purchaseCount = state.PurchaseCount
		}
		if err := tx.WithContext(ctx).Model(&userJewelShopStateRecord{}).
			Where("user_id = ? AND jewel_shop_item_master_id = ?", userID, definition.Master.Id).
			Updates(map[string]any{
				"current_period_key": period.PeriodKey,
				"purchase_count":     purchaseCount,
				"repurchase_at":      period.RepurchaseAt,
				"updated_at":         nowMs,
				"revision":           gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, err
		}
		state.CurrentPeriodKey = period.PeriodKey
		state.PurchaseCount = purchaseCount
		state.RepurchaseAt = period.RepurchaseAt
	}
	return &state, nil
}

func (c *Container) deductWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
	paid bool,
	amount int64,
	nowMs int64,
) error {
	if amount < 0 {
		return &ShopRejectedError{Reason: "invalid_cost", StatusCode: 400}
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

func (c *Container) deductShopWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	paid bool,
	amount, nowMs int64,
) error {
	err := c.deductWallet(ctx, tx, userID, currencyTypeJewel, paid, amount, nowMs)
	var rejected *GachaRejectedError
	if errors.As(err, &rejected) {
		return &ShopRejectedError{
			Reason:     rejected.Reason,
			StatusCode: rejected.StatusCode,
		}
	}
	return err
}

func (c *Container) addWallet(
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

func (c *Container) applyShopItemEffects(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	master *protocol.JewelShopItemMaster,
	nowMs int64,
) error {
	if master.ShopItemType != protocol.ShopItemTypes_MultiLiveDropBoost &&
		master.ShopItemType != protocol.ShopItemTypes_MultiLiveDropLimitUp {
		return nil
	}
	if master.ShopItemValue == nil || *master.ShopItemValue <= 0 {
		return &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	scheduleID := *master.ShopItemValue
	if md == nil || md.MultiLiveScheduleMaster == nil {
		return &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	if _, ok := md.MultiLiveScheduleMaster.Find(scheduleID); !ok {
		return &ShopRejectedError{Reason: "invalid_master", StatusCode: 400}
	}
	switch master.ShopItemType {
	case protocol.ShopItemTypes_MultiLiveDropBoost:
		var expiresAt *int64
		if master.EndDate != nil && !master.EndDate.IsZero() {
			value := master.EndDate.UnixMilli()
			expiresAt = &value
		}
		stateJSON := `{"source":"jewel_shop","effect":"multi_live_drop_boost"}`
		return tx.WithContext(ctx).Exec(`
			INSERT INTO user_bonuses (
				user_id, bonus_type, bonus_master_id, value,
				current_login_count, created_at,
				expires_at, state_json, updated_at, revision
			) VALUES (?, 4, ?, 1, 0, ?, ?, ?::jsonb, ?, 1)
			ON CONFLICT (user_id, bonus_type, bonus_master_id) DO UPDATE SET
				value = GREATEST(user_bonuses.value, 1),
				expires_at = COALESCE(EXCLUDED.expires_at, user_bonuses.expires_at),
				state_json = EXCLUDED.state_json,
				updated_at = EXCLUDED.updated_at,
				revision = user_bonuses.revision + 1
		`, userID, scheduleID, nowMs, expiresAt, stateJSON, nowMs).Error
	case protocol.ShopItemTypes_MultiLiveDropLimitUp:
		periodKey := fmt.Sprintf("schedule:%d", scheduleID)
		return tx.WithContext(ctx).Exec(`
			INSERT INTO live_drop_limits (
				user_id, drop_group_id, period_key, current_count, limit_count, updated_at
			) VALUES (?, ?, ?, 0, 30, ?)
			ON CONFLICT (user_id, drop_group_id, period_key) DO UPDATE SET
				limit_count = GREATEST(live_drop_limits.limit_count, 30),
				updated_at = EXCLUDED.updated_at
		`, userID, scheduleID, periodKey, nowMs).Error
	default:
		return nil
	}
}

func (c *Container) grantThing(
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
	if !gachaShopSupportsThing(md, thingType, masterID, quantity) {
		return nil, fmt.Errorf("unsupported reward type=%d master_id=%d quantity=%d", thingType, masterID, quantity)
	}
	switch thingType {
	case protocol.ThingTypes_Jewel:
		if err := c.addWallet(ctx, tx, userID, currencyTypeJewel, false, quantity, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Coin:
		if err := c.addWallet(ctx, tx, userID, currencyTypeCoin, false, quantity, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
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
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Item:
		if err := c.addItemStack(ctx, tx, userID, itemTypeThing, masterID, quantity, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Character:
		return c.grantCharacters(ctx, tx, userID, md, masterID, quantity, nowMs)
	case protocol.ThingTypes_Poster:
		return c.grantPosters(ctx, tx, userID, md, masterID, quantity, nowMs)
	case protocol.ThingTypes_Trophy:
		if err := c.grantTrophy(ctx, tx, userID, md, masterID, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	case protocol.ThingTypes_Costume:
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO costume_instances (
				user_id, costume_master_id, acquired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT (user_id, costume_master_id) DO NOTHING
		`, userID, masterID, nowMs, nowMs).Error; err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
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
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	default:
		if err := c.addUniqueItemStack(ctx, tx, userID, int32(thingType), masterID, nowMs); err != nil {
			return nil, err
		}
		return []*protocol.ReceivedThing{receivedThing(thingType, masterID, quantity)}, nil
	}
}

func (c *Container) grantCharacters(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	masterID, quantity, nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	out := make([]*protocol.ReceivedThing, 0)
	for index := int64(0); index < quantity; index++ {
		acquired, err := c.acquireCharacterInstance(ctx, tx, userID, md, masterID, nowMs)
		if err != nil {
			return nil, err
		}
		if acquired {
			out = append(out, receivedThing(protocol.ThingTypes_Character, masterID, 1))
			continue
		}
		if md.CharacterMaster == nil {
			return nil, fmt.Errorf("character master missing master_id=%d", masterID)
		}
		characterMaster, ok := md.CharacterMaster.Find(masterID)
		if !ok {
			return nil, fmt.Errorf("character master missing master_id=%d", masterID)
		}
		if characterMaster.Rarity == protocol.CharacterRarities_Rare1 {
			out = append(out, receivedThing(protocol.ThingTypes_Character, masterID, 1))
			continue
		}
		rarity := characterRarityNumber(characterMaster.Rarity)
		amount := int64(0)
		switch rarity {
		case 2:
			amount = 1
		case 3:
			amount = 10
		case 4:
			amount = 100
		}
		if amount <= 0 {
			return nil, fmt.Errorf("character duplicate conversion missing master_id=%d", masterID)
		}
		if err := c.addItemStack(ctx, tx, userID, itemTypeThing, 140000, amount, nowMs); err != nil {
			return nil, err
		}
		out = append(out, receivedThingWithOriginal(
			protocol.ThingTypes_Item, 140000, amount,
			protocol.ThingTypes_Character, masterID,
		))
		if rarity == 4 {
			daiPieceID := findCharacterPieceItemMasterID(md, masterID, protocol.TalentBloomItemTypes_ActorDaiPiece)
			if daiPieceID > 0 {
				if err := c.addItemStack(ctx, tx, userID, itemTypeThing, daiPieceID, 40, nowMs); err != nil {
					return nil, err
				}
				out = append(out, receivedThingWithOriginal(
					protocol.ThingTypes_Item, daiPieceID, 40,
					protocol.ThingTypes_Character, masterID,
				))
			}
		}
	}
	return out, nil
}

func (c *Container) acquireCharacterInstance(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	characterMasterID, nowMs int64,
) (bool, error) {
	if md == nil || md.CharacterMaster == nil {
		return false, fmt.Errorf("character master table missing")
	}
	master, ok := md.CharacterMaster.Find(characterMasterID)
	if !ok || master.CharacterBaseMasterId <= 0 {
		return false, fmt.Errorf("character base master missing character_master_id=%d", characterMasterID)
	}
	defaultCostumeID := int64(0)
	if md.CharacterBaseMaster != nil {
		if baseMaster, ok := md.CharacterBaseMaster.Find(master.CharacterBaseMasterId); ok {
			defaultCostumeID = baseMaster.DefaultCostumeMasterId
		}
	}
	type baseRow struct {
		CharacterBaseID   *int64 `gorm:"column:character_base_id"`
		PortalCharacterID int64  `gorm:"column:portal_character_id"`
		CharacterMasterID int64  `gorm:"column:character_master_id"`
	}
	var existing baseRow
	err := tx.WithContext(ctx).Raw(`
		SELECT character_base_id, portal_character_id, character_master_id
		FROM character_instances
		WHERE user_id = ? AND character_base_master_id = ?
		ORDER BY protocol_object_id
		LIMIT 1
	`, userID, master.CharacterBaseMasterId).Scan(&existing).Error
	if err != nil {
		return false, err
	}
	nextID, err := c.nextProtocolObjectID(ctx, tx, userID)
	if err != nil {
		return false, err
	}
	protocolID := nextID
	costumeID := nextID + 1
	baseID := nextID + 2
	portalCharacterID := characterMasterID
	if existing.CharacterBaseID != nil && *existing.CharacterBaseID > 0 {
		baseID = *existing.CharacterBaseID
		if existing.PortalCharacterID > 0 {
			portalCharacterID = existing.PortalCharacterID
		} else if existing.CharacterMasterID > 0 {
			portalCharacterID = existing.CharacterMasterID
		}
	}
	result := tx.WithContext(ctx).Exec(`
		INSERT INTO character_instances (
			user_id, protocol_object_id, character_master_id,
			character_base_id, character_base_master_id,
			costume_id, costume_master_id, level, experience,
			star_rank, sense_level, portal_character_id, selection_type,
			acquired_at, updated_at, revision
		) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, 0, 1, ?, 1, ?, ?, 1)
		ON CONFLICT (user_id, character_master_id) DO NOTHING
	`, userID, protocolID, characterMasterID, baseID, master.CharacterBaseMasterId,
		costumeID, defaultCostumeID, portalCharacterID, nowMs, nowMs)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

func (c *Container) grantPosters(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	masterID, quantity, nowMs int64,
) ([]*protocol.ReceivedThing, error) {
	if md == nil || md.PosterMaster == nil {
		return nil, fmt.Errorf("poster master table missing")
	}
	out := make([]*protocol.ReceivedThing, 0)
	for index := int64(0); index < quantity; index++ {
		primary, _, _, _, err := c.grantPosterCopy(
			ctx, tx, userID, md, masterID, nowMs,
		)
		if err != nil {
			return nil, err
		}
		out = append(out, primary)
	}
	return out, nil
}

func (c *Container) grantPosterCopy(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	masterID, nowMs int64,
) (*protocol.ReceivedThing, []*protocol.ReceivedThing, bool, *int64, error) {
	if md == nil || md.PosterMaster == nil {
		return nil, nil, false, nil, fmt.Errorf("poster master table missing")
	}
	master, ok := md.PosterMaster.Find(masterID)
	if !ok {
		return nil, nil, false, nil, fmt.Errorf("poster master missing master_id=%d", masterID)
	}

	var poster gachaShopPosterInstanceRecord
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND poster_master_id = ?", userID, masterID).
		Order("id").
		First(&poster).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO poster_instances (
				user_id, poster_master_id, level, experience,
				acquired_at, updated_at, revision
			) VALUES (?, ?, 1, 0, ?, ?, 1)
		`, userID, masterID, nowMs, nowMs).Error; err != nil {
			return nil, nil, false, nil, err
		}
		costumeMasterID, err := c.unlockPosterCostumes(
			ctx, tx, userID, &master, 0, nowMs,
		)
		if err != nil {
			return nil, nil, false, nil, err
		}
		return receivedThing(protocol.ThingTypes_Poster, masterID, 1),
			[]*protocol.ReceivedThing{}, true, costumeMasterID, nil
	}
	if err != nil {
		return nil, nil, false, nil, err
	}

	maxPhase := int32(4)
	if master.PosterBreakthroughMaxPhase != nil {
		maxPhase = *master.PosterBreakthroughMaxPhase
	}
	if poster.BreakthroughPhase < maxPhase {
		previousPhase := poster.BreakthroughPhase
		afterPhase := previousPhase + 1
		if err := tx.WithContext(ctx).Model(&gachaShopPosterInstanceRecord{}).
			Where("id = ?", poster.ID).
			Updates(map[string]any{
				"breakthrough_phase": afterPhase,
				"updated_at":         nowMs,
				"revision":           gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, nil, false, nil, err
		}
		additional := make([]*protocol.ReceivedThing, 0)
		for _, reward := range posterPhaseItemGrants(&master, previousPhase, afterPhase) {
			if _, err := c.grantThing(
				ctx,
				tx,
				userID,
				md,
				protocol.ThingTypes_Item,
				reward.MasterID,
				reward.Quantity,
				nowMs,
			); err != nil {
				return nil, nil, false, nil, err
			}
			additional = append(additional, receivedThingWithOriginal(
				protocol.ThingTypes_Item,
				reward.MasterID,
				reward.Quantity,
				protocol.ThingTypes_Poster,
				masterID,
			))
		}
		costumeMasterID, err := c.unlockPosterCostumes(
			ctx, tx, userID, &master, afterPhase, nowMs,
		)
		if err != nil {
			return nil, nil, false, nil, err
		}
		received := receivedThing(protocol.ThingTypes_Poster, masterID, 1)
		received.AfterPhase = &afterPhase
		return received, additional, false, costumeMasterID, nil
	}

	var itemID, amount int64
	switch master.Rarity {
	case protocol.PossessionRarities_R:
		itemID, amount = 130063, 5
	case protocol.PossessionRarities_SR:
		itemID, amount = 130064, 5
	case protocol.PossessionRarities_SSR:
		itemID, amount = 130064, 50
	}
	if itemID <= 0 {
		return nil, nil, false, nil, fmt.Errorf(
			"poster duplicate conversion missing poster_master_id=%d",
			masterID,
		)
	}
	if _, err := c.grantThing(
		ctx,
		tx,
		userID,
		md,
		protocol.ThingTypes_Item,
		itemID,
		amount,
		nowMs,
	); err != nil {
		return nil, nil, false, nil, err
	}
	return receivedThingWithOriginal(
			protocol.ThingTypes_Item,
			itemID,
			amount,
			protocol.ThingTypes_Poster,
			masterID,
		),
		[]*protocol.ReceivedThing{},
		false,
		nil,
		nil
}

func posterPhaseItemGrants(
	master *protocol.PosterMaster,
	previousPhase, phaseTo int32,
) []gachaShopThingGrant {
	if master == nil {
		return nil
	}
	order := make([]int64, 0)
	totals := make(map[int64]int64)
	for _, costume := range master.Costumes {
		if costume == nil ||
			costume.Phase <= previousPhase ||
			costume.Phase > phaseTo ||
			costume.ItemMasterId == nil ||
			*costume.ItemMasterId <= 0 ||
			costume.Quantity <= 0 {
			continue
		}
		itemID := *costume.ItemMasterId
		if _, ok := totals[itemID]; !ok {
			order = append(order, itemID)
		}
		totals[itemID] += int64(costume.Quantity)
	}
	out := make([]gachaShopThingGrant, 0, len(order))
	for _, itemID := range order {
		out = append(out, gachaShopThingGrant{
			Type:     protocol.ThingTypes_Item,
			MasterID: itemID,
			Quantity: totals[itemID],
		})
	}
	return out
}

func (c *Container) unlockPosterCostumes(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	master *protocol.PosterMaster,
	phase int32,
	nowMs int64,
) (*int64, error) {
	if master == nil {
		return nil, nil
	}
	seen := make(map[int64]struct{})
	var first *int64
	for _, costume := range master.Costumes {
		if costume == nil ||
			costume.Phase > phase ||
			costume.CostumeMasterId == nil ||
			*costume.CostumeMasterId <= 0 {
			continue
		}
		costumeMasterID := *costume.CostumeMasterId
		if _, ok := seen[costumeMasterID]; ok {
			continue
		}
		seen[costumeMasterID] = struct{}{}
		if first == nil {
			value := costumeMasterID
			first = &value
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO costume_instances (
				user_id, costume_master_id, acquired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT (user_id, costume_master_id) DO NOTHING
		`, userID, costumeMasterID, nowMs, nowMs).Error; err != nil {
			return nil, err
		}
	}
	return first, nil
}

func (c *Container) grantTrophy(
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
	var protocolID int64
	if err := tx.WithContext(ctx).Raw(
		"SELECT nextval('protocol_object_id_sequence')",
	).Scan(&protocolID).Error; err != nil {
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

func (c *Container) addItemStack(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	itemType int32,
	itemMasterID, quantity, nowMs int64,
) error {
	if itemMasterID <= 0 || quantity <= 0 {
		return fmt.Errorf("invalid item grant item_type=%d item_master_id=%d quantity=%d", itemType, itemMasterID, quantity)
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

func (c *Container) addUniqueItemStack(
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

func (c *Container) nextProtocolObjectID(ctx context.Context, tx *gorm.DB, userID int64) (int64, error) {
	var maxID int64
	err := tx.WithContext(ctx).Raw(`
		SELECT GREATEST(
			COALESCE((SELECT MAX(protocol_object_id) FROM character_instances WHERE user_id = ?), 0),
			COALESCE((SELECT MAX(character_base_id) FROM character_instances WHERE user_id = ?), 0),
			COALESCE((SELECT MAX(costume_id) FROM character_instances WHERE user_id = ?), 0)
		)
	`, userID, userID, userID).Scan(&maxID).Error
	if err != nil {
		return 0, err
	}
	return maxID + 1, nil
}

func (c *Container) ensureRouletteStateForUpdate(
	ctx context.Context,
	tx *gorm.DB,
	userID, rouletteMasterID, nowMs int64,
) (*userRouletteStateRecord, error) {
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO user_roulette_states (
			user_id, roulette_master_id, roll_count, updated_at, revision
		) VALUES (?, ?, 0, ?, 1)
		ON CONFLICT (user_id, roulette_master_id) DO NOTHING
	`, userID, rouletteMasterID, nowMs).Error; err != nil {
		return nil, err
	}
	var row userRouletteStateRecord
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND roulette_master_id = ?", userID, rouletteMasterID).
		First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func gachaShopSupportsThing(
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

func findCharacterPieceItemMasterID(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	kind protocol.TalentBloomItemTypes,
) int64 {
	if md == nil || md.CharacterPieceMaster == nil {
		return 0
	}
	for _, piece := range md.CharacterPieceMaster.All() {
		if piece.CharacterMasterId == characterMasterID && piece.TalentBloomItemType == kind && piece.ItemMasterId > 0 {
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

func receivedThing(thingType protocol.ThingTypes, masterID, quantity int64) *protocol.ReceivedThing {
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

func shopLineupReceivedThing(
	thingType protocol.ThingTypes,
	masterID, quantity int64,
) *protocol.ReceivedThing {
	out := receivedThing(thingType, masterID, quantity)
	id := masterID
	out.Id = &id
	return out
}

func receivedThingWithOriginal(
	thingType protocol.ThingTypes,
	masterID, quantity int64,
	originalType protocol.ThingTypes,
	originalID int64,
) *protocol.ReceivedThing {
	out := receivedThing(thingType, masterID, quantity)
	out.OriginalType = &originalType
	if originalID > 0 {
		id := originalID
		out.OriginalId = &id
	}
	return out
}

func shopPurchaseTypeName(value protocol.ShopPurchaseTypes) string {
	switch value {
	case protocol.ShopPurchaseTypes_Paid:
		return "Paid"
	case protocol.ShopPurchaseTypes_Money:
		return "Money"
	case protocol.ShopPurchaseTypes_Free:
		return "Free"
	case protocol.ShopPurchaseTypes_FreeJewel:
		return "FreeJewel"
	default:
		return "Unknown"
	}
}

func shopReplaceTypeName(value protocol.ShopReplaceTypes) string {
	switch value {
	case protocol.ShopReplaceTypes_None:
		return "None"
	case protocol.ShopReplaceTypes_Daily:
		return "Daily"
	case protocol.ShopReplaceTypes_Weekly:
		return "Weekly"
	case protocol.ShopReplaceTypes_Monthly:
		return "Monthly"
	case protocol.ShopReplaceTypes_DailyPassExpired:
		return "DailyPassExpired"
	default:
		return "Unknown"
	}
}

func randomUint64() uint64 {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return uint64(time.Now().UnixNano())
	}
	return binary.LittleEndian.Uint64(raw[:])
}

func randomUnitFloat() float64 {
	return float64(randomUint64()>>11) / float64(uint64(1)<<53)
}

func randomIndex(length int) int {
	if length <= 1 {
		return 0
	}
	return int(randomUint64() % uint64(length))
}

func randomHex(byteCount int) string {
	raw := make([]byte, byteCount)
	if _, err := rand.Read(raw); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(raw)
}

func clampInt32(value int64) int32 {
	if value < 0 {
		return 0
	}
	if value > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(value)
}

func minInt32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
