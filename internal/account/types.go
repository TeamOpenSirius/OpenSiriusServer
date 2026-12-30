// Package account implements the Account, Login, Player, Profiles, and
// Environment/Maintenance vertical slices.
package account

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/xerr"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Account Constants and Errors ///////////////////

// Account status values persisted in auth_accounts.
const (
	AccountStatusNormal  int32 = 0
	AccountStatusDeleted int32 = 1
	AccountStatusBanned  int32 = 2
)

// Credential and session constants shared by account flows.
const (
	credentialTypeLoginToken int32 = 1
	credentialTypeProvider   int32 = 2

	sessionTTL          = 30 * 24 * time.Hour
	confirmationCodeTTL = 10 * time.Minute
	takeoverPBKDF2Iters = 210000
	currencyTypeJewel   = int32(1)
	currencyTypeCoin    = int32(2)
)

// Player stamina recovery constants shared by Player routes.
const (
	MaxPlayerStaminaRecoveryTimes    = int32(20)
	playerStaminaRecoveryJewelCost   = int64(60)
	playerStaminaRecoverySystemLimit = int32(3000)

	newUserInitialStamina  = int32(200)
	defaultPlayerRankLimit = int32(50)
)

// Account-domain sentinel errors preserved for handler and caller matching.
var (
	ErrAccountBanned    = errors.New("account_banned")
	ErrAccountNotFound  = errors.New("account_not_found")
	ErrInvalidBirthDate = errors.New("invalid_birth_date")
)

/////////////////// Service Types and Hooks ///////////////////

// DomainError carries an HTTP status code and machine-readable reason.
type DomainError struct {
	StatusCode int
	Reason     string
}

// Error returns the domain rejection reason.
func (e *DomainError) Error() string {
	if e == nil {
		return ""
	}
	return e.Reason
}

// Hooks injects cross-domain callbacks into account flows to avoid import cycles.
type Hooks struct {
	// EnsureInitialized ensures the account's initial user data rows exist.
	EnsureInitialized func(ctx context.Context, accountID int64) error
	// ReconcileMissionProgress upserts mission progress values inside the active transaction.
	ReconcileMissionProgress func(
		ctx context.Context,
		db *gorm.DB,
		userID int64,
		progressMap map[int64]int64,
		nowMs int64,
	) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error)
}

// Service implements account, login, player, profile, and environment operations.
type Service struct {
	*deps.Deps
	hooks Hooks
}

// NewService constructs an account Service with shared dependencies and hooks.
func NewService(d *deps.Deps, hooks Hooks) *Service {
	return &Service{Deps: d, hooks: hooks}
}

/////////////////// Service Helpers ///////////////////

// GetCurrentUser returns the protocol User object for the authenticated account.
func (s *Service) GetCurrentUser(ctx context.Context, accountID int64) (*protocol.User, error) {
	var profile model.UserProfile
	if err := s.DB.WithContext(ctx).First(&profile, "user_id = ?", accountID).Error; err != nil {
		return nil, err
	}
	var wallets []model.AssetWallet
	if err := s.DB.WithContext(ctx).Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
		return nil, err
	}
	var account model.AuthAccount
	if err := s.DB.WithContext(ctx).Select("public_user_id").First(&account, accountID).Error; err != nil {
		return nil, err
	}
	user := ToProtocolUser(&profile, wallets)
	user.Id = account.PublicUserID
	user.HashUserId = strconv.FormatInt(account.PublicUserID, 10)
	return user, nil
}

// masterDB returns the currently loaded MasterData snapshot, if available.
func (s *Service) masterDB() *protocol.MasterDatabase {
	if s == nil || s.Deps == nil || s.MasterData == nil {
		return nil
	}
	return s.MasterData.Current()
}

