package gameplay

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// League Reward Packages and Receipt ///////////////////

func gameplayLeaguePackageRewards(
	md *protocol.MasterDatabase,
	packageID *int64,
) []gameplayReward {
	if md == nil || md.LeagueRewardPackageMaster == nil || packageID == nil || *packageID <= 0 {
		return []gameplayReward{}
	}
	pkg, ok := md.LeagueRewardPackageMaster.Find(*packageID)
	if !ok {
		return []gameplayReward{}
	}
	out := make([]gameplayReward, 0, len(pkg.Rewards))
	for _, reward := range pkg.Rewards {
		if reward == nil || reward.ThingQuantity <= 0 || reward.ThingId < 0 ||
			reward.ThingType <= 0 {
			continue
		}
		out = append(out, gameplayReward{
			Type: reward.ThingType, MasterID: reward.ThingId, Quantity: reward.ThingQuantity,
		})
	}
	return out
}

func gameplayLeaguePlayRewards(
	md *protocol.MasterDatabase,
	packageID int64,
) []gameplayReward {
	if md == nil || md.LeaguePlayRewardPackageMaster == nil || packageID <= 0 {
		return []gameplayReward{}
	}
	pkg, ok := md.LeaguePlayRewardPackageMaster.Find(packageID)
	if !ok {
		return []gameplayReward{}
	}
	out := make([]gameplayReward, 0, len(pkg.Rewards))
	for _, reward := range pkg.Rewards {
		if reward == nil || reward.ThingQuantity <= 0 || reward.ThingId < 0 ||
			reward.ThingType <= 0 {
			continue
		}
		out = append(out, gameplayReward{
			Type: reward.ThingType, MasterID: reward.ThingId, Quantity: reward.ThingQuantity,
		})
	}
	return out
}

func gameplayLeagueGroupRewards(
	md *protocol.MasterDatabase,
	classType protocol.LeagueClassTypes,
	rank int32,
) []gameplayReward {
	if md == nil || md.LeagueGroupRankingRewardPackageMaster == nil || rank <= 0 {
		return []gameplayReward{}
	}
	var selected *protocol.LeagueGroupRankingRewardPackageMaster
	for _, pkg := range md.LeagueGroupRankingRewardPackageMaster.All() {
		if pkg.ClassType != classType || pkg.MinRank <= 0 || pkg.MaxRank <= 0 ||
			rank < pkg.MinRank || rank > pkg.MaxRank {
			continue
		}
		copyPackage := pkg
		selected = &copyPackage
		break
	}
	if selected == nil {
		return []gameplayReward{}
	}
	out := make([]gameplayReward, 0, len(selected.Rewards))
	for _, reward := range selected.Rewards {
		if reward == nil || reward.ThingQuantity <= 0 || reward.ThingId < 0 ||
			reward.ThingType <= 0 {
			continue
		}
		out = append(out, gameplayReward{
			Type: reward.ThingType, MasterID: reward.ThingId, Quantity: reward.ThingQuantity,
		})
	}
	return out
}

func gameplayLeagueAllClassRewards(
	md *protocol.MasterDatabase,
	leagueMasterID int64,
	rank int32,
) []gameplayReward {
	if md == nil || md.LeagueAllClassGlobalRankingRewardThingMaster == nil || rank <= 0 {
		return []gameplayReward{}
	}
	bands := make([]*protocol.LeagueAllClassGlobalRankingRewardThingMaster, 0)
	for _, row := range md.LeagueAllClassGlobalRankingRewardThingMaster.All() {
		if row.LeagueMasterId == leagueMasterID {
			copyRow := row
			bands = append(bands, &copyRow)
		}
	}
	if len(bands) == 0 {
		return []gameplayReward{}
	}
	sort.Slice(bands, func(i, j int) bool { return bands[i].Id < bands[j].Id })
	bandIndex := 6
	switch {
	case rank == 1:
		bandIndex = 0
	case rank == 2:
		bandIndex = 1
	case rank == 3:
		bandIndex = 2
	case rank <= 10:
		bandIndex = 3
	case rank <= 100:
		bandIndex = 4
	case rank <= 1000:
		bandIndex = 5
	}
	if bandIndex >= len(bands) {
		bandIndex = len(bands) - 1
	}
	for _, reward := range bands[bandIndex].Rewards {
		if reward == nil || reward.ThingId <= 0 || reward.ThingQuantity <= 0 ||
			reward.ThingType <= 0 {
			continue
		}
		return []gameplayReward{{
			Type: reward.ThingType, MasterID: reward.ThingId, Quantity: reward.ThingQuantity,
		}}
	}
	return []gameplayReward{}
}

