package event

import (
	"context"
	"encoding/json"
	"sort"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Dugong Run Clear Rewards ///////////////////

// SaveDugongRunClearStatus records course clear state and claims newly satisfied DugongRun rewards.
func (s *Service) SaveDugongRunClearStatus(ctx context.Context, userID, courseMasterID int64, clearType int32) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	if clearType < 0 || clearType > 2 {
		return res, emError(400, "invalid_dugong_clear", ErrEventMissionInvalid)
	}
	md := s.d.MasterData.Current()
	if md == nil || md.DugongRunCourseMaster == nil {
		return nil, emError(404, "dugong_course_master_not_found", ErrEventMissionNotFound)
	}
	course, ok := md.DugongRunCourseMaster.Find(courseMasterID)
	if !ok {
		return nil, emError(404, "dugong_course_master_not_found", ErrEventMissionNotFound)
	}
	group := course.DugongRunCourseGroupId
	var eventID int64
	if course.EventMasterId != nil {
		eventID = *course.EventMasterId
	}
	nowMs := s.nowMs()
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		var stateJSON string
		_ = tx.Raw(`SELECT state_json::text FROM event_user_states WHERE user_id = ? AND event_type = ? AND event_master_id = ?`, userID, emEventTypeDugongRun, group).Scan(&stateJSON).Error
		clearedSet := make(map[int64]bool)
		noMistakeSet := make(map[int64]bool)
		var meta map[string]any
		if err := json.Unmarshal([]byte(stateJSON), &meta); err == nil {
			if arr, ok := meta["cleared_course_ids"].([]any); ok {
				for _, v := range arr {
					if f, ok := v.(float64); ok {
						clearedSet[int64(f)] = true
					}
				}
			}
			if arr, ok := meta["no_mistake_course_ids"].([]any); ok {
				for _, v := range arr {
					if f, ok := v.(float64); ok {
						noMistakeSet[int64(f)] = true
					}
				}
			}
		}
		if clearType > 0 {
			clearedSet[courseMasterID] = true
		}
		if clearType == 2 {
			noMistakeSet[courseMasterID] = true
		}
		clearedIDs := sortedInt64Keys(clearedSet)
		noMistakeIDs := sortedInt64Keys(noMistakeSet)
		metaJSON, _ := json.Marshal(map[string]any{
			"cleared_course_ids":    clearedIDs,
			"no_mistake_course_ids": noMistakeIDs,
		})
		if _, err := s.upsertEventUserState(ctx, tx, userID, emEventTypeDugongRun, group, func(st *emEventUserState) {
			st.StateJSON = string(metaJSON)
		}); err != nil {
			return err
		}

		groupCourses := make(map[int64]bool)
		for _, c := range md.DugongRunCourseMaster.All() {
			if c.DugongRunCourseGroupId == group && c.Id > 0 {
				groupCourses[c.Id] = true
			}
		}
		clearedCount := int64(0)
		for id := range clearedSet {
			if groupCourses[id] {
				clearedCount++
			}
		}
		var thresholds []emThresholdReward
		if md.DugongRunRewardMaster != nil {
			for _, rw := range md.DugongRunRewardMaster.All() {
				if rw.DugongRunCourseGroupId == group && rw.Id > 0 && int64(rw.RequiredClearCourseCount) <= clearedCount {
					thresholds = append(thresholds, emThresholdReward{
						id:        rw.Id,
						threshold: int64(rw.RequiredClearCourseCount),
						grants:    []emRewardGrant{{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity}},
					})
				}
			}
		}
		sort.SliceStable(thresholds, func(i, j int) bool { return thresholds[i].id < thresholds[j].id })

		var claimedIDs []int64
		if err := tx.Raw(`SELECT reward_master_id FROM event_reward_claims WHERE user_id = ? AND event_master_id = ? AND reward_type = ?`, userID, eventID, emRewardDugong).Scan(&claimedIDs).Error; err != nil {
			return err
		}
		claimed := make(map[int64]bool)
		for _, id := range claimedIDs {
			claimed[id] = true
		}
		grants := make([]emRewardGrant, 0)
		for _, t := range thresholds {
			if claimed[t.id] || t.threshold > clearedCount {
				continue
			}
			if err := tx.Exec(
				`INSERT INTO event_reward_claims (user_id, event_master_id, reward_type, reward_master_id, claimed_at)
				 VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				userID, eventID, emRewardDugong, t.id, nowMs,
			).Error; err != nil {
				return err
			}
			grants = append(grants, t.grants...)
		}
		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.DugongRun{
			Id:                     group,
			DugongRunCourseGroupId: group,
			ClearedCourseIds:       clearedIDs,
			NoMistakeCourseIds:     noMistakeIDs,
		}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func sortedInt64Keys(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

/////////////////// Story Event Circle Mission Rewards ///////////////////

// ReceiveStoryEventCircleMissionReward records a circle mission reward claim in event_reward_claims.
func (s *Service) ReceiveStoryEventCircleMissionReward(ctx context.Context, userID, storyEventID, rewardID int64) (*EventMissionResult[*protocol.ReceivedThing], error) {
	res := newEMResult(&protocol.ReceivedThing{})
	md := s.d.MasterData.Current()
	if md == nil || md.StoryEventMaster == nil {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.StoryEventMaster.Find(storyEventID); !ok {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if rewardID <= 0 {
		return nil, emError(400, "invalid_reward_id", ErrEventMissionInvalid)
	}
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		return tx.Exec(
			`INSERT INTO event_reward_claims (user_id, event_master_id, reward_type, reward_master_id, claimed_at)
			 VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			userID, storyEventID, emRewardStoryCircle, rewardID, s.nowMs(),
		).Error
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ReceiveStoryEventCircleMissionAllRewards records progress for story event circle missions.
func (s *Service) ReceiveStoryEventCircleMissionAllRewards(ctx context.Context, userID, storyEventID int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	md := s.d.MasterData.Current()
	if md == nil || md.StoryEventMaster == nil {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.StoryEventMaster.Find(storyEventID); !ok {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if md.StoryEventCircleMissionMaster != nil {
		err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
			for _, m := range md.StoryEventCircleMissionMaster.All() {
				if m.StoryEventMasterId != storyEventID {
					continue
				}
				if err := s.upsertEventProgressEntry(ctx, tx, userID, storyEventID, 2, m.Id, m.GoalCount); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}
