package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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

func (e *EventMissionStatusError) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "domain error"
}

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

// EventMissionResult bundles a protocol payload with IDataObject updates and notification effects.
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

// EventsMissionsService implements PostgreSQL-backed missions, events, episodes, and comics.
type EventsMissionsService struct {
	c *Container
}

// NewEventsMissionsService builds an EventsMissionsService from the shared Container.
func NewEventsMissionsService(c *Container) *EventsMissionsService {
	return &EventsMissionsService{c: c}
}

func (s *EventsMissionsService) nowTime() time.Time {
	if s.c != nil && s.c.Clock != nil {
		return s.c.Clock.NowUTC()
	}
	return time.Now().UTC()
}

func (s *EventsMissionsService) nowMs() int64 { return s.nowTime().UnixMilli() }

// emEpisodeSceneAssetIndex mirrors the JSON document produced for the
// localized episode scene bundle (see Sirius.Server EpisodeAssetUtils).
type emEpisodeSceneAssetIndex struct {
	Version int                                 `json:"Version"`
	Assets  map[string]emEpisodeSceneAssetEntry `json:"Assets"`
}

type emEpisodeSceneAssetEntry struct {
	EpisodeMasterID int64  `json:"EpisodeMasterId"`
	RelativePath    string `json:"RelativePath"`
	FileName        string `json:"FileName"`
	FileSize        int64  `json:"FileSize"`
}

// emEpisodeSceneIndexCache caches the parsed scene index per configured path.
// It lives at package scope so every EventsMissionsService shares the parsed
// asset map regardless of how often the service is constructed.
var emEpisodeSceneIndexCache = struct {
	mu    sync.Mutex
	paths map[string]map[int64]string
}{paths: make(map[string]map[int64]string)}

func (s *EventsMissionsService) episodeSceneAssetSource(episodeMasterID int64) string {
	if s == nil || s.c == nil || episodeMasterID <= 0 {
		return ""
	}
	indexPath := strings.TrimSpace(s.c.Config.Episodes.IndexPath)
	if indexPath == "" {
		return ""
	}
	emEpisodeSceneIndexCache.mu.Lock()
	assets, ok := emEpisodeSceneIndexCache.paths[indexPath]
	if !ok {
		assets = loadEMEpisodeSceneIndex(indexPath)
		emEpisodeSceneIndexCache.paths[indexPath] = assets
	}
	emEpisodeSceneIndexCache.mu.Unlock()
	return assets[episodeMasterID]
}

func loadEMEpisodeSceneIndex(indexPath string) map[int64]string {
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return map[int64]string{}
	}
	var document emEpisodeSceneAssetIndex
	if err := json.Unmarshal(data, &document); err != nil {
		return map[int64]string{}
	}
	if document.Version != 2 {
		return map[int64]string{}
	}
	assets := make(map[int64]string, len(document.Assets))
	for key, entry := range document.Assets {
		episodeID, err := strconv.ParseInt(key, 10, 64)
		if err != nil || episodeID <= 0 || entry.EpisodeMasterID != episodeID {
			continue
		}
		if strings.TrimSpace(entry.RelativePath) == "" ||
			strings.TrimSpace(entry.FileName) == "" ||
			entry.FileSize <= 0 {
			continue
		}
		normalized := strings.ReplaceAll(entry.RelativePath, "\\", "/")
		normalized = strings.TrimLeft(normalized, "/")
		if normalized == "" || strings.Contains(normalized, "..") {
			continue
		}
		assets[episodeID] = normalized
	}
	return assets
}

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

func (emMissionRow) TableName() string { return "mission_progress" }

type emEpisodeStateRow struct {
	UserID          int64  `gorm:"column:user_id"`
	EpisodeMasterID int64  `gorm:"column:episode_master_id"`
	Status          int32  `gorm:"column:status"`
	HasReadAll      bool   `gorm:"column:has_read_all"`
	FirstReadAt     *int64 `gorm:"column:first_read_at"`
	CompletedAt     *int64 `gorm:"column:completed_at"`
	RewardClaimedAt *int64 `gorm:"column:reward_claimed_at"`
}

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

func (emEventUserState) TableName() string { return "event_user_states" }

type emItemStackRow struct {
	UserID           int64 `gorm:"column:user_id"`
	ItemType         int32 `gorm:"column:item_type"`
	ItemMasterID     int64 `gorm:"column:item_master_id"`
	Quantity         int64 `gorm:"column:quantity"`
	ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
}

func (emItemStackRow) TableName() string { return "asset_item_stacks" }

func (s *EventsMissionsService) nextProtocolObjectID(ctx context.Context, db *gorm.DB) (int64, error) {
	var id int64
	if err := db.WithContext(ctx).Raw("SELECT nextval('protocol_object_id_sequence')").Scan(&id).Error; err != nil || id <= 0 {
		return s.nowMs(), nil
	}
	return id, nil
}

// ---------------------------------------------------------------------------
// Shared reward granting and mission period helpers
// ---------------------------------------------------------------------------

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

