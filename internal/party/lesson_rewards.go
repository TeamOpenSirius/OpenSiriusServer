package party

import (
	"context"
	"math"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Lesson Reward Settlement ///////////////////

// settleLessonPoints applies score-derived star points and rank progression.
func (s *Service) settleLessonPoints(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID, score int64,
	nowMs int64,
	updates *[]protocol.IDataObjectUnion,
) (*protocol.StarPointResult, error) {
	rows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	if err != nil || len(rows) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, reject("lesson_character_not_found", 500)
	}
	beforeBase := readCharacterBaseFromRows(rows, baseMasterID)
	var lessonBonus float64
	_ = tx.WithContext(ctx).
		Raw(`SELECT COALESCE(MAX(value), 0) FROM user_bonuses WHERE user_id = ? AND bonus_type = 2`, accountID).
		Scan(&lessonBonus).Error
	buffBonus, err := s.activeBuffValue(
		ctx,
		tx,
		accountID,
		protocol.CampaignEffectTypes_StarPoint,
		nowMs,
	)
	if err != nil {
		return nil, err
	}
	lessonBonus += float64(buffBonus)

	rankBefore := beforeBase.StarRank
	if rankBefore < 0 {
		rankBefore = 0
	}
	var threshold int64
	md := s.masterDB()
	if md != nil && md.CharacterStarRankMaster != nil {
		if master, ok := md.CharacterStarRankMaster.Find(rankBefore); ok {
			threshold = master.NextRankPoint
		}
	}
	if threshold <= 0 {
		return nil, reject("lesson_star_rank_master_not_found", 500)
	}
	var acquired int32
	if score > 0 {
		value := math.Floor(
			float64(threshold) * 30.0 / 100.0 * 40.0 / 100.0 * (1.0 + lessonBonus/100.0),
		)
		if value < 1 {
			value = 1
		}
		acquired = int32(value)
	}

	point := beforeBase.TotalStarPoint + acquired
	newRank := rankBefore
	validRanks := map[int32]bool{}
	requirements := map[int32]int64{}
	if md != nil && md.CharacterStarRankMaster != nil {
		for _, master := range md.CharacterStarRankMaster.All() {
			if master.Rank >= 0 {
				validRanks[master.Rank] = true
				if master.NextRankPoint > 0 {
					requirements[master.Rank] = master.NextRankPoint
				}
			}
		}
	}
	for {
		requirement, ok := requirements[newRank]
		if !ok || int64(point) < requirement || !validRanks[newRank+1] {
			break
		}
		point -= int32(requirement)
		newRank++
	}
	if err := tx.WithContext(ctx).Exec(`
		UPDATE character_instances SET star_rank = ?, total_star_point = ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND character_base_master_id = ?`,
		newRank,
		point,
		nowMs,
		accountID,
		baseMasterID,
	).Error; err != nil {
		return nil, err
	}

	rankRewards := s.buildStarRankRewards(baseMasterID, rankBefore, newRank)
	receivedRewards := []*protocol.ReceivedThing{}
	if len(rankRewards) > 0 {
		grantResult, err := s.grantRewards(ctx, tx, accountID, rankRewards, nowMs)
		if err != nil {
			return nil, err
		}
		*updates = append(*updates, grantResult.updates...)
		receivedRewards = mergeReceivedThings(rankRewards)
	}

	afterRows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	if err != nil {
		return nil, err
	}
	*updates = append(
		*updates,
		protocol.IDataObjectUnion{Value: readCharacterBaseFromRows(afterRows, baseMasterID)},
	)
	return &protocol.StarPointResult{
		RankBefore:        rankBefore,
		RankAfter:         newRank,
		StarPointBefore:   beforeBase.TotalStarPoint,
		StarPointAfter:    point,
		StarPointAcquired: acquired,
		ReceivedReward:    receivedRewards,
	}, nil
}

