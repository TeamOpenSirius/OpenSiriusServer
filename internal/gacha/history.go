package gacha

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Pickup Selection State ///////////////////

// GetGachaSelectedThings loads persisted selected pickup IDs for a gacha banner.
func (s *Service) GetGachaSelectedThings(
	ctx context.Context,
	userID, gachaMasterID int64,
) (*protocol.GachaSelectedThingsResult, error) {
	md := s.MasterData.Current()
	master, config, err := gachaRequirePickupSelection(md, gachaMasterID)
	if err != nil {
		return nil, err
	}
	available, err := s.gachaMasterAvailable(ctx, userID, md, master, s.nowUTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	if !available {
		return nil, &GachaRejectedError{Reason: "gacha_not_available", StatusCode: 400}
	}
	_ = config
	raw, err := s.gachaStateJSON(ctx, userID, gachaMasterID)
	if err != nil {
		return nil, err
	}
	ids := gachaSelectedThingIDs(raw)
	if len(ids) == 0 {
		legacy, err := s.readLegacySelectedThings(ctx, userID, gachaMasterID)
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
func (s *Service) SetGachaSelectedThings(
	ctx context.Context,
	userID, gachaMasterID int64,
	ids []int64,
) (*protocol.GachaSelectedThingsResult, error) {
	if ids == nil {
		return nil, &GachaRejectedError{Reason: "selected_things_missing", StatusCode: 400}
	}
	md := s.MasterData.Current()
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

	nowMs := s.nowUTC().UnixMilli()
	err = s.withTx(ctx, func(tx *gorm.DB) error {
		row, err := s.ensureGachaStateForUpdate(ctx, tx, userID, gachaMasterID, nowMs)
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
	return &protocol.GachaSelectedThingsResult{
		SelectedGachaThingIds: append([]int64(nil), ids...),
	}, nil
}

/////////////////// Draw History ///////////////////

// GetGachaHistories returns persisted gacha roll history for the user.
func (s *Service) GetGachaHistories(
	ctx context.Context,
	userID int64,
	cardType protocol.GachaCardTypes,
) ([]*protocol.GachaHistoryResult, error) {
	if cardType != protocol.GachaCardTypes_Character &&
		cardType != protocol.GachaCardTypes_Poster {
		return nil, &GachaRejectedError{Reason: "invalid_card_type", StatusCode: 400}
	}
	md := s.MasterData.Current()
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
	err := s.DB.WithContext(ctx).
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

/////////////////// State And Availability Queries ///////////////////

func (s *Service) gachaStateJSON(
	ctx context.Context,
	userID, masterID int64,
) (*string, error) {
	var row gachaStateRecord
	err := s.DB.WithContext(ctx).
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

func (s *Service) readLegacySelectedThings(
	ctx context.Context,
	userID, masterID int64,
) ([]int64, error) {
	var obj model.ProtocolDataObject
	err := s.DB.WithContext(ctx).
		Where(
			"user_id = ? AND object_type = ? AND object_key = ?",
			userID,
			"gacha_selected_things",
			strconv.FormatInt(masterID, 10),
		).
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

func (s *Service) currentGachaDrawCount(
	ctx context.Context,
	tx *gorm.DB,
	userID, masterID int64,
) (int64, error) {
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

// gachaMasterAvailable evaluates banner dates and unlock prerequisites.
func (s *Service) gachaMasterAvailable(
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
		if err := s.DB.WithContext(ctx).Raw(`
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
			count, err := s.gachaOverallRollCount(ctx, userID, detail.Id)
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
		raw, err := s.gachaStateJSON(ctx, userID, prerequisite.Id)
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
				(strings.EqualFold(text, "complete") ||
					strings.EqualFold(text, "completed")) {
				return true
			}
		}
	}
	return false
}

func (s *Service) gachaDailyRollCount(
	ctx context.Context,
	userID, detailID int64,
	periodKey string,
) (int64, error) {
	var row gachaDetailRollStateRecord
	err := s.DB.WithContext(ctx).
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

func (s *Service) gachaOverallRollCount(
	ctx context.Context,
	userID, detailID int64,
) (int64, error) {
	var row gachaDetailRollStateRecord
	err := s.DB.WithContext(ctx).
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

func (s *Service) gachaCurrentStepMasters(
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
			count, err := s.gachaOverallRollCount(ctx, userID, detail.Id)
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
