package gameplay

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// League Live Settlement ///////////////////

// LeaguePartySettlement describes a league party clear to settle.
type LeaguePartySettlement struct {
	AccountID         int64
	LeagueMasterID    int64
	Score             int64
	Difficulty        protocol.MusicDifficulties
	PartySnapshotJSON string
	CompletedAtMs     int64
}

// LeagueSettlementResult summarizes a league settlement outcome.
type LeagueSettlementResult struct {
	Result  *protocol.LeagueResult
	Rewards []*protocol.ReceivedThing
	Updates []protocol.IDataObjectUnion
}

func (s *GameplayModesService) attachLeagueSnapshotProtocolIDs(
	ctx context.Context,
	tx *gorm.DB,
	enrollment *gameplayLeagueEnrollment,
	snapshot *gameplayLeagueSnapshot,
) (*gameplayLeagueSnapshot, error) {
	if snapshot == nil {
		return nil, nil
	}
	var previous struct {
		ProtocolObjectID      int64   `json:"ProtocolObjectId"`
		SlotProtocolObjectIDs []int64 `json:"SlotProtocolObjectIds"`
	}
	hasPrevious := false
	if enrollment.StateJSON != nil && strings.TrimSpace(*enrollment.StateJSON) != "" {
		var parsed struct {
			ProtocolObjectID      int64   `json:"ProtocolObjectId"`
			SlotProtocolObjectIDs []int64 `json:"SlotProtocolObjectIds"`
		}
		if err := json.Unmarshal([]byte(*enrollment.StateJSON), &parsed); err == nil {
			previous = parsed
			hasPrevious = true
		}
	}
	partyID := int64(0)
	if hasPrevious && previous.ProtocolObjectID > 0 {
		partyID = previous.ProtocolObjectID
	} else {
		var err error
		partyID, err = db.NextProtocolObjectID(ctx, tx)
		if err != nil {
			return nil, err
		}
	}
	slotIDs := make([]int64, 5)
	if hasPrevious && len(previous.SlotProtocolObjectIDs) == 5 {
		for index, id := range previous.SlotProtocolObjectIDs {
			if id <= 0 {
				slotIDs = nil
				break
			}
			slotIDs[index] = id
		}
	}
	if len(slotIDs) != 5 {
		slotIDs = make([]int64, 5)
		for index := range slotIDs {
			id, err := db.NextProtocolObjectID(ctx, tx)
			if err != nil {
				return nil, err
			}
			slotIDs[index] = id
		}
	}
	copySnapshot := *snapshot
	copySnapshot.Version = 2
	copySnapshot.ProtocolObjectID = partyID
	copySnapshot.SlotProtocolObjectIDs = slotIDs
	return &copySnapshot, nil
}

func (s *GameplayModesService) leagueHighScoreUpdates(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	enrollment *gameplayLeagueEnrollment,
	snapshot *gameplayLeagueSnapshot,
	bestScore int64,
) ([]protocol.IDataObjectUnion, error) {
	if snapshot == nil || snapshot.ProtocolObjectID <= 0 ||
		len(snapshot.SlotProtocolObjectIDs) != 5 || len(snapshot.Slots) != 5 {
		return []protocol.IDataObjectUnion{}, nil
	}
	var userName string
	if err := tx.WithContext(ctx).Raw(`
		SELECT display_name FROM user_profiles WHERE user_id = ?
	`, accountID).Scan(&userName).Error; err != nil {
		return nil, err
	}
	slots := make([]*protocol.LeagueHighScorePartySlot, 0, 5)
	orderedSlots := append([]*protocol.LeaguePartySlotResult(nil), snapshot.Slots...)
	sort.SliceStable(orderedSlots, func(i, j int) bool {
		return orderedSlots[i].Position < orderedSlots[j].Position
	})
	for index, source := range orderedSlots {
		status := &protocol.Status{}
		if source.CurrentStatus != nil {
			status.Vocal = source.CurrentStatus.Vocal
			status.Expression = source.CurrentStatus.Expression
			status.Concentration = source.CurrentStatus.Concentration
			status.TotalStatus = status.Vocal + status.Expression + status.Concentration
		}
		slots = append(slots, &protocol.LeagueHighScorePartySlot{
			Id:                              snapshot.SlotProtocolObjectIDs[index],
			LeagueHighScorePartyId:          snapshot.ProtocolObjectID,
			Position:                        source.Position,
			CharacterMasterId:               source.CharacterMasterId,
			CharacterLevel:                  source.CharacterLevel,
			PosterMasterId:                  source.PosterMasterId,
			PosterLevel:                     source.PosterLevel,
			PosterBreakthroughPhase:         source.PosterBreakthroughPhase,
			AccessoryMasterId:               source.AccessoryMasterId,
			AccessoryLevel:                  source.AccessoryLevel,
			CurrentStatus:                   status,
			CharacterTalentStage:            source.CharacterTalentStage,
			CharacterAwakeningPhase:         source.CharacterAwakeningPhase,
			CharacterDisplayAwakeningStatus: source.CharacterDisplayAwakeningStatus,
		})
	}
	party := &protocol.LeagueHighScoreParty{
		Id:             snapshot.ProtocolObjectID,
		LeagueMasterId: enrollment.LeagueMasterID,
		HighScore:      bestScore,
		ClassType:      enrollment.ClassType,
		Difficulty:     snapshot.Difficulty,
		LeagueGroupId:  enrollment.GroupID,
		Slots:          slots,
		UserName:       userName,
		ActingAbility:  snapshot.ActingAbility,
		LeaderPosition: snapshot.LeaderPosition,
	}
	updates := make([]protocol.IDataObjectUnion, 0, 6)
	updates = append(updates, protocol.IDataObjectUnion{Value: party})
	for _, slot := range slots {
		updates = append(updates, protocol.IDataObjectUnion{Value: slot})
	}
	return updates, nil
}

