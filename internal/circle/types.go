package circle

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

const (
	maxCircleMembers             = 30
	maxCircleDeputies            = 4
	maxCircleIdentifierLength    = 128
	defaultCircleBannerPosterID  = int64(210010)
	defaultCircleMemberLimit     = 30
	circleInviteTTLMillis        = int64(7 * 24 * 60 * 60 * 1000)
	circleDailySupportPointLimit = int32(10000)
	maxFriendPublicIDLength      = 10
	currencyTypeJewel            = int32(1)
	currencyTypeCoin             = int32(2)
	friendshipStatusAccepted     = int32(2)
)

var circleCompanies = []protocol.Companies{
	protocol.Companies_Sirius,
	protocol.Companies_Eden,
	protocol.Companies_Gingaza,
	protocol.Companies_Denki,
}

/////////////////// Hooks ///////////////////

// Hooks contains cross-domain callbacks used by circle services and handlers.
type Hooks struct {
	GetCurrentUser         func(ctx context.Context, accountID int64) (*protocol.User, error)
	UpsertMissionProgress  func(ctx context.Context, db *gorm.DB, userID, masterID, value int64, setAtLeast, replaceValue bool, nowMs int64) error
	CollectTouchedMissions func(ctx context.Context, db *gorm.DB, userID int64, touched map[int64]bool, pendingCleared map[int64]int64, now time.Time) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error)
}

// Service implements circle, membership, support, theater, and ranking operations.
type Service struct {
	*deps.Deps
	hooks Hooks
}

// NewService constructs a circle service with shared dependencies and hooks.
func NewService(d *deps.Deps, hooks Hooks) *Service {
	return &Service{Deps: d, hooks: hooks}
}

// DomainStateError reports a circle business-rule rejection with an HTTP status code.
type DomainStateError struct {
	Reason     string
	StatusCode int
}

// Error returns the stable domain rejection reason.
func (e *DomainStateError) Error() string { return e.Reason }

// masterDatabase returns the database.
func (c *Service) masterDatabase() *protocol.MasterDatabase {
	if c == nil || c.Deps == nil || c.MasterData == nil {
		return nil
	}
	return c.MasterData.Current()
}

/////////////////// Database Records ///////////////////

// circleRecord represents the circle record data structure.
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

// TableName returns the database table name.
func (circleRecord) TableName() string { return "circles" }

// circleMemberRecord represents the circle member record data structure.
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

// TableName returns the database table name.
func (circleMemberRecord) TableName() string { return "circle_members" }

// circleBannerRecord represents the circle banner record data structure.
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

// TableName returns the database table name.
func (circleBannerRecord) TableName() string { return "circle_banners" }

// circleJoinRequestRecord represents the circle join request record data structure.
type circleJoinRequestRecord struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	CircleID    int64  `gorm:"column:circle_id"`
	UserID      int64  `gorm:"column:user_id"`
	Status      int32  `gorm:"column:status"`
	RequestedAt int64  `gorm:"column:requested_at"`
	ResolvedAt  *int64 `gorm:"column:resolved_at"`
}

// TableName returns the database table name.
func (circleJoinRequestRecord) TableName() string { return "circle_join_requests" }

// circleInvitationRecord represents the circle invitation record data structure.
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

// TableName returns the database table name.
func (circleInvitationRecord) TableName() string { return "circle_invitations" }

// circleSupportCompanyStateRecord represents the circle support company state record data structure.
type circleSupportCompanyStateRecord struct {
	CircleID          int64 `gorm:"column:circle_id;primaryKey"`
	CompanyMasterID   int32 `gorm:"column:company_master_id;primaryKey"`
	Level             int32 `gorm:"column:level"`
	LevelLimit        int32 `gorm:"column:level_limit"`
	Experience        int64 `gorm:"column:experience"`
	LimitCoinQuantity int64 `gorm:"column:limit_coin_quantity"`
	UpdatedAt         int64 `gorm:"column:updated_at"`
}

// TableName returns the database table name.
func (circleSupportCompanyStateRecord) TableName() string {
	return "circle_support_company_states"
}