func (s *EventsMissionsService) readCurrency(ctx context.Context, db *gorm.DB, userID int64) *protocol.Currency {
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

func (s *EventsMissionsService) addWallet(ctx context.Context, db *gorm.DB, userID int64, currencyType int32, delta int64) error {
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

func (s *EventsMissionsService) addStack(ctx context.Context, db *gorm.DB, userID int64, itemType int32, masterID, delta int64) (int64, int64, error) {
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

func (s *EventsMissionsService) grantRewards(ctx context.Context, db *gorm.DB, userID int64, grants []emRewardGrant, acc *emGrantAccumulator) error {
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

func (s *EventsMissionsService) currencyUpdates(ctx context.Context, db *gorm.DB, userID int64, acc *emGrantAccumulator) {
	if acc.currency {
		acc.updates = append(acc.updates, protocol.IDataObjectUnion{Value: s.readCurrency(ctx, db, userID)})
	}
}

var jstOffset = time.FixedZone("JST", 9*3600)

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

func (s *EventsMissionsService) normalizeMissionRow(row *emMissionRow, m *protocol.MissionMaster, nowMs int64) {
	stages := emSortedStages(m)
	if len(stages) == 0 {
		if row.Target <= 0 {
			row.Target = 1
		}
		if row.Progress >= row.Target && row.Status < emStatusCleared {
			row.Status = emStatusCleared
			if row.CompletedAt == nil {
				v := nowMs
				row.CompletedAt = &v
			}
		}
		return
	}
	idx := emFindStageIndex(stages, row.CurrentStageMasterID)
	if idx < 0 {
		idx = 0
		row.CurrentStageMasterID = stages[0].Id
	}
	st := stages[idx]
	row.Target = st.StageGoalValue
	if row.ClaimedAt == nil && row.Progress >= st.StageGoalValue {
		if row.Status < emStatusCleared {
			row.Status = emStatusCleared
			v := nowMs
			row.CompletedAt = &v
		}
	} else if row.ClaimedAt == nil {
		row.Status = 0
		row.CompletedAt = nil
	}
}

func emToProtocolMission(row *emMissionRow) *protocol.Mission {
	protoID := row.ProtocolObjectID
	if protoID <= 0 {
		protoID = row.MissionMasterID
	}
	isCleared := row.Status >= emStatusCleared || row.ClaimedAt != nil
	isRewardReceived := row.ClaimedAt != nil
	return &protocol.Mission{
		Id:                          protoID,
		IsCleared:                   isCleared,
		IsRewardReceived:            isRewardReceived,
		MissionCurrentCount:         row.Progress,
		MissionMasterId:             row.MissionMasterID,
		CurrentMissionStageMasterId: row.CurrentStageMasterID,
	}
}

func (s *EventsMissionsService) findMissionMaster(id int64) (*protocol.MissionMaster, bool) {
	if s.c.MasterData == nil || s.c.MasterData.Current() == nil || s.c.MasterData.Current().MissionMaster == nil {
		return nil, false
	}
	m, ok := s.c.MasterData.Current().MissionMaster.Find(id)
	return &m, ok
}

// ListMissions returns active mission progress rows for the user from mission_progress.
func (s *EventsMissionsService) ListMissions(ctx context.Context, userID int64, category *protocol.MissionCategories) ([]*protocol.Mission, error) {
	rows, err := s.loadMissionRows(ctx, s.c.DB, userID, false)
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	out := make([]*protocol.Mission, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		m, ok := s.findMissionMaster(r.MissionMasterID)
		if !ok || !emMissionIsActive(*m, now) {
			continue
		}
		if r.PeriodKey != emMissionPeriodKey(*m, now) {
			continue
		}
		if category != nil && m.MissionCategory != *category {
			continue
		}
		out = append(out, emToProtocolMission(r))
	}
	return out, nil
}

func (s *EventsMissionsService) loadMissionRows(ctx context.Context, db *gorm.DB, userID int64, forUpdate bool) ([]emMissionRow, error) {
	var rows []emMissionRow
	q := `SELECT user_id, mission_master_id, period_key, progress, target, status,
	             completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
	      FROM mission_progress WHERE user_id = ? ORDER BY mission_master_id, period_key`
	if forUpdate {
		q += " FOR UPDATE"
	}
	err := db.WithContext(ctx).Raw(q, userID).Scan(&rows).Error
	return rows, err
}

// ReconcileMissionProgress upserts absolute progress values for active missions, emitting MissionCleared effects.
func (s *EventsMissionsService) ReconcileMissionProgress(ctx context.Context, db *gorm.DB, userID int64, progressMap map[int64]int64, nowMs int64) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	updates := make([]protocol.IDataObjectUnion, 0)
	effects := make([]protocol.INotificationObjectUnion, 0)
	ids := make([]int64, 0, len(progressMap))
	for id := range progressMap {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	existing, err := s.loadMissionRows(ctx, db, userID, true)
	if err != nil {
		return nil, nil, err
	}
	byKey := make(map[string]int, len(existing))
	for i := range existing {
		byKey[fmt.Sprintf("%d:%s", existing[i].MissionMasterID, existing[i].PeriodKey)] = i
	}
	now := s.nowTime()
	_ = nowMs

	for _, mid := range ids {
		m, ok := s.findMissionMaster(mid)
		if !ok || !emMissionIsActive(*m, now) {
			continue
		}
		stages := emSortedStages(m)
		if len(stages) == 0 {
			continue
		}
		periodKey := emMissionPeriodKey(*m, now)
		key := fmt.Sprintf("%d:%s", mid, periodKey)
		idx, exists := byKey[key]
		newlyCleared := false
		if !exists {
			protoID, err := s.nextProtocolObjectID(ctx, db)
			if err != nil {
				return nil, nil, err
			}
			row := emMissionRow{
				UserID:               userID,
				MissionMasterID:      mid,
				PeriodKey:            periodKey,
				Progress:             progressMap[mid],
				Target:               stages[0].StageGoalValue,
				CurrentStageMasterID: stages[0].Id,
				ProtocolObjectID:     protoID,
				UpdatedAt:            nowMs,
				Revision:             1,
			}
			s.normalizeMissionRow(&row, m, nowMs)
			newlyCleared = row.Status >= emStatusCleared
			if err := db.WithContext(ctx).Exec(
				`INSERT INTO mission_progress
				 (user_id, mission_master_id, period_key, progress, target, status, completed_at, claimed_at,
				  current_stage_master_id, protocol_object_id, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
				userID, mid, periodKey, row.Progress, row.Target, row.Status,
				row.CompletedAt, row.ClaimedAt, row.CurrentStageMasterID, row.ProtocolObjectID, nowMs,
			).Error; err != nil {
				return nil, nil, err
			}
			existing = append(existing, row)
			byKey[key] = len(existing) - 1
		} else {
			row := &existing[idx]
			if progressMap[mid] > row.Progress {
				row.Progress = progressMap[mid]
				prevStatus := row.Status
				s.normalizeMissionRow(row, m, nowMs)
				if row.Status >= emStatusCleared && prevStatus < emStatusCleared {
					newlyCleared = true
				}
				row.UpdatedAt = nowMs
				row.Revision++
				if err := s.updateMissionRow(ctx, db, row, prevStatusRevision(row.Revision)); err != nil {
					return nil, nil, err
				}
			}
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: emToProtocolMission(&existing[byKey[key]])})
		if newlyCleared {
			r := existing[byKey[key]]
			effects = append(effects, protocol.INotificationObjectUnion{Key: 0, Value: &protocol.MissionCleared{
				MissionMasterId:      r.MissionMasterID,
				MissionStageMasterId: r.CurrentStageMasterID,
			}})
		}
	}
	return updates, effects, nil
}

func prevStatusRevision(rev int64) int64 {
	if rev <= 1 {
		return 1
	}
	return rev - 1
}

func (s *EventsMissionsService) updateMissionRow(ctx context.Context, db *gorm.DB, row *emMissionRow, expectRevision int64) error {
	res := db.WithContext(ctx).Exec(
		`UPDATE mission_progress
		 SET progress = ?, target = ?, status = ?, completed_at = ?, claimed_at = ?,
		     current_stage_master_id = ?, updated_at = ?, revision = ?
		 WHERE user_id = ? AND mission_master_id = ? AND period_key = ? AND revision = ?`,
		row.Progress, row.Target, row.Status, row.CompletedAt, row.ClaimedAt,
		row.CurrentStageMasterID, row.UpdatedAt, row.Revision, row.UserID, row.MissionMasterID, row.PeriodKey, expectRevision,
	)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return emError(409, "concurrent_mission_claim", ErrEventMissionConflict)
	}
	return nil
}

// ReceiveMissionRewards reconciles mission progress, claims cleared rewards for one mission,
// all missions in a category, or specific mission IDs, and returns the updated mission states
// along with Currency/Item/Nameplate grant updates (matching C# ReceiveCoreAsync).
func (s *EventsMissionsService) ReceiveMissionRewards(ctx context.Context, userID int64, missionID *int64, category *protocol.MissionCategories, missionIDs []int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	if userID <= 0 {
		return nil, emError(401, "unauthorized", ErrEventMissionDenied)
	}
	if missionID != nil && *missionID <= 0 {
		return nil, emError(500, "mission reward receive failed", ErrEventMissionInvalid)
	}
	res := newEMResult([]*protocol.ReceivedThing{})
	now := s.nowTime()
	nowMs := now.UnixMilli()
	if s.c.MasterData == nil || s.c.MasterData.Current() == nil {
		return nil, emError(500, "master data unavailable", ErrEventMissionNotFound)
	}
	md := s.c.MasterData.Current()
	touched := make(map[int64]bool)
	touch := func(id int64) { touched[id] = true }
	pendingCleared := make(map[int64]int64)
	upsert := func(ux context.Context, udb *gorm.DB, uid, mid, val int64, atLeast, replace bool) error {
		prevCleared := false
		var existingRows []struct {
			PeriodKey string `gorm:"column:period_key"`
			Status    int32  `gorm:"column:status"`
			ClaimedAt *int64 `gorm:"column:claimed_at"`
		}
		if mm, ok := s.findMissionMaster(mid); ok {
			pKey := emMissionPeriodKey(*mm, now)
			_ = udb.WithContext(ux).Raw(
				`SELECT period_key, status, claimed_at FROM mission_progress WHERE user_id = ? AND mission_master_id = ?`,
				uid, mid,
			).Scan(&existingRows).Error
			for _, er := range existingRows {
				if er.PeriodKey == pKey || (pKey != "permanent" && er.PeriodKey == "permanent") {
					prevCleared = er.Status >= emStatusCleared || er.ClaimedAt != nil
					break
				}
			}
		}
		touch(mid)
		if err := s.emUpsertMissionProgress(ux, udb, uid, mid, val, atLeast, replace, nowMs); err != nil {
			return err
		}
		if mm, ok := s.findMissionMaster(mid); ok {
			var newStatus int32
			var newStage int64
			_ = udb.WithContext(ux).Raw(
				`SELECT status, current_stage_master_id FROM mission_progress WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
				uid, mid, emMissionPeriodKey(*mm, now),
			).Row().Scan(&newStatus, &newStage)
			if !prevCleared && newStatus >= emStatusCleared {
				pendingCleared[mid] = newStage
			}
		}
		return nil
	}

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		// 1. Repair daily free pack mission 100400 when purchased.
		purchased, err := s.emDailyFreePackPurchased(ctx, tx, userID, emDailyPeriodKey(now))
		if err != nil {
			return err
		}
		if purchased {
			if err := upsert(ctx, tx, userID, 100400, 1, false, false); err != nil {
				return err
			}
		}

		// 2. Refresh daily completion aggregate mission 100300.
		dailyCompleted, err := s.emActiveDailyCompletedCount(ctx, tx, userID, md, emDailyPeriodKey(now), now)
		if err != nil {
			return err
		}
		if err := upsert(ctx, tx, userID, 100300, dailyCompleted, true, false); err != nil {
			return err
		}

		// 3. Reconcile beginner missions when requested (and no non-beginner mission ID).
		if category == nil || *category == protocol.MissionCategories_Beginner {
			isBeginnerScope := true
			if missionID != nil {
				m, ok := s.findMissionMaster(*missionID)
				isBeginnerScope = ok && m.MissionCategory == protocol.MissionCategories_Beginner
			}
			if isBeginnerScope {
				if err := s.emReconcileBeginnerMissions(ctx, tx, userID, md, nowMs, upsert); err != nil {
					return err
				}
			}
		}

		// 4. Repair candidates: existing rows in current period whose progress is at least stored.
		repairRows, err := s.loadMissionRows(ctx, tx, userID, false)
		if err != nil {
			return err
		}
		activeComeback, err := s.emActiveComebackCampaignID(ctx, tx, userID)
		if err != nil {
			return err
		}
		for i := range repairRows {
			r := &repairRows[i]
			if missionID != nil && r.MissionMasterID != *missionID {
				continue
			}
			m, ok := s.findMissionMaster(r.MissionMasterID)
			if !ok || !emMissionIsActive(*m, now) {
				continue
			}
			expectedKey := emMissionPeriodKey(*m, now)
			if r.PeriodKey != expectedKey && r.PeriodKey != "permanent" {
				continue
			}
			if m.ComebackCampaignMasterId != nil && *m.ComebackCampaignMasterId > 0 &&
				(activeComeback == nil || *m.ComebackCampaignMasterId != *activeComeback) {
				continue
			}
			if category != nil && m.MissionCategory != *category {
				continue
			}
			if err := upsert(ctx, tx, userID, r.MissionMasterID, r.Progress, true, false); err != nil {
				return err
			}
		}

		// 5. Load claimable rows: status >= 2 and unclaimed.
		rows, err := s.loadMissionRows(ctx, tx, userID, true)
		if err != nil {
			return err
		}
		unlockedBeginner, err := s.emUnlockedBeginnerMissionIDs(ctx, tx, userID, md, now)
		if err != nil {
			return err
		}
		grants := make([]emRewardGrant, 0)
		acc := newEMGrantAccumulator()
		type claimedMission struct {
			row  emMissionRow
			next *protocol.MissionStageMaster
		}
		claims := make([]claimedMission, 0)
		for i := range rows {
			r := rows[i]
			if missionID != nil && r.MissionMasterID != *missionID {
				continue
			}
			m, ok := s.findMissionMaster(r.MissionMasterID)
			if !ok || !emMissionIsActive(*m, now) {
				continue
			}
			pKey := emMissionPeriodKey(*m, now)
			if r.PeriodKey != pKey {
				continue
			}
			if category != nil && m.MissionCategory != *category {
				continue
			}
			if r.ClaimedAt != nil || r.Status < emStatusCleared {
				continue
			}
			if m.MissionCategory == protocol.MissionCategories_Beginner && unlockedBeginner != nil && !unlockedBeginner[r.MissionMasterID] {
				continue
			}
			stages := emSortedStages(m)
			idx := -1
			for si, st := range stages {
				if st.Id == r.CurrentStageMasterID {
					idx = si
					break
				}
			}
			if idx < 0 || stages[idx].StageGoalValue <= 0 || r.Progress < stages[idx].StageGoalValue {
				continue
			}
			var next *protocol.MissionStageMaster
			if idx+1 < len(stages) {
				next = stages[idx+1]
			}
			for _, rw := range stages[idx].Rewards {
				if rw != nil && rw.ThingQuantity > 0 {
					grants = append(grants, emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity})
				}
			}
			touch(r.MissionMasterID)
			claims = append(claims, claimedMission{row: r, next: next})
		}

		if len(grants) > 0 {
			if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
				return err
			}
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Updates = append(res.Updates, acc.updates...)
		for _, cm := range claims {
			if err := s.emAdvanceClaimedMission(ctx, tx, &cm.row, cm.next, nowMs); err != nil {
				return err
			}
		}
		merged, effects, err := s.emCollectTouchedMissions(ctx, tx, userID, touched, pendingCleared, now)
		if err != nil {
			return err
		}
		res.Updates = append(res.Updates, merged...)
		res.Effects = append(res.Effects, effects...)
		res.Payload = acc.receivedThings()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *EventsMissionsService) emCollectTouchedMissions(ctx context.Context, tx *gorm.DB, userID int64, touched map[int64]bool, pendingCleared map[int64]int64, now time.Time) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	out := make([]protocol.IDataObjectUnion, 0)
	effects := make([]protocol.INotificationObjectUnion, 0)
	if len(touched) == 0 {
		return out, effects, nil
	}
	ids := make([]int64, 0, len(touched))
	for id := range touched {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var rows []emMissionRow
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	pgArray := "{" + strings.Join(parts, ",") + "}"
	// Intentionally no ORDER BY: C# ReceiveCoreAsync also emits repaired mission updates
	// in non-deterministic order (unordered query feeding Dictionary insertion order),
	// so keep database heap order rather than imposing a new ordering contract.
	if err := tx.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
		 FROM mission_progress WHERE user_id = ? AND mission_master_id = ANY(?::bigint[])`,
		userID, pgArray,
	).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	for i := range rows {
		r := &rows[i]
		m, ok := s.findMissionMaster(r.MissionMasterID)
		if !ok || r.PeriodKey != emMissionPeriodKey(*m, now) || r.ProtocolObjectID <= 0 {
			continue
		}
		stages := emSortedStages(m)
		stageIdx := emFindStageIndex(stages, r.CurrentStageMasterID)
		if stageIdx < 0 {
			continue
		}
		pm := emToProtocolMission(r)
		pm.IsCleared = r.ClaimedAt != nil || (stages[stageIdx].StageGoalValue > 0 && r.Progress >= stages[stageIdx].StageGoalValue)
		out = append(out, protocol.IDataObjectUnion{Value: pm})
		if st, ok := pendingCleared[r.MissionMasterID]; ok && pm.IsCleared && !pm.IsRewardReceived && st == r.CurrentStageMasterID {
			effects = append(effects, protocol.INotificationObjectUnion{Value: &protocol.MissionCleared{
				MissionMasterId:      r.MissionMasterID,
				MissionStageMasterId: r.CurrentStageMasterID,
			}})
		}
	}
	return out, effects, nil
}

func (s *EventsMissionsService) emActiveComebackCampaignID(ctx context.Context, db *gorm.DB, userID int64) (*int64, error) {
	var ids []int64
	err := db.WithContext(ctx).Raw(`SELECT COALESCE(comeback_campaign_id, 0) FROM user_login_states WHERE user_id = ?`, userID).Scan(&ids).Error
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	if ids[0] <= 0 {
		return nil, nil
	}
	v := ids[0]
	return &v, nil
}

func (s *EventsMissionsService) emDailyFreePackPurchased(ctx context.Context, db *gorm.DB, userID int64, periodKey string) (bool, error) {
	var count int64
	err := db.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM user_jewel_shop_states
		 WHERE user_id = ? AND jewel_shop_item_master_id = 4101 AND current_period_key = ? AND purchase_count > 0`,
		userID, periodKey,
	).Scan(&count).Error
	return count > 0, err
}

func (s *EventsMissionsService) emActiveDailyCompletedCount(ctx context.Context, db *gorm.DB, userID int64, md *protocol.MasterDatabase, periodKey string, now time.Time) (int64, error) {
	activeIDs := make([]int64, 0)
	if md != nil && md.MissionMaster != nil {
		for _, m := range md.MissionMaster.All() {
			if m.Id > 0 && m.Id != 100300 && m.MissionCategory == protocol.MissionCategories_Daily && emMissionIsActive(m, now) {
				activeIDs = append(activeIDs, m.Id)
			}
		}
	}
	if len(activeIDs) == 0 {
		return 0, nil
	}
	var count int64
	err := db.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM mission_progress
		 WHERE user_id = ? AND mission_master_id IN ? AND period_key = ? AND status >= 2`,
		userID, activeIDs, periodKey,
	).Scan(&count).Error
	return count, err
}

// emUpsertMissionProgress mirrors C# MissionProgressTriggerService.UpdateAsync and records
// the touched mission ID for the response merge pass.
func (s *EventsMissionsService) emUpsertMissionProgress(ctx context.Context, db *gorm.DB, userID, masterID, value int64, setAtLeast, replaceValue bool, nowMs int64) error {
	m, ok := s.findMissionMaster(masterID)
	if !ok {
		return emError(500, "mission master not found", ErrEventMissionNotFound)
	}
	stages := emSortedStages(m)
	if len(stages) == 0 {
		return nil
	}
	first := stages[0]
	periodKey := emMissionPeriodKey(*m, s.nowTime())

	var rows []emMissionRow
	if err := db.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
		 FROM mission_progress WHERE user_id = ? AND mission_master_id = ? ORDER BY period_key FOR UPDATE`,
		userID, masterID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	var current *emMissionRow
	for i := range rows {
		if rows[i].PeriodKey == periodKey {
			current = &rows[i]
			break
		}
	}
	if periodKey != "permanent" {
		var permanent *emMissionRow
		for i := range rows {
			if rows[i].PeriodKey == "permanent" {
				permanent = &rows[i]
				break
			}
		}
		if err := db.WithContext(ctx).Exec(
			`DELETE FROM mission_progress WHERE user_id = ? AND mission_master_id = ? AND period_key <> ?`,
			userID, masterID, periodKey,
		).Error; err != nil {
			return err
		}
		if current == nil && permanent != nil {
			protoID := permanent.ProtocolObjectID
			if protoID <= 0 {
				var err error
				protoID, err = s.nextProtocolObjectID(ctx, db)
				if err != nil {
					return err
				}
			}
			copied := *permanent
			copied.PeriodKey = periodKey
			copied.ProtocolObjectID = protoID
			copied.UpdatedAt = nowMs
			copied.Revision = permanent.Revision + 1
			current = &copied
			if err := db.WithContext(ctx).Exec(
				`INSERT INTO mission_progress
				 (user_id, mission_master_id, period_key, progress, target, status, completed_at, claimed_at,
				  current_stage_master_id, protocol_object_id, unlocked_at, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				current.UserID, current.MissionMasterID, current.PeriodKey, current.Progress, current.Target,
				current.Status, current.CompletedAt, current.ClaimedAt, current.CurrentStageMasterID,
				current.ProtocolObjectID, nowMs, nowMs, current.Revision,
			).Error; err != nil {
				return err
			}
		}
	}

	if current == nil {
		protoID, err := s.nextProtocolObjectID(ctx, db)
		if err != nil {
			return err
		}
		status := int32(0)
		var completedAt *int64
		if value >= first.StageGoalValue {
			status = emStatusCleared
			v := nowMs
			completedAt = &v
		}
		return db.WithContext(ctx).Exec(
			`INSERT INTO mission_progress
			 (user_id, mission_master_id, period_key, progress, target, status, completed_at,
			  current_stage_master_id, protocol_object_id, unlocked_at, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
			userID, masterID, periodKey, value, first.StageGoalValue, status, completedAt,
			first.Id, protoID, nowMs, nowMs,
		).Error
	}

	stageIdx := emFindStageIndex(stages, current.CurrentStageMasterID)
	if stageIdx < 0 {
		stageIdx = 0
	}
	stage := stages[stageIdx]
	progress := value
	if current.ClaimedAt != nil || !replaceValue {
		if setAtLeast && current.Progress > progress {
			progress = current.Progress
		}
	}
	target := stage.StageGoalValue
	status := int32(0)
	var completedAt *int64
	if current.ClaimedAt != nil || progress >= target {
		status = current.Status
		if status < emStatusCleared {
			status = emStatusCleared
		}
		completedAt = current.CompletedAt
		if completedAt == nil {
			v := nowMs
			completedAt = &v
		}
	}
	protoID := current.ProtocolObjectID
	if protoID <= 0 {
		var err error
		protoID, err = s.nextProtocolObjectID(ctx, db)
		if err != nil {
			return err
		}
	}
	return db.WithContext(ctx).Exec(
		`UPDATE mission_progress
		 SET progress = ?, target = ?, status = ?, completed_at = ?,
		     current_stage_master_id = ?, protocol_object_id = ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
		progress, target, status, completedAt, stage.Id, protoID, nowMs,
		userID, masterID, periodKey,
	).Error
}

func (s *EventsMissionsService) emAdvanceClaimedMission(ctx context.Context, db *gorm.DB, r *emMissionRow, next *protocol.MissionStageMaster, nowMs int64) error {
	if next == nil {
		v := nowMs
		r.ClaimedAt = &v
	} else {
		r.Target = next.StageGoalValue
		r.CurrentStageMasterID = next.Id
		r.ClaimedAt = nil
		if r.Progress >= r.Target {
			r.Status = emStatusCleared
			v := nowMs
			r.CompletedAt = &v
		} else {
			r.Status = 0
			r.CompletedAt = nil
		}
	}
	r.UpdatedAt = nowMs
	return db.WithContext(ctx).Exec(
		`UPDATE mission_progress
		 SET target = ?, status = ?, completed_at = ?, claimed_at = ?,
		     current_stage_master_id = ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
		r.Target, r.Status, r.CompletedAt, r.ClaimedAt, r.CurrentStageMasterID, r.UpdatedAt,
		r.UserID, r.MissionMasterID, r.PeriodKey,
	).Error
}

type emBeginnerUpsertFunc func(ctx context.Context, db *gorm.DB, userID, masterID, value int64, setAtLeast, replaceValue bool) error

// emReconcileBeginnerMissions mirrors C# ReconcileBeginnerAsync(BeginnerMissionArea.All).
func (s *EventsMissionsService) emReconcileBeginnerMissions(ctx context.Context, db *gorm.DB, userID int64, md *protocol.MasterDatabase, nowMs int64, upsert emBeginnerUpsertFunc) error {
	masters := make(map[int64]bool, 42)
	if md.MissionMaster != nil {
		now := time.UnixMilli(nowMs)
		for _, m := range md.MissionMaster.All() {
			if m.MissionCategory == protocol.MissionCategories_Beginner && m.Id >= 1 && m.Id <= 42 && emMissionIsActive(m, now) {
				masters[m.Id] = true
			}
		}
	}
	if len(masters) == 0 {
		return nil
	}

	metrics := make(map[int64]int64)
	exact := map[int64]bool{8: true, 14: true, 15: true, 16: true, 20: true, 26: true, 4: true, 40: true}
	queryInt64 := func(dst *int64, query string, args ...any) error {
		return db.WithContext(ctx).Raw(query, args...).Scan(dst).Error
	}

	var prof struct {
		PlayerRank      int64    `gorm:"column:player_rank"`
		Nameplate       *int64   `gorm:"column:nameplate_master_id"`
		Trophy1         *int64   `gorm:"column:trophy_master_id"`
		Trophy2         *int64   `gorm:"column:trophy_master_id_2"`
		Trophy3         *int64   `gorm:"column:trophy_master_id_3"`
		Comment         string   `gorm:"column:comment"`
		PlayerRateExact *float64 `gorm:"column:player_rate_exact"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT player_rank, nameplate_master_id, trophy_master_id, trophy_master_id_2, trophy_master_id_3,
		        COALESCE(comment, '') AS comment, player_rate_exact
		 FROM user_profiles WHERE user_id = ?`,
		userID,
	).Scan(&prof).Error; err != nil {
		return err
	}
	for _, id := range []int64{7, 13, 19, 25, 31, 37} {
		metrics[id] = prof.PlayerRank
	}
	positive := func(p *int64) bool { return p != nil && *p > 0 }
	if positive(prof.Nameplate) || positive(prof.Trophy1) || positive(prof.Trophy2) || positive(prof.Trophy3) {
		metrics[27] = 1
	}
	if strings.TrimSpace(prof.Comment) != "" {
		metrics[28] = 1
	}
	if prof.PlayerRateExact != nil && *prof.PlayerRateExact > 0 {
		metrics[29] = int64(math.Floor(*prof.PlayerRateExact))
	}

	var charCount int64
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND level >= 10`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[8] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND (sense_level >= 2 OR secondary_sense_level >= 2)`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[14] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND awakening_level >= 1`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[33] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND talent_stage >= 1`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[34] = 1
	}

	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM poster_instances WHERE user_id = ? AND level >= 2`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[15] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM poster_instances WHERE user_id = ? AND released_episode > 0`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[16] = 1
	}

	var photoCount int64
	if err := queryInt64(&photoCount, `SELECT COUNT(*) FROM photos WHERE user_id = ?`, userID); err != nil {
		return err
	}
	metrics[10] = photoCount
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM photos WHERE user_id = ? AND level >= 2`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[26] = 1
	}

	assigned, err := NewPhotoService(s.c).readActiveAssignments(ctx, db, userID)
	if err == nil && len(assigned) > 0 {
		pIDs := make([]int64, 0, len(assigned))
		for pid := range assigned {
			pIDs = append(pIDs, pid)
		}
		var owned int64
		if err := queryInt64(&owned, `SELECT COUNT(*) FROM photos WHERE user_id = ? AND id IN ?`, userID, pIDs); err != nil {
			return err
		}
		if owned > 0 {
			metrics[11] = 1
		}
	}

	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM favorite_stamps WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[21] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM circle_members WHERE user_id = ? AND is_active = true`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[38] = 1
	}

	var auditionCount int64
	if err := queryInt64(&auditionCount, `SELECT COUNT(*) FROM audition_clear_states WHERE user_id = ? AND (phase > 0 OR skip_clear_phase > 0)`, userID); err != nil {
		return err
	}
	metrics[4] = auditionCount
	metrics[40] = auditionCount

	// Stories: main story completed episodes and distinct spot conversation episodes.
	var readIDs []int64
	if err := db.WithContext(ctx).Raw(`SELECT DISTINCT episode_master_id FROM story_episode_states WHERE user_id = ? AND status >= 2`, userID).Scan(&readIDs).Error; err != nil {
		return err
	}
	readSet := make(map[int64]bool, len(readIDs))
	for _, id := range readIDs {
		readSet[id] = true
	}
	if md.EpisodeMaster != nil && md.StoryMaster != nil {
		for _, eid := range readIDs {
			ep, ok := md.EpisodeMaster.Find(eid)
			if !ok {
				continue
			}
			st, ok := md.StoryMaster.Find(ep.StoryMasterId)
			if ok && st.Type == protocol.StoryTypes_Main {
				metrics[1]++
			}
		}
	}
	if md.SpotConversationMaster != nil {
		seenSpot := make(map[int64]bool)
		for _, sp := range md.SpotConversationMaster.All() {
			if sp.EpisodeMasterId > 0 && !seenSpot[sp.EpisodeMasterId] {
				seenSpot[sp.EpisodeMasterId] = true
				if readSet[sp.EpisodeMasterId] {
					metrics[23]++
				}
			}
		}
	}

	// Lives.
	var liveRows []struct {
		LiveMasterID int64 `gorm:"column:live_master_id"`
		Difficulty   int32 `gorm:"column:difficulty"`
		ClearCount   int64 `gorm:"column:clear_count"`
		FullCombo    bool  `gorm:"column:full_combo"`
		AllPerfect   bool  `gorm:"column:all_perfect"`
		ClearLamp    int32 `gorm:"column:clear_lamp"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT live_master_id, difficulty, COALESCE(clear_count, 0) AS clear_count,
		        COALESCE(full_combo, false) AS full_combo, COALESCE(all_perfect, false) AS all_perfect,
		        COALESCE(clear_lamp, 0) AS clear_lamp
		 FROM live_stage_states WHERE user_id = ?`,
		userID,
	).Scan(&liveRows).Error; err != nil {
		return err
	}
	musicIDs := make(map[int64]bool)
	for _, lr := range liveRows {
		metrics[3] += lr.ClearCount
		if lr.ClearCount > 0 && md.LiveMaster != nil {
			if lm, ok := md.LiveMaster.Find(lr.LiveMasterID); ok && lm.MusicMasterId > 0 {
				musicIDs[lm.MusicMasterId] = true
			}
		}
		if lr.Difficulty == int32(protocol.MusicDifficulties_Extra) && lr.ClearCount > 0 {
			metrics[35]++
		}
		if lr.FullCombo || lr.AllPerfect || lr.ClearLamp >= 2 {
			metrics[41] = 1
		}
	}
	metrics[20] = int64(len(musicIDs))

	var sess struct {
		Lessons int64 `gorm:"column:lessons"`
		Leagues int64 `gorm:"column:leagues"`
		Stamina int64 `gorm:"column:stamina"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT COUNT(*) FILTER (WHERE mode = 8 AND state = 2) AS lessons,
		        COUNT(*) FILTER (WHERE mode = 3 AND state = 2) AS leagues,
		        COALESCE(SUM(stamina_cost), 0) AS stamina
		 FROM live_sessions WHERE user_id = ? AND completed_at IS NOT NULL`,
		userID,
	).Scan(&sess).Error; err != nil {
		return err
	}
	metrics[2] = sess.Lessons
	metrics[32] = sess.Leagues
	metrics[5] = sess.Stamina
	metrics[39] = sess.Stamina
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM live_results WHERE user_id = ? AND star_act_score > 0`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[22] = 1
	}

	var storedRows []emMissionRow
	if err := db.WithContext(ctx).Raw(
		`SELECT mission_master_id, progress FROM mission_progress
		 WHERE user_id = ? AND period_key = 'permanent' AND mission_master_id >= 1 AND mission_master_id <= 42`,
		userID,
	).Scan(&storedRows).Error; err != nil {
		return err
	}
	storedProg := make(map[int64]int64, len(storedRows))
	for _, r := range storedRows {
		storedProg[r.MissionMasterID] = r.Progress
	}
	for id := range masters {
		if id%6 != 0 {
			if _, ok := metrics[id]; !ok {
				metrics[id] = storedProg[id]
			}
		}
	}

	// C# iterates metrics.Values in Dictionary insertion order.
	// Order matches BeginnerMissionProgress.cs assignment sequence:
	// Profile (7,13,19,25,31,37,27,28,29), Characters (8,14,33,34), Posters (15,16),
	// Photos (10,26), Album (11), Stamps (21), Circle (38), Auditions (4,40),
	// Stories (1,23), Lives (3,20,35,41,2,32,39,5,22), then remaining TryAdd ids (9,17).
	metricOrder := []int64{
		7, 13, 19, 25, 31, 37, 27, 28, 29,
		8, 14, 33, 34,
		15, 16,
		10, 26,
		11, 21, 38,
		4, 40,
		1, 23,
		3, 20, 35, 41, 2, 32, 39, 5, 22,
		9, 17,
	}
	seenMetric := make(map[int64]bool, len(metricOrder))
	for _, id := range metricOrder {
		seenMetric[id] = true
	}
	extraMetricIDs := make([]int64, 0)
	for id := range metrics {
		if !seenMetric[id] {
			extraMetricIDs = append(extraMetricIDs, id)
		}
	}
	sort.Slice(extraMetricIDs, func(i, j int) bool { return extraMetricIDs[i] < extraMetricIDs[j] })
	metricIDs := append(metricOrder, extraMetricIDs...)
	for _, id := range metricIDs {
		if !masters[id] {
			continue
		}
		if err := upsert(ctx, db, userID, id, metrics[id], true, exact[id]); err != nil {
			return err
		}
	}

	// Aggregates: 6, 12, 18, 24, 30, 36, 42 computed from completed rows.
	// C# checks each mission's current stage goal and updates the completed set
	// after each aggregate update so 42 sees fresh 6/12/... states.
	completedSet := make(map[int64]bool)
	var completedRows []struct {
		MissionMasterID      int64  `gorm:"column:mission_master_id"`
		Progress             int64  `gorm:"column:progress"`
		Status               int32  `gorm:"column:status"`
		ClaimedAt            *int64 `gorm:"column:claimed_at"`
		CurrentStageMasterID int64  `gorm:"column:current_stage_master_id"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT mission_master_id, progress, status, claimed_at, current_stage_master_id FROM mission_progress
		 WHERE user_id = ? AND period_key = 'permanent' AND mission_master_id >= 1 AND mission_master_id <= 42`,
		userID,
	).Scan(&completedRows).Error; err != nil {
		return err
	}
	for _, r := range completedRows {
		claimedOrCleared := r.ClaimedAt != nil
		if m, ok := s.findMissionMaster(r.MissionMasterID); ok {
			stages := emSortedStages(m)
			idx := emFindStageIndex(stages, r.CurrentStageMasterID)
			if idx >= 0 {
				claimedOrCleared = claimedOrCleared || (r.Status >= emStatusCleared && stages[idx].StageGoalValue > 0 && r.Progress >= stages[idx].StageGoalValue)
			}
		}
		if claimedOrCleared {
			completedSet[r.MissionMasterID] = true
		}
	}
	for _, id := range []int64{6, 12, 18, 24, 30, 36, 42} {
		if !masters[id] {
			continue
		}
		var count int64
		for cid := range completedSet {
			if id == 42 {
				if cid <= 41 {
					count++
				}
			} else if cid >= id-5 && cid < id {
				count++
			}
		}
		if err := upsert(ctx, db, userID, id, count, true, true); err != nil {
			return err
		}
		m, ok := s.findMissionMaster(id)
		if ok {
			stages := emSortedStages(m)
			cleared := count >= stages[0].StageGoalValue
			if !cleared {
				delete(completedSet, id)
			} else {
				completedSet[id] = true
			}
		}
	}
	return nil
}

// emUnlockedBeginnerMissionIDs mirrors C# GetUnlockedBeginnerMissionIdsAsync.
// Returns nil when no active gradual group is applicable (no unlock filter).
func (s *EventsMissionsService) emUnlockedBeginnerMissionIDs(ctx context.Context, db *gorm.DB, userID int64, md *protocol.MasterDatabase, now time.Time) (map[int64]bool, error) {
	if md == nil || md.GradualMissionGroupMaster == nil {
		return nil, nil
	}
	groups := md.GradualMissionGroupMaster.All()
	var active *protocol.GradualMissionGroupMaster
	for i := range groups {
		g := &groups[i]
		if g.Id <= 0 || !emMissionIsActive(protocol.MissionMaster{StartDate: g.StartDate, EndDate: g.EndDate}, now) {
			continue
		}
		if active == nil || g.StartDate.After(active.StartDate) || (g.StartDate.Equal(active.StartDate) && g.Id > active.Id) {
			active = g
		}
	}
	if active == nil {
		return nil, nil
	}
	var startAt *int64
	if err := db.WithContext(ctx).Raw(
		`SELECT start_at FROM gradual_mission_groups WHERE user_id = ? AND group_master_id = ?`,
		userID, active.Id,
	).Scan(&startAt).Error; err != nil {
		return nil, err
	}
	if startAt == nil || *startAt <= 0 {
		return map[int64]bool{}, nil
	}
	unlockDay := emUnlockedBeginnerDay(*startAt, now)
	out := make(map[int64]bool)
	for _, gm := range active.Missions {
		if gm == nil || gm.Days <= 0 {
			continue
		}
		for _, mid := range gm.MissionMasterIds {
			if mid <= 0 || out[mid] {
				continue
			}
			if gm.Days <= unlockDay {
				out[mid] = true
			}
		}
	}
	return out, nil
}

func emUnlockedBeginnerDay(startAt int64, now time.Time) int64 {
	startJST := time.UnixMilli(startAt).In(jstOffset)
	firstJST := time.Date(startJST.Year(), startJST.Month(), startJST.Day(), 5, 0, 0, 0, jstOffset)
	nowJST := now.In(jstOffset)
	if nowJST.Before(firstJST) {
		return 0
	}
	return int64(nowJST.Sub(firstJST).Hours()/24) + 1
}

// ReceivePickupCharacterMissionRewards claims pickup character mission detail rewards.
func (s *EventsMissionsService) ReceivePickupCharacterMissionRewards(ctx context.Context, userID, missionMasterID int64, detailMasterID *int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	if s.c.MasterData == nil || s.c.MasterData.Current() == nil {
		return nil, emError(404, "mission_master_not_found", ErrEventMissionNotFound)
	}
	md := s.c.MasterData.Current()
	if md.PickupCharacterMissionMaster == nil || md.PickupCharacterMissionDetailGroupMaster == nil {
		return nil, emError(404, "mission_master_not_found", ErrEventMissionNotFound)
	}
	master, ok := md.PickupCharacterMissionMaster.Find(missionMasterID)
	if !ok {
		return nil, emError(404, "mission_master_not_found", ErrEventMissionNotFound)
	}
	group, ok := md.PickupCharacterMissionDetailGroupMaster.Find(master.PickupCharacterMissionDetailGroupMasterId)
	if !ok || len(group.Details) == 0 {
		return nil, emError(404, "detail_group_master_not_found", ErrEventMissionNotFound)
	}
	now := s.nowTime()
	if (!master.StartDate.IsZero() && now.Before(master.StartDate)) || (!master.EndDate.IsZero() && !now.Before(master.EndDate)) {
		return nil, emError(400, "mission_not_active", ErrEventMissionNotEligible)
	}
	nowMs := now.UnixMilli()

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var ch struct {
			ID             int64 `gorm:"column:id"`
			Level          int32 `gorm:"column:level"`
			AwakeningLevel int32 `gorm:"column:awakening_level"`
			BloomLevel     int32 `gorm:"column:bloom_level"`
			TalentStage    int32 `gorm:"column:talent_stage"`
			SenseLevel     int32 `gorm:"column:sense_level"`
			SecondarySense int32 `gorm:"column:secondary_sense_level"`
			ReadOrder      int32 `gorm:"column:read_episode_order"`
		}
		if err := tx.Raw(
			`SELECT id, level, awakening_level, bloom_level, talent_stage, sense_level, secondary_sense_level, read_episode_order
			 FROM character_instances WHERE user_id = ? AND character_master_id = ? ORDER BY protocol_object_id LIMIT 1`,
			userID, master.CharacterMasterId,
		).Scan(&ch).Error; err != nil {
			return err
		}
		if ch.ID == 0 {
			return emError(400, "character_not_owned", ErrEventMissionDenied)
		}

		var rawMsgpack []byte
		if err := tx.Raw(`SELECT received_detail_master_ids_msgpack FROM pickup_character_mission_states WHERE user_id = ? AND mission_master_id = ?`, userID, missionMasterID).Scan(&rawMsgpack).Error; err != nil {
			return err
		}
		received := make(map[int64]bool)
		if len(rawMsgpack) > 0 {
			var ids []int64
			if err := msgpack.Unmarshal(rawMsgpack, &ids); err == nil {
				for _, id := range ids {
					received[id] = true
				}
			}
		}

		details := make([]*protocol.PickupCharacterMissionDetailMaster, 0, len(group.Details))
		for _, d := range group.Details {
			if d != nil {
				details = append(details, d)
			}
		}
		sort.SliceStable(details, func(i, j int) bool {
			if details[i].Order != details[j].Order {
				return details[i].Order < details[j].Order
			}
			return details[i].Id < details[j].Id
		})

		currentVal := func(c protocol.PickupCharacterMissionCheckCondition) int64 {
			switch c {
			case protocol.PickupCharacterMissionCheckCondition_Level:
				return int64(ch.Level)
			case protocol.PickupCharacterMissionCheckCondition_AwakeningPhase:
				return int64(ch.AwakeningLevel)
			case protocol.PickupCharacterMissionCheckCondition_TalentStage:
				t := ch.TalentStage
				if ch.BloomLevel > t {
					t = ch.BloomLevel
				}
				return int64(t)
			case protocol.PickupCharacterMissionCheckCondition_SenseLevel:
				s1 := ch.SenseLevel
				if ch.SecondarySense > s1 {
					s1 = ch.SecondarySense
				}
				return int64(s1)
			case protocol.PickupCharacterMissionCheckCondition_EpisodeOrder:
				return int64(ch.ReadOrder)
			default:
				return 0
			}
		}

		grants := make([]emRewardGrant, 0)
		claimedIDs := make([]int64, 0)
		for _, d := range details {
			if d.Id <= 0 || received[d.Id] || currentVal(d.CheckCondition) < int64(d.GoalValue) {
				continue
			}
			if detailMasterID != nil && d.Id != *detailMasterID {
				continue
			}
			claimedIDs = append(claimedIDs, d.Id)
			for _, rw := range d.Rewards {
				if rw != nil && rw.ThingQuantity > 0 {
					grants = append(grants, emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity})
				}
			}
		}
		if detailMasterID != nil {
			exists := false
			for _, d := range details {
				if d.Id == *detailMasterID {
					exists = true
					break
				}
			}
			if !exists {
				return emError(404, "mission_detail_not_found", ErrEventMissionNotFound)
			}
			if received[*detailMasterID] {
				return emError(400, "mission_detail_already_received", ErrEventMissionNotEligible)
			}
			if len(claimedIDs) == 0 {
				return emError(400, "mission_detail_not_cleared", ErrEventMissionNotEligible)
			}
		}

		allReceived := make([]int64, 0, len(received)+len(claimedIDs))
		for id := range received {
			allReceived = append(allReceived, id)
		}
		allReceived = append(allReceived, claimedIDs...)
		sort.Slice(allReceived, func(i, j int) bool { return allReceived[i] < allReceived[j] })
		uniq := make([]int64, 0, len(allReceived))
		var prev int64 = -1
		for _, v := range allReceived {
			if v != prev {
				uniq = append(uniq, v)
				prev = v
			}
		}
		encoded, err := msgpack.Marshal(uniq)
		if err != nil {
			return err
		}
		if err := tx.Exec(
			`INSERT INTO pickup_character_mission_states (user_id, mission_master_id, received_detail_master_ids_msgpack, updated_at, revision)
			 VALUES (?, ?, ?, ?, 1)
			 ON CONFLICT (user_id, mission_master_id)
			 DO UPDATE SET received_detail_master_ids_msgpack = EXCLUDED.received_detail_master_ids_msgpack,
			               updated_at = EXCLUDED.updated_at,
			               revision = pickup_character_mission_states.revision + 1`,
			userID, missionMasterID, encoded, nowMs,
		).Error; err != nil {
			return err
		}

		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.PickupCharacterMission{
			PickupCharacterMissionMasterId: missionMasterID,
			ReceivedDetailMasterIds:        uniq,
		}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// MissionPassReceiveRewards claims mission pass free (and unlocked premium) phase rewards.
func (s *EventsMissionsService) MissionPassReceiveRewards(ctx context.Context, userID, missionPassID int64) (*EventMissionResult[*protocol.MissionPassRewardsResult], error) {
	res := newEMResult(&protocol.MissionPassRewardsResult{
		MissionPassRewards: []*protocol.ReceivedThing{},
		RewardResult:       protocol.MissionPassRewardStatus_NotReceived,
	})
	if s.c.MasterData == nil || s.c.MasterData.Current() == nil || s.c.MasterData.Current().MissionPassMaster == nil {
		return res, emError(404, "mission_pass_master_not_found", ErrEventMissionNotFound)
	}
	md := s.c.MasterData.Current()
	master, ok := md.MissionPassMaster.Find(missionPassID)
	if !ok {
		return res, emError(404, "mission_pass_master_not_found", ErrEventMissionNotFound)
	}
	now := s.nowTime()
	if (!master.StartDate.IsZero() && now.Before(master.StartDate)) || (!master.EndDate.IsZero() && !now.Before(master.EndDate)) {
		return res, emError(400, "mission_pass_not_active", ErrEventMissionNotEligible)
	}
	details := make([]*protocol.MissionPassDetailMaster, 0)
	if md.MissionPassDetailMaster != nil {
		for _, d := range md.MissionPassDetailMaster.All() {
			d := d
			if d.Phase > 0 && d.ClearPoint >= 0 && (d.MissionPassMasterId == nil || *d.MissionPassMasterId <= 0 || *d.MissionPassMasterId == missionPassID) {
				details = append(details, &d)
			}
		}
	}
	sort.SliceStable(details, func(i, j int) bool { return details[i].Phase < details[j].Phase })

	nowMs := now.UnixMilli()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var state struct {
			Points             int64  `gorm:"column:points"`
			PremiumUnlocked    bool   `gorm:"column:premium_unlocked"`
			FreeClaimedJSON    string `gorm:"column:free_claimed_json"`
			PremiumClaimedJSON string `gorm:"column:premium_claimed_json"`
			Found              int    `gorm:"column:found"`
		}
		rows, err := tx.Raw(`SELECT points, premium_unlocked, free_claimed_json::text AS free_claimed_json, premium_claimed_json::text AS premium_claimed_json, 1 AS found FROM mission_pass_states WHERE user_id = ? AND mission_pass_master_id = ? FOR UPDATE`, userID, missionPassID).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		if rows.Next() {
			if err := tx.ScanRows(rows, &state); err != nil {
				return err
			}
		}
		if state.Found == 0 {
			return emError(500, "mission_pass_state_missing", ErrEventMissionInvalid)
		}
		freeClaimed := make(map[int]bool)
		premClaimed := make(map[int]bool)
		_ = json.Unmarshal([]byte(state.FreeClaimedJSON), &freeClaimed)
		_ = json.Unmarshal([]byte(state.PremiumClaimedJSON), &premClaimed)
		points := state.Points
		if master.ItemMasterId > 0 {
			var itemQty int64
			_ = tx.Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, userID, int32(protocol.ThingTypes_Item), master.ItemMasterId).Scan(&itemQty).Error
			if itemQty > points {
				points = itemQty
			}
		}
		grants := make([]emRewardGrant, 0)
		anyClaimed := false
		notPaidSp := false
		for _, d := range details {
			if points < int64(d.ClearPoint) {
				continue
			}
			if !freeClaimed[int(d.Phase)] {
				for _, rw := range d.Rewards {
					if rw != nil && rw.ThingQuantity > 0 && !rw.IsSp {
						grants = append(grants, emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity})
					}
				}
				freeClaimed[int(d.Phase)] = true
				anyClaimed = true
			}
			if state.PremiumUnlocked && !premClaimed[int(d.Phase)] {
				for _, rw := range d.Rewards {
					if rw != nil && rw.ThingQuantity > 0 && rw.IsSp {
						grants = append(grants, emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity})
					}
				}
				premClaimed[int(d.Phase)] = true
				anyClaimed = true
			} else if !state.PremiumUnlocked {
				for _, rw := range d.Rewards {
					if rw != nil && rw.IsSp {
						notPaidSp = true
					}
				}
			}
		}
		freeArr := make([]int, 0, len(freeClaimed))
		for k := range freeClaimed {
			freeArr = append(freeArr, k)
		}
		sort.Ints(freeArr)
		premArr := make([]int, 0, len(premClaimed))
		for k := range premClaimed {
			premArr = append(premArr, k)
		}
		sort.Ints(premArr)
		freeJSON, _ := json.Marshal(freeArr)
		premJSON, _ := json.Marshal(premArr)
		if err := tx.Exec(
			`UPDATE mission_pass_states
			 SET points = ?, free_claimed_json = ?::jsonb, premium_claimed_json = ?::jsonb, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND mission_pass_master_id = ?`,
			points, string(freeJSON), string(premJSON), nowMs, userID, missionPassID,
		).Error; err != nil {
			return err
		}
		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload.MissionPassRewards = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		if anyClaimed {
			res.Payload.RewardResult = protocol.MissionPassRewardStatus_ReceiveSuccess
		} else if notPaidSp {
			res.Payload.RewardResult = protocol.MissionPassRewardStatus_NotPaidSpItem
		} else {
			res.Payload.RewardResult = protocol.MissionPassRewardStatus_NotReachedPoint
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, nil
}

// ExchangeMissionPoint exchanges paid jewel for active mission pass points.
func (s *EventsMissionsService) ExchangeMissionPoint(ctx context.Context, userID int64, unit int32) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	if unit <= 0 {
		return res, emError(400, "invalid_unit", ErrEventMissionInvalid)
	}
	md := s.c.MasterData.Current()
	var pass *protocol.MissionPassMaster
	if md != nil && md.MissionPassMaster != nil {
		now := s.nowTime()
		all := md.MissionPassMaster.All()
		sort.SliceStable(all, func(i, j int) bool {
			if !all[i].StartDate.Equal(all[j].StartDate) {
				return all[i].StartDate.After(all[j].StartDate)
			}
			return all[i].Id > all[j].Id
		})
		for i := range all {
			p := all[i]
			if (p.StartDate.IsZero() || !now.Before(p.StartDate)) && (p.EndDate.IsZero() || now.Before(p.EndDate)) {
				pass = &p
				break
			}
		}
	}
	if pass == nil || pass.ItemMasterId <= 0 {
		return res, emError(400, "no_active_mission_pass", ErrEventMissionNotEligible)
	}
	const paidJewelPerUnit = int64(200)
	const pointPerUnit = int64(400)
	const pointSoftLimit = int64(20000)
	const pointFinalLimit = int64(20399)
	cost := int64(unit) * paidJewelPerUnit
	gain := int64(unit) * pointPerUnit
	nowMs := s.nowMs()

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var paidJewel int64
		_ = tx.Raw(`SELECT paid_amount FROM asset_wallets WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0`, userID, emCurrencyJewel).Scan(&paidJewel).Error
		var curPoints int64
		_ = tx.Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, userID, int32(protocol.ThingTypes_Item), pass.ItemMasterId).Scan(&curPoints).Error
		maxPointUnits := int64(0)
		if curPoints < pointSoftLimit {
			maxPointUnits = (pointFinalLimit - curPoints) / pointPerUnit
		}
		if int64(unit) > maxPointUnits || cost > paidJewel {
			return emError(400, "insufficient_point_capacity_or_jewel", ErrEventMissionNotEligible)
		}
		res1 := tx.Exec(
			`UPDATE asset_wallets SET paid_amount = paid_amount - ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0 AND paid_amount >= ?`,
			cost, nowMs, userID, emCurrencyJewel, cost,
		)
		if res1.Error != nil {
			return res1.Error
		}
		if res1.RowsAffected == 0 {
			return emError(400, "insufficient_paid_jewel", ErrEventMissionNotEligible)
		}
		stock, objID, err := s.addStack(ctx, tx, userID, int32(protocol.ThingTypes_Item), pass.ItemMasterId, gain)
		if err != nil {
			return err
		}
		res.Payload.IsSuccess = true
		res.Updates = append(res.Updates,
			protocol.IDataObjectUnion{Value: &protocol.Item{Id: objID, ItemMasterId: pass.ItemMasterId, Stock: int32(stock)}},
			protocol.IDataObjectUnion{Value: s.readCurrency(ctx, tx, userID)},
		)
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// Event state and reward logic (event_user_states, event_reward_claims, etc.)
// ---------------------------------------------------------------------------

func (s *EventsMissionsService) upsertEventUserState(ctx context.Context, db *gorm.DB, userID int64, eventType int32, eventMasterID int64, mutate func(*emEventUserState)) (*emEventUserState, error) {
	var state emEventUserState
	nowMs := s.nowMs()
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND event_type = ? AND event_master_id = ?", userID, eventType, eventMasterID).
		First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		state = emEventUserState{
			UserID:        userID,
			EventMasterID: eventMasterID,
			EventType:     eventType,
			StateJSON:     "{}",
			StartedAt:     &nowMs,
			UpdatedAt:     nowMs,
			Revision:      1,
		}
		if eventType == emEventTypeStory || eventType == emEventTypeNoneStory {
			state.LoginDays = 1
		}
		if mutate != nil {
			mutate(&state)
		}
		if state.StateJSON == "" {
			state.StateJSON = "{}"
		}
		err = db.WithContext(ctx).Exec(
			`INSERT INTO event_user_states
			 (user_id, event_master_id, event_type, phase, points, rank_score, read_tips, login_days, state_json, started_at, updated_at, revision, camp_type, camp_support_point)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?, ?, 1, ?, ?)`,
			userID, eventMasterID, eventType, state.Phase, state.Points, state.RankScore, state.ReadTips,
			state.LoginDays, state.StateJSON, state.StartedAt, nowMs, state.CampType, state.CampSupportPoint,
		).Error
		return &state, err
	}
	if err != nil {
		return nil, err
	}
	if mutate != nil {
		mutate(&state)
	}
	if state.StateJSON == "" {
		state.StateJSON = "{}"
	}
	state.UpdatedAt = nowMs
	state.Revision++
	err = db.WithContext(ctx).Exec(
		`UPDATE event_user_states
		 SET phase = ?, points = ?, rank_score = ?, read_tips = ?, login_days = ?, state_json = ?::jsonb,
		     updated_at = ?, revision = ?, camp_type = ?, camp_support_point = ?
		 WHERE user_id = ? AND event_type = ? AND event_master_id = ?`,
		state.Phase, state.Points, state.RankScore, state.ReadTips, state.LoginDays, state.StateJSON,
		state.UpdatedAt, state.Revision, state.CampType, state.CampSupportPoint, userID, eventType, eventMasterID,
	).Error
	return &state, err
}

// MarkEventTips persists read_tips in event_user_states and returns the updated Event/StoryEvent object.
func (s *EventsMissionsService) MarkEventTips(ctx context.Context, userID int64, eventType int32, eventMasterID int64) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	md := s.c.MasterData.Current()
	if md == nil {
		return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	switch eventType {
	case emEventTypeStory:
		if md.StoryEventMaster == nil {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
		if _, ok := md.StoryEventMaster.Find(eventMasterID); !ok {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	case emEventTypeNoneStory:
		if md.EventMaster == nil {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
		if _, ok := md.EventMaster.Find(eventMasterID); !ok {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	case emEventTypeCharacterPt:
		if md.CharacterPointEventMaster == nil {
			return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
		}
		if _, ok := md.CharacterPointEventMaster.Find(eventMasterID); !ok {
			return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
		}
	}
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		state, err := s.upsertEventUserState(ctx, tx, userID, eventType, eventMasterID, func(st *emEventUserState) {
			st.ReadTips = true
		})
		if err != nil {
			return err
		}
		res.Payload.IsSuccess = true
		ptsTime := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
		if state.PointsUpdatedAt != nil {
			ptsTime = time.UnixMilli(*state.PointsUpdatedAt).UTC()
		}
		var lastRank *int32
		if state.RankScore > 0 {
			v := int32(state.RankScore)
			lastRank = &v
		}
		if eventType == emEventTypeStory {
			res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.StoryEvent{
				Id:                       eventMasterID,
				StoryEventMasterId:       eventMasterID,
				TotalAcquiredPoint:       int32(state.Points),
				AcquiredPointUpdatedDate: ptsTime,
				LastRank:                 lastRank,
				ReadTips:                 state.ReadTips,
				LoginDays:                state.LoginDays,
			}})
		} else if eventType == emEventTypeCharacterPt {
			stateMeta := struct {
				ProtocolObjectID int64 `json:"protocolObjectId"`
				GroupValue       int64 `json:"groupValue"`
			}{}
			_ = json.Unmarshal([]byte(state.StateJSON), &stateMeta)
			if stateMeta.ProtocolObjectID <= 0 {
				stateMeta.ProtocolObjectID = eventMasterID
			}
			var cbPtr *int64
			if stateMeta.GroupValue > 0 {
				v := stateMeta.GroupValue
				cbPtr = &v
			}
			res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.CharacterPointEvent{
				Id:                          stateMeta.ProtocolObjectID,
				CharacterPointEventMasterId: eventMasterID,
				CharacterBaseMasterId:       cbPtr,
				TotalAcquiredPoint:          int32(state.Points),
				LastRank:                    int32(state.RankScore),
				ReadTips:                    state.ReadTips,
			}})
		} else {
			res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.Event{
				Id:                       eventMasterID,
				EventMasterId:            eventMasterID,
				TotalAcquiredPoint:       int32(state.Points),
				AcquiredPointUpdatedDate: ptsTime,
				LastRank:                 lastRank,
				ReadTips:                 state.ReadTips,
				LoginDays:                state.LoginDays,
			}})
		}
		return nil
	})
	if err != nil {
		res.Payload.IsSuccess = false
		return res, err
	}
	return res, nil
}

// GetCharacterPointEventInformation returns current character point event totals.
func (s *EventsMissionsService) GetCharacterPointEventInformation(ctx context.Context, userID, eventMasterID int64) (*EventMissionResult[*protocol.CharacterPointEventInformationResult], error) {
	res := newEMResult(&protocol.CharacterPointEventInformationResult{})
	md := s.c.MasterData.Current()
	if md == nil || md.CharacterPointEventMaster == nil {
		return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.CharacterPointEventMaster.Find(eventMasterID); !ok {
		return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
	}
	var state emEventUserState
	err := s.c.DB.WithContext(ctx).
		Where("user_id = ? AND event_type = ? AND event_master_id = ?", userID, emEventTypeCharacterPt, eventMasterID).
		First(&state).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	res.Payload.CurrentTotalPoint = state.Points
	return res, nil
}

// SetCharacterPointEventCharacter persists the selected character for a CharacterPoint event.
func (s *EventsMissionsService) SetCharacterPointEventCharacter(ctx context.Context, userID, eventMasterID, charBaseMasterID int64) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	md := s.c.MasterData.Current()
	if md == nil || md.CharacterPointEventMaster == nil {
		return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.CharacterPointEventMaster.Find(eventMasterID); !ok {
		return res, emError(404, "character_point_event_master_not_found", ErrEventMissionNotFound)
	}
	if md.CharacterBaseMaster != nil {
		if _, ok := md.CharacterBaseMaster.Find(charBaseMasterID); !ok {
			return res, emError(404, "character_base_master_not_found", ErrEventMissionNotFound)
		}
	}
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var cnt int64
		_ = tx.Raw(`SELECT count(*) FROM character_instances WHERE user_id = ? AND character_base_master_id = ?`, userID, charBaseMasterID).Scan(&cnt).Error
		if cnt == 0 {
			return emError(409, "character_not_owned", ErrEventMissionConflict)
		}
		protoID, err := s.nextProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		state, err := s.upsertEventUserState(ctx, tx, userID, emEventTypeCharacterPt, eventMasterID, func(st *emEventUserState) {
			m := map[string]any{}
			_ = json.Unmarshal([]byte(st.StateJSON), &m)
			if _, ok := m["protocolObjectId"]; !ok {
				m["protocolObjectId"] = protoID
			}
			m["groupValue"] = charBaseMasterID
			raw, _ := json.Marshal(m)
			st.StateJSON = string(raw)
		})
		if err != nil {
			return err
		}
		if err := s.upsertEventProgressEntry(ctx, tx, userID, eventMasterID, emProgressSelectedCh, 0, charBaseMasterID); err != nil {
			return err
		}
		var meta struct {
			ProtocolObjectID int64 `json:"protocolObjectId"`
			GroupValue       int64 `json:"groupValue"`
		}
		_ = json.Unmarshal([]byte(state.StateJSON), &meta)
		if meta.ProtocolObjectID <= 0 {
			meta.ProtocolObjectID = eventMasterID
		}
		var cbPtr *int64
		if meta.GroupValue > 0 {
			v := meta.GroupValue
			cbPtr = &v
		}
		res.Payload.IsSuccess = true
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.CharacterPointEvent{
			Id:                          meta.ProtocolObjectID,
			CharacterPointEventMasterId: eventMasterID,
			CharacterBaseMasterId:       cbPtr,
			TotalAcquiredPoint:          int32(state.Points),
			LastRank:                    int32(state.RankScore),
			ReadTips:                    state.ReadTips,
		}})
		return nil
	})
	if err != nil {
		res.Payload.IsSuccess = false
		return res, err
	}
	return res, nil
}

func (s *EventsMissionsService) upsertEventProgressEntry(ctx context.Context, db *gorm.DB, userID, eventMasterID int64, progressType int32, progressMasterID, value int64) error {
	return db.WithContext(ctx).Exec(
		`INSERT INTO event_progress_entries (user_id, event_master_id, progress_type, progress_master_id, value, status, updated_at)
		 VALUES (?, ?, ?, ?, ?, 1, ?)
		 ON CONFLICT (user_id, event_master_id, progress_type, progress_master_id)
		 DO UPDATE SET value = EXCLUDED.value, status = 1, updated_at = EXCLUDED.updated_at`,
		userID, eventMasterID, progressType, progressMasterID, value, s.nowMs(),
	).Error
}

type emThresholdReward struct {
	id        int64
	threshold int64
	grants    []emRewardGrant
}

func (s *EventsMissionsService) claimEventThresholds(ctx context.Context, userID int64, eventMasterID int64, eventType int32, rewardType int32, rewards []emThresholdReward) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var points int64
		_ = tx.Raw(`SELECT points FROM event_user_states WHERE user_id = ? AND event_master_id = ? AND event_type = ?`, userID, eventMasterID, eventType).Scan(&points).Error
		var claimedIDs []int64
		if err := tx.Raw(`SELECT reward_master_id FROM event_reward_claims WHERE user_id = ? AND event_master_id = ? AND reward_type = ?`, userID, eventMasterID, rewardType).Scan(&claimedIDs).Error; err != nil {
			return err
		}
		claimed := make(map[int64]bool, len(claimedIDs))
		for _, id := range claimedIDs {
			claimed[id] = true
		}
		nowMs := s.nowMs()
		grants := make([]emRewardGrant, 0)
		for _, r := range rewards {
			if r.id <= 0 || claimed[r.id] || points < r.threshold {
				continue
			}
			if err := tx.Exec(
				`INSERT INTO event_reward_claims (user_id, event_master_id, reward_type, reward_master_id, claimed_at)
				 VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				userID, eventMasterID, rewardType, r.id, nowMs,
			).Error; err != nil {
				return err
			}
			grants = append(grants, r.grants...)
		}
		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ReceiveTotalPointEventReward claims point threshold rewards for a TotalPointEvent.
