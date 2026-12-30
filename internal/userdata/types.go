package userdata

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

const (
	// MaxStaminaRecoverTimesPerRequest caps stamina recovery count per request.
	MaxStaminaRecoverTimesPerRequest = 100
	staminaRecoveryJewelCostPerTime  = int64(50)
	staminaRecoveryAmountPerTime     = int32(100)
	currencyTypeJewel                = int32(1)
	currencyTypeCoin                 = int32(2)
)

/////////////////// Service, Hooks, and Errors ///////////////////

// Service implements user data snapshots, master data manifest, home, and new-user initialization.
type Service struct {
	d     *deps.Deps
	hooks Hooks
}

// Hooks injects cross-domain callbacks into userdata flows without import cycles.
type Hooks struct {
	// GetCurrentUser returns the protocol User for accountID.
	GetCurrentUser func(ctx context.Context, accountID int64) (*protocol.User, error)
	// ReconcileMissionProgress upserts absolute mission progress inside the active transaction.
	ReconcileMissionProgress func(
		ctx context.Context,
		db *gorm.DB,
		userID int64,
		progressMap map[int64]int64,
		nowMs int64,
	) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error)
	// ReconcileBeginnerMissions reconciles beginner panel & aggregate missions inside tx.
	ReconcileBeginnerMissions func(ctx context.Context, db *gorm.DB, userID, nowMs int64) error
}

// NewService constructs a userdata Service backed by shared dependencies and hooks.
func NewService(d *deps.Deps, hooks Hooks) *Service {
	return &Service{d: d, hooks: hooks}
}

// DomainError carries an HTTP status code and reason string for handler responses.
type DomainError struct {
	StatusCode int
	Reason     string
}

// Error returns the domain error reason.
func (e *DomainError) Error() string { return e.Reason }

func (s *Service) masterDatabase() *protocol.MasterDatabase {
	if s == nil || s.d == nil || s.d.MasterData == nil {
		return nil
	}
	return s.d.MasterData.Current()
}

func (s *Service) nowUTC() time.Time {
	if s != nil && s.d != nil {
		return s.d.Now()
	}
	return time.Now().UTC()
}

func (s *Service) getCurrentUser(ctx context.Context, accountID int64) (*protocol.User, error) {
	if s.hooks.GetCurrentUser == nil {
		return nil, &DomainError{StatusCode: 500, Reason: "get_current_user_unavailable"}
	}
	return s.hooks.GetCurrentUser(ctx, accountID)
}

func (s *Service) reconcileMissions(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	progress map[int64]int64,
	nowMs int64,
) error {
	if s.hooks.ReconcileMissionProgress == nil {
		return nil
	}
	_, _, err := s.hooks.ReconcileMissionProgress(ctx, tx, accountID, progress, nowMs)
	return err
}

/////////////////// Social and Invitation Helpers ///////////////////

func acceptedFriendCount(ctx context.Context, tx *gorm.DB, userID int64) (int, error) {
	var count int64
	err := tx.WithContext(ctx).Raw(`
		SELECT COUNT(*)
		FROM social_friendships f
		JOIN auth_accounts a
		  ON a.id = CASE WHEN f.lower_user_id = ? THEN f.higher_user_id ELSE f.lower_user_id END
		 AND a.status = 0
		WHERE f.status = 2 AND (f.lower_user_id = ? OR f.higher_user_id = ?)
		  AND NOT EXISTS (
		      SELECT 1 FROM social_blocks b
		      WHERE (b.user_id = ? AND b.blocked_user_id = a.id)
		         OR (b.user_id = a.id AND b.blocked_user_id = ?)
		  )
	`, userID, userID, userID, userID, userID).Scan(&count).Error
	return int(count), err
}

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

type friendInvitationProgress struct {
	invitedCount           int32
	qualifiedInvitedCount  int32
	hasInputInvitationCode bool
	importedCounts         map[int64]int32
}

