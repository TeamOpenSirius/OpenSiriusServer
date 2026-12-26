package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	cpMaxAccessorySellBatch       = 100
	cpMaximumAccessoryIncrease    = 24
	cpAccessoryLimitType          = 11
	cpPhotoLimitType              = 10
	cpLifetimePeriodKey           = "lifetime"
	cpInferiorAccessorySaleItemID = int64(130081)
	cpSuperiorAccessorySaleItemID = int64(130082)
)

type characterPosterError struct {
	reason string
	status int
}

func (e *characterPosterError) Error() string   { return e.reason }
func (e *characterPosterError) HTTPStatus() int { return e.status }

func cpReject(status int, reason string) error {
	return &characterPosterError{reason: reason, status: status}
}

// CharacterPosterService implements the MasterMemory-backed and transactional
// character, character-base, character-mission, poster, and accessory flows.
type CharacterPosterService struct {
	c *Container
}

// NewCharacterPosterService constructs a CharacterPosterService backed by the shared Container.
func NewCharacterPosterService(c *Container) *CharacterPosterService {
	return &CharacterPosterService{c: c}
}

func (s *CharacterPosterService) nowMs() int64 {
	if s.c != nil && s.c.Clock != nil {
		return s.c.Clock.NowUTC().UnixMilli()
	}
	return timeNowUnixMilli()
}

func (s *CharacterPosterService) nowTime() time.Time {
	if s.c != nil && s.c.Clock != nil {
		return s.c.Clock.NowUTC()
	}
	return timeNowUTC()
}

func timeNowUnixMilli() int64 { return unixNow().UnixMilli() }
func timeNowUTC() time.Time   { return unixNow().UTC() }

var unixNow = func() time.Time { return time.Now() }

type cpCharacterRow struct {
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

const cpCharacterSelectColumns = `id, user_id, protocol_object_id, character_master_id,
	COALESCE(character_base_id, 0) AS character_base_id,
	COALESCE(character_base_master_id, 0) AS character_base_master_id,
	costume_id, costume_master_id, level, experience, star_rank, total_star_point,
	talent_stage, bloom_level, awakening_level, sense_level, key_mission_level,
	portal_character_id, portal_display_awakening_status, read_episode_order,
	released_episode_order, display_awakening_status, secondary_character_base_id,
	secondary_sense_level, selection_type, favorite, acquired_at, updated_at, revision`

type cpPosterRow struct {
	ID                           int64 `gorm:"column:id"`
	UserID                       int64 `gorm:"column:user_id"`
	PosterMasterID               int64 `gorm:"column:poster_master_id"`
	Level                        int32 `gorm:"column:level"`
	Experience                   int64 `gorm:"column:experience"`
	Released                     bool  `gorm:"column:released"`
	Locked                       bool  `gorm:"column:locked"`
	Favorite                     bool  `gorm:"column:favorite"`
	AlternativeImagePattern      int32 `gorm:"column:alternative_image_pattern"`
	ReleasedEpisode              int32 `gorm:"column:released_episode"`
	BreakthroughPhase            int32 `gorm:"column:breakthrough_phase"`
	ItemConsumeBreakthroughCount int32 `gorm:"column:item_consume_breakthrough_count"`
	AcquiredAt                   int64 `gorm:"column:acquired_at"`
	UpdatedAt                    int64 `gorm:"column:updated_at"`
	Revision                     int64 `gorm:"column:revision"`
}

type cpAccessoryRow struct {
	ID                int64  `gorm:"column:id"`
	UserID            int64  `gorm:"column:user_id"`
	AccessoryMasterID int64  `gorm:"column:accessory_master_id"`
	Level             int32  `gorm:"column:level"`
	Experience        int64  `gorm:"column:experience"`
	Locked            bool   `gorm:"column:locked"`
	Favorite          bool   `gorm:"column:favorite"`
	AcquiredAt        int64  `gorm:"column:acquired_at"`
	UpdatedAt         int64  `gorm:"column:updated_at"`
	Revision          int64  `gorm:"column:revision"`
	EffectIDsMsgpack  []byte `gorm:"column:effect_ids_msgpack"`
}

type cpItemStackRow struct {
	UserID       int64 `gorm:"column:user_id"`
	ItemType     int32 `gorm:"column:item_type"`
	ItemMasterID int64 `gorm:"column:item_master_id"`
	Quantity     int64 `gorm:"column:quantity"`
}

type cpWalletRow struct {
	UserID           int64 `gorm:"column:user_id"`
	CurrencyType     int32 `gorm:"column:currency_type"`
	CurrencyMasterID int64 `gorm:"column:currency_master_id"`
	PaidAmount       int64 `gorm:"column:paid_amount"`
	FreeAmount       int64 `gorm:"column:free_amount"`
}

type cpReplaySnapshot struct {
	Updates     []protocol.IDataObjectUnion
	HasEffect   bool
	BeforeLevel uint16
	AfterLevel  uint16
}

func cpInt64Key(v int64) string { return fmt.Sprintf("%d", v) }

func (s *CharacterPosterService) masterData() (*protocol.MasterDatabase, error) {
	if s.c == nil || s.c.MasterData == nil {
		return nil, cpReject(500, "master_data_unavailable")
	}
	md := s.c.MasterData.Current()
	if md == nil {
		return nil, cpReject(500, "master_data_unavailable")
	}
	return md, nil
}

func cpSupportsAwakenedCard(md *protocol.MasterDatabase, characterMasterID int64) bool {
	if md == nil || md.CharacterMaster == nil {
		return false
	}
	master, ok := md.CharacterMaster.Find(characterMasterID)
	return ok && master.Rarity == protocol.CharacterRarities_Rare4
}

func cpCharacterMaster(md *protocol.MasterDatabase, id int64) (*protocol.CharacterMaster, bool) {
	if md == nil || md.CharacterMaster == nil {
		return nil, false
	}
	master, ok := md.CharacterMaster.Find(id)
	if !ok {
		return nil, false
	}
	return &master, true
}

func (s *CharacterPosterService) findCharacterByProtocolID(
	ctx context.Context,
	tx *gorm.DB,
	userID, characterID int64,
	lock bool,
) (*cpCharacterRow, error) {
	query := tx.WithContext(ctx).Raw(
		`SELECT `+cpCharacterSelectColumns+` FROM character_instances
		 WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`,
		userID, characterID,
	)
	if lock {
		query = tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(
			`SELECT `+cpCharacterSelectColumns+` FROM character_instances
			 WHERE user_id = ? AND protocol_object_id = ? LIMIT 1 FOR UPDATE`,
			userID, characterID,
		)
	}
	var rows []cpCharacterRow
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, cpReject(404, "character_not_found")
	}
	return &rows[0], nil
}

func (s *CharacterPosterService) findCharacterByMasterID(
	ctx context.Context,
	tx *gorm.DB,
	userID, characterMasterID int64,
	lock bool,
) (*cpCharacterRow, error) {
	sql := `SELECT ` + cpCharacterSelectColumns + ` FROM character_instances
		WHERE user_id = ? AND character_master_id = ? ORDER BY id LIMIT 1`
	if lock {
		sql += ` FOR UPDATE`
	}
	var rows []cpCharacterRow
	if err := tx.WithContext(ctx).Raw(sql, userID, characterMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, cpReject(404, "character_not_found")
	}
	return &rows[0], nil
}

func (s *CharacterPosterService) charactersForBase(
	ctx context.Context,
	tx *gorm.DB,
	userID, baseMasterID int64,
	lock bool,
) ([]cpCharacterRow, error) {
	sql := `SELECT ` + cpCharacterSelectColumns + ` FROM character_instances
		WHERE user_id = ? AND character_base_master_id = ?
		ORDER BY protocol_object_id, id`
	if lock {
		sql += ` FOR UPDATE`
	}
	var rows []cpCharacterRow
	if err := tx.WithContext(ctx).Raw(sql, userID, baseMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *CharacterPosterService) characterBaseProtocolID(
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

func (s *CharacterPosterService) projectCharacter(
	ctx context.Context,
	tx *gorm.DB,
	row *cpCharacterRow,
	maskDisplay bool,
	md *protocol.MasterDatabase,
) (*protocol.Character, error) {
	baseID, err := s.characterBaseProtocolID(ctx, tx, row.UserID, row.CharacterBaseMasterID, row.CharacterBaseID)
	if err != nil {
		return nil, err
	}
	display := row.DisplayAwakeningStatus
	if maskDisplay {
		display = display && cpSupportsAwakenedCard(md, row.CharacterMasterID)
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

func (s *CharacterPosterService) projectCharacterBase(
	ctx context.Context,
	tx *gorm.DB,
	userID, baseMasterID int64,
) (*protocol.CharacterBase, error) {
	rows, err := s.charactersForBase(ctx, tx, userID, baseMasterID, false)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, cpReject(404, "character_base_not_found")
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

func (s *CharacterPosterService) projectPreferenceCharacterBase(
	ctx context.Context,
	tx *gorm.DB,
	userID, baseMasterID int64,
) (*protocol.CharacterBase, error) {
	rows, err := s.charactersForBase(ctx, tx, userID, baseMasterID, false)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, cpReject(404, "character_base_not_found")
	}
	baseID := int64(0)
	starRank := int32(0)
	totalStarPoint := int32(0)
	var costumeMasterID *int64
	keyMissionLevel := int32(0)
	portalCharacterID := int64(0)
	for _, row := range rows {
		if row.CharacterBaseID > 0 && (baseID == 0 || row.CharacterBaseID < baseID) {
			baseID = row.CharacterBaseID
		}
		if row.StarRank > starRank {
			starRank = row.StarRank
		}
		if row.TotalStarPoint > int64(totalStarPoint) {
			totalStarPoint = int32(row.TotalStarPoint)
		}
		if row.CostumeMasterID != nil &&
			(costumeMasterID == nil || *row.CostumeMasterID > *costumeMasterID) {
			value := *row.CostumeMasterID
			costumeMasterID = &value
		}
		if row.KeyMissionLevel > keyMissionLevel {
			keyMissionLevel = row.KeyMissionLevel
		}
		if row.PortalCharacterID > portalCharacterID {
			portalCharacterID = row.PortalCharacterID
		}
	}
	return &protocol.CharacterBase{
		Id:                           baseID,
		CharacterBaseMasterId:        baseMasterID,
		StarRank:                     starRank,
		TotalStarPoint:               totalStarPoint,
		CostumeMasterId:              costumeMasterID,
		KeyMissionLevel:              keyMissionLevel,
		PortalCharacterId:            portalCharacterID,
		PortalDisplayAwakeningStatus: rows[0].PortalDisplayAwakeningStatus,
	}, nil
}

func (s *CharacterPosterService) projectStarRankCharacterBase(
	ctx context.Context,
	tx *gorm.DB,
	userID, baseMasterID int64,
) (*protocol.CharacterBase, error) {
	rows, err := s.charactersForBase(ctx, tx, userID, baseMasterID, false)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, cpReject(404, "character_base_not_found")
	}
	baseID := int64(0)
	starRank := int32(0)
	totalStarPoint := int32(0)
	var costumeMasterID *int64
	keyMissionLevel := int32(0)
	portalDisplay := false
	for _, row := range rows {
		if row.CharacterBaseID > 0 && (baseID == 0 || row.CharacterBaseID < baseID) {
			baseID = row.CharacterBaseID
		}
		if row.StarRank > starRank {
			starRank = row.StarRank
		}
		if row.TotalStarPoint > int64(totalStarPoint) {
			totalStarPoint = int32(row.TotalStarPoint)
		}
		if row.CostumeMasterID != nil && *row.CostumeMasterID > 0 &&
			(costumeMasterID == nil || *row.CostumeMasterID < *costumeMasterID) {
			value := *row.CostumeMasterID
			costumeMasterID = &value
		}
		if row.KeyMissionLevel > keyMissionLevel {
			keyMissionLevel = row.KeyMissionLevel
		}
		if row.PortalDisplayAwakeningStatus {
			portalDisplay = true
		}
	}
	return &protocol.CharacterBase{
		Id:                           baseID,
		CharacterBaseMasterId:        baseMasterID,
		StarRank:                     starRank,
		TotalStarPoint:               totalStarPoint,
		CostumeMasterId:              costumeMasterID,
		KeyMissionLevel:              keyMissionLevel,
		PortalCharacterId:            cpResolvePortalCharacterID(rows),
		PortalDisplayAwakeningStatus: portalDisplay,
	}, nil
}

func (s *CharacterPosterService) findPosterByID(
	ctx context.Context,
	tx *gorm.DB,
	userID, posterID int64,
	lock bool,
) (*cpPosterRow, error) {
	query := tx.WithContext(ctx)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []cpPosterRow
	if err := query.Table("poster_instances").
		Where("user_id = ? AND id = ?", userID, posterID).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, cpReject(404, "poster_not_found")
	}
	return &rows[0], nil
}

func (s *CharacterPosterService) projectPoster(row *cpPosterRow) *protocol.Poster {
	return &protocol.Poster{
		Id:                           row.ID,
		PosterMasterId:               row.PosterMasterID,
		Level:                        row.Level,
		BreakthroughPhase:            row.BreakthroughPhase,
		ReleasedEpisode:              protocol.PosterEpisodeTypes(row.ReleasedEpisode),
		ItemConsumeBreakThroughCount: row.ItemConsumeBreakthroughCount,
		IsFavorite:                   row.Favorite,
		AlternativeImagePattern:      row.AlternativeImagePattern,
	}
}

func (s *CharacterPosterService) findAccessoryByID(
	ctx context.Context,
	tx *gorm.DB,
	userID, accessoryID int64,
	lock bool,
) (*cpAccessoryRow, error) {
	query := tx.WithContext(ctx)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []cpAccessoryRow
	if err := query.Table("accessory_instances").
		Select(`id, user_id, accessory_master_id, level, experience, locked, favorite,
			acquired_at, updated_at, revision, effect_ids_msgpack`).
		Where("user_id = ? AND id = ?", userID, accessoryID).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, cpReject(404, "accessory_not_found")
	}
	return &rows[0], nil
}

func cpDecodeEffectIDs(payload []byte) []int64 {
	if len(payload) == 0 {
		return nil
	}
	var decoded []int64
	if err := msgpack.Unmarshal(payload, &decoded); err != nil {
		return nil
	}
	out := make([]int64, 0, len(decoded))
	for _, id := range decoded {
		if id > 0 {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cpResolveAccessoryEffects(md *protocol.MasterDatabase, masterID, instanceID int64) []int64 {
	if md == nil || md.AccessoryMaster == nil || md.RandomEffectGroupMaster == nil {
		return []int64{}
	}
	master, ok := md.AccessoryMaster.Find(masterID)
	if !ok {
		return []int64{}
	}
	out := make([]int64, 0)
	seen := map[int64]struct{}{}
	groupIndex := 0
	for _, groupID := range master.RandomEffectGroups {
		if groupID <= 0 {
			continue
		}
		group, ok := md.RandomEffectGroupMaster.Find(groupID)
		if !ok {
			continue
		}
		effects := make([]int64, 0, len(group.AccessoryEffects))
		for _, effectID := range group.AccessoryEffects {
			if effectID > 0 {
				effects = append(effects, effectID)
			}
		}
		if len(effects) > 0 {
			index := (instanceID + int64(groupIndex)) % int64(len(effects))
			if index < 0 {
				index += int64(len(effects))
			}
			effectID := effects[index]
			if _, exists := seen[effectID]; !exists {
				seen[effectID] = struct{}{}
				out = append(out, effectID)
			}
		}
		groupIndex++
	}
	return out
}

func (s *CharacterPosterService) accessoryReferenceCount(
	ctx context.Context,
	tx *gorm.DB,
	accessoryID int64,
) (int32, error) {
	var normal int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM party_slots WHERE accessory_instance_id = ?`, accessoryID,
	).Scan(&normal).Error; err != nil {
		return 0, err
	}
	var triple int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM triple_cast_party_slots WHERE accessory_instance_id = ?`, accessoryID,
	).Scan(&triple).Error; err != nil {
		return 0, err
	}
	return int32(normal + triple), nil
}

func (s *CharacterPosterService) projectAccessory(
	ctx context.Context,
	tx *gorm.DB,
	row *cpAccessoryRow,
	md *protocol.MasterDatabase,
) (*protocol.Accessory, error) {
	refs, err := s.accessoryReferenceCount(ctx, tx, row.ID)
	if err != nil {
		return nil, err
	}
	effects := cpDecodeEffectIDs(row.EffectIDsMsgpack)
	if effects == nil {
		effects = cpResolveAccessoryEffects(md, row.AccessoryMasterID, row.ID)
	}
	return &protocol.Accessory{
		Id:                row.ID,
		AccessoryMasterId: row.AccessoryMasterID,
		Level:             row.Level,
		Locked:            row.Locked,
		AccessoryEffects:  effects,
		ReferenceCounting: refs,
		IsFavorite:        row.Favorite,
	}, nil
}

func (s *CharacterPosterService) lockItemStacks(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	itemMasterIDs []int64,
) (map[int64]int64, error) {
	ids := make([]int64, 0, len(itemMasterIDs))
	seen := map[int64]struct{}{}
	for _, id := range itemMasterIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	out := map[int64]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []cpItemStackRow
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Table("asset_item_stacks").
		Select("user_id, item_type, item_master_id, quantity").
		Where("user_id = ? AND item_type = ? AND item_master_id IN ?", userID, int32(protocol.ThingTypes_Item), ids).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ItemMasterID] = row.Quantity
	}
	return out, nil
}

func (s *CharacterPosterService) consumeItemStacks(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	required map[int64]int64,
	nowMs int64,
	reason string,
) ([]protocol.IDataObjectUnion, error) {
	if len(required) == 0 {
		return []protocol.IDataObjectUnion{}, nil
	}
	ids := make([]int64, 0, len(required))
	for id, qty := range required {
		if id <= 0 || qty <= 0 {
			return nil, cpReject(400, "invalid_item")
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	stocks, err := s.lockItemStacks(ctx, tx, userID, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if stocks[id] < required[id] {
			return nil, cpReject(400, reason)
		}
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, id := range ids {
		qty := stocks[id] - required[id]
		if err := tx.WithContext(ctx).Table("asset_item_stacks").
			Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, int32(protocol.ThingTypes_Item), id).
			Updates(map[string]any{
				"quantity":   qty,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           id,
			ItemMasterId: id,
			Stock:        int32(qty),
		}})
	}
	return updates, nil
}

func (s *CharacterPosterService) readItemStock(
	ctx context.Context,
	tx *gorm.DB,
	userID, itemMasterID int64,
) (int64, error) {
	var row cpItemStackRow
	err := tx.WithContext(ctx).Table("asset_item_stacks").
		Select("quantity").
		Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, int32(protocol.ThingTypes_Item), itemMasterID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.Quantity, nil
}

func (s *CharacterPosterService) grantItemStack(
	ctx context.Context,
	tx *gorm.DB,
	userID, itemMasterID, quantity, nowMs int64,
) (*protocol.Item, error) {
	if itemMasterID <= 0 || quantity <= 0 {
		return nil, cpReject(400, "invalid_item")
	}
	if err := s.c.addItemStack(ctx, tx, userID, int32(protocol.ThingTypes_Item), itemMasterID, quantity, nowMs); err != nil {
		return nil, err
	}
	stock, err := s.readItemStock(ctx, tx, userID, itemMasterID)
	if err != nil {
		return nil, err
	}
	return &protocol.Item{
		Id:           itemMasterID,
		ItemMasterId: itemMasterID,
		Stock:        int32(stock),
	}, nil
}

func (s *CharacterPosterService) lockWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
) (*cpWalletRow, error) {
	var rows []cpWalletRow
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Table("asset_wallets").
		Select("user_id, currency_type, currency_master_id, paid_amount, free_amount").
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyType).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, cpReject(409, "insufficient_currency")
	}
	return &rows[0], nil
}

func (s *CharacterPosterService) deductFreeWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
	amount, nowMs int64,
	reason string,
) (*cpWalletRow, error) {
	wallet, err := s.lockWallet(ctx, tx, userID, currencyType)
	if err != nil {
		return nil, err
	}
	if amount < 0 || wallet.FreeAmount < amount {
		return nil, cpReject(400, reason)
	}
	if amount == 0 {
		return wallet, nil
	}
	wallet.FreeAmount -= amount
	if err := tx.WithContext(ctx).Table("asset_wallets").
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyType).
		Updates(map[string]any{
			"free_amount": wallet.FreeAmount,
			"updated_at":  nowMs,
			"revision":    gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return nil, err
	}
	return wallet, nil
}

func (s *CharacterPosterService) readCurrencyUpdate(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
) (*protocol.Currency, error) {
	var profileID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`, userID,
	).Scan(&profileID).Error; err != nil {
		return nil, err
	}
	var wallets []cpWalletRow
	if err := tx.WithContext(ctx).Table("asset_wallets").
		Select("user_id, currency_type, currency_master_id, paid_amount, free_amount").
		Where("user_id = ? AND currency_master_id = 0 AND currency_type IN ?", userID,
			[]int32{currencyTypeJewel, currencyTypeCoin}).
		Find(&wallets).Error; err != nil {
		return nil, err
	}
	var jewel, coin cpWalletRow
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeJewel:
			jewel = wallet
		case currencyTypeCoin:
			coin = wallet
		}
	}
	return &protocol.Currency{
		Id:        profileID,
		Coin:      int32(coin.FreeAmount),
		FreeJewel: int32(jewel.FreeAmount),
		PaidJewel: int32(jewel.PaidAmount),
	}, nil
}

type cpLedgerEntry struct {
	ResourceType     int32
	ResourceMasterID int64
	PaidDelta        int64
	FreeDelta        int64
	QuantityDelta    int64
	BalanceAfter     *int64
}

func cpRandomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", unixNow().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func (s *CharacterPosterService) recordAssetTransaction(
	ctx context.Context,
	tx *gorm.DB,
	operationID string,
	userID int64,
	reasonType int32,
	reasonMasterID *int64,
	relatedType, relatedID string,
	metadata any,
	entries []cpLedgerEntry,
	nowMs int64,
) (int64, error) {
	metaRaw, err := json.Marshal(metadata)
	if err != nil {
		return 0, err
	}
	var transactionID int64
	if err := tx.WithContext(ctx).Raw(`
		INSERT INTO asset_transactions (
			operation_id, user_id, reason_type, reason_master_id,
			related_entity_type, related_entity_id, created_at, metadata_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (operation_id) DO UPDATE SET operation_id = EXCLUDED.operation_id
		RETURNING id
	`, operationID, userID, reasonType, reasonMasterID, relatedType, relatedID, nowMs, string(metaRaw)).
		Scan(&transactionID).Error; err != nil {
		return 0, err
	}
	for _, entry := range entries {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO asset_transaction_entries (
				transaction_id, resource_type, resource_master_id,
				paid_delta, free_delta, quantity_delta, balance_after
			) VALUES (?, ?, ?, ?, ?, ?, ?)
		`, transactionID, entry.ResourceType, entry.ResourceMasterID,
			entry.PaidDelta, entry.FreeDelta, entry.QuantityDelta, entry.BalanceAfter).Error; err != nil {
			return 0, err
		}
	}
	return transactionID, nil
}

type cpThingGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int64
}

