package circle

import (
	"context"
	"errors"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Circle Invitations ///////////////////

// SendCircleInvite creates a pending circle invitation.
func (c *Service) SendCircleInvite(
	ctx context.Context,
	userID int64,
	targetPublicUserID string,
) (*protocol.CircleInviteResult, error) {
	publicID, err := parsePublicUserID(targetPublicUserID)
	if err != nil || userID <= 0 {
		return &protocol.CircleInviteResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var result *protocol.CircleInviteResult
	err = c.WithTx(ctx, func(tx *gorm.DB) error {
		actor, circle, err := c.loadCircleActor(ctx, tx, userID)
		if err != nil {
			return err
		}
		if actor == nil || circle == nil {
			result = &protocol.CircleInviteResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
			return nil
		}
		target, err := c.findActiveAccountByPublicID(ctx, tx, publicID)
		if err != nil {
			return err
		}
		if target == nil || target.ID == userID {
			result = &protocol.CircleInviteResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		var targetProfile model.UserProfile
		profileErr := tx.WithContext(ctx).Where("user_id = ?", target.ID).Take(&targetProfile).Error
		if profileErr != nil && !errors.Is(profileErr, gorm.ErrRecordNotFound) {
			return profileErr
		}
		var activeMembership int64
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("user_id = ? AND is_active = ?", target.ID, true).
			Count(&activeMembership).Error; err != nil {
			return err
		}
		if (profileErr == nil && targetProfile.CircleID != nil && *targetProfile.CircleID > 0) ||
			activeMembership > 0 {
			result = &protocol.CircleInviteResult{ResultStatus: protocol.CircleResultStatus_AlreadyJoinAnyCircle}
			return nil
		}
		var pendingCount int64
		if err := tx.WithContext(ctx).Model(&circleInvitationRecord{}).
			Where("circle_id = ? AND invited_user_id = ? AND status = 0", circle.ID, target.ID).
			Count(&pendingCount).Error; err != nil {
			return err
		}
		if pendingCount > 0 {
			result = &protocol.CircleInviteResult{ResultStatus: protocol.CircleResultStatus_AlreadyInvite}
			return nil
		}
		count, err := c.circleMemberCountForManagement(ctx, tx, circle.ID)
		if err != nil {
			return err
		}
		if count >= int64(min(maxCircleMembers, int(circle.MemberLimit))) {
			result = &protocol.CircleInviteResult{ResultStatus: protocol.CircleResultStatus_MemberAmountUpperLimit}
			return nil
		}
		invitation := circleInvitationRecord{
			CircleID:      circle.ID,
			InviterUserID: userID,
			InvitedUserID: target.ID,
			Status:        0,
			CreatedAt:     nowMs,
			ExpiresAt:     socialPtrInt64(nowMs + circleInviteTTLMillis),
		}
		if err := tx.WithContext(ctx).Create(&invitation).Error; err != nil {
			return err
		}
		result = &protocol.CircleInviteResult{
			ResultStatus: protocol.CircleResultStatus_InviteSuccess,
			InviteId:     socialPtrInt64(invitation.ID),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// resolveCircleInvite resolves circle invite.
func (c *Service) resolveCircleInvite(
	ctx context.Context,
	userID, inviteID int64,
	status int32,
) (*protocol.CircleResult, error) {
	if userID <= 0 || inviteID <= 0 {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var result *protocol.CircleResult
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		var invitation circleInvitationRecord
		err := tx.WithContext(ctx).
			Where("id = ? AND status = 0", inviteID).Take(&invitation).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		if err != nil {
			return err
		}
		if status == 3 {
			actor, circle, err := c.loadCircleActor(ctx, tx, userID)
			if err != nil {
				return err
			}
			if actor == nil || circle == nil || actor.CircleID != invitation.CircleID {
				result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
				return nil
			}
		} else if invitation.InvitedUserID != userID {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
			return nil
		}
		if status == 1 {
			joinStatus, err := c.joinCircleInternal(
				ctx, tx, invitation.InvitedUserID, invitation.CircleID, nowMs,
			)
			if err != nil {
				return err
			}
			if joinStatus != protocol.CircleResultStatus_JoinSuccess {
				result = &protocol.CircleResult{ResultStatus: joinStatus}
				return nil
			}
		}
		if err := tx.WithContext(ctx).Model(&circleInvitationRecord{}).
			Where("id = ?", inviteID).
			Updates(map[string]any{"status": status, "resolved_at": nowMs}).Error; err != nil {
			return err
		}
		responseStatus := protocol.CircleResultStatus_CancelSuccess
		if status == 1 {
			responseStatus = protocol.CircleResultStatus_ApproveSuccess
		} else if status == 2 {
			responseStatus = protocol.CircleResultStatus_RejectSuccess
		}
		result = &protocol.CircleResult{ResultStatus: responseStatus}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ApproveCircleInvite accepts a pending invitation.
func (c *Service) ApproveCircleInvite(
	ctx context.Context,
	userID, inviteID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleInvite(ctx, userID, inviteID, 1)
}

// RejectCircleInvite rejects a pending invitation.
func (c *Service) RejectCircleInvite(
	ctx context.Context,
	userID, inviteID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleInvite(ctx, userID, inviteID, 2)
}

// CancelCircleInvite cancels an invitation from within its circle.
func (c *Service) CancelCircleInvite(
	ctx context.Context,
	userID, inviteID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleInvite(ctx, userID, inviteID, 3)
}

// joinCircleInternal handles joining circle internal.
func (c *Service) joinCircleInternal(
	ctx context.Context,
	tx *gorm.DB,
	userID, circleID, nowMs int64,
) (protocol.CircleResultStatus, error) {
	var profile model.UserProfile
	profileErr := tx.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
	if errors.Is(profileErr, gorm.ErrRecordNotFound) {
		return protocol.CircleResultStatus_AlreadyJoinAnyCircle, nil
	}
	if profileErr != nil {
		return protocol.CircleResultStatus_Error, profileErr
	}
	var circle circleRecord
	circleErr := tx.WithContext(ctx).Where("id = ?", circleID).Take(&circle).Error
	if errors.Is(circleErr, gorm.ErrRecordNotFound) {
		return protocol.CircleResultStatus_AlreadyJoinAnyCircle, nil
	}
	if circleErr != nil {
		return protocol.CircleResultStatus_Error, circleErr
	}
	var activeMembership int64
	if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
		Where("user_id = ? AND is_active = ?", userID, true).
		Count(&activeMembership).Error; err != nil {
		return protocol.CircleResultStatus_Error, err
	}
	if (profile.CircleID != nil && *profile.CircleID > 0) || activeMembership > 0 {
		return protocol.CircleResultStatus_AlreadyJoinAnyCircle, nil
	}
	count, err := c.circleMemberCountForManagement(ctx, tx, circleID)
	if err != nil {
		return protocol.CircleResultStatus_Error, err
	}
	if count >= int64(min(maxCircleMembers, int(circle.MemberLimit))) {
		return protocol.CircleResultStatus_MemberAmountUpperLimit, nil
	}
	var old circleMemberRecord
	oldErr := tx.WithContext(ctx).
		Where("circle_id = ? AND user_id = ?", circleID, userID).Take(&old).Error
	if errors.Is(oldErr, gorm.ErrRecordNotFound) {
		if err := tx.WithContext(ctx).Create(&circleMemberRecord{
			CircleID:            circleID,
			UserID:              userID,
			Role:                int32(protocol.CircleAuthorities_Member),
			JoinedAt:            nowMs,
			LastActiveAt:        &nowMs,
			IsActive:            true,
			StaminaLastReceived: nowMs,
			UpdatedAt:           nowMs,
			Revision:            1,
		}).Error; err != nil {
			return protocol.CircleResultStatus_Error, err
		}
	} else if oldErr != nil {
		return protocol.CircleResultStatus_Error, oldErr
	} else if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
		Where("circle_id = ? AND user_id = ?", circleID, userID).
		Updates(map[string]any{
			"role":                     int32(protocol.CircleAuthorities_Member),
			"joined_at":                nowMs,
			"contribution":             0,
			"last_active_at":           nowMs,
			"is_active":                true,
			"stamina_last_received_at": nowMs,
			"updated_at":               nowMs,
			"revision":                 gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return protocol.CircleResultStatus_Error, err
	}
	if err := tx.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", userID).
		Updates(map[string]any{
			"circle_id":  circleID,
			"updated_at": nowMs,
			"revision":   gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return protocol.CircleResultStatus_Error, err
	}
	return protocol.CircleResultStatus_JoinSuccess, nil
}

/////////////////// Circle Join Requests ///////////////////

// SendCircleJoinRequest creates an approval-entry circle request.
func (c *Service) SendCircleJoinRequest(
	ctx context.Context,
	userID int64,
	circleID string,
) (*protocol.CircleResult, error) {
	normalized, ok := normalizeCircleIdentifier(circleID, false)
	if userID <= 0 || !ok {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var result *protocol.CircleResult
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		circle, err := c.findCircleByID(ctx, tx, normalized)
		if err != nil {
			return err
		}
		if circle == nil {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		var profile model.UserProfile
		profileErr := tx.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
		if errors.Is(profileErr, gorm.ErrRecordNotFound) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		if profileErr != nil {
			return profileErr
		}
		var activeMembership int64
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("user_id = ? AND is_active = ?", userID, true).
			Count(&activeMembership).Error; err != nil {
			return err
		}
		if profile.CircleID != nil && *profile.CircleID > 0 || activeMembership > 0 {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_AlreadyJoinAnyCircle}
			return nil
		}
		if profile.CircleUsageRestrictionsEndAt != nil && *profile.CircleUsageRestrictionsEndAt > 0 {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
			return nil
		}
		if profile.PlayerRank < circle.RequiredPlayerRank {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_LessThanNecessaryRank}
			return nil
		}
		if circle.JoinPolicy != int32(protocol.EntryTypes_Approval) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
			return nil
		}
		var inviteCount int64
		if err := tx.WithContext(ctx).Model(&circleInvitationRecord{}).
			Where("circle_id = ? AND invited_user_id = ? AND status = 0", circle.ID, userID).
			Count(&inviteCount).Error; err != nil {
			return err
		}
		if inviteCount > 0 {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_AlreadyInvite}
			return nil
		}
		var requestCount int64
		if err := tx.WithContext(ctx).Model(&circleJoinRequestRecord{}).
			Where("circle_id = ? AND user_id = ? AND status = 0", circle.ID, userID).
			Count(&requestCount).Error; err != nil {
			return err
		}
		if requestCount > 0 {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_AlreadyRequest}
			return nil
		}
		count, err := c.circleMemberCountForManagement(ctx, tx, circle.ID)
		if err != nil {
			return err
		}
		if count >= int64(min(maxCircleMembers, int(circle.MemberLimit))) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_MemberAmountUpperLimit}
			return nil
		}
		if err := tx.WithContext(ctx).Create(&circleJoinRequestRecord{
			CircleID:    circle.ID,
			UserID:      userID,
			Status:      0,
			RequestedAt: nowMs,
		}).Error; err != nil {
			return err
		}
		result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestSuccess}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// resolveCircleJoinRequest resolves circle join request.
func (c *Service) resolveCircleJoinRequest(
	ctx context.Context,
	userID, requestID int64,
	approve bool,
) (*protocol.CircleResult, error) {
	if userID <= 0 || requestID <= 0 {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var result *protocol.CircleResult
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		var request circleJoinRequestRecord
		err := tx.WithContext(ctx).
			Where("id = ? AND status = 0", requestID).Take(&request).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		if err != nil {
			return err
		}
		actor, circle, err := c.loadCircleActor(ctx, tx, userID)
		if err != nil {
			return err
		}
		if actor == nil || circle == nil || actor.CircleID != request.CircleID ||
			(actor.Role != int32(protocol.CircleAuthorities_Leader) &&
				actor.Role != int32(protocol.CircleAuthorities_DeputyLeader)) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
			return nil
		}
		if approve {
			status, err := c.joinCircleInternal(
				ctx, tx, request.UserID, request.CircleID, nowMs,
			)
			if err != nil {
				return err
			}
			if status != protocol.CircleResultStatus_JoinSuccess {
				result = &protocol.CircleResult{ResultStatus: status}
				return nil
			}
		}
		resolvedStatus := int32(2)
		responseStatus := protocol.CircleResultStatus_RejectSuccess
		if approve {
			resolvedStatus = 1
			responseStatus = protocol.CircleResultStatus_ApproveSuccess
		}
		if err := tx.WithContext(ctx).Model(&circleJoinRequestRecord{}).
			Where("id = ?", requestID).
			Updates(map[string]any{"status": resolvedStatus, "resolved_at": nowMs}).Error; err != nil {
			return err
		}
		result = &protocol.CircleResult{ResultStatus: responseStatus}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ApproveCircleJoinRequest approves a pending join request.
func (c *Service) ApproveCircleJoinRequest(
	ctx context.Context,
	userID, requestID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleJoinRequest(ctx, userID, requestID, true)
}

// RejectCircleJoinRequest rejects a pending join request.
func (c *Service) RejectCircleJoinRequest(
	ctx context.Context,
	userID, requestID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleJoinRequest(ctx, userID, requestID, false)
}
