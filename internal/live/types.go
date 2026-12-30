// Package live implements Lives vertical slices including start, finish, scoring, and rewards.

package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Domain Errors and Live Mode Constants ///////////////////

// Domain errors returned by LiveService.
var (
	ErrLiveInvalidArgument     = errors.New("invalid argument")
	ErrLiveNotFound            = errors.New("not found")
	ErrLiveConflict            = errors.New("conflict")
	ErrLiveInsufficientStamina = errors.New("insufficient stamina")
)

// InsufficientStaminaError carries stamina deficit metadata for fault responses.
type InsufficientStaminaError struct {
	Required    int32
	Current     int32
	UpdatedUser *protocol.User
}

// Error returns the human-readable stamina deficit message.
func (e *InsufficientStaminaError) Error() string {
	return fmt.Sprintf("Required stamina: %d; current stamina: %d.", e.Required, e.Current)
}

// Unwrap returns ErrLiveInsufficientStamina.
func (e *InsufficientStaminaError) Unwrap() error {
	return ErrLiveInsufficientStamina
}

// Live mode, session state, and scoring constants.
const (
	liveSessionStatusActive   int32 = 0
	liveSessionStatusFinished int32 = 1
	liveSessionStatusRetired  int32 = 2
	LiveModeNormal            int32 = 0
	LiveModeLesson            int32 = 1
	LiveModeGhost             int32 = 2
	LiveModeMultiLive         int32 = 3
	LiveModeConcert           int32 = 4
	LiveModeBonus             int32 = 5
	LiveModeTripleCast        int32 = 6
	LiveModeMusicCourse       int32 = 7
	LiveModeTrialParty        int32 = 8
	LiveModeTournament        int32 = 9
	LiveModeMultiRoom         int32 = 10
	liveSessionStateStarted         = 1
	liveSessionStateCompleted       = 2
	liveSessionStateRetired         = 3
	liveSessionStateExpired         = 4
	liveSessionLifetimeMs           = 60 * 60 * 1000
	maximumStoredStamina            = 3000
	lessonRankPointReward           = 1500
	playerRateBestCount             = 30
	customLiveMarkerBase            = -9_000_000_000
	csLiveModeNormal                = 1
	csLiveModeAudition              = 2
	csLiveModeLeague                = 3
	csLiveModeConcert               = 4
	csLiveModeBonus                 = 5
	csLiveModeGhost                 = 6
	csLiveModeTrialParty            = 7
	csLiveModeLesson                = 8
	csLiveModeMusicCourse           = 9
	csLiveModeTripleCast            = 10
	csLiveModeMultiLive             = 11
	csLiveModeMultiRoom             = 12
)

type liveSessionRow struct {
	ID             string `gorm:"column:id"`
	UserID         int64  `gorm:"column:user_id"`
	LiveMasterID   int64  `gorm:"column:live_master_id"`
	MusicMasterID  int64  `gorm:"column:music_master_id"`
	Difficulty     int32  `gorm:"column:difficulty"`
	PartyID        *int64 `gorm:"column:party_id"`
	LiveSettingID  int64  `gorm:"column:live_setting_master_id"`
	StaminaCost    int32  `gorm:"column:stamina_cost"`
	StaminaBefore  int32  `gorm:"column:stamina_before"`
	StaminaSettled bool   `gorm:"column:stamina_settled"`
	State          int32  `gorm:"column:state"`
	StartedAt      int64  `gorm:"column:started_at"`
	ExpiresAt      int64  `gorm:"column:expires_at"`
	ActiveLiveID   *int64 `gorm:"column:active_live_id"`
	Mode           int32  `gorm:"column:mode"`
	IsAutoPlay     bool   `gorm:"column:is_auto_play"`
	StartPayload   []byte `gorm:"column:start_payload"`
	RequestHash    []byte `gorm:"column:request_hash"`
	ResponseBlob   []byte `gorm:"column:response_blob"`
}

const liveSessionSelectColumns = `id, user_id, live_master_id, music_master_id, difficulty, party_id, live_setting_master_id,
	stamina_cost, stamina_before, stamina_settled, state, started_at, expires_at, active_live_id, mode, is_auto_play,
	start_payload, request_hash, response_blob`

type startPayloadMeta struct {
	SettingID      int64
	AutoPlay       bool
	StaminaRatio   int32
	UseStamina     bool
	StoryChallenge bool
	AuditionID     *int64
}

func parseStartPayloadMeta(raw []byte) startPayloadMeta {
	var meta startPayloadMeta
	if len(raw) == 0 {
		return meta
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return meta
	}
	toInt64 := func(v any) int64 {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int64:
			return n
		case string:
			vv, _ := strconv.ParseInt(n, 10, 64)
			return vv
		}
		return 0
	}
	for _, key := range []string{"LiveSettingMasterId", "liveSettingMasterId", "mLiveSettingId"} {
		if v, ok := m[key]; ok {
			meta.SettingID = toInt64(v)
			break
		}
	}
	for _, key := range []string{"IsAutoPlay", "isAutoPlay"} {
		if v, ok := m[key].(bool); ok {
			meta.AutoPlay = v
		}
	}
	for _, key := range []string{"UseStamina", "useStamina"} {
		if v, ok := m[key].(bool); ok {
			meta.UseStamina = v
		}
	}
	for _, key := range []string{"StaminaConsumptionRatio", "staminaConsumptionRatio"} {
		if v, ok := m[key]; ok {
			meta.StaminaRatio = int32(toInt64(v))
		}
	}
	for _, key := range []string{"IsStoryEventChallenge", "isStoryEventChallenge"} {
		if v, ok := m[key].(bool); ok {
			meta.StoryChallenge = v
		}
	}
	for _, key := range []string{"AuditionMasterId", "auditionMasterId"} {
		if v, ok := m[key]; ok && v != nil {
			if id := toInt64(v); id > 0 {
				meta.AuditionID = &id
			}
		}
	}
	return meta
}

