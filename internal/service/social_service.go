package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
)

const (
	FriendshipStatusPending  int32 = 0
	FriendshipStatusAccepted int32 = 1
	FriendshipStatusBlocked  int32 = 2
)

// ListCircles returns recommended circles.
func (c *Container) ListCircles(ctx context.Context, limit int) ([]*protocol.CircleInformationResult, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var rows []model.Circle
	if err := c.DB.WithContext(ctx).Order("id desc").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.CircleInformationResult, 0, len(rows))
	for _, row := range rows {
		var count int64
		c.DB.WithContext(ctx).Model(&model.CircleMember{}).Where("circle_id = ?", row.ID).Count(&count)
		out = append(out, c.circleToInfoResult(row, int32(count), protocol.CircleResultStatus_SearchSuccess))
	}
	return out, nil
}

// SearchCircles searches circles by name substring.
func (c *Container) SearchCircles(ctx context.Context, name string) ([]*protocol.CircleInformationResult, error) {
	q := c.DB.WithContext(ctx).Model(&model.Circle{})
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		q = q.Where("name ILIKE ?", "%"+trimmed+"%")
	}
	var rows []model.Circle
	if err := q.Order("id desc").Limit(50).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.CircleInformationResult, 0, len(rows))
	for _, row := range rows {
		var count int64
		c.DB.WithContext(ctx).Model(&model.CircleMember{}).Where("circle_id = ?", row.ID).Count(&count)
		out = append(out, c.circleToInfoResult(row, int32(count), protocol.CircleResultStatus_SearchSuccess))
	}
	return out, nil
}

// GetCircleByID returns detailed info for a single circle ID (stringified numeric ID).
func (c *Container) GetCircleByID(ctx context.Context, circleID string) (*protocol.CircleInformationResult, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(circleID), 10, 64)
	if err != nil || id <= 0 {
		return c.EmptyCircleInfo(protocol.CircleResultStatus_RequestIllegal), nil
	}
	var row model.Circle
	if err := c.DB.WithContext(ctx).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return c.EmptyCircleInfo(protocol.CircleResultStatus_DataNotFound), nil
		}
		return nil, err
	}
	var count int64
	c.DB.WithContext(ctx).Model(&model.CircleMember{}).Where("circle_id = ?", row.ID).Count(&count)
	return c.circleToInfoResult(row, int32(count), protocol.CircleResultStatus_SearchSuccess), nil
}

// GetMyCircleInfo returns the caller's current circle information.
func (c *Container) GetMyCircleInfo(ctx context.Context, userID int64) (*protocol.MyCircleInformationResult, error) {
	var member model.CircleMember
	err := c.DB.WithContext(ctx).Where("user_id = ?", userID).First(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.EmptyMyCircleInfo(protocol.CircleResultStatus_DataNotFound), nil
	}
	if err != nil {
		return nil, err
	}
	var circle model.Circle
	if err := c.DB.WithContext(ctx).First(&circle, member.CircleID).Error; err != nil {
		return c.EmptyMyCircleInfo(protocol.CircleResultStatus_DataNotFound), nil
	}
	var count int64
	c.DB.WithContext(ctx).Model(&model.CircleMember{}).Where("circle_id = ?", circle.ID).Count(&count)
	return &protocol.MyCircleInformationResult{
		UCircleHashedId:           strconv.FormatInt(circle.ID, 10),
		Name:                      circle.Name,
		Comment:                   circle.Description,
		PlayTimeStartType:         protocol.PlayTimeTypes_None,
		PlayTimeEndType:           protocol.PlayTimeTypes_None,
		EntryType:                 protocol.EntryTypes(circle.JoinPolicy),
		MemberCount:               int32(count),
		MyAuthority:               protocol.CircleAuthorities(member.Role),
		ResultStatus:              protocol.CircleResultStatus_SearchSuccess,
		SupportCompanyInformation: c.EmptySupportCompanyInformation(),
		SupportCompany:            protocol.Companies_None,
		StaminaLastReceivedAt:     time.Time{},
		CircleAuthorityUpdateType: protocol.CircleAuthorityUpdateTypes_None,
	}, nil
}

