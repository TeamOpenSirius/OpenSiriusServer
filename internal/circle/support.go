package circle

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Circle Support Projection ///////////////////

// GetMyCircleInfo returns the caller's current circle, banner, and support state.
func (c *Service) GetMyCircleInfo(
	ctx context.Context,
	userID int64,
) (*protocol.MyCircleInformationResult, error) {
	member, circle, err := c.findCircleMembership(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if member == nil || circle == nil {
		return c.EmptyMyCircleInfo(protocol.CircleResultStatus_DataNotFound), nil
	}
	count, err := c.activeCircleMemberCount(ctx, c.DB, circle.ID, false)
	if err != nil {
		return nil, err
	}
	banner, err := c.loadCircleBanner(ctx, c.DB, circle.ID)
	if err != nil {
		return nil, err
	}
	supportInformation, err := c.buildSupportCompanyInformation(ctx, c.DB, circle.ID)
	if err != nil {
		return nil, err
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	dailyAdded := int32(0)
	if member.LastActiveAt != nil && core.SameJSTDay(*member.LastActiveAt, nowMs) {
		dailyAdded = member.Contribution
	}
	hashedID := ""
	if circle.HashedID != nil {
		hashedID = *circle.HashedID
	}
	_ = hashedID
	staminaReceived := time.Time{}
	if member.StaminaLastReceived > 0 {
		staminaReceived = core.JSTWireTimeFromMs(member.StaminaLastReceived)
	}
	return &protocol.MyCircleInformationResult{
		UCircleHashedId:           strconv.FormatInt(circle.ID, 10),
		Name:                      circle.Name,
		Comment:                   circle.Description,
		PlayTimeStartType:         protocol.PlayTimeTypes(circle.PlayTimeStartType),
		PlayTimeEndType:           protocol.PlayTimeTypes(circle.PlayTimeEndType),
		EntryType:                 protocol.EntryTypes(circle.JoinPolicy),
		MemberCount:               int32(count),
		MyAuthority:               protocol.CircleAuthorities(member.Role),
		ResultStatus:              protocol.CircleResultStatus_SearchSuccess,
		CircleBanner:              circleBannerToProtocol(banner),
		CompanyMasterId:           circle.CompanyMasterID,
		CharacterBaseMasterId:     circle.CharacterBaseMaster,
		SupportCompanyInformation: supportInformation,
		SupportCompany:            protocol.Companies(member.SupportCompany),
		DailyAddedSupportPoint:    dailyAdded,
		IsPublishRanking:          circle.IsPublishRanking,
		StaminaLastReceivedAt:     staminaReceived,
		CircleAuthorityUpdateType: protocol.CircleAuthorityUpdateTypes_None,
	}, nil
}

// buildSupportCompanyInformation builds support company information.
func (c *Service) buildSupportCompanyInformation(
	ctx context.Context,
	db *gorm.DB,
	circleID int64,
) (*protocol.SupportCompanyInformation, error) {
	md := c.masterDatabase()
	if md == nil ||
		md.CircleSupportCompanyLevelDetailMaster == nil ||
		md.CircleSupportCompanyLevelLimitMaster == nil {
		return nil, fmt.Errorf("circle support company level master is missing")
	}
	var states []circleSupportCompanyStateRecord
	if err := db.WithContext(ctx).Where("circle_id = ?", circleID).Find(&states).Error; err != nil {
		return nil, err
	}
	stateByCompany := make(map[protocol.Companies]circleSupportCompanyStateRecord, len(states))
	for _, state := range states {
		company := protocol.Companies(state.CompanyMasterID)
		if company < protocol.Companies_Sirius || company > protocol.Companies_Denki {
			return nil, fmt.Errorf("circle support company state is invalid circle_id=%d", circleID)
		}
		if _, exists := stateByCompany[company]; exists {
			return nil, fmt.Errorf("circle support company state is duplicated circle_id=%d", circleID)
		}
		stateByCompany[company] = state
	}
	definitions := make(map[protocol.Companies][]protocol.CircleSupportCompanyLevelDetailMaster)
	for _, row := range md.CircleSupportCompanyLevelDetailMaster.All() {
		if row.Level <= 0 || row.Company < protocol.Companies_Sirius || row.Company > protocol.Companies_Denki {
			continue
		}
		definitions[row.Company] = append(definitions[row.Company], row)
	}
	for _, company := range circleCompanies {
		rows := definitions[company]
		if len(rows) == 0 {
			return nil, fmt.Errorf("circle support company level master is missing company=%d", company)
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Level < rows[j].Level })
		definitions[company] = rows
	}
	limitDefinitions := make([]protocol.CircleSupportCompanyLevelLimitMaster, 0)
	for _, row := range md.CircleSupportCompanyLevelLimitMaster.All() {
		if row.Level > 0 {
			limitDefinitions = append(limitDefinitions, row)
		}
	}
	if len(limitDefinitions) == 0 {
		return nil, fmt.Errorf("circle support company level-limit master is missing")
	}
	sort.Slice(limitDefinitions, func(i, j int) bool {
		return limitDefinitions[i].Level < limitDefinitions[j].Level
	})
	initialLimit := limitDefinitions[0].Level - 1
	maximumLimit := limitDefinitions[len(limitDefinitions)-1].Level
	limitByLevel := make(map[int32]protocol.CircleSupportCompanyLevelLimitMaster, len(limitDefinitions))
	for _, row := range limitDefinitions {
		limitByLevel[row.Level] = row
	}

	var materials []circleSupportCompanyLimitMaterialRecord
	if err := db.WithContext(ctx).Where("circle_id = ?", circleID).Find(&materials).Error; err != nil {
		return nil, err
	}
	materialsByCompany := make(map[protocol.Companies][]circleSupportCompanyLimitMaterialRecord)
	for _, material := range materials {
		company := protocol.Companies(material.CompanyMasterID)
		materialsByCompany[company] = append(materialsByCompany[company], material)
	}
	build := func(company protocol.Companies) (*protocol.SupportCompanyLevelStatus, error) {
		levels := definitions[company]
		initialLevel := levels[0].Level
		level := initialLevel
		levelLimit := initialLimit
		point := int32(0)
		limitCoin := int64(0)
		updatedAt := int64(0)
		if state, exists := stateByCompany[company]; exists {
			level = state.Level
			levelLimit = state.LevelLimit
			if state.Experience < 0 || state.Experience > math.MaxInt32 {
				return nil, fmt.Errorf("circle support point is invalid circle_id=%d", circleID)
			}
			point = int32(state.Experience)
			limitCoin = state.LimitCoinQuantity
			updatedAt = state.UpdatedAt
		}
		if level < 0 || levelLimit < level || levelLimit < initialLimit ||
			levelLimit > maximumLimit || limitCoin < 0 {
			return nil, fmt.Errorf("circle support company limit is invalid circle_id=%d", circleID)
		}
		companyMaterials := materialsByCompany[company]
		progress := make(map[int32]int64, len(companyMaterials))
		for _, material := range companyMaterials {
			if material.MaterialOrder <= 0 || material.Quantity < 0 {
				return nil, fmt.Errorf("circle support material progress is invalid circle_id=%d", circleID)
			}
			if _, exists := progress[material.MaterialOrder]; exists {
				return nil, fmt.Errorf("circle support material progress is duplicated circle_id=%d", circleID)
			}
			progress[material.MaterialOrder] = material.Quantity
		}
		requiredOrders := make([]int32, 0)
		if nextLimit, exists := limitByLevel[levelLimit+1]; exists {
			seen := map[int32]struct{}{}
			for _, detail := range nextLimit.Details {
				if detail.Order > 0 {
					if _, exists := seen[detail.Order]; exists {
						return nil, fmt.Errorf("circle support material master is invalid")
					}
					seen[detail.Order] = struct{}{}
					requiredOrders = append(requiredOrders, detail.Order)
				}
			}
			sort.Slice(requiredOrders, func(i, j int) bool { return requiredOrders[i] < requiredOrders[j] })
		}
		requiredSet := make(map[int32]struct{}, len(requiredOrders))
		for _, order := range requiredOrders {
			requiredSet[order] = struct{}{}
		}
		for order := range progress {
			if _, required := requiredSet[order]; !required {
				return nil, fmt.Errorf("circle support material progress does not match limit circle_id=%d", circleID)
			}
		}
		details := make([]*protocol.SupportCompanyLevelLimitStatusDetail, 0, len(requiredOrders))
		for _, order := range requiredOrders {
			details = append(details, &protocol.SupportCompanyLevelLimitStatusDetail{
				Order:           order,
				CurrentQuantity: progress[order],
			})
		}
		lastLevelUpped := time.Time{}
		if updatedAt > 0 {
			lastLevelUpped = core.JSTWireTimeFromMs(updatedAt)
		}
		return &protocol.SupportCompanyLevelStatus{
			Level:               level,
			CurrentSupportPoint: point,
			LastLevelUppedAt:    lastLevelUpped,
			LevelLimit:          levelLimit,
			LevelLimitStatus: &protocol.SupportCompanyLevelLimitStatus{
				CurrentCoinQuantity: limitCoin,
				Details:             details,
			},
		}, nil
	}
	sirius, err := build(protocol.Companies_Sirius)
	if err != nil {
		return nil, err
	}
	eden, err := build(protocol.Companies_Eden)
	if err != nil {
		return nil, err
	}
	gingaza, err := build(protocol.Companies_Gingaza)
	if err != nil {
		return nil, err
	}
	denki, err := build(protocol.Companies_Denki)
	if err != nil {
		return nil, err
	}
	return &protocol.SupportCompanyInformation{
		Sirius:  sirius,
		Eden:    eden,
		Gingaza: gingaza,
		Denki:   denki,
	}, nil
}

// supportProgression supportProgression implements the support progression helper.
func (c *Service) supportProgression(
	company protocol.Companies,
	persistedLevel *int32,
	persistedLimit *int32,
	persistedPoint int64,
	added int32,
) (int32, int32, int64, error) {
	md := c.masterDatabase()
	if md == nil ||
		md.CircleSupportCompanyLevelDetailMaster == nil ||
		md.CircleSupportCompanyLevelLimitMaster == nil {
		return 0, 0, 0, fmt.Errorf("circle support company master is missing")
	}
	levels := make([]protocol.CircleSupportCompanyLevelDetailMaster, 0)
	for _, row := range md.CircleSupportCompanyLevelDetailMaster.All() {
		if row.Company == company && row.Level > 0 && row.RequiredSupportPoint > 0 {
			levels = append(levels, row)
		}
	}
	if len(levels) == 0 {
		return 0, 0, 0, fmt.Errorf("circle support level master is missing company=%d", company)
	}
	sort.Slice(levels, func(i, j int) bool { return levels[i].Level < levels[j].Level })
	targets := make([]int32, 0)
	for _, row := range md.CircleSupportCompanyLevelLimitMaster.All() {
		if row.Level > 0 {
			targets = append(targets, row.Level)
		}
	}
	if len(targets) == 0 {
		return 0, 0, 0, fmt.Errorf("circle support company level-limit master is missing")
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i] < targets[j] })
	level := levels[0].Level
	if persistedLevel != nil {
		level = *persistedLevel
	}
	limit := targets[0] - 1
	if persistedLimit != nil {
		limit = *persistedLimit
	}
	point := persistedPoint + int64(added)
	if level < levels[0].Level || level > limit || persistedPoint < 0 {
		return 0, 0, 0, fmt.Errorf("circle support state is invalid company=%d", company)
	}
	levelByID := make(map[int32]protocol.CircleSupportCompanyLevelDetailMaster, len(levels))
	for _, row := range levels {
		levelByID[row.Level] = row
	}
	for {
		current, exists := levelByID[level]
		if !exists {
			return 0, 0, 0, fmt.Errorf("circle support level master is missing company=%d level=%d", company, level)
		}
		_, nextExists := levelByID[level+1]
		if point < int64(current.RequiredSupportPoint) || level >= limit || !nextExists {
			break
		}
		point -= int64(current.RequiredSupportPoint)
		level++
	}
	return level, limit, point, nil
}

