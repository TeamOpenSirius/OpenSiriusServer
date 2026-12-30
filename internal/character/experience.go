package character

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Experience Item Calculation ///////////////////

type experienceItemUse struct {
	ItemMasterID         int64
	Quantity             int64
	AcquirableExperience int64
	Bonus                float64
}

type experienceResult struct {
	BeforeLevel     int32
	AfterLevel      int32
	AfterExperience int64
	FinalBonus      float64
}

func experienceScalar(rarity protocol.CharacterRarities) (int64, int64, error) {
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
		return 0, 0, reject(400, "unknown_character_rarity")
	}
}

func resolveLevelRows(
	md *protocol.MasterDatabase,
	nowMs int64,
	numerator, denominator int64,
) (map[int32]int64, int32, error) {
	if md == nil || md.CharacterLevelMaster == nil {
		return nil, 0, reject(400, "level_master_missing")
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
				return nil, 0, reject(400, "quantity_overflow")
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
		return nil, 0, reject(400, "level_master_missing")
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

func calculateExperience(
	currentLevel int32,
	currentExperience int64,
	items []experienceItemUse,
	levelCap int32,
	levels map[int32]int64,
	initialBonus float64,
) (experienceResult, error) {
	if currentLevel <= 0 || currentExperience < 0 {
		return experienceResult{}, reject(400, "invalid_character_progress")
	}
	if levelCap < currentLevel {
		return experienceResult{}, reject(400, "invalid_level_cap")
	}
	ordered := append([]experienceItemUse{}, items...)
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
				return experienceResult{}, reject(400, "quantity_overflow")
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
			return experienceResult{}, reject(400, "level_master_missing")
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
	return experienceResult{
		BeforeLevel:     currentLevel,
		AfterLevel:      level,
		AfterExperience: experience,
		FinalBonus:      bonus,
	}, nil
}

func mergeExperiencePayloads(payloads []*protocol.UseExperienceItemsPayload) ([]experienceItemUse, error) {
	if len(payloads) == 0 {
		return nil, reject(400, "empty_payload")
	}
	byID := map[int64]int64{}
	for _, payload := range payloads {
		if payload == nil {
			return nil, reject(400, "invalid_payload")
		}
		quantity := int64(payload.Quantity)
		if quantity > 0 && byID[payload.ItemMasterId] > math.MaxInt64-quantity {
			return nil, reject(400, "quantity_overflow")
		}
		if quantity < 0 && byID[payload.ItemMasterId] < math.MinInt64-quantity {
			return nil, reject(400, "quantity_overflow")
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
	out := make([]experienceItemUse, 0, len(ids))
	for _, id := range ids {
		out = append(out, experienceItemUse{ItemMasterID: id, Quantity: byID[id]})
	}
	return out, nil
}

func (s *Service) resolveExperienceMasters(md *protocol.MasterDatabase) map[int64]*protocol.CharacterExperienceItemMaster {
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

/////////////////// Experience State and Single Character Level Up ///////////////////

func (s *Service) readPlayerRankLimit(ctx context.Context, tx *gorm.DB, userID int64) (int32, error) {
	var row struct {
		PlayerRankLimit int32 `gorm:"column:player_rank_limit"`
	}
	err := tx.WithContext(ctx).Table("user_profiles").
		Select("player_rank_limit").
		Where("user_id = ?", userID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, reject(400, "user_profile_not_found")
	}
	if err != nil {
		return 0, err
	}
	return row.PlayerRankLimit, nil
}

func (s *Service) readExperienceBonus(ctx context.Context, tx *gorm.DB, userID, nowMs int64) (float64, error) {
	var value float64
	if err := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(MAX(value), 0) FROM user_bonuses
		WHERE user_id = ? AND bonus_type = 1 AND (expires_at IS NULL OR expires_at > ?)
	`, userID, nowMs).Scan(&value).Error; err != nil {
		return 0, err
	}
	return value, nil
}

func (s *Service) updateCharacterFields(
	ctx context.Context,
	tx *gorm.DB,
	row *characterRow,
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

func (s *Service) persistBonus(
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

// AddCharacterExperience executes the AddCharacterExperience flow.
func (s *Service) AddCharacterExperience(
	ctx context.Context,
	accountID, characterID int64,
	payloads []*protocol.UseExperienceItemsPayload,
) (*Result[*protocol.BooleanResult], error) {
	return s.AddCharacterExperienceWithOperation(ctx, accountID, characterID, payloads, "")
}

// AddCharacterExperienceWithOperation executes the AddCharacterExperienceWithOperation flow.
func (s *Service) AddCharacterExperienceWithOperation(
	ctx context.Context,
	accountID, characterID int64,
	payloads []*protocol.UseExperienceItemsPayload,
	operationID string,
) (*Result[*protocol.BooleanResult], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	requested, err := mergeExperiencePayloads(payloads)
	if err != nil {
		return nil, err
	}
	requestHash := characterExperienceHash(characterID, requested)
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		replay, found, err := readExperienceReplay(
			ctx, tx, "character_experience_operations", accountID, operationID, requestHash,
		)
		if err != nil {
			return err
		}
		if found {
			out = Result[*protocol.BooleanResult]{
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
		master, ok := characterMaster(md, character.CharacterMasterID)
		if !ok {
			return reject(400, "character_master_missing")
		}
		experienceMasters := s.resolveExperienceMasters(md)
		uses := make([]experienceItemUse, 0, len(requested))
		for _, item := range requested {
			master, ok := experienceMasters[item.ItemMasterID]
			if !ok {
				return reject(400, "unsupported_exp_item")
			}
			uses = append(uses, experienceItemUse{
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
				return reject(400, "insufficient_stock")
			}
		}
		numerator, denominator, err := experienceScalar(master.Rarity)
		if err != nil {
			return err
		}
		levels, maxLevel, err := resolveLevelRows(md, nowMs, numerator, denominator)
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
			return reject(400, "level_cap")
		}
		bonus, err := s.readExperienceBonus(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		calculation, err := calculateExperience(
			character.Level, character.Experience, uses, levelCap, levels, bonus,
		)
		if err != nil {
			return err
		}
		required := map[int64]int64{}
		for _, item := range uses {
			required[item.ItemMasterID] += item.Quantity
		}
		itemUpdates, err := s.ConsumeItemStacks(ctx, tx, accountID, required, nowMs, "insufficient_stock")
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
		missionUpdates, err := s.ReconcileMissions(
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
		snapshot := replaySnapshot{Updates: updates}
		if calculation.BeforeLevel != calculation.AfterLevel {
			snapshot.HasEffect = true
			snapshot.BeforeLevel = uint16(calculation.BeforeLevel)
			snapshot.AfterLevel = uint16(calculation.AfterLevel)
		}
		if err := storeReplay(
			ctx, tx, "character_experience_operations", accountID, operationID,
			characterID, requestHash, snapshot, nowMs,
		); err != nil {
			return err
		}
		out = Result[*protocol.BooleanResult]{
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
