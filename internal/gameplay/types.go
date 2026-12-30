// Package gameplay implements Auditions, Leagues, TripleCast, and MultiRooms HTTP routes and domain services.
package gameplay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/xerr"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Domain Errors ///////////////////

var (
	// ErrGameplayInvalidArgument indicates an invalid gameplay request argument.
	ErrGameplayInvalidArgument = xerr.BadRequest("GAMEPLAY_INVALID_ARGUMENT", "invalid gameplay argument")
	// ErrGameplayNotFound indicates a missing gameplay resource.
	ErrGameplayNotFound = xerr.NotFound("GAMEPLAY_NOT_FOUND", "gameplay resource not found")
	// ErrGameplayConflict indicates a conflicting gameplay state transition.
	ErrGameplayConflict = xerr.Conflict("GAMEPLAY_CONFLICT", "gameplay conflict")
)

/////////////////// Gameplay Service and Hooks ///////////////////

// LiveRewardGrant is a single non-rank-limit reward passed to the live reward hook.
type LiveRewardGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int32
}

// Hooks holds callbacks into external domains (e.g. LiveService) to avoid circular imports.
type Hooks struct {
	// GrantLiveRewards grants regular live reward items/currencies inside tx and reports whether the user profile changed.
	GrantLiveRewards func(tx *gorm.DB, accountID int64, grants []LiveRewardGrant, md *protocol.MasterDatabase, now int64) ([]protocol.IDataObjectUnion, bool, error)
}

// GameplayHTTPError carries an HTTP status code and machine-readable reason.
type GameplayHTTPError struct {
	Status int
	Reason string
}

// Error returns the error reason string.
func (e *GameplayHTTPError) Error() string {
	if e == nil {
		return ""
	}
	return e.Reason
}

func gameplayError(status int, reason string) error {
	return &GameplayHTTPError{Status: status, Reason: reason}
}

// GameplayErrorStatus maps a gameplay error to its HTTP status code.
func GameplayErrorStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	var httpErr *GameplayHTTPError
	if errors.As(err, &httpErr) && httpErr.Status > 0 {
		return httpErr.Status
	}
	switch {
	case errors.Is(err, ErrGameplayInvalidArgument):
		return http.StatusBadRequest
	case errors.Is(err, ErrGameplayNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrGameplayConflict):
		return http.StatusConflict
	default:
		return xerr.StatusCodeOf(err, http.StatusInternalServerError)
	}
}

// GameplayModesService implements Auditions, Leagues, TripleCast, and MultiRooms domain logic.
type GameplayModesService struct {
	d     *deps.Deps
	hooks Hooks
}

// NewGameplayModesService constructs a GameplayModesService backed by d and hooks.
func NewGameplayModesService(d *deps.Deps, hooks Hooks) *GameplayModesService {
	return &GameplayModesService{d: d, hooks: hooks}
}

func (s *GameplayModesService) nowTime() time.Time {
	if s != nil && s.d != nil {
		return s.d.Now()
	}
	return time.Now().UTC()
}

func (s *GameplayModesService) nowMs() int64 {
	return s.nowTime().UnixMilli()
}

func (s *GameplayModesService) masterDB() *protocol.MasterDatabase {
	if s == nil || s.d == nil || s.d.MasterData == nil {
		return nil
	}
	return s.d.MasterData.Current()
}

func (s *GameplayModesService) withSerializableTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return db.WithSerializableTx(ctx, s.d.DB, fn)
}

func gameplayMasterJstInstant(value time.Time) time.Time {
	if value.IsZero() {
		return time.Time{}
	}
	value = value.UTC()
	return time.Date(
		value.Year(), value.Month(), value.Day(), value.Hour(), value.Minute(), value.Second(), value.Nanosecond(),
		core.JST,
	).UTC()
}

func gameplayJstWireFromMs(ms int64) time.Time {
	jst := time.UnixMilli(ms).In(core.JST)
	return time.Date(
		jst.Year(), jst.Month(), jst.Day(), jst.Hour(), jst.Minute(), jst.Second(), jst.Nanosecond(),
		time.UTC,
	)
}

func gameplayNormalizeClientDate(value time.Time) time.Time {
	if value.IsZero() {
		return time.Time{}
	}
	return time.Date(
		value.Year(), value.Month(), value.Day(), value.Hour(), value.Minute(), value.Second(), value.Nanosecond(),
		core.JST,
	).UTC()
}

