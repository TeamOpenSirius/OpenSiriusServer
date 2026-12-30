package userdata

import (
	"context"
	"encoding/json"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Event and League Snapshot Objects ///////////////////

func (s *Service) appendEventUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var rows []struct {
		EventMasterID int64  `gorm:"column:event_master_id"`
		EventType     int32  `gorm:"column:event_type"`
		Points        int64  `gorm:"column:points"`
		RankScore     int64  `gorm:"column:rank_score"`
		ReadTips      bool   `gorm:"column:read_tips"`
		LoginDays     int32  `gorm:"column:login_days"`
		PointsUpdated *int64 `gorm:"column:points_updated_at"`
		StateJSON     string `gorm:"column:state_json"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT event_master_id, event_type, points, rank_score, read_tips,
		        login_days, points_updated_at, state_json::text AS state_json
		 FROM event_user_states WHERE user_id = ?
		 ORDER BY event_type, event_master_id`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		switch protocol.EventTypes(row.EventType) {
		case protocol.EventTypes_StoryEvent:
			var lastRank *int32
			if row.RankScore > 0 {
				value := int32(row.RankScore)
				lastRank = &value
			}
			*objects = append(*objects, dataObjectUnion(101, &protocol.StoryEvent{
				Id:                       row.EventMasterID,
				StoryEventMasterId:       row.EventMasterID,
				TotalAcquiredPoint:       int32(row.Points),
				AcquiredPointUpdatedDate: unixMilliTimeValue(row.PointsUpdated),
				LastRank:                 lastRank,
				ReadTips:                 row.ReadTips,
				LoginDays:                row.LoginDays,
			}))
		case protocol.EventTypes_CharacterBasePoint:
			var state struct {
				ProtocolObjectID int64 `json:"protocolObjectId"`
				GroupValue       int64 `json:"groupValue"`
			}
			_ = json.Unmarshal([]byte(row.StateJSON), &state)
			if state.ProtocolObjectID <= 0 {
				state.ProtocolObjectID = row.EventMasterID
			}
			*objects = append(*objects, dataObjectUnion(144, &protocol.CharacterPointEvent{
				Id:                          state.ProtocolObjectID,
				CharacterPointEventMasterId: row.EventMasterID,
				CharacterBaseMasterId:       nullablePositive(state.GroupValue),
				TotalAcquiredPoint:          int32(row.Points),
				LastRank:                    int32(row.RankScore),
				ReadTips:                    row.ReadTips,
			}))
		default:
			var lastRank *int32
			if row.RankScore > 0 {
				value := int32(row.RankScore)
				lastRank = &value
			}
			*objects = append(*objects, dataObjectUnion(156, &protocol.Event{
				Id:                       row.EventMasterID,
				EventMasterId:            row.EventMasterID,
				TotalAcquiredPoint:       int32(row.Points),
				AcquiredPointUpdatedDate: unixMilliTimeValue(row.PointsUpdated),
				LastRank:                 lastRank,
				ReadTips:                 row.ReadTips,
				LoginDays:                row.LoginDays,
			}))
		}
	}
	return nil
}

func (s *Service) appendLeagueAndPartyStateUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var leagueBasic struct {
		StarEnrollCount          int32  `gorm:"column:star_enroll_count"`
		DaiStarEnrollCount       int32  `gorm:"column:dai_star_enroll_count"`
		CurrentClassType         int32  `gorm:"column:current_class_type"`
		BestClassType            int32  `gorm:"column:best_class_type"`
		LastJoinedLeagueSeasonID *int64 `gorm:"column:last_joined_league_season_master_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT star_enroll_count, dai_star_enroll_count, current_class_type,
		        best_class_type, last_joined_league_season_master_id
		 FROM league_user_basics WHERE user_id = ?`,
		accountID,
	).Scan(&leagueBasic).Error; err != nil {
		return err
	}
	if leagueBasic.CurrentClassType > 0 {
		*objects = append(*objects, dataObjectUnion(100, &protocol.LeagueBasic{
			StarEnrollCount:                leagueBasic.StarEnrollCount,
			DaiStarEnrollCount:             leagueBasic.DaiStarEnrollCount,
			CurrentClassType:               protocol.LeagueClassTypes(leagueBasic.CurrentClassType),
			BestClassType:                  protocol.LeagueClassTypes(leagueBasic.BestClassType),
			LastJoinedLeagueSeasonMasterId: leagueBasic.LastJoinedLeagueSeasonID,
		}))
	}

	var leagueMember struct {
		GroupID        int64  `gorm:"column:group_id"`
		LeagueMasterID int64  `gorm:"column:league_master_id"`
		BestScore      *int64 `gorm:"column:best_score"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT group_id, league_master_id, best_score
		 FROM league_states WHERE user_id = ?
		 ORDER BY updated_at DESC, league_master_id DESC LIMIT 1`,
		accountID,
	).Scan(&leagueMember).Error; err != nil {
		return err
	}
	if leagueMember.LeagueMasterID > 0 {
		bestScore := int64(0)
		if leagueMember.BestScore != nil {
			bestScore = *leagueMember.BestScore
		}
		*objects = append(*objects, dataObjectUnion(106, &protocol.LeagueGroupMember{
			LeagueGroupId:  leagueMember.GroupID,
			LeagueMasterId: leagueMember.LeagueMasterID,
			BestScore:      &bestScore,
		}))
	}

	var leagueHistory struct {
		LeagueMasterID     int64  `gorm:"column:league_master_id"`
		ClassType          int32  `gorm:"column:class_type"`
		HistoryCount       int32  `gorm:"column:history_count"`
		RewardReceivedAt   *int64 `gorm:"column:reward_received_at"`
		IsPlayed           bool   `gorm:"column:is_played"`
		ClassChangeType    int32  `gorm:"column:class_change_type"`
		GroupRank          int32  `gorm:"column:group_rank"`
		GlobalRank         int32  `gorm:"column:global_rank"`
		AllClassGlobalRank int32  `gorm:"column:all_class_global_rank"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT league_master_id, class_type, history_count, reward_received_at,
		        is_played, class_change_type, group_rank, global_rank,
		        all_class_global_rank
		 FROM league_history_states WHERE user_id = ?
		 ORDER BY league_master_id DESC LIMIT 1`,
		accountID,
	).Scan(&leagueHistory).Error; err != nil {
		return err
	}
	if leagueHistory.LeagueMasterID > 0 {
		*objects = append(*objects, dataObjectUnion(107, &protocol.LeagueHistory{
			LeagueMasterId:     leagueHistory.LeagueMasterID,
			ClassType:          protocol.LeagueClassTypes(leagueHistory.ClassType),
			HistoryCount:       leagueHistory.HistoryCount,
			IsSendedReward:     leagueHistory.RewardReceivedAt != nil,
			IsPlayed:           leagueHistory.IsPlayed,
			ClassChangeType:    protocol.LeagueClassChangeTypes(leagueHistory.ClassChangeType),
			GroupRank:          leagueHistory.GroupRank,
			GlobalRank:         leagueHistory.GlobalRank,
			AllClassGlobalRank: leagueHistory.AllClassGlobalRank,
		}))
	}

	var tripleCastBasic struct {
		ProtocolObjectID   int64  `gorm:"column:protocol_object_id"`
		StarEnrollCount    int32  `gorm:"column:star_enroll_count"`
		DaiStarEnrollCount int32  `gorm:"column:dai_star_enroll_count"`
		CurrentClassType   int32  `gorm:"column:current_class_type"`
		BestClassType      int32  `gorm:"column:best_class_type"`
		LastJoinedSeasonID *int64 `gorm:"column:last_joined_triple_cast_season_master_id"`
		PartyOrder1        *int32 `gorm:"column:party_order_1"`
		PartyOrder2        *int32 `gorm:"column:party_order_2"`
		PartyOrder3        *int32 `gorm:"column:party_order_3"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, star_enroll_count, dai_star_enroll_count,
		        current_class_type, best_class_type,
		        last_joined_triple_cast_season_master_id,
		        party_order_1, party_order_2, party_order_3
		 FROM triple_cast_user_basics WHERE user_id = ?`,
		accountID,
	).Scan(&tripleCastBasic).Error; err != nil {
		return err
	}
	if tripleCastBasic.ProtocolObjectID > 0 {
		*objects = append(*objects, dataObjectUnion(168, &protocol.TripleCastBasic{
			Id:                                 tripleCastBasic.ProtocolObjectID,
			StarEnrollCount:                    tripleCastBasic.StarEnrollCount,
			DaiStarEnrollCount:                 tripleCastBasic.DaiStarEnrollCount,
			CurrentClassType:                   protocol.LeagueClassTypes(tripleCastBasic.CurrentClassType),
			BestClassType:                      protocol.LeagueClassTypes(tripleCastBasic.BestClassType),
			LastJoinedTripleCastSeasonMasterId: tripleCastBasic.LastJoinedSeasonID,
			PartyOrder1:                        tripleCastBasic.PartyOrder1,
			PartyOrder2:                        tripleCastBasic.PartyOrder2,
			PartyOrder3:                        tripleCastBasic.PartyOrder3,
		}))
	}

	var tripleCastMember struct {
		GroupID      int64  `gorm:"column:group_id"`
		TripleCastID int64  `gorm:"column:triple_cast_master_id"`
		BestScore    *int64 `gorm:"column:best_score"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT COALESCE(NULLIF(protocol_group_id, 0), triple_cast_group_id) AS group_id,
		        triple_cast_master_id, best_score
		 FROM triple_cast_group_members WHERE user_id = ?
		 ORDER BY updated_at DESC, triple_cast_master_id DESC LIMIT 1`,
		accountID,
	).Scan(&tripleCastMember).Error; err != nil {
		return err
	}
	if tripleCastMember.TripleCastID > 0 {
		bestScore := int64(0)
		if tripleCastMember.BestScore != nil {
			bestScore = *tripleCastMember.BestScore
		}
		*objects = append(*objects, dataObjectUnion(169, &protocol.TripleCastGroupMember{
			TripleCastGroupId:  tripleCastMember.GroupID,
			TripleCastMasterId: tripleCastMember.TripleCastID,
			BestScore:          &bestScore,
		}))
	}

	var tripleCastHistory []struct {
		TripleCastMasterID int64 `gorm:"column:triple_cast_master_id"`
		ClassType          int32 `gorm:"column:class_type"`
		HistoryCount       int32 `gorm:"column:history_count"`
		IsSendedReward     bool  `gorm:"column:is_sended_reward"`
		IsPlayed           bool  `gorm:"column:is_played"`
		ClassChangeType    int32 `gorm:"column:class_change_type"`
		GroupRank          int32 `gorm:"column:group_rank"`
		GlobalRank         int32 `gorm:"column:global_rank"`
		AllClassGlobalRank int32 `gorm:"column:all_class_global_rank"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT triple_cast_master_id, class_type, history_count,
		        is_sended_reward, is_played, class_change_type, group_rank,
		        global_rank, all_class_global_rank
		 FROM triple_cast_history_states
		 WHERE user_id = ? ORDER BY triple_cast_master_id`,
		accountID,
	).Scan(&tripleCastHistory).Error; err != nil {
		return err
	}
	for _, history := range tripleCastHistory {
		*objects = append(*objects, dataObjectUnion(176, &protocol.TripleCastHistory{
			TripleCastMasterId: history.TripleCastMasterID,
			ClassType:          protocol.LeagueClassTypes(history.ClassType),
			HistoryCount:       history.HistoryCount,
			IsSendedReward:     history.IsSendedReward,
			IsPlayed:           history.IsPlayed,
			ClassChangeType:    protocol.LeagueClassChangeTypes(history.ClassChangeType),
			GroupRank:          history.GroupRank,
			GlobalRank:         history.GlobalRank,
			AllClassGlobalRank: history.AllClassGlobalRank,
		}))
	}

	var tripleParties []struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		PartyOrder       int32  `gorm:"column:party_order"`
		Name             string `gorm:"column:name"`
		LeaderPosition   int32  `gorm:"column:leader_position"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, party_order, name, leader_position
		 FROM triple_cast_parties WHERE user_id = ?
		 ORDER BY party_order, protocol_object_id`,
		accountID,
	).Scan(&tripleParties).Error; err != nil {
		return err
	}
	for _, party := range tripleParties {
		*objects = append(*objects, dataObjectUnion(166, &protocol.TripleCastParty{
			Id:             party.ProtocolObjectID,
			Order:          party.PartyOrder,
			Name:           party.Name,
			LeaderPosition: party.LeaderPosition,
		}))
	}

	var tripleSlots []struct {
		ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
		PartyProtocolObjectID   int64  `gorm:"column:party_protocol_object_id"`
		Position                int32  `gorm:"column:position"`
		CharacterProtocolID     int64  `gorm:"column:character_protocol_id"`
		PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
		AccessoryID             *int64 `gorm:"column:accessory_id"`
		BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT s.protocol_object_id, p.protocol_object_id AS party_protocol_object_id,
		        s.position, c.protocol_object_id AS character_protocol_id,
		        s.poster_instance_id,
		        COALESCE(s.imported_accessory_protocol_object_id, s.accessory_instance_id) AS accessory_id,
		        s.bonus_ability_enable_flags
		 FROM triple_cast_party_slots s
		 JOIN triple_cast_parties p ON p.id = s.party_id
		 JOIN character_instances c ON c.id = s.character_instance_id
		 WHERE p.user_id = ?
		 ORDER BY p.party_order, s.position`,
		accountID,
	).Scan(&tripleSlots).Error; err != nil {
		return err
	}
	for _, slot := range tripleSlots {
		*objects = append(*objects, dataObjectUnion(167, &protocol.TripleCastPartySlot{
			Id:                      slot.ProtocolObjectID,
			PartyId:                 slot.PartyProtocolObjectID,
			Position:                slot.Position,
			CharacterId:             slot.CharacterProtocolID,
			PosterId:                slot.PosterInstanceID,
			AccessoryId:             slot.AccessoryID,
			BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusAbilityEnableFlags),
		}))
	}

	if err := s.appendTrialPartyEventUserData(ctx, accountID, objects); err != nil {
		return err
	}
	return nil
}

/////////////////// Trial Party Event Snapshot Objects ///////////////////

func (s *Service) appendTrialPartyEventUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var events []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		MasterID         int64 `gorm:"column:trial_party_event_master_id"`
		CurrentStage     int32 `gorm:"column:current_stage_order"`
		IsCompleted      bool  `gorm:"column:is_completed"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, trial_party_event_master_id,
		        current_stage_order, is_completed
		 FROM trial_party_events WHERE user_id = ?
		 ORDER BY trial_party_event_master_id`,
		accountID,
	).Scan(&events).Error; err != nil {
		return err
	}
	for _, event := range events {
		objectID := event.ProtocolObjectID
		if objectID <= 0 {
			objectID = event.MasterID
		}
		*objects = append(*objects, dataObjectUnion(184, &protocol.TrialPartyEvent{
			Id:                      objectID,
			TrialPartyEventMasterId: event.MasterID,
			CurrentStageOrder:       event.CurrentStage,
			IsCompleted:             event.IsCompleted,
		}))
	}

	var stages []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		MasterID         int64 `gorm:"column:trial_party_event_stage_master_id"`
		IsCleared        bool  `gorm:"column:is_cleared"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, trial_party_event_stage_master_id, is_cleared
		 FROM trial_party_event_stages WHERE user_id = ?
		 ORDER BY trial_party_event_stage_master_id`,
		accountID,
	).Scan(&stages).Error; err != nil {
		return err
	}
	for _, stage := range stages {
		objectID := stage.ProtocolObjectID
		if objectID <= 0 {
			objectID = stage.MasterID
		}
		*objects = append(*objects, dataObjectUnion(185, &protocol.TrialPartyEventStage{
			Id:                           objectID,
			TrialPartyEventStageMasterId: stage.MasterID,
			IsCleared:                    stage.IsCleared,
		}))
	}

	var parties []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		StageMasterID    int64 `gorm:"column:trial_party_event_stage_master_id"`
		LeaderPosition   int32 `gorm:"column:leader_position"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, trial_party_event_stage_master_id, leader_position
		 FROM trial_party_event_stage_parties WHERE user_id = ?
		 ORDER BY trial_party_event_stage_master_id`,
		accountID,
	).Scan(&parties).Error; err != nil {
		return err
	}
	for _, party := range parties {
		*objects = append(*objects, dataObjectUnion(186, &protocol.TrialPartyEventStageParty{
			Id:                           party.ProtocolObjectID,
			TrialPartyEventStageMasterId: party.StageMasterID,
			LeaderPosition:               party.LeaderPosition,
		}))
	}

	var slots []struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		PartyProtocolID  int64  `gorm:"column:party_protocol_object_id"`
		Position         int32  `gorm:"column:position"`
		CharacterMaster  int64  `gorm:"column:trial_party_character_master_id"`
		PosterMaster     *int64 `gorm:"column:trial_party_poster_master_id"`
		AccessoryMaster  *int64 `gorm:"column:trial_party_accessory_master_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, party_protocol_object_id, position,
		        trial_party_character_master_id, trial_party_poster_master_id,
		        trial_party_accessory_master_id
		 FROM trial_party_event_stage_party_slots WHERE user_id = ?
		 ORDER BY party_protocol_object_id, position`,
		accountID,
	).Scan(&slots).Error; err != nil {
		return err
	}
	for _, slot := range slots {
		*objects = append(*objects, dataObjectUnion(187, &protocol.TrialPartyEventStagePartySlot{
			Id:                          slot.ProtocolObjectID,
			TrialPartyEventStagePartyId: slot.PartyProtocolID,
			Position:                    slot.Position,
			TrialPartyCharacterMasterId: slot.CharacterMaster,
			TrialPartyPosterMasterId:    slot.PosterMaster,
			TrialPartyAccessoryMasterId: slot.AccessoryMaster,
		}))
	}
	return nil
}

// GetNotifications returns notifications visible to the authenticated account.
