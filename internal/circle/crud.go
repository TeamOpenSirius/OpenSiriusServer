package circle

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Circle Lookup ///////////////////

// circleIDMatches circleIDMatches implements the circle id matches helper.
func circleIDMatches(circle circleRecord, identifier string) bool {
	if circle.HashedID != nil && *circle.HashedID == identifier {
		return true
	}
	numericID, err := strconv.ParseInt(identifier, 10, 64)
	return err == nil && numericID == circle.ID
}

// findCircleByID finds circle by id.
func (c *Service) findCircleByID(ctx context.Context, db *gorm.DB, identifier string) (*circleRecord, error) {
	normalized, ok := normalizeCircleIdentifier(identifier, false)
	if !ok {
		return nil, nil
	}
	numericID, _ := strconv.ParseInt(normalized, 10, 64)
	query := db.WithContext(ctx).Model(&circleRecord{}).Where("is_active = ?", true)
	if numericID > 0 {
		query = query.Where("hashed_id = ? OR id = ?", normalized, numericID)
	} else {
		query = query.Where("hashed_id = ?", normalized)
	}
	var circle circleRecord
	err := query.Take(&circle).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &circle, nil
}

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

// findCircleMembership finds circle membership.
func (c *Service) findCircleMembership(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*circleMemberRecord, *circleRecord, error) {
	var member circleMemberRecord
	err := db.WithContext(ctx).
		Where("user_id = ? AND is_active = ?", userID, true).
		Take(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var circle circleRecord
	err = db.WithContext(ctx).
		Where("id = ? AND is_active = ?", member.CircleID, true).
		Take(&circle).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &member, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return &member, &circle, nil
}

// loadCircleViewerContext loads circle viewer context.
func (c *Service) loadCircleViewerContext(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*circleViewerContext, error) {
	var row struct {
		UserID           int64  `gorm:"column:user_id"`
		PublicUserID     int64  `gorm:"column:public_user_id"`
		PlayerRank       int32  `gorm:"column:player_rank"`
		ProfileCircleID  *int64 `gorm:"column:circle_id"`
		RestrictionEndAt *int64 `gorm:"column:circle_usage_restrictions_end_at"`
	}
	err := db.WithContext(ctx).Raw(`
		SELECT p.user_id, a.public_user_id, p.player_rank, p.circle_id,
		       p.circle_usage_restrictions_end_at
		FROM user_profiles p
		JOIN auth_accounts a ON a.id = p.user_id
		WHERE p.user_id = ?
	`, userID).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.UserID == 0 {
		return nil, fmt.Errorf("circle query user profile is missing account_id=%d", userID)
	}
	var currentCircleID *int64
	var membership struct {
		CircleID int64 `gorm:"column:circle_id"`
	}
	err = db.WithContext(ctx).Raw(`
		SELECT m.circle_id
		FROM circle_members m
		JOIN circles c ON c.id = m.circle_id AND c.is_active
		WHERE m.user_id = ? AND m.is_active
		LIMIT 1
	`, userID).Scan(&membership).Error
	if err != nil {
		return nil, err
	}
	if membership.CircleID > 0 {
		value := membership.CircleID
		currentCircleID = &value
	}
	return &circleViewerContext{
		UserID:           row.UserID,
		PublicUserID:     row.PublicUserID,
		PlayerRank:       row.PlayerRank,
		ProfileCircleID:  row.ProfileCircleID,
		CurrentCircleID:  currentCircleID,
		RestrictionEndAt: row.RestrictionEndAt,
	}, nil
}

// activeCircleMemberCount counts the circle member count.
func (c *Service) activeCircleMemberCount(
	ctx context.Context,
	db *gorm.DB,
	circleID int64,
	requireActiveAccount bool,
) (int64, error) {
	query := db.WithContext(ctx).Table("circle_members AS m")
	if requireActiveAccount {
		query = query.Joins("JOIN auth_accounts a ON a.id = m.user_id AND a.status = 0")
	}
	var count int64
	err := query.Where("m.circle_id = ? AND m.is_active = ?", circleID, true).
		Count(&count).Error
	return count, err
}

// loadCircleBanner loads circle banner.
func (c *Service) loadCircleBanner(
	ctx context.Context,
	db *gorm.DB,
	circleID int64,
) (*circleBannerRecord, error) {
	var banner circleBannerRecord
	err := db.WithContext(ctx).Where("circle_id = ?", circleID).Take(&banner).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &banner, nil
}

// circleBannerToProtocol circleBannerToProtocol implements the circle banner to protocol helper.
func circleBannerToProtocol(banner *circleBannerRecord) *protocol.CircleBanner {
	if banner == nil || banner.PosterMasterID <= 0 {
		return nil
	}
	return &protocol.CircleBanner{
		PosterMasterId:      banner.PosterMasterID,
		X1:                  float32(banner.X1),
		Y1:                  float32(banner.Y1),
		X2:                  float32(banner.X2),
		Y2:                  float32(banner.Y2),
		RotationAngle:       banner.RotationAngle,
		DisplayPosterString: banner.DisplayPosterString,
		BannerRatio:         float32(banner.BannerRatio),
	}
}

/////////////////// Circle Queries ///////////////////

// queryCircleInformation queries circle information.
func (c *Service) queryCircleInformation(
	ctx context.Context,
	userID int64,
	limit int,
	hashedID string,
	name string,
	criteria *circleConditionCriteria,
) ([]*protocol.CircleInformationResult, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var viewer *circleViewerContext
	var err error
	if userID > 0 {
		viewer, err = c.loadCircleViewerContext(ctx, c.DB, userID)
		if err != nil {
			return nil, err
		}
	}
	query := c.DB.WithContext(ctx).Model(&circleRecord{}).Where("is_active = ?", true)
	if hashedID != "" {
		normalized, ok := normalizeCircleIdentifier(hashedID, false)
		if !ok {
			return []*protocol.CircleInformationResult{}, nil
		}
		numericID, _ := strconv.ParseInt(normalized, 10, 64)
		if numericID > 0 {
			query = query.Where("hashed_id = ? OR id = ?", normalized, numericID)
		} else {
			query = query.Where("hashed_id = ?", normalized)
		}
	}
	if name != "" {
		query = query.Where("strpos(name, ?) > 0", name)
	}
	if criteria != nil {
		query = query.Where(`
			hashed_id IS NOT NULL AND hashed_id LIKE 'c_%'
			AND btrim(name) <> '' AND member_limit BETWEEN 1 AND 30
			AND join_policy IN (1, 2)
			AND play_time_start_type BETWEEN -1 AND 29
			AND play_time_end_type BETWEEN -1 AND 29
		`)
		if criteria.PlayTimeStartType != int32(protocol.PlayTimeTypes_None) {
			query = query.Where(
				"play_time_start_type = ? AND play_time_end_type = ?",
				criteria.PlayTimeStartType,
				*criteria.PlayTimeEndType,
			)
		}
		if criteria.EntryType != 0 {
			query = query.Where("join_policy = ?", criteria.EntryType)
		}
		switch criteria.CompanyFilterMode {
		case circleCompanyFilterUnset:
			query = query.Where("company_master_id IS NULL")
		case circleCompanyFilterExact:
			query = query.Where("company_master_id = ?", *criteria.CompanyMasterID)
		}
		if criteria.CharacterBaseMasterID != nil {
			query = query.Where("character_base_master_id = ?", *criteria.CharacterBaseMasterID)
		}
	}
	var circles []circleRecord
	if err := query.Order("updated_at DESC, id ASC").Find(&circles).Error; err != nil {
		return nil, err
	}
	type resultRow struct {
		circle  circleRecord
		members int64
		result  *protocol.CircleInformationResult
	}
	rows := make([]resultRow, 0, len(circles))
	for _, circle := range circles {
		count, err := c.activeCircleMemberCount(ctx, c.DB, circle.ID, true)
		if err != nil {
			return nil, err
		}
		if criteria != nil {
			if criteria.MemberCountMinimum != nil && count < int64(*criteria.MemberCountMinimum) {
				continue
			}
			if criteria.MemberCountMaximum != nil && count > int64(*criteria.MemberCountMaximum) {
				continue
			}
			var ownerActive int64
			err = c.DB.WithContext(ctx).Table("auth_accounts").
				Where("id = ? AND status = 0", circle.OwnerUserID).
				Count(&ownerActive).Error
			if err != nil {
				return nil, err
			}
			if ownerActive == 0 {
				continue
			}
		}
		result, err := c.buildCircleInformation(ctx, c.DB, circle, count, viewer, nowMs)
		if err != nil {
			return nil, err
		}
		if result == nil {
			continue
		}
		rows = append(rows, resultRow{circle: circle, members: count, result: result})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		fullI := rows[i].members >= int64(rows[i].circle.MemberLimit)
		fullJ := rows[j].members >= int64(rows[j].circle.MemberLimit)
		if fullI != fullJ {
			return !fullI
		}
		if rows[i].circle.UpdatedAt != rows[j].circle.UpdatedAt {
			return rows[i].circle.UpdatedAt > rows[j].circle.UpdatedAt
		}
		return rows[i].circle.ID < rows[j].circle.ID
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	out := make([]*protocol.CircleInformationResult, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.result)
	}
	return out, nil
}

// ListCircles returns recommended circles without a viewer-specific join state.
func (c *Service) ListCircles(ctx context.Context, limit int) ([]*protocol.CircleInformationResult, error) {
	return c.queryCircleInformation(ctx, 0, limit, "", "", nil)
}

// ListCirclesForUser returns recommended circles with viewer-specific statuses.
func (c *Service) ListCirclesForUser(
	ctx context.Context,
	userID int64,
	limit int,
) ([]*protocol.CircleInformationResult, error) {
	rows, err := c.queryCircleInformation(ctx, userID, limit, "", "", nil)
	if err != nil {
		return nil, err
	}
	return markCircleSearchResults(rows), nil
}

// SearchCircles searches circles by name substring without viewer context.
func (c *Service) SearchCircles(ctx context.Context, name string) ([]*protocol.CircleInformationResult, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || socialUTF16Length(trimmed) > 64 {
		return []*protocol.CircleInformationResult{}, nil
	}
	return c.queryCircleInformation(ctx, 0, 20, "", trimmed, nil)
}

// SearchCirclesForUser searches circles by name substring with viewer statuses.
func (c *Service) SearchCirclesForUser(
	ctx context.Context,
	userID int64,
	name string,
) ([]*protocol.CircleInformationResult, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || socialUTF16Length(trimmed) > 64 {
		return []*protocol.CircleInformationResult{}, nil
	}
	rows, err := c.queryCircleInformation(ctx, userID, 20, "", trimmed, nil)
	if err != nil {
		return nil, err
	}
	return markCircleSearchResults(rows), nil
}

// SearchCirclesByCondition searches circles using the supplied filter payload.
func (c *Service) SearchCirclesByCondition(
	ctx context.Context,
	userID int64,
	payload protocol.CirclePayload,
) ([]*protocol.CircleInformationResult, error) {
	criteria, err := c.buildCircleConditionCriteria(payload)
	if err != nil {
		return nil, err
	}
	rows, err := c.queryCircleInformation(ctx, userID, 20, "", "", criteria)
	if err != nil {
		return nil, err
	}
	return markCircleSearchResults(rows), nil
}

// markCircleSearchResults marks circle search results.
func markCircleSearchResults(
	results []*protocol.CircleInformationResult,
) []*protocol.CircleInformationResult {
	for _, result := range results {
		if result != nil {
			result.ResultStatus = protocol.CircleResultStatus_SearchSuccess
		}
	}
	return results
}

// buildCircleConditionCriteria builds circle condition criteria.
func (c *Service) buildCircleConditionCriteria(
	payload protocol.CirclePayload,
) (*circleConditionCriteria, error) {
	if !isPlayTimeDefined(payload.PlayTimeStartType) || !isPlayTimeDefined(payload.PlayTimeEndType) {
		return nil, &DomainStateError{Reason: "invalid_play_time", StatusCode: 400}
	}
	start := int32(payload.PlayTimeStartType)
	var end *int32
	if start != int32(protocol.PlayTimeTypes_None) {
		if payload.PlayTimeEndType == protocol.PlayTimeTypes_None {
			return nil, &DomainStateError{Reason: "invalid_play_time", StatusCode: 400}
		}
		value := int32(payload.PlayTimeEndType)
		end = &value
	}
	if !isEntryTypeDefined(payload.EntryType) || !isMemberSearchTypeDefined(payload.MemberType) {
		return nil, &DomainStateError{Reason: "invalid_condition_enum", StatusCode: 400}
	}
	var minimum, maximum *int32
	switch payload.MemberType {
	case protocol.SearchCircleMemberConditionTypes_None:
	case protocol.SearchCircleMemberConditionTypes_OneToFive:
		minValue, maxValue := int32(1), int32(20)
		minimum, maximum = &minValue, &maxValue
	case protocol.SearchCircleMemberConditionTypes_SixToNine:
		minValue, maxValue := int32(21), int32(29)
		minimum, maximum = &minValue, &maxValue
	default:
		return nil, &DomainStateError{Reason: "invalid_member_type", StatusCode: 400}
	}
	md := c.masterDatabase()
	companyMode := circleCompanyFilterAny
	var companyMasterID *int64
	if payload.CompanyMasterId != nil {
		if *payload.CompanyMasterId == 999 {
			companyMode = circleCompanyFilterAny
		} else {
			value := *payload.CompanyMasterId
			if value <= 0 || md == nil || md.CompanyMaster == nil {
				return nil, &DomainStateError{Reason: "invalid_company_master_id", StatusCode: 400}
			}
			if _, ok := md.CompanyMaster.Find(value); !ok {
				return nil, &DomainStateError{Reason: "invalid_company_master_id", StatusCode: 400}
			}
			companyMasterID = &value
			companyMode = circleCompanyFilterExact
		}
	} else {
		companyMode = circleCompanyFilterUnset
	}
	var characterBaseMasterID *int64
	if payload.CharacterBaseMasterId != nil && *payload.CharacterBaseMasterId != 0 {
		value := *payload.CharacterBaseMasterId
		if value <= 0 || md == nil || md.CharacterBaseMaster == nil {
			return nil, &DomainStateError{Reason: "invalid_character_base_master_id", StatusCode: 400}
		}
		if _, ok := md.CharacterBaseMaster.Find(value); !ok {
			return nil, &DomainStateError{Reason: "invalid_character_base_master_id", StatusCode: 400}
		}
		characterBaseMasterID = &value
	}
	return &circleConditionCriteria{
		PlayTimeStartType:     start,
		PlayTimeEndType:       end,
		EntryType:             int32(payload.EntryType),
		MemberCountMinimum:    minimum,
		MemberCountMaximum:    maximum,
		CompanyFilterMode:     companyMode,
		CompanyMasterID:       companyMasterID,
		CharacterBaseMasterID: characterBaseMasterID,
		requireActiveOwner:    true,
	}, nil
}

// isPlayTimeDefined reports whether play time defined.
func isPlayTimeDefined(value protocol.PlayTimeTypes) bool {
	return value >= protocol.PlayTimeTypes_None && value <= protocol.PlayTimeTypes_TwentyNine
}

// isEntryTypeDefined reports whether entry type defined.
func isEntryTypeDefined(value protocol.EntryTypes) bool {
	return value == protocol.EntryTypes_None ||
		value == protocol.EntryTypes_Free ||
		value == protocol.EntryTypes_Approval
}

// isMemberSearchTypeDefined reports whether member search type defined.
func isMemberSearchTypeDefined(value protocol.SearchCircleMemberConditionTypes) bool {
	return value == protocol.SearchCircleMemberConditionTypes_None ||
		value == protocol.SearchCircleMemberConditionTypes_OneToFive ||
		value == protocol.SearchCircleMemberConditionTypes_SixToNine
}

/////////////////// Circle Detail and Join Preflight ///////////////////

// GetCircleByID returns detailed info without a viewer-specific join state.
func (c *Service) GetCircleByID(
	ctx context.Context,
	circleID string,
) (*protocol.CircleInformationResult, error) {
	rows, err := c.queryCircleInformation(ctx, 0, 1, circleID, "", nil)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return c.EmptyCircleInfo(protocol.CircleResultStatus_DataNotFound), nil
	}
	return rows[0], nil
}

