package gacha

import "github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"

const (
	gachaPickupGuaranteeRollCount = int64(200)
	rouletteMaxRollCount          = int32(1000)
	itemTypeThing                 = int32(protocol.ThingTypes_Item)
	currencyTypeJewel             = int32(1)
	currencyTypeCoin              = int32(2)
)

// GachaRejectedError reports a business-rule rejection for gacha endpoints.
type GachaRejectedError struct {
	Reason     string
	StatusCode int
}

// Error returns the machine-readable rejection reason.
func (e *GachaRejectedError) Error() string { return e.Reason }

// DomainStateError reports a generic domain rejection with an HTTP status code.
type DomainStateError struct {
	Reason     string
	StatusCode int
}

// Error returns the machine-readable rejection reason.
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

type userRouletteStateRecord struct {
	UserID           int64 `gorm:"column:user_id;primaryKey"`
	RouletteMasterID int64 `gorm:"column:roulette_master_id;primaryKey"`
	RollCount        int64 `gorm:"column:roll_count;not null"`
	UpdatedAt        int64 `gorm:"column:updated_at;not null"`
	Revision         int64 `gorm:"column:revision;not null"`
}

func (userRouletteStateRecord) TableName() string { return "user_roulette_states" }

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

// ThingGrant describes one inventory or currency grant performed by the domain.
type ThingGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int64
	LineupID int64
}

type gachaRewardPlan struct {
	MasterBonuses []ThingGrant
	DetailBonuses []ThingGrant
	RollBonuses   []ThingGrant
}

type gachaCost struct {
	PaidUsed       int64
	FreeUsed       int64
	TicketMasterID *int64
	TicketCount    int64
}
