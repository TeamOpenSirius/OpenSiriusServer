package gameplay

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// League Ranking and Top Menu ///////////////////

func gameplayLeagueClassChange(
	class *protocol.LeagueClassMaster,
	played bool,
	rank *int32,
) protocol.LeagueClassChangeTypes {
	if !played {
		if class.IsForceDownNotPlayingLeague {
			return protocol.LeagueClassChangeTypes_Down
		}
		return protocol.LeagueClassChangeTypes_Keep
	}
	if class.UpUserAmount == nil {
		return protocol.LeagueClassChangeTypes_Up
	}
	if *class.UpUserAmount > 0 && rank != nil && *rank > 0 && *rank <= *class.UpUserAmount {
		return protocol.LeagueClassChangeTypes_Up
	}
	if class.KeepUserAmount == nil {
		return protocol.LeagueClassChangeTypes_Keep
	}
	keepBorder := int32(0)
	if *class.UpUserAmount > 0 {
		keepBorder = *class.UpUserAmount
	}
	keepBorder += *class.KeepUserAmount
	if rank != nil && *rank > 0 && *rank <= keepBorder {
		return protocol.LeagueClassChangeTypes_Keep
	}
	return protocol.LeagueClassChangeTypes_Down
}

func gameplayLeagueTargetClass(
	current protocol.LeagueClassTypes,
	change protocol.LeagueClassChangeTypes,
) protocol.LeagueClassTypes {
	switch change {
	case protocol.LeagueClassChangeTypes_Up:
		if current < protocol.LeagueClassTypes_DaiStar {
			return current + 1
		}
	case protocol.LeagueClassChangeTypes_Down:
		if current > protocol.LeagueClassTypes_Rookie {
			return current - 1
		}
	}
	return current
}

