package gameplay

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// League Enrollment and Lifecycle ///////////////////

type gameplayLeagueEnrollment struct {
	AccountID          int64
	PublicUserID       int64
	ClassType          protocol.LeagueClassTypes
	BestClassType      protocol.LeagueClassTypes
	StarEnrollCount    int32
	DaiStarEnrollCount int32
	LeagueMasterID     int64
	SeasonMasterID     int64
	SeasonKey          string
	GroupID            int64
	GroupNumber        int32
	BestScore          *int64
	ParticipatedAt     *int64
	Score              int64
	PlayCount          int32
	StateJSON          *string
}

type gameplayLeagueState struct {
	AccountID      int64
	PublicUserID   int64
	ClassType      protocol.LeagueClassTypes
	LeagueMasterID int64
	SeasonKey      string
	GroupID        *int64
	GroupNumber    *int32
	Score          int64
	PlayCount      int32
	BestScore      *int64
	ParticipatedAt *int64
	StateJSON      *string
	EnrolledAt     int64
	UpdatedAt      int64
}

type gameplayLeagueSnapshot struct {
	Version               int                               `json:"Version"`
	ProtocolObjectID      int64                             `json:"ProtocolObjectId"`
	SlotProtocolObjectIDs []int64                           `json:"SlotProtocolObjectIds"`
	Difficulty            protocol.MusicDifficulties        `json:"Difficulty"`
	ActingAbility         int32                             `json:"ActingAbility"`
	LeaderPosition        int32                             `json:"LeaderPosition"`
	Slots                 []*protocol.LeaguePartySlotResult `json:"Slots"`
}

type gameplayLeagueRankingRow struct {
	AccountID      int64   `gorm:"column:account_id"`
	PublicUserID   int64   `gorm:"column:public_user_id"`
	LeagueMasterID int64   `gorm:"column:league_master_id"`
	ClassType      int32   `gorm:"column:class_type"`
	UserName       string  `gorm:"column:user_name"`
	BestScore      int64   `gorm:"column:best_score"`
	Participated   bool    `gorm:"column:participated"`
	ParticipatedAt *int64  `gorm:"column:participated_at"`
	EnrolledAt     int64   `gorm:"column:enrolled_at"`
	UpdatedAt      int64   `gorm:"column:updated_at"`
	StateJSON      *string `gorm:"column:state_json"`
}

type gameplayLeagueRankingMember struct {
	gameplayLeagueRankingRow
	Rank *int32
}

type gameplayLeagueBorders struct {
	UpScore   *int64
	UpRank    *int32
	KeepScore *int64
	KeepRank  *int32
}

func gameplayLeagueMasters(md *protocol.MasterDatabase) []*protocol.LeagueMaster {
	if md == nil || md.LeagueMaster == nil {
		return []*protocol.LeagueMaster{}
	}
	out := make([]*protocol.LeagueMaster, 0)
	for _, value := range md.LeagueMaster.All() {
		if value.Id <= 0 || value.MusicMasterId <= 0 ||
			value.LeagueClassGroupMasterId <= 0 || value.LeagueSeasonMasterId <= 0 ||
			value.DisplayStartAt.IsZero() || value.CountingStartAt.IsZero() || value.DisplayEndAt.IsZero() {
			continue
		}
		start := gameplayMasterJstInstant(value.DisplayStartAt)
		counting := gameplayMasterJstInstant(value.CountingStartAt)
		end := gameplayMasterJstInstant(value.DisplayEndAt)
		if !start.Before(end) || counting.After(end) {
			continue
		}
		copyRow := value
		out = append(out, &copyRow)
	}
	sort.Slice(out, func(i, j int) bool {
		left := gameplayMasterJstInstant(out[i].DisplayStartAt)
		right := gameplayMasterJstInstant(out[j].DisplayStartAt)
		if !left.Equal(right) {
			return left.Before(right)
		}
		return out[i].Id < out[j].Id
	})
	return out
}

