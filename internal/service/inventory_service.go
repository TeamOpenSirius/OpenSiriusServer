package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Domain sentinel errors mapped to HTTP status codes by handlers.
var (
	ErrInventoryInvalid  = errors.New("invalid inventory request")
	ErrInventoryNotFound = errors.New("inventory entity not found")
	ErrInventoryConflict = errors.New("inventory update conflict")
)

// InventoryResult carries a protocol payload and mutated IDataObject updates/deletes.
type InventoryResult[T any] struct {
	Payload T
	Updates []protocol.IDataObjectUnion
	Deletes []*protocol.DeletedDataObject
	Effects []any
}

// InventoryService handles characters, character bases, character missions,
// posters, accessories, parties, lessons, items, possessions, and inboxes.
type InventoryService struct {
	c *Container
}

// NewInventoryService constructs an InventoryService backed by the shared Container.
func NewInventoryService(c *Container) *InventoryService {
	return &InventoryService{c: c}
}

func (s *InventoryService) nowMs() int64 {
	if s.c != nil && s.c.Clock != nil {
		return s.c.Clock.NowUTC().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (s *InventoryService) nowTime() time.Time {
	if s.c != nil && s.c.Clock != nil {
		return s.c.Clock.NowUTC()
	}
	return time.Now().UTC()
}

func (s *InventoryService) resolveUserID(ctx context.Context, db *gorm.DB, accountID int64) (int64, error) {
	var acc model.AuthAccount
	if err := db.WithContext(ctx).First(&acc, accountID).Error; err != nil {
		return 0, err
	}
	return acc.PublicUserID, nil
}

func objIDOrID(protoID, id int64) int64 {
	if protoID > 0 {
		return protoID
	}
	return id
}

func toProtocolCharacter(row model.CharacterInstance, meta map[string]any) *protocol.Character {
	ch := &protocol.Character{
		Id:                objIDOrID(row.ProtocolObjectID, row.ID),
		CharacterMasterId: row.CharacterMasterID,
		Level:             row.Level,
		CurrentExperience: int32(row.Experience),
		TalentStage:       row.BloomLevel,
		AwakeningPhase:    row.AwakeningLevel,
		SenseLevel:        row.SenseLevel,
	}
	if meta != nil {
		if v, ok := meta["is_favorite"].(bool); ok {
			ch.IsFavorite = v
		}
		if v, ok := meta["display_awakening_status"].(bool); ok {
			ch.DisplayAwakeningStatus = v
		}
		if v, ok := meta["selection_type"].(float64); ok {
			ch.SelectionType = protocol.CharacterSelectionTypes(int32(v))
		}
		if v, ok := meta["released_episode_order"].(float64); ok {
			ch.ReleasedEpisodeOrder = protocol.CharacterEpisodeOrder(int32(v))
		}
		if v, ok := meta["character_base_id"].(float64); ok {
			ch.CharacterBaseId = int64(v)
		}
	}
	return ch
}

func toProtocolPoster(row model.PosterInstance, meta map[string]any) *protocol.Poster {
	p := &protocol.Poster{
		Id:                           objIDOrID(row.ProtocolObjectID, row.ID),
		PosterMasterId:               row.PosterMasterID,
		Level:                        row.Level,
		BreakthroughPhase:            row.ReleaseCount,
		ItemConsumeBreakThroughCount: row.ReleaseCount,
	}
	if meta != nil {
		if v, ok := meta["is_favorite"].(bool); ok {
			p.IsFavorite = v
		}
		if v, ok := meta["alternative_image_pattern"].(float64); ok {
			p.AlternativeImagePattern = int32(v)
		}
		if v, ok := meta["released_episode"].(float64); ok {
			p.ReleasedEpisode = protocol.PosterEpisodeTypes(int32(v))
		}
	}
	return p
}

func toProtocolAccessory(row model.AccessoryInstance, meta map[string]any) *protocol.Accessory {
	var effects []int64
	if row.EffectsJSON != nil && *row.EffectsJSON != "" {
		_ = json.Unmarshal([]byte(*row.EffectsJSON), &effects)
	}
	a := &protocol.Accessory{
		Id:                objIDOrID(row.ProtocolObjectID, row.ID),
		AccessoryMasterId: row.AccessoryMasterID,
		Level:             row.Level,
		Locked:            row.IsLocked,
		AccessoryEffects:  effects,
	}
	if meta != nil {
		if v, ok := meta["is_favorite"].(bool); ok {
			a.IsFavorite = v
		}
	}
	return a
}

func (s *InventoryService) loadMeta(ctx context.Context, db *gorm.DB, userID int64, objType, objKey string) (map[string]any, error) {
	var row model.ProtocolDataObject
	err := db.WithContext(ctx).
		Where("user_id = ? AND object_type = ? AND object_key = ?", userID, objType, objKey).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if row.PayloadJSON != "" {
		_ = json.Unmarshal([]byte(row.PayloadJSON), &out)
	}
	return out, nil
}

func (s *InventoryService) saveMeta(ctx context.Context, db *gorm.DB, userID int64, objType, objKey string, protoID int64, meta map[string]any) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	now := s.nowMs()
	var existing model.ProtocolDataObject
	err = db.WithContext(ctx).
		Where("user_id = ? AND object_type = ? AND object_key = ?", userID, objType, objKey).
		First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.WithContext(ctx).Create(&model.ProtocolDataObject{
			UserID:           userID,
			ObjectType:       objType,
			ObjectKey:        objKey,
			ProtocolObjectID: protoID,
			PayloadJSON:      string(raw),
			UpdatedAt:        now,
			Revision:         1,
		}).Error
	}
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Model(&existing).Updates(map[string]any{
		"payload_json": string(raw),
		"updated_at":   now,
		"revision":     gorm.Expr("revision + 1"),
	}).Error
}