// circleSupportCompanyLimitMaterialRecord represents the circle support company limit material record data structure.
type circleSupportCompanyLimitMaterialRecord struct {
	CircleID        int64 `gorm:"column:circle_id;primaryKey"`
	CompanyMasterID int32 `gorm:"column:company_master_id;primaryKey"`
	MaterialOrder   int32 `gorm:"column:material_order;primaryKey"`
	Quantity        int64 `gorm:"column:quantity"`
	UpdatedAt       int64 `gorm:"column:updated_at"`
}

// TableName returns the database table name.
func (circleSupportCompanyLimitMaterialRecord) TableName() string {
	return "circle_support_company_limit_materials"
}

// circleSupportDailyPointRecord represents the circle support daily point record data structure.
type circleSupportDailyPointRecord struct {
	CircleID     int64 `gorm:"column:circle_id;primaryKey"`
	UserID       int64 `gorm:"column:user_id;primaryKey"`
	DayStartedAt int64 `gorm:"column:day_started_at;primaryKey"`
	Points       int32 `gorm:"column:points"`
}

// TableName returns the database table name.
func (circleSupportDailyPointRecord) TableName() string {
	return "circle_support_daily_points"
}

// socialFriendFavoriteRecord represents the social friend favorite record data structure.
type socialFriendFavoriteRecord struct {
	UserID       int64 `gorm:"column:user_id;primaryKey"`
	FriendUserID int64 `gorm:"column:friend_user_id;primaryKey"`
	CreatedAt    int64 `gorm:"column:created_at"`
	UpdatedAt    int64 `gorm:"column:updated_at"`
}

// TableName returns the database table name.
func (socialFriendFavoriteRecord) TableName() string {
	return "social_friend_favorites"
}

/////////////////// View Models ///////////////////

// circleViewerContext represents the circle viewer context data structure.
type circleViewerContext struct {
	UserID           int64
	PublicUserID     int64
	PlayerRank       int32
	ProfileCircleID  *int64
	CurrentCircleID  *int64
	RestrictionEndAt *int64
}

// circleConditionCriteria represents the circle condition criteria data structure.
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

// circleRankingPeriod represents the circle ranking period data structure.
type circleRankingPeriod int

const (
	CircleRankingDaily circleRankingPeriod = iota
	CircleRankingWeekly
	CircleRankingMonthly
)

// CircleDonationSettlement bundles a donation response with protocol object updates.
type CircleDonationSettlement struct {
	Result         *protocol.DonateSupportCompanyResult
	UpdatedObjects []protocol.IDataObjectUnion
}

/////////////////// Shared Helpers ///////////////////

// circleIDPair circleIDPair implements the circle id pair helper.
func circleIDPair(firstID, secondID int64) (int64, int64) {
	if firstID < secondID {
		return firstID, secondID
	}
	return secondID, firstID
}

// normalizeCircleIdentifier normalizes circle identifier.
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

// parsePublicUserID parses public user id.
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

// socialOptionalInt64String computes optional int64 string.
func socialOptionalInt64String(value *int64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(*value, 10)
}

// socialUTF16Length computes utf16 length.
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

// valueOrInt64 returns or int64.
func valueOrInt64(value *int64, fallback int64) int64 {
	if value == nil {
		return fallback
	}
	return *value
}

// socialPtrInt64 computes ptr int64.
func socialPtrInt64(value int64) *int64 {
	return &value
}

// cloneOptionalInt64 clones optional int64.
func cloneOptionalInt64(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

// ptrOptionalInt64 returns a pointer to optional int64.
func ptrOptionalInt64(value int64) *int64 {
	if value == 0 {
		return nil
	}
	return &value
}

// jstDayStart jstDayStart implements the jst day start helper.
func jstDayStart(ms int64) int64 {
	instant := time.UnixMilli(ms).In(core.JST)
	return time.Date(
		instant.Year(), instant.Month(), instant.Day(), 0, 0, 0, 0, core.JST,
	).UnixMilli()
}
