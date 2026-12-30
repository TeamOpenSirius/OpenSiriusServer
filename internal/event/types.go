// Package event implements the Events, NoneStoryEvents, Missions, Episodes,
// and Comics vertical slices.
package event

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/xerr"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Domain Errors and Results ///////////////////

// Domain sentinel errors for Events, Missions, Episodes, and Comics.
var (
	ErrEventMissionInvalid     = errors.New("invalid request")
	ErrEventMissionNotFound    = errors.New("master data not found")
	ErrEventMissionDenied      = errors.New("access denied")
	ErrEventMissionConflict    = errors.New("state conflict")
	ErrEventMissionNotEligible = errors.New("reward not eligible")
)

// EventMissionStatusError carries an HTTP status code with a domain error.
type EventMissionStatusError struct {
	StatusCode int
	Reason     string
	Err        error
}

// Error returns the domain rejection reason.
func (e *EventMissionStatusError) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "domain error"
}

// Unwrap returns the sentinel error associated with the rejection.
func (e *EventMissionStatusError) Unwrap() error { return e.Err }

func emError(status int, reason string, sentinel error) error {
	return &EventMissionStatusError{StatusCode: status, Reason: reason, Err: sentinel}
}

// EventMissionStatusCode extracts the HTTP status code for a service error.
func EventMissionStatusCode(err error) int {
	var se *EventMissionStatusError
	if errors.As(err, &se) && se.StatusCode > 0 {
		return se.StatusCode
	}
	var xerrStatus *xerr.StatusError
	if errors.As(err, &xerrStatus) {
		return xerrStatus.HTTPStatus()
	}
	switch {
	case errors.Is(err, ErrEventMissionInvalid), errors.Is(err, ErrEventMissionNotEligible):
		return 400
	case errors.Is(err, ErrEventMissionNotFound):
		return 404
	case errors.Is(err, ErrEventMissionDenied):
		return 403
	case errors.Is(err, ErrEventMissionConflict):
		return 409
	default:
		return 500
	}
}

// EventMissionResult bundles a protocol payload with data-object updates and notification effects.
type EventMissionResult[T any] struct {
	Payload T
	Updates []protocol.IDataObjectUnion
	Deletes []*protocol.DeletedDataObject
	Effects []protocol.INotificationObjectUnion
}

func newEMResult[T any](payload T) *EventMissionResult[T] {
	return &EventMissionResult[T]{
		Payload: payload,
		Updates: make([]protocol.IDataObjectUnion, 0),
		Deletes: make([]*protocol.DeletedDataObject, 0),
		Effects: make([]protocol.INotificationObjectUnion, 0),
	}
}

/////////////////// Service Configuration ///////////////////

const (
	emCurrencyJewel = 1
	emCurrencyCoin  = 2

	emEventTypeStory       = int32(protocol.EventTypes_StoryEvent)
	emEventTypeCharacterPt = int32(protocol.EventTypes_CharacterBasePoint)
	emEventTypeCircle      = int32(protocol.EventTypes_CircleEvent)
	emEventTypeCamp        = 26
	emEventTypeTotalPoint  = 27
	emEventTypeNoneStory   = 29
	emEventTypeDugongRun   = int32(protocol.EventTypes_DugongRun)

	emRewardTotalPoint    = 1
	emRewardCirclePoint   = 2
	emRewardDugong        = 3
	emRewardStoryCircle   = 4
	emProgressSelectedCh  = 1
	emProgressCircleFresh = 3
	emProgressBuffLevel   = 4
	emFirstReadJewel      = 30
	emStatusCleared       = 2
)

// Hooks injects cross-domain operations without introducing package import cycles.
type Hooks struct {
	// ReadActivePhotoAssignments returns active album photo IDs mapped to their
	// lowest page index for the account's current preset.
	ReadActivePhotoAssignments func(
		ctx context.Context,
		db *gorm.DB,
		accountID int64,
	) (map[int64]int32, error)
}

// Service implements PostgreSQL-backed missions, events, episodes, and comics.
type Service struct {
	d     *deps.Deps
	hooks Hooks
}

// NewService builds an event Service from shared dependencies and hooks.
func NewService(d *deps.Deps, hooks Hooks) *Service {
	return &Service{d: d, hooks: hooks}
}

func (s *Service) nowTime() time.Time {
	if s != nil && s.d != nil && s.d.Clock != nil {
		return s.d.Clock.NowUTC()
	}
	return time.Now().UTC()
}

func (s *Service) nowMs() int64 { return s.nowTime().UnixMilli() }