func (s *EventsMissionsService) ReceiveTotalPointEventReward(ctx context.Context, userID, eventMasterID int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	md := s.c.MasterData.Current()
	if md == nil || md.TotalPointEventMaster == nil || md.TotalPointEventRewardMaster == nil {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.TotalPointEventMaster.Find(eventMasterID); !ok {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	list := make([]emThresholdReward, 0)
	for _, r := range md.TotalPointEventRewardMaster.All() {
		if r.TotalPointEventMasterId == eventMasterID && r.Id > 0 && r.Point >= 0 {
			list = append(list, emThresholdReward{
				id:        r.Id,
				threshold: r.Point,
				grants:    []emRewardGrant{{Type: r.ThingType, MasterID: r.ThingId, Quantity: r.ThingQuantity}},
			})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].id < list[j].id })
	return s.claimEventThresholds(ctx, userID, eventMasterID, emEventTypeTotalPoint, emRewardTotalPoint, list)
}

// ReceiveCircleEventCirclePointReward claims circle point threshold rewards.
func (s *EventsMissionsService) ReceiveCircleEventCirclePointReward(ctx context.Context, userID, circleEventMasterID int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	md := s.c.MasterData.Current()
	if md == nil || md.CircleEventMaster == nil || md.CircleEventCirclePointRewardMaster == nil {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	circleRowID := circleEventMasterID
	if _, ok := md.CircleEventMaster.Find(circleEventMasterID); !ok {
		found := false
		for _, ce := range md.CircleEventMaster.All() {
			if ce.EventMasterId == circleEventMasterID {
				circleRowID = ce.Id
				found = true
				break
			}
		}
		if !found {
			return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	}
	list := make([]emThresholdReward, 0)
	for _, r := range md.CircleEventCirclePointRewardMaster.All() {
		if r.CircleEventMasterId == circleRowID && r.Id > 0 && r.Point >= 0 {
			list = append(list, emThresholdReward{
				id:        r.Id,
				threshold: r.Point,
				grants:    []emRewardGrant{{Type: r.ThingType, MasterID: r.ThingId, Quantity: r.ThingQuantity}},
			})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].id < list[j].id })
	return s.claimEventThresholds(ctx, userID, circleEventMasterID, emEventTypeCircle, emRewardCirclePoint, list)
}

// ResetCircleEventMissionCount increments the circle mission refresh count.
func (s *EventsMissionsService) ResetCircleEventMissionCount(ctx context.Context, userID, circleEventMasterID int64) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	md := s.c.MasterData.Current()
	if md == nil || md.CircleEventMaster == nil {
		return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.CircleEventMaster.Find(circleEventMasterID); !ok {
		return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	nowMs := s.nowMs()
	err := s.c.DB.WithContext(ctx).Exec(
		`INSERT INTO event_progress_entries (user_id, event_master_id, progress_type, progress_master_id, value, status, updated_at)
		 VALUES (?, ?, ?, 0, 1, 1, ?)
		 ON CONFLICT (user_id, event_master_id, progress_type, progress_master_id)
		 DO UPDATE SET value = event_progress_entries.value + 1, updated_at = EXCLUDED.updated_at`,
		userID, circleEventMasterID, emProgressCircleFresh, nowMs,
	).Error
	res.Payload.IsSuccess = err == nil
	return res, err
}

// SelectCamp persists camp selection into event_user_states.
func (s *EventsMissionsService) SelectCamp(ctx context.Context, userID, eventMasterID int64, campType int32) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	if campType != 1 && campType != 2 {
		return res, emError(400, "invalid_camp_selection", ErrEventMissionInvalid)
	}
	md := s.c.MasterData.Current()
	if md != nil && md.EventMaster != nil {
		if _, ok := md.EventMaster.Find(eventMasterID); !ok {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	}
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		_, err := s.upsertEventUserState(ctx, tx, userID, emEventTypeCamp, eventMasterID, func(st *emEventUserState) {
			st.CampType = campType
		})
		return err
	})
	res.Payload.IsSuccess = err == nil
	return res, err
}

// GrowStoryEventHighScoreBuffSetting persists high score buff level progression.
func (s *EventsMissionsService) GrowStoryEventHighScoreBuffSetting(ctx context.Context, userID, storyEventID, buffSettingID int64, levelTo int32) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	if levelTo <= 0 {
		return res, emError(400, "invalid_buff_level", ErrEventMissionInvalid)
	}
	md := s.c.MasterData.Current()
	if md != nil && md.StoryEventMaster != nil {
		if _, ok := md.StoryEventMaster.Find(storyEventID); !ok {
			return res, emError(404, "event_master_not_found", ErrEventMissionNotFound)
		}
	}
	var cur int64
	_ = s.c.DB.WithContext(ctx).Raw(
		`SELECT value FROM event_progress_entries WHERE user_id = ? AND event_master_id = ? AND progress_type = ? AND progress_master_id = ?`,
		userID, storyEventID, emProgressBuffLevel, buffSettingID,
	).Scan(&cur).Error
	if levelTo <= int32(cur) {
		return res, emError(409, "buff_level_not_increased", ErrEventMissionConflict)
	}
	if err := s.upsertEventProgressEntry(ctx, s.c.DB, userID, storyEventID, emProgressBuffLevel, buffSettingID, int64(levelTo)); err != nil {
		return res, err
	}
	res.Payload.IsSuccess = true
	return res, nil
}