func (s *CharacterPosterService) grantThings(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	grants []cpThingGrant,
	nowMs int64,
) ([]protocol.IDataObjectUnion, []*protocol.ReceivedThing, error) {
	updates := make([]protocol.IDataObjectUnion, 0)
	received := make([]*protocol.ReceivedThing, 0)
	itemQuantities := map[int64]int64{}
	currencyChanged := false
	otherUpdates := make([]protocol.IDataObjectUnion, 0)
	for _, grant := range grants {
		if grant.Quantity <= 0 {
			return nil, nil, cpReject(500, "reward_master_invalid")
		}
		if _, err := s.c.grantThing(
			ctx, tx, userID, md, grant.Type, grant.MasterID, grant.Quantity, nowMs,
		); err != nil {
			return nil, nil, cpReject(500, "reward_master_invalid")
		}
		switch grant.Type {
		case protocol.ThingTypes_Item:
			itemQuantities[grant.MasterID] += grant.Quantity
		case protocol.ThingTypes_Coin, protocol.ThingTypes_Jewel:
			currencyChanged = true
		case protocol.ThingTypes_Costume:
			var row struct {
				ID              int64 `gorm:"column:id"`
				CostumeMasterID int64 `gorm:"column:costume_master_id"`
			}
			if err := tx.WithContext(ctx).Table("costume_instances").
				Select("id, costume_master_id").
				Where("user_id = ? AND costume_master_id = ?", userID, grant.MasterID).
				Order("id DESC").Take(&row).Error; err == nil {
				otherUpdates = append(otherUpdates, protocol.IDataObjectUnion{Value: &protocol.Costume{
					Id:              row.ID,
					CostumeMasterId: row.CostumeMasterID,
				}})
			}
		case protocol.ThingTypes_Accessory:
			var rows []cpAccessoryRow
			if err := tx.WithContext(ctx).Table("accessory_instances").
				Select(`id, user_id, accessory_master_id, level, experience, locked, favorite,
					acquired_at, updated_at, revision, effect_ids_msgpack`).
				Where("user_id = ? AND accessory_master_id = ?", userID, grant.MasterID).
				Order("id DESC").Limit(int(grant.Quantity)).Find(&rows).Error; err == nil {
				for i := range rows {
					acc, err := s.projectAccessory(ctx, tx, &rows[i], md)
					if err == nil {
						otherUpdates = append(otherUpdates, protocol.IDataObjectUnion{Value: acc})
					}
				}
			}
		case protocol.ThingTypes_Poster:
			var rows []cpPosterRow
			if err := tx.WithContext(ctx).Table("poster_instances").
				Where("user_id = ? AND poster_master_id = ?", userID, grant.MasterID).
				Order("id DESC").Limit(int(grant.Quantity)).Find(&rows).Error; err == nil {
				for i := range rows {
					otherUpdates = append(otherUpdates, protocol.IDataObjectUnion{Value: s.projectPoster(&rows[i])})
				}
			}
		case protocol.ThingTypes_Character:
			var rows []cpCharacterRow
			if err := tx.WithContext(ctx).Raw(
				`SELECT `+cpCharacterSelectColumns+` FROM character_instances
				 WHERE user_id = ? AND character_master_id = ?
				 ORDER BY protocol_object_id DESC LIMIT ?`,
				userID, grant.MasterID, grant.Quantity,
			).Scan(&rows).Error; err == nil {
				for i := range rows {
					ch, err := s.projectCharacter(ctx, tx, &rows[i], false, md)
					if err == nil {
						otherUpdates = append(otherUpdates, protocol.IDataObjectUnion{Value: ch})
					}
				}
			}
		}
		id := grant.MasterID
		received = append(received, &protocol.ReceivedThing{
			Type:      grant.Type,
			Id:        &id,
			Quantity:  int32(grant.Quantity),
			SentInbox: false,
		})
	}
	itemIDs := make([]int64, 0, len(itemQuantities))
	for id := range itemQuantities {
		itemIDs = append(itemIDs, id)
	}
	sort.Slice(itemIDs, func(i, j int) bool { return itemIDs[i] < itemIDs[j] })
	for _, id := range itemIDs {
		stock, err := s.readItemStock(ctx, tx, userID, id)
		if err != nil {
			return nil, nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           id,
			ItemMasterId: id,
			Stock:        int32(stock),
		}})
	}
	if currencyChanged {
		currency, err := s.readCurrencyUpdate(ctx, tx, userID)
		if err != nil {
			return nil, nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: currency})
	}
	updates = append(updates, otherUpdates...)
	return updates, received, nil
}

func cpAggregateReceivedThings(received []*protocol.ReceivedThing) []*protocol.ReceivedThing {
	type key struct {
		Type protocol.ThingTypes
		ID   int64
	}
	out := make([]*protocol.ReceivedThing, 0, len(received))
	index := map[key]int{}
	for _, reward := range received {
		if reward == nil || reward.Id == nil {
			continue
		}
		rewardKey := key{Type: reward.Type, ID: *reward.Id}
		if existing, ok := index[rewardKey]; ok {
			out[existing].Quantity += reward.Quantity
			continue
		}
		index[rewardKey] = len(out)
		out = append(out, &protocol.ReceivedThing{
			Type:      reward.Type,
			Id:        reward.Id,
			Quantity:  reward.Quantity,
			SentInbox: false,
		})
	}
	return out
}

func cpMergeUpdates(base []protocol.IDataObjectUnion, additions ...[]protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	out := append([]protocol.IDataObjectUnion{}, base...)
	for _, group := range additions {
		out = append(out, group...)
	}
	return out
}

func cpDedupeMissionUpdates(updates []protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	other := make([]protocol.IDataObjectUnion, 0, len(updates))
	missions := make([]*protocol.CharacterMission, 0)
	index := map[string]int{}
	for _, update := range updates {
		mission, ok := update.Value.(*protocol.CharacterMission)
		if !ok {
			other = append(other, update)
			continue
		}
		key := fmt.Sprintf("%d:%d", mission.CharacterBaseMasterId, mission.CharacterMissionMasterId)
		if existing, exists := index[key]; exists {
			missions[existing] = mission
		} else {
			index[key] = len(missions)
			missions = append(missions, mission)
		}
	}
	for _, mission := range missions {
		other = append(other, protocol.IDataObjectUnion{Value: mission})
	}
	return other
}

func (s *CharacterPosterService) persistBonus(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	bonus float64,
	nowMs int64,
) (*protocol.UserBonus, error) {
	var existing struct {
		UserID       int64 `gorm:"column:user_id"`
		BonusType    int32 `gorm:"column:bonus_type"`
		BonusMaster  int64 `gorm:"column:bonus_master_id"`
		Value        float64
		CurrentLogin int32 `gorm:"column:current_login_count"`
	}
	err := tx.WithContext(ctx).Table("user_bonuses").
		Select("user_id, bonus_type, bonus_master_id, value, current_login_count").
		Where("user_id = ? AND bonus_type = 1 AND bonus_master_id = 0", userID).
		Take(&existing).Error
	stateJSON := `{"source":"character_experience"}`
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO user_bonuses (
				user_id, bonus_type, bonus_master_id, value, current_login_count,
				created_at, expires_at, state_json, updated_at, revision
			) VALUES (?, 1, 0, ?, 0, ?, NULL, ?::jsonb, ?, 1)
		`, userID, bonus, nowMs, stateJSON, nowMs).Error; err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else {
		if err := tx.WithContext(ctx).Table("user_bonuses").
			Where("user_id = ? AND bonus_type = 1 AND bonus_master_id = 0", userID).
			Updates(map[string]any{
				"value":      bonus,
				"expires_at": nil,
				"state_json": gorm.Expr("?::jsonb", stateJSON),
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, err
		}
	}
	var publicUserID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT public_user_id FROM auth_accounts WHERE id = ?`, userID,
	).Scan(&publicUserID).Error; err != nil {
		return nil, err
	}
	var bonusRow struct {
		ExperienceBonus     float64 `gorm:"column:experience_bonus"`
		LessonStarRankBonus float64 `gorm:"column:lesson_star_rank_bonus"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT
			COALESCE(MAX(CASE WHEN bonus_type = 1 THEN value END), 0) AS experience_bonus,
			COALESCE(MAX(CASE WHEN bonus_type = 2 THEN value END), 0) AS lesson_star_rank_bonus
		FROM user_bonuses WHERE user_id = ?
	`, userID).Scan(&bonusRow).Error; err != nil {
		return nil, err
	}
	return &protocol.UserBonus{
		Id:                  publicUserID,
		ExperienceBonus:     float32(bonusRow.ExperienceBonus),
		LessonStarRankBonus: float32(bonusRow.LessonStarRankBonus),
	}, nil
}

type cpExperienceItemUse struct {
	ItemMasterID         int64
	Quantity             int64
	AcquirableExperience int64
	Bonus                float64
}

type cpExperienceResult struct {
	BeforeLevel     int32
	AfterLevel      int32
	AfterExperience int64
	FinalBonus      float64
}

func cpExperienceScalar(rarity protocol.CharacterRarities) (int64, int64, error) {
	switch rarity {
	case protocol.CharacterRarities_Rare1:
		return 3, 10, nil
	case protocol.CharacterRarities_Rare2:
		return 5, 10, nil
	case protocol.CharacterRarities_Rare3:
		return 8, 10, nil
	case protocol.CharacterRarities_Rare4:
		return 1, 1, nil
	default:
		return 0, 0, cpReject(400, "unknown_character_rarity")
	}
}

func cpResolveLevelRows(
	md *protocol.MasterDatabase,
	nowMs int64,
	numerator, denominator int64,
) (map[int32]int64, int32, error) {
	if md == nil || md.CharacterLevelMaster == nil {
		return nil, 0, cpReject(400, "level_master_missing")
	}
	latest := map[int32]struct {
		start time.Time
		value int64
	}{}
	now := time.UnixMilli(nowMs).UTC()
	for _, row := range md.CharacterLevelMaster.All() {
		if row.Level <= 0 || row.ExperienceToLevelUp < 0 {
			continue
		}
		if !row.StartDate.IsZero() && row.StartDate.After(now) {
			continue
		}
		current, ok := latest[row.Level]
		if ok && row.StartDate.Before(current.start) {
			continue
		}
		value := row.ExperienceToLevelUp
		if numerator != denominator {
			if value > math.MaxInt64/numerator {
				return nil, 0, cpReject(400, "quantity_overflow")
			}
			value = value * numerator / denominator
		}
		if value < 0 {
			value = 0
		}
		latest[row.Level] = struct {
			start time.Time
			value int64
		}{start: row.StartDate, value: value}
	}
	if len(latest) == 0 {
		return nil, 0, cpReject(400, "level_master_missing")
	}
	levels := make(map[int32]int64, len(latest))
	maxLevel := int32(0)
	for level, row := range latest {
		levels[level] = row.value
		if level > maxLevel {
			maxLevel = level
		}
	}
	return levels, maxLevel, nil
}

func cpCalculateExperience(
	currentLevel int32,
	currentExperience int64,
	items []cpExperienceItemUse,
	levelCap int32,
	levels map[int32]int64,
	initialBonus float64,
) (cpExperienceResult, error) {
	if currentLevel <= 0 || currentExperience < 0 {
		return cpExperienceResult{}, cpReject(400, "invalid_character_progress")
	}
	if levelCap < currentLevel {
		return cpExperienceResult{}, cpReject(400, "invalid_level_cap")
	}
	ordered := append([]cpExperienceItemUse{}, items...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].AcquirableExperience == ordered[j].AcquirableExperience {
			return ordered[i].ItemMasterID < ordered[j].ItemMasterID
		}
		return ordered[i].AcquirableExperience < ordered[j].AcquirableExperience
	})
	granted := int64(0)
	bonus := initialBonus
	for _, item := range ordered {
		for index := int64(0); index < item.Quantity; index++ {
			unit := int64(math.Trunc(float64(item.AcquirableExperience) * ((100 + bonus) / 100)))
			if unit > 0 && granted > math.MaxInt64-unit {
				return cpExperienceResult{}, cpReject(400, "quantity_overflow")
			}
			granted += unit
			bonus += item.Bonus
		}
	}
	experience := currentExperience + granted
	level := currentLevel
	for level < levelCap {
		required, ok := levels[level]
		if !ok || required <= 0 {
			return cpExperienceResult{}, cpReject(400, "level_master_missing")
		}
		if experience < required {
			break
		}
		experience -= required
		level++
	}
	if level >= levelCap {
		experience = 0
	}
	return cpExperienceResult{
		BeforeLevel:     currentLevel,
		AfterLevel:      level,
		AfterExperience: experience,
		FinalBonus:      bonus,
	}, nil
}

func cpMergeExperiencePayloads(payloads []*protocol.UseExperienceItemsPayload) ([]cpExperienceItemUse, error) {
	if len(payloads) == 0 {
		return nil, cpReject(400, "empty_payload")
	}
	byID := map[int64]int64{}
	for _, payload := range payloads {
		if payload == nil {
			return nil, cpReject(400, "invalid_payload")
		}
		quantity := int64(payload.Quantity)
		if quantity > 0 && byID[payload.ItemMasterId] > math.MaxInt64-quantity {
			return nil, cpReject(400, "quantity_overflow")
		}
		if quantity < 0 && byID[payload.ItemMasterId] < math.MinInt64-quantity {
			return nil, cpReject(400, "quantity_overflow")
		}
		byID[payload.ItemMasterId] += quantity
	}
	for id, quantity := range byID {
		if id <= 0 || quantity <= 0 {
			delete(byID, id)
		}
	}
	ids := make([]int64, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]cpExperienceItemUse, 0, len(ids))
	for _, id := range ids {
		out = append(out, cpExperienceItemUse{ItemMasterID: id, Quantity: byID[id]})
	}
	return out, nil
}

func (s *CharacterPosterService) resolveExperienceMasters(md *protocol.MasterDatabase) map[int64]*protocol.CharacterExperienceItemMaster {
	out := map[int64]*protocol.CharacterExperienceItemMaster{}
	if md == nil || md.CharacterExperienceItemMaster == nil {
		return out
	}
	for _, row := range md.CharacterExperienceItemMaster.All() {
		if row.ItemMasterId <= 0 || row.AcquirableExperience <= 0 {
			continue
		}
		if _, exists := out[row.ItemMasterId]; !exists {
			rowCopy := row
			out[row.ItemMasterId] = &rowCopy
		}
	}
	return out
}

func (s *CharacterPosterService) readPlayerRankLimit(ctx context.Context, tx *gorm.DB, userID int64) (int32, error) {
	var row struct {
		PlayerRankLimit int32 `gorm:"column:player_rank_limit"`
	}
	err := tx.WithContext(ctx).Table("user_profiles").
		Select("player_rank_limit").
		Where("user_id = ?", userID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, cpReject(400, "user_profile_not_found")
	}
	if err != nil {
		return 0, err
	}
	return row.PlayerRankLimit, nil
}

func (s *CharacterPosterService) readExperienceBonus(ctx context.Context, tx *gorm.DB, userID, nowMs int64) (float64, error) {
	var value float64
	if err := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(MAX(value), 0) FROM user_bonuses
		WHERE user_id = ? AND bonus_type = 1 AND (expires_at IS NULL OR expires_at > ?)
	`, userID, nowMs).Scan(&value).Error; err != nil {
		return 0, err
	}
	return value, nil
}

func (s *CharacterPosterService) updateCharacterFields(
	ctx context.Context,
	tx *gorm.DB,
	row *cpCharacterRow,
	fields map[string]any,
	nowMs int64,
) error {
	fields["updated_at"] = nowMs
	fields["revision"] = gorm.Expr("revision + 1")
	if err := tx.WithContext(ctx).Table("character_instances").
		Where("id = ?", row.ID).Updates(fields).Error; err != nil {
		return err
	}
	row.UpdatedAt = nowMs
	row.Revision++
	return nil
}

func cpCharacterExperienceHash(characterID int64, items []cpExperienceItemUse) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, fmt.Sprintf("%d:%d", item.ItemMasterID, item.Quantity))
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s", characterID, strings.Join(parts, ","))))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func cpBulkRequestHash(payloads []*protocol.BulkLevelUpPayload) string {
	parts := make([]string, 0, len(payloads))
	for _, payload := range payloads {
		parts = append(parts, fmt.Sprintf("%d:%d", payload.CharacterId, payload.Order))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func cpReadExperienceReplay(
	ctx context.Context,
	tx *gorm.DB,
	table string,
	accountID int64,
	operationID, hash string,
) (*cpReplaySnapshot, bool, error) {
	if operationID == "" {
		return nil, false, nil
	}
	var row struct {
		RequestHash      string `gorm:"column:request_hash"`
		ResponseSnapshot []byte `gorm:"column:response_snapshot"`
	}
	err := tx.WithContext(ctx).Table(table).
		Select("request_hash, response_snapshot").
		Where("account_id = ? AND operation_id = ?", accountID, operationID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if row.RequestHash != hash {
		return nil, false, cpReject(409, "request_conflict")
	}
	var snapshot cpReplaySnapshot
	if err := msgpack.Unmarshal(row.ResponseSnapshot, &snapshot); err != nil {
		return nil, false, err
	}
	return &snapshot, true, nil
}

func cpStoreReplay(
	ctx context.Context,
	tx *gorm.DB,
	table string,
	accountID int64,
	operationID string,
	characterID int64,
	hash string,
	snapshot cpReplaySnapshot,
	nowMs int64,
) error {
	if operationID == "" {
		return nil
	}
	raw, err := msgpack.Marshal(snapshot)
	if err != nil {
		return err
	}
	if table == "character_experience_operations" {
		return tx.WithContext(ctx).Exec(`
			INSERT INTO character_experience_operations (
				account_id, operation_id, character_id, request_hash, response_snapshot, created_at
			) VALUES (?, ?, ?, ?, ?, ?)
		`, accountID, operationID, characterID, hash, raw, nowMs).Error
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO character_bulk_level_up_operations (
			account_id, operation_id, request_hash, response_snapshot, created_at
		) VALUES (?, ?, ?, ?, ?)
	`, accountID, operationID, hash, raw, nowMs).Error
}

// --- Characters ---

func (s *CharacterPosterService) AddCharacterExperience(
	ctx context.Context,
	accountID, characterID int64,
	payloads []*protocol.UseExperienceItemsPayload,
) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.AddCharacterExperienceWithOperation(ctx, accountID, characterID, payloads, "")
}

func (s *CharacterPosterService) AddCharacterExperienceWithOperation(
	ctx context.Context,
	accountID, characterID int64,
	payloads []*protocol.UseExperienceItemsPayload,
	operationID string,
) (*InventoryResult[*protocol.BooleanResult], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	requested, err := cpMergeExperiencePayloads(payloads)
	if err != nil {
		return nil, err
	}
	requestHash := cpCharacterExperienceHash(characterID, requested)
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		replay, found, err := cpReadExperienceReplay(
			ctx, tx, "character_experience_operations", accountID, operationID, requestHash,
		)
		if err != nil {
			return err
		}
		if found {
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: replay.Updates,
			}
			if replay.HasEffect {
				out.Effects = []any{0, []uint16{replay.BeforeLevel, replay.AfterLevel}}
			}
			return nil
		}
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		master, ok := cpCharacterMaster(md, character.CharacterMasterID)
		if !ok {
			return cpReject(400, "character_master_missing")
		}
		experienceMasters := s.resolveExperienceMasters(md)
		uses := make([]cpExperienceItemUse, 0, len(requested))
		for _, item := range requested {
			master, ok := experienceMasters[item.ItemMasterID]
			if !ok {
				return cpReject(400, "unsupported_exp_item")
			}
			uses = append(uses, cpExperienceItemUse{
				ItemMasterID:         item.ItemMasterID,
				Quantity:             item.Quantity,
				AcquirableExperience: master.AcquirableExperience,
				Bonus:                float64(master.AcquirableExperienceBonus),
			})
		}
		itemIDs := make([]int64, 0, len(uses))
		for _, item := range uses {
			itemIDs = append(itemIDs, item.ItemMasterID)
		}
		stocks, err := s.lockItemStacks(ctx, tx, accountID, itemIDs)
		if err != nil {
			return err
		}
		for _, item := range uses {
			if stocks[item.ItemMasterID] < item.Quantity {
				return cpReject(400, "insufficient_stock")
			}
		}
		numerator, denominator, err := cpExperienceScalar(master.Rarity)
		if err != nil {
			return err
		}
		levels, maxLevel, err := cpResolveLevelRows(md, nowMs, numerator, denominator)
		if err != nil {
			return err
		}
		rankLimit, err := s.readPlayerRankLimit(ctx, tx, accountID)
		if err != nil {
			return err
		}
		levelCap := maxLevel
		if rankLimit < levelCap {
			levelCap = rankLimit
		}
		if character.Level >= levelCap {
			return cpReject(400, "level_cap")
		}
		bonus, err := s.readExperienceBonus(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		calculation, err := cpCalculateExperience(
			character.Level, character.Experience, uses, levelCap, levels, bonus,
		)
		if err != nil {
			return err
		}
		required := map[int64]int64{}
		for _, item := range uses {
			required[item.ItemMasterID] += item.Quantity
		}
		itemUpdates, err := s.consumeItemStacks(ctx, tx, accountID, required, nowMs, "insufficient_stock")
		if err != nil {
			return err
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"level":      calculation.AfterLevel,
			"experience": calculation.AfterExperience,
		}, nowMs); err != nil {
			return err
		}
		character.Level = calculation.AfterLevel
		character.Experience = calculation.AfterExperience
		characterUpdate, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		bonusUpdate, err := s.persistBonus(ctx, tx, accountID, calculation.FinalBonus, nowMs)
		if err != nil {
			return err
		}
		missionUpdates, err := s.reconcileCharacterMissions(
			ctx, tx, accountID, []int64{character.CharacterBaseMasterID}, nowMs,
		)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{
			{Value: characterUpdate},
		}
		updates = append(updates, itemUpdates...)
		updates = append(updates, protocol.IDataObjectUnion{Value: bonusUpdate})
		updates = append(updates, missionUpdates...)
		snapshot := cpReplaySnapshot{Updates: updates}
		if calculation.BeforeLevel != calculation.AfterLevel {
			snapshot.HasEffect = true
			snapshot.BeforeLevel = uint16(calculation.BeforeLevel)
			snapshot.AfterLevel = uint16(calculation.AfterLevel)
		}
		if err := cpStoreReplay(
			ctx, tx, "character_experience_operations", accountID, operationID,
			characterID, requestHash, snapshot, nowMs,
		); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: updates,
		}
		if snapshot.HasEffect {
			out.Effects = []any{0, []uint16{snapshot.BeforeLevel, snapshot.AfterLevel}}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) BulkLevelUpCharacters(
	ctx context.Context,
	accountID int64,
	payloads []*protocol.BulkLevelUpPayload,
) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.BulkLevelUpCharactersWithOperation(ctx, accountID, payloads, "")
}

