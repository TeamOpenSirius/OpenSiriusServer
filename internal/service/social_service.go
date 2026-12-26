package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	FriendshipStatusPending  int32 = 1
	FriendshipStatusAccepted int32 = 2
	// FriendshipStatusBlocked is retained for callers compiled against the old API.
	// Blocks are stored in social_blocks rather than as friendship rows.
	FriendshipStatusBlocked int32 = 3

	maxCircleMembers             = 30
	maxCircleDeputies            = 4
	maxCircleIdentifierLength    = 128
	defaultCircleBannerPosterID  = int64(210010)
	defaultCircleMemberLimit     = 30
	defaultFriendLimit           = 200
	circleInviteTTLMillis        = int64(7 * 24 * 60 * 60 * 1000)
	circleDailySupportPointLimit = int32(10000)
	maxFriendPublicIDLength      = 10
	friendInvitationInputMission = int64(100)
	qualifiedInvitedPlayerRank   = int32(30)
)

var (
	qualifiedInvitedMissionIDs = map[int64]struct{}{
		180: {},
		190: {},
		200: {},
		210: {},
		220: {},
		230: {},
	}
	circleCompanies = []protocol.Companies{
		protocol.Companies_Sirius,
		protocol.Companies_Eden,
		protocol.Companies_Gingaza,
		protocol.Companies_Denki,
	}
)

type circleRecord struct {
	ID                  int64   `gorm:"column:id;primaryKey;autoIncrement"`
	Name                string  `gorm:"column:name"`
	Description         string  `gorm:"column:description"`
	OwnerUserID         int64   `gorm:"column:owner_user_id"`
	JoinPolicy          int32   `gorm:"column:join_policy"`
	MemberLimit         int32   `gorm:"column:member_limit"`
	TheaterLevel        int32   `gorm:"column:theater_level"`
	CreatedAt           int64   `gorm:"column:created_at"`
	UpdatedAt           int64   `gorm:"column:updated_at"`
	Revision            int64   `gorm:"column:revision"`
	HashedID            *string `gorm:"column:hashed_id"`
	PlayTimeStartType   int32   `gorm:"column:play_time_start_type"`
	PlayTimeEndType     int32   `gorm:"column:play_time_end_type"`
	RequiredPlayerRank  int32   `gorm:"column:required_player_rank"`
	CompanyMasterID     *int64  `gorm:"column:company_master_id"`
	CharacterBaseMaster *int64  `gorm:"column:character_base_master_id"`
	IsActive            bool    `gorm:"column:is_active"`
	IsPublishRanking    bool    `gorm:"column:is_publish_ranking"`
	VisibleActivityLog  bool    `gorm:"column:visible_activity_log"`
	SupportCompany      int32   `gorm:"column:support_company"`
}

func (circleRecord) TableName() string { return "circles" }

type circleMemberRecord struct {
	CircleID            int64  `gorm:"column:circle_id;primaryKey"`
	UserID              int64  `gorm:"column:user_id;primaryKey"`
	Role                int32  `gorm:"column:role"`
	JoinedAt            int64  `gorm:"column:joined_at"`
	Contribution        int32  `gorm:"column:contribution"`
	LastActiveAt        *int64 `gorm:"column:last_active_at"`
	IsActive            bool   `gorm:"column:is_active"`
	StaminaLastReceived int64  `gorm:"column:stamina_last_received_at"`
	UpdatedAt           int64  `gorm:"column:updated_at"`
	Revision            int64  `gorm:"column:revision"`
	SupportCompany      int32  `gorm:"column:support_company"`
}

func (circleMemberRecord) TableName() string { return "circle_members" }

type circleBannerRecord struct {
	CircleID            int64   `gorm:"column:circle_id;primaryKey"`
	PosterMasterID      int64   `gorm:"column:poster_master_id"`
	X1                  float64 `gorm:"column:x1"`
	Y1                  float64 `gorm:"column:y1"`
	X2                  float64 `gorm:"column:x2"`
	Y2                  float64 `gorm:"column:y2"`
	RotationAngle       int32   `gorm:"column:rotation_angle"`
	DisplayPosterString bool    `gorm:"column:display_poster_string"`
	BannerRatio         float64 `gorm:"column:banner_ratio"`
	UpdatedAt           int64   `gorm:"column:updated_at"`
}

func (circleBannerRecord) TableName() string { return "circle_banners" }

type circleJoinRequestRecord struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	CircleID    int64  `gorm:"column:circle_id"`
	UserID      int64  `gorm:"column:user_id"`
	Status      int32  `gorm:"column:status"`
	RequestedAt int64  `gorm:"column:requested_at"`
	ResolvedAt  *int64 `gorm:"column:resolved_at"`
}

func (circleJoinRequestRecord) TableName() string { return "circle_join_requests" }

type circleInvitationRecord struct {
	ID            int64  `gorm:"column:id;primaryKey;autoIncrement"`
	CircleID      int64  `gorm:"column:circle_id"`
	InviterUserID int64  `gorm:"column:inviter_user_id"`
	InvitedUserID int64  `gorm:"column:invited_user_id"`
	Status        int32  `gorm:"column:status"`
	CreatedAt     int64  `gorm:"column:created_at"`
	ExpiresAt     *int64 `gorm:"column:expires_at"`
	ResolvedAt    *int64 `gorm:"column:resolved_at"`
}

func (circleInvitationRecord) TableName() string { return "circle_invitations" }

type circleSupportCompanyStateRecord struct {
	CircleID          int64 `gorm:"column:circle_id;primaryKey"`
	CompanyMasterID   int32 `gorm:"column:company_master_id;primaryKey"`
	Level             int32 `gorm:"column:level"`
	LevelLimit        int32 `gorm:"column:level_limit"`
	Experience        int64 `gorm:"column:experience"`
	LimitCoinQuantity int64 `gorm:"column:limit_coin_quantity"`
	UpdatedAt         int64 `gorm:"column:updated_at"`
}

func (circleSupportCompanyStateRecord) TableName() string {
	return "circle_support_company_states"
}

type circleSupportCompanyLimitMaterialRecord struct {
	CircleID        int64 `gorm:"column:circle_id;primaryKey"`
	CompanyMasterID int32 `gorm:"column:company_master_id;primaryKey"`
	MaterialOrder   int32 `gorm:"column:material_order;primaryKey"`
	Quantity        int64 `gorm:"column:quantity"`
	UpdatedAt       int64 `gorm:"column:updated_at"`
}

func (circleSupportCompanyLimitMaterialRecord) TableName() string {
	return "circle_support_company_limit_materials"
}

type circleSupportDailyPointRecord struct {
	CircleID     int64 `gorm:"column:circle_id;primaryKey"`
	UserID       int64 `gorm:"column:user_id;primaryKey"`
	DayStartedAt int64 `gorm:"column:day_started_at;primaryKey"`
	Points       int32 `gorm:"column:points"`
}

func (circleSupportDailyPointRecord) TableName() string {
	return "circle_support_daily_points"
}

type socialFriendshipRecord struct {
	LowerUserID     int64 `gorm:"column:lower_user_id;primaryKey"`
	HigherUserID    int64 `gorm:"column:higher_user_id;primaryKey"`
	Status          int32 `gorm:"column:status"`
	RequestedByUser int64 `gorm:"column:requested_by_user_id"`
	CreatedAt       int64 `gorm:"column:created_at"`
	UpdatedAt       int64 `gorm:"column:updated_at"`
}

func (socialFriendshipRecord) TableName() string { return "social_friendships" }

type socialBlockRecord struct {
	UserID        int64 `gorm:"column:user_id;primaryKey"`
	BlockedUserID int64 `gorm:"column:blocked_user_id;primaryKey"`
	CreatedAt     int64 `gorm:"column:created_at"`
}

func (socialBlockRecord) TableName() string { return "social_blocks" }

type socialFriendFavoriteRecord struct {
	UserID       int64 `gorm:"column:user_id;primaryKey"`
	FriendUserID int64 `gorm:"column:friend_user_id;primaryKey"`
	CreatedAt    int64 `gorm:"column:created_at"`
	UpdatedAt    int64 `gorm:"column:updated_at"`
}

func (socialFriendFavoriteRecord) TableName() string { return "social_friend_favorites" }

type friendInvitationStateRecord struct {
	UserID                      int64  `gorm:"column:user_id;primaryKey"`
	InvitationCode              string `gorm:"column:invitation_code"`
	InvitedByUserID             *int64 `gorm:"column:invited_by_user_id"`
	AcceptedAt                  *int64 `gorm:"column:accepted_at"`
	StateJSON                   string `gorm:"column:state_json"`
	UpdatedAt                   int64  `gorm:"column:updated_at"`
	Revision                    int64  `gorm:"column:revision"`
	ProtocolObjectID            int64  `gorm:"column:protocol_object_id"`
	HasInputOtherInvitationCode bool   `gorm:"column:has_input_other_invitation_code"`
}

func (friendInvitationStateRecord) TableName() string { return "friend_invitation_states" }

type friendInvitationMissionStateRecord struct {
	UserID             int64 `gorm:"column:user_id;primaryKey"`
	MissionMasterID    int64 `gorm:"column:mission_master_id;primaryKey"`
	ProtocolObjectID   int64 `gorm:"column:protocol_object_id"`
	MissionStageMaster int64 `gorm:"column:mission_stage_master_id"`
	CurrentCount       int32 `gorm:"column:current_count"`
	IsCleared          bool  `gorm:"column:is_cleared"`
	IsRewardReceived   bool  `gorm:"column:is_reward_received"`
	UpdatedAt          int64 `gorm:"column:updated_at"`
	Revision           int64 `gorm:"column:revision"`
}

func (friendInvitationMissionStateRecord) TableName() string {
	return "friend_invitation_mission_states"
}

type circleViewerContext struct {
	UserID           int64
	PublicUserID     int64
	PlayerRank       int32
	ProfileCircleID  *int64
	CurrentCircleID  *int64
	RestrictionEndAt *int64
}

type circleConditionCriteria struct {
	PlayTimeStartType     int32
	PlayTimeEndType       *int32
	EntryType             int32
	MemberCountMinimum    *int32
	MemberCountMaximum    *int32
	CompanyFilterMode     int
	CompanyMasterID       *int64
	CharacterBaseMasterID *int64
	requireActiveOwner    bool
}

const (
	circleCompanyFilterAny = iota
	circleCompanyFilterUnset
	circleCompanyFilterExact
)

type circleRankingPeriod int

const (
	CircleRankingDaily circleRankingPeriod = iota
	CircleRankingWeekly
	CircleRankingMonthly
)

type CircleDonationSettlement struct {
	Result         *protocol.DonateSupportCompanyResult
	UpdatedObjects []protocol.IDataObjectUnion
}

type FriendInvitationMutationResult struct {
	Result         *protocol.BooleanResult
	UpdatedObjects []protocol.IDataObjectUnion
}

func (c *Container) withSerializableTx(ctx context.Context, fn func(*gorm.DB) error) error {
	return c.DB.WithContext(ctx).Transaction(fn, &sql.TxOptions{Isolation: sql.LevelSerializable})
}

func (c *Container) masterDatabase() *protocol.MasterDatabase {
	if c.MasterData == nil {
		return nil
	}
	return c.MasterData.Current()
}

func circleIDPair(firstID, secondID int64) (int64, int64) {
	if firstID < secondID {
		return firstID, secondID
	}
	return secondID, firstID
}

func normalizeCircleIdentifier(value string, requireHashedSuffix bool) (string, bool) {
	normalized := strings.TrimSpace(value)
	if normalized == "" || socialUTF16Length(normalized) > maxCircleIdentifierLength {
		return "", false
	}
	if numericID, err := strconv.ParseInt(normalized, 10, 64); err == nil && numericID > 0 {
		return normalized, true
	}
	if strings.HasPrefix(normalized, "c_") &&
		(!requireHashedSuffix || socialUTF16Length(normalized) > 2) {
		return normalized, true
	}
	return "", false
}

func parsePublicUserID(value string) (int64, error) {
	normalized := strings.TrimSpace(value)
	if normalized == "" || len(normalized) > maxFriendPublicIDLength {
		return 0, &DomainStateError{Reason: "invalid_target_user_id", StatusCode: 400}
	}
	for _, char := range normalized {
		if char < '0' || char > '9' {
			return 0, &DomainStateError{Reason: "invalid_target_user_id", StatusCode: 400}
		}
	}
	publicID, err := strconv.ParseInt(normalized, 10, 64)
	if err != nil || publicID <= 0 {
		return 0, &DomainStateError{Reason: "invalid_target_user_id", StatusCode: 400}
	}
	return publicID, nil
}

func circleIDMatches(circle circleRecord, identifier string) bool {
	if circle.HashedID != nil && *circle.HashedID == identifier {
		return true
	}
	numericID, err := strconv.ParseInt(identifier, 10, 64)
	return err == nil && numericID == circle.ID
}