// SaveDugongRunClearStatus records course clear state and claims newly satisfied DugongRun rewards.
func (s *EventsMissionsService) SaveDugongRunClearStatus(ctx context.Context, userID, courseMasterID int64, clearType int32) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	if clearType < 0 || clearType > 2 {
		return res, emError(400, "invalid_dugong_clear", ErrEventMissionInvalid)
	}
	md := s.c.MasterData.Current()
	if md == nil || md.DugongRunCourseMaster == nil {
		return nil, emError(404, "dugong_course_master_not_found", ErrEventMissionNotFound)
	}
	course, ok := md.DugongRunCourseMaster.Find(courseMasterID)
	if !ok {
		return nil, emError(404, "dugong_course_master_not_found", ErrEventMissionNotFound)
	}
	group := course.DugongRunCourseGroupId
	var eventID int64
	if course.EventMasterId != nil {
		eventID = *course.EventMasterId
	}
	nowMs := s.nowMs()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var stateJSON string
		_ = tx.Raw(`SELECT state_json::text FROM event_user_states WHERE user_id = ? AND event_type = ? AND event_master_id = ?`, userID, emEventTypeDugongRun, group).Scan(&stateJSON).Error
		clearedSet := make(map[int64]bool)
		noMistakeSet := make(map[int64]bool)
		var meta map[string]any
		if err := json.Unmarshal([]byte(stateJSON), &meta); err == nil {
			if arr, ok := meta["cleared_course_ids"].([]any); ok {
				for _, v := range arr {
					if f, ok := v.(float64); ok {
						clearedSet[int64(f)] = true
					}
				}
			}
			if arr, ok := meta["no_mistake_course_ids"].([]any); ok {
				for _, v := range arr {
					if f, ok := v.(float64); ok {
						noMistakeSet[int64(f)] = true
					}
				}
			}
		}
		if clearType > 0 {
			clearedSet[courseMasterID] = true
		}
		if clearType == 2 {
			noMistakeSet[courseMasterID] = true
		}
		clearedIDs := sortedInt64Keys(clearedSet)
		noMistakeIDs := sortedInt64Keys(noMistakeSet)
		metaJSON, _ := json.Marshal(map[string]any{
			"cleared_course_ids":    clearedIDs,
			"no_mistake_course_ids": noMistakeIDs,
		})
		if _, err := s.upsertEventUserState(ctx, tx, userID, emEventTypeDugongRun, group, func(st *emEventUserState) {
			st.StateJSON = string(metaJSON)
		}); err != nil {
			return err
		}

		groupCourses := make(map[int64]bool)
		for _, c := range md.DugongRunCourseMaster.All() {
			if c.DugongRunCourseGroupId == group && c.Id > 0 {
				groupCourses[c.Id] = true
			}
		}
		clearedCount := int64(0)
		for id := range clearedSet {
			if groupCourses[id] {
				clearedCount++
			}
		}
		var thresholds []emThresholdReward
		if md.DugongRunRewardMaster != nil {
			for _, rw := range md.DugongRunRewardMaster.All() {
				if rw.DugongRunCourseGroupId == group && rw.Id > 0 && int64(rw.RequiredClearCourseCount) <= clearedCount {
					thresholds = append(thresholds, emThresholdReward{
						id:        rw.Id,
						threshold: int64(rw.RequiredClearCourseCount),
						grants:    []emRewardGrant{{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity}},
					})
				}
			}
		}
		sort.SliceStable(thresholds, func(i, j int) bool { return thresholds[i].id < thresholds[j].id })

		var claimedIDs []int64
		if err := tx.Raw(`SELECT reward_master_id FROM event_reward_claims WHERE user_id = ? AND event_master_id = ? AND reward_type = ?`, userID, eventID, emRewardDugong).Scan(&claimedIDs).Error; err != nil {
			return err
		}
		claimed := make(map[int64]bool)
		for _, id := range claimedIDs {
			claimed[id] = true
		}
		grants := make([]emRewardGrant, 0)
		for _, t := range thresholds {
			if claimed[t.id] || t.threshold > clearedCount {
				continue
			}
			if err := tx.Exec(
				`INSERT INTO event_reward_claims (user_id, event_master_id, reward_type, reward_master_id, claimed_at)
				 VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				userID, eventID, emRewardDugong, t.id, nowMs,
			).Error; err != nil {
				return err
			}
			grants = append(grants, t.grants...)
		}
		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.DugongRun{
			Id:                     group,
			DugongRunCourseGroupId: group,
			ClearedCourseIds:       clearedIDs,
			NoMistakeCourseIds:     noMistakeIDs,
		}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func sortedInt64Keys(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ReceiveStoryEventCircleMissionReward records a circle mission reward claim in event_reward_claims.
func (s *EventsMissionsService) ReceiveStoryEventCircleMissionReward(ctx context.Context, userID, storyEventID, rewardID int64) (*EventMissionResult[*protocol.ReceivedThing], error) {
	res := newEMResult(&protocol.ReceivedThing{})
	md := s.c.MasterData.Current()
	if md == nil || md.StoryEventMaster == nil {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.StoryEventMaster.Find(storyEventID); !ok {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if rewardID <= 0 {
		return nil, emError(400, "invalid_reward_id", ErrEventMissionInvalid)
	}
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		return tx.Exec(
			`INSERT INTO event_reward_claims (user_id, event_master_id, reward_type, reward_master_id, claimed_at)
			 VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			userID, storyEventID, emRewardStoryCircle, rewardID, s.nowMs(),
		).Error
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ReceiveStoryEventCircleMissionAllRewards records progress for story event circle missions.
func (s *EventsMissionsService) ReceiveStoryEventCircleMissionAllRewards(ctx context.Context, userID, storyEventID int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	md := s.c.MasterData.Current()
	if md == nil || md.StoryEventMaster == nil {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if _, ok := md.StoryEventMaster.Find(storyEventID); !ok {
		return nil, emError(404, "event_master_not_found", ErrEventMissionNotFound)
	}
	if md.StoryEventCircleMissionMaster != nil {
		err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
			for _, m := range md.StoryEventCircleMissionMaster.All() {
				if m.StoryEventMasterId != storyEventID {
					continue
				}
				if err := s.upsertEventProgressEntry(ctx, tx, userID, storyEventID, 2, m.Id, m.GoalCount); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

// ResetEventBoxGacha resets a box gacha's state.
func (s *EventsMissionsService) ResetEventBoxGacha(ctx context.Context, userID, boxGachaMasterID int64) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	md := s.c.MasterData.Current()
	if md == nil || md.EventBoxGachaMaster == nil {
		return res, emError(404, "box_gacha_master_not_found", ErrEventMissionNotFound)
	}
	gacha, ok := md.EventBoxGachaMaster.Find(boxGachaMasterID)
	if !ok {
		return res, emError(404, "box_gacha_master_not_found", ErrEventMissionNotFound)
	}
	nowMs := s.nowMs()
	err := s.c.DB.WithContext(ctx).Exec(
		`INSERT INTO event_box_gacha_states (user_id, event_master_id, box_index, draw_count, remaining_json, updated_at)
		 VALUES (?, ?, 1, 0, '{}', ?)
		 ON CONFLICT (user_id, event_master_id)
		 DO UPDATE SET box_index = 1, draw_count = 0, remaining_json = '{}', updated_at = EXCLUDED.updated_at`,
		userID, gacha.EventMasterId, nowMs,
	).Error
	res.Payload.IsSuccess = err == nil
	return res, err
}

// RollEventBoxGacha consumes box gacha item stacks and rolls prizes.
func (s *EventsMissionsService) RollEventBoxGacha(ctx context.Context, userID, detailMasterID int64) (*EventMissionResult[*protocol.EventBoxGachaRollResult], error) {
	res := newEMResult(&protocol.EventBoxGachaRollResult{
		ReceivedThings:                      []*protocol.ReceivedThing{},
		DrawnEventBoxGachaBoxThingMasterIds: []int64{},
	})
	md := s.c.MasterData.Current()
	if md == nil || md.EventBoxGachaMaster == nil || md.EventBoxGachaBoxMaster == nil {
		return res, emError(404, "box_gacha_master_not_found", ErrEventMissionNotFound)
	}
	var gacha *protocol.EventBoxGachaMaster
	var detail *protocol.EventBoxGachaDetailMaster
	for _, g := range md.EventBoxGachaMaster.All() {
		for _, d := range g.Details {
			if d != nil && d.Id == detailMasterID {
				gg := g
				gacha = &gg
				detail = d
				break
			}
		}
		if gacha != nil {
			break
		}
	}
	if gacha == nil || detail == nil || gacha.EventMasterId <= 0 || gacha.RequiredItemMasterId <= 0 {
		return res, emError(404, "box_gacha_detail_master_not_found", ErrEventMissionNotFound)
	}
	prizeCount := int64(detail.PrizeCount)
	if prizeCount < 1 {
		prizeCount = 1
	}
	reqQty := int64(gacha.RequiredQuantity)
	if reqQty < 1 {
		reqQty = 1
	}
	cost := reqQty * prizeCount

	var boxes []protocol.EventBoxGachaBoxMaster
	for _, b := range md.EventBoxGachaBoxMaster.All() {
		if b.EventBoxGachaMasterId == gacha.Id && b.Id > 0 {
			boxes = append(boxes, b)
		}
	}
	sort.SliceStable(boxes, func(i, j int) bool {
		if boxes[i].Order != boxes[j].Order {
			return boxes[i].Order < boxes[j].Order
		}
		return boxes[i].Id < boxes[j].Id
	})
	if len(boxes) == 0 || len(boxes[0].BoxThings) == 0 {
		return res, emError(500, "box_gacha_box_master_not_found", ErrEventMissionInvalid)
	}
	things := make([]*protocol.EventBoxGachaBoxThingMaster, 0, len(boxes[0].BoxThings))
	for _, t := range boxes[0].BoxThings {
		if t != nil && t.ThingId > 0 && t.ThingQuantity > 0 {
			things = append(things, t)
		}
	}
	if len(things) == 0 {
		return res, emError(500, "box_gacha_box_things_empty", ErrEventMissionInvalid)
	}
	nowMs := s.nowMs()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		stock, objID, err := s.consumeStack(ctx, tx, userID, gacha.RequiredItemMasterId, cost)
		if err != nil {
			return err
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id: objID, ItemMasterId: gacha.RequiredItemMasterId, Stock: int32(stock),
		}})
		var remainingJSON string
		var drawCount int32
		var bxRow struct {
			RemainingJSON string `gorm:"column:remaining_json"`
			DrawCount     int32  `gorm:"column:draw_count"`
		}
		_ = tx.Raw(`SELECT remaining_json::text AS remaining_json, draw_count FROM event_box_gacha_states WHERE user_id = ? AND event_master_id = ? FOR UPDATE`, userID, gacha.EventMasterId).Scan(&bxRow).Error
		remainingJSON = bxRow.RemainingJSON
		drawCount = bxRow.DrawCount
		remaining := make(map[int64]int)
		if json.Unmarshal([]byte(remainingJSON), &remaining) != nil || len(remaining) == 0 {
			for _, t := range things {
				remaining[t.Id] = int(t.ThingQuantity)
			}
		}
		rng := rand.New(rand.NewSource(userID*2654435761 ^ nowMs ^ detailMasterID))
		grants := make([]emRewardGrant, 0, prizeCount)
		for i := int64(0); i < prizeCount; i++ {
			pool := make([]*protocol.EventBoxGachaBoxThingMaster, 0)
			for _, t := range things {
				if remaining[t.Id] > 0 {
					pool = append(pool, t)
				}
			}
			chosen := things
			if len(pool) > 0 {
				chosen = pool
			}
			pick := chosen[rng.Intn(len(chosen))]
			if len(pool) > 0 {
				remaining[pick.Id]--
			}
			grants = append(grants, emRewardGrant{Type: pick.ThingType, MasterID: pick.ThingId, Quantity: pick.ThingQuantity})
			res.Payload.DrawnEventBoxGachaBoxThingMasterIds = append(res.Payload.DrawnEventBoxGachaBoxThingMasterIds, pick.ThingId)
		}
		drawCount += int32(prizeCount)
		remBytes, _ := json.Marshal(remaining)
		if err := tx.Exec(
			`INSERT INTO event_box_gacha_states (user_id, event_master_id, box_index, draw_count, remaining_json, updated_at)
			 VALUES (?, ?, 1, ?, ?::jsonb, ?)
			 ON CONFLICT (user_id, event_master_id)
			 DO UPDATE SET draw_count = EXCLUDED.draw_count, remaining_json = EXCLUDED.remaining_json, updated_at = EXCLUDED.updated_at`,
			userID, gacha.EventMasterId, drawCount, string(remBytes), nowMs,
		).Error; err != nil {
			return err
		}
		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		res.Payload.ReceivedThings = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *EventsMissionsService) consumeStack(ctx context.Context, db *gorm.DB, userID, itemMasterID, cost int64) (int64, int64, error) {
	var row emItemStackRow
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, int32(protocol.ThingTypes_Item), itemMasterID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, 0, emError(409, "insufficient_box_gacha_item", ErrEventMissionConflict)
	}
	if err != nil {
		return 0, 0, err
	}
	if row.Quantity < cost {
		return 0, 0, emError(409, "insufficient_box_gacha_item", ErrEventMissionConflict)
	}
	row.Quantity -= cost
	if err := db.WithContext(ctx).Exec(
		`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
		row.Quantity, s.nowMs(), userID, int32(protocol.ThingTypes_Item), itemMasterID,
	).Error; err != nil {
		return 0, 0, err
	}
	objID := row.ProtocolObjectID
	if objID <= 0 {
		objID = itemMasterID
	}
	return row.Quantity, objID, nil
}

// EditTrialPartyEventParty validates and persists a trial party event stage party.
func (s *EventsMissionsService) EditTrialPartyEventParty(ctx context.Context, userID int64, payload protocol.EditTrialPartyEventStagePartyPayload) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	if payload.TrialPartyEventStageMasterId <= 0 || len(payload.Slots) == 0 || len(payload.Slots) > 5 {
		return res, emError(400, "invalid_trial_party_payload", ErrEventMissionInvalid)
	}
	positions := make(map[int32]bool)
	for _, slot := range payload.Slots {
		if slot == nil || slot.Position < 1 || slot.Position > 5 || positions[slot.Position] || slot.TrialPartyCharacterMasterId <= 0 {
			return res, emError(400, "invalid_trial_party_slots", ErrEventMissionInvalid)
		}
		positions[slot.Position] = true
	}
	if payload.LeaderPosition < 1 || payload.LeaderPosition > 5 || !positions[payload.LeaderPosition] {
		return res, emError(400, "invalid_trial_party_slots", ErrEventMissionInvalid)
	}
	stageID := payload.TrialPartyEventStageMasterId
	nowMs := s.nowMs()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		protoID := stageID
		if err := tx.Exec(
			`INSERT INTO trial_party_event_stage_parties (user_id, protocol_object_id, trial_party_event_stage_master_id, leader_position, created_at, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?, ?, 1)
			 ON CONFLICT (user_id, trial_party_event_stage_master_id)
			 DO UPDATE SET leader_position = EXCLUDED.leader_position, updated_at = EXCLUDED.updated_at, revision = trial_party_event_stage_parties.revision + 1`,
			userID, protoID, stageID, payload.LeaderPosition, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
		if err := tx.Exec(`DELETE FROM trial_party_event_stage_party_slots WHERE user_id = ? AND party_protocol_object_id = ?`, userID, protoID).Error; err != nil {
			return err
		}
		for _, slot := range payload.Slots {
			if err := tx.Exec(
				`INSERT INTO trial_party_event_stage_party_slots
				 (user_id, party_protocol_object_id, protocol_object_id, position, trial_party_character_master_id, trial_party_poster_master_id, trial_party_accessory_master_id, created_at, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
				userID, protoID, stageID*100+int64(slot.Position), slot.Position,
				slot.TrialPartyCharacterMasterId, slot.TrialPartyPosterMasterId, slot.TrialPartyAccessoryMasterId, nowMs, nowMs,
			).Error; err != nil {
				return err
			}
		}
		return nil
	})
	res.Payload.IsSuccess = err == nil
	return res, err
}

