package gameplay

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// MultiRoom Detail and Search Helpers ///////////////////

func gameplayMultiRoomRateString(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func gameplayMultiRoomMemberHasRecord(
	member gameplayMultiRoomMember,
	playMode protocol.MultiRoomPlayModes,
) bool {
	if playMode == protocol.MultiRoomPlayModes_Score {
		return member.BestScore != nil
	}
	return member.BestAchievementRate != nil
}

func gameplayMultiRoomMemberRank(
	members []gameplayMultiRoomMember,
	member gameplayMultiRoomMember,
	playMode protocol.MultiRoomPlayModes,
) int32 {
	rank := int32(1)
	for _, other := range members {
		if !gameplayMultiRoomMemberHasRecord(other, playMode) {
			continue
		}
		if playMode == protocol.MultiRoomPlayModes_Score {
			if other.BestScore != nil && member.BestScore != nil && *other.BestScore > *member.BestScore {
				rank++
			}
		} else if other.BestAchievementRate != nil && member.BestAchievementRate != nil &&
			*other.BestAchievementRate > *member.BestAchievementRate {
			rank++
		}
	}
	return rank
}

// GetMultiRoomDetail loads multi-room detail and member rankings by room hash.
func (s *GameplayModesService) GetMultiRoomDetail(
	ctx context.Context,
	accountID int64,
	hashedRoomID string,
) (*protocol.MultiRoomDetailResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedRoomID = strings.TrimSpace(hashedRoomID)
	if hashedRoomID == "" {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_id_required")
	}
	var room gameplayMultiRoomRow
	result := s.d.DB.WithContext(ctx).Raw(`
		SELECT id, hashed_multi_room_id, owner_user_id, room_name,
		       password, can_join_max_member, start_date, end_date,
		       play_mode, live_master_id_1, live_master_id_2, live_master_id_3,
		       released, joined_member_count, created_at, updated_at
		FROM multi_rooms WHERE hashed_multi_room_id = ?
	`, hashedRoomID).Scan(&room)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	var members []gameplayMultiRoomMember
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, m.is_owner,
		       a.id AS user_id, a.public_user_id, p.display_name AS user_name,
		       p.trophy_master_id AS trophy_master_id_1,
		       p.trophy_master_id_2, p.trophy_master_id_3,
		       COALESCE(c.character_master_id, p.icon_master_id, 0) AS main_character_master_id,
		       COALESCE(c.level, 0) AS main_character_level,
		       COALESCE(c.display_awakening_status, false) AS character_display_awakening_status,
		       COALESCE(p.icon_frame_master_id, 0) AS icon_frame_master_id,
		       ur.best_score, ur.best_achievement_rate, COALESCE(ur.challenge_count, 0) AS challenge_count,
		       ur.best_recorded_at, COALESCE(ur.perfect_star, 0) AS perfect_star,
		       COALESCE(ur.perfect, 0) AS perfect, COALESCE(ur.great, 0) AS great,
		       COALESCE(ur.good, 0) AS good, COALESCE(ur.bad, 0) AS bad,
		       COALESCE(ur.miss, 0) AS miss
		FROM multi_room_members m
		JOIN auth_accounts a ON a.id = m.user_id
		JOIN user_profiles p ON p.user_id = m.user_id
		LEFT JOIN character_instances c
		  ON c.user_id = m.user_id AND c.protocol_object_id = p.main_u_character_id
		LEFT JOIN multi_room_user_results ur
		  ON ur.room_id = m.room_id AND ur.user_id = m.user_id
		WHERE m.room_id = ?
		ORDER BY m.is_owner DESC, m.joined_at, m.id
	`, room.ID).Scan(&members).Error; err != nil {
		return nil, err
	}
	playMode := protocol.MultiRoomPlayModes(room.PlayMode)
	sort.SliceStable(members, func(i, j int) bool {
		left, right := members[i], members[j]
		leftHas, rightHas := gameplayMultiRoomMemberHasRecord(left, playMode),
			gameplayMultiRoomMemberHasRecord(right, playMode)
		if leftHas != rightHas {
			return leftHas
		}
		if leftHas {
			leftRank := gameplayMultiRoomMemberRank(members, left, playMode)
			rightRank := gameplayMultiRoomMemberRank(members, right, playMode)
			if leftRank != rightRank {
				return leftRank < rightRank
			}
		}
		if left.IsOwner != right.IsOwner {
			return left.IsOwner
		}
		return left.AccountID < right.AccountID
	})
	rankings := make([]*protocol.MultiRoomRanking, 0, len(members))
	for _, member := range members {
		hasRecord := gameplayMultiRoomMemberHasRecord(member, playMode)
		rank := int32(0)
		if hasRecord {
			rank = gameplayMultiRoomMemberRank(members, member, playMode)
		}
		var score *int64
		var rate *string
		if playMode == protocol.MultiRoomPlayModes_Score {
			score = member.BestScore
		} else if member.BestAchievementRate != nil {
			value := gameplayMultiRoomRateString(*member.BestAchievementRate)
			rate = &value
		}
		var bestRecordDate *time.Time
		if member.BestRecordedAt != nil {
			value := time.UnixMilli(*member.BestRecordedAt).UTC()
			bestRecordDate = &value
		}
		var note *protocol.NoteResult
		if hasRecord {
			note = &protocol.NoteResult{
				PerfectStar: member.PerfectStar, Perfect: member.Perfect, Great: member.Great,
				Good: member.Good, Bad: member.Bad, Miss: member.Miss,
			}
		}
		rankings = append(rankings, &protocol.MultiRoomRanking{
			UserId:                            strconv.FormatInt(member.PublicUserID, 10),
			Rank:                              rank,
			IsOwner:                           member.IsOwner,
			Score:                             score,
			TotalAchievementRatePercentRecord: rate,
			BestRecordChallengeCount:          member.ChallengeCount,
			BestRecordDate:                    bestRecordDate,
			UserProfile:                       gameplayMultiRoomSharedProfile(member.gameplayMultiRoomProfile),
			PartyInfo:                         nil,
			NoteResult:                        note,
		})
	}
	password := ""
	if room.OwnerUserID == accountID {
		password = room.Password
	}
	return &protocol.MultiRoomDetailResult{
		MultiRoomInformationResult: gameplayMultiRoomInformation(room, room.JoinedMemberCount),
		MultiRoomRankings:          rankings,
		IsFinished:                 room.Released || room.EndDate <= s.nowMs(),
		Password:                   password,
	}, nil
}

// ListMultiRooms lists active public multi-rooms visible to a user.
func (s *GameplayModesService) ListMultiRooms(
	ctx context.Context,
	accountID int64,
) (*MultiRoomListOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	now := s.nowMs()
	var outcome *MultiRoomListOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		expired := tx.WithContext(ctx).Exec(`
			UPDATE multi_rooms
			SET released = true, updated_at = ?, revision = revision + 1
			WHERE owner_user_id = ? AND NOT released AND end_date <= ?
		`, now, accountID, now)
		if expired.Error != nil {
			return expired.Error
		}
		var cleared *protocol.MultiRoomBasic
		if expired.RowsAffected > 0 {
			var err error
			cleared, err = s.clearMultiRoomOwnerBasic(ctx, tx, accountID, now)
			if err != nil {
				return err
			}
		}
		var rows []gameplayMultiRoomRow
		if err := tx.WithContext(ctx).Raw(`
			SELECT r.id, r.hashed_multi_room_id, r.owner_user_id, r.room_name,
			       r.password, r.can_join_max_member, r.start_date, r.end_date,
			       r.play_mode, r.live_master_id_1, r.live_master_id_2, r.live_master_id_3,
			       r.released, r.joined_member_count, r.created_at, r.updated_at,
			       (SELECT COUNT(*) FROM multi_room_members m WHERE m.room_id = r.id) AS joined_count
			FROM multi_rooms r
			WHERE NOT r.released AND r.end_date > ?
			ORDER BY CASE
				WHEN r.owner_user_id = ? THEN 0
				WHEN EXISTS (
					SELECT 1 FROM multi_room_members m
					WHERE m.room_id = r.id AND m.user_id = ?
				) THEN 1
				ELSE 2
			END, r.updated_at DESC, r.id DESC
			LIMIT ?
		`, now, accountID, accountID, gameplayMultiRoomListLimit).Scan(&rows).Error; err != nil {
			return err
		}
		rooms := make([]*protocol.MultiRoomInformationResult, 0, len(rows))
		for _, row := range rows {
			var joinedCount int32
			if err := tx.WithContext(ctx).Raw(`
				SELECT COUNT(*) FROM multi_room_members WHERE room_id = ?
			`, row.ID).Scan(&joinedCount).Error; err != nil {
				return err
			}
			rooms = append(rooms, gameplayMultiRoomInformation(row, joinedCount))
		}
		outcome = &MultiRoomListOutcome{Rooms: rooms, ClearedBasic: cleared}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

// SearchMultiRooms searches multi-rooms by room hash or live master ID.
func (s *GameplayModesService) SearchMultiRooms(
	ctx context.Context,
	accountID int64,
	hashedRoomID string,
	liveMasterID *int64,
) ([]*protocol.MultiRoomInformationResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedRoomID = strings.TrimSpace(hashedRoomID)
	now := s.nowMs()
	query := `
		SELECT r.id, r.hashed_multi_room_id, r.owner_user_id, r.room_name,
		       r.password, r.can_join_max_member, r.start_date, r.end_date,
		       r.play_mode, r.live_master_id_1, r.live_master_id_2, r.live_master_id_3,
		       r.released, r.joined_member_count, r.created_at, r.updated_at
		FROM multi_rooms r
		WHERE NOT r.released AND r.end_date > ?
	`
	args := []any{now}
	if hashedRoomID != "" {
		query += ` AND r.hashed_multi_room_id = ?`
		args = append(args, hashedRoomID)
	}
	if liveMasterID != nil && *liveMasterID > 0 {
		query += ` AND (r.live_master_id_1 = ? OR r.live_master_id_2 = ? OR r.live_master_id_3 = ?)`
		args = append(args, *liveMasterID, *liveMasterID, *liveMasterID)
	}
	query += `
		ORDER BY CASE
			WHEN r.owner_user_id = ? THEN 0
			WHEN EXISTS (
				SELECT 1 FROM multi_room_members m
				WHERE m.room_id = r.id AND m.user_id = ?
			) THEN 1
			ELSE 2
		END, r.updated_at DESC, r.id DESC
		LIMIT ?
	`
	args = append(args, accountID, accountID, gameplayMultiRoomSearchLimit)
	var rows []gameplayMultiRoomRow
	if err := s.d.DB.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.MultiRoomInformationResult, 0, len(rows))
	for _, row := range rows {
		var joinedCount int32
		if err := s.d.DB.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members WHERE room_id = ?
		`, row.ID).Scan(&joinedCount).Error; err != nil {
			return nil, err
		}
		out = append(out, gameplayMultiRoomInformation(row, joinedCount))
	}
	return out, nil
}
