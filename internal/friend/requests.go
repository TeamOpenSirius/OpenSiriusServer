package friend

import (
	"context"
	"sort"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Incoming and Outgoing Requests ///////////////////

// ListReceivedFriendRequests returns incoming pending requests.
func (c *Service) ListReceivedFriendRequests(
	ctx context.Context,
	userID int64,
) ([]*protocol.FriendResult, error) {
	result, err := c.GetReceivedFriendRequests(ctx, userID)
	if err != nil {
		return nil, err
	}
	return result.Results, nil
}

// GetReceivedFriendRequests returns the incoming request list payload.
func (c *Service) GetReceivedFriendRequests(
	ctx context.Context,
	userID int64,
) (*protocol.FriendListResult, error) {
	var rows []socialFriendshipRecord
	if err := c.DB.WithContext(ctx).
		Where("status = ? AND requested_by_user_id <> ? AND (lower_user_id = ? OR higher_user_id = ?)",
			FriendshipStatusPending, userID, userID, userID).
		Order("updated_at DESC, requested_by_user_id ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	results := make([]*protocol.FriendResult, 0, len(rows))
	for _, row := range rows {
		requesterID := row.RequestedByUser
		blocked, err := c.isBlockedEitherWay(ctx, c.DB, userID, requesterID)
		if err != nil {
			return nil, err
		}
		if blocked {
			continue
		}
		projected, err := c.buildFriendResultForViewer(ctx, c.DB, userID, requesterID)
		if err != nil {
			return nil, err
		}
		if projected != nil {
			results = append(results, projected)
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if !results[i].LastLoggedInAt.Equal(results[j].LastLoggedInAt) {
			return results[i].LastLoggedInAt.After(results[j].LastLoggedInAt)
		}
		return results[i].UserId < results[j].UserId
	})
	return &protocol.FriendListResult{
		Results:            results,
		CurrentFriendCount: int32(len(results)),
	}, nil
}

// GetSendingFriendRequests returns outgoing pending request rows.
func (c *Service) GetSendingFriendRequests(
	ctx context.Context,
	userID int64,
) (*protocol.FriendListResult, error) {
	var rows []socialFriendshipRecord
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT f.*
		FROM social_friendships f
		JOIN auth_accounts target
		  ON target.id = CASE
		      WHEN f.lower_user_id = ? THEN f.higher_user_id
		      ELSE f.lower_user_id
		  END
		WHERE f.status = ? AND f.requested_by_user_id = ?
		  AND (f.lower_user_id = ? OR f.higher_user_id = ?)
		ORDER BY f.created_at DESC, target.public_user_id
	`, userID, FriendshipStatusPending, userID, userID, userID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	results := make([]*protocol.FriendResult, 0, len(rows))
	seen := map[int64]struct{}{}
	for _, row := range rows {
		targetID := row.HigherUserID
		if row.HigherUserID == userID {
			targetID = row.LowerUserID
		}
		if _, exists := seen[targetID]; exists {
			continue
		}
		var active int64
		if err := c.DB.WithContext(ctx).Table("auth_accounts").
			Where("id = ? AND status = 0", targetID).Count(&active).Error; err != nil {
			return nil, err
		}
		if active == 0 {
			continue
		}
		blocked, err := c.isBlockedEitherWay(ctx, c.DB, userID, targetID)
		if err != nil {
			return nil, err
		}
		if blocked {
			continue
		}
		projected, err := c.buildFriendResultForViewer(ctx, c.DB, userID, targetID)
		if err != nil {
			return nil, err
		}
		if projected != nil {
			seen[targetID] = struct{}{}
			results = append(results, projected)
		}
	}
	friendCount, err := c.acceptedFriendCount(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	return &protocol.FriendListResult{
		Results:            results,
		CurrentFriendCount: int32(friendCount),
	}, nil
}

/////////////////// Request Mutations ///////////////////

// SendFriendRequest creates a pending request addressed by public user ID.
func (c *Service) SendFriendRequest(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (*protocol.FriendRequestResult, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return nil, err
	}
	var result *protocol.FriendRequestResult
	err = dbpkg.WithSerializableTx(ctx, c.DB, func(tx *gorm.DB) error {
		requester, _, err := c.findParticipant(ctx, tx, userID)
		if err != nil {
			return err
		}
		target, err := c.findActiveAccountByPublicID(ctx, tx, targetPublicID)
		if err != nil {
			return err
		}
		if requester == nil || target == nil {
			result = &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_DataNotFound}
			return nil
		}
		_, requesterProfile, err := c.findParticipant(ctx, tx, userID)
		if err != nil {
			return err
		}
		_, targetProfile, err := c.findParticipant(ctx, tx, target.ID)
		if err != nil {
			return err
		}
		if requesterProfile == nil || targetProfile == nil {
			result = &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_DataNotFound}
			return nil
		}
		if target.ID == userID {
			result = &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_IsMySelf}
			return nil
		}
		blocked, err := c.isBlockedEitherWay(ctx, tx, userID, target.ID)
		if err != nil {
			return err
		}
		if blocked {
			result = &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_DataNotFound}
			return nil
		}
		relationship, err := c.findFriendship(ctx, tx, userID, target.ID)
		if err != nil {
			return err
		}
		if relationship != nil && relationship.Status == FriendshipStatusAccepted {
			result = &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_IsFriends}
			return nil
		}
		if relationship != nil && relationship.Status == FriendshipStatusPending {
			result = &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_IsApplying}
			return nil
		}
		nowMs := c.Clock.NowUTC().UnixMilli()
		lowerID, higherID := circleIDPair(userID, target.ID)
		if err := tx.WithContext(ctx).Create(&socialFriendshipRecord{
			LowerUserID:     lowerID,
			HigherUserID:    higherID,
			Status:          FriendshipStatusPending,
			RequestedByUser: userID,
			CreatedAt:       nowMs,
			UpdatedAt:       nowMs,
		}).Error; err != nil {
			return err
		}
		result = &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_RequestSuccess}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// CancelFriendRequest cancels an outgoing pending request.
func (c *Service) CancelFriendRequest(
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
		if relationship != nil && relationship.Status == FriendshipStatusAccepted {
			return &DomainStateError{Reason: "already_friends", StatusCode: 400}
		}
		lowerID, higherID := circleIDPair(userID, target.ID)
		return tx.WithContext(ctx).
			Where("lower_user_id = ? AND higher_user_id = ? AND requested_by_user_id = ? AND status = ?",
				lowerID, higherID, userID, FriendshipStatusPending).
			Delete(&socialFriendshipRecord{}).Error
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// DenyFriendRequest denies an incoming pending request.
func (c *Service) DenyFriendRequest(
	ctx context.Context,
	userID int64,
	fromUserID string,
) (bool, error) {
	fromPublicID, err := parsePublicUserID(fromUserID)
	if err != nil {
		return false, err
	}
	err = dbpkg.WithSerializableTx(ctx, c.DB, func(tx *gorm.DB) error {
		from, err := c.findActiveAccountByPublicID(ctx, tx, fromPublicID)
		if err != nil {
			return err
		}
		if from == nil {
			return &DomainStateError{Reason: "from_user_not_found", StatusCode: 400}
		}
		if from.ID == userID {
			return &DomainStateError{Reason: "self_request", StatusCode: 400}
		}
		relationship, err := c.findFriendship(ctx, tx, userID, from.ID)
		if err != nil {
			return err
		}
		if relationship != nil && relationship.Status == FriendshipStatusAccepted {
			return &DomainStateError{Reason: "already_friends", StatusCode: 400}
		}
		lowerID, higherID := circleIDPair(userID, from.ID)
		deleted := tx.WithContext(ctx).
			Where("lower_user_id = ? AND higher_user_id = ? AND requested_by_user_id = ? AND status = ?",
				lowerID, higherID, from.ID, FriendshipStatusPending).
			Delete(&socialFriendshipRecord{})
		if deleted.Error != nil {
			return deleted.Error
		}
		if deleted.RowsAffected == 0 && relationship != nil &&
			relationship.Status == FriendshipStatusPending &&
			relationship.RequestedByUser == from.ID {
			return &DomainStateError{Reason: "request_state_conflict", StatusCode: 400}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// AcceptFriendRequest accepts a pending request from fromUserID.
func (c *Service) AcceptFriendRequest(
	ctx context.Context,
	userID int64,
	fromUserID string,
) (*protocol.FriendAcceptResult, error) {
	fromPublicID, err := parsePublicUserID(fromUserID)
	if err != nil {
		return nil, &DomainStateError{Reason: "invalid_from_user_id", StatusCode: 400}
	}
	var result *protocol.FriendAcceptResult
	err = dbpkg.WithSerializableTx(ctx, c.DB, func(tx *gorm.DB) error {
		from, err := c.findActiveAccountByPublicID(ctx, tx, fromPublicID)
		if err != nil {
			return err
		}
		if from == nil {
			return &DomainStateError{Reason: "from_user_not_found", StatusCode: 400}
		}
		if from.ID == userID {
			return &DomainStateError{Reason: "self_request", StatusCode: 400}
		}
		relationship, err := c.findFriendship(ctx, tx, userID, from.ID)
		if err != nil {
			return err
		}
		if relationship != nil && relationship.Status == FriendshipStatusAccepted {
			result = &protocol.FriendAcceptResult{
				ResultStatus: protocol.FriendAcceptResultStatus_AcceptSuccess,
			}
			return nil
		}
		if relationship == nil || relationship.Status != FriendshipStatusPending ||
			relationship.RequestedByUser != from.ID {
			result = &protocol.FriendAcceptResult{
				ResultStatus: protocol.FriendAcceptResultStatus_Canceled,
			}
			return nil
		}
		blocked, err := c.isBlockedEitherWay(ctx, tx, userID, from.ID)
		if err != nil {
			return err
		}
		if blocked {
			result = &protocol.FriendAcceptResult{
				ResultStatus: protocol.FriendAcceptResultStatus_Canceled,
			}
			return nil
		}
		fromCount, err := c.acceptedFriendCount(ctx, tx, from.ID)
		if err != nil {
			return err
		}
		if fromCount >= defaultFriendLimit {
			result = &protocol.FriendAcceptResult{
				ResultStatus: protocol.FriendAcceptResultStatus_RequestUserFriendsLimitOver,
			}
			return nil
		}
		ownCount, err := c.acceptedFriendCount(ctx, tx, userID)
		if err != nil {
			return err
		}
		if ownCount >= defaultFriendLimit {
			result = &protocol.FriendAcceptResult{
				ResultStatus: protocol.FriendAcceptResultStatus_AcceptUserFriendsLimitOver,
			}
			return nil
		}
		nowMs := c.Clock.NowUTC().UnixMilli()
		lowerID, higherID := circleIDPair(userID, from.ID)
		affected := tx.WithContext(ctx).Model(&socialFriendshipRecord{}).
			Where("lower_user_id = ? AND higher_user_id = ? AND requested_by_user_id = ? AND status = ?",
				lowerID, higherID, from.ID, FriendshipStatusPending).
			Updates(map[string]any{"status": FriendshipStatusAccepted, "updated_at": nowMs})
		if affected.Error != nil {
			return affected.Error
		}
		if affected.RowsAffected != 1 {
			current, err := c.findFriendship(ctx, tx, userID, from.ID)
			if err != nil {
				return err
			}
			if current != nil && current.Status == FriendshipStatusAccepted {
				result = &protocol.FriendAcceptResult{
					ResultStatus: protocol.FriendAcceptResultStatus_AcceptSuccess,
				}
				return nil
			}
			if current != nil && current.Status == FriendshipStatusPending &&
				current.RequestedByUser == from.ID {
				return &DomainStateError{Reason: "request_state_conflict", StatusCode: 400}
			}
			result = &protocol.FriendAcceptResult{
				ResultStatus: protocol.FriendAcceptResultStatus_Canceled,
			}
			return nil
		}
		result = &protocol.FriendAcceptResult{
			ResultStatus: protocol.FriendAcceptResultStatus_AcceptSuccess,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