// GetCircleMemberInfo returns member parameters for a circle.
func (c *Container) GetCircleMemberInfo(ctx context.Context, circleID string) (*protocol.CircleMemberInfoResult, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(circleID), 10, 64)
	if err != nil || id <= 0 {
		return &protocol.CircleMemberInfoResult{
			Parameters:   []*protocol.CircleMemberInfoParameters{},
			ResultStatus: protocol.CircleResultStatus_RequestIllegal,
		}, nil
	}
	var members []model.CircleMember
	if err := c.DB.WithContext(ctx).Where("circle_id = ?", id).Find(&members).Error; err != nil {
		return nil, err
	}
	params := make([]*protocol.CircleMemberInfoParameters, 0, len(members))
	for _, m := range members {
		auth := protocol.CircleAuthorities(m.Role)
		var profile model.UserProfile
		name := ""
		var rank int32
		if err := c.DB.WithContext(ctx).Where("user_id = ?", m.UserID).First(&profile).Error; err == nil {
			name = profile.DisplayName
			rank = profile.PlayerRank
		}
		params = append(params, &protocol.CircleMemberInfoParameters{
			UserId:      strconv.FormatInt(m.UserID, 10),
			UserName:    name,
			PlayerRank:  rank,
			LastLoginAt: c.Clock.NowUTC(),
			Authority:   &auth,
			LeagueClass: protocol.LeagueClassTypes_None,
		})
	}
	return &protocol.CircleMemberInfoResult{
		Parameters:   params,
		ResultStatus: protocol.CircleResultStatus_SearchSuccess,
	}, nil
}

// CreateCircle creates a new circle and enrolls the creator as leader.
func (c *Container) CreateCircle(ctx context.Context, userID int64, payload protocol.CirclePayload) (*protocol.CreateCircleResult, error) {
	var existing model.CircleMember
	if err := c.DB.WithContext(ctx).Where("user_id = ?", userID).First(&existing).Error; err == nil {
		return &protocol.CreateCircleResult{ResultStatus: protocol.CircleResultStatus_AlreadyJoinAnyCircle}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var createdID int64
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		circle := model.Circle{
			Name:        payload.Name,
			Description: payload.Comment,
			LeaderID:    userID,
			JoinPolicy:  int32(payload.EntryType),
			CreatedAt:   nowMs,
			UpdatedAt:   nowMs,
		}
		if err := tx.Create(&circle).Error; err != nil {
			return err
		}
		createdID = circle.ID
		if err := tx.Create(&model.CircleMember{
			CircleID: circle.ID,
			UserID:   userID,
			Role:     int32(protocol.CircleAuthorities_Leader),
			JoinedAt: nowMs,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&model.UserProfile{}).Where("user_id = ?", userID).Update("circle_id", circle.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &protocol.CreateCircleResult{
		ResultStatus:   protocol.CircleResultStatus_CreateSuccess,
		CircleHashedId: strconv.FormatInt(createdID, 10),
	}, nil
}

// JoinCircle adds the caller to a circle if not already in one.
func (c *Container) JoinCircle(ctx context.Context, userID int64, circleID string) (*protocol.CircleResult, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(circleID), 10, 64)
	if err != nil || id <= 0 {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal}, nil
	}
	var existing model.CircleMember
	if err := c.DB.WithContext(ctx).Where("user_id = ?", userID).First(&existing).Error; err == nil {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_AlreadyJoinAnyCircle}, nil
	}
	var circle model.Circle
	if err := c.DB.WithContext(ctx).First(&circle, id).Error; err != nil {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	err = c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.Create(&model.CircleMember{
			CircleID: circle.ID,
			UserID:   userID,
			Role:     int32(protocol.CircleAuthorities_Member),
			JoinedAt: nowMs,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&model.UserProfile{}).Where("user_id = ?", userID).Update("circle_id", circle.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_JoinSuccess}, nil
}

// LeaveCircle removes the caller from their current circle.
func (c *Container) LeaveCircle(ctx context.Context, userID int64, status protocol.CircleResultStatus) (*protocol.CircleResult, error) {
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", userID).Delete(&model.CircleMember{}).Error; err != nil {
			return err
		}
		return tx.Model(&model.UserProfile{}).Where("user_id = ?", userID).Update("circle_id", nil).Error
	})
	if err != nil {
		return nil, err
	}
	return &protocol.CircleResult{ResultStatus: status}, nil
}

