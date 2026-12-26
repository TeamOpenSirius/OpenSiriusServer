package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
)

var (
	ErrGameplayInvalidArgument = errors.New("invalid gameplay argument")
	ErrGameplayNotFound        = errors.New("gameplay resource not found")
	ErrGameplayConflict        = errors.New("gameplay conflict")
)

type GameplayHTTPError struct {
	Status int
	Reason string
}

func (e *GameplayHTTPError) Error() string {
	if e == nil {
		return ""
	}
	return e.Reason
}

func gameplayError(status int, reason string) error {
	return &GameplayHTTPError{Status: status, Reason: reason}
}

func GameplayErrorStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	var httpErr *GameplayHTTPError
	if errors.As(err, &httpErr) && httpErr.Status > 0 {
		return httpErr.Status
	}
	switch {
	case errors.Is(err, ErrGameplayInvalidArgument), errors.Is(err, ErrLiveInvalidArgument):
		return http.StatusBadRequest
	case errors.Is(err, ErrGameplayNotFound), errors.Is(err, ErrLiveNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrGameplayConflict), errors.Is(err, ErrLiveConflict):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

type GameplayModesService struct {
	c *Container
}

func NewGameplayModesService(c *Container) *GameplayModesService {
	return &GameplayModesService{c: c}
}

func (s *GameplayModesService) nowTime() time.Time {
	if s != nil && s.c != nil && s.c.Clock != nil {
		return s.c.Clock.NowUTC()
	}
	return time.Now().UTC()
}

func (s *GameplayModesService) nowMs() int64 {
	return s.nowTime().UnixMilli()
}

func (s *GameplayModesService) masterDB() *protocol.MasterDatabase {
	if s == nil || s.c == nil || s.c.MasterData == nil {
		return nil
	}
	return s.c.MasterData.Current()
}

func (s *GameplayModesService) withSerializableTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return s.c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Exec(`SET TRANSACTION ISOLATION LEVEL SERIALIZABLE`).Error; err != nil {
			return err
		}
		return fn(tx)
	})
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
			Id:        ptrInt64(reward.MasterID),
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
	return protocol.IDataObjectUnion{Value: ToProtocolUser(&profile, wallets)}, nil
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
	regular := make([]liveRewardGrant, 0, len(merged))
	var rankLimitItem int32
	for _, reward := range merged {
		if reward.Type == protocol.ThingTypes_Item && reward.MasterID == 610001 {
			rankLimitItem += reward.Quantity
			continue
		}
		regular = append(regular, liveRewardGrant{
			Type:     reward.Type,
			MasterID: reward.MasterID,
			Quantity: reward.Quantity,
		})
	}
	profileChanged := false
	if len(regular) > 0 {
		liveUpdates, changed, err := NewLiveService(s.c).grantLiveRewards(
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

// ---------------------------------------------------------------------------
// Auditions
// ---------------------------------------------------------------------------

type AuditionPartySettlement struct {
	AccountID         int64
	AuditionMasterID  int64
	MusicMasterID     int64
	Score             int64
	Difficulty        protocol.MusicDifficulties
	RateGrade         protocol.AchievementRateGrades
	PartySnapshotJSON string
	CompletedAtMs     int64
}

type AuditionSettlementResult struct {
	BeforePhase       uint8
	AfterPhase        uint8
	Rewards           []*protocol.ReceivedThing
	ClearedStageCount int32
	Updates           []protocol.IDataObjectUnion
}

type AuditionCopyResult struct {
	Result  *protocol.BooleanResult
	Updates []protocol.IDataObjectUnion
}

type gameplayAuditionPhase struct {
	ID               int64
	AuditionMasterID int64
	Phase            int32
	ClearScore       int64
	RewardPackageID  int64
}

func gameplayAuditionPhases(md *protocol.MasterDatabase, auditionMasterID int64) ([]gameplayAuditionPhase, error) {
	if md == nil || md.AuditionMaster == nil {
		return nil, gameplayError(http.StatusBadRequest, "audition_master_not_found")
	}
	if auditionMasterID <= 0 {
		return nil, gameplayError(http.StatusBadRequest, "audition_master_not_found")
	}
	if _, ok := md.AuditionMaster.Find(auditionMasterID); !ok {
		return nil, gameplayError(http.StatusBadRequest, "audition_master_not_found")
	}
	if md.AuditionPhaseMaster == nil {
		return nil, gameplayError(http.StatusInternalServerError, "audition_phase_master_not_found")
	}
	phases := make([]gameplayAuditionPhase, 0)
	for _, row := range md.AuditionPhaseMaster.All() {
		if row.AuditionasterId != auditionMasterID || row.Phase == 0 || int32(row.Phase) > 255 {
			continue
		}
		phases = append(phases, gameplayAuditionPhase{
			ID:               row.Id,
			AuditionMasterID: row.AuditionasterId,
			Phase:            int32(row.Phase),
			ClearScore:       row.ClearScore,
			RewardPackageID:  row.AuditionRewardPackageMasterId,
		})
	}
	sort.Slice(phases, func(i, j int) bool {
		if phases[i].Phase != phases[j].Phase {
			return phases[i].Phase < phases[j].Phase
		}
		return phases[i].ID < phases[j].ID
	})
	if len(phases) == 0 {
		return nil, gameplayError(http.StatusInternalServerError, "audition_phase_master_not_found")
	}
	return phases, nil
}

type gameplayStatusSnapshot struct {
	Concentration int32 `json:"Concentration"`
	Expression    int32 `json:"Expression"`
	Vocal         int32 `json:"Vocal"`
	TotalStatus   int32 `json:"TotalStatus,omitempty"`
}

type gameplayAuditionSlotSnapshot struct {
	Position                        int32                   `json:"Position"`
	CharacterID                     int64                   `json:"CharacterId"`
	CharacterMasterID               int64                   `json:"CharacterMasterId"`
	CharacterLevel                  int32                   `json:"CharacterLevel"`
	CharacterTalentStage            int32                   `json:"CharacterTalentStage"`
	CharacterAwakeningPhase         int32                   `json:"CharacterAwakeningPhase"`
	PosterID                        *int64                  `json:"PosterId"`
	PosterMasterID                  *int64                  `json:"PosterMasterId"`
	PosterLevel                     *int32                  `json:"PosterLevel"`
	PosterBreakthroughPhase         *int32                  `json:"PosterBreakthroughPhase"`
	AccessoryID                     *int64                  `json:"AccessoryId"`
	AccessoryMasterID               *int64                  `json:"AccessoryMasterId"`
	AccessoryLevel                  *int32                  `json:"AccessoryLevel"`
	StarRank                        int32                   `json:"StarRank"`
	CurrentStatus                   *gameplayStatusSnapshot `json:"CurrentStatus"`
	CharacterDisplayAwakeningStatus bool                    `json:"CharacterDisplayAwakeningStatus"`
}

type gameplayAuditionPartySnapshot struct {
	LeaderPosition int32                           `json:"LeaderPosition"`
	Slots          []*gameplayAuditionSlotSnapshot `json:"Slots"`
}

type gameplayAuditionPartyInput struct {
	LeaderPosition  int32                              `json:"LeaderPosition"`
	Slots           []*gameplayAuditionSlotInput       `json:"Slots"`
	OpeningStatuses map[string]*gameplayStatusSnapshot `json:"OpeningStatuses"`
}

type gameplayAuditionSlotInput struct {
	Position                        int32                   `json:"Position"`
	CharacterID                     int64                   `json:"CharacterId"`
	CharacterMasterID               int64                   `json:"CharacterMasterId"`
	CharacterLevel                  int32                   `json:"CharacterLevel"`
	Level                           int32                   `json:"Level"`
	CharacterTalentStage            int32                   `json:"CharacterTalentStage"`
	TalentStage                     int32                   `json:"TalentStage"`
	CharacterAwakeningPhase         int32                   `json:"CharacterAwakeningPhase"`
	AwakeningPhase                  int32                   `json:"AwakeningPhase"`
	PosterID                        *int64                  `json:"PosterId"`
	PosterMasterID                  *int64                  `json:"PosterMasterId"`
	PosterLevel                     *int32                  `json:"PosterLevel"`
	PosterBreakthroughPhase         *int32                  `json:"PosterBreakthroughPhase"`
	AccessoryID                     *int64                  `json:"AccessoryId"`
	AccessoryMasterID               *int64                  `json:"AccessoryMasterId"`
	AccessoryLevel                  *int32                  `json:"AccessoryLevel"`
	StarRank                        int32                   `json:"StarRank"`
	CurrentStatus                   *gameplayStatusSnapshot `json:"CurrentStatus"`
	CharacterDisplayAwakeningStatus bool                    `json:"CharacterDisplayAwakeningStatus"`
}

type gameplayAuditionSnapshotRow struct {
	ID               int64  `gorm:"column:id"`
	AuditionMasterID int64  `gorm:"column:audition_master_id"`
	ClearedPhase     int32  `gorm:"column:cleared_phase"`
	Score            int64  `gorm:"column:score"`
	Difficulty       int32  `gorm:"column:difficulty"`
	RateGrade        int32  `gorm:"column:rate_grade"`
	SnapshotJSON     string `gorm:"column:snapshot_json"`
	UpdatedAt        int64  `gorm:"column:updated_at"`
	UserName         string `gorm:"column:user_name"`
	PlayerRank       int32  `gorm:"column:player_rank"`
}

func gameplayValidAuditionSnapshot(snapshot *gameplayAuditionPartySnapshot) bool {
	if snapshot == nil || snapshot.LeaderPosition < 1 || snapshot.LeaderPosition > 5 || len(snapshot.Slots) != 5 {
		return false
	}
	positions := make(map[int32]bool, 5)
	for _, slot := range snapshot.Slots {
		if slot == nil || slot.Position < 1 || slot.Position > 5 ||
			slot.CharacterID <= 0 || slot.CharacterMasterID <= 0 || slot.CharacterLevel <= 0 ||
			slot.CurrentStatus == nil {
			return false
		}
		positions[slot.Position] = true
	}
	return len(positions) == 5
}

func gameplayMapAuditionParty(row gameplayAuditionSnapshotRow) *protocol.AuditionClearParty {
	var snapshot gameplayAuditionPartySnapshot
	if err := json.Unmarshal([]byte(row.SnapshotJSON), &snapshot); err != nil || !gameplayValidAuditionSnapshot(&snapshot) {
		return nil
	}
	sort.Slice(snapshot.Slots, func(i, j int) bool {
		return snapshot.Slots[i].Position < snapshot.Slots[j].Position
	})
	difficulty := protocol.MusicDifficulties_None
	if row.Difficulty >= int32(protocol.MusicDifficulties_None) && row.Difficulty <= int32(protocol.MusicDifficulties_Olivier) {
		difficulty = protocol.MusicDifficulties(row.Difficulty)
	}
	rateGrade := protocol.AchievementRateGrades_None
	if row.RateGrade >= int32(protocol.AchievementRateGrades_None) && row.RateGrade <= int32(protocol.AchievementRateGrades_SSS) {
		rateGrade = protocol.AchievementRateGrades(row.RateGrade)
	}
	slots := make([]*protocol.AuditionClearPartySlot, 0, len(snapshot.Slots))
	for _, slot := range snapshot.Slots {
		slots = append(slots, &protocol.AuditionClearPartySlot{
			Position:                slot.Position,
			CharacterMasterId:       slot.CharacterMasterID,
			CharacterLevel:          slot.CharacterLevel,
			CharacterTalentStage:    slot.CharacterTalentStage,
			CharacterAwakeningPhase: slot.CharacterAwakeningPhase,
			PosterMasterId:          slot.PosterMasterID,
			PosterLevel:             slot.PosterLevel,
			PosterBreakthroughPhase: slot.PosterBreakthroughPhase,
			AccessoryMasterId:       slot.AccessoryMasterID,
			AccessoryLevel:          slot.AccessoryLevel,
			StarRank:                slot.StarRank,
			TalentStage:             slot.CharacterTalentStage,
			AwakeningPhase:          int64(slot.CharacterAwakeningPhase),
			CurrentStatus: &protocol.SharedStatus{
				Concentration: slot.CurrentStatus.Concentration,
				Expression:    slot.CurrentStatus.Expression,
				Vocal:         slot.CurrentStatus.Vocal,
			},
			CharacterDisplayAwakeningStatus: slot.CharacterDisplayAwakeningStatus,
		})
	}
	return &protocol.AuditionClearParty{
		Id:             row.ID,
		Score:          row.Score,
		Difficulty:     difficulty,
		Slots:          slots,
		UserName:       row.UserName,
		RateGrade:      rateGrade,
		PlayerRank:     strconv.Itoa(int(row.PlayerRank)),
		LeaderPosition: snapshot.LeaderPosition,
	}
}

func (s *GameplayModesService) GetAuditionInformation(
	ctx context.Context,
	auditionMasterID int64,
) (*protocol.AuditionClearedInformationResult, error) {
	md := s.masterDB()
	phases, err := gameplayAuditionPhases(md, auditionMasterID)
	if err != nil {
		return nil, err
	}
	phaseSet := make(map[int32]bool, len(phases))
	for _, phase := range phases {
		phaseSet[phase.Phase] = true
	}
	var rows []gameplayAuditionSnapshotRow
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT s.id, s.audition_master_id, s.cleared_phase, s.score, s.difficulty,
		       s.rate_grade, s.party_snapshot_json::text AS snapshot_json, s.updated_at,
		       p.display_name AS user_name, p.player_rank
		FROM audition_clear_party_snapshots s
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.audition_master_id = ?
		ORDER BY s.cleared_phase, s.score DESC, s.updated_at, s.id
	`, auditionMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	grouped := make(map[int32][]*protocol.AuditionClearParty)
	for _, row := range rows {
		if !phaseSet[row.ClearedPhase] || len(grouped[row.ClearedPhase]) >= 3 {
			continue
		}
		party := gameplayMapAuditionParty(row)
		if party == nil {
			continue
		}
		grouped[row.ClearedPhase] = append(grouped[row.ClearedPhase], party)
	}
	keys := make([]int32, 0, len(grouped))
	for phase := range grouped {
		keys = append(keys, phase)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := &protocol.AuditionClearedInformationResult{
		PartiesPhases: make([]*protocol.AuditionClearedInformationParties, 0, len(keys)),
	}
	for _, phase := range keys {
		out.PartiesPhases = append(out.PartiesPhases, &protocol.AuditionClearedInformationParties{
			Parties:      grouped[phase],
			ClearedPhase: uint8(phase),
		})
	}
	return out, nil
}

func (s *GameplayModesService) loadBestAuditionSnapshot(
	ctx context.Context,
	accountID, auditionMasterID int64,
) (*gameplayAuditionSnapshotRow, error) {
	var row gameplayAuditionSnapshotRow
	result := s.c.DB.WithContext(ctx).Raw(`
		SELECT s.id, s.audition_master_id, s.cleared_phase, s.score, s.difficulty,
		       s.rate_grade, s.party_snapshot_json::text AS snapshot_json, s.updated_at,
		       p.display_name AS user_name, p.player_rank
		FROM audition_clear_party_snapshots s
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.user_id = ? AND s.audition_master_id = ?
		ORDER BY s.score DESC, s.updated_at, s.id
		LIMIT 1
	`, accountID, auditionMasterID).Scan(&row)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 || row.ID == 0 {
		return nil, nil
	}
	return &row, nil
}

func (s *GameplayModesService) GetAuditionHighScoreParty(
	ctx context.Context,
	accountID, auditionMasterID int64,
) (*protocol.AuditionClearParty, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if _, err := gameplayAuditionPhases(s.masterDB(), auditionMasterID); err != nil {
		return nil, err
	}
	row, err := s.loadBestAuditionSnapshot(ctx, accountID, auditionMasterID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return EmptyAuditionParty(), nil
	}
	party := gameplayMapAuditionParty(*row)
	if party == nil {
		return nil, gameplayError(http.StatusInternalServerError, "audition_high_score_snapshot_invalid")
	}
	return party, nil
}

type gameplayTargetPartySlot struct {
	ID                      int64  `gorm:"column:id"`
	ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
	Position                int32  `gorm:"column:position"`
	CharacterInstanceID     *int64 `gorm:"column:character_instance_id"`
	CharacterProtocolID     int64  `gorm:"column:character_protocol_id"`
	PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
	AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
	BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
}

func gameplayTargetPartySlots(ctx context.Context, tx *gorm.DB, accountID, partyID int64) ([]gameplayTargetPartySlot, error) {
	var slots []gameplayTargetPartySlot
	err := tx.WithContext(ctx).Raw(`
		SELECT ps.id, ps.protocol_object_id, ps.position, ps.character_instance_id,
		       COALESCE(c.protocol_object_id, 0) AS character_protocol_id,
		       ps.poster_instance_id, ps.accessory_instance_id, ps.bonus_ability_enable_flags
		FROM party_slots ps
		LEFT JOIN character_instances c
		  ON c.id = ps.character_instance_id AND c.user_id = ?
		WHERE ps.party_id = ?
		ORDER BY ps.position
	`, accountID, partyID).Scan(&slots).Error
	return slots, err
}

func gameplayValidatePartySlots(slots []gameplayTargetPartySlot) bool {
	if len(slots) != 5 {
		return false
	}
	for index, slot := range slots {
		if slot.Position != int32(index+1) {
			return false
		}
	}
	return true
}

func (s *GameplayModesService) CopyAuditionHighScoreParty(
	ctx context.Context,
	accountID, auditionMasterID, targetPartyID int64,
) (*AuditionCopyResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if targetPartyID <= 0 {
		return nil, gameplayError(http.StatusBadRequest, "party_not_found")
	}
	if _, err := gameplayAuditionPhases(s.masterDB(), auditionMasterID); err != nil {
		return nil, err
	}
	row, err := s.loadBestAuditionSnapshot(ctx, accountID, auditionMasterID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, gameplayError(http.StatusBadRequest, "audition_high_score_not_found")
	}
	var snapshot gameplayAuditionPartySnapshot
	if err := json.Unmarshal([]byte(row.SnapshotJSON), &snapshot); err != nil || !gameplayValidAuditionSnapshot(&snapshot) {
		return nil, gameplayError(http.StatusInternalServerError, "audition_high_score_snapshot_invalid")
	}

	var party struct {
		ID               int64  `gorm:"column:id"`
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		SlotIndex        int32  `gorm:"column:slot_index"`
		Name             string `gorm:"column:name"`
		LeaderPosition   int32  `gorm:"column:leader_position"`
	}
	result := s.c.DB.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, slot_index, name, leader_position
		FROM parties
		WHERE user_id = ? AND protocol_object_id = ? AND party_type = 0
	`, accountID, targetPartyID).Scan(&party)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 || party.ID == 0 {
		return nil, gameplayError(http.StatusBadRequest, "party_not_found")
	}
	targetSlots, err := gameplayTargetPartySlots(ctx, s.c.DB, accountID, party.ID)
	if err != nil {
		return nil, err
	}
	if !gameplayValidatePartySlots(targetSlots) {
		return nil, gameplayError(http.StatusBadRequest, "party_slot_set_invalid")
	}
	slotByPosition := make(map[int32]gameplayTargetPartySlot, 5)
	for _, slot := range targetSlots {
		slotByPosition[slot.Position] = slot
	}

	var characters []struct {
		ID                int64 `gorm:"column:id"`
		ProtocolObjectID  int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID int64 `gorm:"column:character_master_id"`
		Level             int32 `gorm:"column:level"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, character_master_id, level
		FROM character_instances
		WHERE user_id = ?
		ORDER BY level DESC, protocol_object_id
	`, accountID).Scan(&characters).Error; err != nil {
		return nil, err
	}
	var posters []struct {
		ID             int64 `gorm:"column:id"`
		PosterMasterID int64 `gorm:"column:poster_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT id, poster_master_id FROM poster_instances
		WHERE user_id = ? ORDER BY level DESC, id
	`, accountID).Scan(&posters).Error; err != nil {
		return nil, err
	}
	var accessories []struct {
		ID                int64 `gorm:"column:id"`
		AccessoryMasterID int64 `gorm:"column:accessory_master_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT id, accessory_master_id FROM accessory_instances
		WHERE user_id = ? ORDER BY level DESC, id
	`, accountID).Scan(&accessories).Error; err != nil {
		return nil, err
	}

	resolveCharacter := func(source *gameplayAuditionSlotSnapshot) (int64, bool) {
		for _, character := range characters {
			if character.ProtocolObjectID == source.CharacterID && character.CharacterMasterID == source.CharacterMasterID {
				return character.ID, true
			}
		}
		for _, character := range characters {
			if character.CharacterMasterID == source.CharacterMasterID {
				return character.ID, true
			}
		}
		return 0, false
	}
	resolvePoster := func(sourceID, masterID *int64) *int64 {
		if masterID == nil || *masterID <= 0 {
			return nil
		}
		for _, poster := range posters {
			if sourceID != nil && poster.ID == *sourceID && poster.PosterMasterID == *masterID {
				value := poster.ID
				return &value
			}
		}
		for _, poster := range posters {
			if poster.PosterMasterID == *masterID {
				value := poster.ID
				return &value
			}
		}
		return nil
	}
	resolveAccessory := func(sourceID, masterID *int64) *int64 {
		if masterID == nil || *masterID <= 0 {
			return nil
		}
		for _, accessory := range accessories {
			if sourceID != nil && accessory.ID == *sourceID && accessory.AccessoryMasterID == *masterID {
				value := accessory.ID
				return &value
			}
		}
		for _, accessory := range accessories {
			if accessory.AccessoryMasterID == *masterID {
				value := accessory.ID
				return &value
			}
		}
		return nil
	}

	type resolvedSlot struct {
		Position       int32
		CharacterID    int64
		PosterID       *int64
		AccessoryID    *int64
		BonusFlags     int64
		ProtocolSlotID int64
	}
	resolved := make([]resolvedSlot, 0, 5)
	alreadyApplied := party.LeaderPosition == snapshot.LeaderPosition
	for _, source := range snapshot.Slots {
		target, ok := slotByPosition[source.Position]
		if !ok {
			return nil, gameplayError(http.StatusBadRequest, "party_slot_set_invalid")
		}
		characterID, ok := resolveCharacter(source)
		if !ok {
			return nil, gameplayError(http.StatusBadRequest, "audition_copy_character_not_owned")
		}
		posterID := resolvePoster(source.PosterID, source.PosterMasterID)
		accessoryID := resolveAccessory(source.AccessoryID, source.AccessoryMasterID)
		resolved = append(resolved, resolvedSlot{
			Position:       source.Position,
			CharacterID:    characterID,
			PosterID:       posterID,
			AccessoryID:    accessoryID,
			BonusFlags:     target.BonusAbilityEnableFlags,
			ProtocolSlotID: target.ProtocolObjectID,
		})
		if target.CharacterInstanceID == nil || *target.CharacterInstanceID != characterID ||
			!gameplayOptionalInt64Equal(target.PosterInstanceID, posterID) ||
			!gameplayOptionalInt64Equal(target.AccessoryInstanceID, accessoryID) {
			alreadyApplied = false
		}
	}
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].Position < resolved[j].Position })
	if alreadyApplied {
		return &AuditionCopyResult{Result: &protocol.BooleanResult{IsSuccess: true}, Updates: []protocol.IDataObjectUnion{}}, nil
	}

	updates := make([]protocol.IDataObjectUnion, 0, 7)
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if err := tx.WithContext(ctx).Exec(`
			UPDATE parties
			SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0
		`, snapshot.LeaderPosition, now, party.ID, accountID).Error; err != nil {
			return err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Party{
			Id:             party.ProtocolObjectID,
			Order:          party.SlotIndex,
			Name:           party.Name,
			LeaderPosition: snapshot.LeaderPosition,
		}})
		affectedAccessories := make(map[int64]bool)
		for index, slot := range resolved {
			oldAccessory := targetSlots[index].AccessoryInstanceID
			if !gameplayOptionalInt64Equal(oldAccessory, slot.AccessoryID) {
				if oldAccessory != nil {
					affectedAccessories[*oldAccessory] = true
				}
				if slot.AccessoryID != nil {
					affectedAccessories[*slot.AccessoryID] = true
				}
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE party_slots
				SET character_instance_id = ?, poster_instance_id = ?, accessory_instance_id = ?,
				    revision = revision + 1
				WHERE party_id = ? AND position = ?
			`, slot.CharacterID, slot.PosterID, slot.AccessoryID, party.ID, slot.Position).Error; err != nil {
				return err
			}
			var characterProtocolID int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT protocol_object_id FROM character_instances WHERE id = ? AND user_id = ?
			`, slot.CharacterID, accountID).Scan(&characterProtocolID).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.PartySlot{
				Id:                      slot.ProtocolSlotID,
				PartyId:                 party.ProtocolObjectID,
				Position:                slot.Position,
				CharacterId:             characterProtocolID,
				PosterId:                slot.PosterID,
				AccessoryId:             slot.AccessoryID,
				BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusFlags),
			}})
		}
		if len(affectedAccessories) > 0 {
			accessoryUpdates, err := s.buildAccessoryUpdates(ctx, tx, accountID, affectedAccessories)
			if err != nil {
				return err
			}
			updates = append(updates, accessoryUpdates...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &AuditionCopyResult{
		Result:  &protocol.BooleanResult{IsSuccess: true},
		Updates: updates,
	}, nil
}

func gameplayOptionalInt64Equal(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func (s *GameplayModesService) buildAccessoryUpdates(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	ids map[int64]bool,
) ([]protocol.IDataObjectUnion, error) {
	var rows []struct {
		ID                 int64  `gorm:"column:id"`
		AccessoryMasterID  int64  `gorm:"column:accessory_master_id"`
		Level              int32  `gorm:"column:level"`
		Locked             bool   `gorm:"column:locked"`
		Favorite           bool   `gorm:"column:favorite"`
		EffectsMessagePack []byte `gorm:"column:effect_ids_msgpack"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, accessory_master_id, level, locked, favorite, effect_ids_msgpack
		FROM accessory_instances WHERE user_id = ? ORDER BY id
	`, accountID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	var counts []struct {
		AccessoryID int64 `gorm:"column:accessory_instance_id"`
		Count       int32 `gorm:"column:count"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT ps.accessory_instance_id, COUNT(*)::integer AS count
		FROM party_slots ps
		JOIN parties p ON p.id = ps.party_id
		WHERE p.user_id = ? AND ps.accessory_instance_id IS NOT NULL
		GROUP BY ps.accessory_instance_id
	`, accountID).Scan(&counts).Error; err != nil {
		return nil, err
	}
	referenceCounts := make(map[int64]int32, len(counts))
	for _, count := range counts {
		referenceCounts[count.AccessoryID] = count.Count
	}
	out := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, row := range rows {
		if !ids[row.ID] {
			continue
		}
		var effects []int64
		if len(row.EffectsMessagePack) > 0 {
			_ = msgpack.Unmarshal(row.EffectsMessagePack, &effects)
		}
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Accessory{
			Id:                row.ID,
			AccessoryMasterId: row.AccessoryMasterID,
			Level:             row.Level,
			Locked:            row.Locked,
			AccessoryEffects:  effects,
			ReferenceCounting: referenceCounts[row.ID],
			IsFavorite:        row.Favorite,
		}})
	}
	return out, nil
}

type gameplayAuditionState struct {
	AuditionMasterID int64
	Phase            int32
	SkipClearPhase   int32
	BestScore        int64
	Status           int32
	ClearedAt        *int64
}

func gameplayHasCompletedAuditionStages(
	states map[int64]*gameplayAuditionState,
	masters []*protocol.AuditionMaster,
	stageCount, requiredPhase int,
) bool {
	if len(masters) < stageCount {
		return false
	}
	for index := 0; index < stageCount; index++ {
		state := states[masters[index].Id]
		if state == nil {
			return false
		}
		phase := state.Phase
		if state.SkipClearPhase > phase {
			phase = state.SkipClearPhase
		}
		if phase < int32(requiredPhase) {
			return false
		}
	}
	return true
}

func gameplayReleasedAuditions(md *protocol.MasterDatabase, now time.Time) []*protocol.AuditionMaster {
	if md == nil || md.AuditionMaster == nil {
		return []*protocol.AuditionMaster{}
	}
	out := make([]*protocol.AuditionMaster, 0)
	for _, row := range md.AuditionMaster.All() {
		if row.Id <= 0 {
			continue
		}
		start := gameplayMasterJstInstant(row.DisplayStartAt)
		end := gameplayMasterJstInstant(row.DisplayEndAt)
		if start.IsZero() || end.IsZero() || now.Before(start) || !now.Before(end) {
			continue
		}
		copyRow := row
		out = append(out, &copyRow)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Id < out[j].Id })
	return out
}

func (s *GameplayModesService) buildAuditionPartySnapshot(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	rawJSON string,
) (*gameplayAuditionPartySnapshot, error) {
	var input gameplayAuditionPartyInput
	if err := json.Unmarshal([]byte(rawJSON), &input); err != nil {
		return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
	}
	if input.LeaderPosition < 1 || input.LeaderPosition > 5 || len(input.Slots) != 5 {
		return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
	}
	positions := make(map[int32]bool, 5)
	for _, slot := range input.Slots {
		if slot == nil || slot.Position < 1 || slot.Position > 5 ||
			slot.CharacterID <= 0 || slot.CharacterMasterID <= 0 {
			return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
		}
		positions[slot.Position] = true
	}
	if len(positions) != 5 {
		return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
	}
	var characters []struct {
		ProtocolObjectID  int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID int64 `gorm:"column:character_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT protocol_object_id, character_master_id
		FROM character_instances WHERE user_id = ?
	`, accountID).Scan(&characters).Error; err != nil {
		return nil, err
	}
	charactersByProtocol := make(map[int64]int64, len(characters))
	for _, character := range characters {
		charactersByProtocol[character.ProtocolObjectID] = character.CharacterMasterID
	}
	sort.Slice(input.Slots, func(i, j int) bool { return input.Slots[i].Position < input.Slots[j].Position })
	out := &gameplayAuditionPartySnapshot{
		LeaderPosition: input.LeaderPosition,
		Slots:          make([]*gameplayAuditionSlotSnapshot, 0, 5),
	}
	md := s.masterDB()
	for _, source := range input.Slots {
		masterID, ok := charactersByProtocol[source.CharacterID]
		if !ok || masterID != source.CharacterMasterID {
			return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
		}
		level := source.CharacterLevel
		if level <= 0 {
			level = source.Level
		}
		talentStage := source.CharacterTalentStage
		if talentStage == 0 {
			talentStage = source.TalentStage
		}
		awakening := source.CharacterAwakeningPhase
		if awakening == 0 {
			awakening = source.AwakeningPhase
		}
		status := input.OpeningStatuses[strconv.Itoa(int(source.Position))]
		if status == nil {
			status = gameplayBuildAuditionStatus(md, source.CharacterMasterID, level)
		}
		var posterLevel, posterBreakthrough *int32
		if source.PosterMasterID != nil && *source.PosterMasterID > 0 {
			posterLevel = source.PosterLevel
			posterBreakthrough = source.PosterBreakthroughPhase
		}
		var accessoryLevel *int32
		if source.AccessoryMasterID != nil && *source.AccessoryMasterID > 0 {
			accessoryLevel = source.AccessoryLevel
		}
		out.Slots = append(out.Slots, &gameplayAuditionSlotSnapshot{
			Position:                        source.Position,
			CharacterID:                     source.CharacterID,
			CharacterMasterID:               source.CharacterMasterID,
			CharacterLevel:                  level,
			CharacterTalentStage:            talentStage,
			CharacterAwakeningPhase:         awakening,
			PosterID:                        source.PosterID,
			PosterMasterID:                  source.PosterMasterID,
			PosterLevel:                     posterLevel,
			PosterBreakthroughPhase:         posterBreakthrough,
			AccessoryID:                     source.AccessoryID,
			AccessoryMasterID:               source.AccessoryMasterID,
			AccessoryLevel:                  accessoryLevel,
			StarRank:                        source.StarRank,
			CurrentStatus:                   status,
			CharacterDisplayAwakeningStatus: source.CharacterDisplayAwakeningStatus,
		})
	}
	return out, nil
}