// buildStarRankRewards builds the reward specs for newly crossed star ranks.
func (s *Service) buildStarRankRewards(
	baseMasterID int64,
	rankBefore, rankAfter int32,
) []thingGrantSpec {
	if rankAfter <= rankBefore {
		return nil
	}
	md := s.masterDB()
	if md == nil || md.StarRankRewardMaster == nil ||
		md.CharacterStarRankRewardGroupMaster == nil {
		return nil
	}
	type rankEntry struct {
		rank    int32
		groupID int64
	}
	var entries []rankEntry
	for _, row := range md.StarRankRewardMaster.All() {
		if row.CharacterBaseMasterId == baseMasterID &&
			row.Rank > rankBefore && row.Rank <= rankAfter &&
			row.CharacterStarRankRewardGroupMasterId > 0 {
			entries = append(entries, rankEntry{
				rank:    row.Rank,
				groupID: row.CharacterStarRankRewardGroupMasterId,
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rank < entries[j].rank })
	var out []thingGrantSpec
	for _, entry := range entries {
		group, ok := md.CharacterStarRankRewardGroupMaster.Find(entry.groupID)
		if !ok {
			continue
		}
		for _, reward := range group.Rewards {
			if reward != nil && reward.ThingQuantity > 0 {
				out = append(out, thingGrantSpec{
					Type:     reward.ThingType,
					MasterID: reward.ThingId,
					Quantity: int64(reward.ThingQuantity),
				})
			}
		}
	}
	return out
}

// mergeReceivedThings merges duplicate reward specs into ReceivedThing values.
func mergeReceivedThings(specs []thingGrantSpec) []*protocol.ReceivedThing {
	type key struct {
		thingType protocol.ThingTypes
		id        int64
	}
	totals := map[key]int64{}
	order := []key{}
	for _, spec := range specs {
		if spec.Quantity <= 0 {
			continue
		}
		itemKey := key{thingType: spec.Type, id: spec.MasterID}
		if _, ok := totals[itemKey]; !ok {
			order = append(order, itemKey)
		}
		totals[itemKey] += spec.Quantity
	}
	out := make([]*protocol.ReceivedThing, 0, len(order))
	for _, itemKey := range order {
		out = append(out, receivedThing(itemKey.thingType, itemKey.id, totals[itemKey]))
	}
	return out
}

// grantLessonHighScoreRewards grants crossed lesson score rewards.
func (s *Service) grantLessonHighScoreRewards(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID, rewardReceivedHighScore, highScoreAfter int64,
	nowMs int64,
	updates *[]protocol.IDataObjectUnion,
) (int64, []*protocol.ReceivedThing, error) {
	md := s.masterDB()
	if md == nil || md.CharacterLessonScoreRewardMaster == nil {
		return rewardReceivedHighScore, []*protocol.ReceivedThing{}, nil
	}
	type thresholdRow struct {
		id      int64
		score   int64
		groupID int64
	}
	var reached []thresholdRow
	for _, row := range md.CharacterLessonScoreRewardMaster.All() {
		if row.CharacterBaseMasterId == baseMasterID && row.RequiredScore > 0 &&
			row.RequiredScore > rewardReceivedHighScore &&
			row.RequiredScore <= highScoreAfter &&
			row.LessonScoreGroupMasterId > 0 {
			reached = append(reached, thresholdRow{
				id:      row.Id,
				score:   row.RequiredScore,
				groupID: row.LessonScoreGroupMasterId,
			})
		}
	}
	if len(reached) == 0 {
		return rewardReceivedHighScore, []*protocol.ReceivedThing{}, nil
	}
	sort.Slice(reached, func(i, j int) bool {
		if reached[i].score != reached[j].score {
			return reached[i].score < reached[j].score
		}
		return reached[i].id < reached[j].id
	})
	var specs []thingGrantSpec
	for _, threshold := range reached {
		if md.LessonScoreRewardGroupMaster == nil {
			return 0, nil, reject("lesson_score_reward_group_not_found", 500)
		}
		group, ok := md.LessonScoreRewardGroupMaster.Find(threshold.groupID)
		if !ok {
			return 0, nil, reject("lesson_score_reward_group_not_found", 500)
		}
		for _, reward := range group.Rewards {
			if reward == nil || reward.ThingQuantity <= 0 {
				return 0, nil, reject("invalid_lesson_score_reward", 500)
			}
			specs = append(specs, thingGrantSpec{
				Type:     reward.ThingType,
				MasterID: reward.ThingId,
				Quantity: int64(reward.ThingQuantity),
			})
		}
	}
	if len(specs) > 0 {
		grantResult, err := s.grantRewards(ctx, tx, accountID, specs, nowMs)
		if err != nil {
			return 0, nil, err
		}
		*updates = append(*updates, grantResult.updates...)
	}
	var jewelQuantity int64
	jewelAdded := false
	received := make([]*protocol.ReceivedThing, 0, len(specs))
	for _, spec := range specs {
		if spec.Type == protocol.ThingTypes_Jewel {
			jewelQuantity += spec.Quantity
			if jewelAdded {
				continue
			}
			jewelAdded = true
			received = append(
				received,
				receivedThing(spec.Type, spec.MasterID, jewelQuantity),
			)
			continue
		}
		received = append(
			received,
			receivedThing(spec.Type, spec.MasterID, spec.Quantity),
		)
	}
	return reached[len(reached)-1].score, received, nil
}

// buildLessonFinishUpdates builds canonical lesson finish projection updates.
func (s *Service) buildLessonFinishUpdates(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID int64,
	nowMs int64,
) ([]protocol.IDataObjectUnion, error) {
	rows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	if err != nil || len(rows) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, reject("lesson_character_not_found", 500)
	}
	lessonProtocol, _, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
	if err != nil {
		return nil, err
	}
	used, remaining, err := s.lessonAvailability(ctx, tx, accountID, nowMs)
	if err != nil {
		return nil, err
	}
	var publicUserID int64
	if err := tx.WithContext(ctx).
		Raw(`SELECT public_user_id FROM auth_accounts WHERE id = ?`, accountID).
		Scan(&publicUserID).Error; err != nil {
		return nil, err
	}
	limits := map[int32]int32{}
	var limitRows []struct {
		LimitType    int32 `gorm:"column:limit_type"`
		CurrentValue int64 `gorm:"column:current_value"`
	}
	_ = tx.WithContext(ctx).Raw(`SELECT limit_type, SUM(current_value) AS current_value FROM user_limits
		WHERE user_id = ? AND period_key IN (?, ?) AND limit_type IN (1, 3)
		GROUP BY limit_type`,
		accountID,
		gameDayPeriodKey(nowMs),
		gameDayDateKey(nowMs),
	).Scan(&limitRows).Error
	for _, limitRow := range limitRows {
		limits[limitRow.LimitType] += int32(limitRow.CurrentValue)
	}
	refreshedAt := time.UnixMilli(nowMs).In(core.JST)
	return []protocol.IDataObjectUnion{
		{Value: readCharacterBaseFromRows(rows, baseMasterID)},
		{Value: lessonProtocol},
		{Value: &protocol.DailyLimit{
			Id:                            publicUserID,
			AutoPlayTimes:                 limits[1],
			DailyLessonTimes:              used,
			LastRefreshedAt:               &refreshedAt,
			MusicCourseFreeChallengeTimes: limits[3],
		}},
		{Value: &protocol.DailyLesson{TimesLeft: remaining}},
	}, nil
}