// EditCircle updates circle name/description/policy for the leader's circle.
func (c *Container) EditCircle(ctx context.Context, userID int64, payload protocol.CirclePayload) (*protocol.CircleResult, error) {
	var member model.CircleMember
	if err := c.DB.WithContext(ctx).Where("user_id = ?", userID).First(&member).Error; err != nil {
		return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	if err := c.DB.WithContext(ctx).Model(&model.Circle{}).Where("id = ?", member.CircleID).Updates(map[string]any{
		"name":        payload.Name,
		"description": payload.Comment,
		"join_policy": int32(payload.EntryType),
		"updated_at":  nowMs,
	}).Error; err != nil {
		return nil, err
	}
	return &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_EditSuccess}, nil
}

// ListFriends returns friendships matching status for userID.
func (c *Container) ListFriends(ctx context.Context, userID int64, status int32) ([]*protocol.FriendResult, error) {
	var rows []model.SocialFriendship
	if err := c.DB.WithContext(ctx).Where("user_id = ? AND status = ?", userID, status).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.FriendResult, 0, len(rows))
	for _, r := range rows {
		out = append(out, c.buildFriendResult(ctx, r.TargetUserID))
	}
	return out, nil
}

// ListReceivedFriendRequests returns incoming pending friend requests for userID.
func (c *Container) ListReceivedFriendRequests(ctx context.Context, userID int64) ([]*protocol.FriendResult, error) {
	var rows []model.SocialFriendship
	if err := c.DB.WithContext(ctx).Where("target_user_id = ? AND status = ?", userID, FriendshipStatusPending).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.FriendResult, 0, len(rows))
	for _, r := range rows {
		out = append(out, c.buildFriendResult(ctx, r.UserID))
	}
	return out, nil
}

// SendFriendRequest creates a pending friend request from userID to targetID.
func (c *Container) SendFriendRequest(ctx context.Context, userID int64, targetUserID string) (*protocol.FriendRequestResult, error) {
	targetID, err := strconv.ParseInt(strings.TrimSpace(targetUserID), 10, 64)
	if err != nil || targetID <= 0 {
		return &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_DataNotFound}, nil
	}
	if targetID == userID {
		return &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_IsMySelf}, nil
	}
	var existing model.SocialFriendship
	if err := c.DB.WithContext(ctx).Where("user_id = ? AND target_user_id = ?", userID, targetID).First(&existing).Error; err == nil {
		if existing.Status == FriendshipStatusAccepted {
			return &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_IsFriends}, nil
		}
		return &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_IsApplying}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	if err := c.DB.WithContext(ctx).Create(&model.SocialFriendship{
		UserID:       userID,
		TargetUserID: targetID,
		Status:       FriendshipStatusPending,
		CreatedAt:    nowMs,
		UpdatedAt:    nowMs,
	}).Error; err != nil {
		return nil, err
	}
	return &protocol.FriendRequestResult{ResultStatus: protocol.FriendRequestResultStatus_RequestSuccess}, nil
}