// ensureInitialized lazily initializes accounts that have no characters yet.
func (s *Service) ensureInitialized(ctx context.Context, accountID int64) error {
	var characterCount int64
	if err := s.DB.WithContext(ctx).Table("character_instances").
		Where("user_id = ?", accountID).
		Count(&characterCount).Error; err != nil {
		return err
	}
	if characterCount > 0 {
		return nil
	}
	if s.hooks.EnsureInitialized == nil {
		return nil
	}
	return s.hooks.EnsureInitialized(ctx, accountID)
}

// reconcileMissionProgress invokes the injected mission reconciliation callback.
func (s *Service) reconcileMissionProgress(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	progressMap map[int64]int64,
	nowMs int64,
) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	if s.hooks.ReconcileMissionProgress == nil {
		return nil, nil, nil
	}
	return s.hooks.ReconcileMissionProgress(ctx, tx, accountID, progressMap, nowMs)
}

// domainErrorStatus extracts a DomainError status or falls back through xerr.
func domainErrorStatus(err error, fallback int) int {
	var de *DomainError
	if errors.As(err, &de) && de != nil && de.StatusCode > 0 {
		return de.StatusCode
	}
	return xerr.StatusCodeOf(err, fallback)
}

// protocolUserWithoutBalances projects a User with deprecated balances zeroed.
func protocolUserWithoutBalances(profile *model.UserProfile, wallets []model.AssetWallet, publicUserID int64) *protocol.User {
	user := ToProtocolUser(profile, wallets)
	user.Id = publicUserID
	user.HashUserId = strconv.FormatInt(publicUserID, 10)
	user.PaidJewel = 0
	user.FreeJewel = 0
	user.Coin = 0
	return user
}

// protocolCurrency builds the protocol Currency projection from asset wallets.
func protocolCurrency(profileID int64, wallets []model.AssetWallet) *protocol.Currency {
	var coin, freeJewel, paidJewel int64
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeCoin:
			coin = wallet.FreeAmount
		case currencyTypeJewel:
			freeJewel += wallet.FreeAmount
			paidJewel += wallet.PaidAmount
		}
	}
	return &protocol.Currency{
		Id:        profileID,
		Coin:      int32(coin),
		FreeJewel: int32(freeJewel),
		PaidJewel: int32(paidJewel),
	}
}

// playerStaminaRecoveryAmount returns the stamina restored by the next jewel recovery.
func playerStaminaRecoveryAmount(index int32) int64 {
	switch {
	case index <= 0:
		return 0
	case index <= 3:
		return 240
	case index <= 6:
		return 200
	default:
		return 150
	}
}

// maxStaminaForRank returns the stamina cap for the supplied player rank.
func maxStaminaForRank(md *protocol.MasterDatabase, rank int32) int32 {
	maxStamina := int32(100)
	if md != nil && md.PlayerRankMaster != nil {
		if row, ok := md.PlayerRankMaster.Find(rank); ok && row.MaxStamina > 0 {
			return row.MaxStamina
		}
	}
	return maxStamina
}

// resolvePiStamina resolves effective stamina and its restoration timestamp.
func resolvePiStamina(storedCurrent, maximum int32, storedMaxRestoredAt, nowMs int64) (int32, int64) {
	const interval = int64(80 * 1000)
	if storedCurrent >= maximum {
		return storedCurrent, nowMs
	}
	if storedMaxRestoredAt <= nowMs {
		return maximum, nowMs
	}
	remaining := storedMaxRestoredAt - nowMs
	missing := (remaining + interval - 1) / interval
	cur := int64(maximum) - missing
	if cur < 0 {
		cur = 0
	}
	if cur > int64(maximum) {
		cur = int64(maximum)
	}
	return int32(cur), storedMaxRestoredAt
}

// nullablePositive converts a positive identifier to a pointer.
func nullablePositive(value int64) *int64 {
	if value <= 0 {
		return nil
	}
	return &value
}

// newPrefixedToken creates a URL-safe random token with a prefix.
func newPrefixedToken(prefix string, nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return prefix + "_" + base64.RawURLEncoding.EncodeToString(b)
}

