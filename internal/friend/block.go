package friend

import (
	"context"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Block Lists ///////////////////

// ListBlockedFriends returns active accounts blocked by userID.
func (c *Service) ListBlockedFriends(
	ctx context.Context,
	userID int64,
) ([]*protocol.FriendResult, error) {
	var rows []struct {
		TargetID  int64 `gorm:"column:target_id"`
		PublicID  int64 `gorm:"column:public_user_id"`
		BlockedAt int64 `gorm:"column:created_at"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT a.id AS target_id, a.public_user_id, b.created_at
		FROM social_blocks b
		JOIN auth_accounts a ON a.id = b.blocked_user_id AND a.status = 0
		WHERE b.user_id = ?
		ORDER BY b.created_at DESC, a.public_user_id
	`, userID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	results := make([]*protocol.FriendResult, 0, len(rows))
	for _, row := range rows {
		result, err := c.buildFriendResultForViewer(ctx, c.DB, userID, row.TargetID)
		if err != nil {
			return nil, err
		}
		if result != nil {
			results = append(results, result)
		}
	}
	return results, nil
}

/////////////////// Block Mutations ///////////////////

// BlockFriend blocks a target user and removes any existing relationship and favorites.
func (c *Service) BlockFriend(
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
		var already int64
		if err := tx.WithContext(ctx).Model(&socialBlockRecord{}).
			Where("user_id = ? AND blocked_user_id = ?", userID, target.ID).
			Count(&already).Error; err != nil {
			return err
		}
		if already > 0 {
			return nil
		}
		nowMs := c.Clock.NowUTC().UnixMilli()
		if err := tx.WithContext(ctx).Create(&socialBlockRecord{
			UserID: userID, BlockedUserID: target.ID, CreatedAt: nowMs,
		}).Error; err != nil {
			return err
		}
		lowerID, higherID := circleIDPair(userID, target.ID)
		if err := tx.WithContext(ctx).
			Where("lower_user_id = ? AND higher_user_id = ?", lowerID, higherID).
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

// UnblockFriend removes userID's block against a target public user ID.
func (c *Service) UnblockFriend(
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
		if err != nil || target == nil {
			return err
		}
		return tx.WithContext(ctx).
			Where("user_id = ? AND blocked_user_id = ?", userID, target.ID).
			Delete(&socialBlockRecord{}).Error
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// SetBlockedUser preserves the old account-ID-oriented wrapper.
func (c *Service) SetBlockedUser(
	ctx context.Context,
	userID int64,
	targetUserID string,
) error {
	_, err := c.BlockFriend(ctx, userID, targetUserID)
	return err
}
