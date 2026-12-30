package character

import (
	"context"
	"errors"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Shared Types and Core Utilities ///////////////////

// Service implements character progression, missions, costumes, and shared ledger flows.
type Service struct {
	d     *deps.Deps
	hooks Hooks
}

// Hooks injects cross-domain initialization and mission-progress callbacks into character flows.
type Hooks struct {
	// EnsureInitialized ensures the account's initial user data rows exist.
	EnsureInitialized func(ctx context.Context, accountID int64) error
	// ReconcileMissionProgress upserts mission progress values inside the active transaction.
	ReconcileMissionProgress func(
		ctx context.Context,
		db *gorm.DB,
		userID int64,
		progressMap map[int64]int64,
		nowMs int64,
	) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error)
}

func (s *Service) ensureInitialized(ctx context.Context, accountID int64) error {
	if s.hooks.EnsureInitialized == nil {
		return nil
	}
	return s.hooks.EnsureInitialized(ctx, accountID)
}

// Result carries a protocol payload and mutated IDataObject updates, deletes, and effects.
type Result[T any] struct {
	Payload T
	Updates []protocol.IDataObjectUnion
	Deletes []*protocol.DeletedDataObject
	Effects []any
}

const (
	currencyTypeJewel = int32(1)
	currencyTypeCoin  = int32(2)
	itemTypeThing     = int32(protocol.ThingTypes_Item)
)

var (
	errInventoryInvalid  = errors.New("invalid inventory request")
	errInventoryNotFound = errors.New("inventory entity not found")
	errInventoryConflict = errors.New("inventory update conflict")
)

type itemStackRow struct {
	UserID       int64 `gorm:"column:user_id"`
	ItemType     int32 `gorm:"column:item_type"`
	ItemMasterID int64 `gorm:"column:item_master_id"`
	Quantity     int64 `gorm:"column:quantity"`
}

type walletRow struct {
	UserID           int64 `gorm:"column:user_id"`
	CurrencyType     int32 `gorm:"column:currency_type"`
	CurrencyMasterID int64 `gorm:"column:currency_master_id"`
	PaidAmount       int64 `gorm:"column:paid_amount"`
	FreeAmount       int64 `gorm:"column:free_amount"`
}

type ledgerEntry struct {
	ResourceType     int32
	ResourceMasterID int64
	PaidDelta        int64
	FreeDelta        int64
	QuantityDelta    int64
	BalanceAfter     *int64
}

type characterRow struct {
	ID                           int64  `gorm:"column:id"`
	UserID                       int64  `gorm:"column:user_id"`
	ProtocolObjectID             int64  `gorm:"column:protocol_object_id"`
	CharacterMasterID            int64  `gorm:"column:character_master_id"`
	CharacterBaseID              int64  `gorm:"column:character_base_id"`
	CharacterBaseMasterID        int64  `gorm:"column:character_base_master_id"`
	CostumeID                    *int64 `gorm:"column:costume_id"`
	CostumeMasterID              *int64 `gorm:"column:costume_master_id"`
	Level                        int32  `gorm:"column:level"`
	Experience                   int64  `gorm:"column:experience"`
	StarRank                     int32  `gorm:"column:star_rank"`
	TotalStarPoint               int64  `gorm:"column:total_star_point"`
	TalentStage                  int32  `gorm:"column:talent_stage"`
	BloomLevel                   int32  `gorm:"column:bloom_level"`
	AwakeningLevel               int32  `gorm:"column:awakening_level"`
	SenseLevel                   int32  `gorm:"column:sense_level"`
	KeyMissionLevel              int32  `gorm:"column:key_mission_level"`
	PortalCharacterID            int64  `gorm:"column:portal_character_id"`
	PortalDisplayAwakeningStatus bool   `gorm:"column:portal_display_awakening_status"`
	ReadEpisodeOrder             int32  `gorm:"column:read_episode_order"`
	ReleasedEpisodeOrder         int32  `gorm:"column:released_episode_order"`
	DisplayAwakeningStatus       bool   `gorm:"column:display_awakening_status"`
	SecondaryCharacterBaseID     *int64 `gorm:"column:secondary_character_base_id"`
	SecondarySenseLevel          int32  `gorm:"column:secondary_sense_level"`
	SelectionType                int32  `gorm:"column:selection_type"`
	Favorite                     bool   `gorm:"column:favorite"`
	AcquiredAt                   int64  `gorm:"column:acquired_at"`
	UpdatedAt                    int64  `gorm:"column:updated_at"`
	Revision                     int64  `gorm:"column:revision"`
}

