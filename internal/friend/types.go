package friend

import (
	"context"
	"crypto/sha256"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

const (
	// FriendshipStatusPending identifies a pending friendship request.
	FriendshipStatusPending int32 = 1
	// FriendshipStatusAccepted identifies an accepted friendship.
	FriendshipStatusAccepted int32 = 2
	// FriendshipStatusBlocked is retained for callers compiled against the old API.
	FriendshipStatusBlocked int32 = 3

	defaultFriendLimit           = 200
	maxFriendPublicIDLength      = 10
	friendInvitationInputMission = int64(100)
	qualifiedInvitedPlayerRank   = int32(30)
	currencyTypeJewel            = int32(1)
	currencyTypeCoin             = int32(2)
)

var qualifiedInvitedMissionIDs = map[int64]struct{}{
	180: {},
	190: {},
	200: {},
	210: {},
	220: {},
	230: {},
}

/////////////////// Hooks ///////////////////

// Hooks contains cross-domain callbacks used by friend services.
type Hooks struct {
	GrantThing func(ctx context.Context, tx *gorm.DB, userID int64, md *protocol.MasterDatabase, thingType protocol.ThingTypes, masterID, quantity, nowMs int64) ([]*protocol.ReceivedThing, error)
}

// Service implements friendship, request, block, and invitation operations.
type Service struct {
	*deps.Deps
	hooks Hooks
}

// NewService constructs a friend service with shared dependencies and hooks.
func NewService(d *deps.Deps, hooks Hooks) *Service {
	return &Service{Deps: d, hooks: hooks}
}

// DomainStateError reports a friend business-rule rejection with an HTTP status code.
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

// socialFriendshipRecord represents the social friendship record data structure.
type socialFriendshipRecord struct {
	LowerUserID     int64 `gorm:"column:lower_user_id;primaryKey"`
	HigherUserID    int64 `gorm:"column:higher_user_id;primaryKey"`
	Status          int32 `gorm:"column:status"`
	RequestedByUser int64 `gorm:"column:requested_by_user_id"`
	CreatedAt       int64 `gorm:"column:created_at"`
	UpdatedAt       int64 `gorm:"column:updated_at"`
}

// TableName returns the database table name.
func (socialFriendshipRecord) TableName() string { return "social_friendships" }

// socialBlockRecord represents the social block record data structure.
type socialBlockRecord struct {
	UserID        int64 `gorm:"column:user_id;primaryKey"`
	BlockedUserID int64 `gorm:"column:blocked_user_id;primaryKey"`
	CreatedAt     int64 `gorm:"column:created_at"`
}

// TableName returns the database table name.
func (socialBlockRecord) TableName() string { return "social_blocks" }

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

// friendInvitationStateRecord represents the friend invitation state record data structure.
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

// TableName returns the database table name.
func (friendInvitationStateRecord) TableName() string {
	return "friend_invitation_states"
}

// friendInvitationMissionStateRecord represents the friend invitation mission state record data structure.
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

// TableName returns the database table name.
func (friendInvitationMissionStateRecord) TableName() string {
	return "friend_invitation_mission_states"
}

/////////////////// Result Models ///////////////////

// FriendInvitationMutationResult bundles invitation payload updates.
type FriendInvitationMutationResult struct {
	Result         *protocol.BooleanResult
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

// socialPtrInt64 computes ptr int64.
func socialPtrInt64(value int64) *int64 {
	return &value
}

// newUserInvitationCode creates a new user invitation code.
func newUserInvitationCode(seed string, length int) string {
	if length <= 0 {
		return ""
	}
	digest := sha256.Sum256([]byte(seed))
	out := make([]byte, length)
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	for index := range out {
		out[index] = alphabet[int(digest[index%len(digest)])%len(alphabet)]
	}
	return string(out)
}
