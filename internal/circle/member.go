package circle

import (
	"context"
	"errors"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Membership Helpers ///////////////////

// addCircleJoinLog addCircleJoinLog implements the add circle join log helper.
func (c *Service) addCircleJoinLog(
	ctx context.Context,
	tx *gorm.DB,
	circleID, userID int64,
	profile model.UserProfile,
	nowMs int64,
) error {
	characterMasterID, awakening, err := c.loadMainCharacter(
		ctx, tx, userID, profile.MainUCharacterID,
	)
	if err != nil {
		return err
	}
	if characterMasterID == 0 && profile.IconMasterID != nil {
		characterMasterID = *profile.IconMasterID
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO realtime_circle_activity_logs (
			circle_id, actor_account_id, actor_hash_user_id, actor_name,
			main_character_master_id, display_awakening_status, log_type,
			log_value, logged_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, ?)
	`, circleID, userID, profile.HashUserID, profile.DisplayName,
		characterMasterID, awakening, int32(protocol.ActivityLogTypes_JoinCircle),
		nowMs, nowMs).Error; err != nil {
		return err
	}
	iconFrameID := int64(190001)
	if profile.IconFrameMasterID != nil {
		iconFrameID = *profile.IconFrameMasterID
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO realtime_circle_chats (
			circle_id, sender_account_id, sender_hash_user_id, message,
			stamp_master_id, chat_type, sender_name, main_character_master_id,
			display_awakening_status, mention_hash_user_id, icon_frame_master_id,
			sent_at, deleted_at, deleted_by_account_id, created_at
		) VALUES (?, ?, ?, '', NULL, ?, ?, ?, ?, NULL, ?, ?, NULL, NULL, ?)
	`, circleID, userID, profile.HashUserID,
		int32(protocol.CircleChatTypes_JoinCircle), profile.DisplayName,
		characterMasterID, awakening, iconFrameID, nowMs, nowMs).Error
}

// loadCircleActor loads circle actor.
func (c *Service) loadCircleActor(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*circleMemberRecord, *circleRecord, error) {
	return c.findCircleMembership(ctx, db, userID)
}

// loadCircleStaff loads circle staff.
func (c *Service) loadCircleStaff(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*circleMemberRecord, *circleRecord, error) {
	member, circle, err := c.loadCircleActor(ctx, db, userID)
	if err != nil || member == nil || circle == nil {
		return member, circle, err
	}
	if member.Role != int32(protocol.CircleAuthorities_Leader) &&
		member.Role != int32(protocol.CircleAuthorities_DeputyLeader) {
		return nil, nil, nil
	}
	return member, circle, nil
}

// circleActorMatches circleActorMatches implements the circle actor matches helper.
func (c *Service) circleActorMatches(member *circleMemberRecord, circle *circleRecord, identifier string) bool {
	if member == nil || circle == nil {
		return false
	}
	normalized, ok := normalizeCircleIdentifier(identifier, false)
	if !ok || member.CircleID != circle.ID {
		return false
	}
	return circleIDMatches(*circle, normalized)
}

// circleMemberCountForManagement circleMemberCountForManagement implements the circle member count for management helper.
func (c *Service) circleMemberCountForManagement(
	ctx context.Context,
	db *gorm.DB,
	circleID int64,
) (int64, error) {
	var count int64
	err := db.WithContext(ctx).Model(&circleMemberRecord{}).
		Where("circle_id = ? AND is_active = ?", circleID, true).
		Count(&count).Error
	return count, err
}

/////////////////// Join and Leave ///////////////////

// JoinCircle joins a free-entry circle.
func (c *Service) JoinCircle(
	ctx context.Context,
	userID int64,
	circleID string,
) (*protocol.CircleResult, error) {
	normalized, ok := normalizeCircleIdentifier(circleID, true)
	if userID <= 0 || !ok {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	result := protocol.CircleResultStatus_Error
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		circle, err := c.findCircleByID(ctx, tx, normalized)
		if err != nil {
			return err
		}
		var account model.AuthAccount
		accountErr := tx.WithContext(ctx).
			Where("id = ? AND status = 0", userID).Take(&account).Error
		if errors.Is(accountErr, gorm.ErrRecordNotFound) {
			result = protocol.CircleResultStatus_DataNotFound
			return nil
		}
		if accountErr != nil {
			return accountErr
		}
		var profile model.UserProfile
		profileErr := tx.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
		if errors.Is(profileErr, gorm.ErrRecordNotFound) || circle == nil {
			result = protocol.CircleResultStatus_DataNotFound
			return nil
		}
		if profileErr != nil {
			return profileErr
		}
		var current circleMemberRecord
		currentErr := tx.WithContext(ctx).
			Where("user_id = ? AND is_active = ?", userID, true).Take(&current).Error
		if currentErr == nil && current.CircleID == circle.ID {
			result = protocol.CircleResultStatus_JoinSuccess
			return nil
		}
		if currentErr != nil && !errors.Is(currentErr, gorm.ErrRecordNotFound) {
			return currentErr
		}
		if currentErr == nil || (profile.CircleID != nil && *profile.CircleID > 0) {
			result = protocol.CircleResultStatus_AlreadyJoinAnyCircle
			return nil
		}
		if profile.CircleUsageRestrictionsEndAt != nil &&
			*profile.CircleUsageRestrictionsEndAt >= nowMs {
			result = protocol.CircleResultStatus_RequestIllegal
			return nil
		}
		if profile.PlayerRank < circle.RequiredPlayerRank {
			result = protocol.CircleResultStatus_LessThanNecessaryRank
			return nil
		}
		if circle.JoinPolicy != int32(protocol.EntryTypes_Free) {
			result = protocol.CircleResultStatus_RequestIllegal
			return nil
		}
		var locked circleRecord
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", circle.ID).Take(&locked).Error; err != nil {
			return err
		}
		count, err := c.activeCircleMemberCount(ctx, tx, circle.ID, true)
		if err != nil {
			return err
		}
		limit := min(maxCircleMembers, int(circle.MemberLimit))
		if limit <= 0 || count >= int64(limit) {
			result = protocol.CircleResultStatus_MemberAmountUpperLimit
			return nil
		}
		var old circleMemberRecord
		oldErr := tx.WithContext(ctx).
			Where("circle_id = ? AND user_id = ?", circle.ID, userID).
			Take(&old).Error
		if errors.Is(oldErr, gorm.ErrRecordNotFound) {
			if err := tx.WithContext(ctx).Create(&circleMemberRecord{
				CircleID:            circle.ID,
				UserID:              userID,
				Role:                int32(protocol.CircleAuthorities_Member),
				JoinedAt:            nowMs,
				LastActiveAt:        &nowMs,
				IsActive:            true,
				StaminaLastReceived: nowMs,
				UpdatedAt:           nowMs,
				Revision:            1,
			}).Error; err != nil {
				return err
			}
		} else if oldErr != nil {
			return oldErr
		} else {
			if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
				Where("circle_id = ? AND user_id = ?", circle.ID, userID).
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
				return err
			}
		}
		if err := tx.WithContext(ctx).Model(&model.UserProfile{}).
			Where("user_id = ?", userID).
			Updates(map[string]any{
				"circle_id":  circle.ID,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).
			Where("circle_id = ? AND user_id = ? AND status = 0", circle.ID, userID).
			Delete(&circleJoinRequestRecord{}).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).
			Where("circle_id = ? AND invited_user_id = ? AND status = 0", circle.ID, userID).
			Delete(&circleInvitationRecord{}).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&circleRecord{}).
			Where("id = ?", circle.ID).
			Updates(map[string]any{
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		if err := c.addCircleJoinLog(ctx, tx, circle.ID, userID, profile, nowMs); err != nil {
			return err
		}
		result = protocol.CircleResultStatus_JoinSuccess
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &protocol.CircleResult{ResultStatus: result}, nil
}

// ExpelCircleMember removes a member according to leader/deputy permissions.
func (c *Service) ExpelCircleMember(
	ctx context.Context,
	userID int64,
	circleID, targetPublicUserID string,
) (*protocol.CircleResult, error) {
	normalizedCircleID, circleOK := normalizeCircleIdentifier(circleID, false)
	targetPublicID, publicErr := parsePublicUserID(targetPublicUserID)
	if userID <= 0 || !circleOK || publicErr != nil {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	var result *protocol.CircleResult
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		actor, circle, err := c.loadCircleActor(ctx, tx, userID)
		if err != nil {
			return err
		}
		if actor == nil || circle == nil || !c.circleActorMatches(actor, circle, normalizedCircleID) ||
			(actor.Role != int32(protocol.CircleAuthorities_Leader) &&
				actor.Role != int32(protocol.CircleAuthorities_DeputyLeader)) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
			return nil
		}
		target, err := c.findActiveAccountByPublicID(ctx, tx, targetPublicID)
		if err != nil {
			return err
		}
		if target == nil || target.ID == userID {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		var member circleMemberRecord
		err = tx.WithContext(ctx).
			Where("circle_id = ? AND user_id = ? AND is_active = ?", circle.ID, target.ID, true).
			Take(&member).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		if err != nil {
			return err
		}
		if member.Role == int32(protocol.CircleAuthorities_Leader) ||
			(actor.Role == int32(protocol.CircleAuthorities_DeputyLeader) &&
				member.Role == int32(protocol.CircleAuthorities_DeputyLeader)) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
			return nil
		}
		if err := c.removeCircleMember(ctx, tx, &member, c.Clock.NowUTC().UnixMilli()); err != nil {
			return err
		}
		result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_ExpulsionSuccess}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// removeCircleMember handles removing circle member.
func (c *Service) removeCircleMember(
	ctx context.Context,
	tx *gorm.DB,
	member *circleMemberRecord,
	nowMs int64,
) error {
	if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
		Where("circle_id = ? AND user_id = ?", member.CircleID, member.UserID).
		Updates(map[string]any{
			"is_active":  false,
			"role":       int32(protocol.CircleAuthorities_Member),
			"updated_at": nowMs,
			"revision":   gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return err
	}
	return tx.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ? AND circle_id = ?", member.UserID, member.CircleID).
		Updates(map[string]any{
			"circle_id":  nil,
			"updated_at": nowMs,
			"revision":   gorm.Expr("revision + 1"),
		}).Error
}

// ResignCircle leaves a circle. A sole leader disbands it.
func (c *Service) ResignCircle(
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
		actor, circle, err := c.loadCircleActor(ctx, tx, userID)
		if err != nil {
			return err
		}
		if actor == nil || circle == nil || !c.circleActorMatches(actor, circle, normalized) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		if actor.Role == int32(protocol.CircleAuthorities_Leader) {
			var others int64
			if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
				Where("circle_id = ? AND is_active = ? AND user_id <> ?", actor.CircleID, true, userID).
				Count(&others).Error; err != nil {
				return err
			}
			if others > 0 {
				result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
				return nil
			}
			if err := tx.WithContext(ctx).Model(&circleRecord{}).
				Where("id = ?", actor.CircleID).
				Updates(map[string]any{
					"is_active":  false,
					"updated_at": nowMs,
					"revision":   gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
		}
		if err := c.removeCircleMember(ctx, tx, actor, nowMs); err != nil {
			return err
		}
		result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_ResignationSuccess}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ReleaseCircle disbands a circle as its leader.
func (c *Service) ReleaseCircle(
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
		actor, circle, err := c.loadCircleActor(ctx, tx, userID)
		if err != nil {
			return err
		}
		if actor == nil || circle == nil || !c.circleActorMatches(actor, circle, normalized) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}
			return nil
		}
		if actor.Role != int32(protocol.CircleAuthorities_Leader) {
			result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}
			return nil
		}
		if err := tx.WithContext(ctx).Model(&circleRecord{}).
			Where("id = ?", circle.ID).
			Updates(map[string]any{
				"is_active":  false,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		var members []circleMemberRecord
		if err := tx.WithContext(ctx).
			Where("circle_id = ? AND is_active = ?", circle.ID, true).
			Find(&members).Error; err != nil {
			return err
		}
		for index := range members {
			if err := c.removeCircleMember(ctx, tx, &members[index], nowMs); err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Model(&circleJoinRequestRecord{}).
			Where("circle_id = ? AND status = 0", circle.ID).
			Updates(map[string]any{"status": 3, "resolved_at": nowMs}).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&circleInvitationRecord{}).
			Where("circle_id = ? AND status = 0", circle.ID).
			Updates(map[string]any{"status": 3, "resolved_at": nowMs}).Error; err != nil {
			return err
		}
		result = &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_ReleaseSuccess}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// LeaveCircle preserves the old wrapper API and delegates to the exact operation.
func (c *Service) LeaveCircle(
	ctx context.Context,
	userID int64,
	status protocol.CircleResultStatus,
) (*protocol.CircleResult, error) {
	member, circle, err := c.findCircleMembership(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if member == nil || circle == nil {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}, nil
	}
	identifier := ""
	if circle.HashedID != nil {
		identifier = *circle.HashedID
	}
	var result *protocol.CircleResult
	if status == protocol.CircleResultStatus_ReleaseSuccess {
		result, err = c.ReleaseCircle(ctx, userID, identifier)
	} else {
		result, err = c.ResignCircle(ctx, userID, identifier)
	}
	if err != nil {
		return nil, err
	}
	if status != protocol.CircleResultStatus_ResignationSuccess &&
		status != protocol.CircleResultStatus_ReleaseSuccess {
		result.ResultStatus = status
	}
	return result, nil
}