func gameplayBuildAuditionStatus(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	level int32,
) *gameplayStatusSnapshot {
	status := &gameplayStatusSnapshot{}
	if md == nil || md.CharacterMaster == nil || md.CharacterLevelMaster == nil {
		return status
	}
	character, ok := md.CharacterMaster.Find(characterMasterID)
	if !ok || character.MinLevelStatus == nil {
		return status
	}
	var levelRow protocol.CharacterLevelMaster
	found := false
	for _, candidate := range md.CharacterLevelMaster.All() {
		if candidate.Level != max(int32(1), level) || candidate.CharacterStatusLevel <= 0 {
			continue
		}
		if !found || candidate.StartDate.After(levelRow.StartDate) {
			levelRow = candidate
			found = true
		}
	}
	if !found {
		return status
	}
	scale := func(value int32) int32 {
		return int32(int64(value) * int64(levelRow.CharacterStatusLevel) / 100)
	}
	status.Concentration = scale(character.MinLevelStatus.Concentration)
	status.Expression = scale(character.MinLevelStatus.Expression)
	status.Vocal = scale(character.MinLevelStatus.Vocal)
	status.TotalStatus = status.Concentration + status.Expression + status.Vocal
	return status
}

func (s *GameplayModesService) recordBestAuditionSnapshot(
	ctx context.Context,
	tx *gorm.DB,
	accountID, auditionMasterID int64,
	clearedPhase int32,
	score int64,
	difficulty protocol.MusicDifficulties,
	rateGrade protocol.AchievementRateGrades,
	partyJSON string,
	now int64,
) (int64, string, error) {
	snapshot, err := s.buildAuditionPartySnapshot(ctx, tx, accountID, partyJSON)
	if err != nil {
		return 0, "", err
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return 0, "", err
	}
	var existing struct {
		ID    int64 `gorm:"column:id"`
		Score int64 `gorm:"column:score"`
	}
	result := tx.WithContext(ctx).Raw(`
		SELECT id, score FROM audition_clear_party_snapshots
		WHERE user_id = ? AND audition_master_id = ? AND cleared_phase = ?
	`, accountID, auditionMasterID, clearedPhase).Scan(&existing)
	if result.Error != nil {
		return 0, "", result.Error
	}
	shouldWrite := result.RowsAffected == 0 || existing.ID == 0 || score > existing.Score
	if shouldWrite {
		if result.RowsAffected == 0 || existing.ID == 0 {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO audition_clear_party_snapshots
					(user_id, audition_master_id, cleared_phase, score, difficulty, rate_grade,
					 leader_position, party_snapshot_json, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?, ?)
			`, accountID, auditionMasterID, clearedPhase, score, int32(difficulty), int32(rateGrade),
				snapshot.LeaderPosition, string(encoded), now, now).Error; err != nil {
				return 0, "", err
			}
		} else if err := tx.WithContext(ctx).Exec(`
			UPDATE audition_clear_party_snapshots
			SET score = ?, difficulty = ?, rate_grade = ?, leader_position = ?,
			    party_snapshot_json = ?::jsonb, updated_at = ?
			WHERE id = ? AND user_id = ?
		`, score, int32(difficulty), int32(rateGrade), snapshot.LeaderPosition,
			string(encoded), now, existing.ID, accountID).Error; err != nil {
			return 0, "", err
		}
	}
	var bestID int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT id FROM audition_clear_party_snapshots
		WHERE user_id = ? AND audition_master_id = ?
		ORDER BY score DESC, updated_at, id
		LIMIT 1
	`, accountID, auditionMasterID).Scan(&bestID).Error; err != nil {
		return 0, "", err
	}
	var publicUserID int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT public_user_id FROM auth_accounts WHERE id = ?
	`, accountID).Scan(&publicUserID).Error; err != nil {
		return 0, "", err
	}
	return bestID, strconv.FormatInt(publicUserID, 10), nil
}

func (s *GameplayModesService) SettleAudition(
	ctx context.Context,
	request AuditionPartySettlement,
) (*AuditionSettlementResult, error) {
	if request.AccountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	md := s.masterDB()
	if md == nil || md.AuditionMaster == nil {
		return nil, gameplayError(http.StatusInternalServerError, "audition_master_not_found")
	}
	audition, ok := md.AuditionMaster.Find(request.AuditionMasterID)
	if !ok {
		return nil, gameplayError(http.StatusInternalServerError, "audition_master_not_found")
	}
	if audition.MusicMasterId > 0 && audition.MusicMasterId != request.MusicMasterID {
		return nil, gameplayError(http.StatusInternalServerError, "audition_music_mismatch")
	}
	now := request.CompletedAtMs
	if now <= 0 {
		now = s.nowMs()
	}
	released := gameplayReleasedAuditions(md, gameplayTimeFromMs(now))
	targetStageIndex := -1
	for index, master := range released {
		if master.Id == request.AuditionMasterID {
			targetStageIndex = index
			break
		}
	}
	if targetStageIndex < 0 {
		return nil, gameplayError(http.StatusInternalServerError, "audition_order_not_found")
	}
	phases, err := gameplayAuditionPhases(md, request.AuditionMasterID)
	if err != nil {
		return nil, err
	}

	var result *AuditionSettlementResult
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var stateRows []struct {
			AuditionMasterID int64  `gorm:"column:audition_master_id"`
			Phase            int32  `gorm:"column:phase"`
			SkipClearPhase   int32  `gorm:"column:skip_clear_phase"`
			BestScore        int64  `gorm:"column:best_score"`
			Status           int32  `gorm:"column:status"`
			ClearedAt        *int64 `gorm:"column:cleared_at"`
			UpdatedAt        int64  `gorm:"column:updated_at"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT audition_master_id, phase, skip_clear_phase, best_score, status, cleared_at, updated_at
			FROM audition_clear_states WHERE user_id = ?
		`, request.AccountID).Scan(&stateRows).Error; err != nil {
			return err
		}
		originalStates := make(map[int64]*gameplayAuditionState, len(stateRows))
		states := make(map[int64]*gameplayAuditionState, len(stateRows))
		for _, row := range stateRows {
			value := &gameplayAuditionState{
				AuditionMasterID: row.AuditionMasterID,
				Phase:            row.Phase,
				SkipClearPhase:   row.SkipClearPhase,
				BestScore:        row.BestScore,
				Status:           row.Status,
				ClearedAt:        row.ClearedAt,
			}
			originalStates[row.AuditionMasterID] = &gameplayAuditionState{
				AuditionMasterID: row.AuditionMasterID,
				Phase:            row.Phase,
				SkipClearPhase:   row.SkipClearPhase,
				BestScore:        row.BestScore,
				Status:           row.Status,
				ClearedAt:        row.ClearedAt,
			}
			states[row.AuditionMasterID] = value
		}
		before := states[request.AuditionMasterID]
		twoStarUnlocked := gameplayHasCompletedAuditionStages(states, released, 20, 1)
		threeStarUnlocked := gameplayHasCompletedAuditionStages(states, released, 30, 2)
		maximumAllowedPhase := int32(1)
		if threeStarUnlocked {
			maximumAllowedPhase = 3
		} else if twoStarUnlocked {
			maximumAllowedPhase = 2
		}
		beforePhase := int32(0)
		if before != nil {
			beforePhase = max(int32(0), before.Phase)
		}
		achievedPhase := int32(0)
		maxPhase := int32(0)
		for _, phase := range phases {
			if phase.Phase > maxPhase {
				maxPhase = phase.Phase
			}
			if phase.Phase <= maximumAllowedPhase && request.Score >= phase.ClearScore && phase.Phase > achievedPhase {
				achievedPhase = phase.Phase
			}
		}
		afterPhase := max(beforePhase, achievedPhase)
		newlyCleared := make([]gameplayAuditionPhase, 0)
		for _, phase := range phases {
			if phase.Phase > beforePhase && phase.Phase <= afterPhase {
				newlyCleared = append(newlyCleared, phase)
			}
		}
		completeStatus := int32(0)
		if afterPhase >= maxPhase {
			completeStatus = 1
		}
		if before == nil {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO audition_clear_states
					(user_id, audition_master_id, phase, skip_clear_phase, best_score, status, cleared_at, updated_at)
				VALUES (?, ?, ?, 0, ?, ?, ?, ?)
			`, request.AccountID, request.AuditionMasterID, afterPhase, request.Score, completeStatus,
				gameplayNullableInt64(completeStatus == 1, now), now).Error; err != nil {
				return err
			}
		} else {
			phaseValue := max(before.Phase, afterPhase)
			bestScore := max(before.BestScore, request.Score)
			statusValue := max(before.Status, completeStatus)
			clearedAt := gameplayExistingClearedAt(originalStates[request.AuditionMasterID], now, completeStatus == 1)
			if err := tx.WithContext(ctx).Exec(`
				UPDATE audition_clear_states
				SET phase = ?, best_score = ?, status = ?, cleared_at = ?, updated_at = ?
				WHERE user_id = ? AND audition_master_id = ?
			`, phaseValue, bestScore, statusValue, clearedAt, now,
				request.AccountID, request.AuditionMasterID).Error; err != nil {
				return err
			}
		}
		states[request.AuditionMasterID] = &gameplayAuditionState{
			AuditionMasterID: request.AuditionMasterID,
			Phase:            afterPhase,
			SkipClearPhase:   gameplayStateSkip(before),
			BestScore:        max(gameplayStateBest(before), request.Score),
			Status:           completeStatus,
			ClearedAt:        gameplayExistingClearedAt(originalStates[request.AuditionMasterID], now, completeStatus == 1),
		}

		requiredTargetPhase := afterPhase
		if requiredTargetPhase < 1 {
			requiredTargetPhase = 1
		}
		if requiredTargetPhase > 2 {
			requiredTargetPhase = 2
		}
		isChallengeClear := maxPhase >= 3 && achievedPhase >= requiredTargetPhase
		type skippedStage struct {
			Master        *protocol.AuditionMaster
			StageNumber   int
			RequiredPhase int32
			OriginalState *gameplayAuditionState
		}
		skippedStages := make([]skippedStage, 0)
		if isChallengeClear {
			for index := 0; index < targetStageIndex; index++ {
				master := released[index]
				state := states[master.Id]
				completedPhase := int32(0)
				if state != nil {
					completedPhase = max(state.Phase, state.SkipClearPhase)
				}
				if completedPhase >= requiredTargetPhase {
					continue
				}
				original := originalStates[master.Id]
				skippedStages = append(skippedStages, skippedStage{
					Master:        master,
					StageNumber:   index + 1,
					RequiredPhase: requiredTargetPhase,
					OriginalState: original,
				})
			}
		}
		for _, skipped := range skippedStages {
			if skipped.OriginalState == nil {
				if err := tx.WithContext(ctx).Exec(`
					INSERT INTO audition_clear_states
						(user_id, audition_master_id, phase, skip_clear_phase, best_score, status, updated_at)
					VALUES (?, ?, 0, ?, 0, 0, ?)
				`, request.AccountID, skipped.Master.Id, skipped.RequiredPhase, now).Error; err != nil {
					return err
				}
			} else {
				newSkip := max(skipped.OriginalState.SkipClearPhase, skipped.RequiredPhase)
				if err := tx.WithContext(ctx).Exec(`
					UPDATE audition_clear_states
					SET skip_clear_phase = ?, updated_at = ?
					WHERE user_id = ? AND audition_master_id = ?
				`, newSkip, now, request.AccountID, skipped.Master.Id).Error; err != nil {
					return err
				}
			}
			previous := states[skipped.Master.Id]
			phaseValue := gameplayStatePhase(previous)
			skipValue := max(gameplayStateSkip(previous), skipped.RequiredPhase)
			states[skipped.Master.Id] = &gameplayAuditionState{
				AuditionMasterID: skipped.Master.Id,
				Phase:            phaseValue,
				SkipClearPhase:   skipValue,
				BestScore:        gameplayStateBest(previous),
				Status:           0,
			}
		}

		retroactivePhases := make([]gameplayAuditionPhase, 0)
		retroactiveMasterIDs := make(map[int64]bool)
		if gameplayHasCompletedAuditionStages(states, released, 20, 1) {
			phaseTwoByMaster := make(map[int64]gameplayAuditionPhase)
			if md.AuditionPhaseMaster != nil {
				for _, row := range md.AuditionPhaseMaster.All() {
					if row.AuditionasterId <= 0 || row.Phase != 2 {
						continue
					}
					candidate := gameplayAuditionPhase{
						ID:               row.Id,
						AuditionMasterID: row.AuditionasterId,
						Phase:            2,
						ClearScore:       row.ClearScore,
						RewardPackageID:  row.AuditionRewardPackageMasterId,
					}
					existing, found := phaseTwoByMaster[row.AuditionasterId]
					if !found || candidate.ID < existing.ID {
						phaseTwoByMaster[row.AuditionasterId] = candidate
					}
				}
			}
			stateIDs := make([]int64, 0, len(states))
			for masterID := range states {
				stateIDs = append(stateIDs, masterID)
			}
			sort.Slice(stateIDs, func(i, j int) bool { return stateIDs[i] < stateIDs[j] })
			for _, masterID := range stateIDs {
				state := states[masterID]
				phaseTwo, found := phaseTwoByMaster[masterID]
				if !found || state.Phase >= 2 || state.BestScore <= 0 || state.BestScore < phaseTwo.ClearScore {
					continue
				}
				stageMaxPhase := int32(0)
				for _, phase := range md.AuditionPhaseMaster.All() {
					if phase.AuditionasterId == masterID && int32(phase.Phase) > stageMaxPhase {
						stageMaxPhase = int32(phase.Phase)
					}
				}
				statusValue := int32(0)
				if stageMaxPhase <= 2 {
					statusValue = 1
				}
				clearedAt := any(nil)
				if stageMaxPhase <= 2 {
					clearedAt = now
				}
				if err := tx.WithContext(ctx).Exec(`
					UPDATE audition_clear_states
					SET phase = 2, status = GREATEST(status, ?), cleared_at = COALESCE(cleared_at, ?), updated_at = ?
					WHERE user_id = ? AND audition_master_id = ? AND phase < 2
				`, statusValue, clearedAt, now, request.AccountID, masterID).Error; err != nil {
					return err
				}
				states[masterID] = &gameplayAuditionState{
					AuditionMasterID: masterID,
					Phase:            2,
					SkipClearPhase:   state.SkipClearPhase,
					BestScore:        state.BestScore,
					Status:           max(state.Status, statusValue),
					ClearedAt:        state.ClearedAt,
				}
				retroactivePhases = append(retroactivePhases, phaseTwo)
				retroactiveMasterIDs[masterID] = true
			}
			if retroactiveMasterIDs[request.AuditionMasterID] {
				afterPhase = max(afterPhase, 2)
			}
		}

		var partyID int64
		var partyPublicUserID string
		if achievedPhase > 0 {
			partyID, partyPublicUserID, err = s.recordBestAuditionSnapshot(
				ctx, tx, request.AccountID, request.AuditionMasterID, afterPhase, request.Score,
				request.Difficulty, request.RateGrade, request.PartySnapshotJSON, now,
			)
			if err != nil {
				return err
			}
		}

		rewardPhases := make([]gameplayAuditionPhase, 0, len(newlyCleared)+len(retroactivePhases))
		rewardPhases = append(rewardPhases, newlyCleared...)
		rewardPhases = append(rewardPhases, retroactivePhases...)
		for _, skipped := range skippedStages {
			oldPhase := gameplayStatePhase(skipped.OriginalState)
			oldSkip := gameplayStateSkip(skipped.OriginalState)
			oldCompleted := max(oldPhase, oldSkip)
			if md.AuditionPhaseMaster != nil {
				for _, row := range md.AuditionPhaseMaster.All() {
					if row.AuditionasterId == skipped.Master.Id && int32(row.Phase) > oldCompleted && int32(row.Phase) <= skipped.RequiredPhase {
						rewardPhases = append(rewardPhases, gameplayAuditionPhase{
							ID:               row.Id,
							AuditionMasterID: row.AuditionasterId,
							Phase:            int32(row.Phase),
							ClearScore:       row.ClearScore,
							RewardPackageID:  row.AuditionRewardPackageMasterId,
						})
					}
				}
			}
		}
		uniqueRewardPhases := make(map[[2]int64]gameplayAuditionPhase)
		for _, phase := range rewardPhases {
			uniqueRewardPhases[[2]int64{phase.AuditionMasterID, int64(phase.Phase)}] = phase
		}
		phaseKeys := make([][2]int64, 0, len(uniqueRewardPhases))
		for key := range uniqueRewardPhases {
			phaseKeys = append(phaseKeys, key)
		}
		sort.Slice(phaseKeys, func(i, j int) bool {
			if phaseKeys[i][0] != phaseKeys[j][0] {
				return phaseKeys[i][0] < phaseKeys[j][0]
			}
			return phaseKeys[i][1] < phaseKeys[j][1]
		})
		var claimedKeys []string
		if err := tx.WithContext(ctx).Raw(`
			SELECT grant_key FROM asset_reward_grants
			WHERE user_id = ? AND grant_key LIKE 'audition-phase:%'
		`, request.AccountID).Scan(&claimedKeys).Error; err != nil {
			return err
		}
		claimed := make(map[string]bool, len(claimedKeys))
		for _, key := range claimedKeys {
			claimed[key] = true
		}
		var importedCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM official_user_imports WHERE account_id = ?
		`, request.AccountID).Scan(&importedCount).Error; err != nil {
			return err
		}
		rewardRows := make([]gameplayReward, 0)
		for _, key := range phaseKeys {
			phase := uniqueRewardPhases[key]
			claimKey := fmt.Sprintf("audition-phase:%d:%d", phase.AuditionMasterID, phase.Phase)
			if claimed[claimKey] {
				continue
			}
			original := originalStates[phase.AuditionMasterID]
			if importedCount > 0 && original != nil && original.SkipClearPhase >= phase.Phase {
				continue
			}
			claimed[claimKey] = true
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO asset_reward_grants
					(user_id, grant_key, source_type, source_master_id, granted_at, claimed_at, state, revision)
				VALUES (?, ?, 0, ?, ?, ?, 1, 1)
			`, request.AccountID, claimKey, phase.AuditionMasterID, now, now).Error; err != nil {
				return err
			}
			if phase.RewardPackageID <= 0 || md.AuditionRewardPackageMaster == nil {
				continue
			}
			pkg, ok := md.AuditionRewardPackageMaster.Find(phase.RewardPackageID)
			if !ok {
				return gameplayError(http.StatusInternalServerError, "audition_reward_package_not_found")
			}
			for _, reward := range pkg.Rewards {
				if reward == nil {
					continue
				}
				rewardRows = append(rewardRows, gameplayReward{
					Type:     reward.ThingType,
					MasterID: reward.ThingId,
					Quantity: reward.ThingQuantity,
				})
			}
		}

		maximumPlayerRank := int32(50 + len(released))
		completedTwoStarStages := 0
		for _, state := range states {
			if state.Phase >= 2 || state.SkipClearPhase >= 2 {
				completedTwoStarStages++
			}
		}
		calculatedRankLimit := int32(50 + completedTwoStarStages)
		if calculatedRankLimit > maximumPlayerRank {
			calculatedRankLimit = maximumPlayerRank
		}
		var currentRankLimit int32
		if err := tx.WithContext(ctx).Raw(`
			SELECT player_rank_limit FROM user_profiles WHERE user_id = ?
		`, request.AccountID).Scan(&currentRankLimit).Error; err != nil {
			return err
		}
		rankCapRewardCount := max(int32(0), calculatedRankLimit-currentRankLimit)
		filteredRewards := rewardRows[:0]
		for _, reward := range rewardRows {
			if reward.Type == protocol.ThingTypes_Item && reward.MasterID == 610001 {
				continue
			}
			filteredRewards = append(filteredRewards, reward)
		}
		rewardRows = filteredRewards
		if rankCapRewardCount > 0 {
			rewardRows = append(rewardRows, gameplayReward{
				Type:     protocol.ThingTypes_Item,
				MasterID: 610001,
				Quantity: rankCapRewardCount,
			})
		}
		mergedRewards := gameplayMergeRewards(rewardRows)
		grantUpdates, received, err := s.grantRewards(
			ctx, tx, request.AccountID, mergedRewards, now, maximumPlayerRank,
		)
		if err != nil {
			return err
		}
		updates := make([]protocol.IDataObjectUnion, 0, len(grantUpdates)+len(skippedStages)+3)
		var finalUser *protocol.IDataObjectUnion
		for index := range grantUpdates {
			if _, ok := grantUpdates[index].Value.(*protocol.User); ok {
				value := grantUpdates[index]
				finalUser = &value
				continue
			}
			updates = append(updates, grantUpdates[index])
		}
		for _, skipped := range skippedStages {
			state := states[skipped.Master.Id]
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.AuditionClear{
				Id:                   skipped.Master.Id,
				AuditionMasterId:     skipped.Master.Id,
				ClearPhase:           uint8(gameplayStatePhase(state)),
				AuditionClearPartyId: 0,
				UserId:               "",
				SkipClearPhase:       uint8(gameplayStateSkip(state)),
			}})
		}
		retroactiveIDs := make([]int64, 0, len(retroactiveMasterIDs))
		for masterID := range retroactiveMasterIDs {
			if masterID == request.AuditionMasterID {
				continue
			}
			skipped := false
			for _, stage := range skippedStages {
				if stage.Master.Id == masterID {
					skipped = true
					break
				}
			}
			if !skipped {
				retroactiveIDs = append(retroactiveIDs, masterID)
			}
		}
		sort.Slice(retroactiveIDs, func(i, j int) bool { return retroactiveIDs[i] < retroactiveIDs[j] })
		for _, masterID := range retroactiveIDs {
			state := states[masterID]
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.AuditionClear{
				Id:                   masterID,
				AuditionMasterId:     masterID,
				ClearPhase:           2,
				AuditionClearPartyId: 0,
				UserId:               "",
				SkipClearPhase:       uint8(gameplayStateSkip(state)),
			}})
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.AuditionClear{
			Id:                   request.AuditionMasterID,
			AuditionMasterId:     request.AuditionMasterID,
			ClearPhase:           uint8(afterPhase),
			AuditionClearPartyId: partyID,
			UserId:               partyPublicUserID,
			SkipClearPhase:       uint8(gameplayStateSkip(before)),
		}})
		if finalUser != nil {
			updates = append(updates, *finalUser)
		}
		clearedStageCount := int32(0)
		if len(newlyCleared) > 0 && max(gameplayStatePhase(before), gameplayStateSkip(before)) == 0 {
			clearedStageCount++
		}
		clearedStageCount += int32(len(skippedStages))
		result = &AuditionSettlementResult{
			BeforePhase:       uint8(beforePhase),
			AfterPhase:        uint8(afterPhase),
			Rewards:           received,
			ClearedStageCount: clearedStageCount,
			Updates:           updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func gameplayNullableInt64(enabled bool, value int64) *int64 {
	if !enabled {
		return nil
	}
	return &value
}

func gameplayExistingClearedAt(state *gameplayAuditionState, now int64, complete bool) *int64 {
	if state != nil && state.ClearedAt != nil {
		value := *state.ClearedAt
		return &value
	}
	if complete {
		return &now
	}
	return nil
}

func gameplayStatePhase(state *gameplayAuditionState) int32 {
	if state == nil {
		return 0
	}
	return state.Phase
}

func gameplayStateSkip(state *gameplayAuditionState) int32 {
	if state == nil {
		return 0
	}
	return state.SkipClearPhase
}

func gameplayStateBest(state *gameplayAuditionState) int64 {
	if state == nil {
		return 0
	}
	return state.BestScore
}

// ---------------------------------------------------------------------------
// Leagues
// ---------------------------------------------------------------------------

type gameplayLeagueEnrollment struct {
	AccountID          int64
	PublicUserID       int64
	ClassType          protocol.LeagueClassTypes
	BestClassType      protocol.LeagueClassTypes
	StarEnrollCount    int32
	DaiStarEnrollCount int32
	LeagueMasterID     int64
	SeasonMasterID     int64
	SeasonKey          string
	GroupID            int64
	GroupNumber        int32
	BestScore          *int64
	ParticipatedAt     *int64
	Score              int64
	PlayCount          int32
	StateJSON          *string
}

type gameplayLeagueState struct {
	AccountID      int64
	PublicUserID   int64
	ClassType      protocol.LeagueClassTypes
	LeagueMasterID int64
	SeasonKey      string
	GroupID        *int64
	GroupNumber    *int32
	Score          int64
	PlayCount      int32
	BestScore      *int64
	ParticipatedAt *int64
	StateJSON      *string
	EnrolledAt     int64
	UpdatedAt      int64
}

type gameplayLeagueSnapshot struct {
	Version               int                               `json:"Version"`
	ProtocolObjectID      int64                             `json:"ProtocolObjectId"`
	SlotProtocolObjectIDs []int64                           `json:"SlotProtocolObjectIds"`
	Difficulty            protocol.MusicDifficulties        `json:"Difficulty"`
	ActingAbility         int32                             `json:"ActingAbility"`
	LeaderPosition        int32                             `json:"LeaderPosition"`
	Slots                 []*protocol.LeaguePartySlotResult `json:"Slots"`
}

type gameplayLeagueRankingRow struct {
	AccountID      int64   `gorm:"column:account_id"`
	PublicUserID   int64   `gorm:"column:public_user_id"`
	LeagueMasterID int64   `gorm:"column:league_master_id"`
	ClassType      int32   `gorm:"column:class_type"`
	UserName       string  `gorm:"column:user_name"`
	BestScore      int64   `gorm:"column:best_score"`
	Participated   bool    `gorm:"column:participated"`
	ParticipatedAt *int64  `gorm:"column:participated_at"`
	EnrolledAt     int64   `gorm:"column:enrolled_at"`
	UpdatedAt      int64   `gorm:"column:updated_at"`
	StateJSON      *string `gorm:"column:state_json"`
}

type gameplayLeagueRankingMember struct {
	gameplayLeagueRankingRow
	Rank *int32
}

type gameplayLeagueBorders struct {
	UpScore   *int64
	UpRank    *int32
	KeepScore *int64
	KeepRank  *int32
}

func gameplayLeagueMasters(md *protocol.MasterDatabase) []*protocol.LeagueMaster {
	if md == nil || md.LeagueMaster == nil {
		return []*protocol.LeagueMaster{}
	}
	out := make([]*protocol.LeagueMaster, 0)
	for _, value := range md.LeagueMaster.All() {
		if value.Id <= 0 || value.MusicMasterId <= 0 ||
			value.LeagueClassGroupMasterId <= 0 || value.LeagueSeasonMasterId <= 0 ||
			value.DisplayStartAt.IsZero() || value.CountingStartAt.IsZero() || value.DisplayEndAt.IsZero() {
			continue
		}
		start := gameplayMasterJstInstant(value.DisplayStartAt)
		counting := gameplayMasterJstInstant(value.CountingStartAt)
		end := gameplayMasterJstInstant(value.DisplayEndAt)
		if !start.Before(end) || counting.After(end) {
			continue
		}
		copyRow := value
		out = append(out, &copyRow)
	}
	sort.Slice(out, func(i, j int) bool {
		left := gameplayMasterJstInstant(out[i].DisplayStartAt)
		right := gameplayMasterJstInstant(out[j].DisplayStartAt)
		if !left.Equal(right) {
			return left.Before(right)
		}
		return out[i].Id < out[j].Id
	})
	return out
}

func gameplaySelectLeagueMaster(md *protocol.MasterDatabase, now time.Time) (*protocol.LeagueMaster, bool) {
	values := gameplayLeagueMasters(md)
	if len(values) == 0 {
		return nil, false
	}
	var active *protocol.LeagueMaster
	for _, value := range values {
		start := gameplayMasterJstInstant(value.DisplayStartAt)
		end := gameplayMasterJstInstant(value.DisplayEndAt)
		if now.Before(start) || !now.Before(end) {
			continue
		}
		if active == nil || start.After(gameplayMasterJstInstant(active.DisplayStartAt)) ||
			(start.Equal(gameplayMasterJstInstant(active.DisplayStartAt)) && value.Id > active.Id) {
			active = value
		}
	}
	if active != nil {
		return active, false
	}
	var fallback *protocol.LeagueMaster
	for _, value := range values {
		start := gameplayMasterJstInstant(value.DisplayStartAt)
		if start.After(now) {
			continue
		}
		if fallback == nil || start.After(gameplayMasterJstInstant(fallback.DisplayStartAt)) ||
			(start.Equal(gameplayMasterJstInstant(fallback.DisplayStartAt)) && value.Id > fallback.Id) {
			fallback = value
		}
	}
	if fallback == nil {
		fallback = values[0]
	}
	return fallback, true
}

func gameplayFindLeagueMaster(md *protocol.MasterDatabase, masterID int64) (*protocol.LeagueMaster, error) {
	for _, value := range gameplayLeagueMasters(md) {
		if value.Id == masterID {
			return value, nil
		}
	}
	return nil, gameplayError(http.StatusNotFound, "league_master_not_found")
}

func gameplayLeagueClassDefinition(
	md *protocol.MasterDatabase,
	league *protocol.LeagueMaster,
	classType protocol.LeagueClassTypes,
) (*protocol.LeagueClassMaster, error) {
	if md == nil || md.LeagueClassGroupMaster == nil || league == nil || classType <= protocol.LeagueClassTypes_None ||
		classType > protocol.LeagueClassTypes_DaiStar {
		return nil, gameplayError(http.StatusInternalServerError, "league_class_definition_missing")
	}
	for _, group := range md.LeagueClassGroupMaster.All() {
		if group.Id != league.LeagueClassGroupMasterId {
			continue
		}
		for _, class := range group.Classes {
			if class != nil && class.LeagueClassGroupMasterId == league.LeagueClassGroupMasterId &&
				class.ClassType == classType {
				return class, nil
			}
		}
	}
	return nil, gameplayError(http.StatusInternalServerError, "league_class_definition_missing")
}

func (s *GameplayModesService) ensureLeagueEnrollment(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	league *protocol.LeagueMaster,
	now int64,
) (*gameplayLeagueEnrollment, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	var publicUserID int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT public_user_id FROM auth_accounts WHERE id = ?
	`, accountID).Scan(&publicUserID).Error; err != nil {
		return nil, err
	}
	if publicUserID <= 0 {
		return nil, gameplayError(http.StatusInternalServerError, "league_account_missing")
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO league_user_basics
			(user_id, current_class_type, best_class_type, star_enroll_count, dai_star_enroll_count,
			 created_at, updated_at, revision)
		VALUES (?, ?, ?, 0, 0, ?, ?, 1)
		ON CONFLICT (user_id) DO NOTHING
	`, accountID, int32(protocol.LeagueClassTypes_Rookie), int32(protocol.LeagueClassTypes_None), now, now).Error; err != nil {
		return nil, err
	}
	var basic struct {
		CurrentClassType               int32  `gorm:"column:current_class_type"`
		BestClassType                  int32  `gorm:"column:best_class_type"`
		StarEnrollCount                int32  `gorm:"column:star_enroll_count"`
		DaiStarEnrollCount             int32  `gorm:"column:dai_star_enroll_count"`
		LastJoinedLeagueSeasonMasterID *int64 `gorm:"column:last_joined_league_season_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT current_class_type, best_class_type, star_enroll_count, dai_star_enroll_count,
		       last_joined_league_season_master_id
		FROM league_user_basics WHERE user_id = ?
	`, accountID).Scan(&basic).Error; err != nil {
		return nil, err
	}
	classType := protocol.LeagueClassTypes(basic.CurrentClassType)
	if classType <= protocol.LeagueClassTypes_None || classType > protocol.LeagueClassTypes_DaiStar {
		return nil, gameplayError(http.StatusInternalServerError, "league_class_invalid")
	}
	seasonKey := strconv.FormatInt(league.LeagueSeasonMasterId, 10)

	var state gameplayLeagueState
	result := tx.WithContext(ctx).Raw(`
		SELECT user_id AS account_id, league_master_id, season_key, group_id, group_number,
		       score, play_count, best_score, participated_at, state_json::text AS state_json,
		       enrolled_at, updated_at
		FROM league_states WHERE user_id = ? AND league_master_id = ?
	`, accountID, league.Id).Scan(&state)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected > 0 && state.SeasonKey == seasonKey && state.GroupID != nil && *state.GroupID > 0 {
		if basic.LastJoinedLeagueSeasonMasterID == nil || *basic.LastJoinedLeagueSeasonMasterID != league.LeagueSeasonMasterId {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE league_user_basics
				SET last_joined_league_season_master_id = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ?
			`, league.LeagueSeasonMasterId, now, accountID).Error; err != nil {
				return nil, err
			}
		}
		groupNumber := int32(0)
		if state.GroupNumber != nil {
			groupNumber = *state.GroupNumber
		}
		return &gameplayLeagueEnrollment{
			AccountID: accountID, PublicUserID: publicUserID, ClassType: classType,
			BestClassType:   protocol.LeagueClassTypes(basic.BestClassType),
			StarEnrollCount: basic.StarEnrollCount, DaiStarEnrollCount: basic.DaiStarEnrollCount,
			LeagueMasterID: league.Id, SeasonMasterID: league.LeagueSeasonMasterId, SeasonKey: seasonKey,
			GroupID: *state.GroupID, GroupNumber: groupNumber, BestScore: state.BestScore,
			ParticipatedAt: state.ParticipatedAt, Score: state.Score, PlayCount: state.PlayCount,
			StateJSON: state.StateJSON,
		}, nil
	}

	var groups []struct {
		ID          int64 `gorm:"column:id"`
		GroupNumber int32 `gorm:"column:group_number"`
		Capacity    int32 `gorm:"column:capacity"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, group_number, capacity
		FROM league_groups
		WHERE league_master_id = ? AND season_key = ? AND class_type = ?
		ORDER BY group_number
	`, league.Id, seasonKey, int32(classType)).Scan(&groups).Error; err != nil {
		return nil, err
	}
	var selectedGroup struct {
		ID          int64
		GroupNumber int32
	}
	for _, group := range groups {
		var count int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM league_states WHERE league_master_id = ? AND group_id = ?
		`, league.Id, group.ID).Scan(&count).Error; err != nil {
			return nil, err
		}
		if count < int64(group.Capacity) {
			selectedGroup.ID = group.ID
			selectedGroup.GroupNumber = group.GroupNumber
			break
		}
	}
	if selectedGroup.ID <= 0 {
		var nextGroupNumber int32
		if err := tx.WithContext(ctx).Raw(`
			SELECT COALESCE(MAX(group_number), 0) + 1
			FROM league_groups WHERE league_master_id = ? AND class_type = ?
		`, league.Id, int32(classType)).Scan(&nextGroupNumber).Error; err != nil {
			return nil, err
		}
		var groupID int64
		if err := tx.WithContext(ctx).Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&groupID).Error; err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO league_groups
				(id, league_master_id, season_key, class_type, group_number, capacity, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 100, ?, ?)
		`, groupID, league.Id, seasonKey, int32(classType), nextGroupNumber, now, now).Error; err != nil {
			return nil, err
		}
		selectedGroup.ID = groupID
		selectedGroup.GroupNumber = nextGroupNumber
	}

	if result.RowsAffected == 0 {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO league_states
				(user_id, league_master_id, league_season_master_id, season_key, class_type,
				 group_id, group_number, score, play_count, enrolled_at, updated_at, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, 1)
		`, accountID, league.Id, league.LeagueSeasonMasterId, seasonKey, int32(classType),
			selectedGroup.ID, selectedGroup.GroupNumber, now, now).Error; err != nil {
			return nil, err
		}
	} else {
		if err := tx.WithContext(ctx).Exec(`
			UPDATE league_states
			SET league_season_master_id = ?, season_key = ?, class_type = ?, group_id = ?,
			    group_number = ?, enrolled_at = CASE WHEN enrolled_at = 0 THEN ? ELSE enrolled_at END,
			    updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND league_master_id = ?
		`, league.LeagueSeasonMasterId, seasonKey, int32(classType), selectedGroup.ID,
			selectedGroup.GroupNumber, now, now, accountID, league.Id).Error; err != nil {
			return nil, err
		}
	}
	if basic.LastJoinedLeagueSeasonMasterID == nil || *basic.LastJoinedLeagueSeasonMasterID != league.LeagueSeasonMasterId {
		if err := tx.WithContext(ctx).Exec(`
			UPDATE league_user_basics
			SET last_joined_league_season_master_id = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ?
		`, league.LeagueSeasonMasterId, now, accountID).Error; err != nil {
			return nil, err
		}
	}
	return &gameplayLeagueEnrollment{
		AccountID: accountID, PublicUserID: publicUserID, ClassType: classType,
		BestClassType:   protocol.LeagueClassTypes(basic.BestClassType),
		StarEnrollCount: basic.StarEnrollCount, DaiStarEnrollCount: basic.DaiStarEnrollCount,
		LeagueMasterID: league.Id, SeasonMasterID: league.LeagueSeasonMasterId, SeasonKey: seasonKey,
		GroupID: selectedGroup.ID, GroupNumber: selectedGroup.GroupNumber,
	}, nil
}