func (s *CharacterPosterService) BulkLevelUpCharactersWithOperation(
	ctx context.Context,
	accountID int64,
	payloads []*protocol.BulkLevelUpPayload,
	operationID string,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if len(payloads) == 0 {
		return nil, cpReject(400, "invalid_payload")
	}
	ordered := append([]*protocol.BulkLevelUpPayload{}, payloads...)
	seenIDs := map[int64]struct{}{}
	for _, payload := range ordered {
		if payload == nil || payload.CharacterId <= 0 || payload.Order < 0 {
			return nil, cpReject(400, "invalid_payload")
		}
		if _, exists := seenIDs[payload.CharacterId]; exists {
			return nil, cpReject(400, "invalid_payload")
		}
		seenIDs[payload.CharacterId] = struct{}{}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Order == ordered[j].Order {
			return ordered[i].CharacterId < ordered[j].CharacterId
		}
		return ordered[i].Order < ordered[j].Order
	})
	requestHash := cpBulkRequestHash(ordered)
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		replay, found, err := cpReadExperienceReplay(
			ctx, tx, "character_bulk_level_up_operations", accountID, operationID, requestHash,
		)
		if err != nil {
			return err
		}
		if found {
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: replay.Updates,
			}
			return nil
		}
		characters := make([]cpCharacterRow, 0, len(ordered))
		byID := map[int64]*cpCharacterRow{}
		for _, payload := range ordered {
			character, err := s.findCharacterByProtocolID(ctx, tx, accountID, payload.CharacterId, true)
			if err != nil {
				if errors.Is(err, ErrInventoryNotFound) {
					return cpReject(404, "character_not_found")
				}
				var rejected *characterPosterError
				if errors.As(err, &rejected) && rejected.status == 404 {
					return cpReject(404, "character_not_found")
				}
				return err
			}
			characters = append(characters, *character)
			byID[character.ProtocolObjectID] = &characters[len(characters)-1]
		}
		masterSeen := map[int64]struct{}{}
		for i := range characters {
			if _, exists := masterSeen[characters[i].CharacterMasterID]; exists {
				return cpReject(500, "duplicate_character_master")
			}
			masterSeen[characters[i].CharacterMasterID] = struct{}{}
		}
		rankLimit, err := s.readPlayerRankLimit(ctx, tx, accountID)
		if err != nil {
			return err
		}
		type bulkState struct {
			Character *cpCharacterRow
			Order     int32
			LevelCap  int32
			Levels    map[int32]int64
		}
		states := make([]bulkState, 0, len(ordered))
		for _, payload := range ordered {
			character := byID[payload.CharacterId]
			master, ok := cpCharacterMaster(md, character.CharacterMasterID)
			if !ok {
				return cpReject(500, "character_master_missing")
			}
			numerator, denominator, err := cpExperienceScalar(master.Rarity)
			if err != nil {
				return err
			}
			levels, maxLevel, err := cpResolveLevelRows(md, nowMs, numerator, denominator)
			if err != nil {
				return err
			}
			levelCap := maxLevel
			if rankLimit < levelCap {
				levelCap = rankLimit
			}
			states = append(states, bulkState{
				Character: character,
				Order:     payload.Order,
				LevelCap:  levelCap,
				Levels:    levels,
			})
		}
		experienceMasters := s.resolveExperienceMasters(md)
		itemIDs := make([]int64, 0, len(experienceMasters))
		for id := range experienceMasters {
			itemIDs = append(itemIDs, id)
		}
		sort.Slice(itemIDs, func(i, j int) bool { return itemIDs[i] < itemIDs[j] })
		var stockRows []cpItemStackRow
		if len(itemIDs) > 0 {
			if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
				Table("asset_item_stacks").
				Select("user_id, item_type, item_master_id, quantity").
				Where("user_id = ? AND item_type = ? AND item_master_id IN ? AND quantity > 0",
					accountID, int32(protocol.ThingTypes_Item), itemIDs).
				Find(&stockRows).Error; err != nil {
				return err
			}
		}
		type mutableItem struct {
			Item      cpExperienceItemUse
			Remaining int64
			Used      int64
		}
		items := make([]*mutableItem, 0, len(stockRows))
		for _, row := range stockRows {
			master, ok := experienceMasters[row.ItemMasterID]
			if !ok {
				continue
			}
			items = append(items, &mutableItem{
				Item: cpExperienceItemUse{
					ItemMasterID:         row.ItemMasterID,
					AcquirableExperience: master.AcquirableExperience,
					Bonus:                float64(master.AcquirableExperienceBonus),
				},
				Remaining: row.Quantity,
			})
		}
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Item.AcquirableExperience == items[j].Item.AcquirableExperience {
				return items[i].Item.ItemMasterID < items[j].Item.ItemMasterID
			}
			return items[i].Item.AcquirableExperience < items[j].Item.AcquirableExperience
		})
		bonus, err := s.readExperienceBonus(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		for {
			var selected *bulkState
			for i := range states {
				if selected == nil ||
					states[i].Character.Level < selected.Character.Level ||
					(states[i].Character.Level == selected.Character.Level && states[i].Order < selected.Order) {
					selected = &states[i]
				}
			}
			if selected == nil || selected.Character.Level >= selected.LevelCap {
				break
			}
			levelBefore := selected.Character.Level
			for {
				var item *mutableItem
				for _, candidate := range items {
					if candidate.Remaining > 0 {
						item = candidate
						break
					}
				}
				if item == nil {
					goto calculationDone
				}
				unit := cpExperienceItemUse{
					ItemMasterID:         item.Item.ItemMasterID,
					Quantity:             1,
					AcquirableExperience: item.Item.AcquirableExperience,
					Bonus:                item.Item.Bonus,
				}
				calc, err := cpCalculateExperience(
					selected.Character.Level, selected.Character.Experience,
					[]cpExperienceItemUse{unit}, selected.LevelCap, selected.Levels, bonus,
				)
				if err != nil {
					return err
				}
				item.Remaining--
				item.Used++
				selected.Character.Level = calc.AfterLevel
				selected.Character.Experience = calc.AfterExperience
				bonus = calc.FinalBonus
				if selected.Character.Level > levelBefore {
					break
				}
			}
		}
	calculationDone:
		required := map[int64]int64{}
		itemUpdates := make([]protocol.IDataObjectUnion, 0)
		for _, item := range items {
			if item.Used <= 0 {
				continue
			}
			required[item.Item.ItemMasterID] = item.Used
		}
		requiredIDs := make([]int64, 0, len(required))
		for id := range required {
			requiredIDs = append(requiredIDs, id)
		}
		sort.Slice(requiredIDs, func(i, j int) bool { return requiredIDs[i] < requiredIDs[j] })
		for _, id := range requiredIDs {
			stock, err := s.readItemStock(ctx, tx, accountID, id)
			if err != nil {
				return err
			}
			if stock < required[id] {
				return cpReject(409, "inventory_conflict")
			}
			if err := tx.WithContext(ctx).Table("asset_item_stacks").
				Where("user_id = ? AND item_type = ? AND item_master_id = ?",
					accountID, int32(protocol.ThingTypes_Item), id).
				Updates(map[string]any{
					"quantity":   stock - required[id],
					"updated_at": nowMs,
					"revision":   gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			itemUpdates = append(itemUpdates, protocol.IDataObjectUnion{Value: &protocol.Item{
				Id:           id,
				ItemMasterId: id,
				Stock:        int32(stock - required[id]),
			}})
		}
		characterUpdates := make([]protocol.IDataObjectUnion, 0, len(states))
		for i := range states {
			state := &states[i]
			if err := s.updateCharacterFields(ctx, tx, state.Character, map[string]any{
				"level":      state.Character.Level,
				"experience": state.Character.Experience,
			}, nowMs); err != nil {
				return err
			}
			update, err := s.projectCharacter(ctx, tx, state.Character, false, md)
			if err != nil {
				return err
			}
			characterUpdates = append(characterUpdates, protocol.IDataObjectUnion{Value: update})
		}
		bonusUpdate, err := s.persistBonus(ctx, tx, accountID, bonus, nowMs)
		if err != nil {
			return err
		}
		baseIDs := make([]int64, 0, len(states))
		for _, state := range states {
			baseIDs = append(baseIDs, state.Character.CharacterBaseMasterID)
		}
		missionUpdates, err := s.reconcileCharacterMissions(ctx, tx, accountID, baseIDs, nowMs)
		if err != nil {
			return err
		}
		updates := make([]protocol.IDataObjectUnion, 0,
			len(itemUpdates)+len(characterUpdates)+1+len(missionUpdates))
		updates = append(updates, itemUpdates...)
		updates = append(updates, characterUpdates...)
		updates = append(updates, protocol.IDataObjectUnion{Value: bonusUpdate})
		updates = append(updates, missionUpdates...)
		if err := cpStoreReplay(
			ctx, tx, "character_bulk_level_up_operations", accountID, operationID,
			0, requestHash, cpReplaySnapshot{Updates: updates}, nowMs,
		); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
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

func (s *CharacterPosterService) AwakenCharacter(
	ctx context.Context,
	accountID, characterID int64,
) (*InventoryResult[*protocol.BooleanResult], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		if character.AwakeningLevel < 0 || character.AwakeningLevel > 1 {
			return cpReject(500, "invalid_awakening_phase")
		}
		requirements, err := cpAwakeningRequirements(md, character.CharacterMasterID, character.AwakeningLevel)
		if err != nil {
			return err
		}
		if character.AwakeningLevel == 1 {
			replayRequirements, err := cpAwakeningRequirements(md, character.CharacterMasterID, 0)
			if err != nil {
				return err
			}
			updates, err := s.projectAwakeningReplay(ctx, tx, md, character, replayRequirements)
			if err != nil {
				return err
			}
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}
		if character.Level < 25 {
			return cpReject(400, "level_too_low")
		}
		required := map[int64]int64{}
		for _, req := range requirements {
			required[req.ItemMasterID] = req.Quantity
		}
		itemUpdates, err := s.consumeItemStacks(ctx, tx, accountID, required, nowMs, "insufficient_item")
		if err != nil {
			return err
		}
		supports := cpSupportsAwakenedCard(md, character.CharacterMasterID)
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"awakening_level":          int32(1),
			"display_awakening_status": supports,
		}, nowMs); err != nil {
			return err
		}
		character.AwakeningLevel = 1
		character.DisplayAwakeningStatus = supports
		characterUpdate, err := s.projectCharacter(ctx, tx, character, true, md)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
		updates = append(updates, itemUpdates...)
		out = InventoryResult[*protocol.BooleanResult]{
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

func (s *CharacterPosterService) projectAwakeningReplay(
	ctx context.Context,
	tx *gorm.DB,
	md *protocol.MasterDatabase,
	character *cpCharacterRow,
	requirements []cpAwakeningRequirement,
) ([]protocol.IDataObjectUnion, error) {
	characterUpdate, err := s.projectCharacter(ctx, tx, character, true, md)
	if err != nil {
		return nil, err
	}
	updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
	for _, req := range requirements {
		stock, err := s.readItemStock(ctx, tx, character.UserID, req.ItemMasterID)
		if err != nil {
			return nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           req.ItemMasterID,
			ItemMasterId: req.ItemMasterID,
			Stock:        int32(stock),
		}})
	}
	return updates, nil
}

type cpAwakeningRequirement struct {
	ItemMasterID int64
	Quantity     int64
}

func cpAwakeningRequirements(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	phase int32,
) ([]cpAwakeningRequirement, error) {
	master, ok := cpCharacterMaster(md, characterMasterID)
	if !ok {
		return nil, cpReject(500, "character_master_missing")
	}
	if master.CharacterAwakeningItemGroupMasterId == nil || *master.CharacterAwakeningItemGroupMasterId <= 0 {
		return nil, cpReject(400, "awakening_not_supported")
	}
	if md.CharacterAwakeningItemGroupMaster == nil {
		return nil, cpReject(500, "awakening_group_missing")
	}
	group, ok := md.CharacterAwakeningItemGroupMaster.Find(*master.CharacterAwakeningItemGroupMasterId)
	if !ok {
		return nil, cpReject(500, "awakening_group_missing")
	}
	validItems := map[int64]struct{}{}
	if md.ItemMaster != nil {
		for _, item := range md.ItemMaster.All() {
			if item.Id > 0 {
				validItems[item.Id] = struct{}{}
			}
		}
	}
	rows := make([]*protocol.CharacterAwakeningItemMaster, 0)
	for _, item := range group.Items {
		if item != nil && item.AwakeningPhase == phase {
			rows = append(rows, item)
		}
	}
	if len(rows) == 0 {
		return nil, cpReject(500, "awakening_items_missing")
	}
	quantities := map[int64]int64{}
	for _, row := range rows {
		if row.ItemMasterId <= 0 || row.RequiredQuantity <= 0 {
			return nil, cpReject(500, "awakening_item_invalid")
		}
		if _, ok := validItems[row.ItemMasterId]; !ok {
			return nil, cpReject(500, "awakening_item_invalid")
		}
		quantities[row.ItemMasterId] += int64(row.RequiredQuantity)
	}
	ids := make([]int64, 0, len(quantities))
	for id := range quantities {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]cpAwakeningRequirement, 0, len(ids))
	for _, id := range ids {
		out = append(out, cpAwakeningRequirement{ItemMasterID: id, Quantity: quantities[id]})
	}
	return out, nil
}

func (s *CharacterPosterService) SwitchDisplayAwakeningStatus(
	ctx context.Context,
	accountID, characterID int64,
) (*InventoryResult[*protocol.BooleanResult], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		if !cpSupportsAwakenedCard(md, character.CharacterMasterID) || character.AwakeningLevel < 1 {
			return cpReject(400, "awakening_not_supported")
		}
		next := !character.DisplayAwakeningStatus
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"display_awakening_status": next,
		}, nowMs); err != nil {
			return err
		}
		character.DisplayAwakeningStatus = next
		update, err := s.projectCharacter(ctx, tx, character, true, md)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: update}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) ReleaseSideStory(
	ctx context.Context,
	accountID, characterMasterID int64,
	order protocol.CharacterEpisodeOrder,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if order != protocol.CharacterEpisodeOrder_First && order != protocol.CharacterEpisodeOrder_Second {
		return nil, cpReject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	plan, err := cpResolveSideStoryPlan(md, characterMasterID, order)
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByMasterID(ctx, tx, accountID, characterMasterID, true)
		if err != nil {
			return err
		}
		before := protocol.CharacterEpisodeOrder(character.ReleasedEpisodeOrder)
		if before >= order {
			updates, err := s.projectSideStoryUpdates(ctx, tx, md, character, plan.Requirements)
			if err != nil {
				return err
			}
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}
		var expected protocol.CharacterEpisodeOrder
		switch before {
		case protocol.CharacterEpisodeOrder_None:
			expected = protocol.CharacterEpisodeOrder_First
		case protocol.CharacterEpisodeOrder_First:
			expected = protocol.CharacterEpisodeOrder_Second
		default:
			return cpReject(400, "all_episodes_released")
		}
		if order != expected {
			return cpReject(400, "invalid_episode_sequence")
		}
		if character.Level < plan.RequiredCharacterLevel {
			return cpReject(400, "insufficient_character_level")
		}
		if order == protocol.CharacterEpisodeOrder_Second &&
			protocol.CharacterEpisodeOrder(character.ReadEpisodeOrder) < protocol.CharacterEpisodeOrder_First {
			return cpReject(400, "previous_episode_not_read")
		}
		required := map[int64]int64{}
		for _, req := range plan.Requirements {
			required[req.ItemMasterID] = req.Quantity
		}
		if _, err := s.consumeItemStacks(ctx, tx, accountID, required, nowMs, "insufficient_item"); err != nil {
			return err
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"released_episode_order": int32(order),
		}, nowMs); err != nil {
			return err
		}
		character.ReleasedEpisodeOrder = int32(order)
		updates, err := s.projectSideStoryUpdates(ctx, tx, md, character, plan.Requirements)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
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

type cpSideStoryRequirement struct {
	ItemMasterID int64
	Quantity     int64
	DisplayOrder int32
}

type cpSideStoryPlan struct {
	RequiredCharacterLevel int32
	Requirements           []cpSideStoryRequirement
}

func cpResolveSideStoryPlan(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	order protocol.CharacterEpisodeOrder,
) (*cpSideStoryPlan, error) {
	character, ok := cpCharacterMaster(md, characterMasterID)
	if !ok {
		return nil, cpReject(404, "character_master_not_found")
	}
	if md.CharacterEpisodeMaster == nil {
		return nil, cpReject(404, "episode_master_not_found")
	}
	var episode *protocol.CharacterEpisodeMaster
	for _, row := range md.CharacterEpisodeMaster.All() {
		if row.CharacterMasterId == characterMasterID && row.EpisodeOrder == order {
			rowCopy := row
			episode = &rowCopy
			break
		}
	}
	if episode == nil || episode.EpisodeMasterId <= 0 || episode.RequiredCharacterLevel <= 0 {
		return nil, cpReject(404, "episode_master_not_found")
	}
	var groupID int64
	switch order {
	case protocol.CharacterEpisodeOrder_First:
		groupID = character.FirstEpisodeReleaseItemGroupId
	case protocol.CharacterEpisodeOrder_Second:
		groupID = character.SecondEpisodeReleaseItemGroupId
	default:
		return nil, cpReject(400, "invalid_order")
	}
	plan := &cpSideStoryPlan{
		RequiredCharacterLevel: episode.RequiredCharacterLevel,
		Requirements:           []cpSideStoryRequirement{},
	}
	if groupID <= 0 {
		return plan, nil
	}
	if md.CharacterEpisodeReleaseItemGroupMaster == nil {
		return nil, cpReject(500, "release_item_group_not_found")
	}
	group, ok := md.CharacterEpisodeReleaseItemGroupMaster.Find(groupID)
	if !ok {
		return nil, cpReject(500, "release_item_group_not_found")
	}
	rows := append([]*protocol.CharacterEpisodeReleaseItemMaster{}, group.Items...)
	if len(rows) == 0 {
		return nil, cpReject(500, "release_item_group_invalid")
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Order < rows[j].Order })
	type agg struct {
		quantity int64
		order    int32
	}
	quantities := map[int64]agg{}
	for _, row := range rows {
		if row == nil || row.ItemMasterId <= 0 || row.RequiredQuantity <= 0 {
			return nil, cpReject(500, "release_item_group_invalid")
		}
		current, exists := quantities[row.ItemMasterId]
		if !exists || row.Order < current.order {
			current.order = row.Order
		}
		current.quantity += int64(row.RequiredQuantity)
		quantities[row.ItemMasterId] = current
	}
	ids := make([]int64, 0, len(quantities))
	for id := range quantities {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if quantities[ids[i]].order == quantities[ids[j]].order {
			return ids[i] < ids[j]
		}
		return quantities[ids[i]].order < quantities[ids[j]].order
	})
	for _, id := range ids {
		plan.Requirements = append(plan.Requirements, cpSideStoryRequirement{
			ItemMasterID: id,
			Quantity:     quantities[id].quantity,
			DisplayOrder: quantities[id].order,
		})
	}
	return plan, nil
}

func (s *CharacterPosterService) projectSideStoryUpdates(
	ctx context.Context,
	tx *gorm.DB,
	md *protocol.MasterDatabase,
	character *cpCharacterRow,
	requirements []cpSideStoryRequirement,
) ([]protocol.IDataObjectUnion, error) {
	characterUpdate, err := s.projectCharacter(ctx, tx, character, false, md)
	if err != nil {
		return nil, err
	}
	updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
	for _, req := range requirements {
		stock, err := s.readItemStock(ctx, tx, character.UserID, req.ItemMasterID)
		if err != nil {
			return nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id:           req.ItemMasterID,
			ItemMasterId: req.ItemMasterID,
			Stock:        int32(stock),
		}})
	}
	return updates, nil
}

type cpBloomStage struct {
	Stage                int32
	Type                 protocol.TalentBloomItemTypes
	RequiredPieceAmount  int32
	GenericBloomItemID   *int64
	RequiredItemMasterID *int64
	RequiredItemAmount   int32
}

type cpBloomPlan struct {
	CharacterMasterID  int64
	CharacterBaseID    int64
	ForbidGenericItems bool
	IsPairActor        bool
	Stages             []cpBloomStage
	Rewards            []*protocol.CharacterBloomRewardMaster
}

func (s *CharacterPosterService) resolveBloomPlan(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	currentStage, stageTo int32,
	nowMs int64,
) (*cpBloomPlan, error) {
	character, ok := cpCharacterMaster(md, characterMasterID)
	if !ok {
		return nil, cpReject(400, "character_master_missing")
	}
	if character.Id <= 0 || character.CharacterBaseMasterId <= 0 || character.Rarity == 0 {
		return nil, cpReject(400, "character_master_invalid")
	}
	rowsByStage := map[int32]*protocol.CharacterBloomItemMaster{}
	if md.CharacterBloomItemMaster != nil {
		for _, row := range md.CharacterBloomItemMaster.All() {
			if row.Rarity != character.Rarity || row.CurrentStage < 0 {
				continue
			}
			if _, exists := rowsByStage[row.CurrentStage]; !exists {
				rowCopy := row
				rowsByStage[row.CurrentStage] = &rowCopy
			}
		}
	}
	actualMax := int32(0)
	for stage := range rowsByStage {
		if stage+1 > actualMax {
			actualMax = stage + 1
		}
	}
	releasedMax := int32(5)
	now := timeUnixMilli(nowMs)
	if character.MaxTalentStageReleaseDate != nil &&
		!now.Before(*character.MaxTalentStageReleaseDate) {
		releasedMax = character.MaxTalentStage
	}
	maxStage := actualMax
	if releasedMax < maxStage {
		maxStage = releasedMax
	}
	if stageTo <= 0 || stageTo > maxStage {
		return nil, cpReject(400, "max_stage")
	}
	stages := make([]cpBloomStage, 0, stageTo-currentStage)
	for stage := currentStage; stage < stageTo; stage++ {
		row, ok := rowsByStage[stage]
		if !ok || row.RequiredPieceAmount < 0 {
			return nil, cpReject(400, "master_gap")
		}
		stages = append(stages, cpBloomStage{
			Stage:                stage,
			Type:                 row.TalentBloomItemType,
			RequiredPieceAmount:  row.RequiredPieceAmount,
			GenericBloomItemID:   row.GenericBloomItemMasterId,
			RequiredItemMasterID: row.RequiredItemMasterId,
			RequiredItemAmount:   cpInt32Value(row.RequiredItemAmount),
		})
	}
	rewards := make([]*protocol.CharacterBloomRewardMaster, 0)
	if character.BloomBonusGroupMasterId > 0 {
		if md.CharacterBloomBonusGroupMaster == nil {
			return nil, cpReject(400, "reward_master_missing")
		}
		group, ok := md.CharacterBloomBonusGroupMaster.Find(character.BloomBonusGroupMasterId)
		if !ok {
			return nil, cpReject(400, "reward_master_missing")
		}
		for _, row := range group.BloomRewards {
			if row == nil || row.Phase <= currentStage || row.Phase > stageTo {
				continue
			}
			if row.ThingId <= 0 || row.ThingQuantity <= 0 {
				return nil, cpReject(400, "reward_master_invalid")
			}
			rewards = append(rewards, row)
		}
		sort.SliceStable(rewards, func(i, j int) bool { return rewards[i].Phase < rewards[j].Phase })
	}
	return &cpBloomPlan{
		CharacterMasterID:  character.Id,
		CharacterBaseID:    character.CharacterBaseMasterId,
		ForbidGenericItems: character.ForbidGenericItemBloom,
		IsPairActor:        character.SecondaryCharacterBaseMasterId != nil && *character.SecondaryCharacterBaseMasterId > 0,
		Stages:             stages,
		Rewards:            rewards,
	}, nil
}

func timeUnixMilli(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}

func cpInt32Value(v *int32) int32 {
	if v == nil {
		return 0
	}
	return *v
}