func gameplaySelectLeagueMaster(md *protocol.MasterDatabase, now time.Time) (*protocol.LeagueMaster, bool) {
	values := gameplayLeagueMasters(md)
	if len(values) == 0 {
		return nil, false
	}
	var active *protocol.LeagueMaster
	for _, value := range values {
		start := gameplayMasterJstInstant(value.DisplayStartAt)
		end := gameplayMasterJstInstant(value.DisplayEndAt)
		if now.Before(start) || !now.Before(end) {
			continue
		}
		if active == nil || start.After(gameplayMasterJstInstant(active.DisplayStartAt)) ||
			(start.Equal(gameplayMasterJstInstant(active.DisplayStartAt)) && value.Id > active.Id) {
			active = value
		}
	}
	if active != nil {
		return active, false
	}
	var fallback *protocol.LeagueMaster
	for _, value := range values {
		start := gameplayMasterJstInstant(value.DisplayStartAt)
		if start.After(now) {
			continue
		}
		if fallback == nil || start.After(gameplayMasterJstInstant(fallback.DisplayStartAt)) ||
			(start.Equal(gameplayMasterJstInstant(fallback.DisplayStartAt)) && value.Id > fallback.Id) {
			fallback = value
		}
	}
	if fallback == nil {
		fallback = values[0]
	}
	return fallback, true
}

func gameplayFindLeagueMaster(md *protocol.MasterDatabase, masterID int64) (*protocol.LeagueMaster, error) {
	for _, value := range gameplayLeagueMasters(md) {
		if value.Id == masterID {
			return value, nil
		}
	}
	return nil, gameplayError(http.StatusNotFound, "league_master_not_found")
}

func gameplayLeagueClassDefinition(
	md *protocol.MasterDatabase,
	league *protocol.LeagueMaster,
	classType protocol.LeagueClassTypes,
) (*protocol.LeagueClassMaster, error) {
	if md == nil || md.LeagueClassGroupMaster == nil || league == nil || classType <= protocol.LeagueClassTypes_None ||
		classType > protocol.LeagueClassTypes_DaiStar {
		return nil, gameplayError(http.StatusInternalServerError, "league_class_definition_missing")
	}
	for _, group := range md.LeagueClassGroupMaster.All() {
		if group.Id != league.LeagueClassGroupMasterId {
			continue
		}
		for _, class := range group.Classes {
			if class != nil && class.LeagueClassGroupMasterId == league.LeagueClassGroupMasterId &&
				class.ClassType == classType {
				return class, nil
			}
		}
	}
	return nil, gameplayError(http.StatusInternalServerError, "league_class_definition_missing")
}