func (s *GameplayModesService) findLeagueState(
	ctx context.Context,
	db *gorm.DB,
	accountID, leagueMasterID int64,
) (*gameplayLeagueState, error) {
	var state gameplayLeagueState
	result := db.WithContext(ctx).Raw(`
		SELECT s.user_id AS account_id, a.public_user_id,
		       COALESCE(b.current_class_type, ?) AS class_type,
		       s.league_master_id, s.season_key, s.group_id,
		       COALESCE(s.group_number, g.group_number) AS group_number,
		       s.score, s.play_count, s.best_score, s.participated_at,
		       s.state_json::text AS state_json, s.enrolled_at, s.updated_at
		FROM league_states s
		JOIN auth_accounts a ON a.id = s.user_id
		LEFT JOIN league_user_basics b ON b.user_id = s.user_id
		LEFT JOIN league_groups g ON g.id = s.group_id
		WHERE s.user_id = ? AND s.league_master_id = ?
	`, int32(protocol.LeagueClassTypes_Rookie), accountID, leagueMasterID).Scan(&state)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &state, nil
}

func (s *GameplayModesService) leagueRankForScore(
	ctx context.Context,
	tx *gorm.DB,
	leagueMasterID, groupID int64,
	score int64,
) (int32, error) {
	var count int64
	err := tx.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM league_states
		WHERE league_master_id = ? AND group_id = ?
		  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
		  AND COALESCE(best_score, score) > ?
	`, leagueMasterID, groupID, score).Scan(&count).Error
	return int32(count + 1), err
}

func (s *GameplayModesService) leagueParticipatedCount(
	ctx context.Context,
	tx *gorm.DB,
	leagueMasterID, groupID int64,
) (int32, error) {
	var count int64
	err := tx.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM league_states
		WHERE league_master_id = ? AND group_id = ?
		  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
	`, leagueMasterID, groupID).Scan(&count).Error
	return int32(count), err
}

func (s *GameplayModesService) leagueScoreAtPosition(
	ctx context.Context,
	tx *gorm.DB,
	leagueMasterID, groupID int64,
	position int32,
) (*int64, error) {
	if position <= 0 {
		return nil, nil
	}
	var score int64
	result := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(s.best_score, s.score) AS score
		FROM league_states s
		JOIN auth_accounts a ON a.id = s.user_id
		WHERE s.league_master_id = ? AND s.group_id = ?
		  AND (s.best_score IS NOT NULL OR s.play_count > 0 OR s.score > 0)
		ORDER BY COALESCE(s.best_score, s.score) DESC, s.participated_at, a.public_user_id
		OFFSET ? LIMIT 1
	`, leagueMasterID, groupID, position-1).Scan(&score)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		value := int64(0)
		return &value, nil
	}
	return &score, nil
}

func (s *GameplayModesService) calculateLeagueBorders(
	ctx context.Context,
	tx *gorm.DB,
	enrollment *gameplayLeagueEnrollment,
	class *protocol.LeagueClassMaster,
) (gameplayLeagueBorders, error) {
	var borders gameplayLeagueBorders
	switch {
	case class.UpUserAmount == nil:
		zeroRank := int32(0)
		zeroScore := int64(0)
		borders.UpRank = &zeroRank
		borders.UpScore = &zeroScore
	case *class.UpUserAmount <= 0:
		borders.UpRank = nil
		borders.UpScore = nil
	default:
		rank := *class.UpUserAmount
		score, err := s.leagueScoreAtPosition(ctx, tx, enrollment.LeagueMasterID, enrollment.GroupID, rank)
		if err != nil {
			return borders, err
		}
		borders.UpRank = &rank
		borders.UpScore = score
	}
	if class.KeepUserAmount == nil || *class.KeepUserAmount <= 0 {
		return borders, nil
	}
	up := int32(0)
	if class.UpUserAmount != nil && *class.UpUserAmount > 0 {
		up = *class.UpUserAmount
	}
	rank := up + *class.KeepUserAmount
	score, err := s.leagueScoreAtPosition(ctx, tx, enrollment.LeagueMasterID, enrollment.GroupID, rank)
	if err != nil {
		return borders, err
	}
	borders.KeepRank = &rank
	borders.KeepScore = score
	return borders, nil
}

func (s *GameplayModesService) advanceLeagueLifecycle(ctx context.Context) error {
	md := s.masterDB()
	values := gameplayLeagueMasters(md)
	if len(values) == 0 {
		return nil
	}
	nowTime := s.nowTime()
	now := nowTime.UnixMilli()
	candidates := make([]*protocol.LeagueMaster, 0)
	for _, value := range values {
		if !gameplayMasterJstInstant(value.CountingStartAt).After(nowTime) {
			candidates = append(candidates, value)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		left := gameplayMasterJstInstant(candidates[i].CountingStartAt)
		right := gameplayMasterJstInstant(candidates[j].CountingStartAt)
		if !left.Equal(right) {
			return left.Before(right)
		}
		return candidates[i].Id < candidates[j].Id
	})
	if len(candidates) == 0 {
		return nil
	}
	return s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		for _, league := range candidates {
			var needsRanking int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT COUNT(*) FROM league_states
				WHERE league_master_id = ? AND rank IS NULL
				  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
			`, league.Id).Scan(&needsRanking).Error; err != nil {
				return err
			}
			if needsRanking > 0 {
				var rows []struct {
					AccountID int64 `gorm:"column:user_id"`
					GroupID   int64 `gorm:"column:group_id"`
					Score     int64 `gorm:"column:score"`
				}
				if err := tx.WithContext(ctx).Raw(`
					SELECT user_id, group_id, COALESCE(best_score, score) AS score
					FROM league_states
					WHERE league_master_id = ?
					  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
					ORDER BY group_id, score DESC
				`, league.Id).Scan(&rows).Error; err != nil {
					return err
				}
				var previousGroup int64
				var previousScore int64
				rank := int32(0)
				position := 0
				for _, row := range rows {
					if row.GroupID != previousGroup {
						previousGroup = row.GroupID
						previousScore = row.Score
						rank = 1
						position = 0
					} else if row.Score != previousScore {
						previousScore = row.Score
						rank = int32(position + 1)
					}
					position++
					if err := tx.WithContext(ctx).Exec(`
						UPDATE league_states SET rank = ?
						WHERE user_id = ? AND league_master_id = ?
					`, rank, row.AccountID, league.Id).Error; err != nil {
						return err
					}
				}
			}
			if !gameplayMasterJstInstant(league.DisplayEndAt).After(nowTime) {
				if err := s.createLeagueHistories(ctx, tx, md, league, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *GameplayModesService) createLeagueHistories(
	ctx context.Context,
	tx *gorm.DB,
	md *protocol.MasterDatabase,
	league *protocol.LeagueMaster,
	now int64,
) error {
	var rows []struct {
		UserID        int64  `gorm:"column:user_id"`
		ClassType     int32  `gorm:"column:class_type"`
		Rank          *int32 `gorm:"column:rank"`
		IsPlayed      bool   `gorm:"column:is_played"`
		BestClassType int32  `gorm:"column:best_class_type"`
		CurrentClass  int32  `gorm:"column:current_class_type"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT s.user_id, s.class_type, s.rank,
		       (s.best_score IS NOT NULL OR s.play_count > 0 OR s.score > 0) AS is_played,
		       b.best_class_type, b.current_class_type
		FROM league_states s
		JOIN league_user_basics b ON b.user_id = s.user_id
		WHERE s.league_master_id = ?
		  AND NOT EXISTS (
		      SELECT 1 FROM league_history_states h
		      WHERE h.user_id = s.user_id AND h.league_master_id = s.league_master_id
		  )
		ORDER BY s.user_id
	`, league.Id).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		classType := protocol.LeagueClassTypes(row.ClassType)
		class, err := gameplayLeagueClassDefinition(md, league, classType)
		if err != nil {
			return err
		}
		change := gameplayLeagueClassChange(class, row.IsPlayed, row.Rank)
		targetClass := gameplayLeagueTargetClass(classType, change)
		firstTime := targetClass > protocol.LeagueClassTypes(row.BestClassType)
		globalRank, allClassRank := int32(0), int32(0)
		if row.IsPlayed {
			globalRank, err = s.readLeagueGlobalRank(ctx, tx, league.Id, row.UserID, &classType)
			if err != nil {
				return err
			}
			allClassRank, err = s.readLeagueGlobalRank(ctx, tx, league.Id, row.UserID, nil)
			if err != nil {
				return err
			}
		}
		var historyCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM league_history_states WHERE user_id = ?
		`, row.UserID).Scan(&historyCount).Error; err != nil {
			return err
		}
		groupRank := int32(0)
		if row.Rank != nil {
			groupRank = *row.Rank
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO league_history_states
				(user_id, league_master_id, league_season_master_id, class_type, history_count,
				 is_played, class_change_type, group_rank, global_rank, all_class_global_rank,
				 is_first_time_enrolled_class, finalized_at, updated_at, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		`, row.UserID, league.Id, league.LeagueSeasonMasterId, int32(classType), historyCount,
			row.IsPlayed, int32(change), groupRank, globalRank, allClassRank, firstTime, now, now).Error; err != nil {
			return err
		}
		if row.CurrentClass == row.ClassType {
			starCount := int32(0)
			daiStarCount := int32(0)
			if targetClass == protocol.LeagueClassTypes_Star {
				starCount = 1
			}
			if targetClass == protocol.LeagueClassTypes_DaiStar {
				daiStarCount = 1
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE league_user_basics
				SET current_class_type = ?, best_class_type = GREATEST(best_class_type, ?),
				    star_enroll_count = star_enroll_count + ?,
				    dai_star_enroll_count = dai_star_enroll_count + ?,
				    updated_at = ?, revision = revision + 1
				WHERE user_id = ?
			`, int32(targetClass), int32(targetClass), starCount, daiStarCount, now, row.UserID).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func gameplayLeagueClassChange(
	class *protocol.LeagueClassMaster,
	played bool,
	rank *int32,
) protocol.LeagueClassChangeTypes {
	if !played {
		if class.IsForceDownNotPlayingLeague {
			return protocol.LeagueClassChangeTypes_Down
		}
		return protocol.LeagueClassChangeTypes_Keep
	}
	if class.UpUserAmount == nil {
		return protocol.LeagueClassChangeTypes_Up
	}
	if *class.UpUserAmount > 0 && rank != nil && *rank > 0 && *rank <= *class.UpUserAmount {
		return protocol.LeagueClassChangeTypes_Up
	}
	if class.KeepUserAmount == nil {
		return protocol.LeagueClassChangeTypes_Keep
	}
	keepBorder := int32(0)
	if *class.UpUserAmount > 0 {
		keepBorder = *class.UpUserAmount
	}
	keepBorder += *class.KeepUserAmount
	if rank != nil && *rank > 0 && *rank <= keepBorder {
		return protocol.LeagueClassChangeTypes_Keep
	}
	return protocol.LeagueClassChangeTypes_Down
}

func gameplayLeagueTargetClass(
	current protocol.LeagueClassTypes,
	change protocol.LeagueClassChangeTypes,
) protocol.LeagueClassTypes {
	switch change {
	case protocol.LeagueClassChangeTypes_Up:
		if current < protocol.LeagueClassTypes_DaiStar {
			return current + 1
		}
	case protocol.LeagueClassChangeTypes_Down:
		if current > protocol.LeagueClassTypes_Rookie {
			return current - 1
		}
	}
	return current
}

func (s *GameplayModesService) readLeagueGlobalRank(
	ctx context.Context,
	tx *gorm.DB,
	leagueMasterID, accountID int64,
	classType *protocol.LeagueClassTypes,
) (int32, error) {
	var score *int64
	result := tx.WithContext(ctx).Raw(`
		SELECT COALESCE(best_score, score)
		FROM league_states WHERE league_master_id = ? AND user_id = ?
	`, leagueMasterID, accountID).Scan(&score)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected == 0 || score == nil {
		return 0, nil
	}
	query := `
		SELECT COUNT(*) FROM league_states
		WHERE league_master_id = ?
		  AND (best_score IS NOT NULL OR play_count > 0 OR score > 0)
		  AND COALESCE(best_score, score) > ?
	`
	args := []any{leagueMasterID, *score}
	if classType != nil {
		query += ` AND class_type = ?`
		args = append(args, int32(*classType))
	}
	var count int64
	if err := tx.WithContext(ctx).Raw(query, args...).Scan(&count).Error; err != nil {
		return 0, err
	}
	return int32(count + 1), nil
}

func (s *GameplayModesService) GetLeagueTopMenuInformation(
	ctx context.Context,
	accountID int64,
) (*protocol.LeagueTopMenuInformationResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if err := s.advanceLeagueLifecycle(ctx); err != nil {
		return nil, err
	}
	md := s.masterDB()
	nowTime := s.nowTime()
	league, fallback := gameplaySelectLeagueMaster(md, nowTime)
	if league == nil {
		return nil, gameplayError(http.StatusServiceUnavailable, "league_master_unavailable")
	}
	now := nowTime.UnixMilli()
	var result *protocol.LeagueTopMenuInformationResult
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		if !fallback {
			if _, err := s.ensureLeagueEnrollment(ctx, tx, accountID, league, now); err != nil {
				return err
			}
		}
		state, err := s.findLeagueState(ctx, tx, accountID, league.Id)
		if err != nil {
			return err
		}
		participated := state != nil && (state.PlayCount > 0 || state.Score > 0)
		groupRanking := int32(0)
		var groupLowest *int32
		zeroRank := int32(0)
		zeroScore := int64(0)
		borders := gameplayLeagueBorders{UpScore: &zeroScore, UpRank: &zeroRank}
		if state != nil && state.GroupID != nil && *state.GroupID > 0 {
			enrollment := &gameplayLeagueEnrollment{
				AccountID: state.AccountID, PublicUserID: state.PublicUserID,
				ClassType: state.ClassType, LeagueMasterID: league.Id,
				SeasonMasterID: league.LeagueSeasonMasterId, SeasonKey: state.SeasonKey,
				GroupID: *state.GroupID, BestScore: state.BestScore,
				ParticipatedAt: state.ParticipatedAt, Score: state.Score, PlayCount: state.PlayCount,
			}
			class, err := gameplayLeagueClassDefinition(md, league, state.ClassType)
			if err != nil {
				return err
			}
			if participated {
				score := state.Score
				if state.BestScore != nil {
					score = *state.BestScore
				}
				groupRanking, err = s.leagueRankForScore(ctx, tx, league.Id, *state.GroupID, score)
				if err != nil {
					return err
				}
			}
			count, err := s.leagueParticipatedCount(ctx, tx, league.Id, *state.GroupID)
			if err != nil {
				return err
			}
			groupLowest = &count
			borders, err = s.calculateLeagueBorders(ctx, tx, enrollment, class)
			if err != nil {
				return err
			}
		}
		var groupNumber *int32
		if state != nil {
			groupNumber = state.GroupNumber
		}
		result = &protocol.LeagueTopMenuInformationResult{
			DisplayStartAt:         gameplayMasterJstInstant(league.DisplayStartAt),
			CountingStartAt:        gameplayMasterJstInstant(league.CountingStartAt),
			DisplayEndAt:           gameplayMasterJstInstant(league.DisplayEndAt),
			MusicMasterId:          league.MusicMasterId,
			LeagueGroupRanking:     groupRanking,
			UpClassBorderScore:     borders.UpScore,
			UpClassBorderRanking:   borders.UpRank,
			KeepClassBorderScore:   borders.KeepScore,
			KeepClassBorderRanking: borders.KeepRank,
			GroupLowestRank:        groupLowest,
			IsParticipated:         participated,
			EnrolledGroupNumber:    groupNumber,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func gameplayLeagueInt64PtrLess(left, right *int64) bool {
	if left == nil {
		return right != nil
	}
	if right == nil {
		return false
	}
	return *left < *right
}

func gameplayRankLeagueRows(
	rows []gameplayLeagueRankingRow,
	includeNonParticipants bool,
) []gameplayLeagueRankingMember {
	participants := make([]gameplayLeagueRankingRow, 0, len(rows))
	for _, row := range rows {
		if row.Participated {
			participants = append(participants, row)
		}
	}
	sort.SliceStable(participants, func(i, j int) bool {
		left, right := participants[i], participants[j]
		if left.BestScore != right.BestScore {
			return left.BestScore > right.BestScore
		}
		if left.ParticipatedAt == nil || right.ParticipatedAt == nil {
			if left.ParticipatedAt == nil && right.ParticipatedAt != nil {
				return true
			}
			if left.ParticipatedAt != nil && right.ParticipatedAt == nil {
				return false
			}
		} else if *left.ParticipatedAt != *right.ParticipatedAt {
			return *left.ParticipatedAt < *right.ParticipatedAt
		}
		if left.UpdatedAt != right.UpdatedAt {
			return left.UpdatedAt < right.UpdatedAt
		}
		return left.PublicUserID < right.PublicUserID
	})
	ranks := make(map[int64]int32, len(participants))
	previousScore := int64(0)
	rank := int32(0)
	for index, row := range participants {
		if index == 0 || row.BestScore != previousScore {
			rank = int32(index + 1)
			previousScore = row.BestScore
		}
		ranks[row.AccountID] = rank
	}

	ordered := make([]gameplayLeagueRankingRow, 0, len(rows))
	if includeNonParticipants {
		ordered = append(ordered, rows...)
		sort.SliceStable(ordered, func(i, j int) bool {
			left, right := ordered[i], ordered[j]
			if left.Participated != right.Participated {
				return left.Participated
			}
			leftRank, rightRank := ranks[left.AccountID], ranks[right.AccountID]
			if leftRank != rightRank {
				return leftRank < rightRank
			}
			if gameplayLeagueInt64PtrLess(left.ParticipatedAt, right.ParticipatedAt) {
				return true
			}
			if gameplayLeagueInt64PtrLess(right.ParticipatedAt, left.ParticipatedAt) {
				return false
			}
			if left.EnrolledAt != right.EnrolledAt {
				return left.EnrolledAt < right.EnrolledAt
			}
			return left.PublicUserID < right.PublicUserID
		})
	} else {
		ordered = append(ordered, participants...)
		sort.SliceStable(ordered, func(i, j int) bool {
			left, right := ordered[i], ordered[j]
			leftRank, rightRank := ranks[left.AccountID], ranks[right.AccountID]
			if leftRank != rightRank {
				return leftRank < rightRank
			}
			if left.UpdatedAt != right.UpdatedAt {
				return left.UpdatedAt < right.UpdatedAt
			}
			return left.PublicUserID < right.PublicUserID
		})
	}
	out := make([]gameplayLeagueRankingMember, 0, len(ordered))
	for _, row := range ordered {
		member := gameplayLeagueRankingMember{gameplayLeagueRankingRow: row}
		if value, ok := ranks[row.AccountID]; ok && value > 0 {
			copyValue := value
			member.Rank = &copyValue
		}
		out = append(out, member)
	}
	return out
}

func gameplayDecodeLeagueSnapshot(raw *string) *gameplayLeagueSnapshot {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var snapshot gameplayLeagueSnapshot
	if err := json.Unmarshal([]byte(*raw), &snapshot); err != nil {
		return nil
	}
	if snapshot.Version != 1 && snapshot.Version != 2 || len(snapshot.Slots) != 5 {
		return nil
	}
	positions := make(map[int32]bool, 5)
	for _, slot := range snapshot.Slots {
		if slot == nil || slot.SlotPosition < 1 || slot.SlotPosition > 5 {
			return nil
		}
		positions[slot.SlotPosition] = true
	}
	if len(positions) != 5 {
		return nil
	}
	return &snapshot
}

func gameplayValidCharacterRarity(value protocol.CharacterRarities) bool {
	return value >= protocol.CharacterRarities_Rare1 && value <= protocol.CharacterRarities_Rare4
}

func gameplayValidAttribute(value protocol.Attributes) bool {
	return value >= protocol.Attributes_Cute && value <= protocol.Attributes_Cheerful
}

func gameplayValidPossessionRarity(value protocol.PossessionRarities) bool {
	return value >= protocol.PossessionRarities_R && value <= protocol.PossessionRarities_SSR
}

func (s *GameplayModesService) buildLeagueFallbackSnapshot(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) *gameplayLeagueSnapshot {
	var rows []struct {
		Position                int32  `gorm:"column:position"`
		CharacterMasterID       int64  `gorm:"column:character_master_id"`
		CharacterLevel          int32  `gorm:"column:character_level"`
		CharacterTalentStage    int32  `gorm:"column:character_talent_stage"`
		CharacterAwakeningPhase int32  `gorm:"column:character_awakening_phase"`
		DisplayAwakeningStatus  bool   `gorm:"column:display_awakening_status"`
		PosterMasterID          *int64 `gorm:"column:poster_master_id"`
		PosterLevel             *int32 `gorm:"column:poster_level"`
		AccessoryMasterID       *int64 `gorm:"column:accessory_master_id"`
		AccessoryLevel          *int32 `gorm:"column:accessory_level"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT ps.position, COALESCE(c.character_master_id, 0) AS character_master_id,
		       COALESCE(c.level, 0) AS character_level,
		       COALESCE(c.talent_stage, 0) AS character_talent_stage,
		       COALESCE(c.awakening_level, 0) AS character_awakening_phase,
		       COALESCE(c.display_awakening_status, false) AS display_awakening_status,
		       pi.poster_master_id, pi.level AS poster_level,
		       ai.accessory_master_id, ai.level AS accessory_level
		FROM party_slots ps
		JOIN parties p ON p.id = ps.party_id
		LEFT JOIN character_instances c ON c.id = ps.character_instance_id
		LEFT JOIN poster_instances pi ON pi.id = ps.poster_instance_id
		LEFT JOIN accessory_instances ai ON ai.id = ps.accessory_instance_id
		WHERE p.user_id = ? AND p.party_type = 0 AND p.is_active
		ORDER BY ps.position
	`, accountID).Scan(&rows).Error; err != nil {
		return nil
	}
	if len(rows) != 5 {
		return nil
	}
	md := s.masterDB()
	slots := make([]*protocol.LeaguePartySlotResult, 0, 5)
	actingAbility := int32(0)
	for index, row := range rows {
		if row.Position != int32(index+1) {
			return nil
		}
		attribute := protocol.Attributes_Cute
		rarity := protocol.CharacterRarities_Rare1
		var posterRarity *protocol.PossessionRarities
		if row.PosterMasterID != nil && *row.PosterMasterID > 0 && md != nil && md.PosterMaster != nil {
			if poster, ok := md.PosterMaster.Find(*row.PosterMasterID); ok &&
				gameplayValidPossessionRarity(poster.Rarity) {
				value := poster.Rarity
				posterRarity = &value
			}
		}
		var accessoryRarity *protocol.PossessionRarities
		if row.AccessoryMasterID != nil && *row.AccessoryMasterID > 0 && md != nil && md.AccessoryMaster != nil {
			if accessory, ok := md.AccessoryMaster.Find(*row.AccessoryMasterID); ok &&
				gameplayValidPossessionRarity(accessory.Rarity) {
				value := accessory.Rarity
				accessoryRarity = &value
			}
		}
		value := int32(1000 + max(int32(1), row.CharacterLevel)*10)
		var posterBreakthrough *int32
		if row.PosterLevel != nil {
			zero := int32(0)
			posterBreakthrough = &zero
		}
		slots = append(slots, &protocol.LeaguePartySlotResult{
			SlotPosition:                    row.Position,
			Position:                        row.Position,
			CharacterMasterId:               row.CharacterMasterID,
			Attribute:                       attribute,
			CharacterRarity:                 rarity,
			CharacterLevel:                  row.CharacterLevel,
			PosterMasterId:                  row.PosterMasterID,
			PosterRarity:                    posterRarity,
			PosterLevel:                     row.PosterLevel,
			PosterBreakthroughPhase:         posterBreakthrough,
			AccessoryMasterId:               row.AccessoryMasterID,
			AccessoryRarity:                 accessoryRarity,
			AccessoryLevel:                  row.AccessoryLevel,
			CurrentStatus:                   &protocol.SharedStatus{Vocal: value, Expression: value, Concentration: value},
			CharacterTalentStage:            row.CharacterTalentStage,
			CharacterAwakeningPhase:         row.CharacterAwakeningPhase,
			CharacterDisplayAwakeningStatus: row.DisplayAwakeningStatus,
		})
		actingAbility += value * 3
	}
	return &gameplayLeagueSnapshot{
		Version:        1,
		Difficulty:     protocol.MusicDifficulties_None,
		ActingAbility:  actingAbility,
		LeaderPosition: 1,
		Slots:          slots,
	}
}

func (s *GameplayModesService) buildLeagueRankingResults(
	ctx context.Context,
	tx *gorm.DB,
	members []gameplayLeagueRankingMember,
	allowFallback bool,
) ([]*protocol.LeaguePartyAndRankingResult, error) {
	out := make([]*protocol.LeaguePartyAndRankingResult, 0, len(members))
	for _, member := range members {
		snapshot := gameplayDecodeLeagueSnapshot(member.StateJSON)
		if allowFallback && member.Rank != nil && snapshot == nil {
			snapshot = s.buildLeagueFallbackSnapshot(ctx, tx, member.AccountID)
		}
		result := &protocol.LeaguePartyAndRankingResult{
			Rank:           member.Rank,
			UserId:         strconv.FormatInt(member.PublicUserID, 10),
			BestScore:      member.BestScore,
			LeagueMasterId: member.LeagueMasterID,
			ClassType:      protocol.LeagueClassTypes(member.ClassType),
			UserName:       member.UserName,
			Slots:          []*protocol.LeaguePartySlotResult{},
			Difficulty:     protocol.MusicDifficulties_None,
		}
		if snapshot != nil {
			result.ActingAbility = snapshot.ActingAbility
			result.Slots = snapshot.Slots
			result.Difficulty = snapshot.Difficulty
		}
		out = append(out, result)
	}
	return out, nil
}

func (s *GameplayModesService) GetLeagueGlobalRanking(
	ctx context.Context,
	leagueMasterID int64,
) ([]*protocol.LeaguePartyAndRankingResult, error) {
	if _, err := gameplayFindLeagueMaster(s.masterDB(), leagueMasterID); err != nil {
		return nil, err
	}
	var rows []gameplayLeagueRankingRow
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT s.user_id AS account_id, a.public_user_id, s.league_master_id, s.class_type,
		       p.display_name AS user_name, COALESCE(s.best_score, s.score) AS best_score,
		       true AS participated, s.participated_at, s.enrolled_at, s.updated_at,
		       s.state_json::text AS state_json
		FROM league_states s
		JOIN auth_accounts a ON a.id = s.user_id
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.league_master_id = ?
		  AND (s.best_score IS NOT NULL OR s.play_count > 0 OR s.score > 0)
	`, leagueMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	members := gameplayRankLeagueRows(rows, false)
	return s.buildLeagueRankingResults(ctx, s.c.DB, members, false)
}

func (s *GameplayModesService) GetLeagueGroupRanking(
	ctx context.Context,
	leagueMasterID, leagueGroupID int64,
) ([]*protocol.LeaguePartyAndRankingResult, error) {
	if _, err := gameplayFindLeagueMaster(s.masterDB(), leagueMasterID); err != nil {
		return nil, err
	}
	var groupCount int64
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM league_groups WHERE id = ? AND league_master_id = ?
	`, leagueGroupID, leagueMasterID).Scan(&groupCount).Error; err != nil {
		return nil, err
	}
	if groupCount == 0 {
		return nil, gameplayError(http.StatusNotFound, "league_group_not_found")
	}
	var rows []gameplayLeagueRankingRow
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT s.user_id AS account_id, a.public_user_id, s.league_master_id, s.class_type,
		       p.display_name AS user_name, COALESCE(s.best_score, s.score) AS best_score,
		       (s.best_score IS NOT NULL OR s.play_count > 0 OR s.score > 0) AS participated,
		       s.participated_at, s.enrolled_at, s.updated_at,
		       s.state_json::text AS state_json
		FROM league_states s
		JOIN auth_accounts a ON a.id = s.user_id
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.league_master_id = ? AND s.group_id = ?
	`, leagueMasterID, leagueGroupID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	members := gameplayRankLeagueRows(rows, true)
	return s.buildLeagueRankingResults(ctx, s.c.DB, members, true)
}

func gameplayLeaguePackageRewards(
	md *protocol.MasterDatabase,
	packageID *int64,
) []gameplayReward {
	if md == nil || md.LeagueRewardPackageMaster == nil || packageID == nil || *packageID <= 0 {
		return []gameplayReward{}
	}
	pkg, ok := md.LeagueRewardPackageMaster.Find(*packageID)
	if !ok {
		return []gameplayReward{}
	}
	out := make([]gameplayReward, 0, len(pkg.Rewards))
	for _, reward := range pkg.Rewards {
		if reward == nil || reward.ThingQuantity <= 0 || reward.ThingId < 0 ||
			reward.ThingType <= 0 {
			continue
		}
		out = append(out, gameplayReward{
			Type: reward.ThingType, MasterID: reward.ThingId, Quantity: reward.ThingQuantity,
		})
	}
	return out
}

func gameplayLeaguePlayRewards(
	md *protocol.MasterDatabase,
	packageID int64,
) []gameplayReward {
	if md == nil || md.LeaguePlayRewardPackageMaster == nil || packageID <= 0 {
		return []gameplayReward{}
	}
	pkg, ok := md.LeaguePlayRewardPackageMaster.Find(packageID)
	if !ok {
		return []gameplayReward{}
	}
	out := make([]gameplayReward, 0, len(pkg.Rewards))
	for _, reward := range pkg.Rewards {
		if reward == nil || reward.ThingQuantity <= 0 || reward.ThingId < 0 ||
			reward.ThingType <= 0 {
			continue
		}
		out = append(out, gameplayReward{
			Type: reward.ThingType, MasterID: reward.ThingId, Quantity: reward.ThingQuantity,
		})
	}
	return out
}

func gameplayLeagueGroupRewards(
	md *protocol.MasterDatabase,
	classType protocol.LeagueClassTypes,
	rank int32,
) []gameplayReward {
	if md == nil || md.LeagueGroupRankingRewardPackageMaster == nil || rank <= 0 {
		return []gameplayReward{}
	}
	var selected *protocol.LeagueGroupRankingRewardPackageMaster
	for _, pkg := range md.LeagueGroupRankingRewardPackageMaster.All() {
		if pkg.ClassType != classType || pkg.MinRank <= 0 || pkg.MaxRank <= 0 ||
			rank < pkg.MinRank || rank > pkg.MaxRank {
			continue
		}
		copyPackage := pkg
		selected = &copyPackage
		break
	}
	if selected == nil {
		return []gameplayReward{}
	}
	out := make([]gameplayReward, 0, len(selected.Rewards))
	for _, reward := range selected.Rewards {
		if reward == nil || reward.ThingQuantity <= 0 || reward.ThingId < 0 ||
			reward.ThingType <= 0 {
			continue
		}
		out = append(out, gameplayReward{
			Type: reward.ThingType, MasterID: reward.ThingId, Quantity: reward.ThingQuantity,
		})
	}
	return out
}

func gameplayLeagueAllClassRewards(
	md *protocol.MasterDatabase,
	leagueMasterID int64,
	rank int32,
) []gameplayReward {
	if md == nil || md.LeagueAllClassGlobalRankingRewardThingMaster == nil || rank <= 0 {
		return []gameplayReward{}
	}
	bands := make([]*protocol.LeagueAllClassGlobalRankingRewardThingMaster, 0)
	for _, row := range md.LeagueAllClassGlobalRankingRewardThingMaster.All() {
		if row.LeagueMasterId == leagueMasterID {
			copyRow := row
			bands = append(bands, &copyRow)
		}
	}
	if len(bands) == 0 {
		return []gameplayReward{}
	}
	sort.Slice(bands, func(i, j int) bool { return bands[i].Id < bands[j].Id })
	bandIndex := 6
	switch {
	case rank == 1:
		bandIndex = 0
	case rank == 2:
		bandIndex = 1
	case rank == 3:
		bandIndex = 2
	case rank <= 10:
		bandIndex = 3
	case rank <= 100:
		bandIndex = 4
	case rank <= 1000:
		bandIndex = 5
	}
	if bandIndex >= len(bands) {
		bandIndex = len(bands) - 1
	}
	for _, reward := range bands[bandIndex].Rewards {
		if reward == nil || reward.ThingId <= 0 || reward.ThingQuantity <= 0 ||
			reward.ThingType <= 0 {
			continue
		}
		return []gameplayReward{{
			Type: reward.ThingType, MasterID: reward.ThingId, Quantity: reward.ThingQuantity,
		}}
	}
	return []gameplayReward{}
}

func (s *GameplayModesService) createLeagueRewardInbox(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	rewards []gameplayReward,
	description string,
	now int64,
	expiresAfterDays *int,
) ([]protocol.IDataObjectUnion, error) {
	updates := make([]protocol.IDataObjectUnion, 0, len(rewards))
	var expiresAt *int64
	receiveLimitAt := time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC)
	if expiresAfterDays != nil {
		value := time.UnixMilli(now).UTC().Add(time.Duration(*expiresAfterDays) * 24 * time.Hour).UnixMilli()
		expiresAt = &value
		receiveLimitAt = time.UnixMilli(value).UTC()
	}
	for _, reward := range rewards {
		if reward.Quantity <= 0 || reward.Type <= 0 {
			continue
		}
		var messageID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO mail_messages
				(message_type, title, body, sender_name, starts_at, expires_at, created_at, metadata_json)
			VALUES (1, '', ?, 'league', ?, ?, ?, '{"source":"league"}'::jsonb)
			RETURNING id
		`, description, now, expiresAt, now).Scan(&messageID).Error; err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO mail_attachments
				(message_id, resource_type, resource_master_id, quantity, metadata_json)
			VALUES (?, ?, ?, ?, '{"source":"league"}'::jsonb)
		`, messageID, int32(reward.Type), reward.MasterID, reward.Quantity).Error; err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO mail_recipients
				(message_id, user_id, delivered_at, protocol_object_id)
			VALUES (?, ?, ?, ?)
		`, messageID, accountID, now, messageID).Error; err != nil {
			return nil, err
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Inbox{
			Id:             messageID,
			ThingType:      reward.Type,
			ThingId:        reward.MasterID,
			ThingQuantity:  reward.Quantity,
			IsTimeLimited:  expiresAt != nil,
			HasReceived:    false,
			Title:          "",
			Description:    description,
			SentAt:         time.UnixMilli(now).UTC(),
			ReceivedAt:     nil,
			ReceiveLimitAt: receiveLimitAt,
		}})
	}
	return updates, nil
}

func (s *GameplayModesService) ReceiveLeagueRewards(
	ctx context.Context,
	accountID int64,
) (*protocol.LeagueReceiveResults, []protocol.IDataObjectUnion, error) {
	if accountID <= 0 {
		return nil, nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if err := s.advanceLeagueLifecycle(ctx); err != nil {
		return nil, nil, err
	}
	result := EmptyLeagueReceiveResults()
	updates := make([]protocol.IDataObjectUnion, 0)
	md := s.masterDB()
	now := s.nowMs()
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var histories []struct {
			LeagueMasterID     int64 `gorm:"column:league_master_id"`
			ClassType          int32 `gorm:"column:class_type"`
			HistoryCount       int32 `gorm:"column:history_count"`
			IsPlayed           bool  `gorm:"column:is_played"`
			ClassChangeType    int32 `gorm:"column:class_change_type"`
			GroupRank          int32 `gorm:"column:group_rank"`
			GlobalRank         int32 `gorm:"column:global_rank"`
			AllClassGlobalRank int32 `gorm:"column:all_class_global_rank"`
			IsFirstTime        bool  `gorm:"column:is_first_time_enrolled_class"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT league_master_id, class_type, history_count, is_played, class_change_type,
			       group_rank, global_rank, all_class_global_rank, is_first_time_enrolled_class
			FROM league_history_states
			WHERE user_id = ? AND reward_received_at IS NULL
			ORDER BY league_master_id DESC
		`, accountID).Scan(&histories).Error; err != nil {
			return err
		}
		if len(histories) == 0 {
			return nil
		}
		thirtyDays := 30
		for _, history := range histories {
			league, err := gameplayFindLeagueMaster(md, history.LeagueMasterID)
			if err != nil {
				return err
			}
			oldClass := protocol.LeagueClassTypes(history.ClassType)
			class, err := gameplayLeagueClassDefinition(md, league, oldClass)
			if err != nil {
				return err
			}
			change := protocol.LeagueClassChangeTypes(history.ClassChangeType)
			var packageID *int64
			switch change {
			case protocol.LeagueClassChangeTypes_Up:
				packageID = class.UpRewardPackageMasterId
			case protocol.LeagueClassChangeTypes_Keep:
				packageID = class.KeepRewardPackageMasterId
			case protocol.LeagueClassChangeTypes_Down:
				packageID = class.DownRewardPackageMasterId
			}
			classRewards := gameplayLeaguePackageRewards(md, packageID)
			targetClass := gameplayLeagueTargetClass(oldClass, change)
			firstRewards := []gameplayReward{}
			if history.IsFirstTime {
				targetDefinition, err := gameplayLeagueClassDefinition(md, league, targetClass)
				if err != nil {
					return err
				}
				firstRewards = gameplayLeaguePackageRewards(md, targetDefinition.FirstAchieveRewardPackageMasterId)
			}
			groupRewards := gameplayLeagueGroupRewards(md, oldClass, history.GroupRank)
			allClassRewards := gameplayLeagueAllClassRewards(md, history.LeagueMasterID, history.AllClassGlobalRank)
			classUpdates, err := s.createLeagueRewardInbox(
				ctx, tx, accountID, append(classRewards, firstRewards...),
				"演劇リーグのクラス報酬です", now, &thirtyDays,
			)
			if err != nil {
				return err
			}
			groupUpdates, err := s.createLeagueRewardInbox(
				ctx, tx, accountID, groupRewards,
				"演劇リーグのランキング報酬です", now, &thirtyDays,
			)
			if err != nil {
				return err
			}
			allUpdates, err := s.createLeagueRewardInbox(
				ctx, tx, accountID, allClassRewards,
				fmt.Sprintf("第%d回演劇リーグの全体ランキング報酬です（%d位）",
					history.LeagueMasterID, history.AllClassGlobalRank),
				now, nil,
			)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE league_history_states
				SET reward_received_at = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND league_master_id = ? AND reward_received_at IS NULL
			`, now, now, accountID, history.LeagueMasterID).Error; err != nil {
				return err
			}
			updates = append(updates, classUpdates...)
			updates = append(updates, groupUpdates...)
			updates = append(updates, allUpdates...)
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.LeagueHistory{
				LeagueMasterId:     history.LeagueMasterID,
				ClassType:          oldClass,
				HistoryCount:       history.HistoryCount,
				IsSendedReward:     true,
				IsPlayed:           history.IsPlayed,
				ClassChangeType:    change,
				GroupRank:          history.GroupRank,
				GlobalRank:         history.GlobalRank,
				AllClassGlobalRank: history.AllClassGlobalRank,
			}})
			result.ClassRewardReceivedThings = append(
				result.ClassRewardReceivedThings, gameplayReceivedThings(classRewards)...,
			)
			result.FirstAchieveReceivedThings = append(
				result.FirstAchieveReceivedThings, gameplayReceivedThings(firstRewards)...,
			)
			result.GroupRankReceivedThings = append(
				result.GroupRankReceivedThings, gameplayReceivedThings(groupRewards)...,
			)
			result.AllClassGlobalRankReceivedThings = append(
				result.AllClassGlobalRankReceivedThings, gameplayReceivedThings(allClassRewards)...,
			)
			if change != protocol.LeagueClassChangeTypes_None {
				result.ClassRewardType = change
			}
			result.IsFirstTimeEnrolledClass = result.IsFirstTimeEnrolledClass || history.IsFirstTime
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return result, updates, nil
}