func (s *InventoryService) findCharacter(ctx context.Context, db *gorm.DB, userID, characterID int64) (*model.CharacterInstance, error) {
	var row model.CharacterInstance
	err := db.WithContext(ctx).
		Where("user_id = ? AND (id = ? OR protocol_object_id = ?)", userID, characterID, characterID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInventoryNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *InventoryService) findPoster(ctx context.Context, db *gorm.DB, userID, posterID int64) (*model.PosterInstance, error) {
	var row model.PosterInstance
	err := db.WithContext(ctx).
		Where("user_id = ? AND (id = ? OR protocol_object_id = ?)", userID, posterID, posterID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInventoryNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *InventoryService) findAccessory(ctx context.Context, db *gorm.DB, userID, accessoryID int64) (*model.AccessoryInstance, error) {
	var row model.AccessoryInstance
	err := db.WithContext(ctx).
		Where("user_id = ? AND (id = ? OR protocol_object_id = ?)", userID, accessoryID, accessoryID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInventoryNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *InventoryService) findParty(ctx context.Context, db *gorm.DB, userID, partyID int64) (*model.Party, error) {
	var row model.Party
	err := db.WithContext(ctx).
		Where("user_id = ? AND (id = ? OR protocol_object_id = ?)", userID, partyID, partyID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInventoryNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *InventoryService) consumeItem(ctx context.Context, db *gorm.DB, userID, itemMasterID int64, qty int64) (*protocol.Item, error) {
	if qty <= 0 {
		return nil, ErrInventoryInvalid
	}
	var stack model.AssetItemStack
	err := db.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND item_master_id = ?", userID, itemMasterID).
		First(&stack).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInventoryNotFound
	}
	if err != nil {
		return nil, err
	}
	if stack.Quantity < qty {
		return nil, ErrInventoryInvalid
	}
	stack.Quantity -= qty
	stack.UpdatedAt = s.nowMs()
	if err := db.WithContext(ctx).Model(&stack).Updates(map[string]any{
		"quantity":   stack.Quantity,
		"updated_at": stack.UpdatedAt,
		"revision":   gorm.Expr("revision + 1"),
	}).Error; err != nil {
		return nil, err
	}
	return &protocol.Item{
		Id:           itemMasterID,
		ItemMasterId: itemMasterID,
		Stock:        int32(stack.Quantity),
	}, nil
}

func (s *InventoryService) grantItem(ctx context.Context, db *gorm.DB, userID, itemMasterID int64, qty int64) (*protocol.Item, error) {
	if qty <= 0 {
		return nil, ErrInventoryInvalid
	}
	now := s.nowMs()
	var stack model.AssetItemStack
	err := db.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND item_master_id = ?", userID, itemMasterID).
		First(&stack).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		stack = model.AssetItemStack{
			UserID:       userID,
			ItemMasterID: itemMasterID,
			Quantity:     qty,
			UpdatedAt:    now,
			Revision:     1,
		}
		if err := db.WithContext(ctx).Create(&stack).Error; err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else {
		stack.Quantity += qty
		stack.UpdatedAt = now
		if err := db.WithContext(ctx).Model(&stack).Updates(map[string]any{
			"quantity":   stack.Quantity,
			"updated_at": now,
			"revision":   gorm.Expr("revision + 1"),
		}).Error; err != nil {
			return nil, err
		}
	}
	return &protocol.Item{
		Id:           itemMasterID,
		ItemMasterId: itemMasterID,
		Stock:        int32(stack.Quantity),
	}, nil
}

func int64Key(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *InventoryService) updateCharacterMeta(ctx context.Context, accountID, characterID int64, mutate func(row *model.CharacterInstance, meta map[string]any) error) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		row, err := s.findCharacter(ctx, tx, userID, characterID)
		if err != nil {
			return err
		}
		key := int64Key(row.ID)
		meta, err := s.loadMeta(ctx, tx, userID, "character_meta", key)
		if err != nil {
			return err
		}
		if err := mutate(row, meta); err != nil {
			return err
		}
		row.UpdatedAt = s.nowMs()
		if err := tx.WithContext(ctx).Model(row).Updates(map[string]any{
			"level":           row.Level,
			"experience":      row.Experience,
			"awakening_level": row.AwakeningLevel,
			"sense_level":     row.SenseLevel,
			"bloom_level":     row.BloomLevel,
			"updated_at":      row.UpdatedAt,
			"revision":        gorm.Expr("revision + 1"),
		}).Error; err != nil {
			return err
		}
		if err := s.saveMeta(ctx, tx, userID, "character_meta", key, objIDOrID(row.ProtocolObjectID, row.ID), meta); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: toProtocolCharacter(*row, meta)}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Characters ---

func (s *InventoryService) AwakenCharacter(ctx context.Context, accountID, characterID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateCharacterMeta(ctx, accountID, characterID, func(row *model.CharacterInstance, meta map[string]any) error {
		if row.AwakeningLevel >= 1 {
			return ErrInventoryInvalid
		}
		row.AwakeningLevel++
		meta["display_awakening_status"] = true
		return nil
	})
}

func (s *InventoryService) SwitchDisplayAwakeningStatus(ctx context.Context, accountID, characterID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateCharacterMeta(ctx, accountID, characterID, func(_ *model.CharacterInstance, meta map[string]any) error {
		cur, _ := meta["display_awakening_status"].(bool)
		meta["display_awakening_status"] = !cur
		return nil
	})
}

func (s *InventoryService) BulkLevelUpCharacters(ctx context.Context, accountID int64, payloads []*protocol.BulkLevelUpPayload) (*InventoryResult[*protocol.BooleanResult], error) {
	var updates []protocol.IDataObjectUnion
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		for _, p := range payloads {
			if p == nil || p.CharacterId <= 0 {
				return ErrInventoryInvalid
			}
			row, err := s.findCharacter(ctx, tx, userID, p.CharacterId)
			if err != nil {
				return err
			}
			if p.Order > row.Level {
				row.Level = p.Order
			} else {
				row.Level++
			}
			row.UpdatedAt = s.nowMs()
			if err := tx.WithContext(ctx).Model(row).Updates(map[string]any{
				"level":      row.Level,
				"updated_at": row.UpdatedAt,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
				return err
			}
			meta, _ := s.loadMeta(ctx, tx, userID, "character_meta", int64Key(row.ID))
			updates = append(updates, protocol.IDataObjectUnion{Value: toProtocolCharacter(*row, meta)})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
		Updates: updates,
	}, nil
}

func (s *InventoryService) ReleaseSideStory(ctx context.Context, accountID, characterMasterID int64, order protocol.CharacterEpisodeOrder) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		var row model.CharacterInstance
		err = tx.WithContext(ctx).Where("user_id = ? AND character_master_id = ?", userID, characterMasterID).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInventoryNotFound
		}
		if err != nil {
			return err
		}
		key := int64Key(row.ID)
		meta, err := s.loadMeta(ctx, tx, userID, "character_meta", key)
		if err != nil {
			return err
		}
		if cur, ok := meta["released_episode_order"].(float64); !ok || int32(order) > int32(cur) {
			meta["released_episode_order"] = float64(order)
		}
		if err := s.saveMeta(ctx, tx, userID, "character_meta", key, objIDOrID(row.ProtocolObjectID, row.ID), meta); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: toProtocolCharacter(row, meta)}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) AddCharacterExperience(ctx context.Context, accountID, characterID int64, payloads []*protocol.UseExperienceItemsPayload) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		row, err := s.findCharacter(ctx, tx, userID, characterID)
		if err != nil {
			return err
		}
		var gained int64
		var updates []protocol.IDataObjectUnion
		for _, p := range payloads {
			if p == nil || p.ItemMasterId <= 0 || p.Quantity <= 0 {
				return ErrInventoryInvalid
			}
			item, err := s.consumeItem(ctx, tx, userID, p.ItemMasterId, int64(p.Quantity))
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: item})
			gained += int64(p.Quantity) * 100
		}
		row.Experience += gained
		row.UpdatedAt = s.nowMs()
		if err := tx.WithContext(ctx).Model(row).Updates(map[string]any{
			"experience": row.Experience,
			"updated_at": row.UpdatedAt,
			"revision":   gorm.Expr("revision + 1"),
		}).Error; err != nil {
			return err
		}
		meta, _ := s.loadMeta(ctx, tx, userID, "character_meta", int64Key(row.ID))
		updates = append(updates, protocol.IDataObjectUnion{Value: toProtocolCharacter(*row, meta)})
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