func gameplayTimeFromMs(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}

func gameplayOptionalTime(ms *int64) *time.Time {
	if ms == nil {
		return nil
	}
	value := gameplayTimeFromMs(*ms)
	return &value
}

func gameplayNowPtr(value int64) *int64 {
	return &value
}

func gameplayInt32Ptr(value int32) *int32 {
	return &value
}

func gameplayNullableInt64(enabled bool, value int64) *int64 {
	if !enabled {
		return nil
	}
	return &value
}

type gameplayReward struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int32
}

func gameplayReceivedThings(rewards []gameplayReward) []*protocol.ReceivedThing {
	out := make([]*protocol.ReceivedThing, 0, len(rewards))
	for _, reward := range rewards {
		out = append(out, &protocol.ReceivedThing{
			Type:      reward.Type,
			Id:        gameplayInt64Ptr(reward.MasterID),
			Quantity:  reward.Quantity,
			SentInbox: false,
		})
	}
	return out
}

func gameplayMergeRewards(rewards []gameplayReward) []gameplayReward {
	type rewardKey struct {
		Type     protocol.ThingTypes
		MasterID int64
	}
	merged := make(map[rewardKey]int64)
	for _, reward := range rewards {
		if reward.Quantity <= 0 {
			continue
		}
		merged[rewardKey{Type: reward.Type, MasterID: reward.MasterID}] += int64(reward.Quantity)
	}
	keys := make([]rewardKey, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Type != keys[j].Type {
			return keys[i].Type < keys[j].Type
		}
		return keys[i].MasterID < keys[j].MasterID
	})
	out := make([]gameplayReward, 0, len(keys))
	for _, key := range keys {
		out = append(out, gameplayReward{
			Type:     key.Type,
			MasterID: key.MasterID,
			Quantity: int32(merged[key]),
		})
	}
	return out
}

func (s *GameplayModesService) userUpdate(ctx context.Context, tx *gorm.DB, accountID int64) (protocol.IDataObjectUnion, error) {
	var profile model.UserProfile
	if err := tx.WithContext(ctx).Where("user_id = ?", accountID).First(&profile).Error; err != nil {
		return protocol.IDataObjectUnion{}, err
	}
	var wallets []model.AssetWallet
	if err := tx.WithContext(ctx).Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
		return protocol.IDataObjectUnion{}, err
	}
	return protocol.IDataObjectUnion{Value: toProtocolUser(&profile, wallets)}, nil
}

func (s *GameplayModesService) grantRewards(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	rewards []gameplayReward,
	now int64,
	rankLimitMaximum int32,
) ([]protocol.IDataObjectUnion, []*protocol.ReceivedThing, error) {
	merged := gameplayMergeRewards(rewards)
	updates := make([]protocol.IDataObjectUnion, 0, len(merged)+2)
	regular := make([]LiveRewardGrant, 0, len(merged))
	var rankLimitItem int32
	for _, reward := range merged {
		if reward.Type == protocol.ThingTypes_Item && reward.MasterID == 610001 {
			rankLimitItem += reward.Quantity
			continue
		}
		regular = append(regular, LiveRewardGrant{
			Type:     reward.Type,
			MasterID: reward.MasterID,
			Quantity: reward.Quantity,
		})
	}
	profileChanged := false
	if len(regular) > 0 && s.hooks.GrantLiveRewards != nil {
		liveUpdates, changed, err := s.hooks.GrantLiveRewards(
			tx, accountID, regular, s.masterDB(), now,
		)
		if err != nil {
			return nil, nil, err
		}
		updates = append(updates, liveUpdates...)
		profileChanged = profileChanged || changed
	}
	if rankLimitItem > 0 {
		maximum := rankLimitMaximum
		if maximum <= 0 {
			maximum = int32(50 + len(gameplayReleasedAuditions(
				s.masterDB(), gameplayTimeFromMs(now),
			)))
		}
		var currentRankLimit int32
		if err := tx.WithContext(ctx).Raw(`
			SELECT player_rank_limit FROM user_profiles WHERE user_id = ?
		`, accountID).Scan(&currentRankLimit).Error; err != nil {
			return nil, nil, err
		}
		nextRankLimit := currentRankLimit + rankLimitItem
		if nextRankLimit > maximum {
			nextRankLimit = maximum
		}
		if nextRankLimit > currentRankLimit {
			result := tx.WithContext(ctx).Exec(`
				UPDATE user_profiles
				SET player_rank_limit = ?,
					is_caped_player_rank = false,
					require_caped_player_rank_announce = false,
					updated_at = ?,
					revision = revision + 1
				WHERE user_id = ?
			`, nextRankLimit, now, accountID)
			if result.Error != nil {
				return nil, nil, result.Error
			}
			if result.RowsAffected > 0 {
				profileChanged = true
			}
		}
	}
	if profileChanged {
		update, err := s.userUpdate(ctx, tx, accountID)
		if err != nil {
			return nil, nil, err
		}
		updates = append(updates, update)
	}
	return updates, gameplayReceivedThings(merged), nil
}

