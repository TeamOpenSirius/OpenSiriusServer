package circle

import (
	"context"
	"errors"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Circle Projection ///////////////////

// buildCircleInformation builds circle information.
func (c *Service) buildCircleInformation(
	ctx context.Context,
	db *gorm.DB,
	circle circleRecord,
	memberCount int64,
	viewer *circleViewerContext,
	nowMs int64,
) (*protocol.CircleInformationResult, error) {
	banner, err := c.loadCircleBanner(ctx, db, circle.ID)
	if err != nil {
		return nil, err
	}
	if banner == nil {
		return nil, nil
	}
	var owner model.UserProfile
	err = db.WithContext(ctx).Where("user_id = ?", circle.OwnerUserID).Take(&owner).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ownerCharacterID, ownerAwakening, err := c.loadMainCharacter(
		ctx, db, circle.OwnerUserID, owner.MainUCharacterID,
	)
	if err != nil {
		return nil, err
	}
	if ownerCharacterID == 0 && owner.FavoriteCharacterMasterID != nil {
		ownerCharacterID = *owner.FavoriteCharacterMasterID
	}
	if ownerCharacterID == 0 && owner.IconMasterID != nil {
		ownerCharacterID = *owner.IconMasterID
	}

	var inviteID *int64
	var requestID *int64
	if viewer != nil && viewer.UserID > 0 {
		var invitation struct {
			ID int64 `gorm:"column:id"`
		}
		err = db.WithContext(ctx).Raw(`
			SELECT id FROM circle_invitations
			WHERE circle_id = ? AND invited_user_id = ? AND status = 0
			  AND (expires_at IS NULL OR expires_at > ?)
			ORDER BY id LIMIT 1
		`, circle.ID, viewer.UserID, nowMs).Scan(&invitation).Error
		if err != nil {
			return nil, err
		}
		if invitation.ID > 0 {
			value := invitation.ID
			inviteID = &value
		}
		var request struct {
			ID int64 `gorm:"column:id"`
		}
		err = db.WithContext(ctx).Raw(`
			SELECT id FROM circle_join_requests
			WHERE circle_id = ? AND user_id = ? AND status = 0
			ORDER BY id LIMIT 1
		`, circle.ID, viewer.UserID).Scan(&request).Error
		if err != nil {
			return nil, err
		}
		if request.ID > 0 {
			value := request.ID
			requestID = &value
		}
	}

	status := protocol.CircleResultStatus_SearchSuccess
	if viewer != nil && viewer.UserID > 0 {
		status = resolveCircleResultStatus(circle, memberCount, viewer, inviteID, requestID)
	}
	inviteValue := int64(0)
	if inviteID != nil {
		inviteValue = *inviteID
	}
	iconFrameID := int64(0)
	if owner.IconFrameMasterID != nil {
		iconFrameID = *owner.IconFrameMasterID
	}
	return &protocol.CircleInformationResult{
		UCircleHashedId:        strconv.FormatInt(circle.ID, 10),
		Name:                   circle.Name,
		Comment:                circle.Description,
		PlayTimeStartType:      protocol.PlayTimeTypes(circle.PlayTimeStartType),
		PlayTimeEndType:        protocol.PlayTimeTypes(circle.PlayTimeEndType),
		EntryType:              protocol.EntryTypes(circle.JoinPolicy),
		MemberCount:            int32(memberCount),
		InviteId:               inviteValue,
		ResultStatus:           status,
		CircleBanner:           circleBannerToProtocol(banner),
		MainCharacterMasterId:  ownerCharacterID,
		DisplayAwakeningStatus: ownerAwakening,
		CompanyMasterId:        circle.CompanyMasterID,
		CharacterBaseMasterId:  circle.CharacterBaseMaster,
		IconFameMasterId:       iconFrameID,
	}, nil
}

// resolveCircleResultStatus resolves circle result status.
func resolveCircleResultStatus(
	circle circleRecord,
	memberCount int64,
	viewer *circleViewerContext,
	inviteID *int64,
	requestID *int64,
) protocol.CircleResultStatus {
	if viewer.CurrentCircleID != nil {
		return protocol.CircleResultStatus_AlreadyJoinAnyCircle
	}
	if inviteID != nil {
		return protocol.CircleResultStatus_AlreadyInvite
	}
	if requestID != nil {
		return protocol.CircleResultStatus_AlreadyRequest
	}
	if viewer.PlayerRank < circle.RequiredPlayerRank {
		return protocol.CircleResultStatus_LessThanNecessaryRank
	}
	if memberCount >= int64(circle.MemberLimit) {
		return protocol.CircleResultStatus_MemberAmountUpperLimit
	}
	switch protocol.EntryTypes(circle.JoinPolicy) {
	case protocol.EntryTypes_Free:
		return protocol.CircleResultStatus_FreeEntry
	case protocol.EntryTypes_Approval:
		return protocol.CircleResultStatus_CanJoinCircle
	default:
		return protocol.CircleResultStatus_RequestIllegal
	}
}