func (s *CharacterPosterService) BloomTalent(
	ctx context.Context,
	accountID, characterID int64,
	stageTo int32,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if stageTo <= 0 {
		return nil, cpReject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		if character.TalentStage > stageTo {
			return cpReject(400, "stage_not_forward")
		}
		if character.TalentStage == stageTo {
			update, err := s.projectCharacter(ctx, tx, character, false, md)
			if err != nil {
				return err
			}
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: []protocol.IDataObjectUnion{{Value: update}},
			}
			return nil
		}
		plan, err := s.resolveBloomPlan(md, character.CharacterMasterID, character.TalentStage, stageTo, nowMs)
		if err != nil {
			return err
		}
		allStockIDs := make([]int64, 0)
		if md.CharacterPieceMaster != nil {
			for _, row := range md.CharacterPieceMaster.All() {
				if row.ItemMasterId > 0 {
					allStockIDs = append(allStockIDs, row.ItemMasterId)
				}
			}
		}
		if md.CharacterBaseBloomGenericItemMaster != nil {
			for _, row := range md.CharacterBaseBloomGenericItemMaster.All() {
				if row.ItemMasterId > 0 {
					allStockIDs = append(allStockIDs, row.ItemMasterId)
				}
			}
		}
		for _, stage := range plan.Stages {
			if stage.GenericBloomItemID != nil && *stage.GenericBloomItemID > 0 {
				allStockIDs = append(allStockIDs, *stage.GenericBloomItemID)
			}
			if stage.RequiredItemMasterID != nil && *stage.RequiredItemMasterID > 0 {
				allStockIDs = append(allStockIDs, *stage.RequiredItemMasterID)
			}
		}
		stocks, err := s.lockItemStacks(ctx, tx, accountID, allStockIDs)
		if err != nil {
			return err
		}
		deductions := map[int64]int64{}
		byType := map[protocol.TalentBloomItemTypes][]cpBloomStage{}
		for _, stage := range plan.Stages {
			byType[stage.Type] = append(byType[stage.Type], stage)
		}
		for itemType, group := range byType {
			requiredPieces := int64(0)
			for _, stage := range group {
				requiredPieces += int64(stage.RequiredPieceAmount)
			}
			if plan.IsPairActor && itemType == protocol.TalentBloomItemTypes_ActorPiece {
				requiredPieces *= 2
			}
			var specificID, baseID, globalID int64
			if md.CharacterPieceMaster != nil {
				for _, row := range md.CharacterPieceMaster.All() {
					if row.CharacterMasterId == plan.CharacterMasterID &&
						row.TalentBloomItemType == itemType && row.ItemMasterId > 0 {
						specificID = row.ItemMasterId
						break
					}
				}
			}
			if md.CharacterBaseBloomGenericItemMaster != nil {
				for _, row := range md.CharacterBaseBloomGenericItemMaster.All() {
					if row.CharacterBaseMasterId == plan.CharacterBaseID &&
						row.TalentBloomItemType == itemType && row.ItemMasterId > 0 {
						baseID = row.ItemMasterId
						break
					}
				}
			}
			globalSet := map[int64]struct{}{}
			for _, stage := range group {
				if stage.GenericBloomItemID != nil && *stage.GenericBloomItemID > 0 {
					globalSet[*stage.GenericBloomItemID] = struct{}{}
				}
			}
			if len(globalSet) > 1 {
				return cpReject(400, "master_gap")
			}
			for id := range globalSet {
				globalID = id
			}
			local := map[int64]int64{}
			remaining := requiredPieces
			consume := func(itemID int64) {
				if remaining <= 0 || itemID <= 0 {
					return
				}
				available := stocks[itemID] - local[itemID]
				if available <= 0 {
					return
				}
				if available > remaining {
					available = remaining
				}
				local[itemID] += available
				remaining -= available
			}
			consume(specificID)
			if !plan.ForbidGenericItems {
				consume(baseID)
				consume(globalID)
			}
			if remaining != 0 {
				return cpReject(400, "insufficient_piece")
			}
			for id, qty := range local {
				deductions[id] += qty
			}
			requiredExtra := map[int64]int64{}
			for _, stage := range group {
				if stage.RequiredItemMasterID != nil && *stage.RequiredItemMasterID > 0 && stage.RequiredItemAmount > 0 {
					requiredExtra[*stage.RequiredItemMasterID] += int64(stage.RequiredItemAmount)
				}
			}
			multiplier := int64(1)
			if plan.IsPairActor {
				multiplier = 2
			}
			for id, qty := range requiredExtra {
				deductions[id] += qty * multiplier
			}
		}
		for id, qty := range deductions {
			if stocks[id] < qty {
				return cpReject(400, "insufficient_piece")
			}
		}
		deductionUpdates := make([]protocol.IDataObjectUnion, 0, len(deductions))
		deductionIDs := make([]int64, 0, len(deductions))
		for id := range deductions {
			deductionIDs = append(deductionIDs, id)
		}
		sort.Slice(deductionIDs, func(i, j int) bool { return deductionIDs[i] < deductionIDs[j] })
		for _, id := range deductionIDs {
			stock := stocks[id] - deductions[id]
			if err := tx.WithContext(ctx).Table("asset_item_stacks").
				Where("user_id = ? AND item_type = ? AND item_master_id = ?",
					accountID, int32(protocol.ThingTypes_Item), id).
				Updates(map[string]any{
					"quantity":   stock,
					"updated_at": nowMs,
					"revision":   gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			deductionUpdates = append(deductionUpdates, protocol.IDataObjectUnion{Value: &protocol.Item{
				Id:           id,
				ItemMasterId: id,
				Stock:        int32(stock),
			}})
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"talent_stage": stageTo,
		}, nowMs); err != nil {
			return err
		}
		character.TalentStage = stageTo
		characterUpdate, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		grants := make([]cpThingGrant, 0, len(plan.Rewards))
		for _, reward := range plan.Rewards {
			grants = append(grants, cpThingGrant{
				Type:     reward.ThingType,
				MasterID: reward.ThingId,
				Quantity: int64(reward.ThingQuantity),
			})
		}
		rewardUpdates, _, err := s.grantThings(ctx, tx, accountID, md, grants, nowMs)
		if err != nil {
			return err
		}
		missionUpdates, err := s.reconcileCharacterMissions(
			ctx, tx, accountID, []int64{character.CharacterBaseMasterID}, nowMs,
		)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
		updates = append(updates, deductionUpdates...)
		updates = append(updates, rewardUpdates...)
		updates = append(updates, missionUpdates...)
		out = InventoryResult[*protocol.BooleanResult]{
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

func cpSenseMaxLevel(senseType protocol.SenseTypes) (int32, error) {
	switch senseType {
	case protocol.SenseTypes_Support,
		protocol.SenseTypes_Control,
		protocol.SenseTypes_Amplification,
		protocol.SenseTypes_Special,
		protocol.SenseTypes_Alternative:
		return 5, nil
	default:
		return 0, cpReject(400, "unsupported_sense_type")
	}
}

type cpSenseRequirement struct {
	ItemMasterID int64 `json:"ItemMasterId"`
	Quantity     int64 `json:"RequiredQuantity"`
}

func (s *CharacterPosterService) resolveSenseRequirements(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	priority protocol.SenseFirePriority,
	currentLevel, levelTo int32,
) ([]cpSenseRequirement, error) {
	character, ok := cpCharacterMaster(md, characterMasterID)
	if !ok {
		return nil, cpReject(400, "character_master_not_found")
	}
	var senseMasterID int64
	switch priority {
	case protocol.SenseFirePriority_Primary:
		if character.SenseMasterId <= 0 {
			return nil, cpReject(400, "invalid_priority")
		}
		senseMasterID = character.SenseMasterId
	case protocol.SenseFirePriority_Secondary:
		if character.SecondarySenseMasterId == nil || *character.SecondarySenseMasterId <= 0 {
			return nil, cpReject(400, "secondary_sense_not_available")
		}
		senseMasterID = *character.SecondarySenseMasterId
	default:
		return nil, cpReject(400, "invalid_priority")
	}
	if md.SenseMaster == nil {
		return nil, cpReject(400, "sense_master_not_found")
	}
	sense, ok := md.SenseMaster.Find(senseMasterID)
	if !ok {
		return nil, cpReject(400, "sense_master_not_found")
	}
	maxLevel, err := cpSenseMaxLevel(sense.Type)
	if err != nil {
		return nil, err
	}
	if levelTo > maxLevel {
		return nil, cpReject(400, "max_level")
	}
	if character.SenseEnhanceItemGroupMasterId <= 0 || md.CharacterSenseEnhanceItemGroupMaster == nil {
		return nil, cpReject(400, "master_group_not_found")
	}
	group, ok := md.CharacterSenseEnhanceItemGroupMaster.Find(character.SenseEnhanceItemGroupMasterId)
	if !ok {
		return nil, cpReject(400, "master_group_not_found")
	}
	rows := make([]*protocol.CharacterSenseEnhanceItemMaster, 0)
	for _, row := range group.Items {
		if row != nil && row.CurrentLevel >= currentLevel && row.CurrentLevel < levelTo {
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CurrentLevel < rows[j].CurrentLevel })
	configured := make([]int32, 0, len(rows))
	lastConfigured := int32(-1)
	for _, row := range rows {
		if row.CurrentLevel == lastConfigured {
			continue
		}
		configured = append(configured, row.CurrentLevel)
		lastConfigured = row.CurrentLevel
	}
	expected := make([]int32, 0, levelTo-currentLevel)
	for level := currentLevel; level < levelTo; level++ {
		expected = append(expected, level)
	}
	if len(configured) != len(expected) {
		return nil, cpReject(400, "master_gap")
	}
	for i := range configured {
		if configured[i] != expected[i] {
			return nil, cpReject(400, "master_gap")
		}
	}
	quantities := map[int64]int64{}
	for _, row := range rows {
		if row.ItemMasterId <= 0 || row.RequiredQuantity <= 0 {
			return nil, cpReject(400, "master_invalid")
		}
		quantities[row.ItemMasterId] += int64(row.RequiredQuantity)
	}
	ids := make([]int64, 0, len(quantities))
	for id := range quantities {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]cpSenseRequirement, 0, len(ids))
	for _, id := range ids {
		out = append(out, cpSenseRequirement{ItemMasterID: id, Quantity: quantities[id]})
	}
	return out, nil
}

func (s *CharacterPosterService) EnhanceSenseLevel(
	ctx context.Context,
	accountID, characterID int64,
	levelTo int32,
	priority protocol.SenseFirePriority,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if levelTo <= 0 || (priority != protocol.SenseFirePriority_Primary &&
		priority != protocol.SenseFirePriority_Secondary) {
		return nil, cpReject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		master, ok := cpCharacterMaster(md, character.CharacterMasterID)
		if !ok {
			return cpReject(400, "character_master_not_found")
		}
		var currentLevel int32
		if priority == protocol.SenseFirePriority_Primary {
			currentLevel = character.SenseLevel
			if currentLevel < 1 {
				currentLevel = 1
			}
		} else {
			if master.SecondarySenseMasterId == nil || *master.SecondarySenseMasterId <= 0 {
				return cpReject(400, "secondary_sense_not_available")
			}
			currentLevel = character.SecondarySenseLevel
			if currentLevel < 1 {
				currentLevel = 1
			}
		}
		if levelTo < currentLevel {
			return cpReject(400, "invalid_target")
		}
		requirements, err := s.resolveSenseRequirements(
			md, character.CharacterMasterID, priority, currentLevel, levelTo,
		)
		if err != nil {
			return err
		}
		if levelTo == currentLevel {
			replay, err := s.readSenseReplayRequirements(ctx, tx, accountID, characterID, priority, levelTo)
			if err != nil {
				return err
			}
			requirements = replay
		}
		normalizedPrimary := character.SenseLevel
		if normalizedPrimary < 1 {
			normalizedPrimary = 1
		}
		normalizedSecondary := int32(0)
		if master.SecondarySenseMasterId != nil && *master.SecondarySenseMasterId > 0 {
			normalizedSecondary = character.SecondarySenseLevel
			if normalizedSecondary < 1 {
				normalizedSecondary = 1
			}
		}
		changed := levelTo != currentLevel
		if changed {
			required := map[int64]int64{}
			for _, req := range requirements {
				required[req.ItemMasterID] = req.Quantity
			}
			if _, err := s.consumeItemStacks(ctx, tx, accountID, required, nowMs, "insufficient_item"); err != nil {
				return err
			}
			fields := map[string]any{
				"sense_level":           normalizedPrimary,
				"secondary_sense_level": normalizedSecondary,
			}
			if priority == protocol.SenseFirePriority_Primary {
				normalizedPrimary = levelTo
				fields["sense_level"] = levelTo
			} else {
				normalizedSecondary = levelTo
				fields["secondary_sense_level"] = levelTo
			}
			if err := s.updateCharacterFields(ctx, tx, character, fields, nowMs); err != nil {
				return err
			}
			character.SenseLevel = normalizedPrimary
			character.SecondarySenseLevel = normalizedSecondary
			raw, err := json.Marshal(requirements)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO character_sense_enhance_operations (
					user_id, character_id, priority, level_from, level_to,
					consumed_items_json, created_at
				) VALUES (?, ?, ?, ?, ?, ?::jsonb, ?)
				ON CONFLICT (user_id, character_id, priority, level_from, level_to)
				DO UPDATE SET consumed_items_json = EXCLUDED.consumed_items_json,
				              created_at = EXCLUDED.created_at
			`, accountID, characterID, int32(priority), currentLevel, levelTo, string(raw), nowMs).Error; err != nil {
				return err
			}
		} else {
			if character.SenseLevel != normalizedPrimary || character.SecondarySenseLevel != normalizedSecondary {
				if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
					"sense_level":           normalizedPrimary,
					"secondary_sense_level": normalizedSecondary,
				}, nowMs); err != nil {
					return err
				}
				character.SenseLevel = normalizedPrimary
				character.SecondarySenseLevel = normalizedSecondary
			}
		}
		characterUpdate, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: characterUpdate}}
		for _, req := range requirements {
			stock, err := s.readItemStock(ctx, tx, accountID, req.ItemMasterID)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
				Id:           req.ItemMasterID,
				ItemMasterId: req.ItemMasterID,
				Stock:        int32(stock),
			}})
		}
		if changed {
			missionUpdates, err := s.reconcileCharacterMissions(
				ctx, tx, accountID, []int64{character.CharacterBaseMasterID}, nowMs,
			)
			if err != nil {
				return err
			}
			updates = append(updates, missionUpdates...)
		}
		out = InventoryResult[*protocol.BooleanResult]{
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

func (s *CharacterPosterService) readSenseReplayRequirements(
	ctx context.Context,
	tx *gorm.DB,
	userID, characterID int64,
	priority protocol.SenseFirePriority,
	levelTo int32,
) ([]cpSenseRequirement, error) {
	var raw string
	err := tx.WithContext(ctx).Table("character_sense_enhance_operations").
		Select("consumed_items_json::text").
		Where("user_id = ? AND character_id = ? AND priority = ? AND level_to = ?",
			userID, characterID, int32(priority), levelTo).
		Order("created_at DESC").Limit(1).Take(&raw).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return []cpSenseRequirement{}, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return []cpSenseRequirement{}, nil
	}
	var out []cpSenseRequirement
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Character preferences and bases ---

func (s *CharacterPosterService) SetCharacterFavorite(
	ctx context.Context,
	accountID, characterID int64,
	favorite bool,
) (*InventoryResult[*protocol.BooleanResult], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"favorite": favorite,
		}, nowMs); err != nil {
			return err
		}
		character.Favorite = favorite
		update, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: update}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) UpdateCharacterSelectionType(
	ctx context.Context,
	accountID, characterID int64,
	selectionType protocol.CharacterSelectionTypes,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if selectionType != protocol.CharacterSelectionTypes_Primary &&
		selectionType != protocol.CharacterSelectionTypes_Secondary &&
		selectionType != protocol.CharacterSelectionTypes_Random {
		return nil, cpReject(400, "invalid_selection_type")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		character, err := s.findCharacterByProtocolID(ctx, tx, accountID, characterID, true)
		if err != nil {
			return err
		}
		master, _ := cpCharacterMaster(md, character.CharacterMasterID)
		var secondaryBaseID *int64
		if master != nil && master.SecondaryCharacterBaseMasterId != nil &&
			*master.SecondaryCharacterBaseMasterId > 0 {
			var baseID int64
			if err := tx.WithContext(ctx).Raw(
				`SELECT COALESCE(MIN(character_base_id), 0) FROM character_instances
				 WHERE user_id = ? AND character_base_master_id = ? AND character_base_id > 0`,
				accountID, *master.SecondaryCharacterBaseMasterId,
			).Scan(&baseID).Error; err != nil {
				return err
			}
			if baseID > 0 {
				secondaryBaseID = &baseID
			}
			if (selectionType == protocol.CharacterSelectionTypes_Secondary ||
				selectionType == protocol.CharacterSelectionTypes_Random) && baseID <= 0 {
				return cpReject(409, "secondary_character_not_owned")
			}
		} else if selectionType == protocol.CharacterSelectionTypes_Secondary ||
			selectionType == protocol.CharacterSelectionTypes_Random {
			return cpReject(409, "secondary_character_not_available")
		}
		if err := s.updateCharacterFields(ctx, tx, character, map[string]any{
			"selection_type":              int32(selectionType),
			"secondary_character_base_id": secondaryBaseID,
		}, nowMs); err != nil {
			return err
		}
		character.SelectionType = int32(selectionType)
		character.SecondaryCharacterBaseID = secondaryBaseID
		update, err := s.projectCharacter(ctx, tx, character, false, md)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: update}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) SetPortalCharacter(
	ctx context.Context,
	accountID, baseID, characterID int64,
	isAwakening bool,
) (*InventoryResult[*protocol.BooleanResult], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var userCharacters []cpCharacterRow
		if err := tx.WithContext(ctx).Raw(
			`SELECT `+cpCharacterSelectColumns+` FROM character_instances
			 WHERE user_id = ? ORDER BY id FOR UPDATE`, accountID,
		).Scan(&userCharacters).Error; err != nil {
			return err
		}
		var targetMasterID int64
		var targetBaseProtocolID int64
		bestExact := false
		for _, row := range userCharacters {
			if row.CharacterBaseMasterID == baseID || row.CharacterBaseID == baseID {
				exact := row.CharacterBaseMasterID == baseID
				if targetMasterID == 0 || (exact && !bestExact) {
					targetMasterID = row.CharacterBaseMasterID
					targetBaseProtocolID = row.CharacterBaseID
					bestExact = exact
				} else if exact == bestExact && row.CharacterBaseMasterID == targetMasterID &&
					row.CharacterBaseID > 0 && (targetBaseProtocolID == 0 || row.CharacterBaseID < targetBaseProtocolID) {
					targetBaseProtocolID = row.CharacterBaseID
				}
			}
		}
		if targetMasterID <= 0 || targetBaseProtocolID <= 0 {
			return cpReject(404, "character_base_not_found")
		}
		var selected *cpCharacterRow
		selectedExact := false
		for i := range userCharacters {
			row := &userCharacters[i]
			if row.CharacterMasterID == characterID || row.ProtocolObjectID == characterID {
				exact := row.CharacterMasterID == characterID
				if selected == nil || (exact && !selectedExact) {
					selected = row
					selectedExact = exact
				}
			}
		}
		if selected == nil {
			return cpReject(404, "character_not_found")
		}
		selectedMaster, _ := cpCharacterMaster(md, selected.CharacterMasterID)
		belongs := selected.CharacterBaseMasterID == targetMasterID ||
			(selectedMaster != nil && selectedMaster.SecondaryCharacterBaseMasterId != nil &&
				*selectedMaster.SecondaryCharacterBaseMasterId == targetMasterID)
		if !belongs {
			return cpReject(409, "character_actor_mismatch")
		}
		for i := range userCharacters {
			row := &userCharacters[i]
			if row.CharacterBaseMasterID != targetMasterID {
				continue
			}
			if err := s.updateCharacterFields(ctx, tx, row, map[string]any{
				"portal_character_id":             selected.CharacterMasterID,
				"portal_display_awakening_status": isAwakening,
			}, nowMs); err != nil {
				return err
			}
		}
		baseUpdate, err := s.projectPreferenceCharacterBase(
			ctx, tx, accountID, targetMasterID,
		)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: baseUpdate}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) SetCharacterBaseCostume(
	ctx context.Context,
	accountID, baseMasterID, costumeMasterID int64,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if err := NewUserDataService(s.c).EnsureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	if md.CharacterBaseMaster == nil {
		return nil, cpReject(404, "character_base_master_not_found")
	}
	if _, ok := md.CharacterBaseMaster.Find(baseMasterID); !ok {
		return nil, cpReject(404, "character_base_master_not_found")
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		rows, err := s.charactersForBase(ctx, tx, accountID, baseMasterID, true)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return cpReject(404, "character_not_owned")
		}
		var costume struct {
			ID              int64 `gorm:"column:id"`
			CostumeMasterID int64 `gorm:"column:costume_master_id"`
		}
		err = tx.WithContext(ctx).Table("costume_instances").
			Select("id, costume_master_id").
			Where("user_id = ? AND costume_master_id = ?", accountID, costumeMasterID).
			Take(&costume).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			costumeID, err := allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO costume_instances (
					id, user_id, costume_master_id, acquired_at, updated_at, revision
				) VALUES (?, ?, ?, ?, ?, 1)
			`, costumeID, accountID, costumeMasterID, nowMs, nowMs).Error; err != nil {
				return err
			}
			costume.ID = costumeID
			costume.CostumeMasterID = costumeMasterID
		} else if err != nil {
			return err
		}
		for i := range rows {
			if err := s.updateCharacterFields(ctx, tx, &rows[i], map[string]any{
				"costume_id":        costume.ID,
				"costume_master_id": costumeMasterID,
			}, nowMs); err != nil {
				return err
			}
		}
		baseUpdate, err := s.projectCharacterBase(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: baseUpdate}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) LinkCharacter(
	ctx context.Context,
	accountID, baseMasterID, linkedBaseMasterID int64,
) (*InventoryResult[[]*protocol.ReceivedThing], error) {
	return s.linkCharacter(ctx, accountID, baseMasterID, linkedBaseMasterID, false)
}

func (s *CharacterPosterService) ReceiveLinkCharacterReward(
	ctx context.Context,
	accountID, baseMasterID int64,
) (*InventoryResult[[]*protocol.ReceivedThing], error) {
	return s.linkCharacter(ctx, accountID, baseMasterID, 0, true)
}

func (s *CharacterPosterService) linkCharacter(
	ctx context.Context,
	accountID, baseMasterID, linkedBaseMasterID int64,
	receiveOnly bool,
) (*InventoryResult[[]*protocol.ReceivedThing], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	if md.CharacterBaseMaster == nil {
		return nil, cpReject(404, "character_base_master_not_found")
	}
	baseMaster, ok := md.CharacterBaseMaster.Find(baseMasterID)
	if !ok {
		return nil, cpReject(404, "character_base_master_not_found")
	}
	if !receiveOnly {
		if _, ok := md.CharacterBaseMaster.Find(linkedBaseMasterID); !ok {
			return nil, cpReject(404, "linked_character_base_master_not_found")
		}
	}
	nowMs := s.nowMs()
	var out InventoryResult[[]*protocol.ReceivedThing]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		ownsBase := func(baseID int64) (bool, error) {
			var count int64
			if err := tx.WithContext(ctx).Raw(
				`SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND character_base_master_id = ?`,
				accountID, baseID,
			).Scan(&count).Error; err != nil {
				return false, err
			}
			return count > 0, nil
		}
		if !receiveOnly {
			owned, err := ownsBase(baseMasterID)
			if err != nil {
				return err
			}
			if !owned {
				return cpReject(409, "character_not_owned")
			}
			ownedLinked, err := ownsBase(linkedBaseMasterID)
			if err != nil {
				return err
			}
			if !ownedLinked {
				return cpReject(409, "linked_character_not_owned")
			}
		}
		var link struct {
			LinkedBaseID *int64 `gorm:"column:linked_character_base_master_id"`
			CompanyID    int64  `gorm:"column:company_master_id"`
			ClaimedRank  int32  `gorm:"column:reward_received_max_rank"`
			Revision     int64  `gorm:"column:revision"`
		}
		err := tx.WithContext(ctx).Table("character_links").
			Select("linked_character_base_master_id, company_master_id, reward_received_max_rank, revision").
			Where("user_id = ? AND character_base_master_id = ?", accountID, baseMasterID).
			Take(&link).Error
		exists := !errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && exists {
			return err
		}
		if receiveOnly && !exists {
			missions, err := s.reconcileCharacterMissions(ctx, tx, accountID, []int64{baseMasterID}, nowMs)
			if err != nil {
				return err
			}
			out = InventoryResult[[]*protocol.ReceivedThing]{
				Payload: []*protocol.ReceivedThing{},
				Updates: missions,
			}
			return nil
		}
		claimed := link.ClaimedRank
		if !receiveOnly {
			if !exists {
				if err := tx.WithContext(ctx).Exec(`
					INSERT INTO character_links (
						user_id, character_base_master_id, linked_character_base_master_id,
						company_master_id, reward_received_max_rank, updated_at, revision
					) VALUES (?, ?, ?, ?, 0, ?, 1)
				`, accountID, baseMasterID, linkedBaseMasterID, baseMaster.CompanyMasterId, nowMs).Error; err != nil {
					return err
				}
				link.CompanyID = baseMaster.CompanyMasterId
				link.Revision = 1
				link.LinkedBaseID = &linkedBaseMasterID
			} else {
				if err := tx.WithContext(ctx).Table("character_links").
					Where("user_id = ? AND character_base_master_id = ?", accountID, baseMasterID).
					Updates(map[string]any{
						"linked_character_base_master_id": linkedBaseMasterID,
						"company_master_id":               baseMaster.CompanyMasterId,
						"updated_at":                      nowMs,
						"revision":                        gorm.Expr("revision + 1"),
					}).Error; err != nil {
					return err
				}
				link.CompanyID = baseMaster.CompanyMasterId
				link.LinkedBaseID = &linkedBaseMasterID
				link.Revision++
			}
		}
		if link.LinkedBaseID == nil || *link.LinkedBaseID <= 0 {
			missions, err := s.reconcileCharacterMissions(ctx, tx, accountID, []int64{baseMasterID}, nowMs)
			if err != nil {
				return err
			}
			out = InventoryResult[[]*protocol.ReceivedThing]{
				Payload: []*protocol.ReceivedThing{},
				Updates: missions,
			}
			return nil
		}
		var linkedRank int32
		if err := tx.WithContext(ctx).Raw(
			`SELECT COALESCE(MAX(star_rank), 0) FROM character_instances
			 WHERE user_id = ? AND character_base_master_id = ?`,
			accountID, *link.LinkedBaseID,
		).Scan(&linkedRank).Error; err != nil {
			return err
		}
		received := []*protocol.ReceivedThing{}
		grantUpdates := []protocol.IDataObjectUnion{}
		if linkedRank > claimed {
			grants, err := cpRankRewardGrants(md, baseMasterID, claimed, linkedRank)
			if err != nil {
				return err
			}
			grantUpdates, received, err = s.grantThings(ctx, tx, accountID, md, grants, nowMs)
			if err != nil {
				return err
			}
			received = cpAggregateReceivedThings(received)
			if err := tx.WithContext(ctx).Table("character_links").
				Where("user_id = ? AND character_base_master_id = ?", accountID, baseMasterID).
				Updates(map[string]any{
					"reward_received_max_rank": linkedRank,
					"updated_at":               nowMs,
					"revision":                 gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			link.ClaimedRank = linkedRank
		} else if receiveOnly {
			missions, err := s.reconcileCharacterMissions(ctx, tx, accountID, []int64{baseMasterID}, nowMs)
			if err != nil {
				return err
			}
			out = InventoryResult[[]*protocol.ReceivedThing]{
				Payload: []*protocol.ReceivedThing{},
				Updates: append([]protocol.IDataObjectUnion{{
					Value: &protocol.LinkCharacter{
						Id:                          baseMasterID,
						CharacterBaseMasterId:       baseMasterID,
						CompanyMasterId:             link.CompanyID,
						LinkedCharacterBaseMasterId: link.LinkedBaseID,
						RewardReceivedMaxRank:       link.ClaimedRank,
					},
				}}, missions...),
			}
			return nil
		}
		missions, err := s.reconcileCharacterMissions(ctx, tx, accountID, []int64{baseMasterID}, nowMs)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{
			Value: &protocol.LinkCharacter{
				Id:                          baseMasterID,
				CharacterBaseMasterId:       baseMasterID,
				CompanyMasterId:             link.CompanyID,
				LinkedCharacterBaseMasterId: link.LinkedBaseID,
				RewardReceivedMaxRank:       link.ClaimedRank,
			},
		}}
		updates = append(updates, grantUpdates...)
		updates = append(updates, missions...)
		out = InventoryResult[[]*protocol.ReceivedThing]{
			Payload: received,
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func cpRankRewardGrants(
	md *protocol.MasterDatabase,
	baseMasterID int64,
	claimedMaxRank, linkedRank int32,
) ([]cpThingGrant, error) {
	if linkedRank <= claimedMaxRank {
		return []cpThingGrant{}, nil
	}
	if md == nil || md.StarRankRewardMaster == nil || md.CharacterStarRankRewardGroupMaster == nil {
		return nil, cpReject(500, "star_rank_reward_master_missing")
	}
	reached := make([]*protocol.StarRankRewardMaster, 0)
	for _, row := range md.StarRankRewardMaster.All() {
		if row.CharacterBaseMasterId == baseMasterID &&
			row.Rank > claimedMaxRank && row.Rank <= linkedRank &&
			row.CharacterStarRankRewardGroupMasterId > 0 {
			rowCopy := row
			reached = append(reached, &rowCopy)
		}
	}
	sort.SliceStable(reached, func(i, j int) bool { return reached[i].Rank < reached[j].Rank })
	grants := make([]cpThingGrant, 0)
	for _, rewardMaster := range reached {
		group, ok := md.CharacterStarRankRewardGroupMaster.Find(
			rewardMaster.CharacterStarRankRewardGroupMasterId,
		)
		if !ok {
			return nil, cpReject(500, "star_rank_reward_group_missing")
		}
		for _, reward := range group.Rewards {
			if reward == nil || reward.ThingQuantity <= 0 {
				return nil, cpReject(500, "star_rank_reward_invalid")
			}
			grants = append(grants, cpThingGrant{
				Type:     reward.ThingType,
				MasterID: reward.ThingId,
				Quantity: int64(reward.ThingQuantity),
			})
		}
	}
	return grants, nil
}

const (
	cpCharacterMissionLive             int64 = 1
	cpCharacterMissionStarAct          int64 = 2
	cpCharacterMissionLevel            int64 = 3
	cpCharacterMissionEpisode          int64 = 4
	cpCharacterMissionSense            int64 = 5
	cpCharacterMissionTalent           int64 = 6
	cpCharacterMissionPosterCollection int64 = 7
	cpCharacterMissionPosterStory      int64 = 8
	cpCharacterMissionPhoto            int64 = 9
	cpCharacterMissionSpotStory        int64 = 10
	cpCharacterMissionStamp            int64 = 11
)

type cpMissionKey struct {
	BaseID    int64
	MissionID int64
}

type cpMissionRow struct {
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

type cpMissionState struct {
	CurrentStageMasterID     int64
	ClearedStageOrder        int32
	RewardReceivedStageOrder int32
	CompletedLevel           int32
}

type cpCharacterMetric struct {
	BaseID          int64
	InstanceID      int64
	TotalLevel      int64
	TotalEpisodes   int64
	TotalSense      int64
	TotalTalent     int64
	KeyMissionLevel int32
}

type cpMissionCategoryMap map[int64]*protocol.CharacterMissionCategoryLevelMaster

func cpMissionCategoryMasters(md *protocol.MasterDatabase) cpMissionCategoryMap {
	out := cpMissionCategoryMap{}
	if md == nil || md.CharacterMissionCategoryLevelMaster == nil {
		return out
	}
	for _, row := range md.CharacterMissionCategoryLevelMaster.All() {
		if row.Id <= 0 {
			continue
		}
		rowCopy := row
		out[row.Id] = &rowCopy
	}
	return out
}

func cpIsCollaborationBase(md *protocol.MasterDatabase, baseID int64) bool {
	if md == nil || md.CharacterBaseMaster == nil {
		return false
	}
	base, ok := md.CharacterBaseMaster.Find(baseID)
	return ok && base.CharacterBaseType == protocol.CharacterBaseTypes_Collaboration
}

func cpSupportsCharacterSense(baseID int64) bool {
	return baseID != 401
}

func cpMissionMasterWindowActive(start, end time.Time, now time.Time) bool {
	return (start.IsZero() || !now.Before(start)) && (end.IsZero() || now.Before(end))
}

func cpMissionStages(
	md *protocol.MasterDatabase,
	categories cpMissionCategoryMap,
	supportsSense bool,
	now time.Time,
) []*protocol.CharacterMissionStageMaster {
	out := make([]*protocol.CharacterMissionStageMaster, 0)
	if md == nil || md.CharacterMissionMaster == nil {
		return out
	}
	for _, mission := range md.CharacterMissionMaster.All() {
		for _, stage := range mission.Stages {
			if stage == nil || stage.Id <= 0 || stage.CharacterMissionMasterId <= 0 ||
				stage.StageOrder <= 0 || stage.GoalCount <= 0 ||
				(!supportsSense && stage.ExclusionNoSenseCharacter) {
				continue
			}
			category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
			if !ok || category.Level <= 0 || category.GiveStarPoint < 0 ||
				!cpMissionMasterWindowActive(category.StartDate, category.EndDate, now) {
				continue
			}
			out = append(out, stage)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StageOrder != out[j].StageOrder {
			return out[i].StageOrder < out[j].StageOrder
		}
		return out[i].Id < out[j].Id
	})
	return out
}

func cpMissionCurrentLevels(
	stages []*protocol.CharacterMissionStageMaster,
	categories cpMissionCategoryMap,
	keyMissionLevel int32,
	count func(int64) int64,
	received func(int64) int32,
) map[protocol.CharacterMissionCategoryTypes]int32 {
	type levelGroup struct {
		level  int32
		stages []*protocol.CharacterMissionStageMaster
	}
	byType := map[protocol.CharacterMissionCategoryTypes]map[int32][]*protocol.CharacterMissionStageMaster{}
	for _, stage := range stages {
		category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
		if !ok {
			continue
		}
		if byType[category.CategoryType] == nil {
			byType[category.CategoryType] = map[int32][]*protocol.CharacterMissionStageMaster{}
		}
		byType[category.CategoryType][category.Level] = append(
			byType[category.CategoryType][category.Level], stage,
		)
	}
	out := make(map[protocol.CharacterMissionCategoryTypes]int32, len(byType))
	for categoryType, levelsMap := range byType {
		levels := make([]levelGroup, 0, len(levelsMap))
		for level, grouped := range levelsMap {
			if int64(level) <= int64(keyMissionLevel)+1 {
				levels = append(levels, levelGroup{level: level, stages: grouped})
			}
		}
		sort.Slice(levels, func(i, j int) bool { return levels[i].level < levels[j].level })
		selected := int32(0)
		for _, level := range levels {
			unfinished := false
			for _, stage := range level.stages {
				if count(stage.CharacterMissionMasterId) < stage.GoalCount ||
					received(stage.CharacterMissionMasterId) < stage.StageOrder {
					unfinished = true
					break
				}
			}
			if unfinished {
				selected = level.level
				break
			}
			selected = level.level
		}
		out[categoryType] = selected
	}
	return out
}

func cpResolveMissionState(
	stages []*protocol.CharacterMissionStageMaster,
	categories cpMissionCategoryMap,
	progress int64,
	existingReward int32,
) cpMissionState {
	ordered := append([]*protocol.CharacterMissionStageMaster{}, stages...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].StageOrder < ordered[j].StageOrder })
	cleared := int32(0)
	for _, stage := range ordered {
		if stage.GoalCount <= progress && stage.StageOrder > cleared {
			cleared = stage.StageOrder
		}
	}
	reward := existingReward
	if reward < 0 {
		reward = 0
	}
	if reward > cleared {
		reward = cleared
	}
	currentStageID := int64(0)
	for _, stage := range ordered {
		if stage.StageOrder > reward {
			currentStageID = stage.Id
			break
		}
	}
	if currentStageID == 0 && len(ordered) > 0 {
		currentStageID = ordered[len(ordered)-1].Id
	}
	completedLevel := int32(0)
	byCategory := map[int64][]*protocol.CharacterMissionStageMaster{}
	for _, stage := range ordered {
		byCategory[stage.CharacterMissionCategoryLevelMasterId] = append(
			byCategory[stage.CharacterMissionCategoryLevelMasterId], stage,
		)
	}
	for categoryID, grouped := range byCategory {
		category, ok := categories[categoryID]
		if !ok || category.Level <= 0 {
			continue
		}
		allReceived := true
		for _, stage := range grouped {
			if reward < stage.StageOrder {
				allReceived = false
				break
			}
		}
		if allReceived && category.Level > completedLevel {
			completedLevel = category.Level
		}
	}
	return cpMissionState{
		CurrentStageMasterID:     currentStageID,
		ClearedStageOrder:        cleared,
		RewardReceivedStageOrder: reward,
		CompletedLevel:           completedLevel,
	}
}

func cpMissionProtocolUpdate(row *cpMissionRow) protocol.IDataObjectUnion {
	return protocol.IDataObjectUnion{Value: &protocol.CharacterMission{
		Id:                       row.ProtocolObjectID,
		CharacterBaseMasterId:    row.CharacterBaseMasterID,
		CharacterMissionMasterId: row.MissionMasterID,
		CurrentStageMasterId:     row.CurrentStageMasterID,
		CurrentCount:             row.Progress,
		ClearedStageOrder:        row.ClearedStageOrder,
		RewardReceivedStageOrder: row.RewardReceivedStageOrder,
		CompletedLevel:           row.CompletedLevel,
	}}
}

func (s *CharacterPosterService) reconcileCharacterMissions(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	requestedBases []int64,
	nowMs int64,
) ([]protocol.IDataObjectUnion, error) {
	return s.reconcileCharacterMissionsInternal(ctx, tx, accountID, requestedBases, nowMs, false)
}

func (s *CharacterPosterService) reconcileCharacterMissionsInternal(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	requestedBases []int64,
	nowMs int64,
	posterCollectionOnly bool,
) ([]protocol.IDataObjectUnion, error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	now := time.UnixMilli(nowMs).UTC()
	secondaryBaseByCharacterMaster := map[int64]int64{}
	if md.CharacterMaster != nil {
		for _, master := range md.CharacterMaster.All() {
			if master.Id > 0 && master.SecondaryCharacterBaseMasterId != nil &&
				*master.SecondaryCharacterBaseMasterId > 0 {
				secondaryBaseByCharacterMaster[master.Id] = *master.SecondaryCharacterBaseMasterId
			}
		}
	}
	requestedSet := map[int64]struct{}{}
	for _, baseID := range requestedBases {
		if baseID > 0 {
			requestedSet[baseID] = struct{}{}
		}
	}
	var allCharacterRows []struct {
		ID                    int64  `gorm:"column:id"`
		CharacterMasterID     int64  `gorm:"column:character_master_id"`
		CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
		Level                 int32  `gorm:"column:level"`
		ReadEpisodeOrder      int32  `gorm:"column:read_episode_order"`
		SenseLevel            int32  `gorm:"column:sense_level"`
		TalentStage           int32  `gorm:"column:talent_stage"`
		KeyMissionLevel       int32  `gorm:"column:key_mission_level"`
		SecondarySenseLevel   int32  `gorm:"column:secondary_sense_level"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, character_master_id, character_base_master_id, level, read_episode_order,
		       sense_level, talent_stage, key_mission_level, secondary_sense_level
		FROM character_instances WHERE user_id = ?
	`, accountID).Scan(&allCharacterRows).Error; err != nil {
		return nil, err
	}
	if len(requestedSet) > 0 {
		for _, row := range allCharacterRows {
			if row.CharacterBaseMasterID == nil {
				continue
			}
			if _, ok := requestedSet[*row.CharacterBaseMasterID]; !ok {
				continue
			}
			if secondaryBase, ok := secondaryBaseByCharacterMaster[row.CharacterMasterID]; ok {
				requestedSet[secondaryBase] = struct{}{}
			}
		}
	}
	metricsByBase := map[int64]*cpCharacterMetric{}
	secondaryMetrics := map[int64]struct {
		Level, Talent, Episodes, Sense int64
	}{}
	for _, row := range allCharacterRows {
		if row.CharacterBaseMasterID != nil && *row.CharacterBaseMasterID > 0 {
			baseID := *row.CharacterBaseMasterID
			if len(requestedSet) > 0 {
				if _, ok := requestedSet[baseID]; !ok {
					goto secondary
				}
			}
			metric := metricsByBase[baseID]
			if metric == nil {
				metric = &cpCharacterMetric{BaseID: baseID, InstanceID: row.ID}
				metricsByBase[baseID] = metric
			}
			if row.ID < metric.InstanceID {
				metric.InstanceID = row.ID
			}
			metric.TotalLevel += int64(row.Level)
			metric.TotalEpisodes += int64(row.ReadEpisodeOrder)
			metric.TotalSense += int64(row.SenseLevel)
			metric.TotalTalent += int64(row.TalentStage)
			if row.KeyMissionLevel > metric.KeyMissionLevel {
				metric.KeyMissionLevel = row.KeyMissionLevel
			}
		}
	secondary:
		if secondaryBase, ok := secondaryBaseByCharacterMaster[row.CharacterMasterID]; ok {
			current := secondaryMetrics[secondaryBase]
			current.Level += int64(row.Level)
			current.Talent += int64(row.TalentStage)
			current.Episodes += int64(row.ReadEpisodeOrder)
			current.Sense += int64(row.SecondarySenseLevel)
			secondaryMetrics[secondaryBase] = current
		}
	}
	if len(metricsByBase) == 0 {
		return []protocol.IDataObjectUnion{}, nil
	}
	for baseID, metric := range metricsByBase {
		if secondary, ok := secondaryMetrics[baseID]; ok {
			metric.TotalLevel += secondary.Level
			metric.TotalTalent += secondary.Talent
			metric.TotalEpisodes += secondary.Episodes
			metric.TotalSense += secondary.Sense
		}
	}
	baseIDs := make([]int64, 0, len(metricsByBase))
	for baseID := range metricsByBase {
		baseIDs = append(baseIDs, baseID)
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })

	ownedPosters := make([]struct {
		PosterMasterID  int64
		ReleasedEpisode int32
	}, 0)
	if err := tx.WithContext(ctx).Raw(
		`SELECT poster_master_id, released_episode FROM poster_instances WHERE user_id = ?`,
		accountID,
	).Scan(&ownedPosters).Error; err != nil {
		return nil, err
	}
	posterCollectionByBase := map[int64]int64{}
	posterStoryByBase := map[int64]int64{}
	if md.PosterMaster != nil {
		seenPosterMasters := map[int64]struct{}{}
		for _, poster := range ownedPosters {
			if _, seen := seenPosterMasters[poster.PosterMasterID]; !seen {
				seenPosterMasters[poster.PosterMasterID] = struct{}{}
				if master, ok := md.PosterMaster.Find(poster.PosterMasterID); ok {
					seenBases := map[int64]struct{}{}
					for _, baseID := range master.AppearanceCharacterBaseMasterIds {
						if baseID > 0 {
							seenBases[baseID] = struct{}{}
						}
					}
					for baseID := range seenBases {
						posterCollectionByBase[baseID]++
					}
				}
			}
			if poster.ReleasedEpisode > 0 {
				if master, ok := md.PosterMaster.Find(poster.PosterMasterID); ok {
					seenBases := map[int64]struct{}{}
					for _, baseID := range master.AppearanceCharacterBaseMasterIds {
						if baseID > 0 {
							seenBases[baseID] = struct{}{}
						}
					}
					for baseID := range seenBases {
						posterStoryByBase[baseID] += int64(poster.ReleasedEpisode)
					}
				}
			}
		}
	}
	readEpisodeIDs := map[int64]struct{}{}
	var episodeRows []struct {
		EpisodeMasterID int64 `gorm:"column:episode_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT episode_master_id FROM story_episode_states WHERE user_id = ? AND status >= 2`,
		accountID,
	).Scan(&episodeRows).Error; err != nil {
		return nil, err
	}
	for _, row := range episodeRows {
		readEpisodeIDs[row.EpisodeMasterID] = struct{}{}
	}
	spotStoryByBase := map[int64]int64{}
	if md.SpotConversationMaster != nil {
		seen := map[string]struct{}{}
		for _, row := range md.SpotConversationMaster.All() {
			if _, ok := readEpisodeIDs[row.EpisodeMasterId]; !ok {
				continue
			}
			for _, baseID := range []*int64{row.CharacterId1, row.CharacterId2, row.CharacterId3} {
				if baseID == nil || *baseID <= 0 {
					continue
				}
				key := fmt.Sprintf("%d:%d", *baseID, row.EpisodeMasterId)
				if _, exists := seen[key]; exists {
					continue
				}
				seen[key] = struct{}{}
				spotStoryByBase[*baseID]++
			}
		}
	}
	ownedStampIDs := map[int64]struct{}{}
	var stampRows []struct {
		ItemMasterID int64 `gorm:"column:item_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT item_master_id FROM asset_item_stacks
		 WHERE user_id = ? AND item_type = ? AND quantity > 0`,
		accountID, int32(protocol.ThingTypes_Stamp),
	).Scan(&stampRows).Error; err != nil {
		return nil, err
	}
	for _, row := range stampRows {
		ownedStampIDs[row.ItemMasterID] = struct{}{}
	}
	stampByBase := map[int64]int64{}
	if md.StampMaster != nil {
		for _, stamp := range md.StampMaster.All() {
			if stamp.IsDefault {
				continue
			}
			if _, ok := ownedStampIDs[stamp.Id]; !ok {
				continue
			}
			seenBases := map[int64]struct{}{}
			if stamp.CharacterBaseMasterId > 0 {
				seenBases[stamp.CharacterBaseMasterId] = struct{}{}
			}
			for _, baseID := range stamp.CharacterBaseMasterIds {
				if baseID > 0 {
					seenBases[baseID] = struct{}{}
				}
			}
			for baseID := range seenBases {
				stampByBase[baseID]++
			}
		}
	}

	missionRows := make([]cpMissionRow, 0)
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(`
		SELECT m.user_id, m.character_instance_id, m.mission_master_id, m.progress,
		       m.status, m.completed_at, m.current_stage_master_id, m.protocol_object_id,
		       m.cleared_stage_order, m.reward_received_stage_order, m.completed_level,
		       m.updated_at, m.revision,
		       COALESCE(c.character_base_master_id, 0) AS character_base_master_id
		FROM character_missions m
		JOIN character_instances c ON c.id = m.character_instance_id
		WHERE m.user_id = ? AND c.user_id = ?
		FOR UPDATE OF m
	`, accountID, accountID).Scan(&missionRows).Error; err != nil {
		return nil, err
	}
	activeBases := map[int64]struct{}{}
	for _, baseID := range baseIDs {
		activeBases[baseID] = struct{}{}
	}
	existing := map[cpMissionKey]*cpMissionRow{}
	duplicates := map[cpMissionKey][]*cpMissionRow{}
	for i := range missionRows {
		row := &missionRows[i]
		if row.CharacterBaseMasterID <= 0 {
			continue
		}
		if _, ok := activeBases[row.CharacterBaseMasterID]; !ok {
			continue
		}
		key := cpMissionKey{BaseID: row.CharacterBaseMasterID, MissionID: row.MissionMasterID}
		duplicates[key] = append(duplicates[key], row)
		current := existing[key]
		if current == nil ||
			row.Progress > current.Progress ||
			(row.Progress == current.Progress && row.ClearedStageOrder > current.ClearedStageOrder) ||
			(row.Progress == current.Progress && row.ClearedStageOrder == current.ClearedStageOrder &&
				row.RewardReceivedStageOrder > current.RewardReceivedStageOrder) ||
			(row.Progress == current.Progress && row.ClearedStageOrder == current.ClearedStageOrder &&
				row.RewardReceivedStageOrder == current.RewardReceivedStageOrder &&
				row.CharacterInstanceID < current.CharacterInstanceID) {
			existing[key] = row
		}
	}
	for key, selected := range existing {
		maxReward := selected.RewardReceivedStageOrder
		for _, row := range duplicates[key] {
			if row.RewardReceivedStageOrder > maxReward {
				maxReward = row.RewardReceivedStageOrder
			}
		}
		selected.RewardReceivedStageOrder = maxReward
	}
	categories := cpMissionCategoryMasters(md)
	updates := make([]protocol.IDataObjectUnion, 0)
	for _, baseID := range baseIDs {
		metric := metricsByBase[baseID]
		if cpIsCollaborationBase(md, baseID) {
			keys := make([]cpMissionKey, 0)
			for key := range existing {
				if key.BaseID == baseID {
					keys = append(keys, key)
				}
			}
			sort.Slice(keys, func(i, j int) bool { return keys[i].MissionID < keys[j].MissionID })
			for _, key := range keys {
				row := existing[key]
				stageID := row.CurrentStageMasterID
				if md.CharacterMissionMaster != nil {
					if mission, ok := md.CharacterMissionMaster.Find(row.MissionMasterID); ok &&
						len(mission.Stages) > 0 {
						ordered := append([]*protocol.CharacterMissionStageMaster{}, mission.Stages...)
						sort.SliceStable(ordered, func(i, j int) bool {
							return ordered[i].StageOrder < ordered[j].StageOrder
						})
						if ordered[0] != nil {
							stageID = ordered[0].Id
						}
					}
				}
				update := *row
				update.CurrentStageMasterID = stageID
				updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.CharacterMission{
					Id:                       update.ProtocolObjectID,
					CharacterBaseMasterId:    baseID,
					CharacterMissionMasterId: update.MissionMasterID,
					CurrentStageMasterId:     stageID,
				}})
			}
			continue
		}
		allStages := cpMissionStages(md, categories, cpSupportsCharacterSense(baseID), now)
		stagesByMission := map[int64][]*protocol.CharacterMissionStageMaster{}
		for _, stage := range allStages {
			stagesByMission[stage.CharacterMissionMasterId] = append(
				stagesByMission[stage.CharacterMissionMasterId], stage,
			)
		}
		metricValues := map[int64]int64{
			cpCharacterMissionLive:             0,
			cpCharacterMissionStarAct:          0,
			cpCharacterMissionLevel:            metric.TotalLevel,
			cpCharacterMissionEpisode:          metric.TotalEpisodes,
			cpCharacterMissionPosterCollection: posterCollectionByBase[baseID],
			cpCharacterMissionPosterStory:      posterStoryByBase[baseID],
			cpCharacterMissionSense:            metric.TotalSense,
			cpCharacterMissionTalent:           metric.TotalTalent,
			cpCharacterMissionPhoto:            0,
			cpCharacterMissionSpotStory:        spotStoryByBase[baseID],
			cpCharacterMissionStamp:            stampByBase[baseID],
		}
		progressByMission := map[int64]int64{}
		for missionID := range stagesByMission {
			before := int64(0)
			if row := existing[cpMissionKey{BaseID: baseID, MissionID: missionID}]; row != nil {
				before = row.Progress
			}
			switch missionID {
			case cpCharacterMissionLive, cpCharacterMissionStarAct, cpCharacterMissionPhoto:
				progressByMission[missionID] = before + metricValues[missionID]
			default:
				progressByMission[missionID] = maxInt64(before, metricValues[missionID])
			}
		}
		currentLevels := cpMissionCurrentLevels(
			allStages, categories, metric.KeyMissionLevel,
			func(missionID int64) int64 { return progressByMission[missionID] },
			func(missionID int64) int32 {
				if row := existing[cpMissionKey{BaseID: baseID, MissionID: missionID}]; row != nil {
					return row.RewardReceivedStageOrder
				}
				return 0
			},
		)
		missionIDs := make([]int64, 0, len(stagesByMission))
		for missionID := range stagesByMission {
			missionIDs = append(missionIDs, missionID)
		}
		sort.Slice(missionIDs, func(i, j int) bool { return missionIDs[i] < missionIDs[j] })
		for _, missionID := range missionIDs {
			if posterCollectionOnly && missionID != cpCharacterMissionPosterCollection {
				continue
			}
			missionStages := stagesByMission[missionID]
			displayed := make([]*protocol.CharacterMissionStageMaster, 0, len(missionStages))
			maxDisplayedStageOrder := int32(0)
			for _, stage := range missionStages {
				category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
				if !ok || category.Level > currentLevels[category.CategoryType] {
					continue
				}
				displayed = append(displayed, stage)
				if stage.StageOrder > maxDisplayedStageOrder {
					maxDisplayedStageOrder = stage.StageOrder
				}
			}
			if len(displayed) == 0 {
				continue
			}
			key := cpMissionKey{BaseID: baseID, MissionID: missionID}
			record := existing[key]
			isNew := record == nil
			if isNew {
				protocolID, err := allocateProtocolObjectID(ctx, tx)
				if err != nil {
					return nil, err
				}
				record = &cpMissionRow{
					UserID:                accountID,
					CharacterInstanceID:   metric.InstanceID,
					MissionMasterID:       missionID,
					ProtocolObjectID:      protocolID,
					Revision:              1,
					CharacterBaseMasterID: baseID,
				}
				existing[key] = record
			}
			progress := progressByMission[missionID]
			state := cpResolveMissionState(
				missionStages, categories, progress, record.RewardReceivedStageOrder,
			)
			record.Progress = progress
			record.CurrentStageMasterID = state.CurrentStageMasterID
			record.ClearedStageOrder = state.ClearedStageOrder
			record.RewardReceivedStageOrder = state.RewardReceivedStageOrder
			record.CompletedLevel = state.CompletedLevel
			if state.ClearedStageOrder >= maxDisplayedStageOrder {
				record.Status = 2
				if record.CompletedAt == nil {
					completedAt := nowMs
					record.CompletedAt = &completedAt
				}
			} else {
				record.Status = 0
				record.CompletedAt = nil
			}
			record.UpdatedAt = nowMs
			if isNew {
				if err := tx.WithContext(ctx).Exec(`
					INSERT INTO character_missions (
						user_id, character_instance_id, mission_master_id, progress, status,
						completed_at, claimed_at, current_stage_master_id, protocol_object_id,
						cleared_stage_order, reward_received_stage_order, completed_level,
						updated_at, revision
					) VALUES (?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, 1)
				`, record.UserID, record.CharacterInstanceID, record.MissionMasterID,
					record.Progress, record.Status, record.CompletedAt, record.CurrentStageMasterID,
					record.ProtocolObjectID, record.ClearedStageOrder,
					record.RewardReceivedStageOrder, record.CompletedLevel, record.UpdatedAt).Error; err != nil {
					return nil, err
				}
			} else {
				record.Revision++
				if err := tx.WithContext(ctx).Exec(`
					UPDATE character_missions
					SET progress = ?, status = ?, completed_at = ?, current_stage_master_id = ?,
					    cleared_stage_order = ?, reward_received_stage_order = ?,
					    completed_level = ?, updated_at = ?, revision = revision + 1
					WHERE character_instance_id = ? AND mission_master_id = ?
				`, record.Progress, record.Status, record.CompletedAt, record.CurrentStageMasterID,
					record.ClearedStageOrder, record.RewardReceivedStageOrder,
					record.CompletedLevel, record.UpdatedAt,
					record.CharacterInstanceID, record.MissionMasterID).Error; err != nil {
					return nil, err
				}
			}
			for _, duplicate := range duplicates[key] {
				if duplicate == record {
					continue
				}
				duplicate.Progress = record.Progress
				duplicate.CurrentStageMasterID = record.CurrentStageMasterID
				duplicate.ClearedStageOrder = record.ClearedStageOrder
				duplicate.RewardReceivedStageOrder = record.RewardReceivedStageOrder
				duplicate.CompletedLevel = record.CompletedLevel
				duplicate.Status = record.Status
				duplicate.CompletedAt = record.CompletedAt
				duplicate.UpdatedAt = nowMs
				duplicate.Revision++
				if err := tx.WithContext(ctx).Exec(`
					UPDATE character_missions
					SET progress = ?, status = ?, completed_at = ?, current_stage_master_id = ?,
					    cleared_stage_order = ?, reward_received_stage_order = ?,
					    completed_level = ?, updated_at = ?, revision = revision + 1
					WHERE character_instance_id = ? AND mission_master_id = ?
				`, duplicate.Progress, duplicate.Status, duplicate.CompletedAt,
					duplicate.CurrentStageMasterID, duplicate.ClearedStageOrder,
					duplicate.RewardReceivedStageOrder, duplicate.CompletedLevel,
					duplicate.UpdatedAt,
					duplicate.CharacterInstanceID, duplicate.MissionMasterID).Error; err != nil {
					return nil, err
				}
			}
			updates = append(updates, cpMissionProtocolUpdate(record))
		}
	}
	return updates, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (s *CharacterPosterService) loadMissionsForInstances(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	instanceIDs []int64,
	lock bool,
) ([]cpMissionRow, error) {
	if len(instanceIDs) == 0 {
		return []cpMissionRow{}, nil
	}
	sql := `SELECT user_id, character_instance_id, mission_master_id, progress, status,
	               completed_at, current_stage_master_id, protocol_object_id,
	               cleared_stage_order, reward_received_stage_order, completed_level,
	               updated_at, revision
	        FROM character_missions
	        WHERE user_id = ? AND character_instance_id IN ?
	        ORDER BY character_instance_id, mission_master_id`
	if lock {
		sql += ` FOR UPDATE`
	}
	rows := make([]cpMissionRow, 0)
	if err := tx.WithContext(ctx).Raw(sql, accountID, instanceIDs).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func cpBestMissionByMaster(rows []cpMissionRow) map[int64]*cpMissionRow {
	out := map[int64]*cpMissionRow{}
	for i := range rows {
		row := &rows[i]
		current := out[row.MissionMasterID]
		if current == nil ||
			row.Progress > current.Progress ||
			(row.Progress == current.Progress &&
				row.RewardReceivedStageOrder > current.RewardReceivedStageOrder) ||
			(row.Progress == current.Progress &&
				row.RewardReceivedStageOrder == current.RewardReceivedStageOrder &&
				row.CharacterInstanceID < current.CharacterInstanceID) {
			out[row.MissionMasterID] = row
		}
	}
	return out
}

func cpEmptyStarPointResult(rank, points int32) *protocol.StarPointResult {
	return &protocol.StarPointResult{
		RankBefore:        rank,
		RankAfter:         rank,
		StarPointBefore:   points,
		StarPointAfter:    points,
		StarPointAcquired: 0,
		ReceivedReward:    []*protocol.ReceivedThing{},
	}
}

func (s *CharacterPosterService) calculateStarRank(
	md *protocol.MasterDatabase,
	currentRank, currentStarPoint int32,
	acquiredStarPoint int64,
) (int32, int32, error) {
	if currentStarPoint < 0 || acquiredStarPoint < 0 {
		return 0, 0, cpReject(400, "invalid_star_point")
	}
	if md == nil || md.CharacterStarRankMaster == nil {
		return 0, 0, cpReject(500, "star_rank_master_missing")
	}
	validRanks := map[int32]struct{}{}
	requirements := map[int32]int64{}
	for _, master := range md.CharacterStarRankMaster.All() {
		if master.Rank < 0 {
			continue
		}
		validRanks[master.Rank] = struct{}{}
		if master.NextRankPoint > 0 {
			requirements[master.Rank] = master.NextRankPoint
		}
	}
	rank := currentRank
	if rank < 0 {
		rank = 0
	}
	if _, ok := validRanks[rank]; !ok {
		return 0, 0, cpReject(500, "star_rank_master_missing")
	}
	points := int64(currentStarPoint) + acquiredStarPoint
	for {
		required, ok := requirements[rank]
		if !ok || points < required {
			break
		}
		if _, nextOK := validRanks[rank+1]; !nextOK {
			break
		}
		points -= required
		rank++
	}
	if points > math.MaxInt32 {
		return 0, 0, cpReject(500, "star_point_overflow")
	}
	return rank, int32(points), nil
}

func (s *CharacterPosterService) projectCharacterLesson(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID, defaultCharacterID int64,
) (*protocol.CharacterLesson, error) {
	var lesson struct {
		BestScore               int64 `gorm:"column:best_score"`
		LeaderPosition          int32 `gorm:"column:leader_position"`
		RewardReceivedHighScore int64 `gorm:"column:reward_received_high_score"`
	}
	err := tx.WithContext(ctx).Raw(`
		SELECT best_score, leader_position, reward_received_high_score
		FROM user_character_lessons
		WHERE user_id = ? AND character_base_master_id = ?
	`, accountID, baseMasterID).Scan(&lesson).Error
	if err != nil {
		return nil, err
	}
	var slotRows []struct {
		Position            int32  `gorm:"column:position"`
		CharacterProtocolID *int64 `gorm:"column:character_protocol_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT s.position, c.protocol_object_id AS character_protocol_id
		FROM user_character_lesson_slots s
		LEFT JOIN character_instances c ON c.id = s.character_instance_id
		WHERE s.user_id = ? AND s.character_base_master_id = ?
		ORDER BY s.position
	`, accountID, baseMasterID).Scan(&slotRows).Error; err != nil {
		return nil, err
	}
	slots := map[int32]*int64{}
	for _, row := range slotRows {
		if row.Position >= 1 && row.Position <= 5 && row.CharacterProtocolID != nil {
			value := *row.CharacterProtocolID
			slots[row.Position] = &value
		}
	}
	if len(slotRows) == 0 && defaultCharacterID > 0 {
		value := defaultCharacterID
		slots[1] = &value
	}
	occupied := make([]int32, 0, len(slots))
	for position, value := range slots {
		if value != nil && *value > 0 {
			occupied = append(occupied, position)
		}
	}
	sort.Slice(occupied, func(i, j int) bool { return occupied[i] < occupied[j] })
	leader := int32(0)
	contains := func(position int32) bool {
		for _, value := range occupied {
			if value == position {
				return true
			}
		}
		return false
	}
	if contains(lesson.LeaderPosition) {
		leader = lesson.LeaderPosition
	} else if len(occupied) > 0 {
		leader = occupied[0]
	}
	setCharacters := make([]*protocol.CharacterLessonSlot, 0, 5)
	for position := int32(1); position <= 5; position++ {
		setCharacters = append(setCharacters, &protocol.CharacterLessonSlot{
			Position:       position,
			SetCharacterId: slots[position],
		})
	}
	return &protocol.CharacterLesson{
		CharacterBaseMasterId:   baseMasterID,
		SetCharacters:           setCharacters,
		BestScore:               lesson.BestScore,
		LeaderPosition:          leader,
		RewardReceivedHighScore: lesson.RewardReceivedHighScore,
	}, nil
}

func cpResolvePortalCharacterID(characters []cpCharacterRow) int64 {
	bestByMaster := int64(0)
	bestByProtocol := int64(0)
	minimumMaster := int64(0)
	for _, row := range characters {
		if minimumMaster == 0 || row.CharacterMasterID < minimumMaster {
			minimumMaster = row.CharacterMasterID
		}
		if row.PortalCharacterID == row.CharacterMasterID &&
			(bestByMaster == 0 || row.CharacterMasterID < bestByMaster) {
			bestByMaster = row.CharacterMasterID
		}
		if row.PortalCharacterID == row.ProtocolObjectID &&
			(bestByProtocol == 0 || row.CharacterMasterID < bestByProtocol) {
			bestByProtocol = row.CharacterMasterID
		}
	}
	if bestByMaster > 0 {
		return bestByMaster
	}
	if bestByProtocol > 0 {
		return bestByProtocol
	}
	return minimumMaster
}

func (s *CharacterPosterService) applyCharacterStarRank(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID int64,
	acquiredStarPoint int64,
	nowMs int64,
) (*protocol.StarPointResult, []protocol.IDataObjectUnion, error) {
	md, err := s.masterData()
	if err != nil {
		return nil, nil, err
	}
	characters, err := s.charactersForBase(ctx, tx, accountID, baseMasterID, true)
	if err != nil {
		return nil, nil, err
	}
	if len(characters) == 0 {
		return nil, nil, cpReject(409, "character_base_not_owned")
	}
	beforeRank := int32(0)
	beforePoints := int32(0)
	for _, row := range characters {
		if row.StarRank > beforeRank {
			beforeRank = row.StarRank
		}
		if row.TotalStarPoint > int64(beforePoints) {
			beforePoints = int32(row.TotalStarPoint)
		}
	}
	afterRank, afterPoints, err := s.calculateStarRank(
		md, beforeRank, beforePoints, acquiredStarPoint,
	)
	if err != nil {
		return nil, nil, err
	}
	for i := range characters {
		if err := s.updateCharacterFields(ctx, tx, &characters[i], map[string]any{
			"star_rank":        afterRank,
			"total_star_point": int64(afterPoints),
		}, nowMs); err != nil {
			return nil, nil, err
		}
		characters[i].StarRank = afterRank
		characters[i].TotalStarPoint = int64(afterPoints)
	}
	grants, err := cpRankRewardGrants(md, baseMasterID, beforeRank, afterRank)
	if err != nil {
		return nil, nil, err
	}
	grantUpdates, received, err := s.grantThings(ctx, tx, accountID, md, grants, nowMs)
	if err != nil {
		return nil, nil, err
	}
	aggregated := make([]*protocol.ReceivedThing, 0)
	type rewardKey struct {
		Type protocol.ThingTypes
		ID   int64
	}
	rewardIndex := map[rewardKey]int{}
	for _, reward := range received {
		if reward == nil || reward.Id == nil {
			continue
		}
		key := rewardKey{Type: reward.Type, ID: *reward.Id}
		if index, ok := rewardIndex[key]; ok {
			aggregated[index].Quantity += reward.Quantity
			continue
		}
		rewardIndex[key] = len(aggregated)
		aggregated = append(aggregated, &protocol.ReceivedThing{
			Type:      reward.Type,
			Id:        reward.Id,
			Quantity:  reward.Quantity,
			SentInbox: false,
		})
	}
	baseUpdate, err := s.projectStarRankCharacterBase(ctx, tx, accountID, baseMasterID)
	if err != nil {
		return nil, nil, err
	}
	lessonUpdate, err := s.projectCharacterLesson(
		ctx, tx, accountID, baseMasterID, cpResolvePortalCharacterID(characters),
	)
	if err != nil {
		return nil, nil, err
	}
	updates := []protocol.IDataObjectUnion{
		{Value: baseUpdate},
		{Value: lessonUpdate},
	}
	updates = append(updates, grantUpdates...)
	result := &protocol.StarPointResult{
		RankBefore:        beforeRank,
		RankAfter:         afterRank,
		StarPointBefore:   beforePoints,
		StarPointAfter:    afterPoints,
		StarPointAcquired: int32(acquiredStarPoint),
		ReceivedReward:    aggregated,
	}
	return result, updates, nil
}

func (s *CharacterPosterService) receiveAllCharacterMissionsInTx(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID int64,
	nowMs int64,
) (*protocol.StarPointResult, []protocol.IDataObjectUnion, error) {
	md, err := s.masterData()
	if err != nil {
		return nil, nil, err
	}
	progress, err := s.reconcileCharacterMissions(
		ctx, tx, accountID, []int64{baseMasterID}, nowMs,
	)
	if err != nil {
		return nil, nil, err
	}
	characters, err := s.charactersForBase(ctx, tx, accountID, baseMasterID, true)
	if err != nil {
		return nil, nil, err
	}
	if len(characters) == 0 {
		return nil, nil, cpReject(409, "character_base_not_owned")
	}
	beforeRank := int32(0)
	beforePoints := int32(0)
	maxKeyMissionLevel := int32(0)
	instanceIDs := make([]int64, 0, len(characters))
	for _, row := range characters {
		instanceIDs = append(instanceIDs, row.ID)
		if row.StarRank > beforeRank {
			beforeRank = row.StarRank
		}
		if row.TotalStarPoint > int64(beforePoints) {
			beforePoints = int32(row.TotalStarPoint)
		}
		if row.KeyMissionLevel > maxKeyMissionLevel {
			maxKeyMissionLevel = row.KeyMissionLevel
		}
	}
	if cpIsCollaborationBase(md, baseMasterID) {
		return cpEmptyStarPointResult(beforeRank, beforePoints), progress, nil
	}
	if md.CharacterBaseMaster == nil {
		return nil, nil, cpReject(500, "character_base_master_not_found")
	}
	if _, ok := md.CharacterBaseMaster.Find(baseMasterID); !ok {
		return nil, nil, cpReject(500, "character_base_master_not_found")
	}
	categories := cpMissionCategoryMasters(md)
	allStages := cpMissionStages(
		md, categories, cpSupportsCharacterSense(baseMasterID), time.UnixMilli(nowMs).UTC(),
	)
	missionRows, err := s.loadMissionsForInstances(ctx, tx, accountID, instanceIDs, true)
	if err != nil {
		return nil, nil, err
	}
	byMission := cpBestMissionByMaster(missionRows)
	acquired := int64(0)
	anyClaimed := false
	for {
		currentLevels := cpMissionCurrentLevels(
			allStages, categories, maxKeyMissionLevel,
			func(missionID int64) int64 {
				if row := byMission[missionID]; row != nil {
					return row.Progress
				}
				return 0
			},
			func(missionID int64) int32 {
				if row := byMission[missionID]; row != nil {
					return row.RewardReceivedStageOrder
				}
				return 0
			},
		)
		advanced := false
		missionIDs := make([]int64, 0, len(byMission))
		for missionID := range byMission {
			missionIDs = append(missionIDs, missionID)
		}
		sort.Slice(missionIDs, func(i, j int) bool { return missionIDs[i] < missionIDs[j] })
		for _, missionID := range missionIDs {
			mission := byMission[missionID]
			applicableStages := make([]*protocol.CharacterMissionStageMaster, 0)
			for _, stage := range allStages {
				if stage.CharacterMissionMasterId == missionID {
					applicableStages = append(applicableStages, stage)
				}
			}
			sort.SliceStable(applicableStages, func(i, j int) bool {
				return applicableStages[i].StageOrder < applicableStages[j].StageOrder
			})
			claimable := make([]*protocol.CharacterMissionStageMaster, 0)
			for _, stage := range applicableStages {
				category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
				if !ok {
					continue
				}
				if stage.StageOrder > mission.RewardReceivedStageOrder &&
					stage.GoalCount <= mission.Progress &&
					category.Level == currentLevels[category.CategoryType] {
					claimable = append(claimable, stage)
				}
			}
			if len(claimable) == 0 {
				continue
			}
			for _, stage := range claimable {
				category := categories[stage.CharacterMissionCategoryLevelMasterId]
				count := int64(0)
				for _, candidate := range allStages {
					if candidate.CharacterMissionCategoryLevelMasterId == category.Id {
						count++
					}
				}
				if count < 1 {
					count = 1
				}
				acquired += int64(category.GiveStarPoint) / count
			}
			nextReward := mission.RewardReceivedStageOrder
			for _, stage := range claimable {
				if stage.StageOrder > nextReward {
					nextReward = stage.StageOrder
				}
			}
			state := cpResolveMissionState(
				applicableStages, categories, mission.Progress, nextReward,
			)
			mission.CurrentStageMasterID = state.CurrentStageMasterID
			mission.ClearedStageOrder = state.ClearedStageOrder
			mission.RewardReceivedStageOrder = state.RewardReceivedStageOrder
			mission.CompletedLevel = state.CompletedLevel
			mission.UpdatedAt = nowMs
			mission.Revision++
			if err := tx.WithContext(ctx).Exec(`
				UPDATE character_missions
				SET current_stage_master_id = ?, cleared_stage_order = ?,
				    reward_received_stage_order = ?, completed_level = ?,
				    updated_at = ?, revision = revision + 1
				WHERE character_instance_id = ? AND mission_master_id = ?
			`, mission.CurrentStageMasterID, mission.ClearedStageOrder,
				mission.RewardReceivedStageOrder, mission.CompletedLevel,
				mission.UpdatedAt, mission.CharacterInstanceID, mission.MissionMasterID).Error; err != nil {
				return nil, nil, err
			}
			advanced = true
			anyClaimed = true
		}
		if !advanced {
			break
		}
		nextLevels := cpMissionCurrentLevels(
			allStages, categories, maxKeyMissionLevel,
			func(missionID int64) int64 {
				if row := byMission[missionID]; row != nil {
					return row.Progress
				}
				return 0
			},
			func(missionID int64) int32 {
				if row := byMission[missionID]; row != nil {
					return row.RewardReceivedStageOrder
				}
				return 0
			},
		)
		needsRefresh := false
		stagesByMission := map[int64][]*protocol.CharacterMissionStageMaster{}
		for _, stage := range allStages {
			stagesByMission[stage.CharacterMissionMasterId] = append(
				stagesByMission[stage.CharacterMissionMasterId], stage,
			)
		}
		for _, missionStages := range stagesByMission {
			allAboveCurrent := len(missionStages) > 0
			anyWithinNext := false
			for _, stage := range missionStages {
				category, ok := categories[stage.CharacterMissionCategoryLevelMasterId]
				if !ok {
					continue
				}
				if category.Level <= currentLevels[category.CategoryType] {
					allAboveCurrent = false
				}
				if category.Level <= nextLevels[category.CategoryType] {
					anyWithinNext = true
				}
			}
			if allAboveCurrent && anyWithinNext {
				needsRefresh = true
				break
			}
		}
		if needsRefresh {
			if _, err := s.reconcileCharacterMissions(
				ctx, tx, accountID, []int64{baseMasterID}, nowMs,
			); err != nil {
				return nil, nil, err
			}
			missionRows, err = s.loadMissionsForInstances(
				ctx, tx, accountID, instanceIDs, true,
			)
			if err != nil {
				return nil, nil, err
			}
			byMission = cpBestMissionByMaster(missionRows)
		}
	}
	if !anyClaimed {
		return cpEmptyStarPointResult(beforeRank, beforePoints), progress, nil
	}
	settlement, settlementUpdates, err := s.applyCharacterStarRank(
		ctx, tx, accountID, baseMasterID, acquired, nowMs,
	)
	if err != nil {
		return nil, nil, err
	}
	refreshed, err := s.reconcileCharacterMissions(
		ctx, tx, accountID, []int64{baseMasterID}, nowMs,
	)
	if err != nil {
		return nil, nil, err
	}
	updates := cpDedupeMissionUpdates(cpMergeUpdates(settlementUpdates, refreshed))
	return settlement, updates, nil
}

func (s *CharacterPosterService) ReceiveCharacterMission(
	ctx context.Context,
	accountID, baseMasterID int64,
	keyMission bool,
) (*InventoryResult[*protocol.StarPointResult], error) {
	if err := NewUserDataService(s.c).EnsureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	if keyMission {
		return s.receiveKeyCharacterMission(ctx, accountID, baseMasterID)
	}
	var out InventoryResult[*protocol.StarPointResult]
	nowMs := s.nowMs()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		result, updates, err := s.receiveAllCharacterMissionsInTx(
			ctx, tx, accountID, baseMasterID, nowMs,
		)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.StarPointResult]{
			Payload: result,
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func cpMissionCategoryLevels(
	md *protocol.MasterDatabase,
	categories cpMissionCategoryMap,
	rows []cpMissionRow,
	supportsSense bool,
	now time.Time,
) map[protocol.CharacterMissionCategoryTypes]int32 {
	receivedOrderByMission := map[int64]int32{}
	for _, row := range rows {
		order := row.ClearedStageOrder
		if row.RewardReceivedStageOrder < order {
			order = row.RewardReceivedStageOrder
		}
		if order > receivedOrderByMission[row.MissionMasterID] {
			receivedOrderByMission[row.MissionMasterID] = order
		}
	}
	stagesByCategoryLevel := map[int64][]*protocol.CharacterMissionStageMaster{}
	if md.CharacterMissionMaster != nil {
		for _, mission := range md.CharacterMissionMaster.All() {
			for _, stage := range mission.Stages {
				if stage == nil || stage.CharacterMissionMasterId <= 0 ||
					stage.StageOrder <= 0 || stage.CharacterMissionCategoryLevelMasterId <= 0 ||
					(!supportsSense && stage.ExclusionNoSenseCharacter) {
					continue
				}
				if _, ok := categories[stage.CharacterMissionCategoryLevelMasterId]; !ok {
					continue
				}
				stagesByCategoryLevel[stage.CharacterMissionCategoryLevelMasterId] = append(
					stagesByCategoryLevel[stage.CharacterMissionCategoryLevelMasterId], stage,
				)
			}
		}
	}
	byType := map[protocol.CharacterMissionCategoryTypes][]*protocol.CharacterMissionCategoryLevelMaster{}
	for _, category := range categories {
		if category.Level > 0 && category.CategoryType != 0 &&
			cpMissionMasterWindowActive(category.StartDate, category.EndDate, now) {
			byType[category.CategoryType] = append(byType[category.CategoryType], category)
		}
	}
	out := map[protocol.CharacterMissionCategoryTypes]int32{}
	for categoryType, grouped := range byType {
		sort.Slice(grouped, func(i, j int) bool { return grouped[i].Level < grouped[j].Level })
		reached := int32(0)
		for _, category := range grouped {
			if category.Level != reached+1 {
				break
			}
			requiredStages, ok := stagesByCategoryLevel[category.Id]
			if !ok {
				break
			}
			complete := true
			for _, stage := range requiredStages {
				if receivedOrderByMission[stage.CharacterMissionMasterId] < stage.StageOrder {
					complete = false
					break
				}
			}
			if !complete {
				break
			}
			reached = category.Level
		}
		out[categoryType] = reached
	}
	return out
}

func (s *CharacterPosterService) receiveKeyCharacterMission(
	ctx context.Context,
	accountID, baseMasterID int64,
) (*InventoryResult[*protocol.StarPointResult], error) {
	var out InventoryResult[*protocol.StarPointResult]
	nowMs := s.nowMs()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		md, err := s.masterData()
		if err != nil {
			return err
		}
		progress, err := s.reconcileCharacterMissions(
			ctx, tx, accountID, []int64{baseMasterID}, nowMs,
		)
		if err != nil {
			return err
		}
		characters, err := s.charactersForBase(ctx, tx, accountID, baseMasterID, true)
		if err != nil {
			return err
		}
		if len(characters) == 0 {
			return cpReject(409, "character_base_not_owned")
		}
		beforeRank := int32(0)
		beforePoints := int32(0)
		beforeKeyLevel := int32(0)
		instanceIDs := make([]int64, 0, len(characters))
		for _, row := range characters {
			instanceIDs = append(instanceIDs, row.ID)
			if row.StarRank > beforeRank {
				beforeRank = row.StarRank
			}
			if row.TotalStarPoint > int64(beforePoints) {
				beforePoints = int32(row.TotalStarPoint)
			}
			if row.KeyMissionLevel > beforeKeyLevel {
				beforeKeyLevel = row.KeyMissionLevel
			}
		}
		if cpIsCollaborationBase(md, baseMasterID) {
			out = InventoryResult[*protocol.StarPointResult]{
				Payload: cpEmptyStarPointResult(beforeRank, beforePoints),
				Updates: progress,
			}
			return nil
		}
		if md.CharacterBaseMaster == nil {
			return cpReject(500, "character_base_master_not_found")
		}
		if _, ok := md.CharacterBaseMaster.Find(baseMasterID); !ok {
			return cpReject(500, "character_base_master_not_found")
		}
		rows, err := s.loadMissionsForInstances(ctx, tx, accountID, instanceIDs, true)
		if err != nil {
			return err
		}
		categories := cpMissionCategoryMasters(md)
		categoryLevels := cpMissionCategoryLevels(
			md, categories, rows, cpSupportsCharacterSense(baseMasterID),
			time.UnixMilli(nowMs).UTC(),
		)
		requiredByLevel := map[int32]int32{}
		if md.CharacterKeyMissionMaster != nil {
			for _, row := range md.CharacterKeyMissionMaster.All() {
				if row.Level > 0 && row.RequiredCategoryCount > 0 &&
					cpMissionMasterWindowActive(
						row.StartDate, row.EndDate, time.UnixMilli(nowMs).UTC(),
					) {
					requiredByLevel[row.Level] = row.RequiredCategoryCount
				}
			}
		}
		achievableLimit := int32(0)
		for level := int32(1); ; level++ {
			required, ok := requiredByLevel[level]
			if !ok {
				break
			}
			count := int32(0)
			for _, reached := range categoryLevels {
				if reached >= level {
					count++
				}
			}
			if count < required {
				break
			}
			achievableLimit = level
		}
		achievable := beforeKeyLevel + 1
		if achievable > achievableLimit {
			achievable = achievableLimit
		}
		acquired := int64(0)
		if md.CharacterKeyMissionMaster != nil {
			for _, row := range md.CharacterKeyMissionMaster.All() {
				if row.Level > beforeKeyLevel && row.Level <= achievable &&
					row.GiveStarPoint > 0 &&
					cpMissionMasterWindowActive(
						row.StartDate, row.EndDate, time.UnixMilli(nowMs).UTC(),
					) {
					acquired += int64(row.GiveStarPoint)
				}
			}
		}
		if achievable <= beforeKeyLevel {
			out = InventoryResult[*protocol.StarPointResult]{
				Payload: cpEmptyStarPointResult(beforeRank, beforePoints),
				Updates: progress,
			}
			return nil
		}
		for i := range characters {
			if err := s.updateCharacterFields(ctx, tx, &characters[i], map[string]any{
				"key_mission_level": achievable,
			}, nowMs); err != nil {
				return err
			}
		}
		settlement, settlementUpdates, err := s.applyCharacterStarRank(
			ctx, tx, accountID, baseMasterID, acquired, nowMs,
		)
		if err != nil {
			return err
		}
		unlocked, err := s.reconcileCharacterMissions(
			ctx, tx, accountID, []int64{baseMasterID}, nowMs,
		)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.StarPointResult]{
			Payload: settlement,
			Updates: cpDedupeMissionUpdates(
				cpMergeUpdates(settlementUpdates, unlocked),
			),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) BulkReceiveCharacterMissions(
	ctx context.Context,
	accountID int64,
) (*InventoryResult[[]*protocol.CharacterBaseStarPointResult], error) {
	if err := NewUserDataService(s.c).EnsureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	var out InventoryResult[[]*protocol.CharacterBaseStarPointResult]
	var baseIDs []int64
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT DISTINCT character_base_master_id
		FROM character_instances
		WHERE user_id = ? AND character_base_master_id > 0
		ORDER BY character_base_master_id
	`, accountID).Scan(&baseIDs).Error; err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	updates := []protocol.IDataObjectUnion{}
	if len(baseIDs) > 0 {
		err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
			reconciled, err := s.reconcileCharacterMissions(
				ctx, tx, accountID, nil, nowMs,
			)
			if err != nil {
				return err
			}
			updates = append(updates, reconciled...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	results := make([]*protocol.CharacterBaseStarPointResult, 0)
	for _, baseID := range baseIDs {
		if cpIsCollaborationBase(md, baseID) {
			linked, err := s.linkCharacter(ctx, accountID, baseID, 0, true)
			if err != nil {
				return nil, err
			}
			updates = append(updates, linked.Updates...)
			if len(linked.Payload) > 0 {
				results = append(results, &protocol.CharacterBaseStarPointResult{
					CharacterBaseMasterId:       baseID,
					StarPointResult:             cpEmptyStarPointResult(0, 0),
					LinkCharacterReceivedReward: linked.Payload,
				})
			}
			continue
		}
		receipt, err := s.ReceiveCharacterMission(ctx, accountID, baseID, false)
		if err != nil {
			return nil, err
		}
		updates = append(updates, receipt.Updates...)
		if receipt.Payload.StarPointAcquired > 0 || len(receipt.Payload.ReceivedReward) > 0 {
			results = append(results, &protocol.CharacterBaseStarPointResult{
				CharacterBaseMasterId:       baseID,
				StarPointResult:             receipt.Payload,
				LinkCharacterReceivedReward: []*protocol.ReceivedThing{},
			})
		}
	}
	out = InventoryResult[[]*protocol.CharacterBaseStarPointResult]{
		Payload: results,
		Updates: cpDedupeMissionUpdates(updates),
	}
	return &out, nil
}

func (s *CharacterPosterService) CheckInitializeMissions(
	ctx context.Context,
	accountID int64,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if err := NewUserDataService(s.c).EnsureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	var out InventoryResult[*protocol.BooleanResult]
	nowMs := s.nowMs()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		updates, err := s.reconcileCharacterMissions(ctx, tx, accountID, nil, nowMs)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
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

func cpPosterInitialLevelLimit(rarity protocol.PossessionRarities) (int32, error) {
	switch rarity {
	case protocol.PossessionRarities_R:
		return 2, nil
	case protocol.PossessionRarities_SR:
		return 4, nil
	case protocol.PossessionRarities_SSR:
		return 6, nil
	default:
		return 0, cpReject(400, "poster_rarity_invalid")
	}
}

func cpPosterPhaseBonus(phase int32) (int32, error) {
	if phase < 0 {
		return 0, cpReject(400, "breakthrough_phase_invalid")
	}
	if phase < 5 {
		return phase, nil
	}
	return phase*2 - 4, nil
}

func cpPosterEpisodeTypeDefined(episode protocol.PosterEpisodeTypes) bool {
	return episode >= protocol.PosterEpisodeTypes_Information &&
		episode <= protocol.PosterEpisodeTypes_Denki
}

func cpPosterStoryUnlockLevel(
	rarity protocol.PossessionRarities,
	episode protocol.PosterEpisodeTypes,
) (int32, bool) {
	var levels []int32
	switch rarity {
	case protocol.PossessionRarities_R:
		levels = []int32{0, 1, 2, 3, 4, 6}
	case protocol.PossessionRarities_SR:
		levels = []int32{0, 1, 3, 4, 5, 7}
	case protocol.PossessionRarities_SSR:
		levels = []int32{0, 1, 4, 5, 6, 8, 0, 0, 0, 0}
	default:
		return 0, false
	}
	index := int(episode)
	if index < 0 || index >= len(levels) {
		return 0, false
	}
	return levels[index], true
}

func cpMergeItemCosts(costs map[int64]int64, itemID, quantity int64) error {
	if itemID <= 0 || quantity <= 0 {
		return cpReject(500, "item_cost_invalid")
	}
	if costs[itemID] > math.MaxInt64-quantity {
		return cpReject(500, "item_cost_overflow")
	}
	costs[itemID] += quantity
	return nil
}

func cpMergeObjectUpdates(
	base []protocol.IDataObjectUnion,
	additions ...[]protocol.IDataObjectUnion,
) []protocol.IDataObjectUnion {
	out := append([]protocol.IDataObjectUnion{}, base...)
	for _, group := range additions {
		for _, update := range group {
			replaced := false
			switch value := update.Value.(type) {
			case *protocol.Item:
				for i := range out {
					if existing, ok := out[i].Value.(*protocol.Item); ok &&
						existing.ItemMasterId == value.ItemMasterId {
						out[i] = update
						replaced = true
						break
					}
				}
			case *protocol.Costume:
				for i := range out {
					if existing, ok := out[i].Value.(*protocol.Costume); ok &&
						existing.CostumeMasterId == value.CostumeMasterId {
						out[i] = update
						replaced = true
						break
					}
				}
			}
			if !replaced {
				out = append(out, update)
			}
		}
	}
	return out
}

func (s *CharacterPosterService) unlockCostume(
	ctx context.Context,
	tx *gorm.DB,
	accountID, costumeMasterID, nowMs int64,
) (*protocol.Costume, error) {
	var row struct {
		ID              int64 `gorm:"column:id"`
		CostumeMasterID int64 `gorm:"column:costume_master_id"`
	}
	err := tx.WithContext(ctx).Table("costume_instances").
		Select("id, costume_master_id").
		Where("user_id = ? AND costume_master_id = ?", accountID, costumeMasterID).
		Order("id ASC").Take(&row).Error
	if err == nil {
		return &protocol.Costume{
			Id:              row.ID,
			CostumeMasterId: row.CostumeMasterID,
		}, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	costumeID, err := allocateProtocolObjectID(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO costume_instances (
			id, user_id, costume_master_id, acquired_at, updated_at, revision
		) VALUES (?, ?, ?, ?, ?, 1)
	`, costumeID, accountID, costumeMasterID, nowMs, nowMs).Error; err != nil {
		return nil, err
	}
	return &protocol.Costume{
		Id:              costumeID,
		CostumeMasterId: costumeMasterID,
	}, nil
}

func (s *CharacterPosterService) LevelUpPoster(
	ctx context.Context,
	accountID, posterID int64,
	levelTo int32,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 || levelTo <= 0 {
		return nil, cpReject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if levelTo < poster.Level {
			return cpReject(400, "downgrade_not_allowed")
		}
		var playerRankLimit int32
		err = tx.WithContext(ctx).Raw(
			`SELECT player_rank_limit FROM user_profiles WHERE user_id = ?`,
			accountID,
		).Scan(&playerRankLimit).Error
		if err != nil {
			return err
		}
		var profileCount int64
		if err := tx.WithContext(ctx).Raw(
			`SELECT COUNT(*) FROM user_profiles WHERE user_id = ?`, accountID,
		).Scan(&profileCount).Error; err != nil {
			return err
		}
		if profileCount == 0 {
			return cpReject(404, "user_profile_not_found")
		}
		if levelTo > playerRankLimit {
			return cpReject(400, "player_rank_limit")
		}
		if md.PosterMaster == nil {
			return cpReject(500, "poster_master_not_found")
		}
		posterMaster, ok := md.PosterMaster.Find(poster.PosterMasterID)
		if !ok {
			return cpReject(500, "poster_master_not_found")
		}
		initialLimit, err := cpPosterInitialLevelLimit(posterMaster.Rarity)
		if err != nil {
			return err
		}
		phaseBonus, err := cpPosterPhaseBonus(poster.BreakthroughPhase)
		if err != nil {
			return err
		}
		levelLimit := initialLimit + phaseBonus
		if levelTo > levelLimit {
			return cpReject(400, "level_limit")
		}
		if posterMaster.LevelPatternGroupMasterId <= 0 || md.PosterLevelPatternGroupMaster == nil {
			return cpReject(500, "poster_level_pattern_group_missing")
		}
		group, ok := md.PosterLevelPatternGroupMaster.Find(posterMaster.LevelPatternGroupMasterId)
		if !ok {
			return cpReject(500, "poster_level_pattern_group_missing")
		}
		if poster.Level == levelTo {
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}},
			}
			return nil
		}
		required := map[int64]int64{}
		for sourceLevel := poster.Level; sourceLevel < levelTo; sourceLevel++ {
			found := false
			for _, pattern := range group.Patterns {
				if pattern == nil || pattern.Level != sourceLevel {
					continue
				}
				found = true
				if pattern.ItemMasterId <= 0 || pattern.Quantity <= 0 {
					return cpReject(500, "poster_level_pattern_invalid")
				}
				if err := cpMergeItemCosts(
					required, pattern.ItemMasterId, int64(pattern.Quantity),
				); err != nil {
					return err
				}
			}
			if !found {
				return cpReject(500, "poster_level_pattern_missing")
			}
		}
		itemUpdates, err := s.consumeItemStacks(
			ctx, tx, accountID, required, nowMs, "insufficient_item",
		)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Table("poster_instances").
			Where("id = ?", poster.ID).
			Updates(map[string]any{
				"level":      levelTo,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		poster.Level = levelTo
		poster.UpdatedAt = nowMs
		poster.Revision++
		var totalPosterLevel int64
		if err := tx.WithContext(ctx).Raw(
			`SELECT COALESCE(SUM(level), 0) FROM poster_instances WHERE user_id = ?`,
			accountID,
		).Scan(&totalPosterLevel).Error; err != nil {
			return err
		}
		missionUpdates, _, err := NewEventsMissionsService(s.c).ReconcileMissionProgress(
			ctx, tx, accountID, map[int64]int64{1300: totalPosterLevel}, nowMs,
		)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
		updates = append(updates, itemUpdates...)
		updates = append(updates, missionUpdates...)
		out = InventoryResult[*protocol.BooleanResult]{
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

func (s *CharacterPosterService) BreakthroughPoster(
	ctx context.Context,
	accountID, posterID int64,
	phaseTo int32,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 || phaseTo <= 0 {
		return nil, cpReject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	now := s.nowTime()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if poster.BreakthroughPhase < 0 {
			return cpReject(400, "invalid_current_phase")
		}
		if phaseTo < poster.BreakthroughPhase {
			return cpReject(400, "downgrade_not_allowed")
		}
		if phaseTo == poster.BreakthroughPhase {
			updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
			costumeUpdates, err := s.unlockPosterCostumes(
				ctx, tx, md, accountID, poster.PosterMasterID, phaseTo, nowMs,
			)
			if err != nil {
				return err
			}
			updates = cpMergeObjectUpdates(updates, costumeUpdates)
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}
		if md.PosterMaster == nil {
			return cpReject(404, "poster_master_not_found")
		}
		posterMaster, ok := md.PosterMaster.Find(poster.PosterMasterID)
		if !ok {
			return cpReject(404, "poster_master_not_found")
		}
		if posterMaster.IsRestrictItemBreakThrough {
			return cpReject(400, "breakthrough_restricted")
		}
		maxPhase := int32(4)
		if posterMaster.PosterBreakthroughMaxPhase != nil {
			maxPhase = *posterMaster.PosterBreakthroughMaxPhase
		}
		if maxPhase <= 0 {
			return cpReject(500, "poster_master_invalid")
		}
		if posterMaster.PosterBreakthroughMaxPhase != nil &&
			posterMaster.PosterBreakthroughMaxPhaseReleaseDate != nil &&
			!posterMaster.PosterBreakthroughMaxPhaseReleaseDate.IsZero() &&
			now.Before(*posterMaster.PosterBreakthroughMaxPhaseReleaseDate) {
			maxPhase--
		}
		if phaseTo > maxPhase {
			return cpReject(400, "phase_limit_exceeded")
		}
		if posterMaster.ReleaseItemGroupId <= 0 || md.PosterReleaseItemGroupMaster == nil {
			return cpReject(400, "release_item_group_missing")
		}
		group, ok := md.PosterReleaseItemGroupMaster.Find(posterMaster.ReleaseItemGroupId)
		if !ok {
			return cpReject(400, "release_item_group_missing")
		}
		validItems := map[int64]struct{}{}
		if md.ItemMaster != nil {
			for _, item := range md.ItemMaster.All() {
				if item.Id > 0 {
					validItems[item.Id] = struct{}{}
				}
			}
		}
		requirements := map[int64]int64{}
		stepIndex := int32(0)
		for phase := poster.BreakthroughPhase; phase < phaseTo; phase++ {
			configuredPhase := phase
			if group.ItemConsumeApplyFlag {
				configuredPhase = poster.ItemConsumeBreakthroughCount + stepIndex
			}
			found := false
			for _, row := range group.Items {
				if row == nil || row.CurrentPhase != configuredPhase {
					continue
				}
				found = true
				if row.ItemMasterId <= 0 || row.RequiredQuantity <= 0 {
					return cpReject(400, "release_item_invalid")
				}
				if _, ok := validItems[row.ItemMasterId]; !ok {
					return cpReject(400, "release_item_invalid")
				}
				if err := cpMergeItemCosts(
					requirements, row.ItemMasterId, int64(row.RequiredQuantity),
				); err != nil {
					return err
				}
			}
			if !found {
				return cpReject(400, "release_item_phase_missing")
			}
			stepIndex++
		}
		nextItemConsumeCount := poster.ItemConsumeBreakthroughCount
		if group.ItemConsumeApplyFlag {
			nextItemConsumeCount += phaseTo - poster.BreakthroughPhase
		}
		itemUpdates, err := s.consumeItemStacks(
			ctx, tx, accountID, requirements, nowMs, "insufficient_item",
		)
		if err != nil {
			return err
		}
		previousPhase := poster.BreakthroughPhase
		if err := tx.WithContext(ctx).Table("poster_instances").
			Where("id = ?", poster.ID).
			Updates(map[string]any{
				"breakthrough_phase":              phaseTo,
				"item_consume_breakthrough_count": nextItemConsumeCount,
				"updated_at":                      nowMs,
				"revision":                        gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		poster.BreakthroughPhase = phaseTo
		poster.ItemConsumeBreakthroughCount = nextItemConsumeCount
		poster.UpdatedAt = nowMs
		poster.Revision++
		updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
		updates = cpMergeObjectUpdates(updates, itemUpdates)

		rewardCosts := map[int64]int64{}
		for _, costume := range posterMaster.Costumes {
			if costume == nil || costume.Phase <= previousPhase || costume.Phase > phaseTo ||
				costume.ItemMasterId == nil || *costume.ItemMasterId <= 0 || costume.Quantity <= 0 {
				continue
			}
			if err := cpMergeItemCosts(
				rewardCosts, *costume.ItemMasterId, int64(costume.Quantity),
			); err != nil {
				return err
			}
		}
		if len(rewardCosts) > 0 {
			grants := make([]cpThingGrant, 0, len(rewardCosts))
			ids := make([]int64, 0, len(rewardCosts))
			for id := range rewardCosts {
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			for _, id := range ids {
				grants = append(grants, cpThingGrant{
					Type: protocol.ThingTypes_Item, MasterID: id, Quantity: rewardCosts[id],
				})
			}
			grantUpdates, _, err := s.grantThings(ctx, tx, accountID, md, grants, nowMs)
			if err != nil {
				return err
			}
			updates = cpMergeObjectUpdates(updates, grantUpdates)
		}
		costumeUpdates, err := s.unlockPosterCostumes(
			ctx, tx, md, accountID, poster.PosterMasterID, phaseTo, nowMs,
		)
		if err != nil {
			return err
		}
		updates = cpMergeObjectUpdates(updates, costumeUpdates)
		out = InventoryResult[*protocol.BooleanResult]{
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

func (s *CharacterPosterService) unlockPosterCostumes(
	ctx context.Context,
	tx *gorm.DB,
	md *protocol.MasterDatabase,
	accountID, posterMasterID int64,
	phase int32,
	nowMs int64,
) ([]protocol.IDataObjectUnion, error) {
	if md.PosterMaster == nil {
		return nil, nil
	}
	posterMaster, ok := md.PosterMaster.Find(posterMasterID)
	if !ok {
		return nil, nil
	}
	costumeIDs := map[int64]struct{}{}
	for _, costume := range posterMaster.Costumes {
		if costume != nil && costume.Phase <= phase && costume.CostumeMasterId != nil &&
			*costume.CostumeMasterId > 0 {
			costumeIDs[*costume.CostumeMasterId] = struct{}{}
		}
	}
	ids := make([]int64, 0, len(costumeIDs))
	for id := range costumeIDs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	updates := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, costumeID := range ids {
		costume, err := s.unlockCostume(ctx, tx, accountID, costumeID, nowMs)
		if err != nil {
			return nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: costume})
	}
	return updates, nil
}

func cpPosterStories(
	md *protocol.MasterDatabase,
	posterMasterID int64,
) ([]protocol.PosterEpisodeTypes, error) {
	if md.PosterStoryMaster == nil {
		return nil, cpReject(400, "poster_story_master_invalid")
	}
	rows := make([]*protocol.PosterStoryMaster, 0)
	for _, row := range md.PosterStoryMaster.All() {
		if row.PosterMasterId != posterMasterID {
			continue
		}
		if row.Id <= 0 || !cpPosterEpisodeTypeDefined(row.EpisodeType) {
			return nil, cpReject(400, "poster_story_master_invalid")
		}
		rowCopy := row
		rows = append(rows, &rowCopy)
	}
	if len(rows) == 0 {
		return nil, cpReject(400, "poster_story_master_invalid")
	}
	sort.SliceStable(rows, func(i, j int) bool {
		leftInformation := rows[i].EpisodeType == protocol.PosterEpisodeTypes_Information
		rightInformation := rows[j].EpisodeType == protocol.PosterEpisodeTypes_Information
		if leftInformation != rightInformation {
			return leftInformation
		}
		if rows[i].Order != rows[j].Order {
			return rows[i].Order < rows[j].Order
		}
		return rows[i].Id < rows[j].Id
	})
	out := make([]protocol.PosterEpisodeTypes, 0, len(rows))
	seen := map[protocol.PosterEpisodeTypes]struct{}{}
	for _, row := range rows {
		if _, ok := seen[row.EpisodeType]; ok {
			continue
		}
		seen[row.EpisodeType] = struct{}{}
		out = append(out, row.EpisodeType)
	}
	return out, nil
}

func cpEpisodeIndex(
	stories []protocol.PosterEpisodeTypes,
	episode protocol.PosterEpisodeTypes,
) int {
	for index, candidate := range stories {
		if candidate == episode {
			return index
		}
	}
	return -1
}

func (s *CharacterPosterService) UpdateReleasedPosterStory(
	ctx context.Context,
	accountID, posterID int64,
	episodeType protocol.PosterEpisodeTypes,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 || !cpPosterEpisodeTypeDefined(episodeType) {
		return nil, cpReject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if md.PosterMaster == nil {
			return cpReject(404, "poster_master_not_found")
		}
		posterMaster, ok := md.PosterMaster.Find(poster.PosterMasterID)
		if !ok {
			return cpReject(404, "poster_master_not_found")
		}
		if _, err := cpPosterInitialLevelLimit(posterMaster.Rarity); err != nil {
			return err
		}
		stories, err := cpPosterStories(md, poster.PosterMasterID)
		if err != nil {
			return err
		}
		targetIndex := cpEpisodeIndex(stories, episodeType)
		if targetIndex < 0 {
			return cpReject(404, "poster_story_not_found")
		}
		currentType := protocol.PosterEpisodeTypes(poster.ReleasedEpisode)
		currentIndex := cpEpisodeIndex(stories, currentType)
		if currentIndex < 0 && currentType != protocol.PosterEpisodeTypes_Information {
			return cpReject(400, "released_episode_invalid")
		}
		if targetIndex <= currentIndex {
			missions, err := s.reconcileCharacterMissions(ctx, tx, accountID, nil, nowMs)
			if err != nil {
				return err
			}
			updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
			updates = append(updates, missions...)
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}
		if targetIndex != currentIndex+1 {
			return cpReject(400, "poster_story_skip_not_allowed")
		}
		requiredLevel, ok := cpPosterStoryUnlockLevel(posterMaster.Rarity, episodeType)
		if !ok {
			return cpReject(400, "story_unlock_level_not_configured")
		}
		if poster.Level < requiredLevel {
			return cpReject(400, "poster_level_too_low")
		}
		if err := tx.WithContext(ctx).Table("poster_instances").
			Where("id = ?", poster.ID).
			Updates(map[string]any{
				"released_episode": int32(episodeType),
				"updated_at":       nowMs,
				"revision":         gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		poster.ReleasedEpisode = int32(episodeType)
		poster.UpdatedAt = nowMs
		poster.Revision++
		missions, err := s.reconcileCharacterMissions(ctx, tx, accountID, nil, nowMs)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
		updates = append(updates, missions...)
		out = InventoryResult[*protocol.BooleanResult]{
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

func (s *CharacterPosterService) SetPosterFavorite(
	ctx context.Context,
	accountID, posterID int64,
	setFavorite bool,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 {
		return nil, cpReject(400, "invalid_request")
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if poster.Favorite != setFavorite {
			if err := tx.WithContext(ctx).Table("poster_instances").
				Where("id = ?", poster.ID).
				Updates(map[string]any{
					"favorite":   setFavorite,
					"updated_at": nowMs,
					"revision":   gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			poster.Favorite = setFavorite
			poster.UpdatedAt = nowMs
			poster.Revision++
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) ChangePosterAlternativeImage(
	ctx context.Context,
	accountID, posterID int64,
	pattern int32,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 || pattern < 0 {
		return nil, cpReject(400, "invalid_request")
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if poster.AlternativeImagePattern != pattern {
			if err := tx.WithContext(ctx).Table("poster_instances").
				Where("id = ?", poster.ID).
				Updates(map[string]any{
					"alternative_image_pattern": pattern,
					"updated_at":                nowMs,
					"revision":                  gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			poster.AlternativeImagePattern = pattern
			poster.UpdatedAt = nowMs
			poster.Revision++
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

type cpAccessoryLevelPlan struct {
	LevelFrom        int32
	LevelTo          int32
	RequiredCoin     int64
	Items            map[int64]int64
	AllItemMasterIDs []int64
}

func (s *CharacterPosterService) resolveAccessoryLevelPlan(
	md *protocol.MasterDatabase,
	accessoryMasterID int64,
	levelFrom, levelTo int32,
) (*cpAccessoryLevelPlan, error) {
	if md == nil || md.AccessoryMaster == nil {
		return nil, cpReject(400, "accessory_master_missing")
	}
	master, ok := md.AccessoryMaster.Find(accessoryMasterID)
	if !ok {
		return nil, cpReject(400, "accessory_master_missing")
	}
	if master.AccessoryLevelPatternGroupId <= 0 || md.AccessoryLevelPatternGroupMaster == nil {
		return nil, cpReject(400, "level_group_missing")
	}
	group, ok := md.AccessoryLevelPatternGroupMaster.Find(master.AccessoryLevelPatternGroupId)
	if !ok {
		return nil, cpReject(400, "level_group_missing")
	}
	patternsByLevel := map[int32]*protocol.AccessoryLevelPatternMaster{}
	maxPatternLevel := int32(0)
	for _, pattern := range group.Patterns {
		if pattern == nil {
			continue
		}
		if _, exists := patternsByLevel[pattern.Level]; exists {
			return nil, cpReject(400, "level_pattern_invalid")
		}
		patternsByLevel[pattern.Level] = pattern
		if pattern.Level > maxPatternLevel {
			maxPatternLevel = pattern.Level
		}
	}
	if len(patternsByLevel) == 0 {
		return nil, cpReject(400, "level_pattern_missing")
	}
	if levelTo > maxPatternLevel+1 {
		return nil, cpReject(400, "max_level")
	}
	plan := &cpAccessoryLevelPlan{
		LevelFrom: levelFrom,
		LevelTo:   levelTo,
		Items:     map[int64]int64{},
	}
	if levelTo <= levelFrom {
		plan.AllItemMasterIDs = []int64{}
		return plan, nil
	}
	validItems := map[int64]struct{}{}
	if md.ItemMaster != nil {
		for _, item := range md.ItemMaster.All() {
			if item.Id > 0 {
				validItems[item.Id] = struct{}{}
			}
		}
	}
	for level := levelFrom; level < levelTo; level++ {
		pattern := patternsByLevel[level]
		if pattern == nil {
			return nil, cpReject(400, "level_pattern_missing")
		}
		if pattern.RequiredCoin < 0 {
			return nil, cpReject(400, "level_pattern_invalid")
		}
		plan.RequiredCoin += int64(pattern.RequiredCoin)
		for _, item := range pattern.Items {
			if item == nil || item.ItemMasterId <= 0 || item.Quantity <= 0 {
				return nil, cpReject(400, "level_item_invalid")
			}
			if _, ok := validItems[item.ItemMasterId]; !ok {
				return nil, cpReject(400, "level_item_invalid")
			}
			if err := cpMergeItemCosts(
				plan.Items, item.ItemMasterId, int64(item.Quantity),
			); err != nil {
				return nil, err
			}
		}
	}
	plan.AllItemMasterIDs = make([]int64, 0, len(plan.Items))
	for id := range plan.Items {
		plan.AllItemMasterIDs = append(plan.AllItemMasterIDs, id)
	}
	sort.Slice(plan.AllItemMasterIDs, func(i, j int) bool {
		return plan.AllItemMasterIDs[i] < plan.AllItemMasterIDs[j]
	})
	return plan, nil
}

func (s *CharacterPosterService) LevelUpAccessory(
	ctx context.Context,
	accountID, accessoryID int64,
	levelTo int32,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || accessoryID <= 0 || levelTo <= 0 {
		return nil, cpReject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		accessory, err := s.findAccessoryByID(ctx, tx, accountID, accessoryID, true)
		if err != nil {
			return err
		}
		plan, err := s.resolveAccessoryLevelPlan(
			md, accessory.AccessoryMasterID, accessory.Level, levelTo,
		)
		if err != nil {
			return err
		}
		if levelTo < accessory.Level {
			return cpReject(400, "level_not_forward")
		}
		if levelTo == accessory.Level {
			accessoryUpdate, err := s.projectAccessory(ctx, tx, accessory, md)
			if err != nil {
				return err
			}
			currency, err := s.readCurrencyUpdate(ctx, tx, accountID)
			if err != nil {
				return err
			}
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: []protocol.IDataObjectUnion{
					{Value: accessoryUpdate},
					{Value: currency},
				},
			}
			return nil
		}
		var wallet *cpWalletRow
		if plan.RequiredCoin > 0 {
			wallet, err = s.deductFreeWallet(
				ctx, tx, accountID, currencyTypeCoin, plan.RequiredCoin, nowMs, "insufficient_coin",
			)
			if err != nil {
				return err
			}
		}
		if _, err := s.consumeItemStacks(
			ctx, tx, accountID, plan.Items, nowMs, "insufficient_item",
		); err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Table("accessory_instances").
			Where("id = ?", accessory.ID).
			Updates(map[string]any{
				"level":      levelTo,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		accessory.Level = levelTo
		accessory.UpdatedAt = nowMs
		accessory.Revision++
		entries := make([]cpLedgerEntry, 0, len(plan.AllItemMasterIDs)+1)
		if plan.RequiredCoin > 0 && wallet != nil {
			balance := wallet.FreeAmount + wallet.PaidAmount
			entries = append(entries, cpLedgerEntry{
				ResourceType: int32(protocol.ThingTypes_Coin),
				FreeDelta:    -plan.RequiredCoin,
				BalanceAfter: &balance,
			})
		}
		for _, itemID := range plan.AllItemMasterIDs {
			stock, err := s.readItemStock(ctx, tx, accountID, itemID)
			if err != nil {
				return err
			}
			balance := stock
			entries = append(entries, cpLedgerEntry{
				ResourceType:     int32(protocol.ThingTypes_Item),
				ResourceMasterID: itemID,
				QuantityDelta:    -plan.Items[itemID],
				BalanceAfter:     &balance,
			})
		}
		reasonMasterID := accessory.AccessoryMasterID
		operationID := fmt.Sprintf(
			"accessory.levelup:%d:%d:%d:%d:%s",
			accountID, accessoryID, plan.LevelFrom, levelTo, cpRandomHex(16),
		)
		if _, err := s.recordAssetTransaction(
			ctx, tx, operationID, accountID, 9, &reasonMasterID,
			"Accessory", fmt.Sprintf("%d", accessoryID),
			map[string]any{"levelFrom": plan.LevelFrom, "levelTo": levelTo},
			entries, nowMs,
		); err != nil {
			return err
		}
		accessoryUpdate, err := s.projectAccessory(ctx, tx, accessory, md)
		if err != nil {
			return err
		}
		currency, err := s.readCurrencyUpdate(ctx, tx, accountID)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{
			{Value: accessoryUpdate},
			{Value: currency},
		}
		for _, itemID := range plan.AllItemMasterIDs {
			stock, err := s.readItemStock(ctx, tx, accountID, itemID)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{
				Id:           itemID,
				ItemMasterId: itemID,
				Stock:        int32(stock),
			}})
		}
		out = InventoryResult[*protocol.BooleanResult]{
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

func (s *CharacterPosterService) accessorySaleRewards(
	md *protocol.MasterDatabase,
	accessories []*cpAccessoryRow,
) (map[int64]int64, error) {
	inferior := int64(0)
	superior := int64(0)
	validItems := map[int64]struct{}{}
	if md.ItemMaster != nil {
		for _, item := range md.ItemMaster.All() {
			if item.Id > 0 {
				validItems[item.Id] = struct{}{}
			}
		}
	}
	for _, accessory := range accessories {
		if accessory.Level <= 0 {
			return nil, cpReject(400, "accessory_level_invalid")
		}
		if md.AccessoryMaster == nil {
			return nil, cpReject(400, "accessory_master_missing")
		}
		master, ok := md.AccessoryMaster.Find(accessory.AccessoryMasterID)
		if !ok {
			return nil, cpReject(400, "accessory_master_missing")
		}
		switch master.Rarity {
		case protocol.PossessionRarities_R, protocol.PossessionRarities_SR,
			protocol.PossessionRarities_SSR:
		default:
			return nil, cpReject(400, "accessory_rarity_invalid")
		}
		if accessory.Level == 1 {
			if master.Rarity == protocol.PossessionRarities_SSR {
				superior++
			} else {
				inferior++
			}
			continue
		}
		if master.AccessoryLevelPatternGroupId <= 0 ||
			md.AccessoryLevelPatternGroupMaster == nil {
			return nil, cpReject(400, "level_group_missing")
		}
		group, ok := md.AccessoryLevelPatternGroupMaster.Find(
			master.AccessoryLevelPatternGroupId,
		)
		if !ok {
			return nil, cpReject(400, "level_group_missing")
		}
		consumed := map[int64]int64{}
		for level := int32(1); level < accessory.Level; level++ {
			matches := make([]*protocol.AccessoryLevelPatternMaster, 0)
			for _, pattern := range group.Patterns {
				if pattern != nil && pattern.Level == level {
					matches = append(matches, pattern)
				}
			}
			if len(matches) != 1 {
				return nil, cpReject(400, "level_pattern_missing")
			}
			for _, item := range matches[0].Items {
				if item == nil || item.ItemMasterId <= 0 || item.Quantity <= 0 {
					return nil, cpReject(400, "level_item_invalid")
				}
				if _, ok := validItems[item.ItemMasterId]; !ok {
					return nil, cpReject(400, "level_item_invalid")
				}
				if err := cpMergeItemCosts(
					consumed, item.ItemMasterId, int64(item.Quantity),
				); err != nil {
					return nil, err
				}
			}
		}
		inferior += consumed[cpInferiorAccessorySaleItemID] / 5
		superior += consumed[cpSuperiorAccessorySaleItemID] / 5
	}
	rewards := map[int64]int64{}
	if inferior > 0 {
		rewards[cpInferiorAccessorySaleItemID] = inferior
	}
	if superior > 0 {
		rewards[cpSuperiorAccessorySaleItemID] = superior
	}
	return rewards, nil
}

func (s *CharacterPosterService) SellAccessories(
	ctx context.Context,
	accountID int64,
	accessoryIDs []int64,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || len(accessoryIDs) == 0 ||
		len(accessoryIDs) > cpMaxAccessorySellBatch {
		return nil, cpReject(400, "invalid_request")
	}
	seen := map[int64]struct{}{}
	ids := make([]int64, 0, len(accessoryIDs))
	for _, id := range accessoryIDs {
		if id <= 0 {
			return nil, cpReject(400, "invalid_request")
		}
		if _, exists := seen[id]; exists {
			return nil, cpReject(400, "invalid_request")
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		accessories := make([]*cpAccessoryRow, 0, len(ids))
		for _, id := range ids {
			row, err := s.findAccessoryByID(ctx, tx, accountID, id, true)
			if err != nil {
				return err
			}
			if row.Locked {
				return cpReject(400, "accessory_locked")
			}
			if row.Favorite {
				return cpReject(400, "accessory_favorite")
			}
			refs, err := s.accessoryReferenceCount(ctx, tx, row.ID)
			if err != nil {
				return err
			}
			if refs > 0 {
				return cpReject(400, "accessory_in_use")
			}
			accessories = append(accessories, row)
		}
		rewards, err := s.accessorySaleRewards(md, accessories)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`DELETE FROM accessory_instances WHERE user_id = ? AND id IN ?`,
			accountID, ids,
		).Error; err != nil {
			return err
		}
		rewardIDs := make([]int64, 0, len(rewards))
		for id := range rewards {
			rewardIDs = append(rewardIDs, id)
		}
		sort.Slice(rewardIDs, func(i, j int) bool { return rewardIDs[i] < rewardIDs[j] })
		entries := make([]cpLedgerEntry, 0, len(rewardIDs))
		updates := make([]protocol.IDataObjectUnion, 0, len(rewardIDs))
		for _, itemID := range rewardIDs {
			quantity := rewards[itemID]
			item, err := s.grantItemStack(ctx, tx, accountID, itemID, quantity, nowMs)
			if err != nil {
				return err
			}
			balance := int64(item.Stock)
			entries = append(entries, cpLedgerEntry{
				ResourceType:     int32(protocol.ThingTypes_Item),
				ResourceMasterID: itemID,
				QuantityDelta:    quantity,
				BalanceAfter:     &balance,
			})
			updates = append(updates, protocol.IDataObjectUnion{Value: item})
		}
		relatedIDs := make([]string, 0, len(ids))
		for _, id := range ids {
			relatedIDs = append(relatedIDs, fmt.Sprintf("%d", id))
		}
		operationID := fmt.Sprintf(
			"accessory-sell:%d:%s", accountID, cpRandomHex(16),
		)
		if _, err := s.recordAssetTransaction(
			ctx, tx, operationID, accountID, 10, nil,
			"AccessorySale", strings.Join(relatedIDs, ","),
			map[string]any{"accessoryIds": ids, "rewards": rewards},
			entries, nowMs,
		); err != nil {
			return err
		}
		deletes := make([]*protocol.DeletedDataObject, 0, len(ids))
		for _, id := range ids {
			deletes = append(deletes, &protocol.DeletedDataObject{
				TypeName: "Accessory",
				Id:       id,
			})
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: updates,
			Deletes: deletes,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) SetAccessoryAutoSell(
	ctx context.Context,
	accountID int64,
	rarityFlag protocol.PossessionRarityFlag,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, cpReject(400, "invalid_request")
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var row struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
			AutoSellRarity   int32 `gorm:"column:auto_sell_rarity"`
		}
		err := tx.WithContext(ctx).Table("user_accessory_auto_sell_settings").
			Select("protocol_object_id, auto_sell_rarity").
			Where("user_id = ?", accountID).
			Take(&row).Error
		created := errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && !created {
			return err
		}
		changed := created || row.AutoSellRarity != int32(rarityFlag)
		if created {
			protocolID, err := allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			row.ProtocolObjectID = protocolID
			row.AutoSellRarity = int32(rarityFlag)
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO user_accessory_auto_sell_settings (
					user_id, protocol_object_id, auto_sell_rarity,
					created_at, updated_at, revision
				) VALUES (?, ?, ?, ?, ?, 1)
			`, accountID, protocolID, int32(rarityFlag), nowMs, nowMs).Error; err != nil {
				return err
			}
		} else if changed {
			if err := tx.WithContext(ctx).Table("user_accessory_auto_sell_settings").
				Where("user_id = ?", accountID).
				Updates(map[string]any{
					"auto_sell_rarity": int32(rarityFlag),
					"updated_at":       nowMs,
					"revision":         gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			row.AutoSellRarity = int32(rarityFlag)
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.AccessoryAutoSell{
				Id:             row.ProtocolObjectID,
				AutoSellRarity: protocol.PossessionRarityFlag(row.AutoSellRarity),
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) updateAccessoryPreference(
	ctx context.Context,
	accountID, accessoryID int64,
	favorite *bool,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || accessoryID <= 0 {
		return nil, cpReject(400, "invalid_accessory_id")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		accessory, err := s.findAccessoryByID(ctx, tx, accountID, accessoryID, true)
		if err != nil {
			return err
		}
		fields := map[string]any{
			"updated_at": nowMs,
			"revision":   gorm.Expr("revision + 1"),
		}
		if favorite == nil {
			accessory.Locked = !accessory.Locked
			fields["locked"] = accessory.Locked
		} else {
			accessory.Favorite = *favorite
			fields["favorite"] = accessory.Favorite
		}
		if err := tx.WithContext(ctx).Table("accessory_instances").
			Where("id = ?", accessory.ID).Updates(fields).Error; err != nil {
			return err
		}
		accessory.UpdatedAt = nowMs
		accessory.Revision++
		update, err := s.projectAccessory(ctx, tx, accessory, md)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: update}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CharacterPosterService) SwitchAccessoryLock(
	ctx context.Context,
	accountID, accessoryID int64,
) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateAccessoryPreference(ctx, accountID, accessoryID, nil)
}

func (s *CharacterPosterService) SetAccessoryFavorite(
	ctx context.Context,
	accountID, accessoryID int64,
	setFavorite bool,
) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateAccessoryPreference(ctx, accountID, accessoryID, &setFavorite)
}

func (s *CharacterPosterService) readLimitResult(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*protocol.Currency, *protocol.Limit, error) {
	var profileID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`, accountID,
	).Scan(&profileID).Error; err != nil {
		return nil, nil, err
	}
	var importedLimitID int64
	_ = tx.WithContext(ctx).Raw(
		`SELECT COALESCE(MAX(limit_object_id), 0) FROM official_user_imports WHERE account_id = ?`,
		accountID,
	).Scan(&importedLimitID).Error
	limitObjectID := profileID
	if importedLimitID > 0 {
		limitObjectID = importedLimitID
	}
	var wallets []cpWalletRow
	if err := tx.WithContext(ctx).Table("asset_wallets").
		Select("user_id, currency_type, currency_master_id, paid_amount, free_amount").
		Where("user_id = ? AND currency_master_id = 0 AND currency_type = ?", accountID, currencyTypeJewel).
		Find(&wallets).Error; err != nil {
		return nil, nil, err
	}
	currency := &protocol.Currency{Id: profileID}
	if len(wallets) > 0 {
		currency.FreeJewel = int32(wallets[0].FreeAmount)
		currency.PaidJewel = int32(wallets[0].PaidAmount)
	}
	var limits []struct {
		LimitType    int32 `gorm:"column:limit_type"`
		CurrentValue int64 `gorm:"column:current_value"`
		MaximumValue int64 `gorm:"column:maximum_value"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT limit_type, current_value, COALESCE(maximum_value, 0) AS maximum_value
		FROM user_limits
		WHERE user_id = ? AND limit_master_id = 0 AND period_key = ?
		  AND limit_type IN (?, ?)
	`, accountID, cpLifetimePeriodKey, cpPhotoLimitType, cpAccessoryLimitType).Scan(&limits).Error; err != nil {
		return nil, nil, err
	}
	limit := &protocol.Limit{Id: limitObjectID}
	for _, row := range limits {
		switch row.LimitType {
		case cpPhotoLimitType:
			limit.AdditionalAcquirablePhotoLimit = int32(row.MaximumValue)
			limit.AcquirablePhotoLimitIncreasedTimes = int32(row.CurrentValue)
		case cpAccessoryLimitType:
			limit.AdditionalAcquirableAccessoryLimit = int32(row.MaximumValue)
			limit.AcquirableAccessoryLimitIncreasedTimes = int32(row.CurrentValue)
		}
	}
	return currency, limit, nil
}

func (s *CharacterPosterService) IncreaseAcquirableAccessoryLimit(
	ctx context.Context,
	accountID int64,
	toPhase int32,
) (*InventoryResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || toPhase <= 0 || toPhase > cpMaximumAccessoryIncrease {
		return nil, cpReject(400, "invalid_to_phase")
	}
	nowMs := s.nowMs()
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var limit struct {
			CurrentValue int64 `gorm:"column:current_value"`
		}
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Table("user_limits").
			Select("current_value").
			Where(
				"user_id = ? AND limit_type = ? AND limit_master_id = 0 AND period_key = ?",
				accountID, cpAccessoryLimitType, cpLifetimePeriodKey,
			).Take(&limit).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		currentTimes := int32(limit.CurrentValue)
		if toPhase <= currentTimes {
			currency, limitUpdate, err := s.readLimitResult(ctx, tx, accountID)
			if err != nil {
				return err
			}
			out = InventoryResult[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: []protocol.IDataObjectUnion{
					{Value: currency},
					{Value: limitUpdate},
				},
			}
			return nil
		}
		increaseTimes := toPhase - currentTimes
		requiredJewel := int64(increaseTimes) * 100
		wallet, err := s.lockWallet(ctx, tx, accountID, currencyTypeJewel)
		if err != nil {
			return cpReject(409, "insufficient_jewel")
		}
		if wallet.FreeAmount+wallet.PaidAmount < requiredJewel {
			return cpReject(409, "insufficient_jewel")
		}
		freeUsed := cpMinInt64(wallet.FreeAmount, requiredJewel)
		paidUsed := requiredJewel - freeUsed
		wallet.FreeAmount -= freeUsed
		wallet.PaidAmount -= paidUsed
		if err := tx.WithContext(ctx).Table("asset_wallets").
			Where(
				"user_id = ? AND currency_type = ? AND currency_master_id = 0",
				accountID, currencyTypeJewel,
			).Updates(map[string]any{
			"free_amount": wallet.FreeAmount,
			"paid_amount": wallet.PaidAmount,
			"updated_at":  nowMs,
			"revision":    gorm.Expr("revision + 1"),
		}).Error; err != nil {
			return err
		}
		additionalLimit := int64(toPhase) * 20
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO user_limits (
				user_id, limit_type, limit_master_id, period_key,
				current_value, maximum_value, updated_at, revision
			) VALUES (?, ?, 0, ?, ?, ?, ?, 1)
			ON CONFLICT (user_id, limit_type, limit_master_id, period_key)
			DO UPDATE SET
				current_value = EXCLUDED.current_value,
				maximum_value = EXCLUDED.maximum_value,
				updated_at = EXCLUDED.updated_at,
				revision = user_limits.revision + 1
		`, accountID, cpAccessoryLimitType, cpLifetimePeriodKey,
			int64(toPhase), additionalLimit, nowMs).Error; err != nil {
			return err
		}
		balance := wallet.FreeAmount + wallet.PaidAmount
		entries := []cpLedgerEntry{{
			ResourceType: int32(protocol.ThingTypes_Jewel),
			PaidDelta:    -paidUsed,
			FreeDelta:    -freeUsed,
			BalanceAfter: &balance,
		}}
		operationID := fmt.Sprintf(
			"accessories.limit-increase:%d:%s", accountID, cpRandomHex(16),
		)
		if _, err := s.recordAssetTransaction(
			ctx, tx, operationID, accountID, 14, nil,
			"AccessoryLimitIncrease", fmt.Sprintf("%d", toPhase),
			map[string]any{
				"increasedTimesBefore": currentTimes,
				"increasedTimesAfter":  toPhase,
				"increaseTimes":        increaseTimes,
				"additionalLimit":      additionalLimit,
				"freeJewelUsed":        freeUsed,
				"paidJewelUsed":        paidUsed,
			},
			entries, nowMs,
		); err != nil {
			return err
		}
		currency, limitUpdate, err := s.readLimitResult(ctx, tx, accountID)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{
				{Value: currency},
				{Value: limitUpdate},
			},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func cpMinInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