func (s *GameplayModesService) ensureLeagueEnrollment(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	league *protocol.LeagueMaster,
	now int64,
) (*gameplayLeagueEnrollment, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	var publicUserID int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT public_user_id FROM auth_accounts WHERE id = ?
	`, accountID).Scan(&publicUserID).Error; err != nil {
		return nil, err
	}
	if publicUserID <= 0 {
		return nil, gameplayError(http.StatusInternalServerError, "league_account_missing")
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO league_user_basics
			(user_id, current_class_type, best_class_type, star_enroll_count, dai_star_enroll_count,
			 created_at, updated_at, revision)
		VALUES (?, ?, ?, 0, 0, ?, ?, 1)
		ON CONFLICT (user_id) DO NOTHING
	`, accountID, int32(protocol.LeagueClassTypes_Rookie), int32(protocol.LeagueClassTypes_None), now, now).Error; err != nil {
		return nil, err
	}
	var basic struct {
		CurrentClassType               int32  `gorm:"column:current_class_type"`
		BestClassType                  int32  `gorm:"column:best_class_type"`
		StarEnrollCount                int32  `gorm:"column:star_enroll_count"`
		DaiStarEnrollCount             int32  `gorm:"column:dai_star_enroll_count"`
		LastJoinedLeagueSeasonMasterID *int64 `gorm:"column:last_joined_league_season_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT current_class_type, best_class_type, star_enroll_count, dai_star_enroll_count,
		       last_joined_league_season_master_id
		FROM league_user_basics WHERE user_id = ?
	`, accountID).Scan(&basic).Error; err != nil {
		return nil, err
	}
	classType := protocol.LeagueClassTypes(basic.CurrentClassType)
	if classType <= protocol.LeagueClassTypes_None || classType > protocol.LeagueClassTypes_DaiStar {
		return nil, gameplayError(http.StatusInternalServerError, "league_class_invalid")
	}
	seasonKey := strconv.FormatInt(league.LeagueSeasonMasterId, 10)

	var state gameplayLeagueState
	result := tx.WithContext(ctx).Raw(`
		SELECT user_id AS account_id, league_master_id, season_key, group_id, group_number,
		       score, play_count, best_score, participated_at, state_json::text AS state_json,
		       enrolled_at, updated_at
		FROM league_states WHERE user_id = ? AND league_master_id = ?
	`, accountID, league.Id).Scan(&state)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected > 0 && state.SeasonKey == seasonKey && state.GroupID != nil && *state.GroupID > 0 {
		if basic.LastJoinedLeagueSeasonMasterID == nil || *basic.LastJoinedLeagueSeasonMasterID != league.LeagueSeasonMasterId {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE league_user_basics
				SET last_joined_league_season_master_id = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ?
			`, league.LeagueSeasonMasterId, now, accountID).Error; err != nil {
				return nil, err
			}
		}
		groupNumber := int32(0)
		if state.GroupNumber != nil {
			groupNumber = *state.GroupNumber
		}
		return &gameplayLeagueEnrollment{
			AccountID: accountID, PublicUserID: publicUserID, ClassType: classType,
			BestClassType:   protocol.LeagueClassTypes(basic.BestClassType),
			StarEnrollCount: basic.StarEnrollCount, DaiStarEnrollCount: basic.DaiStarEnrollCount,
			LeagueMasterID: league.Id, SeasonMasterID: league.LeagueSeasonMasterId, SeasonKey: seasonKey,
			GroupID: *state.GroupID, GroupNumber: groupNumber, BestScore: state.BestScore,
			ParticipatedAt: state.ParticipatedAt, Score: state.Score, PlayCount: state.PlayCount,
			StateJSON: state.StateJSON,
		}, nil
	}

	var groups []struct {
		ID          int64 `gorm:"column:id"`
		GroupNumber int32 `gorm:"column:group_number"`
		Capacity    int32 `gorm:"column:capacity"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, group_number, capacity
		FROM league_groups
		WHERE league_master_id = ? AND season_key = ? AND class_type = ?
		ORDER BY group_number
	`, league.Id, seasonKey, int32(classType)).Scan(&groups).Error; err != nil {
		return nil, err
	}
	var selectedGroup struct {
		ID          int64
		GroupNumber int32
	}
	for _, group := range groups {
		var count int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM league_states WHERE league_master_id = ? AND group_id = ?
		`, league.Id, group.ID).Scan(&count).Error; err != nil {
			return nil, err
		}
		if count < int64(group.Capacity) {
			selectedGroup.ID = group.ID
			selectedGroup.GroupNumber = group.GroupNumber
			break
		}
	}
	if selectedGroup.ID <= 0 {
		var nextGroupNumber int32
		if err := tx.WithContext(ctx).Raw(`
			SELECT COALESCE(MAX(group_number), 0) + 1
			FROM league_groups WHERE league_master_id = ? AND class_type = ?
		`, league.Id, int32(classType)).Scan(&nextGroupNumber).Error; err != nil {
			return nil, err
		}
		var groupID int64
		if err := tx.WithContext(ctx).Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&groupID).Error; err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO league_groups
				(id, league_master_id, season_key, class_type, group_number, capacity, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 100, ?, ?)
		`, groupID, league.Id, seasonKey, int32(classType), nextGroupNumber, now, now).Error; err != nil {
			return nil, err
		}
		selectedGroup.ID = groupID
		selectedGroup.GroupNumber = nextGroupNumber
	}

	if result.RowsAffected == 0 {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO league_states
				(user_id, league_master_id, league_season_master_id, season_key, class_type,
				 group_id, group_number, score, play_count, enrolled_at, updated_at, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, 1)
		`, accountID, league.Id, league.LeagueSeasonMasterId, seasonKey, int32(classType),
			selectedGroup.ID, selectedGroup.GroupNumber, now, now).Error; err != nil {
			return nil, err
		}
	} else {
		if err := tx.WithContext(ctx).Exec(`
			UPDATE league_states
			SET league_season_master_id = ?, season_key = ?, class_type = ?, group_id = ?,
			    group_number = ?, enrolled_at = CASE WHEN enrolled_at = 0 THEN ? ELSE enrolled_at END,
			    updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND league_master_id = ?
		`, league.LeagueSeasonMasterId, seasonKey, int32(classType), selectedGroup.ID,
			selectedGroup.GroupNumber, now, now, accountID, league.Id).Error; err != nil {
			return nil, err
		}
	}
	if basic.LastJoinedLeagueSeasonMasterID == nil || *basic.LastJoinedLeagueSeasonMasterID != league.LeagueSeasonMasterId {
		if err := tx.WithContext(ctx).Exec(`
			UPDATE league_user_basics
			SET last_joined_league_season_master_id = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ?
		`, league.LeagueSeasonMasterId, now, accountID).Error; err != nil {
			return nil, err
		}
	}
	return &gameplayLeagueEnrollment{
		AccountID: accountID, PublicUserID: publicUserID, ClassType: classType,
		BestClassType:   protocol.LeagueClassTypes(basic.BestClassType),
		StarEnrollCount: basic.StarEnrollCount, DaiStarEnrollCount: basic.DaiStarEnrollCount,
		LeagueMasterID: league.Id, SeasonMasterID: league.LeagueSeasonMasterId, SeasonKey: seasonKey,
		GroupID: selectedGroup.ID, GroupNumber: selectedGroup.GroupNumber,
	}, nil
}

