package gameplay

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

/////////////////// TripleCast Live Settlement ///////////////////

// TripleCastSettlementParty describes one party score for TripleCast settlement.
type TripleCastSettlementParty struct {
	Order            int32
	SourcePartyOrder int32
	Score            int64
	LeaderPosition   int32
}

// TripleCastPartySettlement describes a TripleCast party clear to settle.
type TripleCastPartySettlement struct {
	AccountID          int64
	TripleCastMasterID int64
	TotalScore         int64
	Difficulty         protocol.MusicDifficulties
	CompletedAtMs      int64
	Parties            []TripleCastSettlementParty
}

// TripleCastSettlementResult summarizes a TripleCast settlement outcome.
type TripleCastSettlementResult struct {
	Result      *protocol.LeagueResult
	IsHighScore bool
	Updates     []protocol.IDataObjectUnion
}

func (s *GameplayModesService) tripleCastGroupRankForScore(
	ctx context.Context,
	tx *gorm.DB,
	masterID, groupID int64,
	classType protocol.LeagueClassTypes,
	score int64,
) (int32, error) {
	var count int64
	err := tx.WithContext(ctx).Raw(`
		SELECT COUNT(*)
		FROM triple_cast_group_members m
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
		  AND COALESCE(b.current_class_type, ?) = ?
		  AND m.best_score IS NOT NULL AND m.best_score > ?
	`, masterID, groupID, int32(protocol.LeagueClassTypes_Rookie),
		int32(classType), score).Scan(&count).Error
	return int32(count + 1), err
}