func (s *InventoryService) EnhanceSenseLevel(ctx context.Context, accountID, characterID int64, levelTo int32, _ protocol.SenseFirePriority) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateCharacterMeta(ctx, accountID, characterID, func(row *model.CharacterInstance, _ map[string]any) error {
		if levelTo <= row.SenseLevel {
			return ErrInventoryInvalid
		}
		row.SenseLevel = levelTo
		return nil
	})
}

func (s *InventoryService) BloomTalent(ctx context.Context, accountID, characterID int64, stageTo int32) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateCharacterMeta(ctx, accountID, characterID, func(row *model.CharacterInstance, _ map[string]any) error {
		if stageTo <= row.BloomLevel {
			return ErrInventoryInvalid
		}
		row.BloomLevel = stageTo
		return nil
	})
}

func (s *InventoryService) SetCharacterFavorite(ctx context.Context, accountID, characterID int64, favorite bool) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateCharacterMeta(ctx, accountID, characterID, func(_ *model.CharacterInstance, meta map[string]any) error {
		meta["is_favorite"] = favorite
		return nil
	})
}

func (s *InventoryService) UpdateCharacterSelectionType(ctx context.Context, accountID, characterID int64, sel protocol.CharacterSelectionTypes) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateCharacterMeta(ctx, accountID, characterID, func(_ *model.CharacterInstance, meta map[string]any) error {
		meta["selection_type"] = float64(sel)
		return nil
	})
}