// ThingGrant describes a single item or asset reward to grant.
type ThingGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int64
}

type missionKey struct {
	BaseID    int64
	MissionID int64
}

type missionRow struct {
	ID                       int64  `gorm:"column:id"`
	UserID                   int64  `gorm:"column:user_id"`
	CharacterInstanceID      int64  `gorm:"column:character_instance_id"`
	MissionMasterID          int64  `gorm:"column:mission_master_id"`
	Progress                 int64  `gorm:"column:progress"`
	Status                   int32  `gorm:"column:status"`
	CompletedAt              *int64 `gorm:"column:completed_at"`
	CurrentStageMasterID     int64  `gorm:"column:current_stage_master_id"`
	ProtocolObjectID         int64  `gorm:"column:protocol_object_id"`
	ClearedStageOrder        int32  `gorm:"column:cleared_stage_order"`
	RewardReceivedStageOrder int32  `gorm:"column:reward_received_stage_order"`
	CompletedLevel           int32  `gorm:"column:completed_level"`
	UpdatedAt                int64  `gorm:"column:updated_at"`
	Revision                 int64  `gorm:"column:revision"`
	CharacterBaseMasterID    int64  `gorm:"column:character_base_master_id"`
}

type missionState struct {
	CurrentStageMasterID     int64
	ClearedStageOrder        int32
	RewardReceivedStageOrder int32
	CompletedLevel           int32
}

type characterMetric struct {
	BaseID          int64
	InstanceID      int64
	TotalLevel      int64
	TotalEpisodes   int64
	TotalSense      int64
	TotalTalent     int64
	KeyMissionLevel int32
}

type missionCategoryMap map[int64]*protocol.CharacterMissionCategoryLevelMaster

const characterSelectColumns = `id, user_id, protocol_object_id, character_master_id,
	COALESCE(character_base_id, 0) AS character_base_id,
	COALESCE(character_base_master_id, 0) AS character_base_master_id,
	costume_id, costume_master_id, level, experience, star_rank, total_star_point,
	talent_stage, bloom_level, awakening_level, sense_level, key_mission_level,
	portal_character_id, portal_display_awakening_status, read_episode_order,
	released_episode_order, display_awakening_status, secondary_character_base_id,
	secondary_sense_level, selection_type, favorite, acquired_at, updated_at, revision`

type domainError struct {
	reason string
	status int
}

// Error executes the Error flow.
func (e *domainError) Error() string   { return e.reason }
func (e *domainError) HTTPStatus() int { return e.status }

func reject(status int, reason string) error {
	return &domainError{reason: reason, status: status}
}

// New constructs a character Service with the supplied dependencies and hooks.
func New(d *deps.Deps, hooks Hooks) *Service {
	return &Service{d: d, hooks: hooks}
}

func (s *Service) nowMs() int64 {
	if s.d != nil && s.d.Clock != nil {
		return s.d.Clock.NowUTC().UnixMilli()
	}
	return timeNowUnixMilli()
}

var unixNow = func() time.Time { return time.Now() }

func timeNowUnixMilli() int64 { return unixNow().UnixMilli() }

func (s *Service) masterData() (*protocol.MasterDatabase, error) {
	if s.d == nil || s.d.MasterData == nil {
		return nil, reject(500, "master_data_unavailable")
	}
	md := s.d.MasterData.Current()
	if md == nil {
		return nil, reject(500, "master_data_unavailable")
	}
	return md, nil
}

/////////////////// Character Base Projections ///////////////////