func (s *GameplayModesService) findLeagueState(
	ctx context.Context,
	db *gorm.DB,
	accountID, leagueMasterID int64,
) (*gameplayLeagueState, error) {
	var state gameplayLeagueState
	result := db.WithContext(ctx).Raw(`
		SELECT s.user_id AS account_id, a.public_user_id,
		       COALESCE(b.current_class_type, ?) AS class_type,
		       s.league_master_id, s.season_key, s.group_id,
		       COALESCE(s.group_number, g.group_number) AS group_number,
		       s.score, s.play_count, s.best_score, s.participated_at,
		       s.state_json::text AS state_json, s.enrolled_at, s.updated_at
		FROM league_states s
		JOIN auth_accounts a ON a.id = s.user_id
		LEFT JOIN league_user_basics b ON b.user_id = s.user_id
		LEFT JOIN league_groups g ON g.id = s.group_id
		WHERE s.user_id = ? AND s.league_master_id = ?
	`, int32(protocol.LeagueClassTypes_Rookie), accountID, leagueMasterID).Scan(&state)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &state, nil
}

func (s *GameplayModesService) leagueRankForScore(
	ctx context.Context,
	tx *gorm.DB,
	leagueMasterID, groupID int64,
	score int64,
) (int32, error) {
	var count int64
	err := tx.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM league_states
		WHERE league_master_id = ? AND group_id = ?
		  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
		  AND COALESCE(best_score, score) > ?
	`, leagueMasterID, groupID, score).Scan(&count).Error
	return int32(count + 1), err
}

func (s *GameplayModesService) leagueParticipatedCount(
	ctx context.Context,
	tx *gorm.DB,
	leagueMasterID, groupID int64,
) (int32, error) {
	var count int64
	err := tx.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM league_states
		WHERE league_master_id = ? AND group_id = ?
		  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
	`, leagueMasterID, groupID).Scan(&count).Error
	return int32(count), err
}

