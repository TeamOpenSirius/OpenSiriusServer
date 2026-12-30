package character

import (
	"context"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Character Lookups and Projections ///////////////////

func supportsAwakenedCard(md *protocol.MasterDatabase, characterMasterID int64) bool {
	if md == nil || md.CharacterMaster == nil {
		return false
	}
	master, ok := md.CharacterMaster.Find(characterMasterID)
	return ok && master.Rarity == protocol.CharacterRarities_Rare4
}

func characterMaster(md *protocol.MasterDatabase, id int64) (*protocol.CharacterMaster, bool) {
	if md == nil || md.CharacterMaster == nil {
		return nil, false
	}
	master, ok := md.CharacterMaster.Find(id)
	if !ok {
		return nil, false
	}
	return &master, true
}

func (s *Service) findCharacterByProtocolID(
	ctx context.Context,
	tx *gorm.DB,
	userID, characterID int64,
	lock bool,
) (*characterRow, error) {
	query := tx.WithContext(ctx).Raw(
		`SELECT `+characterSelectColumns+` FROM character_instances
		 WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`,
		userID, characterID,
	)
	if lock {
		query = tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(
			`SELECT `+characterSelectColumns+` FROM character_instances
			 WHERE user_id = ? AND protocol_object_id = ? LIMIT 1 FOR UPDATE`,
			userID, characterID,
		)
	}
	var rows []characterRow
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, reject(404, "character_not_found")
	}
	return &rows[0], nil
}

func (s *Service) findCharacterByMasterID(
	ctx context.Context,
	tx *gorm.DB,
	userID, characterMasterID int64,
	lock bool,
) (*characterRow, error) {
	sql := `SELECT ` + characterSelectColumns + ` FROM character_instances
		WHERE user_id = ? AND character_master_id = ? ORDER BY id LIMIT 1`
	if lock {
		sql += ` FOR UPDATE`
	}
	var rows []characterRow
	if err := tx.WithContext(ctx).Raw(sql, userID, characterMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, reject(404, "character_not_found")
	}
	return &rows[0], nil
}

func (s *Service) charactersForBase(
	ctx context.Context,
	tx *gorm.DB,
	userID, baseMasterID int64,
	lock bool,
) ([]characterRow, error) {
	sql := `SELECT ` + characterSelectColumns + ` FROM character_instances
		WHERE user_id = ? AND character_base_master_id = ?
		ORDER BY protocol_object_id, id`
	if lock {
		sql += ` FOR UPDATE`
	}
	var rows []characterRow
	if err := tx.WithContext(ctx).Raw(sql, userID, baseMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Service) projectPreferenceCharacterBase(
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

func (s *Service) projectStarRankCharacterBase(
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
		PortalCharacterId:            resolvePortalCharacterID(rows),
		PortalDisplayAwakeningStatus: portalDisplay,
	}, nil
}

/////////////////// Poster and Accessory Row Types ///////////////////

type posterRow struct {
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

type accessoryRow struct {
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

/////////////////// Poster Projections ///////////////////

func (s *Service) findPosterByID(
	ctx context.Context,
	tx *gorm.DB,
	userID, posterID int64,
	lock bool,
) (*posterRow, error) {
	query := tx.WithContext(ctx)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []posterRow
	if err := query.Table("poster_instances").
		Where("user_id = ? AND id = ?", userID, posterID).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, reject(404, "poster_not_found")
	}
	return &rows[0], nil
}

func (s *Service) projectPoster(row *posterRow) *protocol.Poster {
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

/////////////////// Accessory Projections and Effects ///////////////////

func (s *Service) findAccessoryByID(
	ctx context.Context,
	tx *gorm.DB,
	userID, accessoryID int64,
	lock bool,
) (*accessoryRow, error) {
	query := tx.WithContext(ctx)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []accessoryRow
	if err := query.Table("accessory_instances").
		Select(`id, user_id, accessory_master_id, level, experience, locked, favorite,
			acquired_at, updated_at, revision, effect_ids_msgpack`).
		Where("user_id = ? AND id = ?", userID, accessoryID).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, reject(404, "accessory_not_found")
	}
	return &rows[0], nil
}

func decodeEffectIDs(payload []byte) []int64 {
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

func resolveAccessoryEffects(md *protocol.MasterDatabase, masterID, instanceID int64) []int64 {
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

func (s *Service) accessoryReferenceCount(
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

func (s *Service) projectAccessory(
	ctx context.Context,
	tx *gorm.DB,
	row *accessoryRow,
	md *protocol.MasterDatabase,
) (*protocol.Accessory, error) {
	refs, err := s.accessoryReferenceCount(ctx, tx, row.ID)
	if err != nil {
		return nil, err
	}
	effects := decodeEffectIDs(row.EffectIDsMsgpack)
	if effects == nil {
		effects = resolveAccessoryEffects(md, row.AccessoryMasterID, row.ID)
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
