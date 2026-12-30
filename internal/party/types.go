// Package party implements party, lesson, item, possession, and inbox vertical slices.
package party

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/xerr"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

const (
	partySlotCount            = 5
	normalPartyCount          = 12
	tripleCastPartyCount      = 12
	buffItemInvalidMasterCode = "invalid_buff_item_master"

	liveSessionStateStarted   = 1
	liveSessionStateCompleted = 2
	liveSessionStateRetired   = 3
	liveSessionStateExpired   = 4

	liveModeLesson        = 1
	csLiveModeLesson      = 8
	maximumStoredStamina  = 3000
	itemTypeThing         = int32(protocol.ThingTypes_Item)
	currencyTypeJewel     = int32(1)
	currencyTypeCoin      = int32(2)
	itemMasterDugongID    = int64(140000)
	characterPieceDaiItem = int64(40)
)

/////////////////// Public Types and Hooks ///////////////////

// Hooks contains cross-domain callbacks required by the party vertical slice.
type Hooks struct {
	// EnsureInitialized ensures deferred account initialization has completed.
	EnsureInitialized func(ctx context.Context, accountID int64) error
	// ReconcileStampMissions reconciles beginner mission progress after stamp edits.
	ReconcileStampMissions func(
		ctx context.Context,
		tx *gorm.DB,
		accountID int64,
		nowMs int64,
	) ([]protocol.IDataObjectUnion, []any, error)
}

// Service implements party, lesson, item, possession, and inbox operations.
type Service struct {
	*deps.Deps
	hooks Hooks
}

// New constructs a party service backed by shared dependencies and hooks.
func New(d *deps.Deps, hooks Hooks) *Service {
	return &Service{Deps: d, hooks: hooks}
}

// PartyInboxResult carries a protocol payload and mutated object updates.
type PartyInboxResult[T any] struct {
	Payload         T
	Updates         []protocol.IDataObjectUnion
	Deletes         []*protocol.DeletedDataObject
	Effects         []any
	CompressUpdates bool
}

// PartyInboxFinishLessonResult carries the lesson and live finish response shapes.
type PartyInboxFinishLessonResult struct {
	LessonResult     *protocol.LessonResult
	FinishLiveResult *protocol.FinishLiveResult
}

// LessonSettlementResponse bundles lesson finish settlement outputs.
type LessonSettlementResponse struct {
	Updates          []protocol.IDataObjectUnion
	LessonResult     *protocol.LessonResult
	FinishLiveResult *protocol.FinishLiveResult
}

/////////////////// Database Records ///////////////////

// piPartyRow is a persisted normal or TripleCast party row.
type piPartyRow struct {
	ID               int64  `gorm:"column:id"`
	UserID           int64  `gorm:"column:user_id"`
	ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
	PartyType        int32  `gorm:"column:party_type"`
	SlotIndex        int32  `gorm:"column:slot_index"`
	Name             string `gorm:"column:name"`
	LeaderPosition   int32  `gorm:"column:leader_position"`
}

// piPartySlotRow is a persisted party slot row with resolved references.
type piPartySlotRow struct {
	InternalSlotID          int64  `gorm:"column:-"`
	ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
	Position                int32  `gorm:"column:position"`
	CharacterInstanceID     *int64 `gorm:"column:character_instance_id"`
	CharacterProtocolID     int64  `gorm:"column:character_protocol_id"`
	PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
	AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
	CostumeMasterID         *int64 `gorm:"column:costume_master_id"`
	BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
}

// piCharacterRow is a persisted character instance row used by projections.
type piCharacterRow struct {
	ID                           int64  `gorm:"column:id"`
	ProtocolObjectID             int64  `gorm:"column:protocol_object_id"`
	CharacterMasterID            int64  `gorm:"column:character_master_id"`
	CharacterBaseID              *int64 `gorm:"column:character_base_id"`
	CharacterBaseMasterID        *int64 `gorm:"column:character_base_master_id"`
	CostumeMasterID              *int64 `gorm:"column:costume_master_id"`
	Level                        int32  `gorm:"column:level"`
	StarRank                     int32  `gorm:"column:star_rank"`
	TotalStarPoint               int64  `gorm:"column:total_star_point"`
	KeyMissionLevel              int32  `gorm:"column:key_mission_level"`
	PortalCharacterID            int64  `gorm:"column:portal_character_id"`
	PortalDisplayAwakeningStatus bool   `gorm:"column:portal_display_awakening_status"`
}

// piInboxRow is a persisted inbox message row with delivery metadata.
type piInboxRow struct {
	InboxID          int64  `gorm:"column:inbox_id"`
	MessageID        int64  `gorm:"column:message_id"`
	AttachmentID     *int64 `gorm:"column:attachment_id"`
	ResourceType     int32  `gorm:"column:resource_type"`
	ResourceMasterID int64  `gorm:"column:resource_master_id"`
	Quantity         int64  `gorm:"column:quantity"`
	Title            string `gorm:"column:title"`
	Body             string `gorm:"column:body"`
	DeliveredAt      int64  `gorm:"column:delivered_at"`
	ClaimedAt        *int64 `gorm:"column:claimed_at"`
	DeletedAt        *int64 `gorm:"column:deleted_at"`
	StartsAt         int64  `gorm:"column:starts_at"`
	ExpiresAt        *int64 `gorm:"column:expires_at"`
}