// ---------------------------------------------------------------------------
// TripleCast
// ---------------------------------------------------------------------------

type gameplayTripleCastPhase int

const (
	gameplayTripleCastUpcoming gameplayTripleCastPhase = iota
	gameplayTripleCastPlayable
	gameplayTripleCastCounting
	gameplayTripleCastClosed
)

type gameplayTripleCastSchedule struct {
	MasterID                 int64
	SeasonMasterID           *int64
	DisplayStartAt           time.Time
	CountingStartAt          time.Time
	DisplayEndAt             time.Time
	MusicMasterID            int64
	LeagueClassGroupMasterID *int64
	Phase                    gameplayTripleCastPhase
	Selection                string
}

type gameplayTripleCastEnrollment struct {
	Schedule           *gameplayTripleCastSchedule
	Basic              *protocol.TripleCastBasic
	GroupMember        *protocol.TripleCastGroupMember
	InternalGroupID    int64
	GroupNumber        int32
	Parties            []*protocol.TripleCastParty
	PartySlots         []*protocol.TripleCastPartySlot
	BasicCreated       bool
	BasicChanged       bool
	GroupMemberCreated bool
	PartyStateCreated  bool
}

type gameplayTripleCastRankingRow struct {
	AccountID          int64  `gorm:"column:account_id"`
	PublicUserID       int64  `gorm:"column:public_user_id"`
	TripleCastMasterID int64  `gorm:"column:triple_cast_master_id"`
	TripleCastGroupID  int64  `gorm:"column:triple_cast_group_id"`
	DisplayName        string `gorm:"column:display_name"`
	ClassType          int32  `gorm:"column:class_type"`
	BestScore          *int64 `gorm:"column:best_score"`
	EnrolledAt         int64  `gorm:"column:enrolled_at"`
	UpdatedAt          int64  `gorm:"column:updated_at"`
}

type gameplayTripleCastRankingMember struct {
	gameplayTripleCastRankingRow
	GroupRank *int32
}

type gameplayTripleCastBorders struct {
	UpScore   *int64
	UpRank    *int32
	KeepScore *int64
	KeepRank  *int32
}

func gameplayTripleCastCaptureFallback() *gameplayTripleCastSchedule {
	seasonID := int64(2)
	return &gameplayTripleCastSchedule{
		MasterID:        3029,
		SeasonMasterID:  &seasonID,
		DisplayStartAt:  time.Date(2026, 5, 15, 5, 0, 0, 0, time.UTC),
		CountingStartAt: time.Date(2026, 5, 28, 0, 0, 0, 0, time.UTC),
		DisplayEndAt:    time.Date(2026, 6, 1, 5, 0, 0, 0, time.UTC),
		MusicMasterID:   10030,
		Phase:           gameplayTripleCastClosed,
		Selection:       "capture_fallback",
	}
}

func gameplayTripleCastScheduleFromMaster(
	value protocol.TripleCastMaster,
	now time.Time,
) *gameplayTripleCastSchedule {
	if value.Id <= 0 || value.MusicMasterId <= 0 || value.DisplayStartAt.IsZero() ||
		value.CountingStartAt.IsZero() || value.DisplayEndAt.IsZero() {
		return nil
	}
	displayStart := gameplayMasterJstInstant(value.DisplayStartAt)
	countingStart := gameplayMasterJstInstant(value.CountingStartAt)
	displayEnd := gameplayMasterJstInstant(value.DisplayEndAt)
	if !displayStart.Before(countingStart) || countingStart.After(displayEnd) {
		return nil
	}
	phase := gameplayTripleCastClosed
	selection := "past"
	switch {
	case now.Before(displayStart):
		phase = gameplayTripleCastUpcoming
		selection = "upcoming"
	case now.Before(countingStart):
		phase = gameplayTripleCastPlayable
		selection = "playable"
	case now.Before(displayEnd):
		phase = gameplayTripleCastCounting
		selection = "counting"
	}
	var seasonID *int64
	if value.TripleCastSeasonMasterId > 0 {
		copyValue := value.TripleCastSeasonMasterId
		seasonID = &copyValue
	}
	var classGroupID *int64
	if value.LeagueClassGroupMasterId > 0 {
		copyValue := value.LeagueClassGroupMasterId
		classGroupID = &copyValue
	}
	return &gameplayTripleCastSchedule{
		MasterID:                 value.Id,
		SeasonMasterID:           seasonID,
		DisplayStartAt:           displayStart,
		CountingStartAt:          countingStart,
		DisplayEndAt:             displayEnd,
		MusicMasterID:            value.MusicMasterId,
		LeagueClassGroupMasterID: classGroupID,
		Phase:                    phase,
		Selection:                selection,
	}
}

func (s *GameplayModesService) gameplayTripleCastSchedules() []*gameplayTripleCastSchedule {
	md := s.masterDB()
	if md == nil || md.TripleCastMaster == nil {
		return []*gameplayTripleCastSchedule{}
	}
	now := s.nowTime()
	out := make([]*gameplayTripleCastSchedule, 0)
	for _, value := range md.TripleCastMaster.All() {
		if schedule := gameplayTripleCastScheduleFromMaster(value, now); schedule != nil {
			out = append(out, schedule)
		}
	}
	return out
}

func (s *GameplayModesService) selectTripleCastSchedule() *gameplayTripleCastSchedule {
	candidates := s.gameplayTripleCastSchedules()
	if len(candidates) == 0 {
		return gameplayTripleCastCaptureFallback()
	}
	now := s.nowTime()
	var current *gameplayTripleCastSchedule
	for _, candidate := range candidates {
		if now.Before(candidate.DisplayStartAt) || !now.Before(candidate.DisplayEndAt) {
			continue
		}
		if current == nil || candidate.DisplayStartAt.After(current.DisplayStartAt) ||
			(candidate.DisplayStartAt.Equal(current.DisplayStartAt) && candidate.MasterID > current.MasterID) {
			current = candidate
		}
	}
	if current != nil {
		return current
	}
	var upcoming *gameplayTripleCastSchedule
	for _, candidate := range candidates {
		if !candidate.DisplayStartAt.After(now) {
			continue
		}
		if upcoming == nil || candidate.DisplayStartAt.Before(upcoming.DisplayStartAt) ||
			(candidate.DisplayStartAt.Equal(upcoming.DisplayStartAt) && candidate.MasterID < upcoming.MasterID) {
			upcoming = candidate
		}
	}
	if upcoming != nil {
		return upcoming
	}
	var past *gameplayTripleCastSchedule
	for _, candidate := range candidates {
		if candidate.DisplayEndAt.After(now) {
			continue
		}
		if past == nil || candidate.DisplayEndAt.After(past.DisplayEndAt) ||
			(candidate.DisplayEndAt.Equal(past.DisplayEndAt) && candidate.MasterID > past.MasterID) {
			past = candidate
		}
	}
	if past != nil {
		return past
	}
	return gameplayTripleCastCaptureFallback()
}

func (s *GameplayModesService) findTripleCastSchedule(masterID int64) *gameplayTripleCastSchedule {
	if masterID <= 0 {
		return nil
	}
	md := s.masterDB()
	if md == nil || md.TripleCastMaster == nil {
		return nil
	}
	value, ok := md.TripleCastMaster.Find(masterID)
	if !ok {
		return nil
	}
	return gameplayTripleCastScheduleFromMaster(value, s.nowTime())
}

func (s *GameplayModesService) allocateProtocolID(tx *gorm.DB) (int64, error) {
	var id int64
	err := tx.Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&id).Error
	return id, err
}

