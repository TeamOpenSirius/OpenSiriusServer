package shop

import (
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/gacha"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

const (
	shopTypeJewel                = int32(1)
	itemTypeThing                = int32(protocol.ThingTypes_Item)
	currencyTypeJewel            = int32(1)
	currencyTypeCoin             = int32(2)
	musicScoreUnlockItemMasterID = int64(130001)
	musicScoreUnlockCost         = int64(1)
)

// ShopRejectedError reports a business-rule rejection for shop endpoints.
type ShopRejectedError struct {
	Reason     string
	StatusCode int
}

// Error returns the machine-readable rejection reason.
func (e *ShopRejectedError) Error() string { return e.Reason }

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

type marketMasterGroup struct {
	frameNumber int64
	candidates  []protocol.MarketFrameThingMaster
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
	Lineup        []gacha.ThingGrant
	GivePaidJewel int64
}
