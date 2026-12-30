package poster

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/character"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Service Dependencies and Results ///////////////////

// Service implements poster and accessory progression, sales, and story flows.
type Service struct {
	d     *deps.Deps
	chars *character.Service
	hooks Hooks
}

// Hooks injects cross-domain event-mission reconciliation callbacks into poster flows.
type Hooks struct {
	// ReconcileMissionProgress upserts mission progress values inside the active transaction.
	ReconcileMissionProgress func(
		ctx context.Context,
		db *gorm.DB,
		userID int64,
		progressMap map[int64]int64,
		nowMs int64,
	) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error)
}

func (s *Service) reconcileMissionProgress(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	progressMap map[int64]int64,
	nowMs int64,
) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	if s.hooks.ReconcileMissionProgress == nil {
		return nil, nil, reject(500, "mission_reconcile_unavailable")
	}
	return s.hooks.ReconcileMissionProgress(ctx, tx, userID, progressMap, nowMs)
}

// New constructs a poster Service with the supplied dependencies and hooks.
func New(d *deps.Deps, hooks Hooks) *Service {
	charSvc := character.New(d, character.Hooks{
		ReconcileMissionProgress: hooks.ReconcileMissionProgress,
	})
	return &Service{d: d, chars: charSvc, hooks: hooks}
}

// Result carries a protocol payload and mutated IDataObject updates, deletes, and effects.
type Result[T any] struct {
	Payload T
	Updates []protocol.IDataObjectUnion
	Deletes []*protocol.DeletedDataObject
	Effects []any
}

const (
	maxAccessorySellBatch       = 100
	maximumAccessoryIncrease    = 24
	accessoryLimitType          = 11
	photoLimitType              = 10
	lifetimePeriodKey           = "lifetime"
	inferiorAccessorySaleItemID = int64(130081)
	superiorAccessorySaleItemID = int64(130082)

	currencyTypeJewel = int32(1)
	currencyTypeCoin  = int32(2)
)

var (
	errInventoryInvalid  = errors.New("invalid inventory request")
	errInventoryNotFound = errors.New("inventory entity not found")
	errInventoryConflict = errors.New("inventory update conflict")
	unixNow              = func() time.Time { return time.Now() }
)

/////////////////// Row and Ledger Models ///////////////////

type posterRow struct {
	ID                           int64 `gorm:"column:id"`
	UserID                       int64 `gorm:"column:user_id"`
	PosterMasterID               int64 `gorm:"column:poster_master_id"`
	Level                        int32 `gorm:"column:level"`
	Experience                   int64 `gorm:"column:experience"`
	Released                     bool  `gorm:"column:released"`
	Locked                       bool  `gorm:"column:locked"`
	Favorite                     bool  `gorm:"column:favorite"`
	AlternativeImagePattern      int32 `gorm:"column:alternative_image_pattern"`
	ReleasedEpisode              int32 `gorm:"column:released_episode"`
	BreakthroughPhase            int32 `gorm:"column:breakthrough_phase"`
	ItemConsumeBreakthroughCount int32 `gorm:"column:item_consume_breakthrough_count"`
	AcquiredAt                   int64 `gorm:"column:acquired_at"`
	UpdatedAt                    int64 `gorm:"column:updated_at"`
	Revision                     int64 `gorm:"column:revision"`
}

type accessoryRow struct {
	ID                int64  `gorm:"column:id"`
	UserID            int64  `gorm:"column:user_id"`
	AccessoryMasterID int64  `gorm:"column:accessory_master_id"`
	Level             int32  `gorm:"column:level"`
	Experience        int64  `gorm:"column:experience"`
	Locked            bool   `gorm:"column:locked"`
	Favorite          bool   `gorm:"column:favorite"`
	AcquiredAt        int64  `gorm:"column:acquired_at"`
	UpdatedAt         int64  `gorm:"column:updated_at"`
	Revision          int64  `gorm:"column:revision"`
	EffectIDsMsgpack  []byte `gorm:"column:effect_ids_msgpack"`
}

type walletRow struct {
	UserID           int64 `gorm:"column:user_id"`
	CurrencyType     int32 `gorm:"column:currency_type"`
	CurrencyMasterID int64 `gorm:"column:currency_master_id"`
	PaidAmount       int64 `gorm:"column:paid_amount"`
	FreeAmount       int64 `gorm:"column:free_amount"`
}