func (s *GameplayModesService) ensureTripleCastEnrollment(
	ctx context.Context,
	accountID int64,
) (*gameplayTripleCastEnrollment, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	schedule := s.selectTripleCastSchedule()
	now := s.nowMs()
	var state *gameplayTripleCastEnrollment
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var basic struct {
			ProtocolObjectID                   int64  `gorm:"column:protocol_object_id"`
			StarEnrollCount                    int32  `gorm:"column:star_enroll_count"`
			DaiStarEnrollCount                 int32  `gorm:"column:dai_star_enroll_count"`
			CurrentClassType                   int32  `gorm:"column:current_class_type"`
			BestClassType                      int32  `gorm:"column:best_class_type"`
			LastJoinedTripleCastSeasonMasterID *int64 `gorm:"column:last_joined_triple_cast_season_master_id"`
			PartyOrder1                        *int32 `gorm:"column:party_order_1"`
			PartyOrder2                        *int32 `gorm:"column:party_order_2"`
			PartyOrder3                        *int32 `gorm:"column:party_order_3"`
		}
		result := tx.WithContext(ctx).Raw(`
			SELECT protocol_object_id, star_enroll_count, dai_star_enroll_count,
			       current_class_type, best_class_type, last_joined_triple_cast_season_master_id,
			       party_order_1, party_order_2, party_order_3
			FROM triple_cast_user_basics WHERE user_id = ?
		`, accountID).Scan(&basic)
		if result.Error != nil {
			return result.Error
		}
		basicCreated := result.RowsAffected == 0
		basicChanged := false
		if basicCreated {
			protocolID, err := s.allocateProtocolID(tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_user_basics
					(user_id, protocol_object_id, star_enroll_count, dai_star_enroll_count,
					 current_class_type, best_class_type, last_joined_triple_cast_season_master_id,
					 party_order_1, party_order_2, party_order_3, created_at, updated_at, revision)
				VALUES (?, ?, 0, 0, ?, ?, ?, 0, 1, 2, ?, ?, 1)
			`, accountID, protocolID, int32(protocol.LeagueClassTypes_Rookie),
				int32(protocol.LeagueClassTypes_None), schedule.SeasonMasterID, now, now).Error; err != nil {
				return err
			}
			basic.ProtocolObjectID = protocolID
			basic.CurrentClassType = int32(protocol.LeagueClassTypes_Rookie)
			basic.BestClassType = int32(protocol.LeagueClassTypes_None)
			basic.LastJoinedTripleCastSeasonMasterID = schedule.SeasonMasterID
			zero, one, two := int32(0), int32(1), int32(2)
			basic.PartyOrder1, basic.PartyOrder2, basic.PartyOrder3 = &zero, &one, &two
		} else {
			if schedule.SeasonMasterID != nil &&
				(basic.LastJoinedTripleCastSeasonMasterID == nil ||
					*basic.LastJoinedTripleCastSeasonMasterID != *schedule.SeasonMasterID) {
				basic.LastJoinedTripleCastSeasonMasterID = schedule.SeasonMasterID
				basicChanged = true
			}
			if basic.PartyOrder1 == nil && basic.PartyOrder2 == nil && basic.PartyOrder3 == nil {
				zero, one, two := int32(0), int32(1), int32(2)
				basic.PartyOrder1, basic.PartyOrder2, basic.PartyOrder3 = &zero, &one, &two
				basicChanged = true
			}
			if basicChanged {
				if err := tx.WithContext(ctx).Exec(`
					UPDATE triple_cast_user_basics
					SET last_joined_triple_cast_season_master_id = ?,
					    party_order_1 = ?, party_order_2 = ?, party_order_3 = ?,
					    updated_at = ?, revision = revision + 1
					WHERE user_id = ?
				`, basic.LastJoinedTripleCastSeasonMasterID, basic.PartyOrder1, basic.PartyOrder2,
					basic.PartyOrder3, now, accountID).Error; err != nil {
					return err
				}
			}
		}

		var group struct {
			ID int64 `gorm:"column:id"`
		}
		groupResult := tx.WithContext(ctx).Raw(`
			SELECT id FROM triple_cast_groups
			WHERE triple_cast_master_id = ? AND group_number = 19
		`, schedule.MasterID).Scan(&group)
		if groupResult.Error != nil {
			return groupResult.Error
		}
		if groupResult.RowsAffected == 0 {
			groupID, err := s.allocateProtocolID(tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_groups
					(id, triple_cast_master_id, group_number, capacity, created_at, updated_at)
				VALUES (?, ?, 19, 100, ?, ?)
			`, groupID, schedule.MasterID, now, now).Error; err != nil {
				return err
			}
			group.ID = groupID
		}

		var member struct {
			TripleCastGroupID int64  `gorm:"column:triple_cast_group_id"`
			GroupNumber       int32  `gorm:"column:group_number"`
			ProtocolGroupID   int64  `gorm:"column:protocol_group_id"`
			BestScore         *int64 `gorm:"column:best_score"`
		}
		memberResult := tx.WithContext(ctx).Raw(`
			SELECT triple_cast_group_id, group_number, protocol_group_id, best_score
			FROM triple_cast_group_members
			WHERE user_id = ? AND triple_cast_master_id = ?
		`, accountID, schedule.MasterID).Scan(&member)
		if memberResult.Error != nil {
			return memberResult.Error
		}
		memberCreated := memberResult.RowsAffected == 0
		if memberCreated {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_group_members
					(user_id, triple_cast_master_id, triple_cast_group_id, group_number,
					 protocol_group_id, enrolled_at, updated_at, revision)
				VALUES (?, ?, ?, 19, 0, ?, ?, 1)
			`, accountID, schedule.MasterID, group.ID, now, now).Error; err != nil {
				return err
			}
			member.TripleCastGroupID = group.ID
			member.GroupNumber = 19
		}
		memberGroupID := member.TripleCastGroupID
		if member.ProtocolGroupID > 0 {
			memberGroupID = member.ProtocolGroupID
		}

		parties, slots, partyCreated, err := s.ensureTripleCastParties(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		state = &gameplayTripleCastEnrollment{
			Schedule: schedule,
			Basic: &protocol.TripleCastBasic{
				Id:                                 basic.ProtocolObjectID,
				StarEnrollCount:                    basic.StarEnrollCount,
				DaiStarEnrollCount:                 basic.DaiStarEnrollCount,
				CurrentClassType:                   protocol.LeagueClassTypes(basic.CurrentClassType),
				BestClassType:                      protocol.LeagueClassTypes(basic.BestClassType),
				LastJoinedTripleCastSeasonMasterId: basic.LastJoinedTripleCastSeasonMasterID,
				PartyOrder1:                        basic.PartyOrder1,
				PartyOrder2:                        basic.PartyOrder2,
				PartyOrder3:                        basic.PartyOrder3,
			},
			GroupMember: &protocol.TripleCastGroupMember{
				TripleCastGroupId:  memberGroupID,
				TripleCastMasterId: schedule.MasterID,
				BestScore:          member.BestScore,
			},
			InternalGroupID:    member.TripleCastGroupID,
			GroupNumber:        member.GroupNumber,
			Parties:            parties,
			PartySlots:         slots,
			BasicCreated:       basicCreated,
			BasicChanged:       basicChanged,
			GroupMemberCreated: memberCreated,
			PartyStateCreated:  partyCreated,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return state, nil
}

func (s *GameplayModesService) ensureTripleCastParties(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	now int64,
) ([]*protocol.TripleCastParty, []*protocol.TripleCastPartySlot, bool, error) {
	var characters []struct {
		ID               int64 `gorm:"column:id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id FROM character_instances
		WHERE user_id = ?
		ORDER BY character_master_id, protocol_object_id
	`, accountID).Scan(&characters).Error; err != nil {
		return nil, nil, false, err
	}
	if len(characters) == 0 {
		return nil, nil, false, gameplayError(http.StatusInternalServerError, "triple_cast_character_missing")
	}
	characterProtocolIDs := make(map[int64]int64, len(characters))
	for _, character := range characters {
		characterProtocolIDs[character.ID] = character.ProtocolObjectID
	}
	type partyRow struct {
		ID               int64  `gorm:"column:id"`
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		PartyOrder       int32  `gorm:"column:party_order"`
		Name             string `gorm:"column:name"`
		LeaderPosition   int32  `gorm:"column:leader_position"`
	}
	var existingParties []partyRow
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, party_order, name, leader_position
		FROM triple_cast_parties WHERE user_id = ? ORDER BY party_order
	`, accountID).Scan(&existingParties).Error; err != nil {
		return nil, nil, false, err
	}
	partyByOrder := make(map[int32]*partyRow, len(existingParties))
	for _, party := range existingParties {
		copyParty := party
		partyByOrder[party.PartyOrder] = &copyParty
	}
	created := false
	for order := int32(0); order < 12; order++ {
		if partyByOrder[order] != nil {
			continue
		}
		protocolID, err := s.allocateProtocolID(tx)
		if err != nil {
			return nil, nil, false, err
		}
		name := fmt.Sprintf("グループ%d", order+1)
		var internalID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO triple_cast_parties
				(user_id, protocol_object_id, party_order, name, leader_position, created_at, updated_at, revision)
			VALUES (?, ?, ?, ?, 1, ?, ?, 1)
			RETURNING id
		`, accountID, protocolID, order, name, now, now).Scan(&internalID).Error; err != nil {
			return nil, nil, false, err
		}
		partyByOrder[order] = &partyRow{internalID, protocolID, order, name, 1}
		created = true
	}
	partyIDs := make([]int64, 0, 12)
	for order := int32(0); order < 12; order++ {
		partyIDs = append(partyIDs, partyByOrder[order].ID)
	}
	var existingSlots []struct {
		PartyID                 int64  `gorm:"column:party_id"`
		ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
		Position                int32  `gorm:"column:position"`
		CharacterInstanceID     int64  `gorm:"column:character_instance_id"`
		PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
		AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
		BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT party_id, protocol_object_id, position, character_instance_id,
		       poster_instance_id, accessory_instance_id, bonus_ability_enable_flags
		FROM triple_cast_party_slots
		WHERE party_id IN ?
		ORDER BY party_id, position
	`, partyIDs).Scan(&existingSlots).Error; err != nil {
		return nil, nil, false, err
	}
	occupied := make(map[[2]int64]bool, len(existingSlots))
	for _, slot := range existingSlots {
		occupied[[2]int64{slot.PartyID, int64(slot.Position)}] = true
	}
	for order := int32(0); order < 12; order++ {
		partyID := partyByOrder[order].ID
		for position := int32(1); position <= 5; position++ {
			if occupied[[2]int64{partyID, int64(position)}] {
				continue
			}
			protocolID, err := s.allocateProtocolID(tx)
			if err != nil {
				return nil, nil, false, err
			}
			character := characters[(int(order)*5+int(position)-1)%len(characters)]
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_party_slots
					(party_id, protocol_object_id, position, character_instance_id,
					 bonus_ability_enable_flags, created_at, updated_at, revision)
				VALUES (?, ?, ?, ?, 0, ?, ?, 1)
			`, partyID, protocolID, position, character.ID, now, now).Error; err != nil {
				return nil, nil, false, err
			}
			created = true
		}
	}
	var allSlots []struct {
		PartyID                 int64  `gorm:"column:party_id"`
		ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
		Position                int32  `gorm:"column:position"`
		CharacterInstanceID     int64  `gorm:"column:character_instance_id"`
		PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
		AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
		BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT party_id, protocol_object_id, position, character_instance_id,
		       poster_instance_id, accessory_instance_id, bonus_ability_enable_flags
		FROM triple_cast_party_slots WHERE party_id IN ? ORDER BY party_id, position
	`, partyIDs).Scan(&allSlots).Error; err != nil {
		return nil, nil, false, err
	}
	partyOrderByID := make(map[int64]int32, len(partyByOrder))
	for order, party := range partyByOrder {
		partyOrderByID[party.ID] = order
	}
	sort.SliceStable(allSlots, func(i, j int) bool {
		leftOrder := partyOrderByID[allSlots[i].PartyID]
		rightOrder := partyOrderByID[allSlots[j].PartyID]
		if leftOrder != rightOrder {
			return leftOrder < rightOrder
		}
		return allSlots[i].Position < allSlots[j].Position
	})
	parties := make([]*protocol.TripleCastParty, 0, 12)
	for order := int32(0); order < 12; order++ {
		party := partyByOrder[order]
		parties = append(parties, &protocol.TripleCastParty{
			Id: party.ProtocolObjectID, Order: party.PartyOrder, Name: party.Name,
			LeaderPosition: party.LeaderPosition,
		})
	}
	slots := make([]*protocol.TripleCastPartySlot, 0, len(allSlots))
	for _, slot := range allSlots {
		var partyOrder int32
		var partyProtocolID int64
		for order := int32(0); order < 12; order++ {
			if partyByOrder[order].ID == slot.PartyID {
				partyOrder = order
				partyProtocolID = partyByOrder[order].ProtocolObjectID
				break
			}
		}
		_ = partyOrder
		slots = append(slots, &protocol.TripleCastPartySlot{
			Id: slot.ProtocolObjectID, PartyId: partyProtocolID, Position: slot.Position,
			CharacterId: characterProtocolIDs[slot.CharacterInstanceID],
			PosterId:    slot.PosterInstanceID, AccessoryId: slot.AccessoryInstanceID,
			BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusAbilityEnableFlags),
		})
	}
	return parties, slots, created, nil
}

func gameplayTripleCastEnrollmentUpdates(
	state *gameplayTripleCastEnrollment,
	includePartyState bool,
) []protocol.IDataObjectUnion {
	updates := make([]protocol.IDataObjectUnion, 0, 74)
	if state.BasicCreated || state.BasicChanged {
		updates = append(updates, protocol.IDataObjectUnion{Value: state.Basic})
	}
	updates = append(updates, protocol.IDataObjectUnion{Value: state.GroupMember})
	if includePartyState {
		for _, party := range state.Parties {
			updates = append(updates, protocol.IDataObjectUnion{Value: party})
		}
		for _, slot := range state.PartySlots {
			updates = append(updates, protocol.IDataObjectUnion{Value: slot})
		}
	}
	return updates
}

func (s *GameplayModesService) GetTripleCastRoot(
	ctx context.Context,
	accountID int64,
) (*protocol.LeagueReceiveResults, []protocol.IDataObjectUnion, error) {
	state, err := s.ensureTripleCastEnrollment(ctx, accountID)
	if err != nil {
		return nil, nil, err
	}
	updates := gameplayTripleCastEnrollmentUpdates(state, true)
	now := s.nowMs()
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var histories []struct {
			TripleCastMasterID int64 `gorm:"column:triple_cast_master_id"`
			ClassType          int32 `gorm:"column:class_type"`
			HistoryCount       int32 `gorm:"column:history_count"`
			IsPlayed           bool  `gorm:"column:is_played"`
			ClassChangeType    int32 `gorm:"column:class_change_type"`
			GroupRank          int32 `gorm:"column:group_rank"`
			GlobalRank         int32 `gorm:"column:global_rank"`
			AllClassGlobalRank int32 `gorm:"column:all_class_global_rank"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT triple_cast_master_id, class_type, history_count, is_played,
			       class_change_type, group_rank, global_rank, all_class_global_rank
			FROM triple_cast_history_states
			WHERE user_id = ? AND NOT is_sended_reward
			ORDER BY triple_cast_master_id
		`, accountID).Scan(&histories).Error; err != nil {
			return err
		}
		for _, history := range histories {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE triple_cast_history_states
				SET is_sended_reward = true, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND triple_cast_master_id = ?
			`, now, accountID, history.TripleCastMasterID).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.TripleCastHistory{
				TripleCastMasterId: history.TripleCastMasterID,
				ClassType:          protocol.LeagueClassTypes(history.ClassType),
				HistoryCount:       history.HistoryCount,
				IsSendedReward:     true,
				IsPlayed:           history.IsPlayed,
				ClassChangeType:    protocol.LeagueClassChangeTypes(history.ClassChangeType),
				GroupRank:          history.GroupRank,
				GlobalRank:         history.GlobalRank,
				AllClassGlobalRank: history.AllClassGlobalRank,
			}})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return EmptyLeagueReceiveResults(), updates, nil
}

func gameplayRankTripleCastRows(
	rows []gameplayTripleCastRankingRow,
	group bool,
) []gameplayTripleCastRankingMember {
	scored := make([]gameplayTripleCastRankingRow, 0, len(rows))
	for _, row := range rows {
		if row.BestScore != nil {
			scored = append(scored, row)
		}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return *scored[i].BestScore > *scored[j].BestScore
	})
	ranks := make(map[int64]int32, len(scored))
	previousScore := int64(0)
	rank := int32(0)
	for index, row := range scored {
		if index == 0 || *row.BestScore != previousScore {
			rank = int32(index + 1)
			previousScore = *row.BestScore
		}
		ranks[row.AccountID] = rank
	}
	ordered := append([]gameplayTripleCastRankingRow(nil), rows...)
	if group {
		sort.SliceStable(ordered, func(i, j int) bool {
			left, right := ordered[i], ordered[j]
			leftRank, leftRanked := ranks[left.AccountID]
			rightRank, rightRanked := ranks[right.AccountID]
			if leftRanked != rightRanked {
				return leftRanked
			}
			if leftRanked && leftRank != rightRank {
				return leftRank < rightRank
			}
			if left.EnrolledAt != right.EnrolledAt {
				return left.EnrolledAt < right.EnrolledAt
			}
			return left.PublicUserID < right.PublicUserID
		})
	} else {
		sort.SliceStable(ordered, func(i, j int) bool {
			left, right := ordered[i], ordered[j]
			leftRank, rightRank := ranks[left.AccountID], ranks[right.AccountID]
			if leftRank != rightRank {
				return leftRank < rightRank
			}
			if left.UpdatedAt != right.UpdatedAt {
				return left.UpdatedAt < right.UpdatedAt
			}
			return left.AccountID < right.AccountID
		})
	}
	out := make([]gameplayTripleCastRankingMember, 0, len(ordered))
	for _, row := range ordered {
		member := gameplayTripleCastRankingMember{gameplayTripleCastRankingRow: row}
		if value, ok := ranks[row.AccountID]; ok && value > 0 {
			copyValue := value
			member.GroupRank = &copyValue
		}
		out = append(out, member)
	}
	return out
}

func gameplayTripleCastCutoffScore(scores []int64, rank int32) int64 {
	if len(scores) == 0 || rank <= 0 {
		return 0
	}
	index := int(rank)
	if index > len(scores) {
		index = len(scores)
	}
	return scores[index-1]
}

func gameplayCalculateTripleCastBorders(
	md *protocol.MasterDatabase,
	master *protocol.TripleCastMaster,
	classType protocol.LeagueClassTypes,
	scores []int64,
) gameplayTripleCastBorders {
	if master == nil || master.LeagueClassGroupMasterId <= 0 || md == nil || md.LeagueClassGroupMaster == nil {
		return gameplayTripleCastBorders{}
	}
	league := &protocol.LeagueMaster{LeagueClassGroupMasterId: master.LeagueClassGroupMasterId}
	class, err := gameplayLeagueClassDefinition(md, league, classType)
	if err != nil {
		return gameplayTripleCastBorders{}
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i] > scores[j] })
	var borders gameplayTripleCastBorders
	if class.UpUserAmount == nil {
		rank := int32(len(scores))
		score := gameplayTripleCastCutoffScore(scores, rank)
		borders.UpRank = &rank
		borders.UpScore = &score
	} else if *class.UpUserAmount > 0 {
		rank := *class.UpUserAmount
		score := gameplayTripleCastCutoffScore(scores, rank)
		borders.UpRank = &rank
		borders.UpScore = &score
	}
	if class.KeepUserAmount == nil {
		return borders
	}
	if *class.KeepUserAmount <= 0 {
		borders.KeepRank = borders.UpRank
		borders.KeepScore = borders.UpScore
		return borders
	}
	base := int32(len(scores))
	if class.UpUserAmount != nil {
		base = max(int32(0), *class.UpUserAmount)
	}
	rank := base + *class.KeepUserAmount
	score := gameplayTripleCastCutoffScore(scores, rank)
	borders.KeepRank = &rank
	borders.KeepScore = &score
	return borders
}

func (s *GameplayModesService) GetTripleCastTopMenuInformation(
	ctx context.Context,
	accountID int64,
) (*protocol.LeagueTopMenuInformationResult, []protocol.IDataObjectUnion, error) {
	state, err := s.ensureTripleCastEnrollment(ctx, accountID)
	if err != nil {
		return nil, nil, err
	}
	var rows []gameplayTripleCastRankingRow
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, a.public_user_id, m.triple_cast_master_id,
		       m.triple_cast_group_id, p.display_name,
		       COALESCE(b.current_class_type, ?) AS class_type, m.best_score,
		       m.enrolled_at, m.updated_at
		FROM triple_cast_group_members m
		JOIN auth_accounts a ON a.id = m.user_id
		JOIN user_profiles p ON p.user_id = m.user_id
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
		  AND COALESCE(b.current_class_type, ?) = ?
	`, int32(protocol.LeagueClassTypes_Rookie), state.Schedule.MasterID, state.InternalGroupID,
		int32(protocol.LeagueClassTypes_Rookie), int32(state.Basic.CurrentClassType)).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	members := gameplayRankTripleCastRows(rows, true)
	groupRanking := int32(0)
	scores := make([]int64, 0)
	for _, member := range members {
		if member.AccountID == accountID && member.GroupRank != nil {
			groupRanking = *member.GroupRank
		}
		if member.BestScore != nil {
			scores = append(scores, *member.BestScore)
		}
	}
	var master *protocol.TripleCastMaster
	if md := s.masterDB(); md != nil && md.TripleCastMaster != nil {
		if value, ok := md.TripleCastMaster.Find(state.Schedule.MasterID); ok {
			master = &value
		}
	}
	borders := gameplayCalculateTripleCastBorders(
		s.masterDB(), master, state.Basic.CurrentClassType, scores,
	)
	groupLowest := int32(len(members))
	groupNumber := state.GroupNumber
	result := &protocol.LeagueTopMenuInformationResult{
		DisplayStartAt:         state.Schedule.DisplayStartAt.UTC(),
		CountingStartAt:        state.Schedule.CountingStartAt.UTC(),
		DisplayEndAt:           state.Schedule.DisplayEndAt.UTC(),
		MusicMasterId:          state.Schedule.MusicMasterID,
		LeagueGroupRanking:     groupRanking,
		UpClassBorderScore:     borders.UpScore,
		UpClassBorderRanking:   borders.UpRank,
		KeepClassBorderScore:   borders.KeepScore,
		KeepClassBorderRanking: borders.KeepRank,
		GroupLowestRank:        &groupLowest,
		IsParticipated:         state.GroupMember.BestScore != nil,
		EnrolledGroupNumber:    &groupNumber,
	}
	return result, gameplayTripleCastEnrollmentUpdates(state, state.PartyStateCreated), nil
}

type gameplayTripleCastHighScoreParty struct {
	ID             int64 `gorm:"column:id"`
	ProtocolID     int64 `gorm:"column:protocol_object_id"`
	GroupOrder     int32 `gorm:"column:group_order"`
	HighScore      int64 `gorm:"column:high_score"`
	ActingAbility  int64 `gorm:"column:acting_ability"`
	LeaderPosition int32 `gorm:"column:leader_position"`
	Difficulty     int32 `gorm:"column:difficulty"`
}

type gameplayTripleCastHighScoreSlot struct {
	HighScorePartyID                int64  `gorm:"column:high_score_party_id"`
	Position                        int32  `gorm:"column:position"`
	CharacterMasterID               int64  `gorm:"column:character_master_id"`
	CharacterLevel                  int32  `gorm:"column:character_level"`
	PosterMasterID                  *int64 `gorm:"column:poster_master_id"`
	PosterLevel                     *int32 `gorm:"column:poster_level"`
	PosterBreakthroughPhase         *int32 `gorm:"column:poster_breakthrough_phase"`
	AccessoryMasterID               *int64 `gorm:"column:accessory_master_id"`
	AccessoryLevel                  *int32 `gorm:"column:accessory_level"`
	CurrentStatusMessagePack        []byte `gorm:"column:current_status_msgpack"`
	CharacterTalentStage            int32  `gorm:"column:character_talent_stage"`
	CharacterAwakeningPhase         int32  `gorm:"column:character_awakening_phase"`
	CharacterDisplayAwakeningStatus bool   `gorm:"column:character_display_awakening_status"`
}

func (s *GameplayModesService) mapTripleCastSnapshotSlot(
	slot gameplayTripleCastHighScoreSlot,
) *protocol.LeaguePartySlotResult {
	md := s.masterDB()
	attribute := protocol.Attributes_Cute
	rarity := protocol.CharacterRarities_Rare1
	if md != nil && md.CharacterMaster != nil {
		if character, ok := md.CharacterMaster.Find(slot.CharacterMasterID); ok {
			attribute = character.Attribute
			rarity = character.Rarity
		}
	}
	var posterRarity *protocol.PossessionRarities
	if slot.PosterMasterID != nil && *slot.PosterMasterID > 0 && md != nil && md.PosterMaster != nil {
		if poster, ok := md.PosterMaster.Find(*slot.PosterMasterID); ok {
			value := poster.Rarity
			posterRarity = &value
		}
	}
	var accessoryRarity *protocol.PossessionRarities
	if slot.AccessoryMasterID != nil && *slot.AccessoryMasterID > 0 && md != nil && md.AccessoryMaster != nil {
		if accessory, ok := md.AccessoryMaster.Find(*slot.AccessoryMasterID); ok {
			value := accessory.Rarity
			accessoryRarity = &value
		}
	}
	var status protocol.Status
	if len(slot.CurrentStatusMessagePack) > 0 {
		_ = msgpack.Unmarshal(slot.CurrentStatusMessagePack, &status)
	}
	return &protocol.LeaguePartySlotResult{
		SlotPosition:            slot.Position,
		Position:                slot.Position,
		CharacterMasterId:       slot.CharacterMasterID,
		Attribute:               attribute,
		CharacterRarity:         rarity,
		CharacterLevel:          slot.CharacterLevel,
		PosterMasterId:          slot.PosterMasterID,
		PosterRarity:            posterRarity,
		PosterLevel:             slot.PosterLevel,
		PosterBreakthroughPhase: slot.PosterBreakthroughPhase,
		AccessoryMasterId:       slot.AccessoryMasterID,
		AccessoryRarity:         accessoryRarity,
		AccessoryLevel:          slot.AccessoryLevel,
		CurrentStatus: &protocol.SharedStatus{
			Vocal: status.Vocal, Expression: status.Expression, Concentration: status.Concentration,
		},
		CharacterTalentStage:            slot.CharacterTalentStage,
		CharacterAwakeningPhase:         slot.CharacterAwakeningPhase,
		CharacterDisplayAwakeningStatus: slot.CharacterDisplayAwakeningStatus,
	}
}

func (s *GameplayModesService) tripleCastSnapshotParties(
	ctx context.Context,
	accountID, masterID int64,
) ([]*protocol.TripleCastPartyResult, protocol.MusicDifficulties, bool) {
	var parties []gameplayTripleCastHighScoreParty
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, group_order, high_score, acting_ability,
		       leader_position, difficulty
		FROM triple_cast_high_score_parties
		WHERE user_id = ? AND triple_cast_master_id = ?
		ORDER BY group_order
	`, accountID, masterID).Scan(&parties).Error; err != nil || len(parties) != 3 {
		return nil, protocol.MusicDifficulties_None, false
	}
	for index, party := range parties {
		if party.GroupOrder != int32(index) {
			return nil, protocol.MusicDifficulties_None, false
		}
	}
	var slots []gameplayTripleCastHighScoreSlot
	partyIDs := make([]int64, 0, len(parties))
	for _, party := range parties {
		partyIDs = append(partyIDs, party.ID)
	}
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT high_score_party_id, position, character_master_id, character_level,
		       poster_master_id, poster_level, poster_breakthrough_phase,
		       accessory_master_id, accessory_level, current_status_msgpack,
		       character_talent_stage, character_awakening_phase,
		       character_display_awakening_status
		FROM triple_cast_high_score_party_slots
		WHERE high_score_party_id IN ? ORDER BY high_score_party_id, position
	`, partyIDs).Scan(&slots).Error; err != nil {
		return nil, protocol.MusicDifficulties_None, false
	}
	byParty := make(map[int64][]gameplayTripleCastHighScoreSlot, len(parties))
	for _, slot := range slots {
		byParty[slot.HighScorePartyID] = append(byParty[slot.HighScorePartyID], slot)
	}
	difficulty := protocol.MusicDifficulties(parties[0].Difficulty)
	if difficulty < protocol.MusicDifficulties_None || difficulty > protocol.MusicDifficulties_Olivier {
		difficulty = protocol.MusicDifficulties_None
	}
	out := make([]*protocol.TripleCastPartyResult, 0, 3)
	for _, party := range parties {
		partySlots := byParty[party.ID]
		if len(partySlots) != 5 {
			return nil, protocol.MusicDifficulties_None, false
		}
		mapped := make([]*protocol.LeaguePartySlotResult, 0, 5)
		for index, slot := range partySlots {
			if slot.Position != int32(index+1) {
				return nil, protocol.MusicDifficulties_None, false
			}
			mapped = append(mapped, s.mapTripleCastSnapshotSlot(slot))
		}
		out = append(out, &protocol.TripleCastPartyResult{
			Order: party.GroupOrder, Score: party.HighScore, Slots: mapped,
		})
	}
	return out, difficulty, true
}

func (s *GameplayModesService) tripleCastLegacyParties(
	ctx context.Context,
	accountID int64,
	master *protocol.TripleCastMaster,
	bestScore int64,
) ([]*protocol.TripleCastPartyResult, bool) {
	var selection struct {
		PartyOrder1 *int32 `gorm:"column:party_order_1"`
		PartyOrder2 *int32 `gorm:"column:party_order_2"`
		PartyOrder3 *int32 `gorm:"column:party_order_3"`
	}
	result := s.c.DB.WithContext(ctx).Raw(`
		SELECT party_order_1, party_order_2, party_order_3
		FROM triple_cast_user_basics WHERE user_id = ?
	`, accountID).Scan(&selection)
	if result.Error != nil || result.RowsAffected == 0 ||
		selection.PartyOrder1 == nil || selection.PartyOrder2 == nil || selection.PartyOrder3 == nil {
		return nil, false
	}
	orders := []int32{*selection.PartyOrder1, *selection.PartyOrder2, *selection.PartyOrder3}
	seen := make(map[int32]bool, 3)
	for _, order := range orders {
		if order < 0 || order > 11 || seen[order] {
			return nil, false
		}
		seen[order] = true
	}
	md := s.masterDB()
	out := make([]*protocol.TripleCastPartyResult, 0, 3)
	for groupOrder, sourceOrder := range orders {
		var party struct {
			ID             int64 `gorm:"column:id"`
			LeaderPosition int32 `gorm:"column:leader_position"`
		}
		partyResult := s.c.DB.WithContext(ctx).Raw(`
			SELECT id, leader_position FROM triple_cast_parties
			WHERE user_id = ? AND party_order = ?
		`, accountID, sourceOrder).Scan(&party)
		if partyResult.Error != nil || partyResult.RowsAffected == 0 {
			return nil, false
		}
		var rows []struct {
			Position                int32  `gorm:"column:position"`
			CharacterMasterID       int64  `gorm:"column:character_master_id"`
			CharacterLevel          int32  `gorm:"column:character_level"`
			CharacterTalentStage    int32  `gorm:"column:character_talent_stage"`
			CharacterAwakeningPhase int32  `gorm:"column:character_awakening_phase"`
			DisplayAwakeningStatus  bool   `gorm:"column:display_awakening_status"`
			PosterMasterID          *int64 `gorm:"column:poster_master_id"`
			PosterLevel             *int32 `gorm:"column:poster_level"`
			AccessoryMasterID       *int64 `gorm:"column:accessory_master_id"`
			AccessoryLevel          *int32 `gorm:"column:accessory_level"`
		}
		if err := s.c.DB.WithContext(ctx).Raw(`
			SELECT ts.position, c.character_master_id, c.level AS character_level,
			       c.talent_stage AS character_talent_stage,
			       c.awakening_level AS character_awakening_phase,
			       c.display_awakening_status,
			       pi.poster_master_id, pi.level AS poster_level,
			       ai.accessory_master_id, ai.level AS accessory_level
			FROM triple_cast_party_slots ts
			JOIN character_instances c
			  ON c.id = ts.character_instance_id AND c.user_id = ?
			LEFT JOIN poster_instances pi
			  ON pi.id = ts.poster_instance_id AND pi.user_id = ?
			LEFT JOIN accessory_instances ai
			  ON ai.id = ts.accessory_instance_id AND ai.user_id = ?
			WHERE ts.party_id = ?
			ORDER BY ts.position
		`, accountID, accountID, accountID, party.ID).Scan(&rows).Error; err != nil || len(rows) != 5 {
			return nil, false
		}
		slots := make([]*protocol.LeaguePartySlotResult, 0, 5)
		for index, row := range rows {
			if row.Position != int32(index+1) {
				return nil, false
			}
			attribute := protocol.Attributes_Cute
			rarity := protocol.CharacterRarities_Rare1
			var posterRarity *protocol.PossessionRarities
			if row.PosterMasterID != nil && *row.PosterMasterID > 0 && md != nil && md.PosterMaster != nil {
				if poster, ok := md.PosterMaster.Find(*row.PosterMasterID); ok &&
					gameplayValidPossessionRarity(poster.Rarity) {
					value := poster.Rarity
					posterRarity = &value
				}
			}
			var accessoryRarity *protocol.PossessionRarities
			if row.AccessoryMasterID != nil && *row.AccessoryMasterID > 0 &&
				md != nil && md.AccessoryMaster != nil {
				if accessory, ok := md.AccessoryMaster.Find(*row.AccessoryMasterID); ok &&
					gameplayValidPossessionRarity(accessory.Rarity) {
					value := accessory.Rarity
					accessoryRarity = &value
				}
			}
			value := int32(1000 + max(int32(1), row.CharacterLevel)*10)
			var posterBreakthrough *int32
			if row.PosterLevel != nil {
				zero := int32(0)
				posterBreakthrough = &zero
			}
			slots = append(slots, &protocol.LeaguePartySlotResult{
				SlotPosition:                    row.Position,
				Position:                        row.Position,
				CharacterMasterId:               row.CharacterMasterID,
				Attribute:                       attribute,
				CharacterRarity:                 rarity,
				CharacterLevel:                  row.CharacterLevel,
				PosterMasterId:                  row.PosterMasterID,
				PosterRarity:                    posterRarity,
				PosterLevel:                     row.PosterLevel,
				PosterBreakthroughPhase:         posterBreakthrough,
				AccessoryMasterId:               row.AccessoryMasterID,
				AccessoryRarity:                 accessoryRarity,
				AccessoryLevel:                  row.AccessoryLevel,
				CurrentStatus:                   &protocol.SharedStatus{Vocal: value, Expression: value, Concentration: value},
				CharacterTalentStage:            row.CharacterTalentStage,
				CharacterAwakeningPhase:         row.CharacterAwakeningPhase,
				CharacterDisplayAwakeningStatus: row.DisplayAwakeningStatus,
			})
		}
		score := int64(0)
		if groupOrder == 0 {
			score = bestScore
		}
		out = append(out, &protocol.TripleCastPartyResult{
			Order: int32(groupOrder), Score: score, Slots: slots,
		})
	}
	_ = master
	return out, true
}