func emEventTypeDefined(eventType protocol.EventTypes) bool {
	switch eventType {
	case protocol.EventTypes_StoryEvent,
		protocol.EventTypes_SpecialEvent,
		protocol.EventTypes_CharacterBasePoint,
		protocol.EventTypes_AnotherNotation,
		protocol.EventTypes_CircleEvent,
		protocol.EventTypes_RouletteEvent,
		protocol.EventTypes_Concert,
		protocol.EventTypes_CourseMode,
		protocol.EventTypes_DugongRun,
		protocol.EventTypes_Trial,
		protocol.EventTypes_Concours:
		return true
	default:
		return false
	}
}

func (s *EventsMissionsService) eventRankingMaster(eventMasterID int64) (*protocol.EventMaster, error) {
	md := s.c.MasterData.Current()
	if md == nil || md.EventMaster == nil {
		return nil, emError(404, "event master not found", ErrEventMissionNotFound)
	}
	master, ok := md.EventMaster.Find(eventMasterID)
	if !ok || master.Id != eventMasterID || !emEventTypeDefined(master.EventType) {
		return nil, emError(404, "event master not found", ErrEventMissionNotFound)
	}
	return &master, nil
}

// ValidateEventRankingMaster mirrors EventRankingService.RequireEventType.
func (s *EventsMissionsService) ValidateEventRankingMaster(eventMasterID int64) error {
	_, err := s.eventRankingMaster(eventMasterID)
	return err
}