func (s *Service) readActivePhotoAssignments(
	ctx context.Context,
	db *gorm.DB,
	accountID int64,
) (map[int64]int32, error) {
	if s == nil || s.hooks.ReadActivePhotoAssignments == nil {
		return map[int64]int32{}, nil
	}
	return s.hooks.ReadActivePhotoAssignments(ctx, db, accountID)
}

/////////////////// Mission Period and Master Helpers ///////////////////

var jstOffset = core.JST

func emDailyPeriodKey(now time.Time) string {
	jst := now.In(jstOffset).Add(-5 * time.Hour)
	return fmt.Sprintf("daily:%04d-%02d-%02d", jst.Year(), int(jst.Month()), jst.Day())
}

func emWeeklyPeriodKey(now time.Time) string {
	jst := now.In(jstOffset).Add(-5 * time.Hour)
	day := time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, jstOffset)
	daysFromMonday := (int(day.Weekday()) + 6) % 7
	monday := day.AddDate(0, 0, -daysFromMonday)
	return fmt.Sprintf("weekly:%04d-%02d-%02d", monday.Year(), int(monday.Month()), monday.Day())
}

func emMissionPeriodKey(m protocol.MissionMaster, now time.Time) string {
	switch m.MissionCategory {
	case protocol.MissionCategories_Daily:
		return emDailyPeriodKey(now)
	case protocol.MissionCategories_Weekly:
		return emWeeklyPeriodKey(now)
	case protocol.MissionCategories_Limit:
		if m.ComebackCampaignMasterId != nil && *m.ComebackCampaignMasterId > 0 {
			return fmt.Sprintf("comeback:%d", *m.ComebackCampaignMasterId)
		}
		start := "unknown"
		if !m.StartDate.IsZero() {
			start = m.StartDate.In(jstOffset).Format("20060102150405")
		}
		return fmt.Sprintf("limit:%d:%s", m.Id, start)
	default:
		return "permanent"
	}
}

func emMissionIsActive(m protocol.MissionMaster, now time.Time) bool {
	if !m.StartDate.IsZero() && now.Before(m.StartDate) {
		return false
	}
	if !m.EndDate.IsZero() && !now.Before(m.EndDate) {
		return false
	}
	return true
}

func emSortedStages(m *protocol.MissionMaster) []*protocol.MissionStageMaster {
	stages := make([]*protocol.MissionStageMaster, 0, len(m.Stages))
	for _, st := range m.Stages {
		if st != nil && st.Id > 0 && st.StageGoalValue > 0 {
			stages = append(stages, st)
		}
	}
	sort.SliceStable(stages, func(i, j int) bool {
		if stages[i].MissionStageOrder != stages[j].MissionStageOrder {
			return stages[i].MissionStageOrder < stages[j].MissionStageOrder
		}
		return stages[i].Id < stages[j].Id
	})
	return stages
}

func emFindStageIndex(stages []*protocol.MissionStageMaster, stageID int64) int {
	for i, st := range stages {
		if st.Id == stageID {
			return i
		}
	}
	return -1
}

/////////////////// Persistence Row Types ///////////////////

type emMissionRow struct {
	UserID               int64  `gorm:"column:user_id"`
	MissionMasterID      int64  `gorm:"column:mission_master_id"`
	PeriodKey            string `gorm:"column:period_key"`
	Progress             int64  `gorm:"column:progress"`
	Target               int64  `gorm:"column:target"`
	Status               int32  `gorm:"column:status"`
	CompletedAt          *int64 `gorm:"column:completed_at"`
	ClaimedAt            *int64 `gorm:"column:claimed_at"`
	CurrentStageMasterID int64  `gorm:"column:current_stage_master_id"`
	ProtocolObjectID     int64  `gorm:"column:protocol_object_id"`
	UpdatedAt            int64  `gorm:"column:updated_at"`
	Revision             int64  `gorm:"column:revision"`
}

// TableName returns the mission progress table name.
func (emMissionRow) TableName() string { return "mission_progress" }

// MissionRow exposes a persisted mission_progress row to mission hook callers.
type MissionRow = emMissionRow

type emEpisodeStateRow struct {
	UserID          int64  `gorm:"column:user_id"`
	EpisodeMasterID int64  `gorm:"column:episode_master_id"`
	Status          int32  `gorm:"column:status"`
	HasReadAll      bool   `gorm:"column:has_read_all"`
	FirstReadAt     *int64 `gorm:"column:first_read_at"`
	CompletedAt     *int64 `gorm:"column:completed_at"`
	RewardClaimedAt *int64 `gorm:"column:reward_claimed_at"`
}

// TableName returns the story episode state table name.
func (emEpisodeStateRow) TableName() string { return "story_episode_states" }