func (s *Service) characterBaseProtocolID(
	ctx context.Context,
	tx *gorm.DB,
	userID, baseMasterID, fallback int64,
) (int64, error) {
	var baseID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT COALESCE(MIN(character_base_id), 0) FROM character_instances
		 WHERE user_id = ? AND character_base_master_id = ? AND character_base_id > 0`,
		userID, baseMasterID,
	).Scan(&baseID).Error; err != nil {
		return 0, err
	}
	if baseID <= 0 {
		return fallback, nil
	}
	return baseID, nil
}

func (s *Service) projectCharacter(
	ctx context.Context,
	tx *gorm.DB,
	row *characterRow,
	maskDisplay bool,
	md *protocol.MasterDatabase,
) (*protocol.Character, error) {
	baseID, err := s.characterBaseProtocolID(ctx, tx, row.UserID, row.CharacterBaseMasterID, row.CharacterBaseID)
	if err != nil {
		return nil, err
	}
	display := row.DisplayAwakeningStatus
	if maskDisplay {
		display = display && supportsAwakenedCard(md, row.CharacterMasterID)
	}
	return &protocol.Character{
		Id:                       row.ProtocolObjectID,
		CharacterMasterId:        row.CharacterMasterID,
		Level:                    row.Level,
		CurrentExperience:        int32(row.Experience),
		TalentStage:              row.TalentStage,
		AwakeningPhase:           row.AwakeningLevel,
		CharacterBaseId:          baseID,
		SenseLevel:               row.SenseLevel,
		ReadEpisodeOrder:         protocol.CharacterEpisodeOrder(row.ReadEpisodeOrder),
		ReleasedEpisodeOrder:     protocol.CharacterEpisodeOrder(row.ReleasedEpisodeOrder),
		DisplayAwakeningStatus:   display,
		SecondaryCharacterBaseId: row.SecondaryCharacterBaseID,
		SecondarySenseLevel:      row.SecondarySenseLevel,
		SelectionType:            protocol.CharacterSelectionTypes(row.SelectionType),
		IsFavorite:               row.Favorite,
	}, nil
}

func (s *Service) projectCharacterBase(
	ctx context.Context,
	tx *gorm.DB,
	userID, baseMasterID int64,
) (*protocol.CharacterBase, error) {
	rows, err := s.charactersForBase(ctx, tx, userID, baseMasterID, false)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, reject(404, "character_base_not_found")
	}
	baseID := int64(0)
	for _, row := range rows {
		if row.CharacterBaseID > 0 && (baseID == 0 || row.CharacterBaseID < baseID) {
			baseID = row.CharacterBaseID
		}
	}
	basis := rows[0]
	for _, row := range rows[1:] {
		if row.Favorite != basis.Favorite {
			if row.Favorite {
				basis = row
			}
			continue
		}
		if row.ProtocolObjectID < basis.ProtocolObjectID {
			basis = row
		}
	}
	starRank := int32(0)
	totalStarPoint := int64(0)
	keyMissionLevel := int32(0)
	for _, row := range rows {
		if row.StarRank > starRank {
			starRank = row.StarRank
		}
		if row.TotalStarPoint > totalStarPoint {
			totalStarPoint = row.TotalStarPoint
		}
		if row.KeyMissionLevel > keyMissionLevel {
			keyMissionLevel = row.KeyMissionLevel
		}
	}
	portalCharacterID := basis.CharacterMasterID
	portalDisplay := basis.PortalDisplayAwakeningStatus
	for _, row := range rows {
		if basis.PortalCharacterID > 0 &&
			(row.CharacterMasterID == basis.PortalCharacterID || row.ProtocolObjectID == basis.PortalCharacterID) {
			portalCharacterID = row.CharacterMasterID
			portalDisplay = row.PortalDisplayAwakeningStatus
			break
		}
	}
	return &protocol.CharacterBase{
		Id:                           baseID,
		CharacterBaseMasterId:        baseMasterID,
		StarRank:                     starRank,
		TotalStarPoint:               int32(totalStarPoint),
		CostumeMasterId:              basis.CostumeMasterID,
		KeyMissionLevel:              keyMissionLevel,
		PortalCharacterId:            portalCharacterID,
		PortalDisplayAwakeningStatus: portalDisplay,
	}, nil
}
