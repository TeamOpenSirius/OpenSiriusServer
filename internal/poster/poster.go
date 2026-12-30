package poster

import (
	"context"
	"errors"
	"math"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/character"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Poster Queries and Master Rules ///////////////////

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

func posterInitialLevelLimit(rarity protocol.PossessionRarities) (int32, error) {
	switch rarity {
	case protocol.PossessionRarities_R:
		return 2, nil
	case protocol.PossessionRarities_SR:
		return 4, nil
	case protocol.PossessionRarities_SSR:
		return 6, nil
	default:
		return 0, reject(400, "poster_rarity_invalid")
	}
}

func posterPhaseBonus(phase int32) (int32, error) {
	if phase < 0 {
		return 0, reject(400, "breakthrough_phase_invalid")
	}
	if phase < 5 {
		return phase, nil
	}
	return phase*2 - 4, nil
}

/////////////////// Poster Level Up ///////////////////

func mergeItemCosts(costs map[int64]int64, itemID, quantity int64) error {
	if itemID <= 0 || quantity <= 0 {
		return reject(500, "item_cost_invalid")
	}
	if costs[itemID] > math.MaxInt64-quantity {
		return reject(500, "item_cost_overflow")
	}
	costs[itemID] += quantity
	return nil
}

func mergeObjectUpdates(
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

func (s *Service) unlockCostume(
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
	costumeID, err := character.AllocateProtocolObjectID(ctx, tx)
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

// LevelUpPoster executes the LevelUpPoster domain flow.
func (s *Service) LevelUpPoster(
	ctx context.Context,
	accountID, posterID int64,
	levelTo int32,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 || levelTo <= 0 {
		return nil, reject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if levelTo < poster.Level {
			return reject(400, "downgrade_not_allowed")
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
			return reject(404, "user_profile_not_found")
		}
		if levelTo > playerRankLimit {
			return reject(400, "player_rank_limit")
		}
		if md.PosterMaster == nil {
			return reject(500, "poster_master_not_found")
		}
		posterMaster, ok := md.PosterMaster.Find(poster.PosterMasterID)
		if !ok {
			return reject(500, "poster_master_not_found")
		}
		initialLimit, err := posterInitialLevelLimit(posterMaster.Rarity)
		if err != nil {
			return err
		}
		phaseBonus, err := posterPhaseBonus(poster.BreakthroughPhase)
		if err != nil {
			return err
		}
		levelLimit := initialLimit + phaseBonus
		if levelTo > levelLimit {
			return reject(400, "level_limit")
		}
		if posterMaster.LevelPatternGroupMasterId <= 0 || md.PosterLevelPatternGroupMaster == nil {
			return reject(500, "poster_level_pattern_group_missing")
		}
		group, ok := md.PosterLevelPatternGroupMaster.Find(posterMaster.LevelPatternGroupMasterId)
		if !ok {
			return reject(500, "poster_level_pattern_group_missing")
		}
		if poster.Level == levelTo {
			out = Result[*protocol.BooleanResult]{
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
					return reject(500, "poster_level_pattern_invalid")
				}
				if err := mergeItemCosts(
					required, pattern.ItemMasterId, int64(pattern.Quantity),
				); err != nil {
					return err
				}
			}
			if !found {
				return reject(500, "poster_level_pattern_missing")
			}
		}
		itemUpdates, err := s.chars.ConsumeItemStacks(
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
		missionUpdates, _, err := s.reconcileMissionProgress(
			ctx, tx, accountID, map[int64]int64{1300: totalPosterLevel}, nowMs,
		)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
		updates = append(updates, itemUpdates...)
		updates = append(updates, missionUpdates...)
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

/////////////////// Poster Breakthrough ///////////////////

// BreakthroughPoster executes the BreakthroughPoster domain flow.
func (s *Service) BreakthroughPoster(
	ctx context.Context,
	accountID, posterID int64,
	phaseTo int32,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 || phaseTo <= 0 {
		return nil, reject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	now := s.nowTime()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if poster.BreakthroughPhase < 0 {
			return reject(400, "invalid_current_phase")
		}
		if phaseTo < poster.BreakthroughPhase {
			return reject(400, "downgrade_not_allowed")
		}
		if phaseTo == poster.BreakthroughPhase {
			updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
			costumeUpdates, err := s.unlockPosterCostumes(
				ctx, tx, md, accountID, poster.PosterMasterID, phaseTo, nowMs,
			)
			if err != nil {
				return err
			}
			updates = mergeObjectUpdates(updates, costumeUpdates)
			out = Result[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}
		if md.PosterMaster == nil {
			return reject(404, "poster_master_not_found")
		}
		posterMaster, ok := md.PosterMaster.Find(poster.PosterMasterID)
		if !ok {
			return reject(404, "poster_master_not_found")
		}
		if posterMaster.IsRestrictItemBreakThrough {
			return reject(400, "breakthrough_restricted")
		}
		maxPhase := int32(4)
		if posterMaster.PosterBreakthroughMaxPhase != nil {
			maxPhase = *posterMaster.PosterBreakthroughMaxPhase
		}
		if maxPhase <= 0 {
			return reject(500, "poster_master_invalid")
		}
		if posterMaster.PosterBreakthroughMaxPhase != nil &&
			posterMaster.PosterBreakthroughMaxPhaseReleaseDate != nil &&
			!posterMaster.PosterBreakthroughMaxPhaseReleaseDate.IsZero() &&
			now.Before(*posterMaster.PosterBreakthroughMaxPhaseReleaseDate) {
			maxPhase--
		}
		if phaseTo > maxPhase {
			return reject(400, "phase_limit_exceeded")
		}
		if posterMaster.ReleaseItemGroupId <= 0 || md.PosterReleaseItemGroupMaster == nil {
			return reject(400, "release_item_group_missing")
		}
		group, ok := md.PosterReleaseItemGroupMaster.Find(posterMaster.ReleaseItemGroupId)
		if !ok {
			return reject(400, "release_item_group_missing")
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
					return reject(400, "release_item_invalid")
				}
				if _, ok := validItems[row.ItemMasterId]; !ok {
					return reject(400, "release_item_invalid")
				}
				if err := mergeItemCosts(
					requirements, row.ItemMasterId, int64(row.RequiredQuantity),
				); err != nil {
					return err
				}
			}
			if !found {
				return reject(400, "release_item_phase_missing")
			}
			stepIndex++
		}
		nextItemConsumeCount := poster.ItemConsumeBreakthroughCount
		if group.ItemConsumeApplyFlag {
			nextItemConsumeCount += phaseTo - poster.BreakthroughPhase
		}
		itemUpdates, err := s.chars.ConsumeItemStacks(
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
		updates = mergeObjectUpdates(updates, itemUpdates)

		rewardCosts := map[int64]int64{}
		for _, costume := range posterMaster.Costumes {
			if costume == nil || costume.Phase <= previousPhase || costume.Phase > phaseTo ||
				costume.ItemMasterId == nil || *costume.ItemMasterId <= 0 || costume.Quantity <= 0 {
				continue
			}
			if err := mergeItemCosts(
				rewardCosts, *costume.ItemMasterId, int64(costume.Quantity),
			); err != nil {
				return err
			}
		}
		if len(rewardCosts) > 0 {
			grants := make([]character.ThingGrant, 0, len(rewardCosts))
			ids := make([]int64, 0, len(rewardCosts))
			for id := range rewardCosts {
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			for _, id := range ids {
				grants = append(grants, character.ThingGrant{
					Type: protocol.ThingTypes_Item, MasterID: id, Quantity: rewardCosts[id],
				})
			}
			grantUpdates, _, err := s.chars.GrantThings(ctx, tx, accountID, md, grants, nowMs)
			if err != nil {
				return err
			}
			updates = mergeObjectUpdates(updates, grantUpdates)
		}
		costumeUpdates, err := s.unlockPosterCostumes(
			ctx, tx, md, accountID, poster.PosterMasterID, phaseTo, nowMs,
		)
		if err != nil {
			return err
		}
		updates = mergeObjectUpdates(updates, costumeUpdates)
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

func (s *Service) unlockPosterCostumes(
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