func (s *Service) masterDB() *protocol.MasterDatabase {
	if s.Deps != nil && s.Deps.MasterData != nil {
		return s.Deps.MasterData.Current()
	}
	return nil
}

func (s *Service) resolveAccountID(ctx context.Context, db *gorm.DB, userID int64) (int64, error) {
	var accountID int64
	err := db.WithContext(ctx).Raw(`
		SELECT id FROM auth_accounts
		WHERE id = ? OR public_user_id = ?
		ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END
		LIMIT 1
	`, userID, userID, userID).Scan(&accountID).Error
	if err == nil && accountID > 0 {
		return accountID, nil
	}
	return userID, nil
}

func (s *Service) allocateProtocolID(tx *gorm.DB) int64 {
	var id int64
	if err := tx.Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&id).Error; err == nil && id > 0 {
		return id
	}
	return 1
}

func sortedStringKeys(m map[string]protocol.IDataObjectUnion) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func liveMaxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

/////////////////// Small Result and Unit Factories ///////////////////

// EmptyLiveUnit implements part of the photo vertical slice.
func EmptyLiveUnit(activeLiveID int64) *protocol.LiveUnit {
	return &protocol.LiveUnit{Actors: map[int32]*protocol.Actor{}, TimeEvents: map[int32]*protocol.TimingEvent{}, PossibleSenses: []*protocol.Sense{}, StartEffects: []*protocol.Effect{}, StarAct: &protocol.StarAct{EffectBranches: []*protocol.EffectBranch{}}, UActiveLiveId: activeLiveID}
}

// EmptyLiveTimeEvent implements part of the photo vertical slice.
func EmptyLiveTimeEvent() *protocol.LiveTimeEvent {
	return &protocol.LiveTimeEvent{Timings: []*protocol.SenseTimingEvent{}, CoolTimes: []*protocol.SenseCoolTime{}}
}

func ptrInt64(v int64) *int64 {
	return &v
}

// LiveRewardGrant describes a live reward thing to grant to an account.
type LiveRewardGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int32
}

type liveRewardGrant = LiveRewardGrant

const (
	currencyTypeJewel = int32(1)
	currencyTypeCoin  = int32(2)
)

// Service implements live gameplay, scoring, and reward settlement operations.
type Service struct {
	*deps.Deps
}

// LiveService is an alias for Service.
type LiveService = Service

// NewService constructs a live Service backed by shared dependencies.
func NewService(d *deps.Deps) *Service {
	return &Service{Deps: d}
}

// NewLiveService is an alias constructor for NewService.
func NewLiveService(d *deps.Deps) *Service {
	return NewService(d)
}

func (s *Service) withTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return dbpkg.WithTx(ctx, s.Deps.DB, fn)
}

func (s *Service) nowMs() int64 {
	if s != nil && s.Deps != nil {
		return s.Deps.NowMs()
	}
	return time.Now().UTC().UnixMilli()
}

func toProtocolUser(p *model.UserProfile, _ []model.AssetWallet) *protocol.User {
	circleID := ""
	if p.CircleID != nil {
		circleID = strconv.FormatInt(*p.CircleID, 10)
	}
	var circleRestrictEnd time.Time
	if p.CircleUsageRestrictionsEndAt != nil {
		circleRestrictEnd = core.JSTWireTimeFromMs(*p.CircleUsageRestrictionsEndAt)
	}
	var splashAt time.Time
	if p.SplashLastDisplayedAt != nil {
		splashAt = core.JSTWireTimeFromMs(*p.SplashLastDisplayedAt)
	}
	return &protocol.User{Id: p.UserID, PlayerRank: p.PlayerRank, CurrentRankPoint: int32(p.CurrentRankPoint), CurrentStamina: p.CurrentStamina, MaxStaminaRestoredAt: core.JSTWireTimeFromMs(p.MaxStaminaRestoredAt), PlayerRankLimit: p.PlayerRankLimit, StaminaRecoverTimesWithJewel: p.StaminaRecoverTimesWithJewel, CircleUsageRestrictionsEndTime: circleRestrictEnd, CircleId: circleID, GameStartAt: core.JSTWireTimeFromMs(p.GameStartAt), HashUserId: p.HashUserID, BanLevel: protocol.BanLevels(p.BanLevel), TutorialStatus: protocol.TutorialStatus(p.TutorialStatus), MonthlyPayment: int32(p.MonthlyPayment), SplashLastDisplayedAt: splashAt, IsCapedPlayerRank: p.IsCapedPlayerRank, RequireCapedPlayerRankAnnounce: p.RequireCapedPlayerRankAnnounce}
}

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
	return &protocol.UserProfile{Id: p.ProtocolObjectID, Name: p.DisplayName, Introduction: p.Comment, MainUCharacterId: p.MainUCharacterID, MNameplateId: p.NameplateMasterID, MNameColorId: nameColorID, MTrophyId1: p.TrophyMasterID, MTrophyId2: p.TrophyMasterID2, MTrophyId3: p.TrophyMasterID3, PlayerRate: p.PlayerRateExact, IsPublicPlayerRate: p.IsPublicPlayerRate, IsPublicAlbumMainPage: p.IsPublicAlbumMainPage, MainCharacterMasterId: mainCharMasterID, IconFrameMasterId: iconFrameMasterID}
}