// SettleLeague settles a league live result, persisting scores and rewards.
func (s *GameplayModesService) SettleLeague(
	ctx context.Context,
	request LeaguePartySettlement,
) (*LeagueSettlementResult, error) {
	if request.AccountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if request.Score < 0 {
		return nil, gameplayError(http.StatusBadRequest, "league_score_invalid")
	}
	md := s.masterDB()
	league, err := gameplayFindLeagueMaster(md, request.LeagueMasterID)
	if err != nil {
		return nil, err
	}
	completedAt := request.CompletedAtMs
	if completedAt <= 0 {
		completedAt = s.nowMs()
	}
	var outcome *LeagueSettlementResult
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		enrollment, err := s.ensureLeagueEnrollment(ctx, tx, request.AccountID, league, completedAt)
		if err != nil {
			return err
		}
		class, err := gameplayLeagueClassDefinition(md, league, enrollment.ClassType)
		if err != nil {
			return err
		}
		var beforeRank *int32
		if enrollment.BestScore != nil {
			score := *enrollment.BestScore
			rank, err := s.leagueRankForScore(
				ctx, tx, enrollment.LeagueMasterID, enrollment.GroupID, score,
			)
			if err != nil {
				return err
			}
			beforeRank = &rank
		}
		isNewBest := enrollment.BestScore == nil || request.Score > *enrollment.BestScore
		var snapshot *gameplayLeagueSnapshot
		if isNewBest {
			if strings.TrimSpace(request.PartySnapshotJSON) != "" {
				var parsed gameplayLeagueSnapshot
				if err := json.Unmarshal([]byte(request.PartySnapshotJSON), &parsed); err != nil ||
					len(parsed.Slots) != 5 {
					return gameplayError(http.StatusInternalServerError, "league_party_snapshot_invalid")
				}
				snapshot = &parsed
			}
			if snapshot != nil {
				if request.Difficulty != protocol.MusicDifficulties_None {
					snapshot.Difficulty = request.Difficulty
				}
				snapshot, err = s.attachLeagueSnapshotProtocolIDs(ctx, tx, enrollment, snapshot)
				if err != nil {
					return err
				}
			}
		}
		bestScore := request.Score
		if enrollment.BestScore != nil && request.Score <= *enrollment.BestScore {
			bestScore = *enrollment.BestScore
		}
		var snapshotJSON *string
		if snapshot != nil {
			encoded, err := json.Marshal(snapshot)
			if err != nil {
				return err
			}
			value := string(encoded)
			snapshotJSON = &value
		}
		if err := tx.WithContext(ctx).Exec(`
			UPDATE league_states
			SET play_count = play_count + 1,
			    score = CASE WHEN best_score IS NULL OR ? > best_score THEN ? ELSE best_score END,
			    best_score = CASE WHEN best_score IS NULL OR ? > best_score THEN ? ELSE best_score END,
			    state_json = CASE WHEN best_score IS NULL OR ? > best_score
			                      THEN ?::jsonb ELSE state_json END,
			    participated_at = COALESCE(participated_at, ?),
			    updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND league_master_id = ?
			  AND season_key = ? AND group_id = ?
		`, request.Score, request.Score, request.Score, request.Score, request.Score,
			snapshotJSON, completedAt, completedAt, request.AccountID, league.Id,
			enrollment.SeasonKey, enrollment.GroupID).Error; err != nil {
			return err
		}
		enrollment.BestScore = &bestScore
		if enrollment.ParticipatedAt == nil {
			enrollment.ParticipatedAt = &completedAt
		}
		afterRank, err := s.leagueRankForScore(
			ctx, tx, enrollment.LeagueMasterID, enrollment.GroupID, bestScore,
		)
		if err != nil {
			return err
		}
		borders, err := s.calculateLeagueBorders(ctx, tx, enrollment, class)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{
			Value: &protocol.LeagueGroupMember{
				LeagueGroupId:  enrollment.GroupID,
				LeagueMasterId: enrollment.LeagueMasterID,
				BestScore:      enrollment.BestScore,
			},
		}}
		if isNewBest && snapshot != nil {
			highScoreUpdates, err := s.leagueHighScoreUpdates(
				ctx, tx, request.AccountID, enrollment, snapshot, bestScore,
			)
			if err != nil {
				return err
			}
			updates = append(updates, highScoreUpdates...)
		}
		playRewards := gameplayLeaguePlayRewards(md, league.Id)
		grantUpdates, _, err := s.grantRewards(
			ctx, tx, request.AccountID, playRewards, completedAt, 0,
		)
		if err != nil {
			return err
		}
		updates = append(updates, grantUpdates...)
		countingStart := gameplayMasterJstInstant(league.CountingStartAt)
		displayEnd := gameplayMasterJstInstant(league.DisplayEndAt)
		completedTime := time.UnixMilli(completedAt).UTC()
		outcome = &LeagueSettlementResult{
			Result: &protocol.LeagueResult{
				BeforeGroupRanking:    beforeRank,
				AfterGroupRanking:     afterRank,
				LowestUpBorderScore:   borders.UpScore,
				LowestKeepBorderScore: borders.KeepScore,
				EnrolledGroupNumber:   enrollment.GroupNumber,
				IsInCounting:          !completedTime.Before(countingStart) && completedTime.Before(displayEnd),
			},
			Rewards: gameplayReceivedThings(playRewards),
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}
