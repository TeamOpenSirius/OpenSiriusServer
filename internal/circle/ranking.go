package circle

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Circle Rankings ///////////////////

// GetCircleRanking returns the current member support-point ranking.
func (c *Service) GetCircleRanking(
	ctx context.Context,
	userID int64,
	period circleRankingPeriod,
) (*protocol.RawRankingResult, error) {
	member, circle, err := c.findCircleMembership(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if member == nil || circle == nil {
		return &protocol.RawRankingResult{
			RawRanking:   []*protocol.RawRanking{},
			UserProfiles: []*protocol.SharedUserProfile{},
		}, nil
	}
	now := c.Clock.NowUTC().In(core.JST)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, core.JST)
	var start time.Time
	switch period {
	case CircleRankingDaily:
		start = today
	case CircleRankingWeekly:
		offset := (int(now.Weekday()) + 6) % 7
		start = today.AddDate(0, 0, -offset)
	case CircleRankingMonthly:
		start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, core.JST)
	default:
		start = today
	}
	end := today.AddDate(0, 0, 1)
	var pointRows []struct {
		UserID int64 `gorm:"column:user_id"`
		Points int64 `gorm:"column:points"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT user_id, SUM(points)::bigint AS points
		FROM circle_support_daily_points
		WHERE circle_id = ? AND day_started_at >= ? AND day_started_at < ?
		GROUP BY user_id
	`, circle.ID, start.UnixMilli(), end.UnixMilli()).Scan(&pointRows).Error; err != nil {
		return nil, err
	}
	points := make(map[int64]int64, len(pointRows))
	for _, row := range pointRows {
		points[row.UserID] = row.Points
	}
	var members []struct {
		AccountID       int64  `gorm:"column:account_id"`
		PublicUserID    int64  `gorm:"column:public_user_id"`
		DisplayName     string `gorm:"column:display_name"`
		TrophyMasterID  *int64 `gorm:"column:trophy_master_id"`
		TrophyMasterID2 *int64 `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3 *int64 `gorm:"column:trophy_master_id_3"`
		MainUCharacter  int64  `gorm:"column:main_u_character_id"`
		IconMasterID    *int64 `gorm:"column:icon_master_id"`
		IconFrameID     *int64 `gorm:"column:icon_frame_master_id"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT a.id AS account_id, a.public_user_id, p.display_name,
		       p.trophy_master_id, p.trophy_master_id_2, p.trophy_master_id_3,
		       p.main_u_character_id, p.icon_master_id, p.icon_frame_master_id
		FROM circle_members m
		JOIN auth_accounts a ON a.id = m.user_id AND a.status = 0
		JOIN user_profiles p ON p.user_id = m.user_id
		WHERE m.circle_id = ? AND m.is_active
	`, circle.ID).Scan(&members).Error; err != nil {
		return nil, err
	}
	var characters []struct {
		UserID            int64 `gorm:"column:user_id"`
		CharacterMasterID int64 `gorm:"column:character_master_id"`
		Level             int32 `gorm:"column:level"`
		DisplayAwakening  bool  `gorm:"column:display_awakening_status"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT ci.user_id, ci.character_master_id, ci.level,
		       ci.display_awakening_status
		FROM character_instances ci
		JOIN circle_members m ON m.user_id = ci.user_id
		JOIN user_profiles p ON p.user_id = ci.user_id
		WHERE m.circle_id = ? AND m.is_active
		  AND ci.protocol_object_id = p.main_u_character_id
	`, circle.ID).Scan(&characters).Error; err != nil {
		return nil, err
	}
	charactersByUser := make(map[int64]struct {
		characterMasterID int64
		level             int32
		displayAwakening  bool
	}, len(characters))
	for _, character := range characters {
		charactersByUser[character.UserID] = struct {
			characterMasterID int64
			level             int32
			displayAwakening  bool
		}{
			characterMasterID: character.CharacterMasterID,
			level:             character.Level,
			displayAwakening:  character.DisplayAwakening,
		}
	}
	sort.Slice(members, func(i, j int) bool {
		pi, pj := points[members[i].AccountID], points[members[j].AccountID]
		if pi != pj {
			return pi > pj
		}
		return members[i].PublicUserID < members[j].PublicUserID
	})
	rawRanking := make([]*protocol.RawRanking, 0, len(members))
	profiles := make([]*protocol.SharedUserProfile, 0, len(members))
	for index, member := range members {
		mainCharacterMasterID := int64(0)
		mainCharacterLevel := int32(0)
		displayAwakening := false
		if character, exists := charactersByUser[member.AccountID]; exists {
			mainCharacterMasterID = character.characterMasterID
			mainCharacterLevel = character.level
			displayAwakening = character.displayAwakening
		} else if member.IconMasterID != nil {
			mainCharacterMasterID = *member.IconMasterID
		}
		iconFrameID := int64(190001)
		if member.IconFrameID != nil {
			iconFrameID = *member.IconFrameID
		}
		userId := strconv.FormatInt(member.PublicUserID, 10)
		rawRanking = append(rawRanking, &protocol.RawRanking{
			Rank:   int32(index + 1),
			Point:  int32(points[member.AccountID]),
			UserId: userId,
		})
		profiles = append(profiles, &protocol.SharedUserProfile{
			UserId:                          userId,
			UserName:                        member.DisplayName,
			TrophyMasterId1:                 cloneOptionalInt64(member.TrophyMasterID),
			TrophyMasterId2:                 cloneOptionalInt64(member.TrophyMasterID2),
			TrophyMasterId3:                 cloneOptionalInt64(member.TrophyMasterID3),
			MainMCharacterId:                mainCharacterMasterID,
			MainCharacterLevel:              mainCharacterLevel,
			CharacterDisplayAwakeningStatus: displayAwakening,
			IconFrameMasterId:               iconFrameID,
		})
	}
	return &protocol.RawRankingResult{
		RawRanking:   rawRanking,
		UserProfiles: profiles,
	}, nil
}