// GetCircleByIDForUser returns detailed info with viewer-specific join state.
func (c *Service) GetCircleByIDForUser(
	ctx context.Context,
	userID int64,
	circleID string,
) (*protocol.CircleInformationResult, error) {
	normalized := strings.TrimSpace(circleID)
	if userID <= 0 || normalized == "" ||
		socialUTF16Length(normalized) > maxCircleIdentifierLength {
		return c.EmptyCircleInfo(protocol.CircleResultStatus_RequestIllegal), nil
	}
	rows, err := c.queryCircleInformation(ctx, userID, 1, circleID, "", nil)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return c.EmptyCircleInfo(protocol.CircleResultStatus_DataNotFound), nil
	}
	return rows[0], nil
}

// JoinPreRequest evaluates whether the caller may join a circle.
func (c *Service) JoinPreRequest(
	ctx context.Context,
	userID int64,
	circleID string,
) (*protocol.CircleResult, error) {
	normalized := strings.TrimSpace(circleID)
	if userID <= 0 || normalized == "" ||
		socialUTF16Length(normalized) > maxCircleIdentifierLength {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	circle, err := c.findCircleByID(ctx, c.DB, normalized)
	if err != nil {
		return nil, err
	}
	if circle == nil {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}, nil
	}
	viewer, err := c.loadCircleViewerContext(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if viewer.CurrentCircleID != nil ||
		(viewer.ProfileCircleID != nil && *viewer.ProfileCircleID > 0) {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_AlreadyJoinAnyCircle}, nil
	}
	if viewer.RestrictionEndAt != nil && *viewer.RestrictionEndAt >= nowMs {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	if viewer.PlayerRank < circle.RequiredPlayerRank {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_LessThanNecessaryRank}, nil
	}
	count, err := c.activeCircleMemberCount(ctx, c.DB, circle.ID, true)
	if err != nil {
		return nil, err
	}
	if count >= int64(min(maxCircleMembers, int(circle.MemberLimit))) {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_MemberAmountUpperLimit}, nil
	}
	var invitationCount int64
	err = c.DB.WithContext(ctx).Model(&circleInvitationRecord{}).
		Where("circle_id = ? AND invited_user_id = ? AND status = 0", circle.ID, userID).
		Count(&invitationCount).Error
	if err != nil {
		return nil, err
	}
	if invitationCount > 0 {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_AlreadyInvite}, nil
	}
	var requestCount int64
	err = c.DB.WithContext(ctx).Model(&circleJoinRequestRecord{}).
		Where("circle_id = ? AND user_id = ? AND status = 0", circle.ID, userID).
		Count(&requestCount).Error
	if err != nil {
		return nil, err
	}
	if requestCount > 0 {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_AlreadyRequest}, nil
	}
	switch protocol.EntryTypes(circle.JoinPolicy) {
	case protocol.EntryTypes_Free:
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_FreeEntry}, nil
	case protocol.EntryTypes_Approval:
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_PreRequestSuccess}, nil
	default:
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
}