type ledgerEntry struct {
	ResourceType     int32
	ResourceMasterID int64
	PaidDelta        int64
	FreeDelta        int64
	QuantityDelta    int64
	BalanceAfter     *int64
}

/////////////////// Core Utilities and Clock Access ///////////////////

type domainError struct {
	reason string
	status int
}

func (e *domainError) Error() string   { return e.reason }
func (e *domainError) HTTPStatus() int { return e.status }

func reject(status int, reason string) error {
	return &domainError{reason: reason, status: status}
}

func (s *Service) nowMs() int64 {
	if s.d != nil && s.d.Clock != nil {
		return s.d.Clock.NowUTC().UnixMilli()
	}
	return timeNowUnixMilli()
}

func (s *Service) nowTime() time.Time {
	if s.d != nil && s.d.Clock != nil {
		return s.d.Clock.NowUTC()
	}
	return unixNow().UTC()
}

func (s *Service) masterData() (*protocol.MasterDatabase, error) {
	if s.d == nil || s.d.MasterData == nil {
		return nil, reject(500, "master_data_unavailable")
	}
	md := s.d.MasterData.Current()
	if md == nil {
		return nil, reject(500, "master_data_unavailable")
	}
	return md, nil
}

/////////////////// Item and Currency Ledger Helpers ///////////////////

func (s *Service) grantItemStack(
	ctx context.Context,
	tx *gorm.DB,
	userID, itemMasterID, quantity, nowMs int64,
) (*protocol.Item, error) {
	if itemMasterID <= 0 || quantity <= 0 {
		return nil, reject(400, "invalid_item")
	}
	if err := s.addItemStack(ctx, tx, userID, int32(protocol.ThingTypes_Item), itemMasterID, quantity, nowMs); err != nil {
		return nil, err
	}
	stock, err := s.chars.ReadItemStock(ctx, tx, userID, itemMasterID)
	if err != nil {
		return nil, err
	}
	return &protocol.Item{
		Id:           itemMasterID,
		ItemMasterId: itemMasterID,
		Stock:        int32(stock),
	}, nil
}

// addItemStack inserts or increments a user's item stack inside the active transaction.
func (s *Service) addItemStack(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	itemType int32,
	itemMasterID, quantity, nowMs int64,
) error {
	if itemMasterID <= 0 || quantity <= 0 {
		return fmt.Errorf("invalid item grant item_type=%d item_master_id=%d quantity=%d", itemType, itemMasterID, quantity)
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_item_stacks (
			user_id, item_type, item_master_id, quantity,
			acquired_at, updated_at, revision, protocol_object_id
		) VALUES (?, ?, ?, ?, ?, ?, 1, 0)
		ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
			quantity = asset_item_stacks.quantity + EXCLUDED.quantity,
			updated_at = EXCLUDED.updated_at,
			revision = asset_item_stacks.revision + 1
	`, userID, itemType, itemMasterID, quantity, nowMs, nowMs).Error
}

func (s *Service) lockWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
) (*walletRow, error) {
	var rows []walletRow
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Table("asset_wallets").
		Select("user_id, currency_type, currency_master_id, paid_amount, free_amount").
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyType).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, reject(409, "insufficient_currency")
	}
	return &rows[0], nil
}

func (s *Service) readCurrencyUpdate(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
) (*protocol.Currency, error) {
	var profileID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`, userID,
	).Scan(&profileID).Error; err != nil {
		return nil, err
	}
	var wallets []walletRow
	if err := tx.WithContext(ctx).Table("asset_wallets").
		Select("user_id, currency_type, currency_master_id, paid_amount, free_amount").
		Where("user_id = ? AND currency_master_id = 0 AND currency_type IN ?", userID,
			[]int32{currencyTypeJewel, currencyTypeCoin}).
		Find(&wallets).Error; err != nil {
		return nil, err
	}
	var jewel, coin walletRow
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeJewel:
			jewel = wallet
		case currencyTypeCoin:
			coin = wallet
		}
	}
	return &protocol.Currency{
		Id:        profileID,
		Coin:      int32(coin.FreeAmount),
		FreeJewel: int32(jewel.FreeAmount),
		PaidJewel: int32(jewel.PaidAmount),
	}, nil
}

func timeNowUnixMilli() int64 { return unixNow().UnixMilli() }