// newHexToken creates a random hex token.
func newHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newUUIDv4 creates a random RFC 4122 version 4 UUID string.
func newUUIDv4() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// randomDigits creates a random numeric string of the requested length.
func randomDigits(n int) string {
	const digits = "0123456789"
	out := make([]byte, n)
	max := big.NewInt(int64(len(digits)))
	for i := range out {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			out[i] = '0'
			continue
		}
		out[i] = digits[v.Int64()]
	}
	return string(out)
}

/////////////////// Profile Mission Helpers ///////////////////

// profileMissionStatusCleared is the mission_progress status for a cleared mission.
const profileMissionStatusCleared = int32(2)

// profileMissionRow is a persisted mission_progress row used during profile reconciliation.
type profileMissionRow struct {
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

// loadProfileMissionRows loads all mission progress rows for the account in database order.
func loadProfileMissionRows(ctx context.Context, tx *gorm.DB, accountID int64) ([]profileMissionRow, error) {
	var rows []profileMissionRow
	err := tx.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id,
		        updated_at, revision
		 FROM mission_progress WHERE user_id = ?`,
		accountID,
	).Scan(&rows).Error
	return rows, err
}

// loadTouchedProfileMissionRows loads only the touched mission rows in database order.
func loadTouchedProfileMissionRows(ctx context.Context, tx *gorm.DB, accountID int64, touched map[int64]bool) ([]profileMissionRow, error) {
	if len(touched) == 0 {
		return []profileMissionRow{}, nil
	}
	ids := make([]int64, 0, len(touched))
	for id := range touched {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	pgArray := "{" + strings.Join(parts, ",") + "}"
	var rows []profileMissionRow
	err := tx.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id,
		        updated_at, revision
		 FROM mission_progress WHERE user_id = ? AND mission_master_id = ANY(?::bigint[])`,
		accountID, pgArray,
	).Scan(&rows).Error
	return rows, err
}

// missionMasterActive reports whether the mission master's time window is active.
func missionMasterActive(master protocol.MissionMaster, now time.Time) bool {
	if !master.StartDate.IsZero() && now.Before(master.StartDate) {
		return false
	}
	if !master.EndDate.IsZero() && !now.Before(master.EndDate) {
		return false
	}
	return true
}

// sortedProfileMissionStages returns the mission's positive goal stages in order.
func sortedProfileMissionStages(master *protocol.MissionMaster) []*protocol.MissionStageMaster {
	stages := make([]*protocol.MissionStageMaster, 0, len(master.Stages))
	for _, stage := range master.Stages {
		if stage != nil && stage.Id > 0 && stage.StageGoalValue > 0 {
			stages = append(stages, stage)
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

// findProfileMissionStageIndex returns the index of stageID in stages.
func findProfileMissionStageIndex(stages []*protocol.MissionStageMaster, stageID int64) int {
	for index, stage := range stages {
		if stage.Id == stageID {
			return index
		}
	}
	return -1
}

// profileMissionRowIsCleared reports whether a mission row is cleared or claimed.
func profileMissionRowIsCleared(row profileMissionRow) bool {
	return row.Status >= profileMissionStatusCleared || row.ClaimedAt != nil
}

// profileMissionRowCompleted reports whether a row satisfies its current stage goal.
func profileMissionRowCompleted(row profileMissionRow, master *protocol.MissionMaster) bool {
	if row.ClaimedAt != nil {
		return true
	}
	stages := sortedProfileMissionStages(master)
	stageIndex := findProfileMissionStageIndex(stages, row.CurrentStageMasterID)
	return row.Status >= profileMissionStatusCleared && stageIndex >= 0 &&
		stages[stageIndex].StageGoalValue > 0 &&
		row.Progress >= stages[stageIndex].StageGoalValue
}

// profileMissionToProtocol converts a mission_progress row to its protocol projection.
func profileMissionToProtocol(row *profileMissionRow) *protocol.Mission {
	protoID := row.ProtocolObjectID
	if protoID <= 0 {
		protoID = row.MissionMasterID
	}
	isCleared := row.Status >= profileMissionStatusCleared || row.ClaimedAt != nil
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