func (s *InventoryService) SetPortalCharacter(ctx context.Context, accountID, baseID, characterID int64, isAwakening bool) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		cb := &protocol.CharacterBase{
			Id:                           baseID,
			CharacterBaseMasterId:        baseID,
			PortalCharacterId:            characterID,
			PortalDisplayAwakeningStatus: isAwakening,
		}
		if err := s.saveMeta(ctx, tx, userID, "character_base", int64Key(baseID), baseID, map[string]any{
			"portal_character_id":             characterID,
			"portal_display_awakening_status": isAwakening,
		}); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: cb}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) LinkCharacter(ctx context.Context, accountID, baseID, linkedBaseID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if err := s.saveMeta(ctx, tx, userID, "character_link", int64Key(baseID), baseID, map[string]any{
			"linked_character_base_id": linkedBaseID,
		}); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) ReceiveLinkCharacterReward(ctx context.Context, accountID, baseID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if err := s.saveMeta(ctx, tx, userID, "character_link_reward", int64Key(baseID), baseID, map[string]any{
			"received": true,
		}); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// --- CharacterBases & CharacterMissions ---

func (s *InventoryService) SetCharacterBaseCostume(ctx context.Context, accountID, baseMasterID, costumeMasterID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		key := int64Key(baseMasterID)
		meta, err := s.loadMeta(ctx, tx, userID, "character_base", key)
		if err != nil {
			return err
		}
		meta["costume_master_id"] = costumeMasterID
		if err := s.saveMeta(ctx, tx, userID, "character_base", key, baseMasterID, meta); err != nil {
			return err
		}
		cb := &protocol.CharacterBase{
			Id:                    baseMasterID,
			CharacterBaseMasterId: baseMasterID,
			CostumeMasterId:       &costumeMasterID,
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: cb}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) ReceiveCharacterMission(ctx context.Context, accountID, baseMasterID int64, _ bool) (*InventoryResult[*protocol.StarPointResult], error) {
	_ = accountID
	_ = baseMasterID
	return &InventoryResult[*protocol.StarPointResult]{
		Payload: &protocol.StarPointResult{ReceivedReward: []*protocol.ReceivedThing{}},
	}, nil
}

func (s *InventoryService) BulkReceiveCharacterMissions(ctx context.Context, accountID int64) (*InventoryResult[[]*protocol.CharacterBaseStarPointResult], error) {
	_ = ctx
	_ = accountID
	return &InventoryResult[[]*protocol.CharacterBaseStarPointResult]{
		Payload: []*protocol.CharacterBaseStarPointResult{},
	}, nil
}

func (s *InventoryService) CheckInitializeMissions(ctx context.Context, accountID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	_ = ctx
	_ = accountID
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

// --- Posters ---

func (s *InventoryService) updatePosterMeta(ctx context.Context, accountID, posterID int64, mutate func(row *model.PosterInstance, meta map[string]any) error) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		row, err := s.findPoster(ctx, tx, userID, posterID)
		if err != nil {
			return err
		}
		key := int64Key(row.ID)
		meta, err := s.loadMeta(ctx, tx, userID, "poster_meta", key)
		if err != nil {
			return err
		}
		if err := mutate(row, meta); err != nil {
			return err
		}
		row.UpdatedAt = s.nowMs()
		if err := tx.WithContext(ctx).Model(row).Updates(map[string]any{
			"level":         row.Level,
			"experience":    row.Experience,
			"release_count": row.ReleaseCount,
			"updated_at":    row.UpdatedAt,
			"revision":      gorm.Expr("revision + 1"),
		}).Error; err != nil {
			return err
		}
		if err := s.saveMeta(ctx, tx, userID, "poster_meta", key, objIDOrID(row.ProtocolObjectID, row.ID), meta); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: toProtocolPoster(*row, meta)}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) BreakthroughPoster(ctx context.Context, accountID, posterID int64, phaseTo int32) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updatePosterMeta(ctx, accountID, posterID, func(row *model.PosterInstance, _ map[string]any) error {
		if phaseTo <= row.ReleaseCount {
			return ErrInventoryInvalid
		}
		row.ReleaseCount = phaseTo
		return nil
	})
}