// ValidateStoryEventRankingMaster mirrors StoryEventRankingService's master lookup.
func (s *EventsMissionsService) ValidateStoryEventRankingMaster(eventMasterID int64) error {
	md := s.c.MasterData.Current()
	if md == nil || md.StoryEventMaster == nil {
		return emError(404, "story event master not found", ErrEventMissionNotFound)
	}
	if _, ok := md.StoryEventMaster.Find(eventMasterID); !ok {
		return emError(404, "story event master not found", ErrEventMissionNotFound)
	}
	return nil
}

// ValidateEventCampRankingMaster mirrors EventCampRankingService's master validation.
func (s *EventsMissionsService) ValidateEventCampRankingMaster(eventMasterID int64) error {
	md := s.c.MasterData.Current()
	if md == nil || md.EventMaster == nil {
		return emError(404, "event camp master not found", ErrEventMissionNotFound)
	}
	master, ok := md.EventMaster.Find(eventMasterID)
	if !ok || master.Id != eventMasterID || int32(master.EventType) != emEventTypeCamp {
		return emError(404, "event camp master not found", ErrEventMissionNotFound)
	}
	if md.EventCampMaster == nil {
		return emError(404, "event camp master not found", ErrEventMissionNotFound)
	}
	matches := 0
	for _, camp := range md.EventCampMaster.All() {
		if camp.EventMasterId == eventMasterID {
			matches++
			if camp.Id <= 0 {
				return emError(404, "event camp master not found", ErrEventMissionNotFound)
			}
		}
	}
	if matches != 1 {
		return emError(404, "event camp master not found", ErrEventMissionNotFound)
	}
	return nil
}