type emEventUserState struct {
	UserID           int64  `gorm:"column:user_id"`
	EventMasterID    int64  `gorm:"column:event_master_id"`
	EventType        int32  `gorm:"column:event_type"`
	Phase            int32  `gorm:"column:phase"`
	Points           int64  `gorm:"column:points"`
	RankScore        int64  `gorm:"column:rank_score"`
	ReadTips         bool   `gorm:"column:read_tips"`
	LoginDays        int32  `gorm:"column:login_days"`
	PointsUpdatedAt  *int64 `gorm:"column:points_updated_at"`
	StateJSON        string `gorm:"column:state_json"`
	StartedAt        *int64 `gorm:"column:started_at"`
	UpdatedAt        int64  `gorm:"column:updated_at"`
	Revision         int64  `gorm:"column:revision"`
	CampType         int32  `gorm:"column:camp_type"`
	CampSupportPoint int64  `gorm:"column:camp_support_point"`
}

// TableName returns the event user-state table name.
func (emEventUserState) TableName() string { return "event_user_states" }

type emItemStackRow struct {
	UserID           int64 `gorm:"column:user_id"`
	ItemType         int32 `gorm:"column:item_type"`
	ItemMasterID     int64 `gorm:"column:item_master_id"`
	Quantity         int64 `gorm:"column:quantity"`
	ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
}

// TableName returns the item stack table name.
func (emItemStackRow) TableName() string { return "asset_item_stacks" }

/////////////////// Reward Accumulation and Persistence ///////////////////

type emRewardGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int32
}

type emGrantAccumulator struct {
	received map[[2]int64]*protocol.ReceivedThing
	order    [][2]int64
	updates  []protocol.IDataObjectUnion
	currency bool
}

func newEMGrantAccumulator() *emGrantAccumulator {
	return &emGrantAccumulator{received: make(map[[2]int64]*protocol.ReceivedThing)}
}

func (g *emGrantAccumulator) addReceived(t protocol.ThingTypes, id int64, qty int32) {
	if qty <= 0 {
		return
	}
	key := [2]int64{int64(t), id}
	if existing, ok := g.received[key]; ok {
		existing.Quantity += qty
		return
	}
	idValue := id
	g.received[key] = &protocol.ReceivedThing{
		Type:     t,
		Id:       &idValue,
		Quantity: qty,
	}
	g.order = append(g.order, key)
}

func (g *emGrantAccumulator) receivedThings() []*protocol.ReceivedThing {
	out := make([]*protocol.ReceivedThing, 0, len(g.order))
	for _, k := range g.order {
		out = append(out, g.received[k])
	}
	return out
}

func objIDOrID(protoID, id int64) int64 {
	if protoID > 0 {
		return protoID
	}
	return id
}

func (s *Service) nextProtocolObjectID(ctx context.Context, db *gorm.DB) (int64, error) {
	id, err := dbpkg.NextProtocolObjectID(ctx, db)
	if err != nil || id <= 0 {
		return s.nowMs(), nil
	}
	return id, nil
}

func (s *Service) readCurrency(ctx context.Context, db *gorm.DB, userID int64) *protocol.Currency {
	var protoID int64
	_ = db.WithContext(ctx).Raw(`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`, userID).Scan(&protoID).Error
	if protoID <= 0 {
		protoID = userID
	}
	var wallets []model.AssetWallet
	_ = db.WithContext(ctx).Where("user_id = ? AND currency_master_id = 0 AND currency_type IN (?, ?)", userID, emCurrencyJewel, emCurrencyCoin).Find(&wallets).Error
	var jewel, coin model.AssetWallet
	for _, w := range wallets {
		switch w.CurrencyType {
		case emCurrencyJewel:
			jewel = w
		case emCurrencyCoin:
			coin = w
		}
	}
	return &protocol.Currency{
		Id:        protoID,
		Coin:      int32(coin.FreeAmount + coin.PaidAmount),
		FreeJewel: int32(jewel.FreeAmount),
		PaidJewel: int32(jewel.PaidAmount),
	}
}

func (s *Service) addWallet(ctx context.Context, db *gorm.DB, userID int64, currencyType int32, delta int64) error {
	if delta <= 0 {
		return nil
	}
	now := s.nowMs()
	return db.WithContext(ctx).Exec(
		`INSERT INTO asset_wallets (user_id, currency_type, currency_master_id, paid_amount, free_amount, updated_at, revision)
		 VALUES (?, ?, 0, 0, ?, ?, 1)
		 ON CONFLICT (user_id, currency_type, currency_master_id)
		 DO UPDATE SET free_amount = asset_wallets.free_amount + EXCLUDED.free_amount,
		               updated_at = EXCLUDED.updated_at,
		               revision = asset_wallets.revision + 1`,
		userID, currencyType, delta, now,
	).Error
}