func (s *InventoryService) UpdateReleasedPosterStory(ctx context.Context, accountID, posterID int64, episodeType protocol.PosterEpisodeTypes) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updatePosterMeta(ctx, accountID, posterID, func(_ *model.PosterInstance, meta map[string]any) error {
		meta["released_episode"] = float64(episodeType)
		return nil
	})
}

func (s *InventoryService) SetPosterFavorite(ctx context.Context, accountID, posterID int64, favorite bool) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updatePosterMeta(ctx, accountID, posterID, func(_ *model.PosterInstance, meta map[string]any) error {
		meta["is_favorite"] = favorite
		return nil
	})
}

func (s *InventoryService) ChangePosterAlternativeImage(ctx context.Context, accountID, posterID int64, pattern int32) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updatePosterMeta(ctx, accountID, posterID, func(_ *model.PosterInstance, meta map[string]any) error {
		meta["alternative_image_pattern"] = float64(pattern)
		return nil
	})
}

func (s *InventoryService) LevelUpPoster(ctx context.Context, accountID, posterID int64, levelTo int32) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updatePosterMeta(ctx, accountID, posterID, func(row *model.PosterInstance, _ map[string]any) error {
		if levelTo <= row.Level {
			return ErrInventoryInvalid
		}
		row.Level = levelTo
		return nil
	})
}

// --- Accessories ---