func (s *EventsMissionsService) topEventRanking(ctx context.Context, eventMasterID int64, eventType *int32) (*protocol.RawRankingResult, error) {
	out := &protocol.RawRankingResult{
		RawRanking:   []*protocol.RawRanking{},
		UserProfiles: []*protocol.SharedUserProfile{},
	}
	var rows []struct {
		UserID   int64 `gorm:"column:user_id"`
		PublicID int64 `gorm:"column:public_user_id"`
		Points   int64 `gorm:"column:points"`
	}
	q := `SELECT s.user_id, a.public_user_id, s.points
	      FROM event_user_states s
	      JOIN auth_accounts a ON a.id = s.user_id
	      JOIN user_profiles p ON p.user_id = s.user_id
	      WHERE s.event_master_id = ? AND s.points > 0`
	args := []any{eventMasterID}
	if eventType != nil {
		q += ` AND s.event_type = ?`
		args = append(args, *eventType)
	}
	q += ` ORDER BY s.points DESC, s.updated_at ASC, a.public_user_id ASC LIMIT 100`
	if err := s.c.DB.WithContext(ctx).Raw(q, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for i, r := range rows {
		uid := strconv.FormatInt(r.PublicID, 10)
		pt := r.Points
		if pt > math.MaxInt32 {
			pt = math.MaxInt32
		} else if pt < math.MinInt32 {
			pt = math.MinInt32
		}
		out.RawRanking = append(out.RawRanking, &protocol.RawRanking{
			Rank:   int32(i + 1),
			Point:  int32(pt),
			UserId: uid,
		})
		out.UserProfiles = append(out.UserProfiles, &protocol.SharedUserProfile{UserId: uid})
	}
	return out, nil
}

// TopEventRanking queries event_user_states for top point earners of an event.
func (s *EventsMissionsService) TopEventRanking(ctx context.Context, eventMasterID int64, eventType *int32) (*protocol.RawRankingResult, error) {
	master, err := s.eventRankingMaster(eventMasterID)
	if err != nil {
		return nil, err
	}
	if eventType == nil {
		value := int32(master.EventType)
		eventType = &value
	}
	return s.topEventRanking(ctx, eventMasterID, eventType)
}

// StoryEventTopRanking mirrors StoryEventRankingService.GetTopRankingAsync.
func (s *EventsMissionsService) StoryEventTopRanking(ctx context.Context, eventMasterID int64) (*protocol.RawRankingResult, error) {
	if err := s.ValidateStoryEventRankingMaster(eventMasterID); err != nil {
		return nil, err
	}
	eventType := emEventTypeStory
	return s.topEventRanking(ctx, eventMasterID, &eventType)
}

func (s *EventsMissionsService) myEventRanking(ctx context.Context, userID, eventMasterID int64, eventType *int32) (*protocol.RawRanking, error) {
	var rows []struct {
		Points int64 `gorm:"column:points"`
	}
	q := `SELECT points FROM event_user_states WHERE event_master_id = ? AND points > 0`
	args := []any{eventMasterID}
	if eventType != nil {
		q += ` AND event_type = ?`
		args = append(args, *eventType)
	}
	q += ` ORDER BY points DESC, updated_at ASC LIMIT 100`
	if err := s.c.DB.WithContext(ctx).Raw(q, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	var myPoints int64
	var found bool
	currentQuery := `SELECT COALESCE(points, 0) FROM event_user_states WHERE event_master_id = ? AND user_id = ?`
	currentArgs := []any{eventMasterID, userID}
	if eventType != nil {
		currentQuery += ` AND event_type = ?`
		currentArgs = append(currentArgs, *eventType)
	}
	currentQuery += ` LIMIT 1`
	if err := s.c.DB.WithContext(ctx).Raw(currentQuery, currentArgs...).Row().Scan(&myPoints); err == nil {
		found = true
	}
	if !found {
		return nil, nil
	}
	rank := int32(0)
	for i, r := range rows {
		if r.Points <= myPoints {
			rank = int32(i + 1)
			break
		}
	}
	return &protocol.RawRanking{Rank: rank, Point: int32(myPoints)}, nil
}

// MyEventRanking mirrors C# EventRankingService.GetMyRankingAsync.
func (s *EventsMissionsService) MyEventRanking(ctx context.Context, userID, eventMasterID int64) (*protocol.RawRanking, error) {
	master, err := s.eventRankingMaster(eventMasterID)
	if err != nil {
		return nil, err
	}
	eventType := int32(master.EventType)
	return s.myEventRanking(ctx, userID, eventMasterID, &eventType)
}

// MyStoryEventRanking mirrors StoryEventRankingService.GetMyRankingAsync.
func (s *EventsMissionsService) MyStoryEventRanking(ctx context.Context, userID, eventMasterID int64) (*protocol.RawRanking, error) {
	if err := s.ValidateStoryEventRankingMaster(eventMasterID); err != nil {
		return nil, err
	}
	eventType := emEventTypeStory
	ranking, err := s.myEventRanking(ctx, userID, eventMasterID, &eventType)
	if err != nil {
		return nil, err
	}
	if ranking == nil {
		return &protocol.RawRanking{}, nil
	}
	return ranking, nil
}

// ---------------------------------------------------------------------------
// Episodes (story_episode_states, rewards, character read state)
// ---------------------------------------------------------------------------

const (
	emEpisodeKindStandard = iota
	emEpisodeKindSpot
	emEpisodeKindStoryEvent
	emEpisodeKindSpecial
	emEpisodeKindCharacter
)

type emEpisodeSource struct {
	EpisodeMasterID       int64
	Kind                  int
	StoryMasterID         int64
	StoryType             protocol.StoryTypes
	StoryDisplayStart     time.Time
	StoryDisplayEnd       time.Time
	Title                 string
	Order                 int32
	RewardPackageID       int64
	DisplayStart          *time.Time
	DisplayEnd            *time.Time
	PreEpisodeMasterID    *int64
	CharacterMasterID     int64
	CharacterEpisodeOrder protocol.CharacterEpisodeOrder
}

type emEpisodeReward struct {
	grant     emRewardGrant
	allRead   bool
	onlyEvent bool
}

func (s *EventsMissionsService) findEpisodeSource(episodeMasterID int64) (*emEpisodeSource, error) {
	md := s.c.MasterData.Current()
	if md == nil || episodeMasterID <= 0 {
		return nil, emError(404, "episode_not_found", ErrEventMissionNotFound)
	}
	if md.EpisodeMaster != nil {
		if ep, ok := md.EpisodeMaster.Find(episodeMasterID); ok && ep.Id > 0 {
			src := &emEpisodeSource{
				EpisodeMasterID:    episodeMasterID,
				Kind:               emEpisodeKindStandard,
				StoryMasterID:      ep.StoryMasterId,
				StoryType:          protocol.StoryTypes_None,
				Title:              ep.Title,
				Order:              ep.Order,
				RewardPackageID:    ep.EpisodeRewardPackageMasterId,
				DisplayStart:       ep.DisplayStartDate,
				DisplayEnd:         ep.DisplayEndDate,
				PreEpisodeMasterID: ep.PreEpisodeMasterId,
			}
			if src.RewardPackageID <= 0 {
				src.RewardPackageID = s.resolveRewardPackageID(episodeMasterID)
			}
			s.resolveStoryInfo(src, ep.StoryMasterId)
			return src, nil
		}
	}
	if md.SpotConversationMaster != nil {
		for _, sp := range md.SpotConversationMaster.All() {
			if sp.EpisodeMasterId == episodeMasterID {
				return &emEpisodeSource{
					EpisodeMasterID: episodeMasterID,
					Kind:            emEpisodeKindSpot,
					StoryType:       protocol.StoryTypes_Character,
					Title:           sp.Title,
					Order:           1,
					RewardPackageID: s.resolveRewardPackageID(episodeMasterID),
				}, nil
			}
		}
	}
	if md.StoryEventEpisodeMaster != nil {
		if ev, ok := md.StoryEventEpisodeMaster.Find(episodeMasterID); ok && ev.Id > 0 {
			src := &emEpisodeSource{
				EpisodeMasterID:    episodeMasterID,
				Kind:               emEpisodeKindStoryEvent,
				StoryMasterID:      ev.StoryMasterId,
				StoryType:          protocol.StoryTypes_Event,
				Title:              ev.Title,
				Order:              ev.Order,
				RewardPackageID:    ev.EpisodeRewardPackageMasterId,
				PreEpisodeMasterID: ev.RequiredReadEpisodeMasterId,
			}
			if src.RewardPackageID <= 0 {
				src.RewardPackageID = s.resolveRewardPackageID(episodeMasterID)
			}
			s.resolveStoryInfo(src, ev.StoryMasterId)
			return src, nil
		}
	}
	if md.SpecialEpisodeMaster != nil {
		if sp, ok := md.SpecialEpisodeMaster.Find(episodeMasterID); ok && sp.Id > 0 {
			src := &emEpisodeSource{
				EpisodeMasterID:    episodeMasterID,
				Kind:               emEpisodeKindSpecial,
				StoryMasterID:      sp.StoryMasterId,
				StoryType:          protocol.StoryTypes_Special,
				Title:              sp.Title,
				Order:              1,
				PreEpisodeMasterID: sp.RequiredReadEpisodeMasterId,
				RewardPackageID:    s.resolveRewardPackageID(episodeMasterID),
			}
			s.resolveStoryInfo(src, sp.StoryMasterId)
			return src, nil
		}
	}
	if md.CharacterEpisodeMaster != nil {
		for _, ce := range md.CharacterEpisodeMaster.All() {
			if ce.EpisodeMasterId == episodeMasterID && ce.EpisodeMasterId > 0 {
				return &emEpisodeSource{
					EpisodeMasterID:       episodeMasterID,
					Kind:                  emEpisodeKindCharacter,
					StoryType:             protocol.StoryTypes_Character,
					Order:                 int32(ce.EpisodeOrder),
					CharacterMasterID:     ce.CharacterMasterId,
					CharacterEpisodeOrder: ce.EpisodeOrder,
					RewardPackageID:       s.resolveRewardPackageID(episodeMasterID),
				}, nil
			}
		}
	}
	return nil, emError(404, "episode_not_found", ErrEventMissionNotFound)
}

func (s *EventsMissionsService) resolveRewardPackageID(episodeMasterID int64) int64 {
	md := s.c.MasterData.Current()
	if md.EpisodeRewardPackageMaster != nil {
		if p, ok := md.EpisodeRewardPackageMaster.Find(episodeMasterID); ok && p.Id > 0 {
			return episodeMasterID
		}
	}
	return 0
}

func (s *EventsMissionsService) resolveStoryInfo(src *emEpisodeSource, storyMasterID int64) {
	if storyMasterID <= 0 {
		return
	}
	md := s.c.MasterData.Current()
	if md.StoryMaster == nil {
		return
	}
	if st, ok := md.StoryMaster.Find(storyMasterID); ok && st.Id > 0 {
		src.StoryType = st.Type
		src.StoryDisplayStart = st.DisplayStartAt
		src.StoryDisplayEnd = st.DisplayEndAt
	}
}

func (s *EventsMissionsService) episodePackageRewards(packageID int64) []emEpisodeReward {
	md := s.c.MasterData.Current()
	if packageID <= 0 || md == nil || md.EpisodeRewardPackageMaster == nil {
		return nil
	}
	p, ok := md.EpisodeRewardPackageMaster.Find(packageID)
	if !ok {
		return nil
	}
	out := make([]emEpisodeReward, 0, len(p.Rewards))
	for _, rw := range p.Rewards {
		if rw == nil || rw.ThingQuantity <= 0 {
			continue
		}
		out = append(out, emEpisodeReward{
			grant:     emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity},
			allRead:   rw.IsChapterAllReadReward,
			onlyEvent: rw.IsOnlyStoryEventTerm,
		})
	}
	return out
}

func (s *EventsMissionsService) checkEpisodeAccess(src *emEpisodeSource, now time.Time) error {
	if src.DisplayStart != nil && now.Before(*src.DisplayStart) {
		return emError(403, "episode_not_displayed_yet", ErrEventMissionDenied)
	}
	if src.DisplayEnd != nil && now.After(*src.DisplayEnd) {
		return emError(403, "episode_display_ended", ErrEventMissionDenied)
	}
	if !src.StoryDisplayStart.IsZero() && now.Before(src.StoryDisplayStart) {
		return emError(403, "story_not_displayed_yet", ErrEventMissionDenied)
	}
	if !src.StoryDisplayEnd.IsZero() && now.After(src.StoryDisplayEnd) {
		return emError(403, "story_display_ended", ErrEventMissionDenied)
	}
	return nil
}

// GetEpisodeDetails builds EpisodeResult for a known episode master id.
func (s *EventsMissionsService) GetEpisodeDetails(ctx context.Context, episodeMasterID int64) (*protocol.EpisodeResult, error) {
	_ = ctx
	if episodeMasterID <= 0 {
		return nil, emError(400, "invalid_episode_master_id", ErrEventMissionInvalid)
	}
	src, err := s.findEpisodeSource(episodeMasterID)
	if err != nil {
		return nil, err
	}
	return &protocol.EpisodeResult{
		EpisodeTitle:             src.Title,
		StoryType:                src.StoryType,
		EpisodeOrder:             src.Order,
		EpisodeDetailAssetSource: s.episodeSceneAssetSource(episodeMasterID),
	}, nil
}

func (s *EventsMissionsService) completeEpisodeRow(ctx context.Context, db *gorm.DB, userID, episodeMasterID int64, nowMs int64) (*emEpisodeStateRow, bool, error) {
	var row emEpisodeStateRow
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("user_id, episode_master_id, status, has_read_all, first_read_at, completed_at, reward_claimed_at").
		Where("user_id = ? AND episode_master_id = ?", userID, episodeMasterID).First(&row).Error
	if err == nil {
		if row.Status >= 2 {
			return &row, false, nil
		}
		if row.FirstReadAt == nil {
			row.FirstReadAt = &nowMs
		}
		if row.CompletedAt == nil {
			row.CompletedAt = &nowMs
		}
		if err := db.WithContext(ctx).Exec(
			`UPDATE story_episode_states SET status = 2, first_read_at = ?, completed_at = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND episode_master_id = ?`,
			row.FirstReadAt, row.CompletedAt, nowMs, userID, episodeMasterID,
		).Error; err != nil {
			return nil, false, err
		}
		row.Status = 2
		return &row, true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	row = emEpisodeStateRow{
		UserID:          userID,
		EpisodeMasterID: episodeMasterID,
		Status:          2,
		FirstReadAt:     &nowMs,
		CompletedAt:     &nowMs,
	}
	if err := db.WithContext(ctx).Exec(
		`INSERT INTO story_episode_states (user_id, episode_master_id, status, last_section, has_read_all, first_read_at, completed_at, updated_at, revision)
		 VALUES (?, ?, 2, 0, false, ?, ?, ?, 1)`,
		userID, episodeMasterID, nowMs, nowMs, nowMs,
	).Error; err != nil {
		return nil, false, err
	}
	return &row, true, nil
}

func (s *EventsMissionsService) markEpisodeRewardClaimed(ctx context.Context, db *gorm.DB, userID, episodeMasterID int64, nowMs int64) error {
	return db.WithContext(ctx).Exec(
		`UPDATE story_episode_states SET reward_claimed_at = COALESCE(reward_claimed_at, ?), updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND episode_master_id = ?`,
		nowMs, nowMs, userID, episodeMasterID,
	).Error
}

func (s *EventsMissionsService) markCharacterEpisodeRead(ctx context.Context, db *gorm.DB, userID int64, src *emEpisodeSource, nowMs int64) (*protocol.Character, error) {
	if src.Kind != emEpisodeKindCharacter {
		return nil, nil
	}
	order := int32(src.CharacterEpisodeOrder)
	var row struct {
		ID                int64  `gorm:"column:id"`
		ProtocolObjectID  int64  `gorm:"column:protocol_object_id"`
		CharacterMasterID int64  `gorm:"column:character_master_id"`
		Level             int32  `gorm:"column:level"`
		Experience        int64  `gorm:"column:experience"`
		BloomLevel        int32  `gorm:"column:bloom_level"`
		AwakeningLevel    int32  `gorm:"column:awakening_level"`
		TalentStage       int32  `gorm:"column:talent_stage"`
		SenseLevel        int32  `gorm:"column:sense_level"`
		ReleasedOrder     int32  `gorm:"column:released_episode_order"`
		ReadOrder         int32  `gorm:"column:read_episode_order"`
		DisplayAwaken     bool   `gorm:"column:display_awakening_status"`
		SecondaryCharBase *int64 `gorm:"column:secondary_character_base_id"`
		SecondarySense    int32  `gorm:"column:secondary_sense_level"`
		SelectionType     int32  `gorm:"column:selection_type"`
		Favorite          bool   `gorm:"column:favorite"`
	}
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(
		`SELECT id, protocol_object_id, character_master_id, level, experience, bloom_level, awakening_level, talent_stage,
		        sense_level, released_episode_order, read_episode_order, display_awakening_status,
		        secondary_character_base_id, secondary_sense_level, selection_type, favorite
		 FROM character_instances WHERE user_id = ? AND character_master_id = ? LIMIT 1`,
		userID, src.CharacterMasterID,
	).Scan(&row).Error
	if err != nil || row.ID == 0 {
		return nil, emError(404, "character_episode_character_not_found", ErrEventMissionNotFound)
	}
	if row.ReleasedOrder < order {
		return nil, emError(403, "character_episode_not_released", ErrEventMissionDenied)
	}
	newRead := row.ReadOrder
	if order > newRead {
		newRead = order
	}
	if err := db.WithContext(ctx).Exec(
		`UPDATE character_instances SET read_episode_order = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
		newRead, nowMs, row.ID,
	).Error; err != nil {
		return nil, err
	}
	talent := row.TalentStage
	if row.BloomLevel > talent {
		talent = row.BloomLevel
	}
	return &protocol.Character{
		Id:                       objIDOrID(row.ProtocolObjectID, row.ID),
		CharacterMasterId:        row.CharacterMasterID,
		Level:                    row.Level,
		CurrentExperience:        int32(row.Experience),
		TalentStage:              talent,
		AwakeningPhase:           row.AwakeningLevel,
		SenseLevel:               row.SenseLevel,
		ReadEpisodeOrder:         protocol.CharacterEpisodeOrder(newRead),
		ReleasedEpisodeOrder:     protocol.CharacterEpisodeOrder(row.ReleasedOrder),
		DisplayAwakeningStatus:   row.DisplayAwaken,
		SecondaryCharacterBaseId: row.SecondaryCharBase,
		SecondarySenseLevel:      row.SecondarySense,
		SelectionType:            protocol.CharacterSelectionTypes(row.SelectionType),
		IsFavorite:               row.Favorite,
	}, nil
}

// ReadEpisode marks an episode read, granting first-read rewards and story read-all rewards (for ReadAll).
func (s *EventsMissionsService) ReadEpisode(ctx context.Context, userID, episodeMasterID int64, readAll bool) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	src, err := s.findEpisodeSource(episodeMasterID)
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	nowMs := now.UnixMilli()
	if err := s.checkEpisodeAccess(src, now); err != nil {
		return nil, err
	}
	inEventTerm := (src.StoryDisplayStart.IsZero() || !now.Before(src.StoryDisplayStart)) &&
		(src.StoryDisplayEnd.IsZero() || !now.After(src.StoryDisplayEnd))

	normalGrants := make([]emRewardGrant, 0)
	for _, rw := range s.episodePackageRewards(src.RewardPackageID) {
		if rw.allRead || (rw.onlyEvent && !inEventTerm) {
			continue
		}
		normalGrants = append(normalGrants, rw.grant)
	}

	storyEpisodeIDs := []int64{episodeMasterID}
	var allReadGrants []emRewardGrant
	if readAll && (src.Kind == emEpisodeKindStandard || src.Kind == emEpisodeKindStoryEvent) && src.StoryMasterID > 0 {
		type epEntry struct {
			id    int64
			order int32
			pkgID int64
		}
		entries := make([]epEntry, 0)
		seen := make(map[int64]bool)
		md := s.c.MasterData.Current()
		if md.EpisodeMaster != nil {
			for _, e := range md.EpisodeMaster.All() {
				if e.StoryMasterId == src.StoryMasterID && e.Id > 0 && !seen[e.Id] {
					seen[e.Id] = true
					entries = append(entries, epEntry{id: e.Id, order: e.Order, pkgID: e.EpisodeRewardPackageMasterId})
				}
			}
		}
		if md.StoryEventEpisodeMaster != nil {
			for _, e := range md.StoryEventEpisodeMaster.All() {
				if e.StoryMasterId == src.StoryMasterID && e.Id > 0 && !seen[e.Id] {
					seen[e.Id] = true
					entries = append(entries, epEntry{id: e.Id, order: e.Order, pkgID: e.EpisodeRewardPackageMasterId})
				}
			}
		}
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].order != entries[j].order {
				return entries[i].order < entries[j].order
			}
			return entries[i].id < entries[j].id
		})
		storyEpisodeIDs = storyEpisodeIDs[:0]
		seenPkg := make(map[int64]bool)
		for _, e := range entries {
			storyEpisodeIDs = append(storyEpisodeIDs, e.id)
			if e.pkgID > 0 && !seenPkg[e.pkgID] {
				seenPkg[e.pkgID] = true
				for _, rw := range s.episodePackageRewards(e.pkgID) {
					if rw.allRead && (!rw.onlyEvent || inEventTerm) {
						allReadGrants = append(allReadGrants, rw.grant)
					}
				}
			}
		}
	}

	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		_, firstCompleted, err := s.completeEpisodeRow(ctx, tx, userID, episodeMasterID, nowMs)
		if err != nil {
			return err
		}
		charUpdate, err := s.markCharacterEpisodeRead(ctx, tx, userID, src, nowMs)
		if err != nil {
			return err
		}
		acc := newEMGrantAccumulator()
		if firstCompleted {
			if err := s.grantRewards(ctx, tx, userID, normalGrants, acc); err != nil {
				return err
			}
			if len(normalGrants) > 0 {
				if err := s.markEpisodeRewardClaimed(ctx, tx, userID, episodeMasterID, nowMs); err != nil {
					return err
				}
			}
		}
		if readAll {
			wasReadAll, err := s.applyEpisodeReadAllFlag(ctx, tx, userID, episodeMasterID, nowMs)
			if err != nil {
				return err
			}
			var readAllCount int64
			if len(storyEpisodeIDs) > 0 {
				if err := tx.Raw(
					`SELECT count(*) FROM story_episode_states WHERE user_id = ? AND episode_master_id IN ? AND has_read_all = true`,
					userID, storyEpisodeIDs,
				).Scan(&readAllCount).Error; err != nil {
					return err
				}
			}
			if !wasReadAll && readAllCount == int64(len(storyEpisodeIDs)) && len(allReadGrants) > 0 {
				if err := s.grantRewards(ctx, tx, userID, allReadGrants, acc); err != nil {
					return err
				}
				if err := tx.Exec(
					`UPDATE story_episode_states SET read_all_reward_claimed_at = COALESCE(read_all_reward_claimed_at, ?), updated_at = ?, revision = revision + 1
					 WHERE user_id = ? AND episode_master_id = ?`,
					nowMs, nowMs, userID, episodeMasterID,
				).Error; err != nil {
					return err
				}
			}
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload = acc.receivedThings()
		hasReadAll := readAll
		if !hasReadAll {
			_ = tx.Raw(`SELECT has_read_all FROM story_episode_states WHERE user_id = ? AND episode_master_id = ?`, userID, episodeMasterID).Scan(&hasReadAll).Error
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.Episode{
			EpisodeMasterId: episodeMasterID,
			HasReadAll:      hasReadAll,
		}})
		if charUpdate != nil {
			res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: charUpdate})
		}
		res.Updates = append(res.Updates, acc.updates...)
		if firstCompleted {
			progressMap := make(map[int64]int64)
			if src.StoryType == protocol.StoryTypes_Main {
				progressMap[1] = 1
			}
			if src.Kind == emEpisodeKindSpot {
				progressMap[23] = 1
				progressMap[2900] = 1
			}
			if len(progressMap) > 0 {
				mUpdates, mEffects, err := s.incrementMissionProgress(ctx, tx, userID, progressMap, nowMs)
				if err != nil {
					return err
				}
				res.Updates = append(res.Updates, mUpdates...)
				res.Effects = append(res.Effects, mEffects...)
			}
			if src.StoryType == protocol.StoryTypes_Main {
				md := s.c.MasterData.Current()
				additionalProgress := make(map[int64]int64)
				if missionOne, ok := s.findMissionMaster(1); ok &&
					missionOne.MissionCategory == protocol.MissionCategories_Beginner &&
					emMissionIsActive(*missionOne, now) {
					var completedInDay, completedBeginner int64
					if err := tx.Raw(
						`SELECT COUNT(*) FROM mission_progress
						 WHERE user_id = ? AND mission_master_id BETWEEN 1 AND 5 AND period_key = 'permanent'
						   AND (status >= 2 OR claimed_at IS NOT NULL)`,
						userID,
					).Scan(&completedInDay).Error; err != nil {
						return err
					}
					if err := tx.Raw(
						`SELECT COUNT(DISTINCT mission_master_id) FROM mission_progress
						 WHERE user_id = ? AND mission_master_id BETWEEN 1 AND 41 AND period_key = 'permanent'
						   AND (status >= 2 OR claimed_at IS NOT NULL)`,
						userID,
					).Scan(&completedBeginner).Error; err != nil {
						return err
					}
					additionalProgress[6] = completedInDay
					additionalProgress[42] = completedBeginner
				}

				if md != nil && md.StoryMaster != nil {
					if story, ok := md.StoryMaster.Find(src.StoryMasterID); ok &&
						story.CompanyMasterId != nil && story.ChapterOrder == 1 {
						theaterMissionID := int64(0)
						switch *story.CompanyMasterId {
						case 1:
							theaterMissionID = 110
						case 2:
							theaterMissionID = 210
						case 3:
							theaterMissionID = 310
						case 4:
							theaterMissionID = 410
						}
						if theaterMissionID > 0 {
							episodeIDs := make([]int64, 0)
							if md.EpisodeMaster != nil {
								for _, episode := range md.EpisodeMaster.All() {
									if episode.Id > 0 && episode.StoryMasterId == src.StoryMasterID {
										episodeIDs = append(episodeIDs, episode.Id)
									}
								}
							}
							var completedEpisodes int64
							if len(episodeIDs) > 0 {
								if err := tx.Raw(
									`SELECT COUNT(*) FROM story_episode_states
									 WHERE user_id = ? AND episode_master_id IN ? AND status >= 2`,
									userID, episodeIDs,
								).Scan(&completedEpisodes).Error; err != nil {
									return err
								}
							}
							additionalProgress[theaterMissionID] = completedEpisodes
						}
					}
				}

				if len(additionalProgress) > 0 {
					aUpdates, aEffects, err := s.ReconcileMissionProgress(
						ctx, tx, userID, additionalProgress, nowMs,
					)
					if err != nil {
						return err
					}
					res.Updates = append(res.Updates, aUpdates...)
					res.Effects = append(res.Effects, aEffects...)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *EventsMissionsService) applyEpisodeReadAllFlag(ctx context.Context, db *gorm.DB, userID, episodeMasterID int64, nowMs int64) (bool, error) {
	var row emEpisodeStateRow
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("user_id, episode_master_id, status, has_read_all").
		Where("user_id = ? AND episode_master_id = ?", userID, episodeMasterID).First(&row).Error
	if err != nil {
		return false, err
	}
	if row.HasReadAll {
		return true, nil
	}
	if err := db.WithContext(ctx).Exec(
		`UPDATE story_episode_states SET has_read_all = true, read_all_at = COALESCE(read_all_at, ?), updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND episode_master_id = ?`,
		nowMs, nowMs, userID, episodeMasterID,
	).Error; err != nil {
		return false, err
	}
	return false, nil
}

func (s *EventsMissionsService) incrementMissionProgress(ctx context.Context, db *gorm.DB, userID int64, increments map[int64]int64, nowMs int64) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	rows, err := s.loadMissionRows(ctx, db, userID, false)
	if err != nil {
		return nil, nil, err
	}
	cur := make(map[int64]int64, len(increments))
	now := s.nowTime()
	for _, r := range rows {
		m, ok := s.findMissionMaster(r.MissionMasterID)
		if !ok {
			continue
		}
		if _, needed := increments[r.MissionMasterID]; needed && r.PeriodKey == emMissionPeriodKey(*m, now) {
			cur[r.MissionMasterID] = r.Progress
		}
	}
	for id, inc := range increments {
		cur[id] += inc
	}
	return s.ReconcileMissionProgress(ctx, db, userID, cur, nowMs)
}

// ---------------------------------------------------------------------------
// Comics (comic_states + first-read jewel reward)
// ---------------------------------------------------------------------------

// ReadComic marks a comic episode read in comic_states, granting 30 free jewels on first read.
func (s *EventsMissionsService) ReadComic(ctx context.Context, userID, comicEpisodeMasterID int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	md := s.c.MasterData.Current()
	if md == nil || md.ComicMaster == nil {
		return nil, emError(404, "comic_episode_not_found", ErrEventMissionNotFound)
	}
	var target *protocol.ComicEpisodeMaster
	for _, group := range md.ComicMaster.All() {
		for _, ep := range group.Episodes {
			if ep != nil && ep.Id == comicEpisodeMasterID {
				target = ep
				break
			}
		}
		if target != nil {
			break
		}
	}
	if target == nil {
		return nil, emError(404, "comic_episode_not_found", ErrEventMissionNotFound)
	}
	now := s.nowTime()
	if !target.StartDate.IsZero() && now.Before(target.StartDate) {
		return nil, emError(403, "comic_episode_unavailable", ErrEventMissionDenied)
	}
	nowMs := now.UnixMilli()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.Comic{
			ComicEpisodeMasterId: comicEpisodeMasterID,
		}})
		var existing int64
		if err := tx.Raw(`SELECT count(*) FROM comic_states WHERE user_id = ? AND comic_episode_master_id = ?`, userID, comicEpisodeMasterID).Scan(&existing).Error; err != nil {
			return err
		}
		firstRead := existing == 0
		if firstRead {
			if err := tx.Exec(
				`INSERT INTO comic_states (user_id, comic_episode_master_id, unlocked_at, read_at, revision)
				 VALUES (?, ?, ?, ?, 1)
				 ON CONFLICT (user_id, comic_episode_master_id) DO UPDATE SET read_at = EXCLUDED.read_at`,
				userID, comicEpisodeMasterID, nowMs, nowMs,
			).Error; err != nil {
				return err
			}
			acc := newEMGrantAccumulator()
			if err := s.grantRewards(ctx, tx, userID, []emRewardGrant{{Type: protocol.ThingTypes_Jewel, MasterID: 0, Quantity: emFirstReadJewel}}, acc); err != nil {
				return err
			}
			s.currencyUpdates(ctx, tx, userID, acc)
			res.Payload = acc.receivedThings()
			res.Updates = append(res.Updates, acc.updates...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