func (s *GameplayModesService) buildTripleCastRankingResults(
	ctx context.Context,
	members []gameplayTripleCastRankingMember,
	master *protocol.TripleCastMaster,
	allowLegacyFallback bool,
) []*protocol.TripleCastPartyAndRankingResult {
	out := make([]*protocol.TripleCastPartyAndRankingResult, 0, len(members))
	for _, member := range members {
		parties := []*protocol.TripleCastPartyResult{}
		difficulty := protocol.MusicDifficulties_None
		if member.BestScore != nil {
			if mapped, mappedDifficulty, ok := s.tripleCastSnapshotParties(
				ctx, member.AccountID, member.TripleCastMasterID,
			); ok {
				parties = mapped
				difficulty = mappedDifficulty
			} else if allowLegacyFallback {
				if legacy, ok := s.tripleCastLegacyParties(
					ctx, member.AccountID, master, *member.BestScore,
				); ok {
					parties = legacy
					if master != nil {
						difficulty = master.MaxDifficulty
					}
				}
			}
		}
		bestScore := int64(0)
		if member.BestScore != nil {
			bestScore = *member.BestScore
		}
		out = append(out, &protocol.TripleCastPartyAndRankingResult{
			Rank:               member.GroupRank,
			UserId:             strconv.FormatInt(member.PublicUserID, 10),
			BestScore:          bestScore,
			TripleCastMasterId: member.TripleCastMasterID,
			ClassType:          protocol.LeagueClassTypes(member.ClassType),
			Difficulty:         difficulty,
			UserName:           member.DisplayName,
			Parties:            parties,
		})
	}
	return out
}

func (s *GameplayModesService) GetTripleCastGroupRanking(
	ctx context.Context,
	accountID, masterID int64,
) ([]*protocol.TripleCastPartyAndRankingResult, error) {
	if _, err := gameplayFindTripleCastMaster(s.masterDB(), masterID); err != nil {
		return nil, err
	}
	var membership struct {
		GroupID   int64 `gorm:"column:triple_cast_group_id"`
		ClassType int32 `gorm:"column:class_type"`
	}
	result := s.c.DB.WithContext(ctx).Raw(`
		SELECT m.triple_cast_group_id, COALESCE(b.current_class_type, ?) AS class_type
		FROM triple_cast_group_members m
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.user_id = ? AND m.triple_cast_master_id = ?
	`, int32(protocol.LeagueClassTypes_Rookie), accountID, masterID).Scan(&membership)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		schedule := s.findTripleCastSchedule(masterID)
		if schedule != nil && (schedule.Phase == gameplayTripleCastPlayable ||
			schedule.Phase == gameplayTripleCastCounting) {
			enrolled, err := s.ensureTripleCastEnrollment(ctx, accountID)
			if err != nil {
				return nil, err
			}
			if enrolled.Schedule.MasterID == masterID {
				membership.GroupID = enrolled.InternalGroupID
				membership.ClassType = int32(enrolled.Basic.CurrentClassType)
				result.RowsAffected = 1
			}
		}
	}
	if result.RowsAffected == 0 {
		return nil, gameplayError(http.StatusNotFound, "triple_cast_membership_not_found")
	}
	var rows []gameplayTripleCastRankingRow
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, a.public_user_id, m.triple_cast_master_id,
		       m.triple_cast_group_id, p.display_name,
		       COALESCE(b.current_class_type, ?) AS class_type, m.best_score,
		       m.enrolled_at, m.updated_at
		FROM triple_cast_group_members m
		JOIN auth_accounts a ON a.id = m.user_id
		JOIN user_profiles p ON p.user_id = m.user_id
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
		  AND COALESCE(b.current_class_type, ?) = ?
	`, int32(protocol.LeagueClassTypes_Rookie), masterID, membership.GroupID,
		int32(protocol.LeagueClassTypes_Rookie), membership.ClassType).Scan(&rows).Error; err != nil {
		return nil, err
	}
	master, _ := gameplayFindTripleCastMaster(s.masterDB(), masterID)
	return s.buildTripleCastRankingResults(
		ctx, gameplayRankTripleCastRows(rows, true), master, true,
	), nil
}

func (s *GameplayModesService) GetTripleCastGlobalRanking(
	ctx context.Context,
	masterID int64,
) ([]*protocol.TripleCastPartyAndRankingResult, error) {
	master, err := gameplayFindTripleCastMaster(s.masterDB(), masterID)
	if err != nil {
		return nil, err
	}
	var rows []gameplayTripleCastRankingRow
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, a.public_user_id, m.triple_cast_master_id,
		       m.triple_cast_group_id, p.display_name,
		       COALESCE(b.current_class_type, ?) AS class_type, m.best_score,
		       m.enrolled_at, m.updated_at
		FROM triple_cast_group_members m
		JOIN auth_accounts a ON a.id = m.user_id
		JOIN user_profiles p ON p.user_id = m.user_id
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.best_score IS NOT NULL
	`, int32(protocol.LeagueClassTypes_Rookie), masterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return s.buildTripleCastRankingResults(
		ctx, gameplayRankTripleCastRows(rows, false), master, false,
	), nil
}

func gameplayFindTripleCastMaster(
	md *protocol.MasterDatabase,
	masterID int64,
) (*protocol.TripleCastMaster, error) {
	if md == nil || md.TripleCastMaster == nil || masterID <= 0 {
		return nil, gameplayError(http.StatusNotFound, "triple_cast_master_not_found")
	}
	value, ok := md.TripleCastMaster.Find(masterID)
	if !ok {
		return nil, gameplayError(http.StatusNotFound, "triple_cast_master_not_found")
	}
	return &value, nil
}

// ---------------------------------------------------------------------------
// MultiRooms
// ---------------------------------------------------------------------------

const (
	gameplayMultiRoomOperationCreate = "multiroom.create"
	gameplayMultiRoomListLimit       = 128
	gameplayMultiRoomSearchLimit     = 128
	gameplayMultiRoomInviteLimit     = 32
	gameplayMultiRoomPublicIDLength  = 8
	gameplayMultiRoomAlphabet        = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

type gameplayMultiRoomRow struct {
	ID                int64  `gorm:"column:id"`
	HashedID          string `gorm:"column:hashed_multi_room_id"`
	OwnerUserID       int64  `gorm:"column:owner_user_id"`
	RoomName          string `gorm:"column:room_name"`
	Password          string `gorm:"column:password"`
	CanJoinMaxMember  int32  `gorm:"column:can_join_max_member"`
	StartDate         int64  `gorm:"column:start_date"`
	EndDate           int64  `gorm:"column:end_date"`
	PlayMode          int32  `gorm:"column:play_mode"`
	LiveMasterID1     int64  `gorm:"column:live_master_id_1"`
	LiveMasterID2     *int64 `gorm:"column:live_master_id_2"`
	LiveMasterID3     *int64 `gorm:"column:live_master_id_3"`
	Released          bool   `gorm:"column:released"`
	JoinedMemberCount int32  `gorm:"column:joined_member_count"`
	CreatedAt         int64  `gorm:"column:created_at"`
	UpdatedAt         int64  `gorm:"column:updated_at"`
}

type gameplayMultiRoomProfile struct {
	UserID                    int64  `gorm:"column:user_id"`
	PublicUserID              int64  `gorm:"column:public_user_id"`
	UserName                  string `gorm:"column:user_name"`
	TrophyMasterID1           *int64 `gorm:"column:trophy_master_id_1"`
	TrophyMasterID2           *int64 `gorm:"column:trophy_master_id_2"`
	TrophyMasterID3           *int64 `gorm:"column:trophy_master_id_3"`
	MainCharacterMasterID     int64  `gorm:"column:main_character_master_id"`
	MainCharacterLevel        int32  `gorm:"column:main_character_level"`
	CharacterDisplayAwakening bool   `gorm:"column:character_display_awakening_status"`
	IconFrameMasterID         int64  `gorm:"column:icon_frame_master_id"`
}

type gameplayMultiRoomMember struct {
	gameplayMultiRoomProfile
	AccountID           int64    `gorm:"column:account_id"`
	IsOwner             bool     `gorm:"column:is_owner"`
	BestScore           *int64   `gorm:"column:best_score"`
	BestAchievementRate *float64 `gorm:"column:best_achievement_rate"`
	ChallengeCount      int32    `gorm:"column:challenge_count"`
	BestRecordedAt      *int64   `gorm:"column:best_recorded_at"`
	PerfectStar         int32    `gorm:"column:perfect_star"`
	Perfect             int32    `gorm:"column:perfect"`
	Great               int32    `gorm:"column:great"`
	Good                int32    `gorm:"column:good"`
	Bad                 int32    `gorm:"column:bad"`
	Miss                int32    `gorm:"column:miss"`
}

type MultiRoomCreateOutcome struct {
	Result *protocol.MultiRoomCreateResult
	Basic  *protocol.MultiRoomBasic
}

type MultiRoomListOutcome struct {
	Rooms        []*protocol.MultiRoomInformationResult
	ClearedBasic *protocol.MultiRoomBasic
}

type MultiRoomJoinStatus int

const (
	MultiRoomJoinSuccess MultiRoomJoinStatus = iota
	MultiRoomJoinAlreadyJoined
	MultiRoomJoinNotFound
	MultiRoomJoinFull
	MultiRoomJoinWrongPassword
)

type MultiRoomJoinOutcome struct {
	Status MultiRoomJoinStatus
	Basic  *protocol.MultiRoomBasic
}

func (outcome MultiRoomJoinOutcome) IsSuccess() bool {
	return outcome.Status == MultiRoomJoinSuccess || outcome.Status == MultiRoomJoinAlreadyJoined
}

type MultiRoomReleaseStatus int

const (
	MultiRoomReleaseSuccess MultiRoomReleaseStatus = iota
	MultiRoomReleaseNotFound
	MultiRoomReleaseNotOwner
)

type MultiRoomReleaseOutcome struct {
	Status       MultiRoomReleaseStatus
	ClearedBasic *protocol.MultiRoomBasic
}

func (outcome MultiRoomReleaseOutcome) IsSuccess() bool {
	return outcome.Status == MultiRoomReleaseSuccess
}

type MultiRoomResignationStatus int

const (
	MultiRoomResignationSuccess MultiRoomResignationStatus = iota
	MultiRoomResignationNotFound
	MultiRoomResignationNotMember
	MultiRoomResignationOwnerMustRelease
)

type MultiRoomResignationOutcome struct {
	Status MultiRoomResignationStatus
}

func (outcome MultiRoomResignationOutcome) IsSuccess() bool {
	return outcome.Status == MultiRoomResignationSuccess
}

type MultiRoomInviteStatus int

const (
	MultiRoomInviteSuccess MultiRoomInviteStatus = iota
	MultiRoomInviteNoActiveRoom
)

type MultiRoomInviteOutcome struct {
	Status       MultiRoomInviteStatus
	InvitedCount int32
}

func (outcome MultiRoomInviteOutcome) IsSuccess() bool {
	return outcome.Status == MultiRoomInviteSuccess
}

type MultiRoomLiveSettlement struct {
	AccountID       int64
	RoomID          int64
	LiveMasterID    int64
	Score           int64
	AchievementRate float64
	PerfectStar     int32
	Perfect         int32
	Great           int32
	Good            int32
	Bad             int32
	Miss            int32
	CompletedAtMs   int64
}

func gameplayNormalizeRoomText(value string) string {
	return strings.TrimSpace(norm.NFKC.String(value))
}

func gameplayTextElementCount(value string) int {
	runes := []rune(value)
	count := 0
	for index := 0; index < len(runes); {
		count++
		index = gameplayNextTextElement(runes, index)
	}
	return count
}

func gameplayNextTextElement(runes []rune, start int) int {
	index := start + 1
	if start+1 < len(runes) && runes[start] == '\r' && runes[start+1] == '\n' {
		index++
	}
	if gameplayIsRegionalIndicator(runes[start]) {
		if index < len(runes) && gameplayIsRegionalIndicator(runes[index]) {
			index++
		}
		return index
	}
	hangulState := gameplayHangulState(runes[start])
	afterJoiner := false
	for index < len(runes) {
		current := runes[index]
		if afterJoiner {
			index++
			afterJoiner = false
			hangulState = gameplayHangulState(runes[index-1])
			continue
		}
		if current == '\u200d' {
			index++
			afterJoiner = true
			continue
		}
		if gameplayIsTextElementExtension(current) {
			index++
			continue
		}
		if gameplayFollowsVirama(runes[index-1]) {
			index++
			hangulState = gameplayHangulState(current)
			continue
		}
		nextHangulState := gameplayHangulState(current)
		if gameplayHangulContinues(hangulState, nextHangulState) {
			hangulState = nextHangulState
			index++
			continue
		}
		if gameplayIsPrepend(runes[index-1]) {
			index++
			hangulState = nextHangulState
			continue
		}
		break
	}
	return index
}

func gameplayIsTextElementExtension(value rune) bool {
	if unicode.Is(unicode.Mn, value) || unicode.Is(unicode.Mc, value) || unicode.Is(unicode.Me, value) {
		return true
	}
	return value >= 0xFE00 && value <= 0xFE0F ||
		value >= 0xE0100 && value <= 0xE01EF ||
		value >= 0x1F3FB && value <= 0x1F3FF ||
		value >= 0xE0020 && value <= 0xE007F
}

func gameplayIsRegionalIndicator(value rune) bool {
	return value >= 0x1F1E6 && value <= 0x1F1FF
}

func gameplayIsPrepend(value rune) bool {
	return value == 0x0600 || value == 0x0601 || value == 0x0602 || value == 0x0603 ||
		value == 0x0604 || value == 0x0605 || value == 0x06DD || value == 0x070F ||
		value == 0x0890 || value == 0x0891 || value == 0x08E2 || value == 0x110BD ||
		value == 0x110CD
}

func gameplayFollowsVirama(value rune) bool {
	switch value {
	case 0x094D, 0x09CD, 0x0A4D, 0x0ACD, 0x0B4D, 0x0BCD, 0x0C4D, 0x0CCD,
		0x0D3B, 0x0D3C, 0x0D4D, 0x0DCA, 0x0E3A, 0x0F84, 0x1039, 0x103A,
		0x1714, 0x1734, 0x17D2, 0x1A60, 0x1B44, 0x1BAA, 0x1BF2, 0x1BF3,
		0x2D7F, 0xA806, 0xA8C4, 0xA953, 0xA9C0, 0xAAF6, 0xABED:
		return true
	}
	return false
}

func gameplayHangulState(value rune) int {
	switch {
	case value >= 0x1100 && value <= 0x115F || value >= 0xA960 && value <= 0xA97C:
		return 1
	case value >= 0x1160 && value <= 0x11A7 || value >= 0xD7B0 && value <= 0xD7C6:
		return 2
	case value >= 0x11A8 && value <= 0x11FF || value >= 0xD7CB && value <= 0xD7FB:
		return 3
	case value >= 0xAC00 && value <= 0xD7A3:
		if (value-0xAC00)%28 == 0 {
			return 4
		}
		return 5
	default:
		return 0
	}
}

func gameplayHangulContinues(previous, current int) bool {
	return previous == 1 && (current == 1 || current == 2 || current == 4 || current == 5) ||
		(previous == 2 || previous == 4) && (current == 2 || current == 3) ||
		(previous == 3 || previous == 5) && current == 3
}

func gameplayMultiRoomContainsNGWord(md *protocol.MasterDatabase, value string) bool {
	if md == nil || md.NgWordMaster == nil {
		return false
	}
	normalized := strings.ToLower(norm.NFKC.String(value))
	for _, row := range md.NgWordMaster.All() {
		word := strings.TrimSpace(row.KeyWord)
		if word == "" {
			continue
		}
		word = strings.ToLower(norm.NFKC.String(word))
		if strings.Contains(normalized, word) {
			return true
		}
	}
	return false
}

func gameplayMultiRoomRequestHash(
	roomName, password string,
	maxMembers int32,
	startDate, endDate time.Time,
	playMode protocol.MultiRoomPlayModes,
	live1 int64,
	live2, live3 *int64,
) []byte {
	nullableInt64 := func(value *int64) string {
		if value == nil {
			return ""
		}
		return strconv.FormatInt(*value, 10)
	}
	source := fmt.Sprintf("%d:%s|%s|%d|%d|%d|%d|%d|%s|%s",
		len(utf16.Encode([]rune(roomName))), roomName, password, maxMembers,
		startDate.UnixMilli(), endDate.UnixMilli(), int32(playMode),
		live1, nullableInt64(live2), nullableInt64(live3))
	sum := sha256.Sum256([]byte(source))
	return sum[:]
}

func gameplayNormalizeMultiRoomRequestID(accountID int64, requestID string) *string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(requestID))
	value := fmt.Sprintf("%d:external:%X", accountID, sum)
	return &value
}

func gameplayValidateMultiRoomDates(
	startDate, endDate, now time.Time,
) error {
	startDate = gameplayNormalizeClientDate(startDate)
	endDate = gameplayNormalizeClientDate(endDate)
	if !startDate.Before(endDate) || !endDate.After(now) {
		return gameplayError(http.StatusBadRequest, "multi_room_time_range_invalid")
	}
	nowJST := now.In(core.JST)
	currentDate := time.Date(nowJST.Year(), nowJST.Month(), nowJST.Day(), 0, 0, 0, 0, core.JST)
	startJST := startDate.In(core.JST)
	startDateValue := time.Date(startJST.Year(), startJST.Month(), startJST.Day(), 0, 0, 0, 0, core.JST)
	endJST := endDate.In(core.JST)
	endDateValue := time.Date(endJST.Year(), endJST.Month(), endJST.Day(), 0, 0, 0, 0, core.JST)
	if startDateValue.Before(currentDate) || startDateValue.After(currentDate.AddDate(0, 0, 4)) ||
		endDateValue.Before(currentDate.AddDate(0, 0, 1)) ||
		endDateValue.After(currentDate.AddDate(0, 0, 14)) ||
		startDate.Minute()%10 != 0 || endDate.Minute()%10 != 0 ||
		startDate.Second() != 0 || endDate.Second() != 0 {
		return gameplayError(http.StatusBadRequest, "multi_room_time_range_invalid")
	}
	return nil
}

func (s *GameplayModesService) validateMultiRoomLives(
	live1 int64,
	live2, live3 *int64,
	now time.Time,
) ([]int64, error) {
	if live1 <= 0 {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_live_invalid")
	}
	hasSecond := live2 != nil && *live2 > 0
	hasThird := live3 != nil && *live3 > 0
	if hasSecond != hasThird {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_live_shape_invalid")
	}
	ids := []int64{live1}
	if hasSecond {
		ids = append(ids, *live2, *live3)
	}
	md := s.masterDB()
	if md == nil || md.LiveMaster == nil {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_live_invalid")
	}
	for _, id := range ids {
		live, ok := md.LiveMaster.Find(id)
		if !ok {
			return nil, gameplayError(http.StatusBadRequest, "multi_room_live_invalid")
		}
		if !live.StartDate.IsZero() && now.Before(gameplayMasterJstInstant(live.StartDate)) {
			return nil, gameplayError(http.StatusBadRequest, "multi_room_live_closed")
		}
		if !live.EndDate.IsZero() && !now.Before(gameplayMasterJstInstant(live.EndDate)) {
			return nil, gameplayError(http.StatusBadRequest, "multi_room_live_closed")
		}
	}
	return ids, nil
}

func (s *GameplayModesService) multiRoomProfile(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*gameplayMultiRoomProfile, error) {
	var profile gameplayMultiRoomProfile
	result := tx.WithContext(ctx).Raw(`
		SELECT a.id AS user_id, a.public_user_id, p.display_name AS user_name,
		       p.trophy_master_id AS trophy_master_id_1,
		       p.trophy_master_id_2, p.trophy_master_id_3,
		       COALESCE(c.character_master_id, p.icon_master_id, 0) AS main_character_master_id,
		       COALESCE(c.level, 0) AS main_character_level,
		       COALESCE(c.display_awakening_status, false) AS character_display_awakening_status,
		       COALESCE(p.icon_frame_master_id, 0) AS icon_frame_master_id
		FROM auth_accounts a
		JOIN user_profiles p ON p.user_id = a.id
		LEFT JOIN character_instances c
		  ON c.user_id = a.id AND c.protocol_object_id = p.main_u_character_id
		WHERE a.id = ?
	`, accountID).Scan(&profile)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &profile, nil
}

func gameplayMultiRoomSharedProfile(profile gameplayMultiRoomProfile) *protocol.SharedUserProfile {
	return &protocol.SharedUserProfile{
		UserId:                          strconv.FormatInt(profile.PublicUserID, 10),
		UserName:                        profile.UserName,
		TrophyMasterId1:                 profile.TrophyMasterID1,
		TrophyMasterId2:                 profile.TrophyMasterID2,
		TrophyMasterId3:                 profile.TrophyMasterID3,
		MainMCharacterId:                profile.MainCharacterMasterID,
		MainCharacterLevel:              profile.MainCharacterLevel,
		CharacterDisplayAwakeningStatus: profile.CharacterDisplayAwakening,
		IconFrameMasterId:               profile.IconFrameMasterID,
	}
}

func gameplayMultiRoomInformation(row gameplayMultiRoomRow, joinedCount int32) *protocol.MultiRoomInformationResult {
	return &protocol.MultiRoomInformationResult{
		HashedMultiRoomId: row.HashedID,
		RoomName:          row.RoomName,
		PlayMode:          protocol.MultiRoomPlayModes(row.PlayMode),
		JoinedMemberCount: joinedCount,
		CanJoinMaxMember:  row.CanJoinMaxMember,
		StartDate:         gameplayJstWireFromMs(row.StartDate),
		EndDate:           gameplayJstWireFromMs(row.EndDate),
		LiveMasterId1:     row.LiveMasterID1,
		LiveMasterId2:     row.LiveMasterID2,
		LiveMasterId3:     row.LiveMasterID3,
		HasPassword:       row.Password != "",
	}
}

func (s *GameplayModesService) loadMultiRoomBasic(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*protocol.MultiRoomBasic, error) {
	var basic struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		OwnerRoomID      string `gorm:"column:owner_multi_room_id"`
	}
	result := tx.WithContext(ctx).Raw(`
		SELECT protocol_object_id, owner_multi_room_id
		FROM multi_room_basic_states WHERE user_id = ?
	`, accountID).Scan(&basic)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &protocol.MultiRoomBasic{
		Id: basic.ProtocolObjectID, OwnerMultiRoomId: basic.OwnerRoomID,
	}, nil
}

func (s *GameplayModesService) ensureMultiRoomBasic(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	now int64,
) (*protocol.MultiRoomBasic, error) {
	basic, err := s.loadMultiRoomBasic(ctx, tx, accountID)
	if err != nil || basic != nil {
		return basic, err
	}
	protocolID, err := s.allocateProtocolID(tx)
	if err != nil {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO multi_room_basic_states
			(user_id, protocol_object_id, owner_multi_room_id, updated_at, revision)
		VALUES (?, ?, '', ?, 1)
	`, accountID, protocolID, now).Error; err != nil {
		return nil, err
	}
	return &protocol.MultiRoomBasic{Id: protocolID, OwnerMultiRoomId: ""}, nil
}

func (s *GameplayModesService) setMultiRoomOwnerBasic(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	ownerRoomID string,
	now int64,
) (*protocol.MultiRoomBasic, error) {
	basic, err := s.loadMultiRoomBasic(ctx, tx, accountID)
	if err != nil {
		return nil, err
	}
	if basic == nil {
		protocolID, err := s.allocateProtocolID(tx)
		if err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO multi_room_basic_states
				(user_id, protocol_object_id, owner_multi_room_id, updated_at, revision)
			VALUES (?, ?, ?, ?, 1)
		`, accountID, protocolID, ownerRoomID, now).Error; err != nil {
			return nil, err
		}
		return &protocol.MultiRoomBasic{Id: protocolID, OwnerMultiRoomId: ownerRoomID}, nil
	}
	if err := tx.WithContext(ctx).Exec(`
		UPDATE multi_room_basic_states
		SET owner_multi_room_id = ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ?
	`, ownerRoomID, now, accountID).Error; err != nil {
		return nil, err
	}
	basic.OwnerMultiRoomId = ownerRoomID
	return basic, nil
}

