package circle

import (
	"context"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Member Search Projection ///////////////////

// buildCircleMemberParameters builds circle member parameters.
func (c *Service) buildCircleMemberParameters(
	ctx context.Context,
	db *gorm.DB,
	viewerID int64,
	targetUserID int64,
	authority *protocol.CircleAuthorities,
	inviteID, requestID *int64,
) (*protocol.CircleMemberParameters, error) {
	friend, err := c.buildFriendResultForViewer(ctx, db, viewerID, targetUserID)
	if err != nil || friend == nil {
		return nil, err
	}
	return &protocol.CircleMemberParameters{
		UserId:                 friend.UserId,
		UserName:               friend.Name,
		PlayerRank:             friend.PlayerRank,
		LastLoginAt:            friend.LastLoggedInAt,
		Authority:              authority,
		InviteId:               inviteID,
		RequestId:              requestID,
		TrophyMasterId1:        friend.TrophyMasterId1,
		TrophyMasterId2:        friend.TrophyMasterId2,
		TrophyMasterId3:        friend.TrophyMasterId3,
		MainCharacterMasterId:  friend.MainCharacterMasterId,
		DisplayAwakeningStatus: friend.DisplayAwakeningStatus,
		IconFameMasterId:       friend.IconFrameMasterId,
	}, nil
}

// GetCircleMemberInfo returns ordered active members and the circle banner.
func (c *Service) GetCircleMemberInfo(
	ctx context.Context,
	circleID string,
) (*protocol.CircleMemberInfoResult, error) {
	normalized := strings.TrimSpace(circleID)
	if normalized == "" ||
		socialUTF16Length(normalized) > maxCircleIdentifierLength {
		return &protocol.CircleMemberInfoResult{
			Parameters:   []*protocol.CircleMemberInfoParameters{},
			ResultStatus: protocol.CircleResultStatus_RequestIllegal,
		}, nil
	}
	circle, err := c.findCircleByID(ctx, c.DB, normalized)
	if err != nil {
		return nil, err
	}
	if circle == nil {
		return &protocol.CircleMemberInfoResult{
			Parameters:   []*protocol.CircleMemberInfoParameters{},
			ResultStatus: protocol.CircleResultStatus_DataNotFound,
		}, nil
	}
	banner, err := c.loadCircleBanner(ctx, c.DB, circle.ID)
	if err != nil {
		return nil, err
	}
	var members []struct {
		AccountID    int64 `gorm:"column:account_id"`
		PublicUserID int64 `gorm:"column:public_user_id"`
		Authority    int32 `gorm:"column:role"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, a.public_user_id, m.role
		FROM circle_members m
		JOIN auth_accounts a ON a.id = m.user_id AND a.status = 0
		WHERE m.circle_id = ? AND m.is_active
		ORDER BY m.role DESC, m.joined_at, m.user_id
	`, circle.ID).Scan(&members).Error; err != nil {
		return nil, err
	}
	parameters := make([]*protocol.CircleMemberInfoParameters, 0, len(members))
	for _, member := range members {
		friend, err := c.buildFriendResultForViewer(ctx, c.DB, 0, member.AccountID)
		if err != nil {
			return nil, err
		}
		if friend == nil {
			continue
		}
		authority := protocol.CircleAuthorities(member.Authority)
		var playerRate *string
		if friend.PlayerRate != nil {
			value := strconv.FormatFloat(*friend.PlayerRate, 'f', -1, 64)
			playerRate = &value
		}
		parameters = append(parameters, &protocol.CircleMemberInfoParameters{
			UserId:                 friend.UserId,
			UserName:               friend.Name,
			PlayerRank:             friend.PlayerRank,
			LastLoginAt:            friend.LastLoggedInAt,
			Authority:              &authority,
			TrophyMasterId1:        friend.TrophyMasterId1,
			TrophyMasterId2:        friend.TrophyMasterId2,
			TrophyMasterId3:        friend.TrophyMasterId3,
			MainCharacterMasterId:  friend.MainCharacterMasterId,
			DisplayAwakeningStatus: friend.DisplayAwakeningStatus,
			PlayerRate:             playerRate,
			IsPublicPlayerRate:     friend.IsPublicPlayerRate,
			LeagueClass:            friend.LeagueClass,
			IconFameMasterId:       friend.IconFrameMasterId,
		})
	}
	return &protocol.CircleMemberInfoResult{
		Parameters:   parameters,
		ResultStatus: protocol.CircleResultStatus_SearchSuccess,
		CircleBanner: circleBannerToProtocol(banner),
	}, nil
}

/////////////////// Candidate Search ///////////////////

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
	`, userID, friendshipStatusAccepted, userID, userID,
		userID, userID, userID, userID).Scan(&ids).Error
	return ids, err
}

// searchCircleCandidates handles searching circle candidates.
func (c *Service) searchCircleCandidates(
	ctx context.Context,
	userID int64,
	circleID string,
	mode string,
) (*protocol.CircleSearchResult, error) {
	actor, circle, err := c.loadCircleStaff(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if actor == nil || circle == nil {
		return &protocol.CircleSearchResult{
			Parameters:   []*protocol.CircleMemberParameters{},
			ResultStatus: protocol.CircleResultStatus_RequestIllegal,
		}, nil
	}
	if circleID != "" && !c.circleActorMatches(actor, circle, strings.TrimSpace(circleID)) {
		return &protocol.CircleSearchResult{
			Parameters:   []*protocol.CircleMemberParameters{},
			ResultStatus: protocol.CircleResultStatus_RequestIllegal,
		}, nil
	}
	type candidate struct {
		AccountID int64
		InviteID  *int64
		RequestID *int64
	}
	candidates := make([]candidate, 0)
	switch mode {
	case "friend":
		friendIDs, err := c.acceptedFriendAccountIDs(ctx, c.DB, userID)
		if err != nil {
			return nil, err
		}
		for _, targetID := range friendIDs {
			if len(candidates) >= 20 {
				break
			}
			var count int64
			err := c.DB.WithContext(ctx).Raw(`
				SELECT COUNT(*)
				FROM auth_accounts a
				JOIN user_profiles p ON p.user_id = a.id
				WHERE a.id = ? AND a.status = 0 AND p.circle_id IS NULL
				  AND NOT EXISTS (
				      SELECT 1 FROM circle_members m
				      WHERE m.user_id = a.id AND m.is_active
				  )
			`, targetID).Scan(&count).Error
			if err != nil {
				return nil, err
			}
			if count > 0 {
				candidates = append(candidates, candidate{AccountID: targetID})
			}
		}
	case "inviting":
		var rows []struct {
			AccountID int64 `gorm:"column:account_id"`
			InviteID  int64 `gorm:"column:invite_id"`
		}
		if err := c.DB.WithContext(ctx).Raw(`
			SELECT i.invited_user_id AS account_id, i.id AS invite_id
			FROM circle_invitations i
			JOIN auth_accounts a ON a.id = i.invited_user_id AND a.status = 0
			WHERE i.circle_id = ? AND i.status = 0
			ORDER BY i.id LIMIT 20
		`, circle.ID).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			candidates = append(candidates, candidate{
				AccountID: row.AccountID, InviteID: socialPtrInt64(row.InviteID),
			})
		}
	case "request":
		var rows []struct {
			AccountID int64 `gorm:"column:account_id"`
			RequestID int64 `gorm:"column:request_id"`
		}
		if err := c.DB.WithContext(ctx).Raw(`
			SELECT r.user_id AS account_id, r.id AS request_id
			FROM circle_join_requests r
			JOIN auth_accounts a ON a.id = r.user_id AND a.status = 0
			WHERE r.circle_id = ? AND r.status = 0
			ORDER BY r.id LIMIT 20
		`, circle.ID).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			candidates = append(candidates, candidate{
				AccountID: row.AccountID, RequestID: socialPtrInt64(row.RequestID),
			})
		}
	case "recommend":
		var rows []struct {
			AccountID int64 `gorm:"column:account_id"`
		}
		if err := c.DB.WithContext(ctx).Raw(`
			SELECT a.id AS account_id
			FROM auth_accounts a
			JOIN user_profiles p ON p.user_id = a.id
			WHERE a.status = 0 AND a.id <> ? AND p.circle_id IS NULL
			  AND NOT EXISTS (
			      SELECT 1 FROM circle_members m
			      WHERE m.user_id = a.id AND m.is_active
			  )
			  AND NOT EXISTS (
			      SELECT 1 FROM circle_invitations i
			      WHERE i.invited_user_id = a.id AND i.circle_id = ? AND i.status = 0
			  )
			  AND NOT EXISTS (
			      SELECT 1 FROM circle_join_requests r
			      WHERE r.user_id = a.id AND r.circle_id = ? AND r.status = 0
			  )
			ORDER BY p.player_rank DESC, a.id
			LIMIT 20
		`, userID, circle.ID, circle.ID).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			candidates = append(candidates, candidate{AccountID: row.AccountID})
		}
	}
	parameters := make([]*protocol.CircleMemberParameters, 0, len(candidates))
	for _, item := range candidates {
		parameter, err := c.buildCircleMemberParameters(
			ctx, c.DB, userID, item.AccountID, nil, item.InviteID, item.RequestID,
		)
		if err != nil {
			return nil, err
		}
		if parameter != nil {
			parameters = append(parameters, parameter)
		}
	}
	banner, err := c.loadCircleBanner(ctx, c.DB, circle.ID)
	if err != nil {
		return nil, err
	}
	return &protocol.CircleSearchResult{
		Parameters:   parameters,
		ResultStatus: protocol.CircleResultStatus_SearchSuccess,
		CircleBanner: circleBannerToProtocol(banner),
	}, nil
}

// SearchCircleFriends returns friends eligible to join the caller's circle.
func (c *Service) SearchCircleFriends(
	ctx context.Context,
	userID int64,
) (*protocol.CircleSearchResult, error) {
	return c.searchCircleCandidates(ctx, userID, "", "friend")
}

// SearchCircleInviting returns users with pending invitations to the caller's circle.
func (c *Service) SearchCircleInviting(
	ctx context.Context,
	userID int64,
) (*protocol.CircleSearchResult, error) {
	return c.searchCircleCandidates(ctx, userID, "", "inviting")
}

// SearchCircleRequests returns pending join requests for the caller's circle.
func (c *Service) SearchCircleRequests(
	ctx context.Context,
	userID int64,
	circleID string,
) (*protocol.CircleSearchResult, error) {
	return c.searchCircleCandidates(ctx, userID, circleID, "request")
}

// RecommendCircleUsers returns users eligible for a circle invitation.
func (c *Service) RecommendCircleUsers(
	ctx context.Context,
	userID int64,
	circleID string,
) (*protocol.CircleSearchResult, error) {
	return c.searchCircleCandidates(ctx, userID, circleID, "recommend")
}

// SearchCircleUser searches one public user and includes pending circle state.
func (c *Service) SearchCircleUser(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (*protocol.CircleSearchIdResult, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return &protocol.CircleSearchIdResult{
			Parameters:   nil,
			ResultStatus: protocol.CircleResultStatus_RequestIllegal,
		}, nil
	}
	var targetID int64
	err = c.DB.WithContext(ctx).Raw(`
		SELECT a.id
		FROM auth_accounts a
		JOIN user_profiles p ON p.user_id = a.id
		WHERE a.public_user_id = ? AND a.status = 0 AND p.circle_id IS NULL
		  AND NOT EXISTS (
		      SELECT 1 FROM circle_members m
		      WHERE m.user_id = a.id AND m.is_active
		  )
		LIMIT 1
	`, targetPublicID).Scan(&targetID).Error
	if err != nil {
		return nil, err
	}
	if targetID == 0 {
		return &protocol.CircleSearchIdResult{
			Parameters:   nil,
			ResultStatus: protocol.CircleResultStatus_DataNotFound,
		}, nil
	}
	var circleID int64
	if actor, circle, err := c.loadCircleStaff(ctx, c.DB, userID); err != nil {
		return nil, err
	} else if actor != nil && circle != nil {
		circleID = circle.ID
	}
	var invitationID, requestID int64
	if circleID > 0 {
		err = c.DB.WithContext(ctx).Raw(`
			SELECT id FROM circle_invitations
			WHERE invited_user_id = ? AND circle_id = ? AND status = 0
			ORDER BY id LIMIT 1
		`, targetID, circleID).Scan(&invitationID).Error
		if err != nil {
			return nil, err
		}
		err = c.DB.WithContext(ctx).Raw(`
			SELECT id FROM circle_join_requests
			WHERE user_id = ? AND circle_id = ? AND status = 0
			ORDER BY id LIMIT 1
		`, targetID, circleID).Scan(&requestID).Error
		if err != nil {
			return nil, err
		}
	}
	var invitePtr, requestPtr *int64
	if invitationID > 0 {
		invitePtr = &invitationID
	}
	if requestID > 0 {
		requestPtr = &requestID
	}
	parameter, err := c.buildCircleMemberParameters(
		ctx, c.DB, userID, targetID, nil, invitePtr, requestPtr,
	)
	if err != nil {
		return nil, err
	}
	if parameter == nil {
		return &protocol.CircleSearchIdResult{
			Parameters:   nil,
			ResultStatus: protocol.CircleResultStatus_DataNotFound,
		}, nil
	}
	return &protocol.CircleSearchIdResult{
		Parameters:   parameter,
		ResultStatus: protocol.CircleResultStatus_SearchSuccess,
	}, nil
}