func (s *Service) buildFriendInvitationMissionObjects(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	state friendInvitationStateRecord,
	now time.Time,
) ([]*protocol.FriendInvitationMission, error) {
	progress, err := readFriendInvitationProgress(ctx, db, userID, state)
	if err != nil {
		return nil, err
	}
	receivedIDs, err := readInvitationReceivedStageIDs(ctx, db, userID, state.StateJSON)
	if err != nil {
		return nil, err
	}
	md := s.masterDatabase()
	if md == nil || md.FriendInvitationMissionMaster == nil {
		return []*protocol.FriendInvitationMission{}, nil
	}
	masters := append([]protocol.FriendInvitationMissionMaster(nil), md.FriendInvitationMissionMaster.All()...)
	sort.Slice(masters, func(i, j int) bool { return masters[i].Id < masters[j].Id })
	result := make([]*protocol.FriendInvitationMission, 0)
	for _, master := range masters {
		startAt := core.MasterJSTInstant(master.StartDate)
		endAt := core.MasterJSTInstant(master.EndDate)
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

func readFriendInvitationProgress(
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
		if rank >= 30 {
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

func resolveFriendInvitationCurrentCount(missionMasterID int64, progress friendInvitationProgress) int32 {
	imported := progress.importedCounts[missionMasterID]
	if missionMasterID == 100 {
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
	switch missionMasterID {
	case 180, 190, 200, 210, 220, 230:
		local = progress.qualifiedInvitedCount
	}
	if imported >= math.MaxInt32-local {
		return math.MaxInt32
	}
	return imported + local
}

func readInvitationReceivedStageIDs(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	rawState string,
) (map[int64]struct{}, error) {
	result := map[int64]struct{}{}
	if strings.TrimSpace(rawState) != "" {
		var decoded map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rawState), &decoded); err == nil {
			var ids []int64
			if raw, ok := decoded["receivedStageIds"]; ok && json.Unmarshal(raw, &ids) == nil {
				for _, id := range ids {
					if id > 0 {
						result[id] = struct{}{}
					}
				}
			}
		}
	}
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

/////////////////// Shared Value and Encoding Helpers ///////////////////

func toProtocolUserProfile(p *model.UserProfile) *protocol.UserProfile {
	var nameColorID int64
	if p.NameColorMasterID != nil {
		nameColorID = *p.NameColorMasterID
	}
	var mainCharMasterID int64
	if p.FavoriteCharacterMasterID != nil {
		mainCharMasterID = *p.FavoriteCharacterMasterID
	}
	var iconFrameMasterID int64
	if p.IconFrameMasterID != nil {
		iconFrameMasterID = *p.IconFrameMasterID
	}
	return &protocol.UserProfile{
		Id:                    p.ProtocolObjectID,
		Name:                  p.DisplayName,
		Introduction:          p.Comment,
		MainUCharacterId:      p.MainUCharacterID,
		MNameplateId:          p.NameplateMasterID,
		MNameColorId:          nameColorID,
		MTrophyId1:            p.TrophyMasterID,
		MTrophyId2:            p.TrophyMasterID2,
		MTrophyId3:            p.TrophyMasterID3,
		PlayerRate:            p.PlayerRateExact,
		IsPublicPlayerRate:    p.IsPublicPlayerRate,
		IsPublicAlbumMainPage: p.IsPublicAlbumMainPage,
		MainCharacterMasterId: mainCharMasterID,
		IconFrameMasterId:     iconFrameMasterID,
	}
}

func dataObjectUnion(key int32, value any) protocol.IDataObjectUnion {
	return protocol.IDataObjectUnion{Key: key, Value: value}
}

func decodeInt64MessagePack(value []byte) []int64 {
	if len(value) == 0 {
		return []int64{}
	}
	var decoded []int64
	if err := msgpack.Unmarshal(value, &decoded); err != nil || decoded == nil {
		return []int64{}
	}
	return decoded
}

func maxJSONArrayInt32(value string) int32 {
	var values []int32
	if err := json.Unmarshal([]byte(value), &values); err != nil || len(values) == 0 {
		return 0
	}
	maximum := values[0]
	for _, candidate := range values[1:] {
		if candidate > maximum {
			maximum = candidate
		}
	}
	return maximum
}

func unixMilliTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func unixMilliTimeValue(ms *int64) time.Time {
	if ms == nil {
		return time.Time{}
	}
	return unixMilliTime(*ms)
}

func unixMilliTimePtr(ms *int64) *time.Time {
	if ms == nil || *ms <= 0 {
		return nil
	}
	value := unixMilliTime(*ms)
	return &value
}

func valueOr(value *int64, fallback int64) int64 {
	if value == nil {
		return fallback
	}
	return *value
}

func maxInt32Value(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

// ToProtocolUser maps a user profile row to its protocol User representation.
func ToProtocolUser(p *model.UserProfile, _ []model.AssetWallet) *protocol.User {
	circleID := ""
	if p.CircleID != nil {
		circleID = strconv.FormatInt(*p.CircleID, 10)
	}
	var circleRestrictEnd time.Time
	if p.CircleUsageRestrictionsEndAt != nil {
		circleRestrictEnd = accountJSTWireTime(*p.CircleUsageRestrictionsEndAt)
	}
	var splashAt time.Time
	if p.SplashLastDisplayedAt != nil {
		splashAt = accountJSTWireTime(*p.SplashLastDisplayedAt)
	}
	return &protocol.User{
		Id:                             p.UserID,
		PlayerRank:                     p.PlayerRank,
		CurrentRankPoint:               int32(p.CurrentRankPoint),
		CurrentStamina:                 p.CurrentStamina,
		MaxStaminaRestoredAt:           accountJSTWireTime(p.MaxStaminaRestoredAt),
		PlayerRankLimit:                p.PlayerRankLimit,
		StaminaRecoverTimesWithJewel:   p.StaminaRecoverTimesWithJewel,
		CircleUsageRestrictionsEndTime: circleRestrictEnd,
		CircleId:                       circleID,
		GameStartAt:                    accountJSTWireTime(p.GameStartAt),
		HashUserId:                     p.HashUserID,
		BanLevel:                       protocol.BanLevels(p.BanLevel),
		TutorialStatus:                 protocol.TutorialStatus(p.TutorialStatus),
		MonthlyPayment:                 int32(p.MonthlyPayment),
		SplashLastDisplayedAt:          splashAt,
		IsCapedPlayerRank:              p.IsCapedPlayerRank,
		RequireCapedPlayerRankAnnounce: p.RequireCapedPlayerRankAnnounce,
	}
}

func accountJSTWireTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	jst := time.UnixMilli(ms).In(core.JST)
	return time.Date(jst.Year(), jst.Month(), jst.Day(), jst.Hour(), jst.Minute(), jst.Second(), jst.Nanosecond(), time.UTC)
}