func (s *InventoryService) updateAccessoryMeta(ctx context.Context, accountID, accessoryID int64, mutate func(row *model.AccessoryInstance, meta map[string]any) error) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		row, err := s.findAccessory(ctx, tx, userID, accessoryID)
		if err != nil {
			return err
		}
		key := int64Key(row.ID)
		meta, err := s.loadMeta(ctx, tx, userID, "accessory_meta", key)
		if err != nil {
			return err
		}
		if err := mutate(row, meta); err != nil {
			return err
		}
		row.UpdatedAt = s.nowMs()
		if err := tx.WithContext(ctx).Model(row).Updates(map[string]any{
			"level":      row.Level,
			"is_locked":  row.IsLocked,
			"updated_at": row.UpdatedAt,
			"revision":   gorm.Expr("revision + 1"),
		}).Error; err != nil {
			return err
		}
		if err := s.saveMeta(ctx, tx, userID, "accessory_meta", key, objIDOrID(row.ProtocolObjectID, row.ID), meta); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: toProtocolAccessory(*row, meta)}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) SellAccessories(ctx context.Context, accountID int64, accessoryIDs []int64) (*InventoryResult[*protocol.BooleanResult], error) {
	var deletes []*protocol.DeletedDataObject
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		for _, id := range accessoryIDs {
			row, err := s.findAccessory(ctx, tx, userID, id)
			if err != nil {
				return err
			}
			if row.IsLocked {
				return ErrInventoryInvalid
			}
			if err := tx.WithContext(ctx).Delete(row).Error; err != nil {
				return err
			}
			deletes = append(deletes, &protocol.DeletedDataObject{
				TypeName: "Accessory",
				Id:       objIDOrID(row.ProtocolObjectID, row.ID),
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
		Deletes: deletes,
	}, nil
}

func (s *InventoryService) LevelUpAccessory(ctx context.Context, accountID, accessoryID int64, levelTo int32) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateAccessoryMeta(ctx, accountID, accessoryID, func(row *model.AccessoryInstance, _ map[string]any) error {
		if levelTo <= row.Level {
			return ErrInventoryInvalid
		}
		row.Level = levelTo
		return nil
	})
}

func (s *InventoryService) SetAccessoryAutoSell(ctx context.Context, accountID int64, rarityFlag int32) (*InventoryResult[*protocol.BooleanResult], error) {
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		return s.saveMeta(ctx, tx, userID, "accessory_auto_sell", "default", 0, map[string]any{
			"rarity_flag": rarityFlag,
		})
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

func (s *InventoryService) SwitchAccessoryLock(ctx context.Context, accountID, accessoryID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateAccessoryMeta(ctx, accountID, accessoryID, func(row *model.AccessoryInstance, _ map[string]any) error {
		row.IsLocked = !row.IsLocked
		return nil
	})
}

func (s *InventoryService) SetAccessoryFavorite(ctx context.Context, accountID, accessoryID int64, favorite bool) (*InventoryResult[*protocol.BooleanResult], error) {
	return s.updateAccessoryMeta(ctx, accountID, accessoryID, func(_ *model.AccessoryInstance, meta map[string]any) error {
		meta["is_favorite"] = favorite
		return nil
	})
}

func (s *InventoryService) IncreaseAcquirableAccessoryLimit(ctx context.Context, accountID int64, toPhase int32) (*InventoryResult[*protocol.BooleanResult], error) {
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		return s.saveMeta(ctx, tx, userID, "accessory_limit", "default", 0, map[string]any{
			"phase": toPhase,
		})
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

// --- Parties ---

func (s *InventoryService) ChangePartyName(ctx context.Context, accountID, partyID int64, name string) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		row, err := s.findParty(ctx, tx, userID, partyID)
		if err != nil {
			return err
		}
		row.Name = name
		row.UpdatedAt = s.nowMs()
		if err := tx.WithContext(ctx).Model(row).Updates(map[string]any{
			"name":       name,
			"updated_at": row.UpdatedAt,
			"revision":   gorm.Expr("revision + 1"),
		}).Error; err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.Party{
				Id:    objIDOrID(row.ProtocolObjectID, row.ID),
				Order: row.PartyIndex,
				Name:  row.Name,
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) EditParty(ctx context.Context, accountID, partyID int64, payload *protocol.EditPartyPayload) (*InventoryResult[*protocol.BooleanResult], error) {
	var updates []protocol.IDataObjectUnion
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		party, err := s.findParty(ctx, tx, userID, partyID)
		if err != nil {
			return err
		}
		now := s.nowMs()
		for i, slot := range payload.PartySlots {
			if slot == nil {
				continue
			}
			var ps model.PartySlot
			err := tx.WithContext(ctx).
				Where("party_id = ? AND (id = ? OR slot_index = ?)", party.ID, slot.UPartySlotId, i).
				First(&ps).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				ps = model.PartySlot{
					PartyID:   party.ID,
					SlotIndex: int32(i),
					UpdatedAt: now,
				}
				if slot.UCharacterId > 0 {
					cid := slot.UCharacterId
					ps.CharacterInstanceID = &cid
				}
				ps.PosterInstanceID = slot.UPosterId
				ps.AccessoryInstanceID = slot.UAccessoryId
				if err := tx.WithContext(ctx).Create(&ps).Error; err != nil {
					return err
				}
			} else if err != nil {
				return err
			} else {
				var cid *int64
				if slot.UCharacterId > 0 {
					v := slot.UCharacterId
					cid = &v
				}
				if err := tx.WithContext(ctx).Model(&ps).Updates(map[string]any{
					"character_instance_id": cid,
					"poster_instance_id":    slot.UPosterId,
					"accessory_instance_id": slot.UAccessoryId,
					"updated_at":            now,
				}).Error; err != nil {
					return err
				}
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.PartySlot{
				Id:                      ps.ID,
				PartyId:                 objIDOrID(party.ProtocolObjectID, party.ID),
				Position:                ps.SlotIndex + 1,
				CharacterId:             slot.UCharacterId,
				PosterId:                slot.UPosterId,
				AccessoryId:             slot.UAccessoryId,
				BonusAbilityEnableFlags: slot.BonusAbilityEnableFlags,
			}})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
		Updates: updates,
	}, nil
}

func (s *InventoryService) CopyParty(ctx context.Context, accountID int64, srcOrder, destOrder int32) (*InventoryResult[*protocol.BooleanResult], error) {
	var updates []protocol.IDataObjectUnion
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		var src, dst model.Party
		if err := tx.WithContext(ctx).Where("user_id = ? AND party_index = ?", userID, srcOrder).First(&src).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInventoryNotFound
			}
			return err
		}
		if err := tx.WithContext(ctx).Where("user_id = ? AND party_index = ?", userID, destOrder).First(&dst).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInventoryNotFound
			}
			return err
		}
		var srcSlots []model.PartySlot
		if err := tx.WithContext(ctx).Where("party_id = ?", src.ID).Find(&srcSlots).Error; err != nil {
			return err
		}
		now := s.nowMs()
		if err := tx.WithContext(ctx).Where("party_id = ?", dst.ID).Delete(&model.PartySlot{}).Error; err != nil {
			return err
		}
		for _, sl := range srcSlots {
			copySlot := model.PartySlot{
				PartyID:             dst.ID,
				SlotIndex:           sl.SlotIndex,
				CharacterInstanceID: sl.CharacterInstanceID,
				PosterInstanceID:    sl.PosterInstanceID,
				AccessoryInstanceID: sl.AccessoryInstanceID,
				CostumeMasterID:     sl.CostumeMasterID,
				UpdatedAt:           now,
			}
			if err := tx.WithContext(ctx).Create(&copySlot).Error; err != nil {
				return err
			}
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Party{
			Id:    objIDOrID(dst.ProtocolObjectID, dst.ID),
			Order: dst.PartyIndex,
			Name:  dst.Name,
		}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
		Updates: updates,
	}, nil
}