func (s *GameplayModesService) readLeagueGlobalRank(
	ctx context.Context,
	tx *gorm.DB,
	leagueMasterID, accountID int64,
	classType *protocol.LeagueClassTypes,
) (int32, error) {
	var score *int64
	result := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(best_score, score)
		FROM league_states WHERE league_master_id = ? AND user_id = ?
	`, leagueMasterID, accountID).Scan(&score)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected == 0 || score == nil {
		return 0, nil
	}
	query := `
		SELECT COUNT(*) FROM league_states
		WHERE league_master_id = ?
		  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
		  AND COALESCE(best_score, score) > ?
	`
	args := []any{leagueMasterID, *score}
	if classType != nil {
		query += ` AND class_type = ?`
		args = append(args, int32(*classType))
	}
	var count int64
	if err := tx.WithContext(ctx).Raw(query, args...).Scan(&count).Error; err != nil {
		return 0, err
	}
	return int32(count + 1), nil
}

// GetLeagueTopMenuInformation loads the league top menu state for a user.
func (s *GameplayModesService) GetLeagueTopMenuInformation(
	ctx context.Context,
	accountID int64,
) (*protocol.LeagueTopMenuInformationResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if err := s.advanceLeagueLifecycle(ctx); err != nil {
		return nil, err
	}
	md := s.masterDB()
	nowTime := s.nowTime()
	league, fallback := gameplaySelectLeagueMaster(md, nowTime)
	if league == nil {
		return nil, gameplayError(http.StatusServiceUnavailable, "league_master_unavailable")
	}
	now := nowTime.UnixMilli()
	var result *protocol.LeagueTopMenuInformationResult
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		if !fallback {
			if _, err := s.ensureLeagueEnrollment(ctx, tx, accountID, league, now); err != nil {
				return err
			}
		}
		state, err := s.findLeagueState(ctx, tx, accountID, league.Id)
		if err != nil {
			return err
		}
		participated := state != nil && (state.PlayCount > 0 || state.Score > 0)
		groupRanking := int32(0)
		var groupLowest *int32
		zeroRank := int32(0)
		zeroScore := int64(0)
		borders := gameplayLeagueBorders{UpScore: &zeroScore, UpRank: &zeroRank}
		if state != nil && state.GroupID != nil && *state.GroupID > 0 {
			enrollment := &gameplayLeagueEnrollment{
				AccountID: state.AccountID, PublicUserID: state.PublicUserID,
				ClassType: state.ClassType, LeagueMasterID: league.Id,
				SeasonMasterID: league.LeagueSeasonMasterId, SeasonKey: state.SeasonKey,
				GroupID: *state.GroupID, BestScore: state.BestScore,
				ParticipatedAt: state.ParticipatedAt, Score: state.Score, PlayCount: state.PlayCount,
			}
			class, err := gameplayLeagueClassDefinition(md, league, state.ClassType)
			if err != nil {
				return err
			}
			if participated {
				score := state.Score
				if state.BestScore != nil {
					score = *state.BestScore
				}
				groupRanking, err = s.leagueRankForScore(ctx, tx, league.Id, *state.GroupID, score)
				if err != nil {
					return err
				}
			}
			count, err := s.leagueParticipatedCount(ctx, tx, league.Id, *state.GroupID)
			if err != nil {
				return err
			}
			groupLowest = &count
			borders, err = s.calculateLeagueBorders(ctx, tx, enrollment, class)
			if err != nil {
				return err
			}
		}
		var groupNumber *int32
		if state != nil {
			groupNumber = state.GroupNumber
		}
		result = &protocol.LeagueTopMenuInformationResult{
			DisplayStartAt:         gameplayMasterJstInstant(league.DisplayStartAt),
			CountingStartAt:        gameplayMasterJstInstant(league.CountingStartAt),
			DisplayEndAt:           gameplayMasterJstInstant(league.DisplayEndAt),
			MusicMasterId:          league.MusicMasterId,
			LeagueGroupRanking:     groupRanking,
			UpClassBorderScore:     borders.UpScore,
			UpClassBorderRanking:   borders.UpRank,
			KeepClassBorderScore:   borders.KeepScore,
			KeepClassBorderRanking: borders.KeepRank,
			GroupLowestRank:        groupLowest,
			IsParticipated:         participated,
			EnrolledGroupNumber:    groupNumber,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func gameplayLeagueInt64PtrLess(left, right *int64) bool {
	if left == nil {
		return right != nil
	}
	if right == nil {
		return false
	}
	return *left < *right
}

func gameplayRankLeagueRows(
	rows []gameplayLeagueRankingRow,
	includeNonParticipants bool,
) []gameplayLeagueRankingMember {
	participants := make([]gameplayLeagueRankingRow, 0, len(rows))
	for _, row := range rows {
		if row.Participated {
			participants = append(participants, row)
		}
	}
	sort.SliceStable(participants, func(i, j int) bool {
		left, right := participants[i], participants[j]
		if left.BestScore != right.BestScore {
			return left.BestScore > right.BestScore
		}
		if left.ParticipatedAt == nil || right.ParticipatedAt == nil {
			if left.ParticipatedAt == nil && right.ParticipatedAt != nil {
				return true
			}
			if left.ParticipatedAt != nil && right.ParticipatedAt == nil {
				return false
			}
		} else if *left.ParticipatedAt != *right.ParticipatedAt {
			return *left.ParticipatedAt < *right.ParticipatedAt
		}
		if left.UpdatedAt != right.UpdatedAt {
			return left.UpdatedAt < right.UpdatedAt
		}
		return left.PublicUserID < right.PublicUserID
	})
	ranks := make(map[int64]int32, len(participants))
	previousScore := int64(0)
	rank := int32(0)
	for index, row := range participants {
		if index == 0 || row.BestScore != previousScore {
			rank = int32(index + 1)
			previousScore = row.BestScore
		}
		ranks[row.AccountID] = rank
	}

	ordered := make([]gameplayLeagueRankingRow, 0, len(rows))
	if includeNonParticipants {
		ordered = append(ordered, rows...)
		sort.SliceStable(ordered, func(i, j int) bool {
			left, right := ordered[i], ordered[j]
			if left.Participated != right.Participated {
				return left.Participated
			}
			leftRank, rightRank := ranks[left.AccountID], ranks[right.AccountID]
			if leftRank != rightRank {
				return leftRank < rightRank
			}
			if gameplayLeagueInt64PtrLess(left.ParticipatedAt, right.ParticipatedAt) {
				return true
			}
			if gameplayLeagueInt64PtrLess(right.ParticipatedAt, left.ParticipatedAt) {
				return false
			}
			if left.EnrolledAt != right.EnrolledAt {
				return left.EnrolledAt < right.EnrolledAt
			}
			return left.PublicUserID < right.PublicUserID
		})
	} else {
		ordered = append(ordered, participants...)
		sort.SliceStable(ordered, func(i, j int) bool {
			left, right := ordered[i], ordered[j]
			leftRank, rightRank := ranks[left.AccountID], ranks[right.AccountID]
			if leftRank != rightRank {
				return leftRank < rightRank
			}
			if left.UpdatedAt != right.UpdatedAt {
				return left.UpdatedAt < right.UpdatedAt
			}
			return left.PublicUserID < right.PublicUserID
		})
	}
	out := make([]gameplayLeagueRankingMember, 0, len(ordered))
	for _, row := range ordered {
		member := gameplayLeagueRankingMember{gameplayLeagueRankingRow: row}
		if value, ok := ranks[row.AccountID]; ok && value > 0 {
			copyValue := value
			member.Rank = &copyValue
		}
		out = append(out, member)
	}
	return out
}

func gameplayDecodeLeagueSnapshot(raw *string) *gameplayLeagueSnapshot {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var snapshot gameplayLeagueSnapshot
	if err := json.Unmarshal([]byte(*raw), &snapshot); err != nil {
		return nil
	}
	if snapshot.Version != 1 && snapshot.Version != 2 || len(snapshot.Slots) != 5 {
		return nil
	}
	positions := make(map[int32]bool, 5)
	for _, slot := range snapshot.Slots {
		if slot == nil || slot.SlotPosition < 1 || slot.SlotPosition > 5 {
			return nil
		}
		positions[slot.SlotPosition] = true
	}
	if len(positions) != 5 {
		return nil
	}
	return &snapshot
}

func gameplayValidCharacterRarity(value protocol.CharacterRarities) bool {
	return value >= protocol.CharacterRarities_Rare1 && value <= protocol.CharacterRarities_Rare4
}

func gameplayValidAttribute(value protocol.Attributes) bool {
	return value >= protocol.Attributes_Cute && value <= protocol.Attributes_Cheerful
}

func gameplayValidPossessionRarity(value protocol.PossessionRarities) bool {
	return value >= protocol.PossessionRarities_R && value <= protocol.PossessionRarities_SSR
}

func (s *GameplayModesService) buildLeagueFallbackSnapshot(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) *gameplayLeagueSnapshot {
	var rows []struct {
		Position                int32  `gorm:"column:position"`
		CharacterMasterID       int64  `gorm:"column:character_master_id"`
		CharacterLevel          int32  `gorm:"column:character_level"`
		CharacterTalentStage    int32  `gorm:"column:character_talent_stage"`
		CharacterAwakeningPhase int32  `gorm:"column:character_awakening_phase"`
		DisplayAwakeningStatus  bool   `gorm:"column:display_awakening_status"`
		PosterMasterID          *int64 `gorm:"column:poster_master_id"`
		PosterLevel             *int32 `gorm:"column:poster_level"`
		AccessoryMasterID       *int64 `gorm:"column:accessory_master_id"`
		AccessoryLevel          *int32 `gorm:"column:accessory_level"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT ps.position, COALESCE(c.character_master_id, 0) AS character_master_id,
		       COALESCE(c.level, 0) AS character_level,
		       COALESCE(c.talent_stage, 0) AS character_talent_stage,
		       COALESCE(c.awakening_level, 0) AS character_awakening_phase,
		       COALESCE(c.display_awakening_status, false) AS display_awakening_status,
		       pi.poster_master_id, pi.level AS poster_level,
		       ai.accessory_master_id, ai.level AS accessory_level
		FROM party_slots ps
		JOIN parties p ON p.id = ps.party_id
		LEFT JOIN character_instances c ON c.id = ps.character_instance_id
		LEFT JOIN poster_instances pi ON pi.id = ps.poster_instance_id
		LEFT JOIN accessory_instances ai ON ai.id = ps.accessory_instance_id
		WHERE p.user_id = ? AND p.party_type = 0 AND p.is_active
		ORDER BY ps.position
	`, accountID).Scan(&rows).Error; err != nil {
		return nil
	}
	if len(rows) != 5 {
		return nil
	}
	md := s.masterDB()
	slots := make([]*protocol.LeaguePartySlotResult, 0, 5)
	actingAbility := int32(0)
	for index, row := range rows {
		if row.Position != int32(index+1) {
			return nil
		}
		attribute := protocol.Attributes_Cute
		rarity := protocol.CharacterRarities_Rare1
		var posterRarity *protocol.PossessionRarities
		if row.PosterMasterID != nil && *row.PosterMasterID > 0 && md != nil && md.PosterMaster != nil {
			if poster, ok := md.PosterMaster.Find(*row.PosterMasterID); ok &&
				gameplayValidPossessionRarity(poster.Rarity) {
				value := poster.Rarity
				posterRarity = &value
			}
		}
		var accessoryRarity *protocol.PossessionRarities
		if row.AccessoryMasterID != nil && *row.AccessoryMasterID > 0 && md != nil && md.AccessoryMaster != nil {
			if accessory, ok := md.AccessoryMaster.Find(*row.AccessoryMasterID); ok &&
				gameplayValidPossessionRarity(accessory.Rarity) {
				value := accessory.Rarity
				accessoryRarity = &value
			}
		}
		value := int32(1000 + max(int32(1), row.CharacterLevel)*10)
		var posterBreakthrough *int32
		if row.PosterLevel != nil {
			zero := int32(0)
			posterBreakthrough = &zero
		}
		slots = append(slots, &protocol.LeaguePartySlotResult{
			SlotPosition:                    row.Position,
			Position:                        row.Position,
			CharacterMasterId:               row.CharacterMasterID,
			Attribute:                       attribute,
			CharacterRarity:                 rarity,
			CharacterLevel:                  row.CharacterLevel,
			PosterMasterId:                  row.PosterMasterID,
			PosterRarity:                    posterRarity,
			PosterLevel:                     row.PosterLevel,
			PosterBreakthroughPhase:         posterBreakthrough,
			AccessoryMasterId:               row.AccessoryMasterID,
			AccessoryRarity:                 accessoryRarity,
			AccessoryLevel:                  row.AccessoryLevel,
			CurrentStatus:                   &protocol.SharedStatus{Vocal: value, Expression: value, Concentration: value},
			CharacterTalentStage:            row.CharacterTalentStage,
			CharacterAwakeningPhase:         row.CharacterAwakeningPhase,
			CharacterDisplayAwakeningStatus: row.DisplayAwakeningStatus,
		})
		actingAbility += value * 3
	}
	return &gameplayLeagueSnapshot{
		Version:        1,
		Difficulty:     protocol.MusicDifficulties_None,
		ActingAbility:  actingAbility,
		LeaderPosition: 1,
		Slots:          slots,
	}
}

func (s *GameplayModesService) buildLeagueRankingResults(
	ctx context.Context,
	tx *gorm.DB,
	members []gameplayLeagueRankingMember,
	allowFallback bool,
) ([]*protocol.LeaguePartyAndRankingResult, error) {
	out := make([]*protocol.LeaguePartyAndRankingResult, 0, len(members))
	for _, member := range members {
		snapshot := gameplayDecodeLeagueSnapshot(member.StateJSON)
		if allowFallback && member.Rank != nil && snapshot == nil {
			snapshot = s.buildLeagueFallbackSnapshot(ctx, tx, member.AccountID)
		}
		result := &protocol.LeaguePartyAndRankingResult{
			Rank:           member.Rank,
			UserId:         strconv.FormatInt(member.PublicUserID, 10),
			BestScore:      member.BestScore,
			LeagueMasterId: member.LeagueMasterID,
			ClassType:      protocol.LeagueClassTypes(member.ClassType),
			UserName:       member.UserName,
			Slots:          []*protocol.LeaguePartySlotResult{},
			Difficulty:     protocol.MusicDifficulties_None,
		}
		if snapshot != nil {
			result.ActingAbility = snapshot.ActingAbility
			result.Slots = snapshot.Slots
			result.Difficulty = snapshot.Difficulty
		}
		out = append(out, result)
	}
	return out, nil
}

// GetLeagueGlobalRanking loads global league rankings for a league master.
func (s *GameplayModesService) GetLeagueGlobalRanking(
	ctx context.Context,
	leagueMasterID int64,
) ([]*protocol.LeaguePartyAndRankingResult, error) {
	if _, err := gameplayFindLeagueMaster(s.masterDB(), leagueMasterID); err != nil {
		return nil, err
	}
	var rows []gameplayLeagueRankingRow
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT s.user_id AS account_id, a.public_user_id, s.league_master_id, s.class_type,
		       p.display_name AS user_name, COALESCE(s.best_score, s.score) AS best_score,
		       true AS participated, s.participated_at, s.enrolled_at, s.updated_at,
		       s.state_json::text AS state_json
		FROM league_states s
		JOIN auth_accounts a ON a.id = s.user_id
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.league_master_id = ?
		  AND (s.best_score IS NOT NULL OR s.play_count > 0 OR s.score > 0)
	`, leagueMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	members := gameplayRankLeagueRows(rows, false)
	return s.buildLeagueRankingResults(ctx, s.d.DB, members, false)
}

