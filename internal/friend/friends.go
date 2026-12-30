package friend

import (
	"context"
	"errors"
	"sort"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Account and Friendship Lookup ///////////////////

// findActiveAccountByPublicID finds active account by public id.
func (c *Service) findActiveAccountByPublicID(
	ctx context.Context,
	db *gorm.DB,
	publicID int64,
) (*model.AuthAccount, error) {
	var account model.AuthAccount
	err := db.WithContext(ctx).
		Where("public_user_id = ? AND status = ?", publicID, 0).
		Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &account, nil
}

// findParticipant finds participant.
func (c *Service) findParticipant(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*model.AuthAccount, *model.UserProfile, error) {
	var account model.AuthAccount
	err := db.WithContext(ctx).Where("id = ? AND status = 0", userID).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var profile model.UserProfile
	err = db.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &account, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return &account, &profile, nil
}

// findFriendship finds friendship.
func (c *Service) findFriendship(
	ctx context.Context,
	db *gorm.DB,
	firstID, secondID int64,
) (*socialFriendshipRecord, error) {
	lowerID, higherID := circleIDPair(firstID, secondID)
	var friendship socialFriendshipRecord
	err := db.WithContext(ctx).
		Where("lower_user_id = ? AND higher_user_id = ?", lowerID, higherID).
		Take(&friendship).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &friendship, nil
}

// isBlockedEitherWay reports whether blocked either way.
func (c *Service) isBlockedEitherWay(
	ctx context.Context,
	db *gorm.DB,
	firstID, secondID int64,
) (bool, error) {
	var count int64
	err := db.WithContext(ctx).Model(&socialBlockRecord{}).
		Where(
			"(user_id = ? AND blocked_user_id = ?) OR (user_id = ? AND blocked_user_id = ?)",
			firstID, secondID, secondID, firstID,
		).Count(&count).Error
	return count > 0, err
}

// acceptedFriendAccountIDs acceptedFriendAccountIDs implements the accepted friend account i ds helper.
func (c *Service) acceptedFriendAccountIDs(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) ([]int64, error) {
	var ids []int64
	err := db.WithContext(ctx).Raw(`
		SELECT CASE WHEN f.lower_user_id = ? THEN f.higher_user_id ELSE f.lower_user_id END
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
		ORDER BY 1
	`, userID, FriendshipStatusAccepted, userID, userID,
		userID, userID, userID, userID).Scan(&ids).Error
	return ids, err
}

// acceptedFriendCount acceptedFriendCount implements the accepted friend count helper.
func (c *Service) acceptedFriendCount(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (int, error) {
	var count int64
	err := db.WithContext(ctx).Raw(`
		SELECT COUNT(*)
		FROM social_friendships f
		JOIN auth_accounts a
		  ON a.id = CASE WHEN f.lower_user_id = ? THEN f.higher_user_id ELSE f.lower_user_id END
		 AND a.status = 0
		WHERE f.status = ? AND (f.lower_user_id = ? OR f.higher_user_id = ?)
		  AND NOT EXISTS (
		      SELECT 1 FROM social_blocks b
		      WHERE (b.user_id = ? AND b.blocked_user_id = a.id)
		         OR (b.user_id = a.id AND b.blocked_user_id = ?)
		  )
	`, userID, FriendshipStatusAccepted, userID, userID, userID, userID).Scan(&count).Error
	return int(count), err
}

/////////////////// Friend Result Projection ///////////////////

// isAccountOnline reports whether account online.
func (c *Service) isAccountOnline(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	nowMs int64,
) (bool, error) {
	cutoff := nowMs - 11*60*1000
	var count int64
	err := db.WithContext(ctx).Table("auth_sessions").
		Where("account_id = ? AND revoked_at IS NULL AND expires_at > ? AND COALESCE(last_used_at, issued_at) >= ?", userID, nowMs, cutoff).
		Count(&count).Error
	return count > 0, err
}

// buildFriendResultForViewer builds friend result for viewer.
func (c *Service) buildFriendResultForViewer(
	ctx context.Context,
	db *gorm.DB,
	viewerID int64,
	targetUserID int64,
) (*protocol.FriendResult, error) {
	var profile struct {
		AccountID                 int64   `gorm:"column:account_id"`
		PublicUserID              int64   `gorm:"column:public_user_id"`
		PlayerRank                int32   `gorm:"column:player_rank"`
		TrophyMasterID            *int64  `gorm:"column:trophy_master_id"`
		TrophyMasterID2           *int64  `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3           *int64  `gorm:"column:trophy_master_id_3"`
		Introduction              string  `gorm:"column:introduction"`
		LastLoginAt               int64   `gorm:"column:last_login_at"`
		DisplayName               string  `gorm:"column:display_name"`
		PlayerRateExact           float64 `gorm:"column:player_rate_exact"`
		IsPublicPlayerRate        bool    `gorm:"column:is_public_player_rate"`
		IsPublicAlbumMainPage     bool    `gorm:"column:is_public_album_main_page"`
		MainCharacterProtocolID   int64   `gorm:"column:main_u_character_id"`
		FavoriteCharacterMasterID *int64  `gorm:"column:favorite_character_master_id"`
		IconFrameMasterID         *int64  `gorm:"column:icon_frame_master_id"`
		LeagueClass               int32   `gorm:"column:league_class"`
	}
	err := db.WithContext(ctx).Raw(`
		SELECT a.id AS account_id, a.public_user_id,
		       p.player_rank, p.trophy_master_id, p.trophy_master_id_2, p.trophy_master_id_3,
		       p.comment AS introduction, COALESCE(a.last_login_at, a.created_at) AS last_login_at,
		       p.display_name, p.player_rate_exact, p.is_public_player_rate,
		       p.is_public_album_main_page, p.main_u_character_id,
		       p.favorite_character_master_id, p.icon_frame_master_id,
		       COALESCE(l.current_class_type, 0) AS league_class
		FROM auth_accounts a
		JOIN user_profiles p ON p.user_id = a.id
		LEFT JOIN league_user_basics l ON l.user_id = a.id
		WHERE a.id = ?
	`, targetUserID).Scan(&profile).Error
	if err != nil {
		return nil, err
	}
	if profile.AccountID == 0 {
		return nil, nil
	}

	var characters []struct {
		CharacterMasterID     int64  `gorm:"column:character_master_id"`
		CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
		StarRank              int32  `gorm:"column:star_rank"`
		ProtocolObjectID      int64  `gorm:"column:protocol_object_id"`
		DisplayAwakening      bool   `gorm:"column:display_awakening_status"`
	}
	err = db.WithContext(ctx).Raw(`
		SELECT character_master_id, character_base_master_id, star_rank,
		       protocol_object_id, display_awakening_status
		FROM character_instances
		WHERE user_id = ?
		ORDER BY id
	`, targetUserID).Scan(&characters).Error
	if err != nil {
		return nil, err
	}

	rankByBase := map[int64]int32{}
	var mainCharacterMasterID int64
	var displayAwakening bool
	var minimumMasterID int64
	for _, character := range characters {
		if character.CharacterBaseMasterID != nil && *character.CharacterBaseMasterID > 0 {
			baseID := *character.CharacterBaseMasterID
			if character.StarRank > rankByBase[baseID] {
				rankByBase[baseID] = character.StarRank
			}
		}
		if minimumMasterID == 0 || character.CharacterMasterID < minimumMasterID {
			minimumMasterID = character.CharacterMasterID
		}
		if character.ProtocolObjectID == profile.MainCharacterProtocolID {
			mainCharacterMasterID = character.CharacterMasterID
			displayAwakening = character.DisplayAwakening
		}
	}
	if mainCharacterMasterID == 0 && profile.FavoriteCharacterMasterID != nil {
		mainCharacterMasterID = *profile.FavoriteCharacterMasterID
	}
	if mainCharacterMasterID == 0 {
		mainCharacterMasterID = minimumMasterID
	}
	characterRanks := make([]*protocol.CharacterRank, 0, len(rankByBase))
	baseIDs := make([]int64, 0, len(rankByBase))
	for baseID := range rankByBase {
		baseIDs = append(baseIDs, baseID)
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
	for _, baseID := range baseIDs {
		characterRanks = append(characterRanks, &protocol.CharacterRank{
			MCharacterBaseId: baseID,
			Rank:             rankByBase[baseID],
		})
	}

	nowMs := c.Clock.NowUTC().UnixMilli()
	online, err := c.isAccountOnline(ctx, db, targetUserID, nowMs)
	if err != nil {
		return nil, err
	}
	lastLogin := profile.LastLoginAt
	if online {
		lastLogin = nowMs
	} else if cutoff := nowMs - 11*60*1000; lastLogin > cutoff {
		lastLogin = cutoff
	}

	var favoriteCount int64
	if viewerID > 0 {
		err = db.WithContext(ctx).Model(&socialFriendFavoriteRecord{}).
			Where("user_id = ? AND friend_user_id = ?", viewerID, targetUserID).
			Count(&favoriteCount).Error
		if err != nil {
			return nil, err
		}
	}
	var playerRate *float64
	if profile.IsPublicPlayerRate {
		value := profile.PlayerRateExact
		playerRate = &value
	}
	iconFrameID := int64(190001)
	if profile.IconFrameMasterID != nil {
		iconFrameID = *profile.IconFrameMasterID
	}
	return &protocol.FriendResult{
		UserId:                 strconv.FormatInt(profile.PublicUserID, 10),
		PlayerRank:             profile.PlayerRank,
		TrophyMasterId1:        valueOrInt64(profile.TrophyMasterID, 0),
		TrophyMasterId2:        valueOrInt64(profile.TrophyMasterID2, 0),
		TrophyMasterId3:        valueOrInt64(profile.TrophyMasterID3, 0),
		Introduction:           profile.Introduction,
		LastLoggedInAt:         core.JSTWireTimeFromMs(lastLogin),
		Name:                   profile.DisplayName,
		PlayerRate:             playerRate,
		IsPublicPlayerRate:     profile.IsPublicPlayerRate,
		LeagueClass:            protocol.LeagueClassTypes(profile.LeagueClass),
		CharacterRanks:         characterRanks,
		IsPublicAlbumMainPage:  profile.IsPublicAlbumMainPage,
		MainCharacterMasterId:  mainCharacterMasterID,
		DisplayAwakeningStatus: displayAwakening,
		IconFrameMasterId:      iconFrameID,
		IsFavorite:             favoriteCount > 0,
	}, nil
}

// valueOrInt64 returns or int64.
func valueOrInt64(value *int64, fallback int64) int64 {
	if value == nil {
		return fallback
	}
	return *value
}

/////////////////// Friend Lists and Mutations ///////////////////

// ListFriends returns accepted friends, sending requests, or blocked users based on status.
func (c *Service) ListFriends(
	ctx context.Context,
	userID int64,
	status int32,
) ([]*protocol.FriendResult, error) {
	switch status {
	case FriendshipStatusBlocked:
		return c.ListBlockedFriends(ctx, userID)
	case FriendshipStatusPending:
		result, err := c.GetSendingFriendRequests(ctx, userID)
		if err != nil {
			return nil, err
		}
		return result.Results, nil
	default:
		return c.listAcceptedFriends(ctx, userID)
	}
}

// listAcceptedFriends handles listing accepted friends.
func (c *Service) listAcceptedFriends(
	ctx context.Context,
	userID int64,
) ([]*protocol.FriendResult, error) {
	ids, err := c.acceptedFriendAccountIDs(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	results := make([]*protocol.FriendResult, 0, len(ids))
	for _, targetID := range ids {
		result, err := c.buildFriendResultForViewer(ctx, c.DB, userID, targetID)
		if err != nil {
			return nil, err
		}
		if result != nil {
			results = append(results, result)
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].IsFavorite != results[j].IsFavorite {
			return results[i].IsFavorite
		}
		if !results[i].LastLoggedInAt.Equal(results[j].LastLoggedInAt) {
			return results[i].LastLoggedInAt.After(results[j].LastLoggedInAt)
		}
		return results[i].UserId < results[j].UserId
	})
	return results, nil
}

// RemoveFriend removes an accepted friendship and both favorite rows.
func (c *Service) RemoveFriend(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (bool, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return false, err
	}
	err = dbpkg.WithSerializableTx(ctx, c.DB, func(tx *gorm.DB) error {
		target, err := c.findActiveAccountByPublicID(ctx, tx, targetPublicID)
		if err != nil {
			return err
		}
		if target == nil {
			return &DomainStateError{Reason: "target_not_found", StatusCode: 400}
		}
		if target.ID == userID {
			return &DomainStateError{Reason: "self_target", StatusCode: 400}
		}
		relationship, err := c.findFriendship(ctx, tx, userID, target.ID)
		if err != nil {
			return err
		}
		if relationship != nil && relationship.Status != FriendshipStatusAccepted {
			return &DomainStateError{Reason: "not_friend", StatusCode: 400}
		}
		if relationship == nil {
			return nil
		}
		if err := tx.WithContext(ctx).
			Where("lower_user_id = ? AND higher_user_id = ? AND status = ?",
				relationship.LowerUserID, relationship.HigherUserID, FriendshipStatusAccepted).
			Delete(&socialFriendshipRecord{}).Error; err != nil {
			return err
		}
		return tx.WithContext(ctx).
			Where("(user_id = ? AND friend_user_id = ?) OR (user_id = ? AND friend_user_id = ?)",
				userID, target.ID, target.ID, userID).
			Delete(&socialFriendFavoriteRecord{}).Error
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// SetFriendFavorite sets or clears the caller's favorite marker for a friend.
func (c *Service) SetFriendFavorite(
	ctx context.Context,
	userID int64,
	payload protocol.FriendFavoritePayload,
) (bool, error) {
	targetPublicID, err := parsePublicUserID(payload.TargetUserId)
	if err != nil {
		return false, err
	}
	err = dbpkg.WithSerializableTx(ctx, c.DB, func(tx *gorm.DB) error {
		target, err := c.findActiveAccountByPublicID(ctx, tx, targetPublicID)
		if err != nil {
			return err
		}
		if target == nil {
			return &DomainStateError{Reason: "target_not_found", StatusCode: 400}
		}
		if target.ID == userID {
			return &DomainStateError{Reason: "self_target", StatusCode: 400}
		}
		relationship, err := c.findFriendship(ctx, tx, userID, target.ID)
		if err != nil {
			return err
		}
		accepted := relationship != nil && relationship.Status == FriendshipStatusAccepted
		blocked, err := c.isBlockedEitherWay(ctx, tx, userID, target.ID)
		if err != nil {
			return err
		}
		if payload.SetFavorite {
			if blocked {
				return &DomainStateError{Reason: "blocked", StatusCode: 400}
			}
			if !accepted {
				return &DomainStateError{Reason: "not_friend", StatusCode: 400}
			}
			nowMs := c.Clock.NowUTC().UnixMilli()
			return tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
				Create(&socialFriendFavoriteRecord{
					UserID: userID, FriendUserID: target.ID,
					CreatedAt: nowMs, UpdatedAt: nowMs,
				}).Error
		}
		return tx.WithContext(ctx).
			Where("user_id = ? AND friend_user_id = ?", userID, target.ID).
			Delete(&socialFriendFavoriteRecord{}).Error
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// SearchFriend searches by public user ID and reports the exact relationship state.
func (c *Service) SearchFriend(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (*protocol.FriendSearchResult, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return nil, err
	}
	target, err := c.findActiveAccountByPublicID(ctx, c.DB, targetPublicID)
	if err != nil {
		return nil, err
	}
	if target == nil || target.ID == userID {
		return &protocol.FriendSearchResult{ResultStatus: protocol.FriendSearchResultStatus_None}, nil
	}
	relationship, err := c.findFriendship(ctx, c.DB, userID, target.ID)
	if err != nil {
		return nil, err
	}
	blocked, err := c.isBlockedEitherWay(ctx, c.DB, userID, target.ID)
	if err != nil {
		return nil, err
	}
	status := protocol.FriendSearchResultStatus_User
	if blocked {
		status = protocol.FriendSearchResultStatus_None
	} else if relationship != nil {
		switch relationship.Status {
		case FriendshipStatusAccepted:
			status = protocol.FriendSearchResultStatus_Friend
		case FriendshipStatusPending:
			if relationship.RequestedByUser == target.ID {
				status = protocol.FriendSearchResultStatus_ReceivedRequest
			} else {
				status = protocol.FriendSearchResultStatus_Request
			}
		}
	}
	projected, err := c.buildFriendResultForViewer(ctx, c.DB, userID, target.ID)
	if err != nil {
		return nil, err
	}
	if projected == nil {
		return &protocol.FriendSearchResult{ResultStatus: protocol.FriendSearchResultStatus_None}, nil
	}
	if status != protocol.FriendSearchResultStatus_Friend {
		projected.IsFavorite = false
	}
	return &protocol.FriendSearchResult{
		FriendResult: projected,
		ResultStatus: status,
	}, nil
}

// DeleteFriendship removes an accepted relationship by account ID for legacy callers.
func (c *Service) DeleteFriendship(
	ctx context.Context,
	userID, targetID int64,
) error {
	lowerID, higherID := circleIDPair(userID, targetID)
	return c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).
			Where("lower_user_id = ? AND higher_user_id = ?", lowerID, higherID).
			Delete(&socialFriendshipRecord{}).Error; err != nil {
			return err
		}
		return tx.WithContext(ctx).
			Where("(user_id = ? AND friend_user_id = ?) OR (user_id = ? AND friend_user_id = ?)",
				userID, targetID, targetID, userID).
			Delete(&socialFriendFavoriteRecord{}).Error
	})
}