func (s *Service) addStack(ctx context.Context, db *gorm.DB, userID int64, itemType int32, masterID, delta int64) (int64, int64, error) {
	var row emItemStackRow
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, itemType, masterID).
		First(&row).Error
	now := s.nowMs()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		protoID, err := s.nextProtocolObjectID(ctx, db)
		if err != nil {
			return 0, 0, err
		}
		row = emItemStackRow{
			UserID:           userID,
			ItemType:         itemType,
			ItemMasterID:     masterID,
			Quantity:         delta,
			ProtocolObjectID: protoID,
		}
		if err := db.WithContext(ctx).Exec(
			`INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, protocol_object_id, acquired_at, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 1)`,
			userID, itemType, masterID, delta, protoID, now, now,
		).Error; err != nil {
			return 0, 0, err
		}
		return delta, objIDOrID(row.ProtocolObjectID, row.ItemMasterID), nil
	}
	if err != nil {
		return 0, 0, err
	}
	row.Quantity += delta
	if err := db.WithContext(ctx).Exec(
		`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
		row.Quantity, now, userID, itemType, masterID,
	).Error; err != nil {
		return 0, 0, err
	}
	return row.Quantity, objIDOrID(row.ProtocolObjectID, row.ItemMasterID), nil
}

func (s *Service) grantRewards(ctx context.Context, db *gorm.DB, userID int64, grants []emRewardGrant, acc *emGrantAccumulator) error {
	for _, r := range grants {
		if r.Quantity <= 0 {
			continue
		}
		switch r.Type {
		case protocol.ThingTypes_Jewel:
			if err := s.addWallet(ctx, db, userID, emCurrencyJewel, int64(r.Quantity)); err != nil {
				return err
			}
			acc.currency = true
		case protocol.ThingTypes_Coin:
			if err := s.addWallet(ctx, db, userID, emCurrencyCoin, int64(r.Quantity)); err != nil {
				return err
			}
			acc.currency = true
		case protocol.ThingTypes_Item:
			stock, _, err := s.addStack(ctx, db, userID, int32(protocol.ThingTypes_Item), r.MasterID, int64(r.Quantity))
			if err != nil {
				return err
			}
			acc.updates = append(acc.updates, protocol.IDataObjectUnion{Value: &protocol.Item{
				Id:           r.MasterID,
				ItemMasterId: r.MasterID,
				Stock:        int32(stock),
			}})
		case protocol.ThingTypes_Nameplate:
			if _, _, err := s.addStack(ctx, db, userID, int32(protocol.ThingTypes_Nameplate), r.MasterID, int64(r.Quantity)); err != nil {
				return err
			}
			acc.updates = append(acc.updates, protocol.IDataObjectUnion{Value: &protocol.Nameplate{
				Id:                r.MasterID,
				NamePlateMasterId: r.MasterID,
			}})
		case protocol.ThingTypes_Poster:
			now := s.nowMs()
			for i := int32(0); i < r.Quantity; i++ {
				protoID, err := s.nextProtocolObjectID(ctx, db)
				if err != nil {
					return err
				}
				if err := db.WithContext(ctx).Exec(
					`INSERT INTO poster_instances (user_id, protocol_object_id, poster_master_id, level, experience, acquired_at, updated_at, revision)
					 VALUES (?, ?, ?, 1, 0, ?, ?, 1)`,
					userID, protoID, r.MasterID, now, now,
				).Error; err != nil {
					return err
				}
				acc.updates = append(acc.updates, protocol.IDataObjectUnion{Value: &protocol.Poster{
					Id:             protoID,
					PosterMasterId: r.MasterID,
					Level:          1,
				}})
			}
		case protocol.ThingTypes_Costume:
			now := s.nowMs()
			if err := db.WithContext(ctx).Exec(
				`INSERT INTO costume_instances (user_id, costume_master_id, acquired_at, updated_at)
				 VALUES (?, ?, ?, ?) ON CONFLICT (user_id, costume_master_id) DO NOTHING`,
				userID, r.MasterID, now, now,
			).Error; err != nil {
				return err
			}
		default:
			if r.MasterID > 0 {
				if _, _, err := s.addStack(ctx, db, userID, int32(r.Type), r.MasterID, int64(r.Quantity)); err != nil {
					return err
				}
			}
		}
		acc.addReceived(r.Type, r.MasterID, r.Quantity)
	}
	return nil
}

func (s *Service) currencyUpdates(ctx context.Context, db *gorm.DB, userID int64, acc *emGrantAccumulator) {
	if acc.currency {
		acc.updates = append(acc.updates, protocol.IDataObjectUnion{Value: s.readCurrency(ctx, db, userID)})
	}
}