// GetLeagueGroupRanking loads group league rankings for a league group.
func (s *GameplayModesService) GetLeagueGroupRanking(
	ctx context.Context,
	leagueMasterID, leagueGroupID int64,
) ([]*protocol.LeaguePartyAndRankingResult, error) {
	if _, err := gameplayFindLeagueMaster(s.masterDB(), leagueMasterID); err != nil {
		return nil, err
	}
	var groupCount int64
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM league_groups WHERE id = ? AND league_master_id = ?
	`, leagueGroupID, leagueMasterID).Scan(&groupCount).Error; err != nil {
		return nil, err
	}
	if groupCount == 0 {
		return nil, gameplayError(http.StatusNotFound, "league_group_not_found")
	}
	var rows []gameplayLeagueRankingRow
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT s.user_id AS account_id, a.public_user_id, s.league_master_id, s.class_type,
		       p.display_name AS user_name, COALESCE(s.best_score, s.score) AS best_score,
		       (s.best_score IS NOT NULL OR s.play_count > 0 OR s.score > 0) AS participated,
		       s.participated_at, s.enrolled_at, s.updated_at,
		       s.state_json::text AS state_json
		FROM league_states s
		JOIN auth_accounts a ON a.id = s.user_id
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.league_master_id = ? AND s.group_id = ?
	`, leagueMasterID, leagueGroupID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	members := gameplayRankLeagueRows(rows, true)
	return s.buildLeagueRankingResults(ctx, s.d.DB, members, true)
}