// thingGrantSpec describes one reward grant to apply.
type thingGrantSpec struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int64
}

// grantAccumulator collects dirty flags and response updates for reward grants.
type grantAccumulator struct {
	updates         []protocol.IDataObjectUnion
	updateIndex     map[string]int
	received        []*protocol.ReceivedThing
	currencyDirty   bool
	userDirty       bool
	typedDirty      map[protocol.ThingTypes]map[int64]bool
	charMasterIDs   map[int64]bool
	posterMasterIDs map[int64]bool
	accMasterIDs    map[int64]bool
	trophyIDs       map[int64]bool
}

// gachaShopPosterInstanceRecord is a persisted poster instance row.
type gachaShopPosterInstanceRecord struct {
	ID                int64 `gorm:"column:id;primaryKey"`
	PosterMasterID    int64 `gorm:"column:poster_master_id"`
	BreakthroughPhase int32 `gorm:"column:breakthrough_phase"`
}

// TableName maps poster records to the poster_instances table.
func (gachaShopPosterInstanceRecord) TableName() string { return "poster_instances" }

/////////////////// Shared Helpers ///////////////////

// reject constructs a domain rejection with an HTTP status code.
func reject(reason string, statusCode int) error {
	if statusCode <= 0 {
		statusCode = 400
	}
	return &xerr.StatusError{
		StatusCode: statusCode,
		Code:       reason,
		Message:    reason,
	}
}

// masterDB returns the currently loaded master database snapshot.
func (s *Service) masterDB() *protocol.MasterDatabase {
	if s == nil || s.Deps == nil || s.MasterData == nil {
		return nil
	}
	return s.MasterData.Current()
}

// withSerializableTx executes fn in a serializable transaction.
func (s *Service) withSerializableTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return db.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
		if err := tx.Exec("SET TRANSACTION ISOLATION LEVEL SERIALIZABLE").Error; err != nil {
			return err
		}
		return fn(tx)
	})
}

// withRetrySerializableTx retries the original serializable transaction failure set.
func (s *Service) withRetrySerializableTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = s.withSerializableTx(ctx, fn)
		if err == nil || !isPartyRetryableTxError(err) {
			return err
		}
	}
	return err
}

// isPartyRetryableTxError reports whether a transaction failure should be retried.
func isPartyRetryableTxError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, needle := range []string{
		"40001",
		"40p01",
		"23505",
		"could not serialize",
		"serialization failure",
		"deadlock detected",
		"duplicate key",
	} {
		if strings.Contains(message, needle) {
			return true
		}
	}
	return false
}

// nextProtocolID allocates one protocol object identifier.
func nextProtocolID(ctx context.Context, tx *gorm.DB) (int64, error) {
	id, err := db.NextProtocolObjectID(ctx, tx)
	if err != nil {
		return 0, fmt.Errorf("allocate protocol_object_id: %w", err)
	}
	return id, nil
}

// allocateProtocolIDs allocates protocol object identifiers in one database round trip.
func allocateProtocolIDs(tx *gorm.DB, count int) ([]int64, error) {
	if count <= 0 {
		return nil, nil
	}
	ids := make([]int64, count)
	if err := tx.Raw(
		"SELECT nextval('protocol_object_id_sequence') FROM generate_series(1, ?)",
		count,
	).Scan(&ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// gameDayPeriodKey returns the canonical game-day period key.
func gameDayPeriodKey(nowMs int64) string {
	return "daily:" + core.GameDayStartJST(time.UnixMilli(nowMs)).Format("2006-01-02")
}

// gameDayDateKey returns the plain game-day date key.
func gameDayDateKey(nowMs int64) string {
	return core.GameDayStartJST(time.UnixMilli(nowMs)).Format("2006-01-02")
}

// uniqueInt64 preserves the first occurrence of each value.
func uniqueInt64(values []int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

// timePtr converts a positive Unix-millisecond value to a UTC pointer.
func timePtr(ms *int64) *time.Time {
	if ms == nil || *ms <= 0 {
		return nil
	}
	value := time.UnixMilli(*ms).UTC()
	return &value
}

// ptrInt64Eq compares two optional int64 values.
func ptrInt64Eq(first, second *int64) bool {
	if first == nil || second == nil {
		return first == second
	}
	return *first == *second
}

// accInternalPtr resolves a requested accessory protocol ID to an internal ID.
func accInternalPtr(ids map[int64]*int64, requested *int64) *int64 {
	if requested == nil {
		return nil
	}
	return ids[*requested]
}

// posterInternalPtr resolves a requested poster protocol ID to an internal ID.
func posterInternalPtr(ids map[int64]*int64, requested *int64) *int64 {
	if requested == nil {
		return nil
	}
	return ids[*requested]
}

// timeOrZero converts an optional Unix-millisecond value to UTC time.
func timeOrZero(ms *int64) time.Time {
	if ms == nil || *ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(*ms).UTC()
}
