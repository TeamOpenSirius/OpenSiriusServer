package circle

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Circle Profile Editing ///////////////////

// EditCircle updates circle profile and search settings.
func (c *Service) EditCircle(
	ctx context.Context,
	userID int64,
	payload protocol.CirclePayload,
) (*protocol.CircleResult, error) {
	identifier, ok := normalizeCircleIdentifier(payload.HashedId, false)
	if userID <= 0 || !ok {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	name := strings.TrimSpace(payload.Name)
	comment := strings.TrimSpace(payload.Comment)
	if name == "" || socialUTF16Length(name) > 32 ||
		socialUTF16Length(comment) > 256 ||
		!isPlayTimeDefined(payload.PlayTimeStartType) ||
		!isPlayTimeDefined(payload.PlayTimeEndType) ||
		(payload.EntryType != protocol.EntryTypes_Free && payload.EntryType != protocol.EntryTypes_Approval) {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_InvalidParameter}, nil
	}
	md := c.masterDatabase()
	if payload.CompanyMasterId != nil && *payload.CompanyMasterId > 0 {
		if md == nil || md.CompanyMaster == nil {
			return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_InvalidParameter}, nil
		}
		if _, found := md.CompanyMaster.Find(*payload.CompanyMasterId); !found {
			return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_InvalidParameter}, nil
		}
	}
	if payload.CharacterBaseMasterId != nil && *payload.CharacterBaseMasterId > 0 {
		if md == nil || md.CharacterBaseMaster == nil {
			return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_InvalidParameter}, nil
		}
		if _, found := md.CharacterBaseMaster.Find(*payload.CharacterBaseMasterId); !found {
			return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_InvalidParameter}, nil
		}
	}
	actor, circle, err := c.loadCircleActor(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if actor == nil || circle == nil || !c.circleActorMatches(actor, circle, identifier) {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}, nil
	}
	if actor.Role != int32(protocol.CircleAuthorities_Leader) &&
		actor.Role != int32(protocol.CircleAuthorities_DeputyLeader) {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	var companyMasterID *int64
	if payload.CompanyMasterId != nil && *payload.CompanyMasterId > 0 {
		value := *payload.CompanyMasterId
		companyMasterID = &value
	}
	var characterBaseMasterID *int64
	if payload.CharacterBaseMasterId != nil && *payload.CharacterBaseMasterId > 0 {
		value := *payload.CharacterBaseMasterId
		characterBaseMasterID = &value
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	if err := c.DB.WithContext(ctx).Model(&circleRecord{}).
		Where("id = ?", circle.ID).
		Updates(map[string]any{
			"name":                     name,
			"description":              comment,
			"join_policy":              int32(payload.EntryType),
			"play_time_start_type":     int32(payload.PlayTimeStartType),
			"play_time_end_type":       int32(payload.PlayTimeEndType),
			"company_master_id":        companyMasterID,
			"character_base_master_id": characterBaseMasterID,
			"updated_at":               nowMs,
			"revision":                 gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return nil, err
	}
	return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_EditSuccess}, nil
}

// setCircleFlag handles setting circle flag.
func (c *Service) setCircleFlag(
	ctx context.Context,
	userID int64,
	column string,
	value bool,
) (*protocol.CircleResult, error) {
	actor, circle, err := c.loadCircleActor(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if actor == nil || circle == nil ||
		(actor.Role != int32(protocol.CircleAuthorities_Leader) &&
			actor.Role != int32(protocol.CircleAuthorities_DeputyLeader)) {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	if err := c.DB.WithContext(ctx).Model(&circleRecord{}).
		Where("id = ?", circle.ID).
		Updates(map[string]any{
			column:       value,
			"updated_at": nowMs,
			"revision":   gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return nil, err
	}
	return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_EditSuccess}, nil
}

/////////////////// Circle Flags and Company ///////////////////

// SetCirclePublishRanking toggles whether the circle is included in rankings.
func (c *Service) SetCirclePublishRanking(
	ctx context.Context,
	userID int64,
	value bool,
) (*protocol.CircleResult, error) {
	return c.setCircleFlag(ctx, userID, "is_publish_ranking", value)
}

// SetCircleVisibleActivityLog toggles visibility of the circle activity log.
func (c *Service) SetCircleVisibleActivityLog(
	ctx context.Context,
	userID int64,
	value bool,
) (*protocol.BooleanResult, error) {
	result, err := c.setCircleFlag(ctx, userID, "visible_activity_log", value)
	if err != nil {
		return nil, err
	}
	return &protocol.BooleanResult{
		IsSuccess: result.ResultStatus == protocol.CircleResultStatus_EditSuccess,
	}, nil
}

// SetCircleSupportCompany sets the caller's support company inside the circle.
func (c *Service) SetCircleSupportCompany(
	ctx context.Context,
	userID int64,
	company protocol.Companies,
) (*protocol.CircleResult, error) {
	if company < protocol.Companies_Sirius || company > protocol.Companies_Denki {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	member, circle, err := c.loadCircleActor(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if member == nil || circle == nil {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	if err := c.DB.WithContext(ctx).Model(&circleMemberRecord{}).
		Where("circle_id = ? AND user_id = ? AND is_active = ?", member.CircleID, userID, true).
		Updates(map[string]any{
			"support_company": int32(company),
			"updated_at":      nowMs,
			"revision":        gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return nil, err
	}
	return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_EditSuccess}, nil
}

/////////////////// Circle Banner ///////////////////

// EditCircleBanner validates and persists a leader's circle banner.
func (c *Service) EditCircleBanner(
	ctx context.Context,
	userID int64,
	payload protocol.BannerPayload,
) (*protocol.BooleanResult, error) {
	identifier, ok := normalizeCircleIdentifier(payload.CircleHashedId, false)
	if !ok {
		return nil, &DomainStateError{Reason: "invalid_circle_hashed_id", StatusCode: 400}
	}
	md := c.masterDatabase()
	if payload.PosterMasterId <= 0 || md == nil || md.PosterMaster == nil {
		return nil, &DomainStateError{Reason: "poster_master_not_found", StatusCode: 400}
	}
	poster, found := md.PosterMaster.Find(payload.PosterMasterId)
	if !found {
		return nil, &DomainStateError{Reason: "poster_master_not_found", StatusCode: 400}
	}
	if math.IsNaN(float64(payload.X1)) || math.IsInf(float64(payload.X1), 0) ||
		math.IsNaN(float64(payload.Y1)) || math.IsInf(float64(payload.Y1), 0) ||
		math.IsNaN(float64(payload.X2)) || math.IsInf(float64(payload.X2), 0) ||
		math.IsNaN(float64(payload.Y2)) || math.IsInf(float64(payload.Y2), 0) {
		return nil, &DomainStateError{Reason: "invalid_coordinates", StatusCode: 400}
	}
	if math.IsNaN(float64(payload.BannerRatio)) || math.IsInf(float64(payload.BannerRatio), 0) ||
		payload.BannerRatio <= 0 {
		return nil, &DomainStateError{Reason: "invalid_banner_ratio", StatusCode: 400}
	}
	if payload.RotationAngle < 0 || payload.RotationAngle >= 360 {
		return nil, &DomainStateError{Reason: "invalid_rotation_angle", StatusCode: 400}
	}
	if payload.DisplayPosterString {
		switch poster.SubTitleDisplayCondition {
		case protocol.PosterSubTitleDisplayConditions_None:
		case protocol.PosterSubTitleDisplayConditions_BreakThroughPhase:
			if poster.SubTitleDisplayConditionValue == nil ||
				*poster.SubTitleDisplayConditionValue < 0 {
				return nil, &DomainStateError{Reason: "invalid_subtitle_condition", StatusCode: 400}
			}
			if *poster.SubTitleDisplayConditionValue > 0 {
				return nil, &DomainStateError{Reason: "subtitle_condition_not_met", StatusCode: 400}
			}
		default:
			return nil, &DomainStateError{Reason: "unsupported_subtitle_condition", StatusCode: 400}
		}
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var result *protocol.BooleanResult
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		circle, err := c.findCircleByID(ctx, tx, identifier)
		if err != nil {
			return err
		}
		if circle == nil {
			return &DomainStateError{Reason: "circle_not_found", StatusCode: 400}
		}
		var member circleMemberRecord
		err = tx.WithContext(ctx).
			Where("circle_id = ? AND user_id = ? AND is_active = ?", circle.ID, userID, true).
			Take(&member).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return &DomainStateError{Reason: "leader_required", StatusCode: 400}
		}
		if err != nil {
			return err
		}
		if member.Role != int32(protocol.CircleAuthorities_Leader) {
			return &DomainStateError{Reason: "leader_required", StatusCode: 400}
		}
		var owned int64
		if err := tx.WithContext(ctx).Model(&model.PosterInstance{}).
			Where("user_id = ? AND poster_master_id = ?", userID, payload.PosterMasterId).
			Count(&owned).Error; err != nil {
			return err
		}
		if owned == 0 {
			return &DomainStateError{Reason: "poster_not_owned", StatusCode: 400}
		}
		banner, err := c.loadCircleBanner(ctx, tx, circle.ID)
		if err != nil {
			return err
		}
		if banner != nil &&
			banner.PosterMasterID == payload.PosterMasterId &&
			banner.X1 == float64(payload.X1) && banner.Y1 == float64(payload.Y1) &&
			banner.X2 == float64(payload.X2) && banner.Y2 == float64(payload.Y2) &&
			banner.RotationAngle == payload.RotationAngle &&
			banner.DisplayPosterString == payload.DisplayPosterString &&
			banner.BannerRatio == float64(payload.BannerRatio) {
			result = &protocol.BooleanResult{IsSuccess: true}
			return nil
		}
		if err := tx.WithContext(ctx).Model(&circleRecord{}).
			Where("id = ?", circle.ID).
			Updates(map[string]any{
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		if banner == nil {
			banner = &circleBannerRecord{CircleID: circle.ID}
		}
		banner.PosterMasterID = payload.PosterMasterId
		banner.X1 = float64(payload.X1)
		banner.Y1 = float64(payload.Y1)
		banner.X2 = float64(payload.X2)
		banner.Y2 = float64(payload.Y2)
		banner.RotationAngle = payload.RotationAngle
		banner.DisplayPosterString = payload.DisplayPosterString
		banner.BannerRatio = float64(payload.BannerRatio)
		banner.UpdatedAt = nowMs
		if err := tx.WithContext(ctx).Save(banner).Error; err != nil {
			return err
		}
		result = &protocol.BooleanResult{IsSuccess: true}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