func (s *GameplayModesService) clearMultiRoomOwnerBasic(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	now int64,
) (*protocol.MultiRoomBasic, error) {
	basic, err := s.loadMultiRoomBasic(ctx, tx, accountID)
	if err != nil || basic == nil || basic.Id <= 0 {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		UPDATE multi_room_basic_states
		SET owner_multi_room_id = '', updated_at = ?, revision = revision + 1
		WHERE user_id = ?
	`, now, accountID).Error; err != nil {
		return nil, err
	}
	basic.OwnerMultiRoomId = ""
	return basic, nil
}

func (s *GameplayModesService) buildMultiRoomCreateResult(
	command protocol.CreateMultiRoomPayload,
	roomName, password, hashedID string,
	startDate, endDate time.Time,
	profile gameplayMultiRoomProfile,
) *protocol.MultiRoomCreateResult {
	information := &protocol.MultiRoomInformationResult{
		HashedMultiRoomId: hashedID,
		RoomName:          roomName,
		PlayMode:          command.PlayMode,
		JoinedMemberCount: 1,
		CanJoinMaxMember:  command.CanJoinMaxMember,
		StartDate:         startDate.UTC(),
		EndDate:           endDate.UTC(),
		LiveMasterId1:     command.LiveMasterId1,
		LiveMasterId2:     command.LiveMasterId2,
		LiveMasterId3:     command.LiveMasterId3,
		HasPassword:       password != "",
	}
	ranking := &protocol.MultiRoomRanking{
		UserId:         strconv.FormatInt(profile.PublicUserID, 10),
		Rank:           0,
		IsOwner:        true,
		UserProfile:    gameplayMultiRoomSharedProfile(profile),
		PartyInfo:      nil,
		NoteResult:     nil,
		Score:          nil,
		BestRecordDate: nil,
	}
	return &protocol.MultiRoomCreateResult{
		HashedMultiRoomId: hashedID,
		RoomDetail: &protocol.MultiRoomDetailResult{
			MultiRoomInformationResult: information,
			MultiRoomRankings:          []*protocol.MultiRoomRanking{ranking},
			IsFinished:                 false,
			Password:                   password,
		},
	}
}

func (s *GameplayModesService) CreateMultiRoom(
	ctx context.Context,
	accountID int64,
	request protocol.CreateMultiRoomPayload,
	requestID string,
) (*MultiRoomCreateOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	roomName := gameplayNormalizeRoomText(request.RoomName)
	if roomName == "" || gameplayTextElementCount(roomName) > 32 ||
		gameplayMultiRoomContainsNGWord(s.masterDB(), roomName) {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_name_invalid")
	}
	password := strings.TrimSpace(request.Password)
	if password != "" {
		if len(password) != 4 {
			return nil, gameplayError(http.StatusBadRequest, "multi_room_password_invalid")
		}
		for _, char := range []byte(password) {
			if char < '0' || char > '9' {
				return nil, gameplayError(http.StatusBadRequest, "multi_room_password_invalid")
			}
		}
	}
	switch request.CanJoinMaxMember {
	case 16, 32, 64, 128:
	default:
		return nil, gameplayError(http.StatusBadRequest, "multi_room_member_count_invalid")
	}
	if request.PlayMode != protocol.MultiRoomPlayModes_AchievementRate &&
		request.PlayMode != protocol.MultiRoomPlayModes_Score {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_play_mode_invalid")
	}
	now := s.nowTime()
	if err := gameplayValidateMultiRoomDates(request.StartDate, request.EndDate, now); err != nil {
		return nil, err
	}
	startDate := gameplayNormalizeClientDate(request.StartDate)
	endDate := gameplayNormalizeClientDate(request.EndDate)
	if _, err := s.validateMultiRoomLives(
		request.LiveMasterId1, request.LiveMasterId2, request.LiveMasterId3, now,
	); err != nil {
		return nil, err
	}
	requestHash := gameplayMultiRoomRequestHash(
		roomName, password, request.CanJoinMaxMember, startDate, endDate,
		request.PlayMode, request.LiveMasterId1, request.LiveMasterId2, request.LiveMasterId3,
	)
	requestKey := gameplayNormalizeMultiRoomRequestID(accountID, requestID)
	nowMs := now.UnixMilli()
	var outcome *MultiRoomCreateOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		if requestKey != nil {
			var replay struct {
				RequestHash []byte `gorm:"column:request_hash"`
				Response    []byte `gorm:"column:response_blob"`
			}
			result := tx.WithContext(ctx).Raw(`
				SELECT request_hash, response_blob FROM sys_idempotency_keys
				WHERE operation_type = ? AND request_key = ? AND status = 2
			`, gameplayMultiRoomOperationCreate, *requestKey).Scan(&replay)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected > 0 {
				if len(replay.RequestHash) == 0 || !bytes.Equal(replay.RequestHash, requestHash) ||
					len(replay.Response) == 0 {
					return gameplayError(http.StatusConflict, "multi_room_idempotency_conflict")
				}
				var createResult protocol.MultiRoomCreateResult
				if err := msgpack.Unmarshal(replay.Response, &createResult); err != nil {
					return err
				}
				basic, err := s.loadMultiRoomBasic(ctx, tx, accountID)
				if err != nil {
					return err
				}
				if basic == nil {
					return gameplayError(http.StatusInternalServerError, "multi_room_basic_missing")
				}
				outcome = &MultiRoomCreateOutcome{Result: &createResult, Basic: basic}
				return nil
			}
		}

		profile, err := s.multiRoomProfile(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if profile == nil || profile.PublicUserID <= 0 {
			return gameplayError(http.StatusBadRequest, "multi_room_owner_missing")
		}
		if err := tx.WithContext(ctx).Exec(`
			UPDATE multi_rooms
			SET released = true, updated_at = ?, revision = revision + 1
			WHERE owner_user_id = ? AND NOT released AND end_date <= ?
		`, nowMs, accountID, nowMs).Error; err != nil {
			return err
		}
		var activeCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_rooms
			WHERE owner_user_id = ? AND NOT released AND end_date > ?
		`, accountID, nowMs).Scan(&activeCount).Error; err != nil {
			return err
		}
		if activeCount > 0 {
			return gameplayError(http.StatusConflict, "multi_room_owner_active")
		}
		hashedID := ""
		for attempt := 0; attempt < 16; attempt++ {
			var randomBytes [gameplayMultiRoomPublicIDLength]byte
			if _, err := rand.Read(randomBytes[:]); err != nil {
				return err
			}
			value := make([]byte, gameplayMultiRoomPublicIDLength)
			for index, randomByte := range randomBytes {
				value[index] = gameplayMultiRoomAlphabet[int(randomByte)%len(gameplayMultiRoomAlphabet)]
			}
			candidate := string(value)
			var exists int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT COUNT(*) FROM multi_rooms WHERE hashed_multi_room_id = ?
			`, candidate).Scan(&exists).Error; err != nil {
				return err
			}
			if exists == 0 {
				hashedID = candidate
				break
			}
		}
		if hashedID == "" {
			return gameplayError(http.StatusInternalServerError, "multi_room_id_allocation_failed")
		}
		var roomID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO multi_rooms
				(hashed_multi_room_id, owner_user_id, room_name, password,
				 can_join_max_member, start_date, end_date, play_mode,
				 live_master_id_1, live_master_id_2, live_master_id_3,
				 released, joined_member_count, created_at, updated_at, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, false, 1, ?, ?, 1)
			RETURNING id
		`, hashedID, accountID, roomName, password, request.CanJoinMaxMember,
			startDate.UnixMilli(), endDate.UnixMilli(), int32(request.PlayMode),
			request.LiveMasterId1, request.LiveMasterId2, request.LiveMasterId3,
			nowMs, nowMs).Scan(&roomID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO multi_room_members (room_id, user_id, is_owner, joined_at)
			VALUES (?, ?, true, ?)
		`, roomID, accountID, nowMs).Error; err != nil {
			return err
		}
		basic, err := s.setMultiRoomOwnerBasic(ctx, tx, accountID, hashedID, nowMs)
		if err != nil {
			return err
		}
		createResult := s.buildMultiRoomCreateResult(
			request, roomName, password, hashedID, startDate, endDate, *profile,
		)
		if requestKey != nil {
			responseBlob, err := msgpack.Marshal(createResult)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO sys_idempotency_keys
					(user_id, operation_type, request_key, request_hash, status,
					 response_blob, created_at, completed_at)
				VALUES (?, ?, ?, ?, 2, ?, ?, ?)
			`, accountID, gameplayMultiRoomOperationCreate, *requestKey, requestHash,
				responseBlob, nowMs, nowMs).Error; err != nil {
				return err
			}
		}
		outcome = &MultiRoomCreateOutcome{Result: createResult, Basic: basic}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func (s *GameplayModesService) ListMultiRooms(
	ctx context.Context,
	accountID int64,
) (*MultiRoomListOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	now := s.nowMs()
	var outcome *MultiRoomListOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		expired := tx.WithContext(ctx).Exec(`
			UPDATE multi_rooms
			SET released = true, updated_at = ?, revision = revision + 1
			WHERE owner_user_id = ? AND NOT released AND end_date <= ?
		`, now, accountID, now)
		if expired.Error != nil {
			return expired.Error
		}
		var cleared *protocol.MultiRoomBasic
		if expired.RowsAffected > 0 {
			var err error
			cleared, err = s.clearMultiRoomOwnerBasic(ctx, tx, accountID, now)
			if err != nil {
				return err
			}
		}
		var rows []gameplayMultiRoomRow
		if err := tx.WithContext(ctx).Raw(`
			SELECT r.id, r.hashed_multi_room_id, r.owner_user_id, r.room_name,
			       r.password, r.can_join_max_member, r.start_date, r.end_date,
			       r.play_mode, r.live_master_id_1, r.live_master_id_2, r.live_master_id_3,
			       r.released, r.joined_member_count, r.created_at, r.updated_at,
			       (SELECT COUNT(*) FROM multi_room_members m WHERE m.room_id = r.id) AS joined_count
			FROM multi_rooms r
			WHERE NOT r.released AND r.end_date > ?
			ORDER BY CASE
				WHEN r.owner_user_id = ? THEN 0
				WHEN EXISTS (
					SELECT 1 FROM multi_room_members m
					WHERE m.room_id = r.id AND m.user_id = ?
				) THEN 1
				ELSE 2
			END, r.updated_at DESC, r.id DESC
			LIMIT ?
		`, now, accountID, accountID, gameplayMultiRoomListLimit).Scan(&rows).Error; err != nil {
			return err
		}
		rooms := make([]*protocol.MultiRoomInformationResult, 0, len(rows))
		for _, row := range rows {
			var joinedCount int32
			if err := tx.WithContext(ctx).Raw(`
				SELECT COUNT(*) FROM multi_room_members WHERE room_id = ?
			`, row.ID).Scan(&joinedCount).Error; err != nil {
				return err
			}
			rooms = append(rooms, gameplayMultiRoomInformation(row, joinedCount))
		}
		outcome = &MultiRoomListOutcome{Rooms: rooms, ClearedBasic: cleared}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func (s *GameplayModesService) SearchMultiRooms(
	ctx context.Context,
	accountID int64,
	hashedRoomID string,
	liveMasterID *int64,
) ([]*protocol.MultiRoomInformationResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedRoomID = strings.TrimSpace(hashedRoomID)
	now := s.nowMs()
	query := `
		SELECT r.id, r.hashed_multi_room_id, r.owner_user_id, r.room_name,
		       r.password, r.can_join_max_member, r.start_date, r.end_date,
		       r.play_mode, r.live_master_id_1, r.live_master_id_2, r.live_master_id_3,
		       r.released, r.joined_member_count, r.created_at, r.updated_at
		FROM multi_rooms r
		WHERE NOT r.released AND r.end_date > ?
	`
	args := []any{now}
	if hashedRoomID != "" {
		query += ` AND r.hashed_multi_room_id = ?`
		args = append(args, hashedRoomID)
	}
	if liveMasterID != nil && *liveMasterID > 0 {
		query += ` AND (r.live_master_id_1 = ? OR r.live_master_id_2 = ? OR r.live_master_id_3 = ?)`
		args = append(args, *liveMasterID, *liveMasterID, *liveMasterID)
	}
	query += `
		ORDER BY CASE
			WHEN r.owner_user_id = ? THEN 0
			WHEN EXISTS (
				SELECT 1 FROM multi_room_members m
				WHERE m.room_id = r.id AND m.user_id = ?
			) THEN 1
			ELSE 2
		END, r.updated_at DESC, r.id DESC
		LIMIT ?
	`
	args = append(args, accountID, accountID, gameplayMultiRoomSearchLimit)
	var rows []gameplayMultiRoomRow
	if err := s.c.DB.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.MultiRoomInformationResult, 0, len(rows))
	for _, row := range rows {
		var joinedCount int32
		if err := s.c.DB.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members WHERE room_id = ?
		`, row.ID).Scan(&joinedCount).Error; err != nil {
			return nil, err
		}
		out = append(out, gameplayMultiRoomInformation(row, joinedCount))
	}
	return out, nil
}

func gameplayMultiRoomRateString(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func gameplayMultiRoomMemberHasRecord(
	member gameplayMultiRoomMember,
	playMode protocol.MultiRoomPlayModes,
) bool {
	if playMode == protocol.MultiRoomPlayModes_Score {
		return member.BestScore != nil
	}
	return member.BestAchievementRate != nil
}

func gameplayMultiRoomMemberRank(
	members []gameplayMultiRoomMember,
	member gameplayMultiRoomMember,
	playMode protocol.MultiRoomPlayModes,
) int32 {
	rank := int32(1)
	for _, other := range members {
		if !gameplayMultiRoomMemberHasRecord(other, playMode) {
			continue
		}
		if playMode == protocol.MultiRoomPlayModes_Score {
			if other.BestScore != nil && member.BestScore != nil && *other.BestScore > *member.BestScore {
				rank++
			}
		} else if other.BestAchievementRate != nil && member.BestAchievementRate != nil &&
			*other.BestAchievementRate > *member.BestAchievementRate {
			rank++
		}
	}
	return rank
}

func (s *GameplayModesService) GetMultiRoomDetail(
	ctx context.Context,
	accountID int64,
	hashedRoomID string,
) (*protocol.MultiRoomDetailResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedRoomID = strings.TrimSpace(hashedRoomID)
	if hashedRoomID == "" {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_id_required")
	}
	var room gameplayMultiRoomRow
	result := s.c.DB.WithContext(ctx).Raw(`
		SELECT id, hashed_multi_room_id, owner_user_id, room_name,
		       password, can_join_max_member, start_date, end_date,
		       play_mode, live_master_id_1, live_master_id_2, live_master_id_3,
		       released, joined_member_count, created_at, updated_at
		FROM multi_rooms WHERE hashed_multi_room_id = ?
	`, hashedRoomID).Scan(&room)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	var members []gameplayMultiRoomMember
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, m.is_owner,
		       a.id AS user_id, a.public_user_id, p.display_name AS user_name,
		       p.trophy_master_id AS trophy_master_id_1,
		       p.trophy_master_id_2, p.trophy_master_id_3,
		       COALESCE(c.character_master_id, p.icon_master_id, 0) AS main_character_master_id,
		       COALESCE(c.level, 0) AS main_character_level,
		       COALESCE(c.display_awakening_status, false) AS character_display_awakening_status,
		       COALESCE(p.icon_frame_master_id, 0) AS icon_frame_master_id,
		       ur.best_score, ur.best_achievement_rate, COALESCE(ur.challenge_count, 0) AS challenge_count,
		       ur.best_recorded_at, COALESCE(ur.perfect_star, 0) AS perfect_star,
		       COALESCE(ur.perfect, 0) AS perfect, COALESCE(ur.great, 0) AS great,
		       COALESCE(ur.good, 0) AS good, COALESCE(ur.bad, 0) AS bad,
		       COALESCE(ur.miss, 0) AS miss
		FROM multi_room_members m
		JOIN auth_accounts a ON a.id = m.user_id
		JOIN user_profiles p ON p.user_id = m.user_id
		LEFT JOIN character_instances c
		  ON c.user_id = m.user_id AND c.protocol_object_id = p.main_u_character_id
		LEFT JOIN multi_room_user_results ur
		  ON ur.room_id = m.room_id AND ur.user_id = m.user_id
		WHERE m.room_id = ?
		ORDER BY m.is_owner DESC, m.joined_at, m.id
	`, room.ID).Scan(&members).Error; err != nil {
		return nil, err
	}
	playMode := protocol.MultiRoomPlayModes(room.PlayMode)
	sort.SliceStable(members, func(i, j int) bool {
		left, right := members[i], members[j]
		leftHas, rightHas := gameplayMultiRoomMemberHasRecord(left, playMode),
			gameplayMultiRoomMemberHasRecord(right, playMode)
		if leftHas != rightHas {
			return leftHas
		}
		if leftHas {
			leftRank := gameplayMultiRoomMemberRank(members, left, playMode)
			rightRank := gameplayMultiRoomMemberRank(members, right, playMode)
			if leftRank != rightRank {
				return leftRank < rightRank
			}
		}
		if left.IsOwner != right.IsOwner {
			return left.IsOwner
		}
		return left.AccountID < right.AccountID
	})
	rankings := make([]*protocol.MultiRoomRanking, 0, len(members))
	for _, member := range members {
		hasRecord := gameplayMultiRoomMemberHasRecord(member, playMode)
		rank := int32(0)
		if hasRecord {
			rank = gameplayMultiRoomMemberRank(members, member, playMode)
		}
		var score *int64
		var rate *string
		if playMode == protocol.MultiRoomPlayModes_Score {
			score = member.BestScore
		} else if member.BestAchievementRate != nil {
			value := gameplayMultiRoomRateString(*member.BestAchievementRate)
			rate = &value
		}
		var bestRecordDate *time.Time
		if member.BestRecordedAt != nil {
			value := time.UnixMilli(*member.BestRecordedAt).UTC()
			bestRecordDate = &value
		}
		var note *protocol.NoteResult
		if hasRecord {
			note = &protocol.NoteResult{
				PerfectStar: member.PerfectStar, Perfect: member.Perfect, Great: member.Great,
				Good: member.Good, Bad: member.Bad, Miss: member.Miss,
			}
		}
		rankings = append(rankings, &protocol.MultiRoomRanking{
			UserId:                            strconv.FormatInt(member.PublicUserID, 10),
			Rank:                              rank,
			IsOwner:                           member.IsOwner,
			Score:                             score,
			TotalAchievementRatePercentRecord: rate,
			BestRecordChallengeCount:          member.ChallengeCount,
			BestRecordDate:                    bestRecordDate,
			UserProfile:                       gameplayMultiRoomSharedProfile(member.gameplayMultiRoomProfile),
			PartyInfo:                         nil,
			NoteResult:                        note,
		})
	}
	password := ""
	if room.OwnerUserID == accountID {
		password = room.Password
	}
	return &protocol.MultiRoomDetailResult{
		MultiRoomInformationResult: gameplayMultiRoomInformation(room, room.JoinedMemberCount),
		MultiRoomRankings:          rankings,
		IsFinished:                 room.Released || room.EndDate <= s.nowMs(),
		Password:                   password,
	}, nil
}