// AcceptFriendRequest accepts a pending request from fromUserID to userID.
func (c *Container) AcceptFriendRequest(ctx context.Context, userID int64, fromUserID string) (*protocol.FriendAcceptResult, error) {
	fromID, err := strconv.ParseInt(strings.TrimSpace(fromUserID), 10, 64)
	if err != nil || fromID <= 0 {
		return &protocol.FriendAcceptResult{ResultStatus: protocol.FriendAcceptResultStatus_Canceled}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	err = c.WithTx(ctx, func(tx *gorm.DB) error {
		tx.Model(&model.SocialFriendship{}).
			Where("user_id = ? AND target_user_id = ?", fromID, userID).
			Updates(map[string]any{"status": FriendshipStatusAccepted, "updated_at": nowMs})
		return tx.Create(&model.SocialFriendship{
			UserID:       userID,
			TargetUserID: fromID,
			Status:       FriendshipStatusAccepted,
			CreatedAt:    nowMs,
			UpdatedAt:    nowMs,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return &protocol.FriendAcceptResult{ResultStatus: protocol.FriendAcceptResultStatus_AcceptSuccess}, nil
}

// DeleteFriendship removes a friendship or request edge.
func (c *Container) DeleteFriendship(ctx context.Context, userID, targetID int64) error {
	return c.DB.WithContext(ctx).
		Where("(user_id = ? AND target_user_id = ?) OR (user_id = ? AND target_user_id = ?)", userID, targetID, targetID, userID).
		Delete(&model.SocialFriendship{}).Error
}

// SetBlockedUser creates/updates a block edge.
func (c *Container) SetBlockedUser(ctx context.Context, userID int64, targetUserID string) error {
	targetID, err := strconv.ParseInt(strings.TrimSpace(targetUserID), 10, 64)
	if err != nil || targetID <= 0 {
		return &DomainStateError{Reason: "invalid_target_user_id", StatusCode: 400}
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	_ = c.DB.WithContext(ctx).Where("user_id = ? AND target_user_id = ?", userID, targetID).Delete(&model.SocialFriendship{}).Error
	return c.DB.WithContext(ctx).Create(&model.SocialFriendship{
		UserID:       userID,
		TargetUserID: targetID,
		Status:       FriendshipStatusBlocked,
		CreatedAt:    nowMs,
		UpdatedAt:    nowMs,
	}).Error
}

// SearchFriend searches for a user profile by ID.
func (c *Container) SearchFriend(ctx context.Context, userID int64, targetUserID string) (*protocol.FriendSearchResult, error) {
	targetID, err := strconv.ParseInt(strings.TrimSpace(targetUserID), 10, 64)
	if err != nil || targetID <= 0 {
		return &protocol.FriendSearchResult{ResultStatus: protocol.FriendSearchResultStatus_None}, nil
	}
	var profile model.UserProfile
	if err := c.DB.WithContext(ctx).Where("user_id = ?", targetID).First(&profile).Error; err != nil {
		return &protocol.FriendSearchResult{ResultStatus: protocol.FriendSearchResultStatus_None}, nil
	}
	status := protocol.FriendSearchResultStatus_User
	var rel model.SocialFriendship
	if err := c.DB.WithContext(ctx).Where("user_id = ? AND target_user_id = ?", userID, targetID).First(&rel).Error; err == nil {
		if rel.Status == FriendshipStatusAccepted {
			status = protocol.FriendSearchResultStatus_Friend
		} else if rel.Status == FriendshipStatusPending {
			status = protocol.FriendSearchResultStatus_Request
		}
	}
	return &protocol.FriendSearchResult{
		FriendResult: c.buildFriendResult(ctx, targetID),
		ResultStatus: status,
	}, nil
}

// CreatePhoto persists a photo metadata record and optionally writes image bytes to disk.
func (c *Container) CreatePhoto(ctx context.Context, userID int64, payload protocol.GeneratePhotoPayload) (*protocol.GeneratePhotoResult, error) {
	nowMs := c.Clock.NowUTC().UnixMilli()
	meta, _ := json.Marshal(map[string]any{
		"item_master_id":           payload.ItemMasterId,
		"character_base_master_id": payload.CharacterBaseMasterId,
	})
	row := model.Photo{
		UserID:       userID,
		StorageKey:   fmt.Sprintf("photos/%d/%d/image.jpg", userID, nowMs),
		MetadataJSON: string(meta),
		CreatedAt:    nowMs,
	}
	if err := c.DB.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, err
	}
	storageKey := fmt.Sprintf("photos/%d/%d/image.jpg", userID, row.ID)
	_ = c.DB.WithContext(ctx).Model(&row).Update("storage_key", storageKey).Error
	if len(payload.ImageData) > 0 {
		fullPath := c.photoDiskPath(storageKey, false)
		_ = os.MkdirAll(filepath.Dir(fullPath), 0o755)
		_ = os.WriteFile(fullPath, payload.ImageData, 0o644)
	}
	if len(payload.ThumbnailImageData) > 0 {
		thumbPath := c.photoDiskPath(storageKey, true)
		_ = os.MkdirAll(filepath.Dir(thumbPath), 0o755)
		_ = os.WriteFile(thumbPath, payload.ThumbnailImageData, 0o644)
	}
	return &protocol.GeneratePhotoResult{
		PhotoId:  row.ID,
		FileName: storageKey,
		Rarity:   protocol.PhotoRarities_Rare1,
	}, nil
}

// DeletePhotos deletes photo rows belonging to userID.
func (c *Container) DeletePhotos(ctx context.Context, userID int64, photoIDs []int64) ([]int64, error) {
	if len(photoIDs) == 0 {
		return nil, &DomainStateError{Reason: "empty_photo_ids", StatusCode: 400}
	}
	if err := c.DB.WithContext(ctx).Where("user_id = ? AND id IN ?", userID, photoIDs).Delete(&model.Photo{}).Error; err != nil {
		return nil, err
	}
	return photoIDs, nil
}

// ResolvePhotoFilePath resolves a local photo path safely under the configured data root.
func (c *Container) ResolvePhotoFilePath(fileName string, thumbnail bool) (string, bool) {
	clean := filepath.Clean(strings.TrimPrefix(fileName, "/"))
	if clean == "." || strings.Contains(clean, "..") {
		return "", false
	}
	p := c.photoDiskPath(clean, thumbnail)
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return "", false
	}
	return p, true
}

func (c *Container) photoDiskPath(storageKey string, thumbnail bool) string {
	base := "data/photos"
	if thumbnail {
		return filepath.Join(base, "thumbnail", storageKey)
	}
	return filepath.Join(base, "original", storageKey)
}

func (c *Container) circleToInfoResult(row model.Circle, memberCount int32, status protocol.CircleResultStatus) *protocol.CircleInformationResult {
	return &protocol.CircleInformationResult{
		UCircleHashedId:   strconv.FormatInt(row.ID, 10),
		Name:              row.Name,
		Comment:           row.Description,
		PlayTimeStartType: protocol.PlayTimeTypes_None,
		PlayTimeEndType:   protocol.PlayTimeTypes_None,
		EntryType:         protocol.EntryTypes(row.JoinPolicy),
		MemberCount:       memberCount,
		ResultStatus:      status,
	}
}

func (c *Container) buildFriendResult(ctx context.Context, targetUserID int64) *protocol.FriendResult {
	var profile model.UserProfile
	_ = c.DB.WithContext(ctx).Where("user_id = ?", targetUserID).First(&profile).Error
	return &protocol.FriendResult{
		UserId:                strconv.FormatInt(targetUserID, 10),
		PlayerRank:            profile.PlayerRank,
		Introduction:          profile.Comment,
		LastLoggedInAt:        c.Clock.NowUTC(),
		Name:                  profile.DisplayName,
		IsPublicPlayerRate:    profile.IsPublicPlayerRate,
		IsPublicAlbumMainPage: profile.IsPublicAlbumMainPage,
		LeagueClass:           protocol.LeagueClassTypes_None,
		CharacterRanks:        []*protocol.CharacterRank{},
	}
}

// EmptyCircleInfo builds an empty CircleInformationResult with the specified status.
func (c *Container) EmptyCircleInfo(status protocol.CircleResultStatus) *protocol.CircleInformationResult {
	return &protocol.CircleInformationResult{
		PlayTimeStartType: protocol.PlayTimeTypes_None,
		PlayTimeEndType:   protocol.PlayTimeTypes_None,
		EntryType:         protocol.EntryTypes_None,
		ResultStatus:      status,
	}
}

// EmptyMyCircleInfo builds an empty MyCircleInformationResult with the specified status.
func (c *Container) EmptyMyCircleInfo(status protocol.CircleResultStatus) *protocol.MyCircleInformationResult {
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
func (c *Container) EmptySupportCompanyInformation() *protocol.SupportCompanyInformation {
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