func (s *InventoryService) EditPartyPosition(ctx context.Context, accountID, partyID int64, slots []*protocol.EditPositionSlotPayload) (*InventoryResult[*protocol.BooleanResult], error) {
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		party, err := s.findParty(ctx, tx, userID, partyID)
		if err != nil {
			return err
		}
		now := s.nowMs()
		for _, sl := range slots {
			if sl == nil {
				continue
			}
			if err := tx.WithContext(ctx).Model(&model.PartySlot{}).
				Where("party_id = ? AND id = ?", party.ID, sl.UPartySlotId).
				Updates(map[string]any{"slot_index": sl.Position - 1, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

func (s *InventoryService) SetPartyLeader(ctx context.Context, accountID, partyID int64, leaderPosition int32) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		party, err := s.findParty(ctx, tx, userID, partyID)
		if err != nil {
			return err
		}
		if err := s.saveMeta(ctx, tx, userID, "party_meta", int64Key(party.ID), objIDOrID(party.ProtocolObjectID, party.ID), map[string]any{
			"leader_position": leaderPosition,
		}); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.Party{
				Id:             objIDOrID(party.ProtocolObjectID, party.ID),
				Order:          party.PartyIndex,
				Name:           party.Name,
				LeaderPosition: leaderPosition,
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) SetMultiParty(ctx context.Context, accountID, partyID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if _, err := s.findParty(ctx, tx, userID, partyID); err != nil {
			return err
		}
		return s.saveMeta(ctx, tx, userID, "multi_party", "default", partyID, map[string]any{
			"party_id": partyID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

func (s *InventoryService) SaveTripleCastMeta(ctx context.Context, accountID int64, partyOrder int32, field string, value any) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		key := int64Key(int64(partyOrder))
		meta, err := s.loadMeta(ctx, tx, userID, "triple_cast_party", key)
		if err != nil {
			return err
		}
		meta[field] = value
		if err := s.saveMeta(ctx, tx, userID, "triple_cast_party", key, int64(partyOrder+1), meta); err != nil {
			return err
		}
		name, _ := meta["name"].(string)
		leaderPos := int32(1)
		if v, ok := meta["leader_position"].(float64); ok {
			leaderPos = int32(v)
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.TripleCastParty{
				Id:             int64(partyOrder + 1),
				Order:          partyOrder,
				Name:           name,
				LeaderPosition: leaderPos,
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Lessons ---

func (s *InventoryService) FinishLesson(ctx context.Context, accountID int64, payload *protocol.FinishLessonPayload) (*InventoryResult[*protocol.LessonResult], error) {
	_ = ctx
	_ = accountID
	score := int64(0)
	if payload != nil {
		score = payload.Score
	}
	return &InventoryResult[*protocol.LessonResult]{
		Payload: &protocol.LessonResult{
			HighScoreAfter:   score,
			HighScoreRewards: []*protocol.ReceivedThing{},
			StarPointResult:  &protocol.StarPointResult{ReceivedReward: []*protocol.ReceivedThing{}},
		},
	}, nil
}

func (s *InventoryService) SaveLessonParty(ctx context.Context, accountID, baseMasterID int64, field string, value any) (*InventoryResult[*protocol.BooleanResult], error) {
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		key := int64Key(baseMasterID)
		meta, err := s.loadMeta(ctx, tx, userID, "lesson_party", key)
		if err != nil {
			return err
		}
		meta[field] = value
		return s.saveMeta(ctx, tx, userID, "lesson_party", key, baseMasterID, meta)
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

// --- Items ---

func (s *InventoryService) UseBuffItem(ctx context.Context, accountID, itemMasterID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		item, err := s.consumeItem(ctx, tx, userID, itemMasterID, 1)
		if err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: item}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) UseStaminaRecoveryItems(ctx context.Context, accountID int64, items []*protocol.UseStaminaRecoveryItem) (*InventoryResult[*protocol.BooleanResult], error) {
	var updates []protocol.IDataObjectUnion
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		var restored int32
		for _, it := range items {
			if it == nil || it.ItemMasterId <= 0 || it.Quantity <= 0 {
				return ErrInventoryInvalid
			}
			item, err := s.consumeItem(ctx, tx, userID, it.ItemMasterId, int64(it.Quantity))
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: item})
			restored += it.Quantity * 10
		}
		if err := tx.WithContext(ctx).Model(&model.UserProfile{}).
			Where("user_id = ?", userID).
			Updates(map[string]any{
				"current_stamina": gorm.Expr("current_stamina + ?", restored),
				"updated_at":      s.nowMs(),
				"revision":        gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
		Updates: updates,
	}, nil
}

func (s *InventoryService) ExchangeCharacterPiece(ctx context.Context, accountID int64, itemMasterIDs []int64) (*InventoryResult[*protocol.ReceivedThing], error) {
	if len(itemMasterIDs) == 0 {
		return nil, ErrInventoryInvalid
	}
	const rewardItemMasterID int64 = 1001
	var updates []protocol.IDataObjectUnion
	var total int32
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		for _, id := range itemMasterIDs {
			if id <= 0 {
				return ErrInventoryInvalid
			}
			var stack model.AssetItemStack
			err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("user_id = ? AND item_master_id = ?", userID, id).First(&stack).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || stack.Quantity <= 0 {
				continue
			}
			if err != nil {
				return err
			}
			consumed := stack.Quantity
			item, err := s.consumeItem(ctx, tx, userID, id, consumed)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: item})
			total += int32(consumed)
		}
		if total > 0 {
			rewardItem, err := s.grantItem(ctx, tx, userID, rewardItemMasterID, int64(total))
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: rewardItem})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	rid := rewardItemMasterID
	return &InventoryResult[*protocol.ReceivedThing]{
		Payload: &protocol.ReceivedThing{
			Type:     protocol.ThingTypes_Item,
			Id:       &rid,
			Quantity: total,
		},
		Updates: updates,
	}, nil
}

// --- Possessions ---

func (s *InventoryService) SetCostumeFavorite(ctx context.Context, accountID, costumeMasterID, baseMasterID int64, favorite bool) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		key := int64Key(baseMasterID)
		meta, err := s.loadMeta(ctx, tx, userID, "favorite_costumes", key)
		if err != nil {
			return err
		}
		ids := extractInt64Slice(meta["ids"])
		ids = toggleInt64(ids, costumeMasterID, favorite)
		meta["ids"] = ids
		if err := s.saveMeta(ctx, tx, userID, "favorite_costumes", key, baseMasterID, meta); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.FavoriteCostume{
				Id:                       baseMasterID,
				CharacterBaseMasterId:    baseMasterID,
				FavoriteCostumeMasterIds: ids,
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) UpdateFavoriteStamp(ctx context.Context, accountID, stampID int64, add bool) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		meta, err := s.loadMeta(ctx, tx, userID, "favorite_stamps", "default")
		if err != nil {
			return err
		}
		ids := extractInt64Slice(meta["favorite_ids"])
		ids = toggleInt64(ids, stampID, add)
		meta["favorite_ids"] = ids
		if err := s.saveMeta(ctx, tx, userID, "favorite_stamps", "default", userID, meta); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.Stamp{
				Id:                     userID,
				FavoriteStampMasterIds: ids,
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *InventoryService) SortFavoriteStamps(ctx context.Context, accountID int64, stampMasterIDs []int64) (*InventoryResult[*protocol.BooleanResult], error) {
	var out InventoryResult[*protocol.BooleanResult]
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		meta := map[string]any{"favorite_ids": stampMasterIDs}
		if err := s.saveMeta(ctx, tx, userID, "favorite_stamps", "default", userID, meta); err != nil {
			return err
		}
		out = InventoryResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.Stamp{
				Id:                     userID,
				FavoriteStampMasterIds: stampMasterIDs,
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Inboxes ---

func (s *InventoryService) CheckInboxPackages(ctx context.Context, accountID int64) (*InventoryResult[*protocol.BooleanResult], error) {
	_ = ctx
	_ = accountID
	return &InventoryResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

func (s *InventoryService) ReceiveInboxes(ctx context.Context, accountID int64, inboxIDs []int64) (*InventoryResult[*protocol.InboxReceiveResult], error) {
	var received []*protocol.ReceivedThing
	var updates []protocol.IDataObjectUnion
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		userID, err := s.resolveUserID(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if len(inboxIDs) == 0 {
			return nil
		}
		now := s.nowMs()
		nowT := s.nowTime()
		var mails []model.MailMessage
		if err := tx.WithContext(ctx).
			Where("user_id = ? AND id IN ? AND is_received = ?", userID, inboxIDs, false).
			Find(&mails).Error; err != nil {
			return err
		}
		for _, m := range mails {
			if err := tx.WithContext(ctx).Model(&m).Updates(map[string]any{
				"is_received": true,
				"received_at": now,
			}).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Inbox{
				Id:          m.ID,
				HasReceived: true,
				Title:       m.Title,
				Description: m.Body,
				SentAt:      time.UnixMilli(m.CreatedAt).UTC(),
				ReceivedAt:  &nowT,
			}})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &InventoryResult[*protocol.InboxReceiveResult]{
		Payload: &protocol.InboxReceiveResult{
			ReceivedThings:      received,
			HasNotReceiveThings: false,
		},
		Updates: updates,
	}, nil
}

func extractInt64Slice(v any) []int64 {
	raw, ok := v.([]any)
	if !ok {
		if typed, ok2 := v.([]int64); ok2 {
			out := make([]int64, len(typed))
			copy(out, typed)
			return out
		}
		return nil
	}
	out := make([]int64, 0, len(raw))
	for _, elem := range raw {
		switch x := elem.(type) {
		case float64:
			out = append(out, int64(x))
		case int64:
			out = append(out, x)
		}
	}
	return out
}

func toggleInt64(ids []int64, target int64, add bool) []int64 {
	found := false
	out := make([]int64, 0, len(ids)+1)
	for _, id := range ids {
		if id == target {
			found = true
			if !add {
				continue
			}
		}
		out = append(out, id)
	}
	if add && !found {
		out = append(out, target)
	}
	return out
}