/////////////////// Currency Update Projection ///////////////////

// readCurrencyUpdate reads currency update.
func (c *Service) readCurrencyUpdate(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	coinFreeOnly bool,
) (*protocol.Currency, error) {
	var profileID int64
	if err := db.WithContext(ctx).Raw(
		"SELECT protocol_object_id FROM user_profiles WHERE user_id = ?", userID,
	).Scan(&profileID).Error; err != nil {
		return nil, err
	}
	var wallets []model.AssetWallet
	if err := db.WithContext(ctx).
		Where("user_id = ? AND currency_master_id = 0 AND currency_type IN (?, ?)",
			userID, currencyTypeJewel, currencyTypeCoin).
		Find(&wallets).Error; err != nil {
		return nil, err
	}
	var jewel, coin model.AssetWallet
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeJewel:
			jewel = wallet
		case currencyTypeCoin:
			coin = wallet
		}
	}
	coinAmount := coin.FreeAmount + coin.PaidAmount
	if coinFreeOnly {
		coinAmount = coin.FreeAmount
	}
	return &protocol.Currency{
		Id:        profileID,
		Coin:      int32(coinAmount),
		FreeJewel: int32(jewel.FreeAmount),
		PaidJewel: int32(jewel.PaidAmount),
	}, nil
}