func (s *GameplayModesService) settleTripleCastHighScoreParties(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	master *protocol.TripleCastMaster,
	parties []TripleCastSettlementParty,
	difficulty protocol.MusicDifficulties,
	now int64,
) ([]protocol.IDataObjectUnion, error) {
	updates := make([]protocol.IDataObjectUnion, 0, 24)
	md := s.masterDB()
	for _, settlementParty := range parties {
		var sourceParty struct {
			ID             int64 `gorm:"column:id"`
			LeaderPosition int32 `gorm:"column:leader_position"`
		}
		result := tx.WithContext(ctx).Raw(`
			SELECT id, leader_position FROM triple_cast_parties
			WHERE user_id = ? AND party_order = ?
		`, accountID, settlementParty.SourcePartyOrder).Scan(&sourceParty)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected == 0 {
			return nil, gameplayError(http.StatusBadRequest, "triple_cast_source_party_missing")
		}
		var sourceSlots []struct {
			Position                int32  `gorm:"column:position"`
			CharacterMasterID       int64  `gorm:"column:character_master_id"`
			CharacterLevel          int32  `gorm:"column:character_level"`
			CharacterTalentStage    int32  `gorm:"column:character_talent_stage"`
			CharacterAwakeningPhase int32  `gorm:"column:character_awakening_phase"`
			DisplayAwakeningStatus  bool   `gorm:"column:display_awakening_status"`
			PosterMasterID          *int64 `gorm:"column:poster_master_id"`
			PosterLevel             *int32 `gorm:"column:poster_level"`
			PosterBreakthroughPhase *int32 `gorm:"column:poster_breakthrough_phase"`
			AccessoryMasterID       *int64 `gorm:"column:accessory_master_id"`
			AccessoryLevel          *int32 `gorm:"column:accessory_level"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT ts.position, c.character_master_id, c.level AS character_level,
			       c.talent_stage AS character_talent_stage,
			       c.awakening_level AS character_awakening_phase,
			       c.display_awakening_status,
			       pi.poster_master_id, pi.level AS poster_level,
			       pi.breakthrough_phase AS poster_breakthrough_phase,
			       ai.accessory_master_id, ai.level AS accessory_level
			FROM triple_cast_party_slots ts
			JOIN character_instances c
			  ON c.id = ts.character_instance_id AND c.user_id = ?
			LEFT JOIN poster_instances pi
			  ON pi.id = ts.poster_instance_id AND pi.user_id = ?
			LEFT JOIN accessory_instances ai
			  ON ai.id = ts.accessory_instance_id AND ai.user_id = ?
			WHERE ts.party_id = ?
			ORDER BY ts.position
		`, accountID, accountID, accountID, sourceParty.ID).Scan(&sourceSlots).Error; err != nil {
			return nil, err
		}
		if len(sourceSlots) != 5 {
			return nil, gameplayError(http.StatusBadRequest, "triple_cast_source_party_invalid")
		}
		leaderPosition := settlementParty.LeaderPosition
		if leaderPosition < 1 || leaderPosition > 5 {
			leaderPosition = sourceParty.LeaderPosition
		}
		if leaderPosition < 1 || leaderPosition > 5 {
			leaderPosition = 1
		}
		partyProtocolID, err := db.NextProtocolObjectID(ctx, tx)
		if err != nil {
			return nil, err
		}
		type mappedSlot struct {
			protocolSlot *protocol.TripleCastHighScorePartySlot
			status       protocol.Status
			msgpack      []byte
		}
		mappedSlots := make([]mappedSlot, 0, 5)
		actingAbility := int32(0)
		for _, slot := range sourceSlots {
			status := gameplayBuildAuditionStatus(md, slot.CharacterMasterID, slot.CharacterLevel)
			protocolStatus := protocol.Status{
				Concentration: status.Concentration,
				Expression:    status.Expression,
				Vocal:         status.Vocal,
				TotalStatus:   status.TotalStatus,
			}
			encoded, err := msgpack.Marshal(protocolStatus)
			if err != nil {
				return nil, err
			}
			slotProtocolID, err := db.NextProtocolObjectID(ctx, tx)
			if err != nil {
				return nil, err
			}
			mappedSlots = append(mappedSlots, mappedSlot{
				protocolSlot: &protocol.TripleCastHighScorePartySlot{
					Id:                              slotProtocolID,
					TripleCastHighScorePartyId:      partyProtocolID,
					Position:                        slot.Position,
					CharacterMasterId:               slot.CharacterMasterID,
					CharacterLevel:                  slot.CharacterLevel,
					PosterMasterId:                  slot.PosterMasterID,
					PosterLevel:                     slot.PosterLevel,
					PosterBreakthroughPhase:         slot.PosterBreakthroughPhase,
					AccessoryMasterId:               slot.AccessoryMasterID,
					AccessoryLevel:                  slot.AccessoryLevel,
					CurrentStatus:                   &protocolStatus,
					CharacterTalentStage:            slot.CharacterTalentStage,
					CharacterAwakeningPhase:         slot.CharacterAwakeningPhase,
					CharacterDisplayAwakeningStatus: slot.DisplayAwakeningStatus,
				},
				status:  protocolStatus,
				msgpack: encoded,
			})
			actingAbility += protocolStatus.TotalStatus
		}
		var internalPartyID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO triple_cast_high_score_parties
				(user_id, protocol_object_id, triple_cast_master_id, group_order,
				 source_party_order, high_score, acting_ability, leader_position,
				 difficulty, created_at, updated_at, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
			RETURNING id
		`, accountID, partyProtocolID, master.Id, settlementParty.Order,
			settlementParty.SourcePartyOrder, settlementParty.Score, actingAbility,
			leaderPosition, int32(difficulty), now, now).Scan(&internalPartyID).Error; err != nil {
			return nil, err
		}
		for _, mapped := range mappedSlots {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_high_score_party_slots
					(high_score_party_id, protocol_object_id, position, character_master_id,
					 character_level, poster_master_id, poster_level, poster_breakthrough_phase,
					 accessory_master_id, accessory_level, current_status_msgpack,
					 character_talent_stage, character_awakening_phase,
					 character_display_awakening_status, created_at, updated_at, revision)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
			`, internalPartyID, mapped.protocolSlot.Id, mapped.protocolSlot.Position,
				mapped.protocolSlot.CharacterMasterId, mapped.protocolSlot.CharacterLevel,
				mapped.protocolSlot.PosterMasterId, mapped.protocolSlot.PosterLevel,
				mapped.protocolSlot.PosterBreakthroughPhase, mapped.protocolSlot.AccessoryMasterId,
				mapped.protocolSlot.AccessoryLevel, mapped.msgpack,
				mapped.protocolSlot.CharacterTalentStage, mapped.protocolSlot.CharacterAwakeningPhase,
				mapped.protocolSlot.CharacterDisplayAwakeningStatus, now, now).Error; err != nil {
				return nil, err
			}
		}
		protocolSlots := make([]*protocol.TripleCastHighScorePartySlot, 0, 5)
		for _, mapped := range mappedSlots {
			protocolSlots = append(protocolSlots, mapped.protocolSlot)
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.TripleCastHighScoreParty{
			Id:                 partyProtocolID,
			TripleCastMasterId: master.Id,
			Order:              settlementParty.Order,
			HighScore:          settlementParty.Score,
			Slots:              protocolSlots,
			ActingAbility:      actingAbility,
			LeaderPosition:     leaderPosition,
			Difficulty:         difficulty,
		}})
		for _, slot := range protocolSlots {
			updates = append(updates, protocol.IDataObjectUnion{Value: slot})
		}
	}
	return updates, nil
}