/////////////////// Empty Results ///////////////////

// EmptyCircleInfo builds an empty CircleInformationResult with the specified status.
func (c *Service) EmptyCircleInfo(status protocol.CircleResultStatus) *protocol.CircleInformationResult {
	return &protocol.CircleInformationResult{
		PlayTimeStartType: protocol.PlayTimeTypes_None,
		PlayTimeEndType:   protocol.PlayTimeTypes_None,
		EntryType:         protocol.EntryTypes_None,
		ResultStatus:      status,
	}
}

// EmptyMyCircleInfo builds an empty MyCircleInformationResult with the specified status.
func (c *Service) EmptyMyCircleInfo(status protocol.CircleResultStatus) *protocol.MyCircleInformationResult {
	return &protocol.MyCircleInformationResult{
		PlayTimeStartType:         protocol.PlayTimeTypes_None,
		PlayTimeEndType:           protocol.PlayTimeTypes_None,
		EntryType:                 protocol.EntryTypes_None,
		MyAuthority:               protocol.CircleAuthorities_None,
		ResultStatus:              status,
		SupportCompany:            protocol.Companies_None,
		CircleAuthorityUpdateType: protocol.CircleAuthorityUpdateTypes_None,
	}
}

// EmptySupportCompanyInformation builds a zeroed SupportCompanyInformation with non-nil Details slices.
func (c *Service) EmptySupportCompanyInformation() *protocol.SupportCompanyInformation {
	emptyLevel := func() *protocol.SupportCompanyLevelStatus {
		return &protocol.SupportCompanyLevelStatus{
			LevelLimitStatus: &protocol.SupportCompanyLevelLimitStatus{
				Details: []*protocol.SupportCompanyLevelLimitStatusDetail{},
			},
		}
	}
	return &protocol.SupportCompanyInformation{
		Sirius:  emptyLevel(),
		Eden:    emptyLevel(),
		Gingaza: emptyLevel(),
		Denki:   emptyLevel(),
	}
}
