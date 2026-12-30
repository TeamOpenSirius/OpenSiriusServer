package character

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Experience Replay Persistence ///////////////////

type replaySnapshot struct {
	Updates     []protocol.IDataObjectUnion
	HasEffect   bool
	BeforeLevel uint16
	AfterLevel  uint16
}

func characterExperienceHash(characterID int64, items []experienceItemUse) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, fmt.Sprintf("%d:%d", item.ItemMasterID, item.Quantity))
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s", characterID, strings.Join(parts, ","))))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func bulkRequestHash(payloads []*protocol.BulkLevelUpPayload) string {
	parts := make([]string, 0, len(payloads))
	for _, payload := range payloads {
		parts = append(parts, fmt.Sprintf("%d:%d", payload.CharacterId, payload.Order))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func readExperienceReplay(
	ctx context.Context,
	tx *gorm.DB,
	table string,
	accountID int64,
	operationID, hash string,
) (*replaySnapshot, bool, error) {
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
		return nil, false, reject(409, "request_conflict")
	}
	var snapshot replaySnapshot
	if err := msgpack.Unmarshal(row.ResponseSnapshot, &snapshot); err != nil {
		return nil, false, err
	}
	return &snapshot, true, nil
}

func storeReplay(
	ctx context.Context,
	tx *gorm.DB,
	table string,
	accountID int64,
	operationID string,
	characterID int64,
	hash string,
	snapshot replaySnapshot,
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

/////////////////// Bulk Character Level Up ///////////////////

// BulkLevelUpCharacters executes the BulkLevelUpCharacters flow.
func (s *Service) BulkLevelUpCharacters(
	ctx context.Context,
	accountID int64,
	payloads []*protocol.BulkLevelUpPayload,
) (*Result[*protocol.BooleanResult], error) {
	return s.BulkLevelUpCharactersWithOperation(ctx, accountID, payloads, "")
}

// BulkLevelUpCharactersWithOperation executes the BulkLevelUpCharactersWithOperation flow.
func (s *Service) BulkLevelUpCharactersWithOperation(
	ctx context.Context,
	accountID int64,
	payloads []*protocol.BulkLevelUpPayload,
	operationID string,
) (*Result[*protocol.BooleanResult], error) {
	if len(payloads) == 0 {
		return nil, reject(400, "invalid_payload")
	}
	ordered := append([]*protocol.BulkLevelUpPayload{}, payloads...)
	seenIDs := map[int64]struct{}{}
	for _, payload := range ordered {
		if payload == nil || payload.CharacterId <= 0 || payload.Order < 0 {
			return nil, reject(400, "invalid_payload")
		}
		if _, exists := seenIDs[payload.CharacterId]; exists {
			return nil, reject(400, "invalid_payload")
		}
		seenIDs[payload.CharacterId] = struct{}{}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Order == ordered[j].Order {
			return ordered[i].CharacterId < ordered[j].CharacterId
		}
		return ordered[i].Order < ordered[j].Order
	})
	requestHash := bulkRequestHash(ordered)
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		replay, found, err := readExperienceReplay(
			ctx, tx, "character_bulk_level_up_operations", accountID, operationID, requestHash,
		)
		if err != nil {
			return err
		}
		if found {
			out = Result[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: replay.Updates,
			}
			return nil
		}
		characters := make([]characterRow, 0, len(ordered))
		byID := map[int64]*characterRow{}
		for _, payload := range ordered {
			character, err := s.findCharacterByProtocolID(ctx, tx, accountID, payload.CharacterId, true)
			if err != nil {
				if errors.Is(err, errInventoryNotFound) {
					return reject(404, "character_not_found")
				}
				var rejected *domainError
				if errors.As(err, &rejected) && rejected.status == 404 {
					return reject(404, "character_not_found")
				}
				return err
			}
			characters = append(characters, *character)
			byID[character.ProtocolObjectID] = &characters[len(characters)-1]
		}
		masterSeen := map[int64]struct{}{}
		for i := range characters {
			if _, exists := masterSeen[characters[i].CharacterMasterID]; exists {
				return reject(500, "duplicate_character_master")
			}
			masterSeen[characters[i].CharacterMasterID] = struct{}{}
		}
		rankLimit, err := s.readPlayerRankLimit(ctx, tx, accountID)
		if err != nil {
			return err
		}
		type bulkState struct {
			Character *characterRow
			Order     int32
			LevelCap  int32
			Levels    map[int32]int64
		}
		states := make([]bulkState, 0, len(ordered))
		for _, payload := range ordered {
			character := byID[payload.CharacterId]
			master, ok := characterMaster(md, character.CharacterMasterID)
			if !ok {
				return reject(500, "character_master_missing")
			}
			numerator, denominator, err := experienceScalar(master.Rarity)
			if err != nil {
				return err
			}
			levels, maxLevel, err := resolveLevelRows(md, nowMs, numerator, denominator)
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
		var stockRows []itemStackRow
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
			Item      experienceItemUse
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
				Item: experienceItemUse{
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
				unit := experienceItemUse{
					ItemMasterID:         item.Item.ItemMasterID,
					Quantity:             1,
					AcquirableExperience: item.Item.AcquirableExperience,
					Bonus:                item.Item.Bonus,
				}
				calc, err := calculateExperience(
					selected.Character.Level, selected.Character.Experience,
					[]experienceItemUse{unit}, selected.LevelCap, selected.Levels, bonus,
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
			stock, err := s.ReadItemStock(ctx, tx, accountID, id)
			if err != nil {
				return err
			}
			if stock < required[id] {
				return reject(409, "inventory_conflict")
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
		missionUpdates, err := s.ReconcileMissions(ctx, tx, accountID, baseIDs, nowMs)
		if err != nil {
			return err
		}
		updates := make([]protocol.IDataObjectUnion, 0,
			len(itemUpdates)+len(characterUpdates)+1+len(missionUpdates))
		updates = append(updates, itemUpdates...)
		updates = append(updates, characterUpdates...)
		updates = append(updates, protocol.IDataObjectUnion{Value: bonusUpdate})
		updates = append(updates, missionUpdates...)
		if err := storeReplay(
			ctx, tx, "character_bulk_level_up_operations", accountID, operationID,
			0, requestHash, replaySnapshot{Updates: updates}, nowMs,
		); err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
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