/////////////////// Shared User and Time Helpers ///////////////////

// toProtocolUser converts a DB UserProfile into its protocol representation.
func toProtocolUser(p *model.UserProfile, _ []model.AssetWallet) *protocol.User {
	circleID := ""
	if p.CircleID != nil {
		circleID = fmt.Sprintf("%d", *p.CircleID)
	}
	var circleRestrictEnd time.Time
	if p.CircleUsageRestrictionsEndAt != nil {
		circleRestrictEnd = core.JSTWireTimeFromMs(*p.CircleUsageRestrictionsEndAt)
	}
	var splashAt time.Time
	if p.SplashLastDisplayedAt != nil {
		splashAt = core.JSTWireTimeFromMs(*p.SplashLastDisplayedAt)
	}
	return &protocol.User{
		Id:                             p.UserID,
		PlayerRank:                     p.PlayerRank,
		CurrentRankPoint:               int32(p.CurrentRankPoint),
		CurrentStamina:                 p.CurrentStamina,
		MaxStaminaRestoredAt:           core.JSTWireTimeFromMs(p.MaxStaminaRestoredAt),
		PaidJewel:                      0,
		FreeJewel:                      0,
		Coin:                           0,
		PlayerRankLimit:                p.PlayerRankLimit,
		StaminaRecoverTimesWithJewel:   p.StaminaRecoverTimesWithJewel,
		CircleUsageRestrictionsEndTime: circleRestrictEnd,
		CircleId:                       circleID,
		GameStartAt:                    core.JSTWireTimeFromMs(p.GameStartAt),
		HashUserId:                     p.HashUserID,
		BanLevel:                       protocol.BanLevels(p.BanLevel),
		TutorialStatus:                 protocol.TutorialStatus(p.TutorialStatus),
		MonthlyPayment:                 int32(p.MonthlyPayment),
		SplashLastDisplayedAt:          splashAt,
		IsCapedPlayerRank:              p.IsCapedPlayerRank,
		RequireCapedPlayerRankAnnounce: p.RequireCapedPlayerRankAnnounce,
	}
}

// gameplayInt64Ptr returns a pointer to value.
func gameplayInt64Ptr(value int64) *int64 { return &value }

/////////////////// Empty Wire Payloads ///////////////////

const friendshipStatusAccepted int32 = 2

// emptyAuditionClearedInfo returns an empty audition clear info payload.
func emptyAuditionClearedInfo() *protocol.AuditionClearedInformationResult {
	return &protocol.AuditionClearedInformationResult{
		PartiesPhases: []*protocol.AuditionClearedInformationParties{},
	}
}

// emptyAuditionParty returns an empty audition clear party payload.
func emptyAuditionParty() *protocol.AuditionClearParty {
	return &protocol.AuditionClearParty{
		Slots:      []*protocol.AuditionClearPartySlot{},
		UserName:   "",
		PlayerRank: "",
	}
}

// emptyLeagueReceiveResults returns an empty league receive results payload.
func emptyLeagueReceiveResults() *protocol.LeagueReceiveResults {
	return &protocol.LeagueReceiveResults{
		ClassRewardReceivedThings:        []*protocol.ReceivedThing{},
		ClassRewardType:                  protocol.LeagueClassChangeTypes_None,
		FirstAchieveReceivedThings:       []*protocol.ReceivedThing{},
		GroupRankReceivedThings:          []*protocol.ReceivedThing{},
		IsFirstTimeEnrolledClass:         false,
		AllClassGlobalRankReceivedThings: []*protocol.ReceivedThing{},
	}
}