func (s *GameplayModesService) createLeagueHistories(
	ctx context.Context,
	tx *gorm.DB,
	md *protocol.MasterDatabase,
	league *protocol.LeagueMaster,
	now int64,
) error {
	var rows []struct {
		UserID        int64  `gorm:"column:user_id"`
		ClassType     int32  `gorm:"column:class_type"`
		Rank          *int32 `gorm:"column:rank"`
		IsPlayed      bool   `gorm:"column:is_played"`
		BestClassType int32  `gorm:"column:best_class_type"`
		CurrentClass  int32  `gorm:"column:current_class_type"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT s.user_id, s.class_type, s.rank,
		       (s.best_score IS NOT NULL OR s.play_count > 0 OR s.score > 0) AS is_played,
		       b.best_class_type, b.current_class_type
		FROM league_states s
		JOIN league_user_basics b ON b.user_id = s.user_id
		WHERE s.league_master_id = ?
		  AND NOT EXISTS (
		      SELECT 1 FROM league_history_states h
		      WHERE h.user_id = s.user_id AND h.league_master_id = s.league_master_id
		  )
		ORDER BY s.user_id
	`, league.Id).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		classType := protocol.LeagueClassTypes(row.ClassType)
		class, err := gameplayLeagueClassDefinition(md, league, classType)
		if err != nil {
			return err
		}
		change := gameplayLeagueClassChange(class, row.IsPlayed, row.Rank)
		targetClass := gameplayLeagueTargetClass(classType, change)
		firstTime := targetClass > protocol.LeagueClassTypes(row.BestClassType)
		globalRank, allClassRank := int32(0), int32(0)
		if row.IsPlayed {
			globalRank, err = s.readLeagueGlobalRank(ctx, tx, league.Id, row.UserID, &classType)
			if err != nil {
				return err
			}
			allClassRank, err = s.readLeagueGlobalRank(ctx, tx, league.Id, row.UserID, nil)
			if err != nil {
				return err
			}
		}
		var historyCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM league_history_states WHERE user_id = ?
		`, row.UserID).Scan(&historyCount).Error; err != nil {
			return err
		}
		groupRank := int32(0)
		if row.Rank != nil {
			groupRank = *row.Rank
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO league_history_states
				(user_id, league_master_id, league_season_master_id, class_type, history_count,
				 is_played, class_change_type, group_rank, global_rank, all_class_global_rank,
				 is_first_time_enrolled_class, finalized_at, updated_at, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		`, row.UserID, league.Id, league.LeagueSeasonMasterId, int32(classType), historyCount,
			row.IsPlayed, int32(change), groupRank, globalRank, allClassRank, firstTime, now, now).Error; err != nil {
			return err
		}
		if row.CurrentClass == row.ClassType {
			starCount := int32(0)
			daiStarCount := int32(0)
			if targetClass == protocol.LeagueClassTypes_Star {
				starCount = 1
			}
			if targetClass == protocol.LeagueClassTypes_DaiStar {
				daiStarCount = 1
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE league_user_basics
				SET current_class_type = ?, best_class_type = GREATEST(best_class_type, ?),
				    star_enroll_count = star_enroll_count + ?,
				    dai_star_enroll_count = dai_star_enroll_count + ?,
				    updated_at = ?, revision = revision + 1
				WHERE user_id = ?
			`, int32(targetClass), int32(targetClass), starCount, daiStarCount, now, row.UserID).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