func (s *GameplayModesService) JoinMultiRoom(
	ctx context.Context,
	accountID int64,
	request protocol.JoinMultiRoomPayload,
) (*MultiRoomJoinOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedID := strings.TrimSpace(request.HashedRoomId)
	if hashedID == "" {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_id_required")
	}
	now := s.nowMs()
	var outcome *MultiRoomJoinOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var room gameplayMultiRoomRow
		result := tx.WithContext(ctx).Raw(`
			SELECT id, hashed_multi_room_id, owner_user_id, room_name,
			       password, can_join_max_member, start_date, end_date,
			       play_mode, live_master_id_1, live_master_id_2, live_master_id_3,
			       released, joined_member_count, created_at, updated_at
			FROM multi_rooms
			WHERE hashed_multi_room_id = ? AND NOT released AND end_date > ?
		`, hashedID, now).Scan(&room)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinNotFound}
			return nil
		}
		var memberCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members WHERE room_id = ?
		`, room.ID).Scan(&memberCount).Error; err != nil {
			return err
		}
		var already int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members WHERE room_id = ? AND user_id = ?
		`, room.ID, accountID).Scan(&already).Error; err != nil {
			return err
		}
		if already > 0 {
			basic, err := s.ensureMultiRoomBasic(ctx, tx, accountID, now)
			if err != nil {
				return err
			}
			outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinAlreadyJoined, Basic: basic}
			return nil
		}
		if room.Password != "" && room.Password != strings.TrimSpace(request.Password) {
			outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinWrongPassword}
			return nil
		}
		if memberCount >= int64(room.CanJoinMaxMember) {
			outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinFull}
			return nil
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO multi_room_members (room_id, user_id, is_owner, joined_at)
			VALUES (?, ?, false, ?)
		`, room.ID, accountID, now).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			UPDATE multi_rooms
			SET joined_member_count = joined_member_count + 1,
			    updated_at = ?, revision = revision + 1
			WHERE id = ?
		`, now, room.ID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			DELETE FROM multi_room_invites WHERE room_id = ? AND invitee_user_id = ?
		`, room.ID, accountID).Error; err != nil {
			return err
		}
		basic, err := s.ensureMultiRoomBasic(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		outcome = &MultiRoomJoinOutcome{Status: MultiRoomJoinSuccess, Basic: basic}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func (s *GameplayModesService) ReleaseMultiRoom(
	ctx context.Context,
	accountID int64,
	hashedRoomID string,
) (*MultiRoomReleaseOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedRoomID = strings.TrimSpace(hashedRoomID)
	if hashedRoomID == "" {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_id_required")
	}
	now := s.nowMs()
	var outcome *MultiRoomReleaseOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var room gameplayMultiRoomRow
		result := tx.WithContext(ctx).Raw(`
			SELECT id, owner_user_id, released FROM multi_rooms
			WHERE hashed_multi_room_id = ?
		`, hashedRoomID).Scan(&room)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			outcome = &MultiRoomReleaseOutcome{Status: MultiRoomReleaseNotFound}
			return nil
		}
		if room.OwnerUserID != accountID {
			outcome = &MultiRoomReleaseOutcome{Status: MultiRoomReleaseNotOwner}
			return nil
		}
		if !room.Released {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE multi_rooms
				SET released = true, updated_at = ?, revision = revision + 1
				WHERE id = ?
			`, now, room.ID).Error; err != nil {
				return err
			}
		}
		cleared, err := s.clearMultiRoomOwnerBasic(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		outcome = &MultiRoomReleaseOutcome{
			Status: MultiRoomReleaseSuccess, ClearedBasic: cleared,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func (s *GameplayModesService) ResignMultiRoom(
	ctx context.Context,
	accountID int64,
	hashedRoomID string,
) (*MultiRoomResignationOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	hashedRoomID = strings.TrimSpace(hashedRoomID)
	if hashedRoomID == "" {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_id_required")
	}
	now := s.nowMs()
	var outcome *MultiRoomResignationOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var room gameplayMultiRoomRow
		result := tx.WithContext(ctx).Raw(`
			SELECT id, owner_user_id FROM multi_rooms WHERE hashed_multi_room_id = ?
		`, hashedRoomID).Scan(&room)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			outcome = &MultiRoomResignationOutcome{Status: MultiRoomResignationNotFound}
			return nil
		}
		if room.OwnerUserID == accountID {
			outcome = &MultiRoomResignationOutcome{Status: MultiRoomResignationOwnerMustRelease}
			return nil
		}
		var memberCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members
			WHERE room_id = ? AND user_id = ? AND NOT is_owner
		`, room.ID, accountID).Scan(&memberCount).Error; err != nil {
			return err
		}
		if memberCount == 0 {
			outcome = &MultiRoomResignationOutcome{Status: MultiRoomResignationNotMember}
			return nil
		}
		if err := tx.WithContext(ctx).Exec(`
			DELETE FROM multi_room_members
			WHERE room_id = ? AND user_id = ? AND NOT is_owner
		`, room.ID, accountID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			UPDATE multi_rooms
			SET joined_member_count = GREATEST(1, joined_member_count - 1),
			    updated_at = ?, revision = revision + 1
			WHERE id = ? AND joined_member_count > 1
		`, now, room.ID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			DELETE FROM multi_room_invites WHERE room_id = ? AND invitee_user_id = ?
		`, room.ID, accountID).Error; err != nil {
			return err
		}
		outcome = &MultiRoomResignationOutcome{Status: MultiRoomResignationSuccess}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func (s *GameplayModesService) InviteMultiRoom(
	ctx context.Context,
	accountID int64,
	hashedUserIDs []string,
) (*MultiRoomInviteOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	targets := make([]string, 0, len(hashedUserIDs))
	for _, target := range hashedUserIDs {
		if strings.TrimSpace(target) != "" {
			targets = append(targets, strings.TrimSpace(target))
		}
	}
	if len(targets) == 0 || len(targets) > gameplayMultiRoomInviteLimit {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_invite_targets_invalid")
	}
	now := s.nowMs()
	var outcome *MultiRoomInviteOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var roomID int64
		roomResult := tx.WithContext(ctx).Raw(`
			SELECT r.id
			FROM multi_room_members m
			JOIN multi_rooms r ON r.id = m.room_id
			WHERE m.user_id = ? AND NOT r.released AND r.end_date > ?
			ORDER BY m.is_owner DESC, r.created_at DESC
			LIMIT 1
		`, accountID, now).Scan(&roomID)
		if roomResult.Error != nil {
			return roomResult.Error
		}
		if roomResult.RowsAffected == 0 {
			outcome = &MultiRoomInviteOutcome{Status: MultiRoomInviteNoActiveRoom}
			return nil
		}
		var acceptedIDs []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT CASE
				WHEN f.lower_user_id = ? THEN f.higher_user_id
				ELSE f.lower_user_id
			END AS friend_id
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
		`, accountID, FriendshipStatusAccepted, accountID, accountID,
			accountID, accountID, accountID, accountID).Scan(&acceptedIDs).Error; err != nil {
			return err
		}
		accepted := make(map[int64]bool, len(acceptedIDs))
		for _, id := range acceptedIDs {
			accepted[id] = true
		}
		publicIDs := make([]int64, 0, len(targets))
		seenPublic := make(map[int64]bool, len(targets))
		for _, raw := range targets {
			publicID, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || publicID <= 0 || seenPublic[publicID] {
				continue
			}
			seenPublic[publicID] = true
			publicIDs = append(publicIDs, publicID)
		}
		var accountIDs []int64
		if len(publicIDs) > 0 {
			if err := tx.WithContext(ctx).Raw(`
				SELECT id FROM auth_accounts
				WHERE public_user_id IN ? AND status = 0 AND id <> ?
			`, publicIDs, accountID).Scan(&accountIDs).Error; err != nil {
				return err
			}
		}
		var existingInvites []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT invitee_user_id FROM multi_room_invites WHERE room_id = ?
		`, roomID).Scan(&existingInvites).Error; err != nil {
			return err
		}
		var existingMembers []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT user_id FROM multi_room_members WHERE room_id = ?
		`, roomID).Scan(&existingMembers).Error; err != nil {
			return err
		}
		excluded := make(map[int64]bool, len(existingInvites)+len(existingMembers))
		for _, id := range existingInvites {
			excluded[id] = true
		}
		for _, id := range existingMembers {
			excluded[id] = true
		}
		invited := int32(0)
		for _, targetID := range accountIDs {
			if !accepted[targetID] || excluded[targetID] {
				continue
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO multi_room_invites
					(room_id, inviter_user_id, invitee_user_id, created_at)
				VALUES (?, ?, ?, ?)
			`, roomID, accountID, targetID, now).Error; err != nil {
				return err
			}
			invited++
		}
		outcome = &MultiRoomInviteOutcome{
			Status: MultiRoomInviteSuccess, InvitedCount: invited,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func (s *GameplayModesService) GetJoinedMultiRooms(
	ctx context.Context,
	accountID int64,
) ([]*protocol.MultiRoomJoinnedResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	now := s.nowMs()
	var rows []struct {
		RoomID        int64    `gorm:"column:room_id"`
		HashedID      string   `gorm:"column:hashed_multi_room_id"`
		RoomName      string   `gorm:"column:room_name"`
		Password      string   `gorm:"column:password"`
		CanJoinMax    int32    `gorm:"column:can_join_max_member"`
		StartDate     int64    `gorm:"column:start_date"`
		EndDate       int64    `gorm:"column:end_date"`
		PlayMode      int32    `gorm:"column:play_mode"`
		LiveMasterID1 int64    `gorm:"column:live_master_id_1"`
		LiveMasterID2 *int64   `gorm:"column:live_master_id_2"`
		LiveMasterID3 *int64   `gorm:"column:live_master_id_3"`
		JoinedCount   int32    `gorm:"column:joined_count"`
		MyScore       *int64   `gorm:"column:my_score"`
		MyAchievement *float64 `gorm:"column:my_achievement_rate"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT r.id AS room_id, r.hashed_multi_room_id, r.room_name,
		       r.password, r.can_join_max_member, r.start_date, r.end_date,
		       r.play_mode, r.live_master_id_1, r.live_master_id_2, r.live_master_id_3,
		       (SELECT COUNT(*) FROM multi_room_members cm WHERE cm.room_id = r.id) AS joined_count,
		       ur.best_score AS my_score, ur.best_achievement_rate AS my_achievement_rate
		FROM multi_room_members m
		JOIN multi_rooms r ON r.id = m.room_id
		LEFT JOIN multi_room_user_results ur
		  ON ur.room_id = r.id AND ur.user_id = m.user_id
		WHERE m.user_id = ? AND NOT m.is_owner
		  AND NOT r.released AND r.end_date > ?
		ORDER BY r.start_date, r.id
	`, accountID, now).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.MultiRoomJoinnedResult, 0, len(rows))
	for _, row := range rows {
		playMode := protocol.MultiRoomPlayModes(row.PlayMode)
		hasRecord := (playMode == protocol.MultiRoomPlayModes_Score && row.MyScore != nil) ||
			(playMode == protocol.MultiRoomPlayModes_AchievementRate && row.MyAchievement != nil)
		myRank := int32(0)
		if hasRecord {
			var higher int64
			query := `
				SELECT COUNT(*) FROM multi_room_user_results
				WHERE room_id = ? AND best_score > ?
			`
			args := []any{row.RoomID, *row.MyScore}
			if playMode == protocol.MultiRoomPlayModes_AchievementRate {
				query = `
					SELECT COUNT(*) FROM multi_room_user_results
					WHERE room_id = ? AND best_achievement_rate > ?
				`
				args = []any{row.RoomID, *row.MyAchievement}
			}
			if err := s.c.DB.WithContext(ctx).Raw(query, args...).Scan(&higher).Error; err != nil {
				return nil, err
			}
			myRank = int32(higher + 1)
		}
		room := gameplayMultiRoomRow{
			ID: row.RoomID, HashedID: row.HashedID, RoomName: row.RoomName,
			Password: row.Password, CanJoinMaxMember: row.CanJoinMax,
			StartDate: row.StartDate, EndDate: row.EndDate, PlayMode: row.PlayMode,
			LiveMasterID1: row.LiveMasterID1, LiveMasterID2: row.LiveMasterID2,
			LiveMasterID3: row.LiveMasterID3,
		}
		var myScore *int64
		if playMode == protocol.MultiRoomPlayModes_Score {
			myScore = row.MyScore
		}
		var myRate *string
		if playMode == protocol.MultiRoomPlayModes_AchievementRate && row.MyAchievement != nil {
			value := gameplayMultiRoomRateString(*row.MyAchievement)
			myRate = &value
		}
		out = append(out, &protocol.MultiRoomJoinnedResult{
			MyRank:                              myRank,
			MyScore:                             myScore,
			MyTotalAchievementRatePercentRecord: myRate,
			MultiRoomInformationResult:          gameplayMultiRoomInformation(room, row.JoinedCount),
		})
	}
	return out, nil
}

func (s *GameplayModesService) GetInvitedMultiRooms(
	ctx context.Context,
	accountID int64,
) ([]*protocol.MultiRoomInvitedResult, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	now := s.nowMs()
	var rows []struct {
		OwnerUserName string `gorm:"column:owner_user_name"`
		RoomID        int64  `gorm:"column:room_id"`
		HashedID      string `gorm:"column:hashed_multi_room_id"`
		RoomName      string `gorm:"column:room_name"`
		Password      string `gorm:"column:password"`
		CanJoinMax    int32  `gorm:"column:can_join_max_member"`
		StartDate     int64  `gorm:"column:start_date"`
		EndDate       int64  `gorm:"column:end_date"`
		PlayMode      int32  `gorm:"column:play_mode"`
		LiveMasterID1 int64  `gorm:"column:live_master_id_1"`
		LiveMasterID2 *int64 `gorm:"column:live_master_id_2"`
		LiveMasterID3 *int64 `gorm:"column:live_master_id_3"`
		JoinedCount   int32  `gorm:"column:joined_count"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(`
		SELECT p.display_name AS owner_user_name, r.id AS room_id,
		       r.hashed_multi_room_id, r.room_name, r.password,
		       r.can_join_max_member, r.start_date, r.end_date, r.play_mode,
		       r.live_master_id_1, r.live_master_id_2, r.live_master_id_3,
		       (SELECT COUNT(*) FROM multi_room_members cm WHERE cm.room_id = r.id) AS joined_count
		FROM multi_room_invites i
		JOIN multi_rooms r ON r.id = i.room_id
		JOIN user_profiles p ON p.user_id = r.owner_user_id
		WHERE i.invitee_user_id = ? AND NOT r.released AND r.end_date > ?
		  AND NOT EXISTS (
			SELECT 1 FROM multi_room_members m
			WHERE m.room_id = r.id AND m.user_id = ?
		  )
		ORDER BY i.created_at DESC, i.id DESC
	`, accountID, now, accountID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.MultiRoomInvitedResult, 0, len(rows))
	for _, row := range rows {
		room := gameplayMultiRoomRow{
			ID: row.RoomID, HashedID: row.HashedID, RoomName: row.RoomName,
			Password: row.Password, CanJoinMaxMember: row.CanJoinMax,
			StartDate: row.StartDate, EndDate: row.EndDate, PlayMode: row.PlayMode,
			LiveMasterID1: row.LiveMasterID1, LiveMasterID2: row.LiveMasterID2,
			LiveMasterID3: row.LiveMasterID3,
		}
		out = append(out, &protocol.MultiRoomInvitedResult{
			OwnerUserName:              row.OwnerUserName,
			MultiRoomInformationResult: gameplayMultiRoomInformation(room, row.JoinedCount),
		})
	}
	return out, nil
}

func (s *GameplayModesService) SettleMultiRoomLiveResult(
	ctx context.Context,
	request MultiRoomLiveSettlement,
) error {
	if request.AccountID <= 0 {
		return gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if request.RoomID <= 0 || request.LiveMasterID <= 0 || request.Score < 0 {
		return gameplayError(http.StatusBadRequest, "multi_room_result_invalid")
	}
	now := request.CompletedAtMs
	if now <= 0 {
		now = s.nowMs()
	}
	return s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var room struct {
			PlayMode      int32  `gorm:"column:play_mode"`
			LiveMasterID1 int64  `gorm:"column:live_master_id_1"`
			LiveMasterID2 *int64 `gorm:"column:live_master_id_2"`
			LiveMasterID3 *int64 `gorm:"column:live_master_id_3"`
		}
		result := tx.WithContext(ctx).Raw(`
			SELECT play_mode, live_master_id_1, live_master_id_2, live_master_id_3
			FROM multi_rooms WHERE id = ?
		`, request.RoomID).Scan(&room)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gameplayError(http.StatusNotFound, "multi_room_not_found")
		}
		var memberCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members WHERE room_id = ? AND user_id = ?
		`, request.RoomID, request.AccountID).Scan(&memberCount).Error; err != nil {
			return err
		}
		if memberCount == 0 {
			return gameplayError(http.StatusBadRequest, "multi_room_not_member")
		}
		validLive := request.LiveMasterID == room.LiveMasterID1 ||
			(room.LiveMasterID2 != nil && request.LiveMasterID == *room.LiveMasterID2) ||
			(room.LiveMasterID3 != nil && request.LiveMasterID == *room.LiveMasterID3)
		if !validLive {
			return gameplayError(http.StatusBadRequest, "multi_room_live_invalid")
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO multi_room_attempt_live_results
				(room_id, user_id, live_master_id, score, achievement_rate,
				 perfect_star, perfect, great, good, bad, miss, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (room_id, user_id, live_master_id)
			DO UPDATE SET score = EXCLUDED.score,
				achievement_rate = EXCLUDED.achievement_rate,
				perfect_star = EXCLUDED.perfect_star,
				perfect = EXCLUDED.perfect,
				great = EXCLUDED.great,
				good = EXCLUDED.good,
				bad = EXCLUDED.bad,
				miss = EXCLUDED.miss,
				updated_at = EXCLUDED.updated_at
		`, request.RoomID, request.AccountID, request.LiveMasterID, request.Score,
			request.AchievementRate, request.PerfectStar, request.Perfect, request.Great,
			request.Good, request.Bad, request.Miss, now).Error; err != nil {
			return err
		}
		requiredCount := 1
		if room.LiveMasterID2 != nil && *room.LiveMasterID2 > 0 {
			requiredCount++
		}
		if room.LiveMasterID3 != nil && *room.LiveMasterID3 > 0 {
			requiredCount++
		}
		var attempts []struct {
			Score           int64   `gorm:"column:score"`
			AchievementRate float64 `gorm:"column:achievement_rate"`
			PerfectStar     int32   `gorm:"column:perfect_star"`
			Perfect         int32   `gorm:"column:perfect"`
			Great           int32   `gorm:"column:great"`
			Good            int32   `gorm:"column:good"`
			Bad             int32   `gorm:"column:bad"`
			Miss            int32   `gorm:"column:miss"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT score, achievement_rate, perfect_star, perfect, great, good, bad, miss
			FROM multi_room_attempt_live_results
			WHERE room_id = ? AND user_id = ?
		`, request.RoomID, request.AccountID).Scan(&attempts).Error; err != nil {
			return err
		}
		if len(attempts) < requiredCount {
			return nil
		}
		var aggregate struct {
			Score           int64
			AchievementRate float64
			PerfectStar     int32
			Perfect         int32
			Great           int32
			Good            int32
			Bad             int32
			Miss            int32
		}
		for _, attempt := range attempts {
			aggregate.Score += attempt.Score
			aggregate.AchievementRate += attempt.AchievementRate
			aggregate.PerfectStar += attempt.PerfectStar
			aggregate.Perfect += attempt.Perfect
			aggregate.Great += attempt.Great
			aggregate.Good += attempt.Good
			aggregate.Bad += attempt.Bad
			aggregate.Miss += attempt.Miss
		}
		var current struct {
			BestScore           *int64   `gorm:"column:best_score"`
			BestAchievementRate *float64 `gorm:"column:best_achievement_rate"`
		}
		currentResult := tx.WithContext(ctx).Raw(`
			SELECT best_score, best_achievement_rate
			FROM multi_room_user_results WHERE room_id = ? AND user_id = ?
		`, request.RoomID, request.AccountID).Scan(&current)
		if currentResult.Error != nil {
			return currentResult.Error
		}
		improved := currentResult.RowsAffected == 0
		if !improved {
			if protocol.MultiRoomPlayModes(room.PlayMode) == protocol.MultiRoomPlayModes_Score {
				improved = current.BestScore == nil || aggregate.Score > *current.BestScore
			} else {
				improved = current.BestAchievementRate == nil ||
					aggregate.AchievementRate > *current.BestAchievementRate
			}
		}
		if currentResult.RowsAffected == 0 {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO multi_room_user_results
					(room_id, user_id, best_score, best_achievement_rate, challenge_count,
					 best_recorded_at, perfect_star, perfect, great, good, bad, miss,
					 updated_at, revision)
				VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, 1)
			`, request.RoomID, request.AccountID, aggregate.Score, aggregate.AchievementRate,
				now, aggregate.PerfectStar, aggregate.Perfect, aggregate.Great,
				aggregate.Good, aggregate.Bad, aggregate.Miss, now).Error; err != nil {
				return err
			}
		} else if improved {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE multi_room_user_results
				SET best_score = ?, best_achievement_rate = ?, challenge_count = challenge_count + 1,
				    best_recorded_at = ?, perfect_star = ?, perfect = ?, great = ?, good = ?,
				    bad = ?, miss = ?, updated_at = ?, revision = revision + 1
				WHERE room_id = ? AND user_id = ?
			`, aggregate.Score, aggregate.AchievementRate, now, aggregate.PerfectStar,
				aggregate.Perfect, aggregate.Great, aggregate.Good, aggregate.Bad,
				aggregate.Miss, now, request.RoomID, request.AccountID).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE multi_room_user_results
				SET challenge_count = challenge_count + 1, updated_at = ?, revision = revision + 1
				WHERE room_id = ? AND user_id = ?
			`, now, request.RoomID, request.AccountID).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Exec(`
			DELETE FROM multi_room_attempt_live_results
			WHERE room_id = ? AND user_id = ?
		`, request.RoomID, request.AccountID).Error; err != nil {
			return err
		}
		return nil
	})
}

type LeaguePartySettlement struct {
	AccountID         int64
	LeagueMasterID    int64
	Score             int64
	Difficulty        protocol.MusicDifficulties
	PartySnapshotJSON string
	CompletedAtMs     int64
}

type LeagueSettlementResult struct {
	Result  *protocol.LeagueResult
	Rewards []*protocol.ReceivedThing
	Updates []protocol.IDataObjectUnion
}

func (s *GameplayModesService) attachLeagueSnapshotProtocolIDs(
	ctx context.Context,
	tx *gorm.DB,
	enrollment *gameplayLeagueEnrollment,
	snapshot *gameplayLeagueSnapshot,
) (*gameplayLeagueSnapshot, error) {
	if snapshot == nil {
		return nil, nil
	}
	var previous struct {
		ProtocolObjectID      int64   `json:"ProtocolObjectId"`
		SlotProtocolObjectIDs []int64 `json:"SlotProtocolObjectIds"`
	}
	hasPrevious := false
	if enrollment.StateJSON != nil && strings.TrimSpace(*enrollment.StateJSON) != "" {
		var parsed struct {
			ProtocolObjectID      int64   `json:"ProtocolObjectId"`
			SlotProtocolObjectIDs []int64 `json:"SlotProtocolObjectIds"`
		}
		if err := json.Unmarshal([]byte(*enrollment.StateJSON), &parsed); err == nil {
			previous = parsed
			hasPrevious = true
		}
	}
	partyID := int64(0)
	if hasPrevious && previous.ProtocolObjectID > 0 {
		partyID = previous.ProtocolObjectID
	} else {
		var err error
		partyID, err = s.allocateProtocolID(tx)
		if err != nil {
			return nil, err
		}
	}
	slotIDs := make([]int64, 5)
	if hasPrevious && len(previous.SlotProtocolObjectIDs) == 5 {
		for index, id := range previous.SlotProtocolObjectIDs {
			if id <= 0 {
				slotIDs = nil
				break
			}
			slotIDs[index] = id
		}
	}
	if len(slotIDs) != 5 {
		slotIDs = make([]int64, 5)
		for index := range slotIDs {
			id, err := s.allocateProtocolID(tx)
			if err != nil {
				return nil, err
			}
			slotIDs[index] = id
		}
	}
	copySnapshot := *snapshot
	copySnapshot.Version = 2
	copySnapshot.ProtocolObjectID = partyID
	copySnapshot.SlotProtocolObjectIDs = slotIDs
	return &copySnapshot, nil
}

func (s *GameplayModesService) leagueHighScoreUpdates(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	enrollment *gameplayLeagueEnrollment,
	snapshot *gameplayLeagueSnapshot,
	bestScore int64,
) ([]protocol.IDataObjectUnion, error) {
	if snapshot == nil || snapshot.ProtocolObjectID <= 0 ||
		len(snapshot.SlotProtocolObjectIDs) != 5 || len(snapshot.Slots) != 5 {
		return []protocol.IDataObjectUnion{}, nil
	}
	var userName string
	if err := tx.WithContext(ctx).Raw(`
		SELECT display_name FROM user_profiles WHERE user_id = ?
	`, accountID).Scan(&userName).Error; err != nil {
		return nil, err
	}
	slots := make([]*protocol.LeagueHighScorePartySlot, 0, 5)
	orderedSlots := append([]*protocol.LeaguePartySlotResult(nil), snapshot.Slots...)
	sort.SliceStable(orderedSlots, func(i, j int) bool {
		return orderedSlots[i].Position < orderedSlots[j].Position
	})
	for index, source := range orderedSlots {
		status := &protocol.Status{}
		if source.CurrentStatus != nil {
			status.Vocal = source.CurrentStatus.Vocal
			status.Expression = source.CurrentStatus.Expression
			status.Concentration = source.CurrentStatus.Concentration
			status.TotalStatus = status.Vocal + status.Expression + status.Concentration
		}
		slots = append(slots, &protocol.LeagueHighScorePartySlot{
			Id:                              snapshot.SlotProtocolObjectIDs[index],
			LeagueHighScorePartyId:          snapshot.ProtocolObjectID,
			Position:                        source.Position,
			CharacterMasterId:               source.CharacterMasterId,
			CharacterLevel:                  source.CharacterLevel,
			PosterMasterId:                  source.PosterMasterId,
			PosterLevel:                     source.PosterLevel,
			PosterBreakthroughPhase:         source.PosterBreakthroughPhase,
			AccessoryMasterId:               source.AccessoryMasterId,
			AccessoryLevel:                  source.AccessoryLevel,
			CurrentStatus:                   status,
			CharacterTalentStage:            source.CharacterTalentStage,
			CharacterAwakeningPhase:         source.CharacterAwakeningPhase,
			CharacterDisplayAwakeningStatus: source.CharacterDisplayAwakeningStatus,
		})
	}
	party := &protocol.LeagueHighScoreParty{
		Id:             snapshot.ProtocolObjectID,
		LeagueMasterId: enrollment.LeagueMasterID,
		HighScore:      bestScore,
		ClassType:      enrollment.ClassType,
		Difficulty:     snapshot.Difficulty,
		LeagueGroupId:  enrollment.GroupID,
		Slots:          slots,
		UserName:       userName,
		ActingAbility:  snapshot.ActingAbility,
		LeaderPosition: snapshot.LeaderPosition,
	}
	updates := make([]protocol.IDataObjectUnion, 0, 6)
	updates = append(updates, protocol.IDataObjectUnion{Value: party})
	for _, slot := range slots {
		updates = append(updates, protocol.IDataObjectUnion{Value: slot})
	}
	return updates, nil
}

func (s *GameplayModesService) SettleLeague(
	ctx context.Context,
	request LeaguePartySettlement,
) (*LeagueSettlementResult, error) {
	if request.AccountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if request.Score < 0 {
		return nil, gameplayError(http.StatusBadRequest, "league_score_invalid")
	}
	md := s.masterDB()
	league, err := gameplayFindLeagueMaster(md, request.LeagueMasterID)
	if err != nil {
		return nil, err
	}
	completedAt := request.CompletedAtMs
	if completedAt <= 0 {
		completedAt = s.nowMs()
	}
	var outcome *LeagueSettlementResult
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		enrollment, err := s.ensureLeagueEnrollment(ctx, tx, request.AccountID, league, completedAt)
		if err != nil {
			return err
		}
		class, err := gameplayLeagueClassDefinition(md, league, enrollment.ClassType)
		if err != nil {
			return err
		}
		var beforeRank *int32
		if enrollment.BestScore != nil {
			score := *enrollment.BestScore
			rank, err := s.leagueRankForScore(
				ctx, tx, enrollment.LeagueMasterID, enrollment.GroupID, score,
			)
			if err != nil {
				return err
			}
			beforeRank = &rank
		}
		isNewBest := enrollment.BestScore == nil || request.Score > *enrollment.BestScore
		var snapshot *gameplayLeagueSnapshot
		if isNewBest {
			if strings.TrimSpace(request.PartySnapshotJSON) != "" {
				var parsed gameplayLeagueSnapshot
				if err := json.Unmarshal([]byte(request.PartySnapshotJSON), &parsed); err != nil ||
					len(parsed.Slots) != 5 {
					return gameplayError(http.StatusInternalServerError, "league_party_snapshot_invalid")
				}
				snapshot = &parsed
			}
			if snapshot != nil {
				if request.Difficulty != protocol.MusicDifficulties_None {
					snapshot.Difficulty = request.Difficulty
				}
				snapshot, err = s.attachLeagueSnapshotProtocolIDs(ctx, tx, enrollment, snapshot)
				if err != nil {
					return err
				}
			}
		}
		bestScore := request.Score
		if enrollment.BestScore != nil && request.Score <= *enrollment.BestScore {
			bestScore = *enrollment.BestScore
		}
		var snapshotJSON *string
		if snapshot != nil {
			encoded, err := json.Marshal(snapshot)
			if err != nil {
				return err
			}
			value := string(encoded)
			snapshotJSON = &value
		}
		if err := tx.WithContext(ctx).Exec(`
			UPDATE league_states
			SET play_count = play_count + 1,
			    score = CASE WHEN best_score IS NULL OR ? > best_score THEN ? ELSE best_score END,
			    best_score = CASE WHEN best_score IS NULL OR ? > best_score THEN ? ELSE best_score END,
			    state_json = CASE WHEN best_score IS NULL OR ? > best_score
			                      THEN ?::jsonb ELSE state_json END,
			    participated_at = COALESCE(participated_at, ?),
			    updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND league_master_id = ?
			  AND season_key = ? AND group_id = ?
		`, request.Score, request.Score, request.Score, request.Score, request.Score,
			snapshotJSON, completedAt, completedAt, request.AccountID, league.Id,
			enrollment.SeasonKey, enrollment.GroupID).Error; err != nil {
			return err
		}
		enrollment.BestScore = &bestScore
		if enrollment.ParticipatedAt == nil {
			enrollment.ParticipatedAt = &completedAt
		}
		afterRank, err := s.leagueRankForScore(
			ctx, tx, enrollment.LeagueMasterID, enrollment.GroupID, bestScore,
		)
		if err != nil {
			return err
		}
		borders, err := s.calculateLeagueBorders(ctx, tx, enrollment, class)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{
			Value: &protocol.LeagueGroupMember{
				LeagueGroupId:  enrollment.GroupID,
				LeagueMasterId: enrollment.LeagueMasterID,
				BestScore:      enrollment.BestScore,
			},
		}}
		if isNewBest && snapshot != nil {
			highScoreUpdates, err := s.leagueHighScoreUpdates(
				ctx, tx, request.AccountID, enrollment, snapshot, bestScore,
			)
			if err != nil {
				return err
			}
			updates = append(updates, highScoreUpdates...)
		}
		playRewards := gameplayLeaguePlayRewards(md, league.Id)
		grantUpdates, _, err := s.grantRewards(
			ctx, tx, request.AccountID, playRewards, completedAt, 0,
		)
		if err != nil {
			return err
		}
		updates = append(updates, grantUpdates...)
		countingStart := gameplayMasterJstInstant(league.CountingStartAt)
		displayEnd := gameplayMasterJstInstant(league.DisplayEndAt)
		completedTime := time.UnixMilli(completedAt).UTC()
		outcome = &LeagueSettlementResult{
			Result: &protocol.LeagueResult{
				BeforeGroupRanking:    beforeRank,
				AfterGroupRanking:     afterRank,
				LowestUpBorderScore:   borders.UpScore,
				LowestKeepBorderScore: borders.KeepScore,
				EnrolledGroupNumber:   enrollment.GroupNumber,
				IsInCounting:          !completedTime.Before(countingStart) && completedTime.Before(displayEnd),
			},
			Rewards: gameplayReceivedThings(playRewards),
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

type TripleCastSettlementParty struct {
	Order            int32
	SourcePartyOrder int32
	Score            int64
	LeaderPosition   int32
}

type TripleCastPartySettlement struct {
	AccountID          int64
	TripleCastMasterID int64
	TotalScore         int64
	Difficulty         protocol.MusicDifficulties
	CompletedAtMs      int64
	Parties            []TripleCastSettlementParty
}

type TripleCastSettlementResult struct {
	Result      *protocol.LeagueResult
	IsHighScore bool
	Updates     []protocol.IDataObjectUnion
}

func (s *GameplayModesService) tripleCastGroupRankForScore(
	ctx context.Context,
	tx *gorm.DB,
	masterID, groupID int64,
	classType protocol.LeagueClassTypes,
	score int64,
) (int32, error) {
	var count int64
	err := tx.WithContext(ctx).Raw(`
		SELECT COUNT(*)
		FROM triple_cast_group_members m
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
		  AND COALESCE(b.current_class_type, ?) = ?
		  AND m.best_score IS NOT NULL AND m.best_score > ?
	`, masterID, groupID, int32(protocol.LeagueClassTypes_Rookie),
		int32(classType), score).Scan(&count).Error
	return int32(count + 1), err
}

func (s *GameplayModesService) settleTripleCastHighScoreParties(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	master *protocol.TripleCastMaster,
	parties []TripleCastSettlementParty,
	difficulty protocol.MusicDifficulties,
	now int64,
) ([]protocol.IDataObjectUnion, error) {
	updates := make([]protocol.IDataObjectUnion, 0, 24)
	md := s.masterDB()
	for _, settlementParty := range parties {
		var sourceParty struct {
			ID             int64 `gorm:"column:id"`
			LeaderPosition int32 `gorm:"column:leader_position"`
		}
		result := tx.WithContext(ctx).Raw(`
			SELECT id, leader_position FROM triple_cast_parties
			WHERE user_id = ? AND party_order = ?
		`, accountID, settlementParty.SourcePartyOrder).Scan(&sourceParty)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected == 0 {
			return nil, gameplayError(http.StatusBadRequest, "triple_cast_source_party_missing")
		}
		var sourceSlots []struct {
			Position                int32  `gorm:"column:position"`
			CharacterMasterID       int64  `gorm:"column:character_master_id"`
			CharacterLevel          int32  `gorm:"column:character_level"`
			CharacterTalentStage    int32  `gorm:"column:character_talent_stage"`
			CharacterAwakeningPhase int32  `gorm:"column:character_awakening_phase"`
			DisplayAwakeningStatus  bool   `gorm:"column:display_awakening_status"`
			PosterMasterID          *int64 `gorm:"column:poster_master_id"`
			PosterLevel             *int32 `gorm:"column:poster_level"`
			PosterBreakthroughPhase *int32 `gorm:"column:poster_breakthrough_phase"`
			AccessoryMasterID       *int64 `gorm:"column:accessory_master_id"`
			AccessoryLevel          *int32 `gorm:"column:accessory_level"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT ts.position, c.character_master_id, c.level AS character_level,
			       c.talent_stage AS character_talent_stage,
			       c.awakening_level AS character_awakening_phase,
			       c.display_awakening_status,
			       pi.poster_master_id, pi.level AS poster_level,
			       pi.breakthrough_phase AS poster_breakthrough_phase,
			       ai.accessory_master_id, ai.level AS accessory_level
			FROM triple_cast_party_slots ts
			JOIN character_instances c
			  ON c.id = ts.character_instance_id AND c.user_id = ?
			LEFT JOIN poster_instances pi
			  ON pi.id = ts.poster_instance_id AND pi.user_id = ?
			LEFT JOIN accessory_instances ai
			  ON ai.id = ts.accessory_instance_id AND ai.user_id = ?
			WHERE ts.party_id = ?
			ORDER BY ts.position
		`, accountID, accountID, accountID, sourceParty.ID).Scan(&sourceSlots).Error; err != nil {
			return nil, err
		}
		if len(sourceSlots) != 5 {
			return nil, gameplayError(http.StatusBadRequest, "triple_cast_source_party_invalid")
		}
		leaderPosition := settlementParty.LeaderPosition
		if leaderPosition < 1 || leaderPosition > 5 {
			leaderPosition = sourceParty.LeaderPosition
		}
		if leaderPosition < 1 || leaderPosition > 5 {
			leaderPosition = 1
		}
		partyProtocolID, err := s.allocateProtocolID(tx)
		if err != nil {
			return nil, err
		}
		type mappedSlot struct {
			protocolSlot *protocol.TripleCastHighScorePartySlot
			status       protocol.Status
			msgpack      []byte
		}
		mappedSlots := make([]mappedSlot, 0, 5)
		actingAbility := int32(0)
		for _, slot := range sourceSlots {
			status := gameplayBuildAuditionStatus(md, slot.CharacterMasterID, slot.CharacterLevel)
			protocolStatus := protocol.Status{
				Concentration: status.Concentration,
				Expression:    status.Expression,
				Vocal:         status.Vocal,
				TotalStatus:   status.TotalStatus,
			}
			encoded, err := msgpack.Marshal(protocolStatus)
			if err != nil {
				return nil, err
			}
			slotProtocolID, err := s.allocateProtocolID(tx)
			if err != nil {
				return nil, err
			}
			mappedSlots = append(mappedSlots, mappedSlot{
				protocolSlot: &protocol.TripleCastHighScorePartySlot{
					Id:                              slotProtocolID,
					TripleCastHighScorePartyId:      partyProtocolID,
					Position:                        slot.Position,
					CharacterMasterId:               slot.CharacterMasterID,
					CharacterLevel:                  slot.CharacterLevel,
					PosterMasterId:                  slot.PosterMasterID,
					PosterLevel:                     slot.PosterLevel,
					PosterBreakthroughPhase:         slot.PosterBreakthroughPhase,
					AccessoryMasterId:               slot.AccessoryMasterID,
					AccessoryLevel:                  slot.AccessoryLevel,
					CurrentStatus:                   &protocolStatus,
					CharacterTalentStage:            slot.CharacterTalentStage,
					CharacterAwakeningPhase:         slot.CharacterAwakeningPhase,
					CharacterDisplayAwakeningStatus: slot.DisplayAwakeningStatus,
				},
				status:  protocolStatus,
				msgpack: encoded,
			})
			actingAbility += protocolStatus.TotalStatus
		}
		var internalPartyID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO triple_cast_high_score_parties
				(user_id, protocol_object_id, triple_cast_master_id, group_order,
				 source_party_order, high_score, acting_ability, leader_position,
				 difficulty, created_at, updated_at, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
			RETURNING id
		`, accountID, partyProtocolID, master.Id, settlementParty.Order,
			settlementParty.SourcePartyOrder, settlementParty.Score, actingAbility,
			leaderPosition, int32(difficulty), now, now).Scan(&internalPartyID).Error; err != nil {
			return nil, err
		}
		for _, mapped := range mappedSlots {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_high_score_party_slots
					(high_score_party_id, protocol_object_id, position, character_master_id,
					 character_level, poster_master_id, poster_level, poster_breakthrough_phase,
					 accessory_master_id, accessory_level, current_status_msgpack,
					 character_talent_stage, character_awakening_phase,
					 character_display_awakening_status, created_at, updated_at, revision)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
			`, internalPartyID, mapped.protocolSlot.Id, mapped.protocolSlot.Position,
				mapped.protocolSlot.CharacterMasterId, mapped.protocolSlot.CharacterLevel,
				mapped.protocolSlot.PosterMasterId, mapped.protocolSlot.PosterLevel,
				mapped.protocolSlot.PosterBreakthroughPhase, mapped.protocolSlot.AccessoryMasterId,
				mapped.protocolSlot.AccessoryLevel, mapped.msgpack,
				mapped.protocolSlot.CharacterTalentStage, mapped.protocolSlot.CharacterAwakeningPhase,
				mapped.protocolSlot.CharacterDisplayAwakeningStatus, now, now).Error; err != nil {
				return nil, err
			}
		}
		protocolSlots := make([]*protocol.TripleCastHighScorePartySlot, 0, 5)
		for _, mapped := range mappedSlots {
			protocolSlots = append(protocolSlots, mapped.protocolSlot)
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.TripleCastHighScoreParty{
			Id:                 partyProtocolID,
			TripleCastMasterId: master.Id,
			Order:              settlementParty.Order,
			HighScore:          settlementParty.Score,
			Slots:              protocolSlots,
			ActingAbility:      actingAbility,
			LeaderPosition:     leaderPosition,
			Difficulty:         difficulty,
		}})
		for _, slot := range protocolSlots {
			updates = append(updates, protocol.IDataObjectUnion{Value: slot})
		}
	}
	return updates, nil
}

func (s *GameplayModesService) SettleTripleCast(
	ctx context.Context,
	request TripleCastPartySettlement,
) (*TripleCastSettlementResult, error) {
	if request.AccountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	master, err := gameplayFindTripleCastMaster(s.masterDB(), request.TripleCastMasterID)
	if err != nil {
		return nil, err
	}
	schedule := s.findTripleCastSchedule(request.TripleCastMasterID)
	if schedule == nil {
		return nil, gameplayError(http.StatusBadRequest, "triple_cast_schedule_invalid")
	}
	completedAt := request.CompletedAtMs
	if completedAt <= 0 {
		completedAt = s.nowMs()
	}
	var outcome *TripleCastSettlementResult
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var membership struct {
			GroupID         int64  `gorm:"column:triple_cast_group_id"`
			GroupNumber     int32  `gorm:"column:group_number"`
			ProtocolGroupID int64  `gorm:"column:protocol_group_id"`
			BestScore       *int64 `gorm:"column:best_score"`
		}
		memberResult := tx.WithContext(ctx).Raw(`
			SELECT triple_cast_group_id, group_number, protocol_group_id, best_score
			FROM triple_cast_group_members
			WHERE user_id = ? AND triple_cast_master_id = ?
		`, request.AccountID, request.TripleCastMasterID).Scan(&membership)
		if memberResult.Error != nil {
			return memberResult.Error
		}
		if memberResult.RowsAffected == 0 {
			return gameplayError(http.StatusBadRequest, "triple_cast_membership_missing")
		}
		var classType int32
		if err := tx.WithContext(ctx).Raw(`
			SELECT COALESCE(
				(SELECT current_class_type FROM triple_cast_user_basics WHERE user_id = ?),
				?
			)
		`, request.AccountID, int32(protocol.LeagueClassTypes_Rookie)).Scan(&classType).Error; err != nil {
			return err
		}
		parties := append([]TripleCastSettlementParty(nil), request.Parties...)
		if len(parties) == 0 {
			var basic struct {
				PartyOrder1 *int32 `gorm:"column:party_order_1"`
				PartyOrder2 *int32 `gorm:"column:party_order_2"`
				PartyOrder3 *int32 `gorm:"column:party_order_3"`
			}
			if err := tx.WithContext(ctx).Raw(`
				SELECT party_order_1, party_order_2, party_order_3
				FROM triple_cast_user_basics WHERE user_id = ?
			`, request.AccountID).Scan(&basic).Error; err != nil {
				return err
			}
			if basic.PartyOrder1 == nil || basic.PartyOrder2 == nil || basic.PartyOrder3 == nil {
				return gameplayError(http.StatusBadRequest, "triple_cast_party_selection_invalid")
			}
			orders := []int32{*basic.PartyOrder1, *basic.PartyOrder2, *basic.PartyOrder3}
			for order, sourceOrder := range orders {
				score := int64(0)
				if order == 0 {
					score = request.TotalScore
				}
				parties = append(parties, TripleCastSettlementParty{
					Order: int32(order), SourcePartyOrder: sourceOrder, Score: score, LeaderPosition: 1,
				})
			}
		}
		if len(parties) != 3 {
			return gameplayError(http.StatusBadRequest, "triple_cast_party_scores_invalid")
		}
		seenOrders := make(map[int32]bool, 3)
		totalScore := int64(0)
		for _, party := range parties {
			if party.Order < 0 || party.Order > 2 || party.Score < 0 ||
				party.SourcePartyOrder < 0 || party.SourcePartyOrder > 11 || seenOrders[party.Order] {
				return gameplayError(http.StatusBadRequest, "triple_cast_party_scores_invalid")
			}
			seenOrders[party.Order] = true
			totalScore += party.Score
		}
		if request.TotalScore > 0 && request.TotalScore != totalScore {
			return gameplayError(http.StatusBadRequest, "triple_cast_total_score_invalid")
		}
		sort.Slice(parties, func(i, j int) bool { return parties[i].Order < parties[j].Order })
		class := protocol.LeagueClassTypes(classType)
		var beforeRank *int32
		if membership.BestScore != nil {
			rank, err := s.tripleCastGroupRankForScore(
				ctx, tx, master.Id, membership.GroupID, class, *membership.BestScore,
			)
			if err != nil {
				return err
			}
			beforeRank = &rank
		}
		isHighScore := membership.BestScore == nil || totalScore > *membership.BestScore
		bestScore := totalScore
		if membership.BestScore != nil && totalScore <= *membership.BestScore {
			bestScore = *membership.BestScore
		}
		updates := make([]protocol.IDataObjectUnion, 0, 30)
		if isHighScore {
			if err := tx.WithContext(ctx).Exec(`
				DELETE FROM triple_cast_high_score_parties
				WHERE user_id = ? AND triple_cast_master_id = ?
			`, request.AccountID, master.Id).Error; err != nil {
				return err
			}
			partyUpdates, err := s.settleTripleCastHighScoreParties(
				ctx, tx, request.AccountID, master, parties, request.Difficulty, completedAt,
			)
			if err != nil {
				return err
			}
			updates = append(updates, partyUpdates...)
			if err := tx.WithContext(ctx).Exec(`
				UPDATE triple_cast_group_members
				SET best_score = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND triple_cast_master_id = ?
			`, totalScore, completedAt, request.AccountID, master.Id).Error; err != nil {
				return err
			}
		}
		groupProtocolID := membership.GroupID
		if membership.ProtocolGroupID > 0 {
			groupProtocolID = membership.ProtocolGroupID
		}
		updates = append([]protocol.IDataObjectUnion{{
			Value: &protocol.TripleCastGroupMember{
				TripleCastGroupId:  groupProtocolID,
				TripleCastMasterId: master.Id,
				BestScore:          &bestScore,
			},
		}}, updates...)
		afterRank, err := s.tripleCastGroupRankForScore(
			ctx, tx, master.Id, membership.GroupID, class, bestScore,
		)
		if err != nil {
			return err
		}
		var scores []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT m.best_score
			FROM triple_cast_group_members m
			LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
			WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
			  AND COALESCE(b.current_class_type, ?) = ?
			  AND m.best_score IS NOT NULL
		`, master.Id, membership.GroupID, int32(protocol.LeagueClassTypes_Rookie),
			int32(class)).Scan(&scores).Error; err != nil {
			return err
		}
		borders := gameplayCalculateTripleCastBorders(s.masterDB(), master, class, scores)
		completedTime := time.UnixMilli(completedAt).UTC()
		outcome = &TripleCastSettlementResult{
			Result: &protocol.LeagueResult{
				BeforeGroupRanking:    beforeRank,
				AfterGroupRanking:     afterRank,
				LowestUpBorderScore:   borders.UpScore,
				LowestKeepBorderScore: borders.KeepScore,
				EnrolledGroupNumber:   membership.GroupNumber,
				IsInCounting: !completedTime.Before(schedule.CountingStartAt) &&
					completedTime.Before(schedule.DisplayEndAt),
			},
			IsHighScore: isHighScore,
			Updates:     updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}
