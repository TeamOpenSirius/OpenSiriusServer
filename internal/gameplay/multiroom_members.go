package gameplay

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// MultiRoom Membership, Invitations, and Lists ///////////////////

// JoinMultiRoom joins a multi-room with optional password verification.
func (s *GameplayModesService) JoinMultiRoom(
	ctx context.Context,
	accountID int64,
	request protocol.JoinMultiRoomPayload,
) (*MultiRoomJoinOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedID := strings.TrimSpace(request.HashedRoomId)
	if hashedID == "" {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_id_required")
	}
	now := s.nowMs()
	var outcome *MultiRoomJoinOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var room gameplayMultiRoomRow
		result := tx.WithContext(ctx).Raw(`
			SELECT id, hashed_multi_room_id, owner_user_id, room_name,
			       password, can_join_max_member, start_date, end_date,
			       play_mode, live_master_id_1, live_master_id_2, live_master_id_3,
			       released, joined_member_count, created_at, updated_at
			FROM multi_rooms
			WHERE hashed_multi_room_id = ? AND NOT released AND end_date > ?
		`, hashedID, now).Scan(&room)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinNotFound}
			return nil
		}
		var memberCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members WHERE room_id = ?
		`, room.ID).Scan(&memberCount).Error; err != nil {
			return err
		}
		var already int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members WHERE room_id = ? AND user_id = ?
		`, room.ID, accountID).Scan(&already).Error; err != nil {
			return err
		}
		if already > 0 {
			basic, err := s.ensureMultiRoomBasic(ctx, tx, accountID, now)
			if err != nil {
				return err
			}
			outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinAlreadyJoined, Basic: basic}
			return nil
		}
		if room.Password != "" && room.Password != strings.TrimSpace(request.Password) {
			outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinWrongPassword}
			return nil
		}
		if memberCount >= int64(room.CanJoinMaxMember) {
			outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinFull}
			return nil
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO multi_room_members (room_id, user_id, is_owner, joined_at)
			VALUES (?, ?, false, ?)
		`, room.ID, accountID, now).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			UPDATE multi_rooms
			SET joined_member_count = joined_member_count + 1,
			    updated_at = ?, revision = revision + 1
			WHERE id = ?
		`, now, room.ID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			DELETE FROM multi_room_invites WHERE room_id = ? AND invitee_user_id = ?
		`, room.ID, accountID).Error; err != nil {
			return err
		}
		basic, err := s.ensureMultiRoomBasic(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinSuccess, Basic: basic}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

// ReleaseMultiRoom releases (closes) a multi-room owned by the user.
func (s *GameplayModesService) ReleaseMultiRoom(
	ctx context.Context,
	accountID int64,
	hashedRoomID string,
) (*MultiRoomReleaseOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedRoomID = strings.TrimSpace(hashedRoomID)
	if hashedRoomID == "" {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_id_required")
	}
	now := s.nowMs()
	var outcome *MultiRoomReleaseOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var room gameplayMultiRoomRow
		result := tx.WithContext(ctx).Raw(`
			SELECT id, owner_user_id, released FROM multi_rooms
			WHERE hashed_multi_room_id = ?
		`, hashedRoomID).Scan(&room)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			outcome = &MultiRoomReleaseOutcome{Status: MultiRoomReleaseNotFound}
			return nil
		}
		if room.OwnerUserID != accountID {
			outcome = &MultiRoomReleaseOutcome{Status: MultiRoomReleaseNotOwner}
			return nil
		}
		if !room.Released {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE multi_rooms
				SET released = true, updated_at = ?, revision = revision + 1
				WHERE id = ?
			`, now, room.ID).Error; err != nil {
				return err
			}
		}
		cleared, err := s.clearMultiRoomOwnerBasic(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		outcome = &MultiRoomReleaseOutcome{
			Status: MultiRoomReleaseSuccess, ClearedBasic: cleared,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

// ResignMultiRoom resigns from a joined multi-room.
func (s *GameplayModesService) ResignMultiRoom(
	ctx context.Context,
	accountID int64,
	hashedRoomID string,
) (*MultiRoomResignationOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedRoomID = strings.TrimSpace(hashedRoomID)
	if hashedRoomID == "" {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_id_required")
	}
	now := s.nowMs()
	var outcome *MultiRoomResignationOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var room gameplayMultiRoomRow
		result := tx.WithContext(ctx).Raw(`
			SELECT id, owner_user_id FROM multi_rooms WHERE hashed_multi_room_id = ?
		`, hashedRoomID).Scan(&room)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			outcome = &MultiRoomResignationOutcome{Status: MultiRoomResignationNotFound}
			return nil
		}
		if room.OwnerUserID == accountID {
			outcome = &MultiRoomResignationOutcome{Status: MultiRoomResignationOwnerMustRelease}
			return nil
		}
		var memberCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members
			WHERE room_id = ? AND user_id = ? AND NOT is_owner
		`, room.ID, accountID).Scan(&memberCount).Error; err != nil {
			return err
		}
		if memberCount == 0 {
			outcome = &MultiRoomResignationOutcome{Status: MultiRoomResignationNotMember}
			return nil
		}
		if err := tx.WithContext(ctx).Exec(`
			DELETE FROM multi_room_members
			WHERE room_id = ? AND user_id = ? AND NOT is_owner
		`, room.ID, accountID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			UPDATE multi_rooms
			SET joined_member_count = GREATEST(1, joined_member_count - 1),
			    updated_at = ?, revision = revision + 1
			WHERE id = ? AND joined_member_count > 1
		`, now, room.ID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			DELETE FROM multi_room_invites WHERE room_id = ? AND invitee_user_id = ?
		`, room.ID, accountID).Error; err != nil {
			return err
		}
		outcome = &MultiRoomResignationOutcome{Status: MultiRoomResignationSuccess}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

// InviteMultiRoom invites users to the user's active multi-room.
func (s *GameplayModesService) InviteMultiRoom(
	ctx context.Context,
	accountID int64,
	hashedUserIDs []string,
) (*MultiRoomInviteOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	targets := make([]string, 0, len(hashedUserIDs))
	for _, target := range hashedUserIDs {
		if strings.TrimSpace(target) != "" {
			targets = append(targets, strings.TrimSpace(target))
		}
	}
	if len(targets) == 0 || len(targets) > gameplayMultiRoomInviteLimit {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_invite_targets_invalid")
	}
	now := s.nowMs()
	var outcome *MultiRoomInviteOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var roomID int64
		roomResult := tx.WithContext(ctx).Raw(`
			SELECT r.id
			FROM multi_room_members m
			JOIN multi_rooms r ON r.id = m.room_id
			WHERE m.user_id = ? AND NOT r.released AND r.end_date > ?
			ORDER BY m.is_owner DESC, r.created_at DESC
			LIMIT 1
		`, accountID, now).Scan(&roomID)
		if roomResult.Error != nil {
			return roomResult.Error
		}
		if roomResult.RowsAffected == 0 {
			outcome = &MultiRoomInviteOutcome{Status: MultiRoomInviteNoActiveRoom}
			return nil
		}
		var acceptedIDs []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT CASE
				WHEN f.lower_user_id = ? THEN f.higher_user_id
				ELSE f.lower_user_id
			END AS friend_id
			FROM social_friendships f
			WHERE f.status = ? AND (f.lower_user_id = ? OR f.higher_user_id = ?)
			  AND NOT EXISTS (
				SELECT 1 FROM social_blocks b
				WHERE (b.user_id = ? AND b.blocked_user_id =
					CASE WHEN f.lower_user_id = ? THEN f.higher_user_id ELSE f.lower_user_id END)
				   OR (b.user_id =
					CASE WHEN f.lower_user_id = ? THEN f.higher_user_id ELSE f.lower_user_id END
				       AND b.blocked_user_id = ?)
			  )
		`, accountID, friendshipStatusAccepted, accountID, accountID,
			accountID, accountID, accountID, accountID).Scan(&acceptedIDs).Error; err != nil {
			return err
		}
		accepted := make(map[int64]bool, len(acceptedIDs))
		for _, id := range acceptedIDs {
			accepted[id] = true
		}
		publicIDs := make([]int64, 0, len(targets))
		seenPublic := make(map[int64]bool, len(targets))
		for _, raw := range targets {
			publicID, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || publicID <= 0 || seenPublic[publicID] {
				continue
			}
			seenPublic[publicID] = true
			publicIDs = append(publicIDs, publicID)
		}
		var accountIDs []int64
		if len(publicIDs) > 0 {
			if err := tx.WithContext(ctx).Raw(`
				SELECT id FROM auth_accounts
				WHERE public_user_id IN ? AND status = 0 AND id <> ?
			`, publicIDs, accountID).Scan(&accountIDs).Error; err != nil {
				return err
			}
		}
		var existingInvites []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT invitee_user_id FROM multi_room_invites WHERE room_id = ?
		`, roomID).Scan(&existingInvites).Error; err != nil {
			return err
		}
		var existingMembers []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT user_id FROM multi_room_members WHERE room_id = ?
		`, roomID).Scan(&existingMembers).Error; err != nil {
			return err
		}
		excluded := make(map[int64]bool, len(existingInvites)+len(existingMembers))
		for _, id := range existingInvites {
			excluded[id] = true
		}
		for _, id := range existingMembers {
			excluded[id] = true
		}
		invited := int32(0)
		for _, targetID := range accountIDs {
			if !accepted[targetID] || excluded[targetID] {
				continue
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO multi_room_invites
					(room_id, inviter_user_id, invitee_user_id, created_at)
				VALUES (?, ?, ?, ?)
			`, roomID, accountID, targetID, now).Error; err != nil {
				return err
			}
			invited++
		}
		outcome = &MultiRoomInviteOutcome{
			Status: MultiRoomInviteSuccess, InvitedCount: invited,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

// GetJoinedMultiRooms lists multi-rooms the user has joined.
func (s *GameplayModesService) GetJoinedMultiRooms(
	ctx context.Context,
	accountID int64,
) ([]*protocol.MultiRoomJoinnedResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	now := s.nowMs()
	var rows []struct {
		RoomID        int64    `gorm:"column:room_id"`
		HashedID      string   `gorm:"column:hashed_multi_room_id"`
		RoomName      string   `gorm:"column:room_name"`
		Password      string   `gorm:"column:password"`
		CanJoinMax    int32    `gorm:"column:can_join_max_member"`
		StartDate     int64    `gorm:"column:start_date"`
		EndDate       int64    `gorm:"column:end_date"`
		PlayMode      int32    `gorm:"column:play_mode"`
		LiveMasterID1 int64    `gorm:"column:live_master_id_1"`
		LiveMasterID2 *int64   `gorm:"column:live_master_id_2"`
		LiveMasterID3 *int64   `gorm:"column:live_master_id_3"`
		JoinedCount   int32    `gorm:"column:joined_count"`
		MyScore       *int64   `gorm:"column:my_score"`
		MyAchievement *float64 `gorm:"column:my_achievement_rate"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT r.id AS room_id, r.hashed_multi_room_id, r.room_name,
		       r.password, r.can_join_max_member, r.start_date, r.end_date,
		       r.play_mode, r.live_master_id_1, r.live_master_id_2, r.live_master_id_3,
		       (SELECT COUNT(*) FROM multi_room_members cm WHERE cm.room_id = r.id) AS joined_count,
		       ur.best_score AS my_score, ur.best_achievement_rate AS my_achievement_rate
		FROM multi_room_members m
		JOIN multi_rooms r ON r.id = m.room_id
		LEFT JOIN multi_room_user_results ur
		  ON ur.room_id = r.id AND ur.user_id = m.user_id
		WHERE m.user_id = ? AND NOT m.is_owner
		  AND NOT r.released AND r.end_date > ?
		ORDER BY r.start_date, r.id
	`, accountID, now).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.MultiRoomJoinnedResult, 0, len(rows))
	for _, row := range rows {
		playMode := protocol.MultiRoomPlayModes(row.PlayMode)
		hasRecord := (playMode == protocol.MultiRoomPlayModes_Score && row.MyScore != nil) ||
			(playMode == protocol.MultiRoomPlayModes_AchievementRate && row.MyAchievement != nil)
		myRank := int32(0)
		if hasRecord {
			var higher int64
			query := `
				SELECT COUNT(*) FROM multi_room_user_results
				WHERE room_id = ? AND best_score > ?
			`
			args := []any{row.RoomID, *row.MyScore}
			if playMode == protocol.MultiRoomPlayModes_AchievementRate {
				query = `
					SELECT COUNT(*) FROM multi_room_user_results
					WHERE room_id = ? AND best_achievement_rate > ?
				`
				args = []any{row.RoomID, *row.MyAchievement}
			}
			if err := s.d.DB.WithContext(ctx).Raw(query, args...).Scan(&higher).Error; err != nil {
				return nil, err
			}
			myRank = int32(higher + 1)
		}
		room := gameplayMultiRoomRow{
			ID: row.RoomID, HashedID: row.HashedID, RoomName: row.RoomName,
			Password: row.Password, CanJoinMaxMember: row.CanJoinMax,
			StartDate: row.StartDate, EndDate: row.EndDate, PlayMode: row.PlayMode,
			LiveMasterID1: row.LiveMasterID1, LiveMasterID2: row.LiveMasterID2,
			LiveMasterID3: row.LiveMasterID3,
		}
		var myScore *int64
		if playMode == protocol.MultiRoomPlayModes_Score {
			myScore = row.MyScore
		}
		var myRate *string
		if playMode == protocol.MultiRoomPlayModes_AchievementRate && row.MyAchievement != nil {
			value := gameplayMultiRoomRateString(*row.MyAchievement)
			myRate = &value
		}
		out = append(out, &protocol.MultiRoomJoinnedResult{
			MyRank:                              myRank,
			MyScore:                             myScore,
			MyTotalAchievementRatePercentRecord: myRate,
			MultiRoomInformationResult:          gameplayMultiRoomInformation(room, row.JoinedCount),
		})
	}
	return out, nil
}

// GetInvitedMultiRooms lists multi-rooms the user has been invited to.
func (s *GameplayModesService) GetInvitedMultiRooms(
	ctx context.Context,
	accountID int64,
) ([]*protocol.MultiRoomInvitedResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	now := s.nowMs()
	var rows []struct {
		OwnerUserName string `gorm:"column:owner_user_name"`
		RoomID        int64  `gorm:"column:room_id"`
		HashedID      string `gorm:"column:hashed_multi_room_id"`
		RoomName      string `gorm:"column:room_name"`
		Password      string `gorm:"column:password"`
		CanJoinMax    int32  `gorm:"column:can_join_max_member"`
		StartDate     int64  `gorm:"column:start_date"`
		EndDate       int64  `gorm:"column:end_date"`
		PlayMode      int32  `gorm:"column:play_mode"`
		LiveMasterID1 int64  `gorm:"column:live_master_id_1"`
		LiveMasterID2 *int64 `gorm:"column:live_master_id_2"`
		LiveMasterID3 *int64 `gorm:"column:live_master_id_3"`
		JoinedCount   int32  `gorm:"column:joined_count"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT p.display_name AS owner_user_name, r.id AS room_id,
		       r.hashed_multi_room_id, r.room_name, r.password,
		       r.can_join_max_member, r.start_date, r.end_date, r.play_mode,
		       r.live_master_id_1, r.live_master_id_2, r.live_master_id_3,
		       (SELECT COUNT(*) FROM multi_room_members cm WHERE cm.room_id = r.id) AS joined_count
		FROM multi_room_invites i
		JOIN multi_rooms r ON r.id = i.room_id
		JOIN user_profiles p ON p.user_id = r.owner_user_id
		WHERE i.invitee_user_id = ? AND NOT r.released AND r.end_date > ?
		  AND NOT EXISTS (
			SELECT 1 FROM multi_room_members m
			WHERE m.room_id = r.id AND m.user_id = ?
		  )
		ORDER BY i.created_at DESC, i.id DESC
	`, accountID, now, accountID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.MultiRoomInvitedResult, 0, len(rows))
	for _, row := range rows {
		room := gameplayMultiRoomRow{
			ID: row.RoomID, HashedID: row.HashedID, RoomName: row.RoomName,
			Password: row.Password, CanJoinMaxMember: row.CanJoinMax,
			StartDate: row.StartDate, EndDate: row.EndDate, PlayMode: row.PlayMode,
			LiveMasterID1: row.LiveMasterID1, LiveMasterID2: row.LiveMasterID2,
			LiveMasterID3: row.LiveMasterID3,
		}
		out = append(out, &protocol.MultiRoomInvitedResult{
			OwnerUserName:              row.OwnerUserName,
			MultiRoomInformationResult: gameplayMultiRoomInformation(room, row.JoinedCount),
		})
	}
	return out, nil
}