func (s *Service) deductFreeWallet(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	currencyType int32,
	amount, nowMs int64,
	reason string,
) (*walletRow, error) {
	wallet, err := s.lockWallet(ctx, tx, userID, currencyType)
	if err != nil {
		return nil, err
	}
	if amount < 0 || wallet.FreeAmount < amount {
		return nil, reject(400, reason)
	}
	if amount == 0 {
		return wallet, nil
	}
	wallet.FreeAmount -= amount
	if err := tx.WithContext(ctx).Table("asset_wallets").
		Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", userID, currencyType).
		Updates(map[string]any{
			"free_amount": wallet.FreeAmount,
			"updated_at":  nowMs,
			"revision":    gorm.Expr("revision + 1"),
		}).Error; err != nil {
		return nil, err
	}
	return wallet, nil
}

/////////////////// Asset Transaction Recording and Limit Queries ///////////////////

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", unixNow().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func (s *Service) recordAssetTransaction(
	ctx context.Context,
	tx *gorm.DB,
	operationID string,
	userID int64,
	reasonType int32,
	reasonMasterID *int64,
	relatedType, relatedID string,
	metadata any,
	entries []ledgerEntry,
	nowMs int64,
) (int64, error) {
	metaRaw, err := json.Marshal(metadata)
	if err != nil {
		return 0, err
	}
	var transactionID int64
	if err := tx.WithContext(ctx).Raw(`
		INSERT INTO asset_transactions (
			operation_id, user_id, reason_type, reason_master_id,
			related_entity_type, related_entity_id, created_at, metadata_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (operation_id) DO UPDATE SET operation_id = EXCLUDED.operation_id
		RETURNING id
	`, operationID, userID, reasonType, reasonMasterID, relatedType, relatedID, nowMs, string(metaRaw)).
		Scan(&transactionID).Error; err != nil {
		return 0, err
	}
	for _, entry := range entries {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO asset_transaction_entries (
				transaction_id, resource_type, resource_master_id,
				paid_delta, free_delta, quantity_delta, balance_after
			) VALUES (?, ?, ?, ?, ?, ?, ?)
		`, transactionID, entry.ResourceType, entry.ResourceMasterID,
			entry.PaidDelta, entry.FreeDelta, entry.QuantityDelta, entry.BalanceAfter).Error; err != nil {
			return 0, err
		}
	}
	return transactionID, nil
}

func (s *Service) readLimitResult(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*protocol.Currency, *protocol.Limit, error) {
	var profileID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`, accountID,
	).Scan(&profileID).Error; err != nil {
		return nil, nil, err
	}
	var importedLimitID int64
	_ = tx.WithContext(ctx).Raw(
		`SELECT COALESCE(MAX(limit_object_id), 0) FROM official_user_imports WHERE account_id = ?`,
		accountID,
	).Scan(&importedLimitID).Error
	limitObjectID := profileID
	if importedLimitID > 0 {
		limitObjectID = importedLimitID
	}
	var wallets []walletRow
	if err := tx.WithContext(ctx).Table("asset_wallets").
		Select("user_id, currency_type, currency_master_id, paid_amount, free_amount").
		Where("user_id = ? AND currency_master_id = 0 AND currency_type = ?", accountID, currencyTypeJewel).
		Find(&wallets).Error; err != nil {
		return nil, nil, err
	}
	currency := &protocol.Currency{Id: profileID}
	if len(wallets) > 0 {
		currency.FreeJewel = int32(wallets[0].FreeAmount)
		currency.PaidJewel = int32(wallets[0].PaidAmount)
	}
	var limits []struct {
		LimitType    int32 `gorm:"column:limit_type"`
		CurrentValue int64 `gorm:"column:current_value"`
		MaximumValue int64 `gorm:"column:maximum_value"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT limit_type, current_value, COALESCE(maximum_value, 0) AS maximum_value
		FROM user_limits
		WHERE user_id = ? AND limit_master_id = 0 AND period_key = ?
		  AND limit_type IN (?, ?)
	`, accountID, lifetimePeriodKey, photoLimitType, accessoryLimitType).Scan(&limits).Error; err != nil {
		return nil, nil, err
	}
	limit := &protocol.Limit{Id: limitObjectID}
	for _, row := range limits {
		switch row.LimitType {
		case photoLimitType:
			limit.AdditionalAcquirablePhotoLimit = int32(row.MaximumValue)
			limit.AcquirablePhotoLimitIncreasedTimes = int32(row.CurrentValue)
		case accessoryLimitType:
			limit.AdditionalAcquirableAccessoryLimit = int32(row.MaximumValue)
			limit.AcquirableAccessoryLimitIncreasedTimes = int32(row.CurrentValue)
		}
	}
	return currency, limit, nil
}