func (s *GameplayModesService) createLeagueRewardInbox(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	rewards []gameplayReward,
	description string,
	now int64,
	expiresAfterDays *int,
) ([]protocol.IDataObjectUnion, error) {
	updates := make([]protocol.IDataObjectUnion, 0, len(rewards))
	var expiresAt *int64
	receiveLimitAt := time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC)
	if expiresAfterDays != nil {
		value := time.UnixMilli(now).UTC().Add(time.Duration(*expiresAfterDays) * 24 * time.Hour).UnixMilli()
		expiresAt = &value
		receiveLimitAt = time.UnixMilli(value).UTC()
	}
	for _, reward := range rewards {
		if reward.Quantity <= 0 || reward.Type <= 0 {
			continue
		}
		var messageID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO mail_messages
				(message_type, title, body, sender_name, starts_at, expires_at, created_at, metadata_json)
			VALUES (1, '', ?, 'league', ?, ?, ?, '{"source":"league"}'::jsonb)
			RETURNING id
		`, description, now, expiresAt, now).Scan(&messageID).Error; err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO mail_attachments
				(message_id, resource_type, resource_master_id, quantity, metadata_json)
			VALUES (?, ?, ?, ?, '{"source":"league"}'::jsonb)
		`, messageID, int32(reward.Type), reward.MasterID, reward.Quantity).Error; err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO mail_recipients
				(message_id, user_id, delivered_at, protocol_object_id)
			VALUES (?, ?, ?, ?)
		`, messageID, accountID, now, messageID).Error; err != nil {
			return nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Inbox{
			Id:             messageID,
			ThingType:      reward.Type,
			ThingId:        reward.MasterID,
			ThingQuantity:  reward.Quantity,
			IsTimeLimited:  expiresAt != nil,
			HasReceived:    false,
			Title:          "",
			Description:    description,
			SentAt:         time.UnixMilli(now).UTC(),
			ReceivedAt:     nil,
			ReceiveLimitAt: receiveLimitAt,
		}})
	}
	return updates, nil
}

// ReceiveLeagueRewards receives pending league rewards for a user.
func (s *GameplayModesService) ReceiveLeagueRewards(
	ctx context.Context,
	accountID int64,
) (*protocol.LeagueReceiveResults, []protocol.IDataObjectUnion, error) {
	if accountID <= 0 {
		return nil, nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if err := s.advanceLeagueLifecycle(ctx); err != nil {
		return nil, nil, err
	}
	result := emptyLeagueReceiveResults()
	updates := make([]protocol.IDataObjectUnion, 0)
	md := s.masterDB()
	now := s.nowMs()
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var histories []struct {
			LeagueMasterID     int64 `gorm:"column:league_master_id"`
			ClassType          int32 `gorm:"column:class_type"`
			HistoryCount       int32 `gorm:"column:history_count"`
			IsPlayed           bool  `gorm:"column:is_played"`
			ClassChangeType    int32 `gorm:"column:class_change_type"`
			GroupRank          int32 `gorm:"column:group_rank"`
			GlobalRank         int32 `gorm:"column:global_rank"`
			AllClassGlobalRank int32 `gorm:"column:all_class_global_rank"`
			IsFirstTime        bool  `gorm:"column:is_first_time_enrolled_class"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT league_master_id, class_type, history_count, is_played, class_change_type,
			       group_rank, global_rank, all_class_global_rank, is_first_time_enrolled_class
			FROM league_history_states
			WHERE user_id = ? AND reward_received_at IS NULL
			ORDER BY league_master_id DESC
		`, accountID).Scan(&histories).Error; err != nil {
			return err
		}
		if len(histories) == 0 {
			return nil
		}
		thirtyDays := 30
		for _, history := range histories {
			league, err := gameplayFindLeagueMaster(md, history.LeagueMasterID)
			if err != nil {
				return err
			}
			oldClass := protocol.LeagueClassTypes(history.ClassType)
			class, err := gameplayLeagueClassDefinition(md, league, oldClass)
			if err != nil {
				return err
			}
			change := protocol.LeagueClassChangeTypes(history.ClassChangeType)
			var packageID *int64
			switch change {
			case protocol.LeagueClassChangeTypes_Up:
				packageID = class.UpRewardPackageMasterId
			case protocol.LeagueClassChangeTypes_Keep:
				packageID = class.KeepRewardPackageMasterId
			case protocol.LeagueClassChangeTypes_Down:
				packageID = class.DownRewardPackageMasterId
			}
			classRewards := gameplayLeaguePackageRewards(md, packageID)
			targetClass := gameplayLeagueTargetClass(oldClass, change)
			firstRewards := []gameplayReward{}
			if history.IsFirstTime {
				targetDefinition, err := gameplayLeagueClassDefinition(md, league, targetClass)
				if err != nil {
					return err
				}
				firstRewards = gameplayLeaguePackageRewards(md, targetDefinition.FirstAchieveRewardPackageMasterId)
			}
			groupRewards := gameplayLeagueGroupRewards(md, oldClass, history.GroupRank)
			allClassRewards := gameplayLeagueAllClassRewards(md, history.LeagueMasterID, history.AllClassGlobalRank)
			classUpdates, err := s.createLeagueRewardInbox(
				ctx, tx, accountID, append(classRewards, firstRewards...),
				"演劇リーグのクラス報酬です", now, &thirtyDays,
			)
			if err != nil {
				return err
			}
			groupUpdates, err := s.createLeagueRewardInbox(
				ctx, tx, accountID, groupRewards,
				"演劇リーグのランキング報酬です", now, &thirtyDays,
			)
			if err != nil {
				return err
			}
			allUpdates, err := s.createLeagueRewardInbox(
				ctx, tx, accountID, allClassRewards,
				fmt.Sprintf("第%d回演劇リーグの全体ランキング報酬です（%d位）",
					history.LeagueMasterID, history.AllClassGlobalRank),
				now, nil,
			)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE league_history_states
				SET reward_received_at = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND league_master_id = ? AND reward_received_at IS NULL
			`, now, now, accountID, history.LeagueMasterID).Error; err != nil {
				return err
			}
			updates = append(updates, classUpdates...)
			updates = append(updates, groupUpdates...)
			updates = append(updates, allUpdates...)
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.LeagueHistory{
				LeagueMasterId:     history.LeagueMasterID,
				ClassType:          oldClass,
				HistoryCount:       history.HistoryCount,
				IsSendedReward:     true,
				IsPlayed:           history.IsPlayed,
				ClassChangeType:    change,
				GroupRank:          history.GroupRank,
				GlobalRank:         history.GlobalRank,
				AllClassGlobalRank: history.AllClassGlobalRank,
			}})
			result.ClassRewardReceivedThings = append(
				result.ClassRewardReceivedThings, gameplayReceivedThings(classRewards)...,
			)
			result.FirstAchieveReceivedThings = append(
				result.FirstAchieveReceivedThings, gameplayReceivedThings(firstRewards)...,
			)
			result.GroupRankReceivedThings = append(
				result.GroupRankReceivedThings, gameplayReceivedThings(groupRewards)...,
			)
			result.AllClassGlobalRankReceivedThings = append(
				result.AllClassGlobalRankReceivedThings, gameplayReceivedThings(allClassRewards)...,
			)
			if change != protocol.LeagueClassChangeTypes_None {
				result.ClassRewardType = change
			}
			result.IsFirstTimeEnrolledClass = result.IsFirstTimeEnrolledClass || history.IsFirstTime
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return result, updates, nil
}