// SettleTripleCast settles TripleCast live results and updates high-score parties.
func (s *GameplayModesService) SettleTripleCast(
	ctx context.Context,
	request TripleCastPartySettlement,
) (*TripleCastSettlementResult, error) {
	if request.AccountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	master, err := gameplayFindTripleCastMaster(s.masterDB(), request.TripleCastMasterID)
	if err != nil {
		return nil, err
	}
	schedule := s.findTripleCastSchedule(request.TripleCastMasterID)
	if schedule == nil {
		return nil, gameplayError(http.StatusBadRequest, "triple_cast_schedule_invalid")
	}
	completedAt := request.CompletedAtMs
	if completedAt <= 0 {
		completedAt = s.nowMs()
	}
	var outcome *TripleCastSettlementResult
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var membership struct {
			GroupID         int64  `gorm:"column:triple_cast_group_id"`
			GroupNumber     int32  `gorm:"column:group_number"`
			ProtocolGroupID int64  `gorm:"column:protocol_group_id"`
			BestScore       *int64 `gorm:"column:best_score"`
		}
		memberResult := tx.WithContext(ctx).Raw(`
			SELECT triple_cast_group_id, group_number, protocol_group_id, best_score
			FROM triple_cast_group_members
			WHERE user_id = ? AND triple_cast_master_id = ?
		`, request.AccountID, request.TripleCastMasterID).Scan(&membership)
		if memberResult.Error != nil {
			return memberResult.Error
		}
		if memberResult.RowsAffected == 0 {
			return gameplayError(http.StatusBadRequest, "triple_cast_membership_missing")
		}
		var classType int32
		if err := tx.WithContext(ctx).Raw(`
			SELECT COALESCE(
				(SELECT current_class_type FROM triple_cast_user_basics WHERE user_id = ?),
				?
			)
		`, request.AccountID, int32(protocol.LeagueClassTypes_Rookie)).Scan(&classType).Error; err != nil {
			return err
		}
		parties := append([]TripleCastSettlementParty(nil), request.Parties...)
		if len(parties) == 0 {
			var basic struct {
				PartyOrder1 *int32 `gorm:"column:party_order_1"`
				PartyOrder2 *int32 `gorm:"column:party_order_2"`
				PartyOrder3 *int32 `gorm:"column:party_order_3"`
			}
			if err := tx.WithContext(ctx).Raw(`
				SELECT party_order_1, party_order_2, party_order_3
				FROM triple_cast_user_basics WHERE user_id = ?
			`, request.AccountID).Scan(&basic).Error; err != nil {
				return err
			}
			if basic.PartyOrder1 == nil || basic.PartyOrder2 == nil || basic.PartyOrder3 == nil {
				return gameplayError(http.StatusBadRequest, "triple_cast_party_selection_invalid")
			}
			orders := []int32{*basic.PartyOrder1, *basic.PartyOrder2, *basic.PartyOrder3}
			for order, sourceOrder := range orders {
				score := int64(0)
				if order == 0 {
					score = request.TotalScore
				}
				parties = append(parties, TripleCastSettlementParty{
					Order: int32(order), SourcePartyOrder: sourceOrder, Score: score, LeaderPosition: 1,
				})
			}
		}
		if len(parties) != 3 {
			return gameplayError(http.StatusBadRequest, "triple_cast_party_scores_invalid")
		}
		seenOrders := make(map[int32]bool, 3)
		totalScore := int64(0)
		for _, party := range parties {
			if party.Order < 0 || party.Order > 2 || party.Score < 0 ||
				party.SourcePartyOrder < 0 || party.SourcePartyOrder > 11 || seenOrders[party.Order] {
				return gameplayError(http.StatusBadRequest, "triple_cast_party_scores_invalid")
			}
			seenOrders[party.Order] = true
			totalScore += party.Score
		}
		if request.TotalScore > 0 && request.TotalScore != totalScore {
			return gameplayError(http.StatusBadRequest, "triple_cast_total_score_invalid")
		}
		sort.Slice(parties, func(i, j int) bool { return parties[i].Order < parties[j].Order })
		class := protocol.LeagueClassTypes(classType)
		var beforeRank *int32
		if membership.BestScore != nil {
			rank, err := s.tripleCastGroupRankForScore(
				ctx, tx, master.Id, membership.GroupID, class, *membership.BestScore,
			)
			if err != nil {
				return err
			}
			beforeRank = &rank
		}
		isHighScore := membership.BestScore == nil || totalScore > *membership.BestScore
		bestScore := totalScore
		if membership.BestScore != nil && totalScore <= *membership.BestScore {
			bestScore = *membership.BestScore
		}
		updates := make([]protocol.IDataObjectUnion, 0, 30)
		if isHighScore {
			if err := tx.WithContext(ctx).Exec(`
				DELETE FROM triple_cast_high_score_parties
				WHERE user_id = ? AND triple_cast_master_id = ?
			`, request.AccountID, master.Id).Error; err != nil {
				return err
			}
			partyUpdates, err := s.settleTripleCastHighScoreParties(
				ctx, tx, request.AccountID, master, parties, request.Difficulty, completedAt,
			)
			if err != nil {
				return err
			}
			updates = append(updates, partyUpdates...)
			if err := tx.WithContext(ctx).Exec(`
				UPDATE triple_cast_group_members
				SET best_score = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND triple_cast_master_id = ?
			`, totalScore, completedAt, request.AccountID, master.Id).Error; err != nil {
				return err
			}
		}
		groupProtocolID := membership.GroupID
		if membership.ProtocolGroupID > 0 {
			groupProtocolID = membership.ProtocolGroupID
		}
		updates = append([]protocol.IDataObjectUnion{{
			Value: &protocol.TripleCastGroupMember{
				TripleCastGroupId:  groupProtocolID,
				TripleCastMasterId: master.Id,
				BestScore:          &bestScore,
			},
		}}, updates...)
		afterRank, err := s.tripleCastGroupRankForScore(
			ctx, tx, master.Id, membership.GroupID, class, bestScore,
		)
		if err != nil {
			return err
		}
		var scores []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT m.best_score
			FROM triple_cast_group_members m
			LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
			WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
			  AND COALESCE(b.current_class_type, ?) = ?
			  AND m.best_score IS NOT NULL
		`, master.Id, membership.GroupID, int32(protocol.LeagueClassTypes_Rookie),
			int32(class)).Scan(&scores).Error; err != nil {
			return err
		}
		borders := gameplayCalculateTripleCastBorders(s.masterDB(), master, class, scores)
		completedTime := time.UnixMilli(completedAt).UTC()
		outcome = &TripleCastSettlementResult{
			Result: &protocol.LeagueResult{
				BeforeGroupRanking:    beforeRank,
				AfterGroupRanking:     afterRank,
				LowestUpBorderScore:   borders.UpScore,
				LowestKeepBorderScore: borders.KeepScore,
				EnrolledGroupNumber:   membership.GroupNumber,
				IsInCounting: !completedTime.Before(schedule.CountingStartAt) &&
					completedTime.Before(schedule.DisplayEndAt),
			},
			IsHighScore: isHighScore,
			Updates:     updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}