func (s *GameplayModesService) leagueScoreAtPosition(
	ctx context.Context,
	tx *gorm.DB,
	leagueMasterID, groupID int64,
	position int32,
) (*int64, error) {
	if position <= 0 {
		return nil, nil
	}
	var score int64
	result := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(s.best_score, s.score) AS score
		FROM league_states s
		JOIN auth_accounts a ON a.id = s.user_id
		WHERE s.league_master_id = ? AND s.group_id = ?
		  AND (s.best_score IS NOT NULL OR s.play_count > 0 OR s.score > 0)
		ORDER BY COALESCE(s.best_score, s.score) DESC, s.participated_at, a.public_user_id
		OFFSET ? LIMIT 1
	`, leagueMasterID, groupID, position-1).Scan(&score)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		value := int64(0)
		return &value, nil
	}
	return &score, nil
}

func (s *GameplayModesService) calculateLeagueBorders(
	ctx context.Context,
	tx *gorm.DB,
	enrollment *gameplayLeagueEnrollment,
	class *protocol.LeagueClassMaster,
) (gameplayLeagueBorders, error) {
	var borders gameplayLeagueBorders
	switch {
	case class.UpUserAmount == nil:
		zeroRank := int32(0)
		zeroScore := int64(0)
		borders.UpRank = &zeroRank
		borders.UpScore = &zeroScore
	case *class.UpUserAmount <= 0:
		borders.UpRank = nil
		borders.UpScore = nil
	default:
		rank := *class.UpUserAmount
		score, err := s.leagueScoreAtPosition(ctx, tx, enrollment.LeagueMasterID, enrollment.GroupID, rank)
		if err != nil {
			return borders, err
		}
		borders.UpRank = &rank
		borders.UpScore = score
	}
	if class.KeepUserAmount == nil || *class.KeepUserAmount <= 0 {
		return borders, nil
	}
	up := int32(0)
	if class.UpUserAmount != nil && *class.UpUserAmount > 0 {
		up = *class.UpUserAmount
	}
	rank := up + *class.KeepUserAmount
	score, err := s.leagueScoreAtPosition(ctx, tx, enrollment.LeagueMasterID, enrollment.GroupID, rank)
	if err != nil {
		return borders, err
	}
	borders.KeepRank = &rank
	borders.KeepScore = score
	return borders, nil
}

func (s *GameplayModesService) advanceLeagueLifecycle(ctx context.Context) error {
	md := s.masterDB()
	values := gameplayLeagueMasters(md)
	if len(values) == 0 {
		return nil
	}
	nowTime := s.nowTime()
	now := nowTime.UnixMilli()
	candidates := make([]*protocol.LeagueMaster, 0)
	for _, value := range values {
		if !gameplayMasterJstInstant(value.CountingStartAt).After(nowTime) {
			candidates = append(candidates, value)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		left := gameplayMasterJstInstant(candidates[i].CountingStartAt)
		right := gameplayMasterJstInstant(candidates[j].CountingStartAt)
		if !left.Equal(right) {
			return left.Before(right)
		}
		return candidates[i].Id < candidates[j].Id
	})
	if len(candidates) == 0 {
		return nil
	}
	return s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		for _, league := range candidates {
			var needsRanking int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT COUNT(*) FROM league_states
				WHERE league_master_id = ? AND rank IS NULL
				  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
			`, league.Id).Scan(&needsRanking).Error; err != nil {
				return err
			}
			if needsRanking > 0 {
				var rows []struct {
					AccountID int64 `gorm:"column:user_id"`
					GroupID   int64 `gorm:"column:group_id"`
					Score     int64 `gorm:"column:score"`
				}
				if err := tx.WithContext(ctx).Raw(`
					SELECT user_id, group_id, COALESCE(best_score, score) AS score
					FROM league_states
					WHERE league_master_id = ?
					  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
					ORDER BY group_id, score DESC
				`, league.Id).Scan(&rows).Error; err != nil {
					return err
				}
				var previousGroup int64
				var previousScore int64
				rank := int32(0)
				position := 0
				for _, row := range rows {
					if row.GroupID != previousGroup {
						previousGroup = row.GroupID
						previousScore = row.Score
						rank = 1
						position = 0
					} else if row.Score != previousScore {
						previousScore = row.Score
						rank = int32(position + 1)
					}
					position++
					if err := tx.WithContext(ctx).Exec(`
						UPDATE league_states SET rank = ?
						WHERE user_id = ? AND league_master_id = ?
					`, rank, row.AccountID, league.Id).Error; err != nil {
						return err
					}
				}
			}
			if !gameplayMasterJstInstant(league.DisplayEndAt).After(nowTime) {
				if err := s.createLeagueHistories(ctx, tx, md, league, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