func (c *Container) findCircleByID(ctx context.Context, db *gorm.DB, identifier string) (*circleRecord, error) {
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

func (c *Container) findActiveAccountByPublicID(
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

func (c *Container) findCircleMembership(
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

func (c *Container) loadCircleViewerContext(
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

func (c *Container) activeCircleMemberCount(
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

func (c *Container) loadCircleBanner(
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

func (c *Container) loadMainCharacter(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	protocolObjectID int64,
) (characterMasterID int64, displayAwakening bool, err error) {
	if protocolObjectID <= 0 {
		return 0, false, nil
	}
	var row struct {
		CharacterMasterID int64 `gorm:"column:character_master_id"`
		DisplayAwakening  bool  `gorm:"column:display_awakening_status"`
	}
	err = db.WithContext(ctx).Raw(`
		SELECT character_master_id, display_awakening_status
		FROM character_instances
		WHERE user_id = ? AND protocol_object_id = ?
		LIMIT 1
	`, userID, protocolObjectID).Scan(&row).Error
	if err != nil {
		return 0, false, err
	}
	return row.CharacterMasterID, row.DisplayAwakening, nil
}

func (c *Container) isAccountOnline(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	nowMs int64,
) (bool, error) {
	cutoff := nowMs - 11*60*1000
	var count int64
	err := db.WithContext(ctx).Table("auth_sessions").
		Where("account_id = ? AND revoked_at IS NULL AND expires_at > ? AND COALESCE(last_used_at, issued_at) >= ?", userID, nowMs, cutoff).
		Count(&count).Error
	return count > 0, err
}

func (c *Container) buildFriendResultForViewer(
	ctx context.Context,
	db *gorm.DB,
	viewerID int64,
	targetUserID int64,
) (*protocol.FriendResult, error) {
	var profile struct {
		AccountID                 int64   `gorm:"column:account_id"`
		PublicUserID              int64   `gorm:"column:public_user_id"`
		PlayerRank                int32   `gorm:"column:player_rank"`
		TrophyMasterID            *int64  `gorm:"column:trophy_master_id"`
		TrophyMasterID2           *int64  `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3           *int64  `gorm:"column:trophy_master_id_3"`
		Introduction              string  `gorm:"column:introduction"`
		LastLoginAt               int64   `gorm:"column:last_login_at"`
		DisplayName               string  `gorm:"column:display_name"`
		PlayerRateExact           float64 `gorm:"column:player_rate_exact"`
		IsPublicPlayerRate        bool    `gorm:"column:is_public_player_rate"`
		IsPublicAlbumMainPage     bool    `gorm:"column:is_public_album_main_page"`
		MainCharacterProtocolID   int64   `gorm:"column:main_u_character_id"`
		FavoriteCharacterMasterID *int64  `gorm:"column:favorite_character_master_id"`
		IconFrameMasterID         *int64  `gorm:"column:icon_frame_master_id"`
		LeagueClass               int32   `gorm:"column:league_class"`
	}
	err := db.WithContext(ctx).Raw(`
		SELECT a.id AS account_id, a.public_user_id,
		       p.player_rank, p.trophy_master_id, p.trophy_master_id_2, p.trophy_master_id_3,
		       p.comment AS introduction, COALESCE(a.last_login_at, a.created_at) AS last_login_at,
		       p.display_name, p.player_rate_exact, p.is_public_player_rate,
		       p.is_public_album_main_page, p.main_u_character_id,
		       p.favorite_character_master_id, p.icon_frame_master_id,
		       COALESCE(l.current_class_type, 0) AS league_class
		FROM auth_accounts a
		JOIN user_profiles p ON p.user_id = a.id
		LEFT JOIN league_user_basics l ON l.user_id = a.id
		WHERE a.id = ?
	`, targetUserID).Scan(&profile).Error
	if err != nil {
		return nil, err
	}
	if profile.AccountID == 0 {
		return nil, nil
	}

	var characters []struct {
		CharacterMasterID     int64  `gorm:"column:character_master_id"`
		CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
		StarRank              int32  `gorm:"column:star_rank"`
		ProtocolObjectID      int64  `gorm:"column:protocol_object_id"`
		DisplayAwakening      bool   `gorm:"column:display_awakening_status"`
	}
	err = db.WithContext(ctx).Raw(`
		SELECT character_master_id, character_base_master_id, star_rank,
		       protocol_object_id, display_awakening_status
		FROM character_instances
		WHERE user_id = ?
		ORDER BY id
	`, targetUserID).Scan(&characters).Error
	if err != nil {
		return nil, err
	}

	rankByBase := map[int64]int32{}
	var mainCharacterMasterID int64
	var displayAwakening bool
	var minimumMasterID int64
	for _, character := range characters {
		if character.CharacterBaseMasterID != nil && *character.CharacterBaseMasterID > 0 {
			baseID := *character.CharacterBaseMasterID
			if character.StarRank > rankByBase[baseID] {
				rankByBase[baseID] = character.StarRank
			}
		}
		if minimumMasterID == 0 || character.CharacterMasterID < minimumMasterID {
			minimumMasterID = character.CharacterMasterID
		}
		if character.ProtocolObjectID == profile.MainCharacterProtocolID {
			mainCharacterMasterID = character.CharacterMasterID
			displayAwakening = character.DisplayAwakening
		}
	}
	if mainCharacterMasterID == 0 && profile.FavoriteCharacterMasterID != nil {
		mainCharacterMasterID = *profile.FavoriteCharacterMasterID
	}
	if mainCharacterMasterID == 0 {
		mainCharacterMasterID = minimumMasterID
	}
	characterRanks := make([]*protocol.CharacterRank, 0, len(rankByBase))
	baseIDs := make([]int64, 0, len(rankByBase))
	for baseID := range rankByBase {
		baseIDs = append(baseIDs, baseID)
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
	for _, baseID := range baseIDs {
		characterRanks = append(characterRanks, &protocol.CharacterRank{
			MCharacterBaseId: baseID,
			Rank:             rankByBase[baseID],
		})
	}

	nowMs := c.Clock.NowUTC().UnixMilli()
	online, err := c.isAccountOnline(ctx, db, targetUserID, nowMs)
	if err != nil {
		return nil, err
	}
	lastLogin := profile.LastLoginAt
	if online {
		lastLogin = nowMs
	} else if cutoff := nowMs - 11*60*1000; lastLogin > cutoff {
		lastLogin = cutoff
	}

	var favoriteCount int64
	if viewerID > 0 {
		err = db.WithContext(ctx).Model(&socialFriendFavoriteRecord{}).
			Where("user_id = ? AND friend_user_id = ?", viewerID, targetUserID).
			Count(&favoriteCount).Error
		if err != nil {
			return nil, err
		}
	}
	var playerRate *float64
	if profile.IsPublicPlayerRate {
		value := profile.PlayerRateExact
		playerRate = &value
	}
	iconFrameID := int64(190001)
	if profile.IconFrameMasterID != nil {
		iconFrameID = *profile.IconFrameMasterID
	}
	return &protocol.FriendResult{
		UserId:                 strconv.FormatInt(profile.PublicUserID, 10),
		PlayerRank:             profile.PlayerRank,
		TrophyMasterId1:        valueOrInt64(profile.TrophyMasterID, 0),
		TrophyMasterId2:        valueOrInt64(profile.TrophyMasterID2, 0),
		TrophyMasterId3:        valueOrInt64(profile.TrophyMasterID3, 0),
		Introduction:           profile.Introduction,
		LastLoggedInAt:         socialJSTWireFromMs(lastLogin),
		Name:                   profile.DisplayName,
		PlayerRate:             playerRate,
		IsPublicPlayerRate:     profile.IsPublicPlayerRate,
		LeagueClass:            protocol.LeagueClassTypes(profile.LeagueClass),
		CharacterRanks:         characterRanks,
		IsPublicAlbumMainPage:  profile.IsPublicAlbumMainPage,
		MainCharacterMasterId:  mainCharacterMasterID,
		DisplayAwakeningStatus: displayAwakening,
		IconFrameMasterId:      iconFrameID,
		IsFavorite:             favoriteCount > 0,
	}, nil
}

func valueOrInt64(value *int64, fallback int64) int64 {
	if value == nil {
		return fallback
	}
	return *value
}

func (c *Container) buildCircleInformation(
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

func (c *Container) queryCircleInformation(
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
func (c *Container) ListCircles(ctx context.Context, limit int) ([]*protocol.CircleInformationResult, error) {
	return c.queryCircleInformation(ctx, 0, limit, "", "", nil)
}

// ListCirclesForUser returns recommended circles with viewer-specific statuses.
func (c *Container) ListCirclesForUser(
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
func (c *Container) SearchCircles(ctx context.Context, name string) ([]*protocol.CircleInformationResult, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || socialUTF16Length(trimmed) > 64 {
		return []*protocol.CircleInformationResult{}, nil
	}
	return c.queryCircleInformation(ctx, 0, 20, "", trimmed, nil)
}

// SearchCirclesForUser searches circles by name substring with viewer statuses.
func (c *Container) SearchCirclesForUser(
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

func (c *Container) SearchCirclesByCondition(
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

func (c *Container) buildCircleConditionCriteria(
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

func isPlayTimeDefined(value protocol.PlayTimeTypes) bool {
	return value >= protocol.PlayTimeTypes_None && value <= protocol.PlayTimeTypes_TwentyNine
}

func isEntryTypeDefined(value protocol.EntryTypes) bool {
	return value == protocol.EntryTypes_None ||
		value == protocol.EntryTypes_Free ||
		value == protocol.EntryTypes_Approval
}

func isMemberSearchTypeDefined(value protocol.SearchCircleMemberConditionTypes) bool {
	return value == protocol.SearchCircleMemberConditionTypes_None ||
		value == protocol.SearchCircleMemberConditionTypes_OneToFive ||
		value == protocol.SearchCircleMemberConditionTypes_SixToNine
}

// GetCircleByID returns detailed info without a viewer-specific join state.
func (c *Container) GetCircleByID(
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
func (c *Container) GetCircleByIDForUser(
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
func (c *Container) JoinPreRequest(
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

func (c *Container) containsNGWord(value string) bool {
	if value == "" {
		return false
	}
	md := c.masterDatabase()
	if md == nil || md.NgWordMaster == nil {
		return false
	}
	normalized := strings.ToLower(norm.NFKC.String(value))
	for _, row := range md.NgWordMaster.All() {
		word := strings.TrimSpace(row.KeyWord)
		if word == "" {
			continue
		}
		if strings.Contains(normalized, strings.ToLower(norm.NFKC.String(word))) {
			return true
		}
	}
	return false
}

func (c *Container) newCircleHashedID(ctx context.Context, db *gorm.DB) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		candidate := "c_" + hex.EncodeToString(raw)
		var count int64
		if err := db.WithContext(ctx).Model(&circleRecord{}).
			Where("hashed_id = ?", candidate).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not allocate a unique circle public identifier")
}

// CreateCircle creates a circle and enrolls the creator as leader.
func (c *Container) CreateCircle(
	ctx context.Context,
	userID int64,
	payload protocol.CirclePayload,
) (*protocol.CreateCircleResult, error) {
	return c.CreateCircleWithRequestID(ctx, userID, payload, "")
}

// CreateCircleWithRequestID creates a circle with the C# server's request-id
// idempotency contract.
func (c *Container) CreateCircleWithRequestID(
	ctx context.Context,
	userID int64,
	payload protocol.CirclePayload,
	requestID string,
) (*protocol.CreateCircleResult, error) {
	failed := func(status protocol.CircleResultStatus) (*protocol.CreateCircleResult, error) {
		return &protocol.CreateCircleResult{ResultStatus: status, CircleHashedId: ""}, nil
	}
	name := strings.TrimSpace(payload.Name)
	comment := strings.TrimSpace(payload.Comment)
	if name == "" || socialGraphemeLength(name) > 32 ||
		socialGraphemeLength(comment) > 256 ||
		(payload.EntryType != protocol.EntryTypes_Free && payload.EntryType != protocol.EntryTypes_Approval) ||
		!isPlayTimeDefined(payload.PlayTimeStartType) ||
		!isPlayTimeDefined(payload.PlayTimeEndType) {
		return failed(protocol.CircleResultStatus_InvalidParameter)
	}
	md := c.masterDatabase()
	if payload.CompanyMasterId != nil {
		if *payload.CompanyMasterId <= 0 || md == nil || md.CompanyMaster == nil {
			return failed(protocol.CircleResultStatus_InvalidParameter)
		}
		if _, ok := md.CompanyMaster.Find(*payload.CompanyMasterId); !ok {
			return failed(protocol.CircleResultStatus_InvalidParameter)
		}
	}
	if payload.CharacterBaseMasterId != nil {
		if *payload.CharacterBaseMasterId <= 0 || md == nil || md.CharacterBaseMaster == nil {
			return failed(protocol.CircleResultStatus_InvalidParameter)
		}
		if _, ok := md.CharacterBaseMaster.Find(*payload.CharacterBaseMasterId); !ok {
			return failed(protocol.CircleResultStatus_InvalidParameter)
		}
	}
	if md == nil || md.PosterMaster == nil {
		return failed(protocol.CircleResultStatus_InvalidParameter)
	}
	if _, ok := md.PosterMaster.Find(defaultCircleBannerPosterID); !ok {
		return failed(protocol.CircleResultStatus_InvalidParameter)
	}
	if c.containsNGWord(name) || c.containsNGWord(comment) {
		return failed(protocol.CircleResultStatus_NgWord)
	}
	if md.CircleSupportCompanyLevelDetailMaster == nil ||
		md.CircleSupportCompanyLevelLimitMaster == nil {
		return nil, fmt.Errorf("circle support company master is incomplete")
	}
	initialLevel := int32(0)
	for _, row := range md.CircleSupportCompanyLevelDetailMaster.All() {
		if row.Level > 0 && (initialLevel == 0 || row.Level < initialLevel) {
			initialLevel = row.Level
		}
	}
	initialLimit := int32(0)
	for _, row := range md.CircleSupportCompanyLevelLimitMaster.All() {
		if row.Level > 0 && (initialLimit == 0 || row.Level < initialLimit) {
			initialLimit = row.Level
		}
	}
	if initialLevel <= 0 || initialLimit <= 0 {
		return nil, fmt.Errorf("circle support company master is incomplete")
	}
	initialLimit--
	requestKey := ""
	if trimmed := strings.TrimSpace(requestID); trimmed != "" {
		requestDigest := sha256.Sum256([]byte(trimmed))
		requestKey = fmt.Sprintf("%d:external:%s", userID, strings.ToUpper(hex.EncodeToString(requestDigest[:])))
	}
	requestHashSource := fmt.Sprintf(
		"%d:%s|%d:%s|%d|%d|%d|%s|%s",
		socialUTF16Length(name), name,
		socialUTF16Length(comment), comment,
		int32(payload.PlayTimeStartType),
		int32(payload.PlayTimeEndType),
		int32(payload.EntryType),
		socialOptionalInt64String(payload.CompanyMasterId),
		socialOptionalInt64String(payload.CharacterBaseMasterId),
	)
	requestHash := sha256.Sum256([]byte(requestHashSource))
	nowMs := c.Clock.NowUTC().UnixMilli()
	var createdID int64
	var replayResult *protocol.CreateCircleResult
	replayed := false
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		if requestKey != "" {
			var replay struct {
				RequestHash  []byte `gorm:"column:request_hash"`
				ResponseBlob []byte `gorm:"column:response_blob"`
			}
			lookup := tx.WithContext(ctx).Raw(`
				SELECT request_hash, response_blob
				FROM sys_idempotency_keys
				WHERE operation_type = 'circle.create'
				  AND request_key = ?
				  AND status = 2
				LIMIT 1
			`, requestKey).Scan(&replay)
			if lookup.Error != nil {
				return lookup.Error
			}
			if lookup.RowsAffected > 0 {
				if len(replay.RequestHash) == 0 ||
					string(replay.RequestHash) != string(requestHash[:]) ||
					len(replay.ResponseBlob) == 0 {
					replayResult = &protocol.CreateCircleResult{
						ResultStatus:   protocol.CircleResultStatus_RequestIllegal,
						CircleHashedId: "",
					}
				} else {
					var decoded protocol.CreateCircleResult
					if err := msgpack.Unmarshal(replay.ResponseBlob, &decoded); err != nil {
						return err
					}
					replayResult = &decoded
				}
				replayed = true
				return nil
			}
		}
		var profile model.UserProfile
		err := tx.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if profile.CircleID != nil && *profile.CircleID > 0 {
			return nil
		}
		var activeMembership int64
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("user_id = ? AND is_active = ?", userID, true).
			Count(&activeMembership).Error; err != nil {
			return err
		}
		if activeMembership > 0 {
			return nil
		}
		hashedID, err := c.newCircleHashedID(ctx, tx)
		if err != nil {
			return err
		}
		circle := circleRecord{
			Name:                name,
			Description:         comment,
			OwnerUserID:         userID,
			JoinPolicy:          int32(payload.EntryType),
			MemberLimit:         defaultCircleMemberLimit,
			TheaterLevel:        1,
			CreatedAt:           nowMs,
			UpdatedAt:           nowMs,
			Revision:            1,
			HashedID:            &hashedID,
			PlayTimeStartType:   int32(payload.PlayTimeStartType),
			PlayTimeEndType:     int32(payload.PlayTimeEndType),
			RequiredPlayerRank:  0,
			CompanyMasterID:     payload.CompanyMasterId,
			CharacterBaseMaster: payload.CharacterBaseMasterId,
			IsActive:            true,
			IsPublishRanking:    false,
			VisibleActivityLog:  true,
			SupportCompany:      int32(protocol.Companies_None),
		}
		if err := tx.WithContext(ctx).Create(&circle).Error; err != nil {
			return err
		}
		createdID = circle.ID
		if err := tx.WithContext(ctx).Create(&circleMemberRecord{
			CircleID:            circle.ID,
			UserID:              userID,
			Role:                int32(protocol.CircleAuthorities_Leader),
			JoinedAt:            nowMs,
			Contribution:        0,
			LastActiveAt:        &nowMs,
			IsActive:            true,
			StaminaLastReceived: nowMs,
			UpdatedAt:           nowMs,
			Revision:            1,
		}).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO circle_banners (
				circle_id, poster_master_id, x1, y1, x2, y2,
				rotation_angle, display_poster_string, banner_ratio, updated_at
			) VALUES (?, ?, 0, 0, 1, 1, 0, true, 1, ?)
		`, circle.ID, defaultCircleBannerPosterID, nowMs).Error; err != nil {
			return err
		}
		for _, company := range circleCompanies {
			if err := tx.WithContext(ctx).Create(&circleSupportCompanyStateRecord{
				CircleID:          circle.ID,
				CompanyMasterID:   int32(company),
				Level:             initialLevel,
				LevelLimit:        initialLimit,
				Experience:        0,
				LimitCoinQuantity: 0,
				UpdatedAt:         nowMs,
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
		if requestKey != "" {
			createResult := &protocol.CreateCircleResult{
				ResultStatus:   protocol.CircleResultStatus_CreateSuccess,
				CircleHashedId: strconv.FormatInt(circle.ID, 10),
			}
			responseBlob, err := msgpack.Marshal(createResult)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO sys_idempotency_keys (
					user_id, operation_type, request_key, request_hash, status,
					response_blob, created_at, completed_at
				) VALUES (?, 'circle.create', ?, ?, 2, ?, ?, ?)
			`, userID, requestKey, requestHash[:], responseBlob, nowMs, nowMs).Error; err != nil {
				return err
			}
		}
		if err := c.reconcileCircleBeginnerMissions(ctx, tx, userID, nowMs); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if replayed {
		return replayResult, nil
	}
	if createdID == 0 {
		var profile model.UserProfile
		err := c.DB.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failed(protocol.CircleResultStatus_DataNotFound)
		}
		if err != nil {
			return nil, err
		}
		var activeMembership int64
		_ = c.DB.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("user_id = ? AND is_active = ?", userID, true).
			Count(&activeMembership).Error
		if profile.CircleID != nil && *profile.CircleID > 0 || activeMembership > 0 {
			return failed(protocol.CircleResultStatus_AlreadyJoinAnyCircle)
		}
		return failed(protocol.CircleResultStatus_DataNotFound)
	}
	return &protocol.CreateCircleResult{
		ResultStatus:   protocol.CircleResultStatus_CreateSuccess,
		CircleHashedId: strconv.FormatInt(createdID, 10),
	}, nil
}

// CreateCircleWithRequestIDAndMissionState creates a circle and returns the
// beginner mission updates/effects that C# merges through the response filter.
func (c *Container) CreateCircleWithRequestIDAndMissionState(
	ctx context.Context,
	userID int64,
	payload protocol.CirclePayload,
	requestID string,
) (
	*protocol.CreateCircleResult,
	[]protocol.IDataObjectUnion,
	[]protocol.INotificationObjectUnion,
	error,
) {
	replayed, err := c.circleCreateRequestAlreadySucceeded(ctx, userID, requestID)
	if err != nil {
		return nil, nil, nil, err
	}
	preCleared, err := c.circleBeginnerMissionClearedState(ctx, c.DB, userID)
	if err != nil {
		return nil, nil, nil, err
	}
	result, err := c.CreateCircleWithRequestID(ctx, userID, payload, requestID)
	if err != nil {
		return nil, nil, nil, err
	}
	if result == nil || result.ResultStatus != protocol.CircleResultStatus_CreateSuccess || replayed {
		return result, []protocol.IDataObjectUnion{}, []protocol.INotificationObjectUnion{}, nil
	}
	updates, effects, err := c.collectCircleCreateMissionState(
		ctx, userID, preCleared, c.Clock.NowUTC().UnixMilli(),
	)
	if err != nil {
		return nil, nil, nil, err
	}
	return result, updates, effects, nil
}

func (c *Container) circleCreateRequestAlreadySucceeded(
	ctx context.Context,
	userID int64,
	requestID string,
) (bool, error) {
	trimmed := strings.TrimSpace(requestID)
	if trimmed == "" {
		return false, nil
	}
	requestDigest := sha256.Sum256([]byte(trimmed))
	requestKey := fmt.Sprintf(
		"%d:external:%s",
		userID,
		strings.ToUpper(hex.EncodeToString(requestDigest[:])),
	)
	var count int64
	err := c.DB.WithContext(ctx).Raw(`
		SELECT COUNT(*)
		FROM sys_idempotency_keys
		WHERE operation_type = 'circle.create'
		  AND request_key = ?
		  AND status = 2
	`, requestKey).Scan(&count).Error
	return count > 0, err
}

func (c *Container) circleBeginnerMissionClearedState(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (map[int64]bool, error) {
	var rows []struct {
		MissionMasterID int64  `gorm:"column:mission_master_id"`
		Status          int32  `gorm:"column:status"`
		ClaimedAt       *int64 `gorm:"column:claimed_at"`
	}
	if err := db.WithContext(ctx).Raw(`
		SELECT mission_master_id, status, claimed_at
		FROM mission_progress
		WHERE user_id = ?
		  AND period_key = 'permanent'
		  AND mission_master_id BETWEEN 1 AND 42
	`, userID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	cleared := make(map[int64]bool, len(rows))
	for _, row := range rows {
		cleared[row.MissionMasterID] = row.Status >= emStatusCleared || row.ClaimedAt != nil
	}
	return cleared, nil
}

func (c *Container) reconcileCircleBeginnerMissions(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	nowMs int64,
) error {
	em := NewEventsMissionsService(c)
	now := time.UnixMilli(nowMs)
	activeMasters := make(map[int64]bool)
	if md := c.masterDatabase(); md != nil && md.MissionMaster != nil {
		for _, master := range md.MissionMaster.All() {
			if master.MissionCategory == protocol.MissionCategories_Beginner &&
				master.Id >= 1 && master.Id <= 42 &&
				emMissionIsActive(master, now) {
				activeMasters[master.Id] = true
			}
		}
	}
	if len(activeMasters) == 0 {
		return nil
	}
	if activeMasters[38] {
		if err := em.emUpsertMissionProgress(
			ctx, db, userID, 38, 1, true, false, nowMs,
		); err != nil {
			return err
		}
	}

	var rows []emMissionRow
	if err := db.WithContext(ctx).Raw(`
		SELECT user_id, mission_master_id, period_key, progress, target, status,
		       completed_at, claimed_at, current_stage_master_id, protocol_object_id,
		       updated_at, revision
		FROM mission_progress
		WHERE user_id = ?
		  AND period_key = 'permanent'
		  AND mission_master_id BETWEEN 1 AND 42
	`, userID).Scan(&rows).Error; err != nil {
		return err
	}
	completed := make(map[int64]bool, len(rows))
	for i := range rows {
		row := &rows[i]
		if row.ClaimedAt != nil {
			completed[row.MissionMasterID] = true
			continue
		}
		if !activeMasters[row.MissionMasterID] || row.Status < emStatusCleared {
			continue
		}
		master, ok := em.findMissionMaster(row.MissionMasterID)
		if !ok {
			continue
		}
		stages := emSortedStages(master)
		stageIdx := emFindStageIndex(stages, row.CurrentStageMasterID)
		if stageIdx >= 0 &&
			stages[stageIdx].StageGoalValue > 0 &&
			row.Progress >= stages[stageIdx].StageGoalValue {
			completed[row.MissionMasterID] = true
		}
	}

	for _, masterID := range []int64{6, 12, 18, 24, 30, 36, 42} {
		if !activeMasters[masterID] {
			continue
		}
		var count int64
		if masterID == 42 {
			for completedID := range completed {
				if completedID <= 41 {
					count++
				}
			}
		} else {
			for completedID := range completed {
				if completedID >= masterID-5 && completedID < masterID {
					count++
				}
			}
		}
		if err := em.emUpsertMissionProgress(
			ctx, db, userID, masterID, count, true, true, nowMs,
		); err != nil {
			return err
		}
		var cleared bool
		if err := db.WithContext(ctx).Raw(`
			SELECT (claimed_at IS NOT NULL OR status >= ?)
			FROM mission_progress
			WHERE user_id = ?
			  AND mission_master_id = ?
			  AND period_key = 'permanent'
			LIMIT 1
		`, emStatusCleared, userID, masterID).Scan(&cleared).Error; err != nil {
			return err
		}
		if cleared {
			completed[masterID] = true
		} else {
			delete(completed, masterID)
		}
	}
	return nil
}

func (c *Container) collectCircleCreateMissionState(
	ctx context.Context,
	userID int64,
	preCleared map[int64]bool,
	nowMs int64,
) (
	[]protocol.IDataObjectUnion,
	[]protocol.INotificationObjectUnion,
	error,
) {
	em := NewEventsMissionsService(c)
	var rows []emMissionRow
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT user_id, mission_master_id, period_key, progress, target, status,
		       completed_at, claimed_at, current_stage_master_id, protocol_object_id,
		       updated_at, revision
		FROM mission_progress
		WHERE user_id = ?
		  AND period_key = 'permanent'
		  AND mission_master_id BETWEEN 1 AND 42
	`, userID).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	touched := make(map[int64]bool, len(rows))
	pendingCleared := make(map[int64]int64)
	for i := range rows {
		row := &rows[i]
		touched[row.MissionMasterID] = true
		if row.ClaimedAt != nil || row.Status < emStatusCleared ||
			preCleared[row.MissionMasterID] {
			continue
		}
		master, ok := em.findMissionMaster(row.MissionMasterID)
		if !ok {
			continue
		}
		stages := emSortedStages(master)
		stageIdx := emFindStageIndex(stages, row.CurrentStageMasterID)
		if stageIdx < 0 || stages[stageIdx].StageGoalValue <= 0 ||
			row.Progress < stages[stageIdx].StageGoalValue {
			continue
		}
		pendingCleared[row.MissionMasterID] = row.CurrentStageMasterID
	}
	return em.emCollectTouchedMissions(
		ctx, c.DB, userID, touched, pendingCleared, time.UnixMilli(nowMs),
	)
}

func socialOptionalInt64String(value *int64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(*value, 10)
}

func socialUTF16Length(value string) int {
	length := 0
	for _, character := range value {
		if character > 0xffff {
			length += 2
		} else {
			length++
		}
	}
	return length
}

type socialGraphemeClass uint8

const (
	socialGraphemeOther socialGraphemeClass = iota
	socialGraphemeCR
	socialGraphemeLF
	socialGraphemeControl
	socialGraphemeExtend
	socialGraphemeZWJ
	socialGraphemeRegionalIndicator
	socialGraphemePrepend
	socialGraphemeSpacingMark
	socialGraphemeL
	socialGraphemeV
	socialGraphemeT
	socialGraphemeLV
	socialGraphemeLVT
)

func socialGraphemeLength(value string) int {
	runes := []rune(value)
	if len(runes) == 0 {
		return 0
	}
	count := 1
	previousClass := socialGraphemeClassOf(runes[0])
	pictographicSequence := socialIsExtendedPictographic(runes[0])
	afterZWJ := false
	regionalIndicatorCount := 0
	if previousClass == socialGraphemeRegionalIndicator {
		regionalIndicatorCount = 1
	}
	for _, current := range runes[1:] {
		currentClass := socialGraphemeClassOf(current)
		currentWasPictographic := socialIsExtendedPictographic(current)
		join := false
		switch {
		case previousClass == socialGraphemeCR && currentClass == socialGraphemeLF:
			join = true
		case previousClass == socialGraphemeControl ||
			previousClass == socialGraphemeCR ||
			previousClass == socialGraphemeLF ||
			currentClass == socialGraphemeControl ||
			currentClass == socialGraphemeCR ||
			currentClass == socialGraphemeLF:
			join = false
		case previousClass == socialGraphemeL &&
			(currentClass == socialGraphemeL || currentClass == socialGraphemeV ||
				currentClass == socialGraphemeLV || currentClass == socialGraphemeLVT):
			join = true
		case (previousClass == socialGraphemeLV || previousClass == socialGraphemeV) &&
			(currentClass == socialGraphemeV || currentClass == socialGraphemeT):
			join = true
		case (previousClass == socialGraphemeLVT || previousClass == socialGraphemeT) &&
			currentClass == socialGraphemeT:
			join = true
		case currentClass == socialGraphemeExtend || currentClass == socialGraphemeZWJ:
			join = true
		case currentClass == socialGraphemeSpacingMark:
			join = true
		case previousClass == socialGraphemePrepend:
			join = true
		case afterZWJ && currentWasPictographic:
			join = true
		case previousClass == socialGraphemeRegionalIndicator &&
			currentClass == socialGraphemeRegionalIndicator &&
			regionalIndicatorCount%2 == 1:
			join = true
		}
		if !join {
			count++
		}

		if currentClass == socialGraphemeRegionalIndicator {
			if previousClass == socialGraphemeRegionalIndicator && join {
				regionalIndicatorCount++
			} else {
				regionalIndicatorCount = 1
			}
		} else {
			regionalIndicatorCount = 0
		}
		switch {
		case currentWasPictographic:
			pictographicSequence = true
			afterZWJ = false
		case currentClass == socialGraphemeExtend && pictographicSequence:
			if afterZWJ {
				pictographicSequence = false
			}
			afterZWJ = false
		case currentClass == socialGraphemeZWJ &&
			pictographicSequence && !afterZWJ:
			afterZWJ = true
		default:
			pictographicSequence = false
			afterZWJ = false
		}
		previousClass = currentClass
	}
	return count
}

func socialGraphemeClassOf(value rune) socialGraphemeClass {
	switch value {
	case '\r':
		return socialGraphemeCR
	case '\n':
		return socialGraphemeLF
	case 0x200d:
		return socialGraphemeZWJ
	}
	if value >= 0x1f1e6 && value <= 0x1f1ff {
		return socialGraphemeRegionalIndicator
	}
	if value >= 0xfe00 && value <= 0xfe0f ||
		value >= 0xe0020 && value <= 0xe007f ||
		value >= 0xe0100 && value <= 0xe01ef ||
		value >= 0x1f3fb && value <= 0x1f3ff ||
		unicode.Is(unicode.Mn, value) ||
		unicode.Is(unicode.Me, value) {
		return socialGraphemeExtend
	}
	if unicode.Is(unicode.Mc, value) {
		return socialGraphemeSpacingMark
	}
	if socialIsGraphemePrepend(value) {
		return socialGraphemePrepend
	}
	if unicode.Is(unicode.Cc, value) || unicode.Is(unicode.Zl, value) ||
		unicode.Is(unicode.Zp, value) {
		return socialGraphemeControl
	}
	switch {
	case value >= 0x1100 && value <= 0x115f ||
		value >= 0xa960 && value <= 0xa97c:
		return socialGraphemeL
	case value >= 0x1160 && value <= 0x11a7 ||
		value >= 0xd7b0 && value <= 0xd7c6:
		return socialGraphemeV
	case value >= 0x11a8 && value <= 0x11ff ||
		value >= 0xd7cb && value <= 0xd7fb:
		return socialGraphemeT
	case value >= 0xac00 && value <= 0xd7a3:
		if (value-0xac00)%28 == 0 {
			return socialGraphemeLV
		}
		return socialGraphemeLVT
	default:
		return socialGraphemeOther
	}
}

func socialIsGraphemePrepend(value rune) bool {
	return value >= 0x0600 && value <= 0x0605 ||
		value == 0x06dd || value == 0x070f ||
		value >= 0x0890 && value <= 0x0891 ||
		value == 0x08e2 || value == 0x0d4e ||
		value == 0x110bd || value == 0x110cd ||
		value >= 0x111c2 && value <= 0x111c3 ||
		value == 0x1193f || value == 0x11941 ||
		value == 0x11a3a ||
		value >= 0x11a84 && value <= 0x11a89 ||
		value == 0x11d46 || value == 0x11f02
}

func socialIsExtendedPictographic(value rune) bool {
	return value == 0x00a9 || value == 0x00ae || value == 0x203c ||
		value == 0x2049 || value == 0x2122 || value == 0x2139 ||
		value >= 0x2194 && value <= 0x2199 ||
		value >= 0x21a9 && value <= 0x21aa ||
		value >= 0x2300 && value <= 0x23ff ||
		value >= 0x2600 && value <= 0x27bf ||
		value >= 0x2b00 && value <= 0x2bff ||
		value == 0x3030 || value == 0x303d ||
		value == 0x3297 || value == 0x3299 ||
		value >= 0x1f000 && value <= 0x1faff
}

func (c *Container) addCircleJoinLog(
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

// JoinCircle joins a free-entry circle.
func (c *Container) JoinCircle(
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

func (c *Container) loadCircleActor(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*circleMemberRecord, *circleRecord, error) {
	return c.findCircleMembership(ctx, db, userID)
}

func (c *Container) loadCircleStaff(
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

func (c *Container) circleActorMatches(member *circleMemberRecord, circle *circleRecord, identifier string) bool {
	if member == nil || circle == nil {
		return false
	}
	normalized, ok := normalizeCircleIdentifier(identifier, false)
	if !ok || member.CircleID != circle.ID {
		return false
	}
	return circleIDMatches(*circle, normalized)
}

func (c *Container) circleMemberCountForManagement(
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

// SendCircleInvite creates a pending circle invitation.
func (c *Container) SendCircleInvite(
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

func socialPtrInt64(value int64) *int64 {
	return &value
}

func (c *Container) resolveCircleInvite(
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

func (c *Container) ApproveCircleInvite(
	ctx context.Context,
	userID, inviteID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleInvite(ctx, userID, inviteID, 1)
}

func (c *Container) RejectCircleInvite(
	ctx context.Context,
	userID, inviteID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleInvite(ctx, userID, inviteID, 2)
}

func (c *Container) CancelCircleInvite(
	ctx context.Context,
	userID, inviteID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleInvite(ctx, userID, inviteID, 3)
}

func (c *Container) joinCircleInternal(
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

// SendCircleJoinRequest creates an approval-entry circle request.
func (c *Container) SendCircleJoinRequest(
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

func (c *Container) resolveCircleJoinRequest(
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

func (c *Container) ApproveCircleJoinRequest(
	ctx context.Context,
	userID, requestID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleJoinRequest(ctx, userID, requestID, true)
}

func (c *Container) RejectCircleJoinRequest(
	ctx context.Context,
	userID, requestID int64,
) (*protocol.CircleResult, error) {
	return c.resolveCircleJoinRequest(ctx, userID, requestID, false)
}

// ExpelCircleMember removes a member according to leader/deputy permissions.
func (c *Container) ExpelCircleMember(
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

func (c *Container) removeCircleMember(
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
func (c *Container) ResignCircle(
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
func (c *Container) ReleaseCircle(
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
func (c *Container) LeaveCircle(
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

// ChangeCircleAuthority promotes, demotes, or transfers leadership.
func (c *Container) ChangeCircleAuthority(
	ctx context.Context,
	userID int64,
	payload protocol.CircleAuthorityChangePayload,
) (*protocol.CircleAuthorityResult, error) {
	circleIdentifier, circleOK := normalizeCircleIdentifier(payload.CircleHashedId, false)
	targetPublicID, targetErr := parsePublicUserID(payload.UserId)
	if userID <= 0 || !circleOK || targetErr != nil ||
		!isCircleAuthorityDefined(payload.Authority) ||
		payload.Authority == protocol.CircleAuthorities_None {
		return &protocol.CircleAuthorityResult{
			ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound,
		}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var result *protocol.CircleAuthorityResult
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		actor, circle, err := c.loadCircleActor(ctx, tx, userID)
		if err != nil {
			return err
		}
		if actor == nil || circle == nil || !c.circleActorMatches(actor, circle, circleIdentifier) {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound,
			}
			return nil
		}
		if actor.Role != int32(protocol.CircleAuthorities_Leader) {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_PermissionDenied,
			}
			return nil
		}
		target, err := c.findActiveAccountByPublicID(ctx, tx, targetPublicID)
		if err != nil {
			return err
		}
		if target == nil || target.ID == userID {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound,
			}
			return nil
		}
		var member circleMemberRecord
		err = tx.WithContext(ctx).
			Where("circle_id = ? AND user_id = ? AND is_active = ?", circle.ID, target.ID, true).
			Take(&member).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound,
			}
			return nil
		}
		if err != nil {
			return err
		}
		desired := int32(payload.Authority)
		if desired == member.Role {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_ChangeSuccess,
			}
			return nil
		}
		if desired == int32(protocol.CircleAuthorities_DeputyLeader) {
			var deputyCount int64
			if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
				Where("circle_id = ? AND is_active = ? AND role = ?",
					circle.ID, true, int32(protocol.CircleAuthorities_DeputyLeader)).
				Count(&deputyCount).Error; err != nil {
				return err
			}
			if deputyCount >= maxCircleDeputies {
				result = &protocol.CircleAuthorityResult{
					ResultStatus: protocol.CircleAuthorityResultStatus_DeputyLeaderFullJoin,
				}
				return nil
			}
		}
		if desired == int32(protocol.CircleAuthorities_Leader) {
			if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
				Where("circle_id = ? AND user_id = ?", circle.ID, userID).
				Updates(map[string]any{
					"role": int32(protocol.CircleAuthorities_DeputyLeader),
				}).Error; err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Model(&circleRecord{}).
				Where("id = ?", circle.ID).
				Updates(map[string]any{
					"owner_user_id": target.ID,
				}).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("circle_id = ? AND user_id = ?", circle.ID, target.ID).
			Updates(map[string]any{
				"role":       desired,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		status := protocol.CircleAuthorityResultStatus_ChangeSuccess
		if desired == int32(protocol.CircleAuthorities_Leader) {
			status = protocol.CircleAuthorityResultStatus_LeaderChangeSuccess
		}
		result = &protocol.CircleAuthorityResult{ResultStatus: status}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func isCircleAuthorityDefined(value protocol.CircleAuthorities) bool {
	return value == protocol.CircleAuthorities_None ||
		value == protocol.CircleAuthorities_Member ||
		value == protocol.CircleAuthorities_DeputyLeader ||
		value == protocol.CircleAuthorities_Leader
}

// EditCircle updates circle profile and search settings.
func (c *Container) EditCircle(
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

func (c *Container) setCircleFlag(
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

func (c *Container) SetCirclePublishRanking(
	ctx context.Context,
	userID int64,
	value bool,
) (*protocol.CircleResult, error) {
	return c.setCircleFlag(ctx, userID, "is_publish_ranking", value)
}

func (c *Container) SetCircleVisibleActivityLog(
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

func (c *Container) SetCircleSupportCompany(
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

// EditCircleBanner validates and persists a leader's circle banner.
func (c *Container) EditCircleBanner(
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

// GetMyCircleInfo returns the caller's current circle, banner, and support state.
func (c *Container) GetMyCircleInfo(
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
	if member.LastActiveAt != nil && sameJSTDay(*member.LastActiveAt, nowMs) {
		dailyAdded = member.Contribution
	}
	hashedID := ""
	if circle.HashedID != nil {
		hashedID = *circle.HashedID
	}
	_ = hashedID
	staminaReceived := time.Time{}
	if member.StaminaLastReceived > 0 {
		staminaReceived = socialJSTWireFromMs(member.StaminaLastReceived)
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

func (c *Container) buildSupportCompanyInformation(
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
			lastLevelUpped = socialJSTWireFromMs(updatedAt)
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

func (c *Container) supportProgression(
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

// DonateCircleSupportCompany consumes coins/materials toward the next company limit.
func (c *Container) DonateCircleSupportCompany(
	ctx context.Context,
	userID int64,
	payload protocol.DonateSupportLevelLimitPayload,
) (*CircleDonationSettlement, error) {
	buildResult := func(status protocol.CircleDonateSupportCompanyResult, updates []protocol.IDataObjectUnion) (*CircleDonationSettlement, error) {
		myCircle, err := c.GetMyCircleInfo(ctx, userID)
		if err != nil {
			return nil, err
		}
		return &CircleDonationSettlement{
			Result: &protocol.DonateSupportCompanyResult{
				MyCircleInformation: myCircle,
				ResultStatus:        status,
			},
			UpdatedObjects: updates,
		}, nil
	}
	if userID <= 0 || payload.Company < protocol.Companies_Sirius ||
		payload.Company > protocol.Companies_Denki || payload.CoinQuantity < 0 ||
		payload.Details == nil {
		return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
	}
	orders := make(map[int32]struct{}, len(payload.Details))
	allZero := payload.CoinQuantity == 0
	for _, detail := range payload.Details {
		if detail == nil || detail.Order <= 0 || detail.Quantity < 0 {
			return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
		}
		if _, exists := orders[detail.Order]; exists {
			return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
		}
		orders[detail.Order] = struct{}{}
		if detail.Quantity > 0 {
			allZero = false
		}
	}
	if allZero {
		return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
	}
	md := c.masterDatabase()
	if md == nil ||
		md.CircleSupportCompanyLevelDetailMaster == nil ||
		md.CircleSupportCompanyLevelLimitMaster == nil {
		return nil, fmt.Errorf("circle support company master is missing")
	}
	limitMasters := make([]protocol.CircleSupportCompanyLevelLimitMaster, 0)
	for _, row := range md.CircleSupportCompanyLevelLimitMaster.All() {
		if row.Level > 0 && row.RequiredCoinQuantity >= 0 {
			limitMasters = append(limitMasters, row)
		}
	}
	if len(limitMasters) == 0 {
		return nil, fmt.Errorf("circle support company level-limit master is missing")
	}
	sort.Slice(limitMasters, func(i, j int) bool { return limitMasters[i].Level < limitMasters[j].Level })
	initialLimit := limitMasters[0].Level - 1
	initialLevel := int32(0)
	for _, row := range md.CircleSupportCompanyLevelDetailMaster.All() {
		if row.Level > 0 && (initialLevel == 0 || row.Level < initialLevel) {
			initialLevel = row.Level
		}
	}
	if initialLevel <= 0 {
		return nil, fmt.Errorf("circle support company level master is missing")
	}
	nowTime := c.Clock.NowUTC()
	nowMs := nowTime.UnixMilli()
	status := protocol.CircleDonateSupportCompanyResult_Error
	updates := make([]protocol.IDataObjectUnion, 0)
	rollbackDonation := errors.New("circle donation rejected")
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		member, circle, err := c.findCircleMembership(ctx, tx, userID)
		if err != nil {
			return err
		}
		if member == nil || circle == nil {
			status = protocol.CircleDonateSupportCompanyResult_Error
			return rollbackDonation
		}
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", circle.ID).Take(&circleRecord{}).Error; err != nil {
			return err
		}
		var state circleSupportCompanyStateRecord
		stateErr := tx.WithContext(ctx).
			Where("circle_id = ? AND company_master_id = ?", circle.ID, int32(payload.Company)).
			Take(&state).Error
		if errors.Is(stateErr, gorm.ErrRecordNotFound) {
			state = circleSupportCompanyStateRecord{
				CircleID:        circle.ID,
				CompanyMasterID: int32(payload.Company),
				Level:           initialLevel,
				LevelLimit:      initialLimit,
				UpdatedAt:       nowMs,
			}
			if err := tx.WithContext(ctx).Create(&state).Error; err != nil {
				return err
			}
		} else if stateErr != nil {
			return stateErr
		}
		if payload.NextLevelLimit != state.LevelLimit+1 {
			return rollbackDonation
		}
		var limitMaster *protocol.CircleSupportCompanyLevelLimitMaster
		for index := range limitMasters {
			if limitMasters[index].Level == payload.NextLevelLimit {
				limitMaster = &limitMasters[index]
				break
			}
		}
		if limitMaster == nil ||
			(!limitMaster.StartDate.IsZero() && nowTime.Before(limitMaster.StartDate)) {
			return rollbackDonation
		}
		required := make([]protocol.CircleSupportCompanyLevelLimitDetailMaster, 0)
		requiredByOrder := make(map[int32]protocol.CircleSupportCompanyLevelLimitDetailMaster)
		for _, detail := range limitMaster.Details {
			if detail == nil || detail.Order <= 0 || detail.ItemMasterId <= 0 ||
				detail.RequiredQuantity <= 0 {
				return fmt.Errorf("circle support material master is invalid level_limit=%d", payload.NextLevelLimit)
			}
			if _, exists := requiredByOrder[detail.Order]; exists {
				return fmt.Errorf("circle support material master is duplicated level_limit=%d", payload.NextLevelLimit)
			}
			required = append(required, *detail)
			requiredByOrder[detail.Order] = *detail
		}
		sort.Slice(required, func(i, j int) bool { return required[i].Order < required[j].Order })
		for _, detail := range payload.Details {
			if _, exists := requiredByOrder[detail.Order]; !exists {
				return rollbackDonation
			}
		}
		var currentMaterials []circleSupportCompanyLimitMaterialRecord
		if err := tx.WithContext(ctx).
			Where("circle_id = ? AND company_master_id = ?", circle.ID, int32(payload.Company)).
			Find(&currentMaterials).Error; err != nil {
			return err
		}
		currentByOrder := make(map[int32]circleSupportCompanyLimitMaterialRecord, len(currentMaterials))
		for _, material := range currentMaterials {
			currentByOrder[material.MaterialOrder] = material
		}
		acceptedCoin := min(
			int64(payload.CoinQuantity),
			max(int64(0), limitMaster.RequiredCoinQuantity-state.LimitCoinQuantity),
		)
		exceeded := acceptedCoin != int64(payload.CoinQuantity)
		type acceptedMaterial struct {
			order    int32
			itemID   int64
			quantity int64
		}
		accepted := make([]acceptedMaterial, 0, len(payload.Details))
		itemTotals := make(map[int64]int64)
		for _, detail := range payload.Details {
			target := requiredByOrder[detail.Order]
			current := int64(0)
			if progress, exists := currentByOrder[detail.Order]; exists {
				current = progress.Quantity
			}
			amount := min(int64(detail.Quantity), max(int64(0), target.RequiredQuantity-current))
			if amount != int64(detail.Quantity) {
				exceeded = true
			}
			if amount > 0 {
				accepted = append(accepted, acceptedMaterial{
					order: detail.Order, itemID: target.ItemMasterId, quantity: amount,
				})
				itemTotals[target.ItemMasterId] += amount
			}
		}
		var wallet model.AssetWallet
		if acceptedCoin > 0 {
			err := tx.WithContext(ctx).
				Where("user_id = ? AND currency_type = ? AND currency_master_id = 0",
					userID, currencyTypeCoin).
				Take(&wallet).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && wallet.FreeAmount < acceptedCoin {
				return rollbackDonation
			}
			if err != nil {
				return err
			}
		}
		type stackRow struct {
			Quantity int64 `gorm:"column:quantity"`
		}
		stacks := make(map[int64]stackRow, len(itemTotals))
		for itemID, requiredQuantity := range itemTotals {
			var stack stackRow
			err := tx.WithContext(ctx).Raw(`
				SELECT quantity FROM asset_item_stacks
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?
			`, userID, int32(protocol.ThingTypes_Item), itemID).Scan(&stack).Error
			if err != nil {
				return err
			}
			if stack.Quantity < requiredQuantity {
				return rollbackDonation
			}
			stacks[itemID] = stack
		}
		if acceptedCoin > 0 {
			if err := tx.WithContext(ctx).Model(&model.AssetWallet{}).
				Where("user_id = ? AND currency_type = ? AND currency_master_id = 0",
					userID, currencyTypeCoin).
				Updates(map[string]any{
					"free_amount": gorm.Expr("free_amount - ?", acceptedCoin),
					"updated_at":  nowMs,
					"revision":    gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
		}
		for itemID, quantity := range itemTotals {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE asset_item_stacks
				SET quantity = quantity - ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?
			`, quantity, nowMs, userID, int32(protocol.ThingTypes_Item), itemID).Error; err != nil {
				return err
			}
		}
		for _, material := range accepted {
			progress, exists := currentByOrder[material.order]
			if !exists {
				progress = circleSupportCompanyLimitMaterialRecord{
					CircleID:        circle.ID,
					CompanyMasterID: int32(payload.Company),
					MaterialOrder:   material.order,
					Quantity:        0,
				}
				currentByOrder[material.order] = progress
			}
			progress.Quantity += material.quantity
			progress.UpdatedAt = nowMs
			currentByOrder[material.order] = progress
			if err := tx.WithContext(ctx).Save(&progress).Error; err != nil {
				return err
			}
		}
		coinAfter := state.LimitCoinQuantity + acceptedCoin
		completed := coinAfter >= limitMaster.RequiredCoinQuantity
		if completed {
			for _, requirement := range required {
				progress, exists := currentByOrder[requirement.Order]
				if !exists || progress.Quantity < requirement.RequiredQuantity {
					completed = false
					break
				}
			}
		}
		if completed {
			state.LevelLimit = payload.NextLevelLimit
			level, levelLimit, point, err := c.supportProgression(
				payload.Company, &state.Level, &state.LevelLimit, state.Experience, 0,
			)
			if err != nil {
				return err
			}
			state.Level = level
			state.LevelLimit = levelLimit
			state.Experience = point
			state.LimitCoinQuantity = 0
		} else {
			state.LimitCoinQuantity = coinAfter
		}
		state.UpdatedAt = nowMs
		if err := tx.WithContext(ctx).Save(&state).Error; err != nil {
			return err
		}
		if completed && len(currentByOrder) > 0 {
			ordersToDelete := make([]int32, 0, len(currentByOrder))
			for order := range currentByOrder {
				ordersToDelete = append(ordersToDelete, order)
			}
			if err := tx.WithContext(ctx).
				Where("circle_id = ? AND company_master_id = ? AND material_order IN ?",
					circle.ID, int32(payload.Company), ordersToDelete).
				Delete(&circleSupportCompanyLimitMaterialRecord{}).Error; err != nil {
				return err
			}
		}
		if acceptedCoin > 0 {
			currency, err := c.readCurrencyUpdate(ctx, tx, userID, true)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Key: 128, Value: currency})
		}
		itemIDs := make([]int64, 0, len(itemTotals))
		for itemID := range itemTotals {
			itemIDs = append(itemIDs, itemID)
		}
		sort.Slice(itemIDs, func(i, j int) bool { return itemIDs[i] < itemIDs[j] })
		for _, itemID := range itemIDs {
			var quantity int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT quantity FROM asset_item_stacks
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?
			`, userID, int32(protocol.ThingTypes_Item), itemID).Scan(&quantity).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Key: 27, Value: &protocol.Item{
				Id:           itemID,
				ItemMasterId: itemID,
				Stock:        int32(quantity),
			}})
		}
		if exceeded {
			status = protocol.CircleDonateSupportCompanyResult_ExceededQuantityReturned
		} else {
			status = protocol.CircleDonateSupportCompanyResult_Success
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, rollbackDonation) {
			return buildResult(protocol.CircleDonateSupportCompanyResult_Error, nil)
		}
		return nil, err
	}
	return buildResult(status, updates)
}

func (c *Container) readCurrencyUpdate(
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

// SettleCircleLiveSupport applies live stamina to daily and company support points.
func (c *Container) SettleCircleLiveSupport(
	ctx context.Context,
	userID int64,
	liveCleared bool,
	staminaCost int32,
	nowMs int64,
) (int32, error) {
	if !liveCleared || staminaCost <= 0 || userID <= 0 {
		return 0, nil
	}
	var added int32
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		member, circle, err := c.findCircleMembership(ctx, tx, userID)
		if err != nil || member == nil || circle == nil {
			return err
		}
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", circle.ID).Take(&circleRecord{}).Error; err != nil {
			return err
		}
		before := int32(0)
		if member.LastActiveAt != nil && sameJSTDay(*member.LastActiveAt, nowMs) {
			before = member.Contribution
		}
		if before >= circleDailySupportPointLimit {
			return nil
		}
		added = min(staminaCost, circleDailySupportPointLimit-before)
		if added <= 0 {
			return nil
		}
		after := before + added
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("circle_id = ? AND user_id = ?", member.CircleID, userID).
			Updates(map[string]any{
				"contribution":   after,
				"last_active_at": nowMs,
				"updated_at":     nowMs,
				"revision":       gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		dayStart := jstDayStart(nowMs)
		var daily circleSupportDailyPointRecord
		dailyErr := tx.WithContext(ctx).
			Where("circle_id = ? AND user_id = ? AND day_started_at = ?",
				member.CircleID, userID, dayStart).
			Take(&daily).Error
		if errors.Is(dailyErr, gorm.ErrRecordNotFound) {
			if err := tx.WithContext(ctx).Create(&circleSupportDailyPointRecord{
				CircleID: member.CircleID, UserID: userID, DayStartedAt: dayStart, Points: after,
			}).Error; err != nil {
				return err
			}
		} else if dailyErr != nil {
			return dailyErr
		} else if err := tx.WithContext(ctx).Model(&circleSupportDailyPointRecord{}).
			Where("circle_id = ? AND user_id = ? AND day_started_at = ?",
				member.CircleID, userID, dayStart).
			Update("points", gorm.Expr("points + ?", added)).Error; err != nil {
			return err
		}
		company := protocol.Companies_None
		if member.SupportCompany >= int32(protocol.Companies_Sirius) &&
			member.SupportCompany <= int32(protocol.Companies_Denki) {
			company = protocol.Companies(member.SupportCompany)
		} else if circle.SupportCompany >= int32(protocol.Companies_Sirius) &&
			circle.SupportCompany <= int32(protocol.Companies_Denki) {
			company = protocol.Companies(circle.SupportCompany)
		} else if circle.CompanyMasterID != nil &&
			*circle.CompanyMasterID >= int64(protocol.Companies_Sirius) &&
			*circle.CompanyMasterID <= int64(protocol.Companies_Denki) {
			company = protocol.Companies(*circle.CompanyMasterID)
		}
		if company == protocol.Companies_None {
			return nil
		}
		if member.SupportCompany != int32(company) {
			if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
				Where("circle_id = ? AND user_id = ?", member.CircleID, userID).
				Updates(map[string]any{
					"support_company": int32(company),
					"updated_at":      nowMs,
					"revision":        gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
		}
		var state circleSupportCompanyStateRecord
		stateErr := tx.WithContext(ctx).
			Where("circle_id = ? AND company_master_id = ?", member.CircleID, int32(company)).
			Take(&state).Error
		var levelPtr, limitPtr *int32
		point := int64(0)
		if stateErr == nil {
			levelPtr = &state.Level
			limitPtr = &state.LevelLimit
			point = state.Experience
		} else if !errors.Is(stateErr, gorm.ErrRecordNotFound) {
			return stateErr
		}
		level, levelLimit, supportPoint, err := c.supportProgression(
			company, levelPtr, limitPtr, point, added,
		)
		if err != nil {
			return err
		}
		if errors.Is(stateErr, gorm.ErrRecordNotFound) {
			state = circleSupportCompanyStateRecord{
				CircleID:        member.CircleID,
				CompanyMasterID: int32(company),
			}
		}
		state.Level = level
		state.LevelLimit = levelLimit
		state.Experience = supportPoint
		state.UpdatedAt = nowMs
		return tx.WithContext(ctx).Save(&state).Error
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

// ReceiveCircleTheaterStamina converts accumulated theater stamina into live
// stamina and sends the overflow to the player's inbox as stamina bottles.
func (c *Container) ReceiveCircleTheaterStamina(
	ctx context.Context,
	userID int64,
	requestID string,
) (*protocol.BooleanResult, []protocol.IDataObjectUnion, error) {
	const (
		maximumAccumulatedStamina = int64(300)
		staminaSystemLimit        = int32(3000)
		staminaBottleMasterID     = int64(110001)
		staminaBottleRecovery     = int32(30)
		theaterStaminaAssetReason = 11
		staminaRecoveryIntervalMs = int64(80 * 1000)
		theaterStaminaOperation   = "circle.receive-theater-stamina"
	)
	if userID <= 0 {
		return &protocol.BooleanResult{IsSuccess: false}, []protocol.IDataObjectUnion{}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	requestKey := ""
	if trimmed := strings.TrimSpace(requestID); trimmed != "" {
		requestKey = fmt.Sprintf("%d:%s", userID, trimmed)
	}
	operationID := ""
	if requestKey != "" {
		operationID = "circle-theater-stamina:" + requestKey
	} else {
		var randomBytes [16]byte
		if _, err := rand.Read(randomBytes[:]); err != nil {
			return nil, nil, err
		}
		operationID = "circle-theater-stamina:" + hex.EncodeToString(randomBytes[:])
	}

	var (
		result      = &protocol.BooleanResult{IsSuccess: false}
		updatedUser *protocol.User
		overflow    int32
		overflowID  int64
		replayed    bool
	)
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		if requestKey != "" {
			var replay struct {
				ResponseBlob []byte `gorm:"column:response_blob"`
			}
			if err := tx.WithContext(ctx).Raw(`
				SELECT response_blob
				FROM sys_idempotency_keys
				WHERE user_id = ? AND operation_type = ? AND request_key = ? AND status = 2
				LIMIT 1
			`, userID, theaterStaminaOperation, requestKey).Scan(&replay).Error; err != nil {
				return err
			}
			if len(replay.ResponseBlob) > 0 {
				if err := msgpack.Unmarshal(replay.ResponseBlob, result); err != nil {
					return err
				}
				replayed = true
				return nil
			}
		}
		var member circleMemberRecord
		err := tx.WithContext(ctx).Raw(`
			SELECT m.*
			FROM circle_members m
			JOIN circles c ON c.id = m.circle_id AND c.is_active
			WHERE m.user_id = ? AND m.is_active
			LIMIT 1
			FOR UPDATE
		`, userID).Scan(&member).Error
		if err != nil {
			return err
		}
		if member.CircleID <= 0 {
			return nil
		}
		if member.StaminaLastReceived <= 0 || member.StaminaLastReceived > nowMs {
			return fmt.Errorf("circle member stamina timestamp is invalid")
		}
		md := c.masterDatabase()
		if md == nil || md.CircleSupportCompanyLevelDetailMaster == nil ||
			md.CircleTheaterLevelMaster == nil || md.PlayerRankMaster == nil {
			return fmt.Errorf("circle theater stamina master is missing")
		}
		defaults := map[int32]int32{}
		for _, row := range md.CircleSupportCompanyLevelDetailMaster.All() {
			company := int32(row.Company)
			if row.Level <= 0 || company < int32(protocol.Companies_Sirius) ||
				company > int32(protocol.Companies_Denki) {
				continue
			}
			if current, exists := defaults[company]; !exists || row.Level < current {
				defaults[company] = row.Level
			}
		}
		for company := int32(protocol.Companies_Sirius); company <= int32(protocol.Companies_Denki); company++ {
			if _, exists := defaults[company]; !exists {
				return fmt.Errorf("circle support company level master is missing company=%d", company)
			}
		}
		var states []circleSupportCompanyStateRecord
		if err := tx.WithContext(ctx).
			Where("circle_id = ?", member.CircleID).
			Find(&states).Error; err != nil {
			return err
		}
		seenCompanies := map[int32]struct{}{}
		for _, state := range states {
			if state.CompanyMasterID < int32(protocol.Companies_Sirius) ||
				state.CompanyMasterID > int32(protocol.Companies_Denki) {
				return fmt.Errorf("circle support company state is invalid")
			}
			if _, exists := seenCompanies[state.CompanyMasterID]; exists {
				return fmt.Errorf("circle support company state is duplicated")
			}
			seenCompanies[state.CompanyMasterID] = struct{}{}
			defaults[state.CompanyMasterID] = state.Level
		}
		theaterLevel := int32(0)
		for _, level := range defaults {
			theaterLevel += level
		}
		var theaterMaster *protocol.CircleTheaterLevelMaster
		for _, row := range md.CircleTheaterLevelMaster.All() {
			if row.Level != theaterLevel {
				continue
			}
			if theaterMaster != nil {
				return fmt.Errorf("circle theater level master is duplicated level=%d", theaterLevel)
			}
			candidate := row
			theaterMaster = &candidate
		}
		if theaterMaster == nil || theaterMaster.StaminaBaseValue <= 0 {
			return fmt.Errorf("circle theater level master is invalid")
		}
		elapsed := nowMs - member.StaminaLastReceived
		if elapsed > math.MaxInt64/int64(theaterMaster.StaminaBaseValue) {
			return fmt.Errorf("circle theater stamina accumulation overflowed")
		}
		acquired := int64(theaterMaster.StaminaBaseValue) * elapsed / (24 * 60 * 60 * 1000)
		granted := int32(min(acquired, maximumAccumulatedStamina))
		if granted <= 0 {
			return nil
		}
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("circle_id = ? AND user_id = ?", member.CircleID, userID).
			Updates(map[string]any{
				"stamina_last_received_at": nowMs,
				"updated_at":               nowMs,
				"revision":                 gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		var profile model.UserProfile
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ?", userID).Take(&profile).Error; err != nil {
			return err
		}
		rank, found := md.PlayerRankMaster.Find(profile.PlayerRank)
		if !found || rank.MaxStamina <= 0 {
			return fmt.Errorf("player rank master has invalid max stamina rank=%d", profile.PlayerRank)
		}
		currentStamina, currentMaxRestoredAt := circleTheaterResolveStamina(
			rank.MaxStamina,
			profile.CurrentStamina,
			profile.MaxStaminaRestoredAt,
			nowMs,
			staminaRecoveryIntervalMs,
		)
		credited := min(granted, max(int32(0), staminaSystemLimit-currentStamina))
		overflow = granted - credited
		if credited > 0 {
			recoveredStamina := currentStamina + credited
			recoveredMaxRestoredAt := nowMs
			if recoveredStamina < rank.MaxStamina {
				recoveredMaxRestoredAt = currentMaxRestoredAt - int64(credited)*staminaRecoveryIntervalMs
			}
			if err := tx.WithContext(ctx).Model(&model.UserProfile{}).
				Where("user_id = ?", userID).
				Updates(map[string]any{
					"current_stamina":         recoveredStamina,
					"max_stamina_restored_at": recoveredMaxRestoredAt,
					"updated_at":              nowMs,
					"revision":                gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			var transactionID int64
			if err := tx.WithContext(ctx).Raw(`
				INSERT INTO asset_transactions (
					operation_id, user_id, reason_type, related_entity_type,
					related_entity_id, created_at, metadata_json
				) VALUES (?, ?, ?, 'CircleTheater', ?, ?, '{}'::jsonb)
				RETURNING id
			`, operationID, userID, theaterStaminaAssetReason,
				strconv.FormatInt(member.CircleID, 10), nowMs).Scan(&transactionID).Error; err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO asset_transaction_entries (
					transaction_id, resource_type, resource_master_id,
					quantity_delta, balance_after
				) VALUES (?, ?, 0, ?, ?)
			`, transactionID, int32(protocol.ThingTypes_Stamina), credited,
				recoveredStamina).Error; err != nil {
				return err
			}
		}
		if overflow > 0 {
			quantity := (overflow + staminaBottleRecovery - 1) / staminaBottleRecovery
			metadata, err := json.Marshal(map[string]any{
				"source":          "circle-theater-stamina-overflow",
				"circleId":        member.CircleID,
				"staminaOverflow": overflow,
			})
			if err != nil {
				return err
			}
			var messageID int64
			if err := tx.WithContext(ctx).Raw(`
				INSERT INTO mail_messages (
					message_type, title, body, sender_name, starts_at,
					created_at, metadata_json
				) VALUES (1, '', ?, 'circle', ?, ?, ?::jsonb)
				RETURNING id
			`, "剧团体力溢出转化为体力饮料。", nowMs, nowMs, string(metadata)).
				Scan(&messageID).Error; err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO mail_attachments (
					message_id, resource_type, resource_master_id,
					quantity, metadata_json
				) VALUES (?, ?, ?, ?, ?::jsonb)
			`, messageID, int32(protocol.ThingTypes_Item), staminaBottleMasterID,
				quantity, string(metadata)).Error; err != nil {
				return err
			}
			overflowID, err = allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO mail_recipients (
					message_id, user_id, delivered_at, protocol_object_id
				) VALUES (?, ?, ?, ?)
			`, messageID, userID, nowMs, overflowID).Error; err != nil {
				return err
			}
		}
		updatedUser, err = c.readCircleTheaterStaminaUser(ctx, tx, userID, nowMs)
		if err != nil {
			return err
		}
		result.IsSuccess = true
		if requestKey != "" {
			responseBlob, err := msgpack.Marshal(result)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO sys_idempotency_keys (
					user_id, operation_type, request_key, status,
					response_blob, created_at, completed_at
				) VALUES (?, ?, ?, 2, ?, ?, ?)
			`, userID, theaterStaminaOperation, requestKey, responseBlob, nowMs, nowMs).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if replayed {
		user, err := c.readCircleTheaterStaminaUser(ctx, c.DB, userID, nowMs)
		if err != nil {
			return nil, nil, err
		}
		return result, []protocol.IDataObjectUnion{{Key: 0, Value: user}}, nil
	}
	if !result.IsSuccess {
		return result, []protocol.IDataObjectUnion{}, nil
	}
	updates := []protocol.IDataObjectUnion{{Key: 0, Value: updatedUser}}
	if overflow > 0 {
		updates = append(updates, protocol.IDataObjectUnion{Key: 41, Value: &protocol.Inbox{
			Id:             overflowID,
			ThingType:      protocol.ThingTypes_Item,
			ThingId:        staminaBottleMasterID,
			ThingQuantity:  (overflow + staminaBottleRecovery - 1) / staminaBottleRecovery,
			Title:          "",
			Description:    "剧团体力溢出转化为体力饮料。",
			SentAt:         socialJSTWireFromMs(nowMs),
			ReceiveLimitAt: time.Time{},
		}})
	}
	return result, updates, nil
}

func circleTheaterResolveStamina(
	maximum, storedCurrent int32,
	storedMaxRestoredAt, nowMs, recoveryIntervalMs int64,
) (int32, int64) {
	if storedCurrent >= maximum {
		return storedCurrent, nowMs
	}
	if storedMaxRestoredAt <= nowMs {
		return maximum, nowMs
	}
	remaining := storedMaxRestoredAt - nowMs
	missing := int32((remaining + recoveryIntervalMs - 1) / recoveryIntervalMs)
	current := maximum - missing
	if current < 0 {
		current = 0
	}
	if current > maximum {
		current = maximum
	}
	return current, storedMaxRestoredAt
}

func (c *Container) readCircleTheaterStaminaUser(
	ctx context.Context,
	db *gorm.DB,
	userID, nowMs int64,
) (*protocol.User, error) {
	var row struct {
		PublicUserID                   int64  `gorm:"column:public_user_id"`
		PlayerRank                     int32  `gorm:"column:player_rank"`
		CurrentRankPoint               int64  `gorm:"column:current_rank_point"`
		CurrentStamina                 int32  `gorm:"column:current_stamina"`
		MaxStaminaRestoredAt           int64  `gorm:"column:max_stamina_restored_at"`
		PlayerRankLimit                int32  `gorm:"column:player_rank_limit"`
		StaminaRecoverTimesWithJewel   int32  `gorm:"column:stamina_recover_times_with_jewel"`
		CircleUsageRestrictionsEndAt   *int64 `gorm:"column:circle_usage_restrictions_end_at"`
		CircleID                       *int64 `gorm:"column:circle_id"`
		GameStartAt                    int64  `gorm:"column:game_start_at"`
		HashUserID                     string `gorm:"column:hash_user_id"`
		BanLevel                       int32  `gorm:"column:ban_level"`
		TutorialStatus                 int32  `gorm:"column:tutorial_status"`
		MonthlyPayment                 int64  `gorm:"column:monthly_payment"`
		SplashLastDisplayedAt          *int64 `gorm:"column:splash_last_displayed_at"`
		IsCapedPlayerRank              bool   `gorm:"column:is_caped_player_rank"`
		RequireCapedPlayerRankAnnounce bool   `gorm:"column:require_caped_player_rank_announce"`
	}
	if err := db.WithContext(ctx).Raw(`
		SELECT a.public_user_id, p.player_rank, p.current_rank_point,
		       p.current_stamina, p.max_stamina_restored_at, p.player_rank_limit,
		       p.stamina_recover_times_with_jewel,
		       p.circle_usage_restrictions_end_at, p.circle_id, p.game_start_at,
		       p.hash_user_id, p.ban_level, p.tutorial_status, p.monthly_payment,
		       p.splash_last_displayed_at, p.is_caped_player_rank,
		       p.require_caped_player_rank_announce
		FROM user_profiles p
		JOIN auth_accounts a ON a.id = p.user_id
		WHERE p.user_id = ?
	`, userID).Scan(&row).Error; err != nil {
		return nil, err
	}
	if row.PublicUserID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	currentStamina := row.CurrentStamina
	maxRestoredAt := row.MaxStaminaRestoredAt
	if md := c.masterDatabase(); md != nil && md.PlayerRankMaster != nil {
		if rank, found := md.PlayerRankMaster.Find(row.PlayerRank); found && rank.MaxStamina > 0 {
			currentStamina, maxRestoredAt = circleTheaterResolveStamina(
				rank.MaxStamina, row.CurrentStamina, row.MaxStaminaRestoredAt, nowMs, 80*1000,
			)
		}
	}
	var wallets []model.AssetWallet
	if err := db.WithContext(ctx).
		Where("user_id = ? AND currency_master_id = 0 AND currency_type IN (?, ?)",
			userID, currencyTypeJewel, currencyTypeCoin).
		Find(&wallets).Error; err != nil {
		return nil, err
	}
	var paidJewel, freeJewel, coin int32
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeJewel:
			paidJewel += int32(wallet.PaidAmount)
			freeJewel += int32(wallet.FreeAmount)
		case currencyTypeCoin:
			coin += int32(wallet.PaidAmount + wallet.FreeAmount)
		}
	}
	circleID := ""
	if row.CircleID != nil {
		circleID = strconv.FormatInt(*row.CircleID, 10)
	}
	return &protocol.User{
		Id:                             row.PublicUserID,
		PlayerRank:                     row.PlayerRank,
		CurrentRankPoint:               int32(row.CurrentRankPoint),
		CurrentStamina:                 currentStamina,
		MaxStaminaRestoredAt:           socialJSTWireTimeFromMs(maxRestoredAt),
		PaidJewel:                      paidJewel,
		FreeJewel:                      freeJewel,
		Coin:                           coin,
		PlayerRankLimit:                row.PlayerRankLimit,
		StaminaRecoverTimesWithJewel:   row.StaminaRecoverTimesWithJewel,
		CircleUsageRestrictionsEndTime: socialJSTWireTimeValue(row.CircleUsageRestrictionsEndAt),
		CircleId:                       circleID,
		GameStartAt:                    socialJSTWireTimeFromMs(row.GameStartAt),
		HashUserId:                     row.HashUserID,
		BanLevel:                       protocol.BanLevels(row.BanLevel),
		TutorialStatus:                 protocol.TutorialStatus(row.TutorialStatus),
		MonthlyPayment:                 int32(row.MonthlyPayment),
		SplashLastDisplayedAt:          socialJSTWireTimeValue(row.SplashLastDisplayedAt),
		IsCapedPlayerRank:              row.IsCapedPlayerRank,
		RequireCapedPlayerRankAnnounce: row.RequireCapedPlayerRankAnnounce,
	}, nil
}

func jstDayStart(ms int64) int64 {
	instant := time.UnixMilli(ms).In(core.JST)
	return time.Date(
		instant.Year(), instant.Month(), instant.Day(), 0, 0, 0, 0, core.JST,
	).UnixMilli()
}

func sameJSTDay(firstMs, secondMs int64) bool {
	return jstDayStart(firstMs) == jstDayStart(secondMs)
}

func socialJSTWireFromMs(ms int64) time.Time {
	jst := time.UnixMilli(ms).In(core.JST)
	return time.Date(
		jst.Year(), jst.Month(), jst.Day(), jst.Hour(), jst.Minute(), jst.Second(), jst.Nanosecond(),
		time.UTC,
	)
}

func socialJSTWireTimeFromMs(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return socialJSTWireFromMs(ms)
}

func socialJSTWireTimeValue(ms *int64) time.Time {
	if ms == nil || *ms <= 0 {
		return time.Time{}
	}
	return socialJSTWireFromMs(*ms)
}

func socialMasterJSTInstant(value time.Time) time.Time {
	if value.IsZero() {
		return time.Time{}
	}
	return time.Date(
		value.Year(), value.Month(), value.Day(), value.Hour(), value.Minute(), value.Second(), value.Nanosecond(),
		core.JST,
	).UTC()
}

// GetCircleRanking returns the current member support-point ranking.
func (c *Container) GetCircleRanking(
	ctx context.Context,
	userID int64,
	period circleRankingPeriod,
) (*protocol.RawRankingResult, error) {
	member, circle, err := c.findCircleMembership(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	if member == nil || circle == nil {
		return &protocol.RawRankingResult{
			RawRanking:   []*protocol.RawRanking{},
			UserProfiles: []*protocol.SharedUserProfile{},
		}, nil
	}
	now := c.Clock.NowUTC().In(core.JST)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, core.JST)
	var start time.Time
	switch period {
	case CircleRankingDaily:
		start = today
	case CircleRankingWeekly:
		offset := (int(now.Weekday()) + 6) % 7
		start = today.AddDate(0, 0, -offset)
	case CircleRankingMonthly:
		start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, core.JST)
	default:
		start = today
	}
	end := today.AddDate(0, 0, 1)
	var pointRows []struct {
		UserID int64 `gorm:"column:user_id"`
		Points int64 `gorm:"column:points"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT user_id, SUM(points)::bigint AS points
		FROM circle_support_daily_points
		WHERE circle_id = ? AND day_started_at >= ? AND day_started_at < ?
		GROUP BY user_id
	`, circle.ID, start.UnixMilli(), end.UnixMilli()).Scan(&pointRows).Error; err != nil {
		return nil, err
	}
	points := make(map[int64]int64, len(pointRows))
	for _, row := range pointRows {
		points[row.UserID] = row.Points
	}
	var members []struct {
		AccountID       int64  `gorm:"column:account_id"`
		PublicUserID    int64  `gorm:"column:public_user_id"`
		DisplayName     string `gorm:"column:display_name"`
		TrophyMasterID  *int64 `gorm:"column:trophy_master_id"`
		TrophyMasterID2 *int64 `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3 *int64 `gorm:"column:trophy_master_id_3"`
		MainUCharacter  int64  `gorm:"column:main_u_character_id"`
		IconMasterID    *int64 `gorm:"column:icon_master_id"`
		IconFrameID     *int64 `gorm:"column:icon_frame_master_id"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT a.id AS account_id, a.public_user_id, p.display_name,
		       p.trophy_master_id, p.trophy_master_id_2, p.trophy_master_id_3,
		       p.main_u_character_id, p.icon_master_id, p.icon_frame_master_id
		FROM circle_members m
		JOIN auth_accounts a ON a.id = m.user_id AND a.status = 0
		JOIN user_profiles p ON p.user_id = m.user_id
		WHERE m.circle_id = ? AND m.is_active
	`, circle.ID).Scan(&members).Error; err != nil {
		return nil, err
	}
	var characters []struct {
		UserID            int64 `gorm:"column:user_id"`
		CharacterMasterID int64 `gorm:"column:character_master_id"`
		Level             int32 `gorm:"column:level"`
		DisplayAwakening  bool  `gorm:"column:display_awakening_status"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT ci.user_id, ci.character_master_id, ci.level,
		       ci.display_awakening_status
		FROM character_instances ci
		JOIN circle_members m ON m.user_id = ci.user_id
		JOIN user_profiles p ON p.user_id = ci.user_id
		WHERE m.circle_id = ? AND m.is_active
		  AND ci.protocol_object_id = p.main_u_character_id
	`, circle.ID).Scan(&characters).Error; err != nil {
		return nil, err
	}
	charactersByUser := make(map[int64]struct {
		characterMasterID int64
		level             int32
		displayAwakening  bool
	}, len(characters))
	for _, character := range characters {
		charactersByUser[character.UserID] = struct {
			characterMasterID int64
			level             int32
			displayAwakening  bool
		}{
			characterMasterID: character.CharacterMasterID,
			level:             character.Level,
			displayAwakening:  character.DisplayAwakening,
		}
	}
	sort.Slice(members, func(i, j int) bool {
		pi, pj := points[members[i].AccountID], points[members[j].AccountID]
		if pi != pj {
			return pi > pj
		}
		return members[i].PublicUserID < members[j].PublicUserID
	})
	rawRanking := make([]*protocol.RawRanking, 0, len(members))
	profiles := make([]*protocol.SharedUserProfile, 0, len(members))
	for index, member := range members {
		mainCharacterMasterID := int64(0)
		mainCharacterLevel := int32(0)
		displayAwakening := false
		if character, exists := charactersByUser[member.AccountID]; exists {
			mainCharacterMasterID = character.characterMasterID
			mainCharacterLevel = character.level
			displayAwakening = character.displayAwakening
		} else if member.IconMasterID != nil {
			mainCharacterMasterID = *member.IconMasterID
		}
		iconFrameID := int64(190001)
		if member.IconFrameID != nil {
			iconFrameID = *member.IconFrameID
		}
		userId := strconv.FormatInt(member.PublicUserID, 10)
		rawRanking = append(rawRanking, &protocol.RawRanking{
			Rank:   int32(index + 1),
			Point:  int32(points[member.AccountID]),
			UserId: userId,
		})
		profiles = append(profiles, &protocol.SharedUserProfile{
			UserId:                          userId,
			UserName:                        member.DisplayName,
			TrophyMasterId1:                 cloneOptionalInt64(member.TrophyMasterID),
			TrophyMasterId2:                 cloneOptionalInt64(member.TrophyMasterID2),
			TrophyMasterId3:                 cloneOptionalInt64(member.TrophyMasterID3),
			MainMCharacterId:                mainCharacterMasterID,
			MainCharacterLevel:              mainCharacterLevel,
			CharacterDisplayAwakeningStatus: displayAwakening,
			IconFrameMasterId:               iconFrameID,
		})
	}
	return &protocol.RawRankingResult{
		RawRanking:   rawRanking,
		UserProfiles: profiles,
	}, nil
}

func cloneOptionalInt64(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func ptrOptionalInt64(value int64) *int64 {
	if value == 0 {
		return nil
	}
	return &value
}

func (c *Container) buildCircleMemberParameters(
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
func (c *Container) GetCircleMemberInfo(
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

func (c *Container) acceptedFriendAccountIDs(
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
	`, userID, FriendshipStatusAccepted, userID, userID,
		userID, userID, userID, userID).Scan(&ids).Error
	return ids, err
}

func (c *Container) acceptedFriendCount(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (int, error) {
	var count int64
	err := db.WithContext(ctx).Raw(`
		SELECT COUNT(*)
		FROM social_friendships f
		JOIN auth_accounts a
		  ON a.id = CASE WHEN f.lower_user_id = ? THEN f.higher_user_id ELSE f.lower_user_id END
		 AND a.status = 0
		WHERE f.status = ? AND (f.lower_user_id = ? OR f.higher_user_id = ?)
		  AND NOT EXISTS (
		      SELECT 1 FROM social_blocks b
		      WHERE (b.user_id = ? AND b.blocked_user_id = a.id)
		         OR (b.user_id = a.id AND b.blocked_user_id = ?)
		  )
	`, userID, FriendshipStatusAccepted, userID, userID, userID, userID).Scan(&count).Error
	return int(count), err
}

func (c *Container) isBlockedEitherWay(
	ctx context.Context,
	db *gorm.DB,
	firstID, secondID int64,
) (bool, error) {
	var count int64
	err := db.WithContext(ctx).Model(&socialBlockRecord{}).
		Where(
			"(user_id = ? AND blocked_user_id = ?) OR (user_id = ? AND blocked_user_id = ?)",
			firstID, secondID, secondID, firstID,
		).Count(&count).Error
	return count > 0, err
}

func (c *Container) findFriendship(
	ctx context.Context,
	db *gorm.DB,
	firstID, secondID int64,
) (*socialFriendshipRecord, error) {
	lowerID, higherID := circleIDPair(firstID, secondID)
	var friendship socialFriendshipRecord
	err := db.WithContext(ctx).
		Where("lower_user_id = ? AND higher_user_id = ?", lowerID, higherID).
		Take(&friendship).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &friendship, nil
}

// ListFriends returns accepted friends, sending requests, or blocked users based on status.
func (c *Container) ListFriends(
	ctx context.Context,
	userID int64,
	status int32,
) ([]*protocol.FriendResult, error) {
	switch status {
	case FriendshipStatusBlocked:
		return c.ListBlockedFriends(ctx, userID)
	case FriendshipStatusPending:
		result, err := c.GetSendingFriendRequests(ctx, userID)
		if err != nil {
			return nil, err
		}
		return result.Results, nil
	default:
		return c.listAcceptedFriends(ctx, userID)
	}
}

func (c *Container) listAcceptedFriends(
	ctx context.Context,
	userID int64,
) ([]*protocol.FriendResult, error) {
	ids, err := c.acceptedFriendAccountIDs(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	results := make([]*protocol.FriendResult, 0, len(ids))
	for _, targetID := range ids {
		result, err := c.buildFriendResultForViewer(ctx, c.DB, userID, targetID)
		if err != nil {
			return nil, err
		}
		if result != nil {
			results = append(results, result)
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].IsFavorite != results[j].IsFavorite {
			return results[i].IsFavorite
		}
		if !results[i].LastLoggedInAt.Equal(results[j].LastLoggedInAt) {
			return results[i].LastLoggedInAt.After(results[j].LastLoggedInAt)
		}
		return results[i].UserId < results[j].UserId
	})
	return results, nil
}

func (c *Container) ListBlockedFriends(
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

// ListReceivedFriendRequests returns incoming pending requests.
func (c *Container) ListReceivedFriendRequests(
	ctx context.Context,
	userID int64,
) ([]*protocol.FriendResult, error) {
	result, err := c.GetReceivedFriendRequests(ctx, userID)
	if err != nil {
		return nil, err
	}
	return result.Results, nil
}

func (c *Container) GetReceivedFriendRequests(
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

func (c *Container) GetSendingFriendRequests(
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

func (c *Container) findParticipant(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*model.AuthAccount, *model.UserProfile, error) {
	var account model.AuthAccount
	err := db.WithContext(ctx).Where("id = ? AND status = 0", userID).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var profile model.UserProfile
	err = db.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &account, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return &account, &profile, nil
}

// SendFriendRequest creates a pending request addressed by public user ID.
func (c *Container) SendFriendRequest(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (*protocol.FriendRequestResult, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return nil, err
	}
	var result *protocol.FriendRequestResult
	err = c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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

func (c *Container) CancelFriendRequest(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (bool, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return false, err
	}
	err = c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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

func (c *Container) DenyFriendRequest(
	ctx context.Context,
	userID int64,
	fromUserID string,
) (bool, error) {
	fromPublicID, err := parsePublicUserID(fromUserID)
	if err != nil {
		return false, err
	}
	err = c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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
func (c *Container) AcceptFriendRequest(
	ctx context.Context,
	userID int64,
	fromUserID string,
) (*protocol.FriendAcceptResult, error) {
	fromPublicID, err := parsePublicUserID(fromUserID)
	if err != nil {
		return nil, &DomainStateError{Reason: "invalid_from_user_id", StatusCode: 400}
	}
	var result *protocol.FriendAcceptResult
	err = c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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

func (c *Container) RemoveFriend(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (bool, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return false, err
	}
	err = c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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
		if relationship != nil && relationship.Status != FriendshipStatusAccepted {
			return &DomainStateError{Reason: "not_friend", StatusCode: 400}
		}
		if relationship == nil {
			return nil
		}
		if err := tx.WithContext(ctx).
			Where("lower_user_id = ? AND higher_user_id = ? AND status = ?",
				relationship.LowerUserID, relationship.HigherUserID, FriendshipStatusAccepted).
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

func (c *Container) SetFriendFavorite(
	ctx context.Context,
	userID int64,
	payload protocol.FriendFavoritePayload,
) (bool, error) {
	targetPublicID, err := parsePublicUserID(payload.TargetUserId)
	if err != nil {
		return false, err
	}
	err = c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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
		accepted := relationship != nil && relationship.Status == FriendshipStatusAccepted
		blocked, err := c.isBlockedEitherWay(ctx, tx, userID, target.ID)
		if err != nil {
			return err
		}
		if payload.SetFavorite {
			if blocked {
				return &DomainStateError{Reason: "blocked", StatusCode: 400}
			}
			if !accepted {
				return &DomainStateError{Reason: "not_friend", StatusCode: 400}
			}
			nowMs := c.Clock.NowUTC().UnixMilli()
			return tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
				Create(&socialFriendFavoriteRecord{
					UserID: userID, FriendUserID: target.ID,
					CreatedAt: nowMs, UpdatedAt: nowMs,
				}).Error
		}
		return tx.WithContext(ctx).
			Where("user_id = ? AND friend_user_id = ?", userID, target.ID).
			Delete(&socialFriendFavoriteRecord{}).Error
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

func (c *Container) BlockFriend(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (bool, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return false, err
	}
	err = c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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

func (c *Container) UnblockFriend(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (bool, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return false, err
	}
	err = c.withSerializableTx(ctx, func(tx *gorm.DB) error {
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

// SearchFriend searches by public user ID and reports the exact relationship state.
func (c *Container) SearchFriend(
	ctx context.Context,
	userID int64,
	targetUserID string,
) (*protocol.FriendSearchResult, error) {
	targetPublicID, err := parsePublicUserID(targetUserID)
	if err != nil {
		return nil, err
	}
	target, err := c.findActiveAccountByPublicID(ctx, c.DB, targetPublicID)
	if err != nil {
		return nil, err
	}
	if target == nil || target.ID == userID {
		return &protocol.FriendSearchResult{ResultStatus: protocol.FriendSearchResultStatus_None}, nil
	}
	relationship, err := c.findFriendship(ctx, c.DB, userID, target.ID)
	if err != nil {
		return nil, err
	}
	blocked, err := c.isBlockedEitherWay(ctx, c.DB, userID, target.ID)
	if err != nil {
		return nil, err
	}
	status := protocol.FriendSearchResultStatus_User
	if blocked {
		status = protocol.FriendSearchResultStatus_None
	} else if relationship != nil {
		switch relationship.Status {
		case FriendshipStatusAccepted:
			status = protocol.FriendSearchResultStatus_Friend
		case FriendshipStatusPending:
			if relationship.RequestedByUser == target.ID {
				status = protocol.FriendSearchResultStatus_ReceivedRequest
			} else {
				status = protocol.FriendSearchResultStatus_Request
			}
		}
	}
	projected, err := c.buildFriendResultForViewer(ctx, c.DB, userID, target.ID)
	if err != nil {
		return nil, err
	}
	if projected == nil {
		return &protocol.FriendSearchResult{ResultStatus: protocol.FriendSearchResultStatus_None}, nil
	}
	if status != protocol.FriendSearchResultStatus_Friend {
		projected.IsFavorite = false
	}
	return &protocol.FriendSearchResult{
		FriendResult: projected,
		ResultStatus: status,
	}, nil
}

// DeleteFriendship removes an accepted relationship by account ID for legacy callers.
func (c *Container) DeleteFriendship(
	ctx context.Context,
	userID, targetID int64,
) error {
	lowerID, higherID := circleIDPair(userID, targetID)
	return c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).
			Where("lower_user_id = ? AND higher_user_id = ?", lowerID, higherID).
			Delete(&socialFriendshipRecord{}).Error; err != nil {
			return err
		}
		return tx.WithContext(ctx).
			Where("(user_id = ? AND friend_user_id = ?) OR (user_id = ? AND friend_user_id = ?)",
				userID, targetID, targetID, userID).
			Delete(&socialFriendFavoriteRecord{}).Error
	})
}

// SetBlockedUser preserves the old account-ID-oriented wrapper.
func (c *Container) SetBlockedUser(
	ctx context.Context,
	userID int64,
	targetUserID string,
) error {
	_, err := c.BlockFriend(ctx, userID, targetUserID)
	return err
}

func (c *Container) searchCircleCandidates(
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

func (c *Container) SearchCircleFriends(
	ctx context.Context,
	userID int64,
) (*protocol.CircleSearchResult, error) {
	return c.searchCircleCandidates(ctx, userID, "", "friend")
}

func (c *Container) SearchCircleInviting(
	ctx context.Context,
	userID int64,
) (*protocol.CircleSearchResult, error) {
	return c.searchCircleCandidates(ctx, userID, "", "inviting")
}

func (c *Container) SearchCircleRequests(
	ctx context.Context,
	userID int64,
	circleID string,
) (*protocol.CircleSearchResult, error) {
	return c.searchCircleCandidates(ctx, userID, circleID, "request")
}

func (c *Container) RecommendCircleUsers(
	ctx context.Context,
	userID int64,
	circleID string,
) (*protocol.CircleSearchResult, error) {
	return c.searchCircleCandidates(ctx, userID, circleID, "recommend")
}

func (c *Container) SearchCircleUser(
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

func (c *Container) CheckFriendInvitation(
	ctx context.Context,
	userID int64,
	invitationCode string,
) (*protocol.FriendInvitationUserInfoResult, error) {
	empty := func(status protocol.InvitationCodeResultStatuses) *protocol.FriendInvitationUserInfoResult {
		return &protocol.FriendInvitationUserInfoResult{ResultStatus: status}
	}
	if strings.TrimSpace(invitationCode) == "" {
		return empty(protocol.InvitationCodeResultStatuses_InvalidInvitationCode), nil
	}
	var rows []struct {
		InviterID     int64  `gorm:"column:inviter_id"`
		AccountID     *int64 `gorm:"column:account_id"`
		AccountStatus *int32 `gorm:"column:account_status"`
		PublicUserID  *int64 `gorm:"column:public_user_id"`
		ProfileID     *int64 `gorm:"column:profile_id"`
		HashUserID    string `gorm:"column:hash_user_id"`
		DisplayName   string `gorm:"column:display_name"`
		PlayerRank    int32  `gorm:"column:player_rank"`
	}
	if err := c.DB.WithContext(ctx).Raw(`
		SELECT s.user_id AS inviter_id, a.id AS account_id, a.status AS account_status,
		       a.public_user_id, p.user_id AS profile_id, COALESCE(p.hash_user_id, '') AS hash_user_id,
		       COALESCE(p.display_name, '') AS display_name, COALESCE(p.player_rank, 0) AS player_rank
		FROM friend_invitation_states s
		LEFT JOIN auth_accounts a ON a.id = s.user_id
		LEFT JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.invitation_code = ?
		LIMIT 2
	`, invitationCode).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return empty(protocol.InvitationCodeResultStatuses_InvalidInvitationCode), nil
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("friend invitation code matched multiple owners")
	}
	row := rows[0]
	if row.InviterID == userID {
		return empty(protocol.InvitationCodeResultStatuses_OwnInvitationCode), nil
	}
	if row.AccountID == nil || row.AccountStatus == nil || *row.AccountStatus != 0 ||
		row.ProfileID == nil || row.PublicUserID == nil || *row.PublicUserID <= 0 ||
		row.HashUserID == "" {
		return empty(protocol.InvitationCodeResultStatuses_InviteUserNotFound), nil
	}
	return &protocol.FriendInvitationUserInfoResult{
		HashedUserId: row.HashUserID,
		Name:         row.DisplayName,
		PlayerRank:   int64(row.PlayerRank),
		ResultStatus: protocol.InvitationCodeResultStatuses_Success,
	}, nil
}

func (c *Container) buildInvitationObject(
	state friendInvitationStateRecord,
) *protocol.FriendInvitation {
	return &protocol.FriendInvitation{
		Id:             state.ProtocolObjectID,
		InvitationCode: state.InvitationCode,
		HasInputOtherInvitationCode: state.HasInputOtherInvitationCode ||
			(state.InvitedByUserID != nil && *state.InvitedByUserID > 0),
	}
}

// ensureFriendInvitationState provisions the per-account friend invitation row
// that C# creates during account initialization. Accounts registered without a
// prior /api/data/user snapshot may not have the row yet.
func (c *Container) ensureFriendInvitationState(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
) (*friendInvitationStateRecord, error) {
	var state friendInvitationStateRecord
	err := db.WithContext(ctx).Where("user_id = ?", userID).Take(&state).Error
	if err == nil {
		return &state, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var accountUUID string
	if err := db.WithContext(ctx).Raw(
		`SELECT account_uuid::text FROM auth_accounts WHERE id = ? AND status = 0`,
		userID,
	).Scan(&accountUUID).Error; err != nil {
		return nil, err
	}
	accountUUID = strings.ReplaceAll(strings.TrimSpace(accountUUID), "-", "")
	if accountUUID == "" {
		return nil, &DomainStateError{Reason: "invitation_state_missing", StatusCode: 500}
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	for attempt := 0; attempt < 8; attempt++ {
		seed := accountUUID
		if attempt > 0 {
			seed = fmt.Sprintf("%s-%d", accountUUID, attempt)
		}
		code := newUserInvitationCode(seed, 10)
		err := db.WithContext(ctx).Exec(
			`INSERT INTO friend_invitation_states (user_id, invitation_code, state_json, updated_at, revision)
			 VALUES (?, ?, '{}'::jsonb, ?, 1)
			 ON CONFLICT (user_id) DO NOTHING`,
			userID, code, nowMs,
		).Error
		if err != nil {
			continue
		}
		if err := db.WithContext(ctx).Where("user_id = ?", userID).Take(&state).Error; err != nil {
			return nil, err
		}
		return &state, nil
	}
	return nil, &DomainStateError{Reason: "invitation_state_missing", StatusCode: 500}
}

func (c *Container) buildFriendInvitationMissionObjects(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	state friendInvitationStateRecord,
	now time.Time,
) ([]*protocol.FriendInvitationMission, error) {
	progress, err := c.readFriendInvitationProgress(ctx, db, userID, state)
	if err != nil {
		return nil, err
	}
	receivedIDs, err := c.readInvitationReceivedStageIDs(ctx, db, userID, state.StateJSON)
	if err != nil {
		return nil, err
	}
	md := c.masterDatabase()
	if md == nil || md.FriendInvitationMissionMaster == nil {
		return []*protocol.FriendInvitationMission{}, nil
	}
	masters := append([]protocol.FriendInvitationMissionMaster(nil), md.FriendInvitationMissionMaster.All()...)
	sort.Slice(masters, func(i, j int) bool { return masters[i].Id < masters[j].Id })
	result := make([]*protocol.FriendInvitationMission, 0)
	for _, master := range masters {
		startAt := socialMasterJSTInstant(master.StartDate)
		endAt := socialMasterJSTInstant(master.EndDate)
		if master.Id <= 0 || master.StartDate.IsZero() || master.EndDate.IsZero() ||
			now.Before(startAt) || !now.Before(endAt) {
			continue
		}
		currentCount := resolveFriendInvitationCurrentCount(master.Id, progress)
		stages := append([]*protocol.FriendInvitationMissionStageMaster(nil), master.Stages...)
		sort.Slice(stages, func(i, j int) bool {
			if stages[i].MissionStageOrder != stages[j].MissionStageOrder {
				return stages[i].MissionStageOrder < stages[j].MissionStageOrder
			}
			return stages[i].Id < stages[j].Id
		})
		for _, stage := range stages {
			if stage == nil || stage.Id <= 0 {
				continue
			}
			_, received := receivedIDs[stage.Id]
			result = append(result, &protocol.FriendInvitationMission{
				Id:                                   stage.Id,
				FriendInvitationMissionMasterId:      master.Id,
				FriendInvitationMissionStageMasterId: stage.Id,
				CurrentCount:                         currentCount,
				IsCleared:                            currentCount >= stage.GoalCount && !received,
				IsRewardReceived:                     received,
			})
		}
	}
	return result, nil
}

type friendInvitationProgress struct {
	invitedCount           int32
	qualifiedInvitedCount  int32
	hasInputInvitationCode bool
	importedCounts         map[int64]int32
}

func (c *Container) readFriendInvitationProgress(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	state friendInvitationStateRecord,
) (friendInvitationProgress, error) {
	var ranks []int32
	if err := db.WithContext(ctx).Raw(`
		SELECT p.player_rank
		FROM friend_invitation_states s
		JOIN auth_accounts a ON a.id = s.user_id AND a.status = 0
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.invited_by_user_id = ?
	`, userID).Scan(&ranks).Error; err != nil {
		return friendInvitationProgress{}, err
	}
	qualified := int32(0)
	for _, rank := range ranks {
		if rank >= qualifiedInvitedPlayerRank {
			qualified++
		}
	}
	imported := make(map[int64]int32)
	var importedRows []struct {
		MissionMasterID int64 `gorm:"column:mission_master_id"`
		CurrentCount    int32 `gorm:"column:current_count"`
	}
	if err := db.WithContext(ctx).Raw(`
		SELECT mission_master_id, MAX(GREATEST(current_count, 0))::integer AS current_count
		FROM friend_invitation_mission_states
		WHERE user_id = ? AND mission_master_id > 0
		GROUP BY mission_master_id
	`, userID).Scan(&importedRows).Error; err != nil {
		return friendInvitationProgress{}, err
	}
	for _, row := range importedRows {
		imported[row.MissionMasterID] = row.CurrentCount
	}
	hasInput := state.HasInputOtherInvitationCode ||
		(state.InvitedByUserID != nil && *state.InvitedByUserID > 0)
	return friendInvitationProgress{
		invitedCount:           int32(len(ranks)),
		qualifiedInvitedCount:  qualified,
		hasInputInvitationCode: hasInput,
		importedCounts:         imported,
	}, nil
}

func resolveFriendInvitationCurrentCount(
	missionMasterID int64,
	progress friendInvitationProgress,
) int32 {
	imported := progress.importedCounts[missionMasterID]
	if missionMasterID == friendInvitationInputMission {
		local := int32(0)
		if progress.hasInputInvitationCode {
			local = 1
		}
		if local > imported {
			return local
		}
		return imported
	}
	local := progress.invitedCount
	if _, qualified := qualifiedInvitedMissionIDs[missionMasterID]; qualified {
		local = progress.qualifiedInvitedCount
	}
	if imported >= math.MaxInt32-local {
		return math.MaxInt32
	}
	return imported + local
}

func parseInvitationStateJSON(raw string) map[string]json.RawMessage {
	result := make(map[string]json.RawMessage)
	if strings.TrimSpace(raw) == "" {
		return result
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded == nil {
		return result
	}
	return decoded
}

func invitationReceivedStageIDsFromJSON(state map[string]json.RawMessage) map[int64]struct{} {
	result := make(map[int64]struct{})
	raw, exists := state["receivedStageIds"]
	if !exists {
		return result
	}
	var ids []int64
	if err := json.Unmarshal(raw, &ids); err != nil {
		return result
	}
	for _, id := range ids {
		if id > 0 {
			result[id] = struct{}{}
		}
	}
	return result
}

func (c *Container) readInvitationReceivedStageIDs(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	rawState string,
) (map[int64]struct{}, error) {
	result := invitationReceivedStageIDsFromJSON(parseInvitationStateJSON(rawState))
	var imported []int64
	if err := db.WithContext(ctx).Raw(`
		SELECT mission_stage_master_id
		FROM friend_invitation_mission_states
		WHERE user_id = ? AND is_reward_received AND mission_stage_master_id > 0
	`, userID).Scan(&imported).Error; err != nil {
		return nil, err
	}
	for _, id := range imported {
		result[id] = struct{}{}
	}
	return result, nil
}

func (c *Container) InputFriendInvitation(
	ctx context.Context,
	userID int64,
	invitationCode string,
) (*FriendInvitationMutationResult, error) {
	code := strings.TrimSpace(invitationCode)
	if code == "" {
		return nil, &DomainStateError{Reason: "invalid_invitation_code", StatusCode: 400}
	}
	if _, err := c.ensureFriendInvitationState(ctx, c.DB, userID); err != nil {
		return nil, err
	}
	nowTime := c.Clock.NowUTC()
	nowMs := nowTime.UnixMilli()
	var result *FriendInvitationMutationResult
	err := c.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var inviterIDs []int64
		err := tx.WithContext(ctx).Raw(`
			SELECT s.user_id
			FROM friend_invitation_states s
			JOIN auth_accounts a ON a.id = s.user_id AND a.status = 0
			JOIN user_profiles p ON p.user_id = s.user_id
			WHERE s.invitation_code = ?
		`, code).Scan(&inviterIDs).Error
		if err != nil {
			return err
		}
		if len(inviterIDs) > 1 {
			return fmt.Errorf("friend invitation code matched multiple owners")
		}
		if len(inviterIDs) == 0 || inviterIDs[0] <= 0 {
			return &DomainStateError{Reason: "invalid_invitation_code", StatusCode: 400}
		}
		inviterID := inviterIDs[0]
		if inviterID == userID {
			return &DomainStateError{Reason: "own_invitation_code", StatusCode: 400}
		}
		var state friendInvitationStateRecord
		err = tx.WithContext(ctx).Where("user_id = ?", userID).Take(&state).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return &DomainStateError{Reason: "invitation_state_missing", StatusCode: 500}
		}
		if err != nil {
			return err
		}
		if state.InvitedByUserID != nil && *state.InvitedByUserID > 0 {
			if *state.InvitedByUserID != inviterID {
				return &DomainStateError{Reason: "already_input_invitation_code", StatusCode: 409}
			}
			if !state.HasInputOtherInvitationCode {
				if err := tx.WithContext(ctx).Model(&friendInvitationStateRecord{}).
					Where("user_id = ?", userID).
					Updates(map[string]any{
						"has_input_other_invitation_code": true,
						"updated_at":                      nowMs,
						"revision":                        gorm.Expr("revision + 1"),
					}).Error; err != nil {
					return err
				}
				state.HasInputOtherInvitationCode = true
				state.UpdatedAt = nowMs
				state.Revision++
			}
		} else {
			if err := tx.WithContext(ctx).Model(&friendInvitationStateRecord{}).
				Where("user_id = ?", userID).
				Updates(map[string]any{
					"invited_by_user_id":              inviterID,
					"has_input_other_invitation_code": true,
					"accepted_at":                     nowMs,
					"updated_at":                      nowMs,
					"revision":                        gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			state.InvitedByUserID = socialPtrInt64(inviterID)
			state.HasInputOtherInvitationCode = true
			state.AcceptedAt = socialPtrInt64(nowMs)
			state.UpdatedAt = nowMs
			state.Revision++
		}
		missions, err := c.buildFriendInvitationMissionObjects(ctx, tx, userID, state, nowTime)
		if err != nil {
			return err
		}
		updates := make([]protocol.IDataObjectUnion, 0, len(missions)+1)
		updates = append(updates, protocol.IDataObjectUnion{Key: 179, Value: c.buildInvitationObject(state)})
		for _, mission := range missions {
			updates = append(updates, protocol.IDataObjectUnion{Key: 180, Value: mission})
		}
		result = &FriendInvitationMutationResult{
			Result:         &protocol.BooleanResult{IsSuccess: true},
			UpdatedObjects: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Container) UpdateFriendInvitations(
	ctx context.Context,
	userID int64,
) (*FriendInvitationMutationResult, error) {
	state, err := c.ensureFriendInvitationState(ctx, c.DB, userID)
	if err != nil {
		return nil, err
	}
	missions, err := c.buildFriendInvitationMissionObjects(
		ctx, c.DB, userID, *state, c.Clock.NowUTC(),
	)
	if err != nil {
		return nil, err
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(missions)+1)
	updates = append(updates, protocol.IDataObjectUnion{Key: 179, Value: c.buildInvitationObject(*state)})
	for _, mission := range missions {
		updates = append(updates, protocol.IDataObjectUnion{Key: 180, Value: mission})
	}
	return &FriendInvitationMutationResult{
		Result:         &protocol.BooleanResult{IsSuccess: true},
		UpdatedObjects: updates,
	}, nil
}

func isValidThingType(value protocol.ThingTypes) bool {
	switch value {
	case protocol.ThingTypes_Item,
		protocol.ThingTypes_Character,
		protocol.ThingTypes_Poster,
		protocol.ThingTypes_Accessory,
		protocol.ThingTypes_Costume,
		protocol.ThingTypes_Trophy,
		protocol.ThingTypes_Stamp,
		protocol.ThingTypes_Nameplate,
		protocol.ThingTypes_NameColor,
		protocol.ThingTypes_Bomb,
		protocol.ThingTypes_Note,
		protocol.ThingTypes_Coin,
		protocol.ThingTypes_Jewel,
		protocol.ThingTypes_Music,
		protocol.ThingTypes_Stamina,
		protocol.ThingTypes_Decoration,
		protocol.ThingTypes_AlbumTheme,
		protocol.ThingTypes_NameBaseColor,
		protocol.ThingTypes_IconFrame,
		protocol.ThingTypes_HomeSkin:
		return true
	default:
		return false
	}
}

func (c *Container) ReceiveFriendInvitationRewards(
	ctx context.Context,
	userID int64,
	missionMasterIDs []int64,
) ([]*protocol.ReceivedThing, []protocol.IDataObjectUnion, error) {
	if len(missionMasterIDs) == 0 || len(missionMasterIDs) > 64 {
		return nil, nil, &DomainStateError{Reason: "invalid_mission_master_ids", StatusCode: 400}
	}
	requestedIDs := make([]int64, 0, len(missionMasterIDs))
	seenRequested := map[int64]struct{}{}
	for _, id := range missionMasterIDs {
		if id <= 0 {
			return nil, nil, &DomainStateError{Reason: "invalid_mission_master_ids", StatusCode: 400}
		}
		if _, exists := seenRequested[id]; !exists {
			seenRequested[id] = struct{}{}
			requestedIDs = append(requestedIDs, id)
		}
	}
	nowTime := c.Clock.NowUTC()
	nowMs := nowTime.UnixMilli()
	md := c.masterDatabase()
	if md == nil || md.FriendInvitationMissionMaster == nil {
		return nil, nil, &DomainStateError{
			Reason: "invitation_mission_master_not_found", StatusCode: 404,
		}
	}
	received := make([]*protocol.ReceivedThing, 0)
	updates := make([]protocol.IDataObjectUnion, 0)
	err := c.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var state friendInvitationStateRecord
		err := tx.WithContext(ctx).Where("user_id = ?", userID).Take(&state).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return &DomainStateError{Reason: "invitation_state_missing", StatusCode: 500}
		}
		if err != nil {
			return err
		}
		progress, err := c.readFriendInvitationProgress(ctx, tx, userID, state)
		if err != nil {
			return err
		}
		stateDocument := parseInvitationStateJSON(state.StateJSON)
		receivedStageIDs := invitationReceivedStageIDsFromJSON(stateDocument)
		importedReceived, err := c.readInvitationReceivedStageIDs(ctx, tx, userID, state.StateJSON)
		if err != nil {
			return err
		}
		for id := range importedReceived {
			receivedStageIDs[id] = struct{}{}
		}
		claimedStages := 0
		type rewardRequest struct {
			thingType protocol.ThingTypes
			masterID  int64
			quantity  int64
		}
		rewards := make([]rewardRequest, 0)
		missionObjects := make([]*protocol.FriendInvitationMission, 0)
		for _, missionID := range requestedIDs {
			master, found := md.FriendInvitationMissionMaster.Find(missionID)
			if !found {
				return &DomainStateError{
					Reason: "invitation_mission_master_not_found", StatusCode: 404,
				}
			}
			startAt := socialMasterJSTInstant(master.StartDate)
			endAt := socialMasterJSTInstant(master.EndDate)
			if master.StartDate.IsZero() || master.EndDate.IsZero() ||
				nowTime.Before(startAt) || !nowTime.Before(endAt) {
				return &DomainStateError{
					Reason: "invitation_mission_not_active", StatusCode: 400,
				}
			}
			currentCount := resolveFriendInvitationCurrentCount(missionID, progress)
			stages := append([]*protocol.FriendInvitationMissionStageMaster(nil), master.Stages...)
			sort.Slice(stages, func(i, j int) bool {
				if stages[i].MissionStageOrder != stages[j].MissionStageOrder {
					return stages[i].MissionStageOrder < stages[j].MissionStageOrder
				}
				return stages[i].Id < stages[j].Id
			})
			for _, stage := range stages {
				if stage == nil || stage.Id <= 0 {
					continue
				}
				cleared := currentCount >= stage.GoalCount
				_, stageReceived := receivedStageIDs[stage.Id]
				if cleared && !stageReceived {
					if len(stage.Rewards) == 0 {
						return &DomainStateError{
							Reason: "invitation_mission_reward_missing", StatusCode: 500,
						}
					}
					for _, reward := range stage.Rewards {
						if reward == nil || !isValidThingType(reward.ThingType) ||
							reward.ThingId <= 0 || reward.ThingQuantity <= 0 {
							return &DomainStateError{
								Reason: "invalid_invitation_mission_reward", StatusCode: 500,
							}
						}
						rewards = append(rewards, rewardRequest{
							thingType: reward.ThingType,
							masterID:  reward.ThingId,
							quantity:  int64(reward.ThingQuantity),
						})
					}
					claimedStages++
					receivedStageIDs[stage.Id] = struct{}{}
					stageReceived = true
				}
				missionObjects = append(missionObjects, &protocol.FriendInvitationMission{
					Id:                                   stage.Id,
					FriendInvitationMissionMasterId:      missionID,
					FriendInvitationMissionStageMasterId: stage.Id,
					CurrentCount:                         currentCount,
					IsCleared:                            cleared && !stageReceived,
					IsRewardReceived:                     stageReceived,
				})
			}
		}
		if claimedStages == 0 {
			return &DomainStateError{
				Reason: "invitation_mission_reward_not_claimable", StatusCode: 409,
			}
		}
		requestedQuantity := int64(0)
		creditedQuantity := int64(0)
		granted := make([]*protocol.ReceivedThing, 0)
		rewardCurrencies := false
		itemIDs := make(map[int64]struct{})
		for _, reward := range rewards {
			requestedQuantity += reward.quantity
			grantMasterID := reward.masterID
			if reward.thingType == protocol.ThingTypes_Jewel ||
				reward.thingType == protocol.ThingTypes_Coin ||
				reward.thingType == protocol.ThingTypes_Stamina {
				grantMasterID = 0
				rewardCurrencies = true
			}
			if reward.thingType == protocol.ThingTypes_Item {
				itemIDs[reward.masterID] = struct{}{}
			}
			things, err := c.grantThing(
				ctx, tx, userID, md, reward.thingType,
				grantMasterID, reward.quantity, nowMs,
			)
			if err != nil {
				return err
			}
			granted = append(granted, things...)
			for _, thing := range things {
				creditedQuantity += int64(thing.Quantity)
			}
		}
		if creditedQuantity != requestedQuantity {
			return &DomainStateError{
				Reason: "invitation_mission_reward_not_fully_credited", StatusCode: 409,
			}
		}
		stageIDList := make([]int64, 0, len(receivedStageIDs))
		for id := range receivedStageIDs {
			stageIDList = append(stageIDList, id)
		}
		sort.Slice(stageIDList, func(i, j int) bool { return stageIDList[i] < stageIDList[j] })
		encoded, err := json.Marshal(stageIDList)
		if err != nil {
			return err
		}
		stateDocument["receivedStageIds"] = encoded
		stateJSON, err := json.Marshal(stateDocument)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&friendInvitationStateRecord{}).
			Where("user_id = ?", userID).
			Updates(map[string]any{
				"state_json": string(stateJSON),
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		received = groupReceivedThings(granted)
		if rewardCurrencies {
			currency, err := c.readCurrencyUpdate(ctx, tx, userID, true)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Key: 128, Value: currency})
		}
		itemIDList := make([]int64, 0, len(itemIDs))
		for itemID := range itemIDs {
			itemIDList = append(itemIDList, itemID)
		}
		sort.Slice(itemIDList, func(i, j int) bool { return itemIDList[i] < itemIDList[j] })
		for _, itemID := range itemIDList {
			var quantity int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT quantity FROM asset_item_stacks
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?
			`, userID, int32(protocol.ThingTypes_Item), itemID).Scan(&quantity).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Key: 27, Value: &protocol.Item{
				Id: itemID, ItemMasterId: itemID, Stock: int32(quantity),
			}})
		}
		for _, mission := range missionObjects {
			updates = append(updates, protocol.IDataObjectUnion{Key: 180, Value: mission})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return received, updates, nil
}

func groupReceivedThings(things []*protocol.ReceivedThing) []*protocol.ReceivedThing {
	type key struct {
		thingType protocol.ThingTypes
		masterID  int64
	}
	order := make([]key, 0)
	quantities := make(map[key]int64)
	for _, thing := range things {
		masterID := int64(0)
		if thing.Id != nil {
			masterID = *thing.Id
		}
		current := key{thingType: thing.Type, masterID: masterID}
		if _, exists := quantities[current]; !exists {
			order = append(order, current)
		}
		quantities[current] += int64(thing.Quantity)
	}
	result := make([]*protocol.ReceivedThing, 0, len(order))
	for _, current := range order {
		var id *int64
		if current.thingType != protocol.ThingTypes_Jewel &&
			current.thingType != protocol.ThingTypes_Coin &&
			current.thingType != protocol.ThingTypes_Stamina {
			value := current.masterID
			id = &value
		} else {
			value := int64(0)
			id = &value
		}
		result = append(result, &protocol.ReceivedThing{
			Type:     current.thingType,
			Id:       id,
			Quantity: int32(quantities[current]),
		})
	}
	return result
}

// CreatePhoto persists a photo metadata record and optionally writes image bytes to disk.
func (c *Container) CreatePhoto(
	ctx context.Context,
	userID int64,
	payload protocol.GeneratePhotoPayload,
) (*protocol.GeneratePhotoResult, error) {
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
func (c *Container) DeletePhotos(
	ctx context.Context,
	userID int64,
	photoIDs []int64,
) ([]int64, error) {
	if len(photoIDs) == 0 {
		return nil, &DomainStateError{Reason: "empty_photo_ids", StatusCode: 400}
	}
	if err := c.DB.WithContext(ctx).
		Where("user_id = ? AND id IN ?", userID, photoIDs).
		Delete(&model.Photo{}).Error; err != nil {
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
	path := c.photoDiskPath(clean, thumbnail)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return "", false
	}
	return path, true
}

func (c *Container) photoDiskPath(storageKey string, thumbnail bool) string {
	base := "data/photos"
	if thumbnail {
		return filepath.Join(base, "thumbnail", storageKey)
	}
	return filepath.Join(base, "original", storageKey)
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
