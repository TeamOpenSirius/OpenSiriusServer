// Package photo implements Photo, Photos, and PhotoContent vertical slices.

package photo

import (
	"context"
	"errors"
	"go.uber.org/zap"
	"strconv"
	"strings"
	"time"

	mastergory "github.com/TeamOpenSirius/MasterGory"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/xerr"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Domain Constants ///////////////////

const photoItemThingType = 1

const photoCoinCurrencyType = 2

const photoJewelCurrencyType = 1

const photoLimitType = 10

const accessoryLimitType = 11

const photoLimitAssetReason = 14

const maxPhotoLimitIncreaseTimes = 19

const photoLimitIncreaseJewelCost = 10

const photoLimitIncreasePerPhase = 20

const abilityFilmItemMasterID = 510006

const varietyUpItemMasterID = 130306

const maxPhotoTagCount = 32

const maxPresetNameLength = 64

const maxSellBatch = 10

const maxGeneratePhotosBatch = 20

const maxArrangementPageNumber = 10

const maxAlbumLevel = 400

const defaultMaxOriginalPhotoBytes = 16 * 1024 * 1024

const defaultMaxThumbnailPhotoBytes = 2 * 1024 * 1024

/////////////////// Domain Errors and Response Types ///////////////////

var errPhotoRejected = errors.New("photo operation rejected")

type photoError struct {
	StatusCode int
	Reason     string
}

// Error returns the photo rejection reason.
func (e *photoError) Error() string {
	return e.Reason
}

// Unwrap returns the sentinel photo rejection error.
func (e *photoError) Unwrap() error {
	return errPhotoRejected
}

func photoReject(statusCode int, reason string) error {
	return &photoError{StatusCode: statusCode, Reason: reason}
}

// PhotoStatusCode maps a PhotoService error to the HTTP status used by SiriusServer.
func PhotoStatusCode(err error, fallback int) int {
	var pe *photoError
	if errors.As(err, &pe) {
		return pe.StatusCode
	}
	var se *xerr.StatusError
	if errors.As(err, &se) {
		return se.HTTPStatus()
	}
	return fallback
}

// PhotoResponse holds a payload and its protocol data updates, deletes, and effects.
type PhotoResponse[T any] struct {
	Payload T
	Updates []protocol.IDataObjectUnion
	Deletes any
	Effects []protocol.INotificationObjectUnion
}

func newPhotoResponse[T any](payload T) *PhotoResponse[T] {
	return &PhotoResponse[T]{Payload: payload, Updates: make([]protocol.IDataObjectUnion, 0), Deletes: make([]any, 0), Effects: make([]protocol.INotificationObjectUnion, 0)}
}

/////////////////// Photo Row and Protocol Mapping ///////////////////

type photoRow struct {
	ID                   int64   `gorm:"column:id"`
	UserID               int64   `gorm:"column:user_id"`
	PhotoSpotMasterID    *int64  `gorm:"column:photo_spot_master_id"`
	ImageKey             *string `gorm:"column:image_key"`
	ThumbnailKey         *string `gorm:"column:thumbnail_key"`
	PhotoJSON            string  `gorm:"column:photo_json"`
	Favorite             bool    `gorm:"column:favorite"`
	CreatedAt            int64   `gorm:"column:created_at"`
	UpdatedAt            int64   `gorm:"column:updated_at"`
	FileName             *string `gorm:"column:file_name"`
	SasToken             string  `gorm:"column:sas_token"`
	ThumbnailSasToken    string  `gorm:"column:thumbnail_sas_token"`
	PhotoEffectMasterID  *int64  `gorm:"column:photo_effect_master_id"`
	Lock                 bool    `gorm:"column:lock"`
	UseAlbumPage         *int32  `gorm:"column:use_album_page"`
	Level                int32   `gorm:"column:level"`
	Rarity               int32   `gorm:"column:rarity"`
	SignMasterID         *int64  `gorm:"column:sign_master_id"`
	AppearedCharacterIDs []byte  `gorm:"column:appeared_character_base_master_ids"`
	TaggedCharacterIDs   []byte  `gorm:"column:tagged_character_base_master_ids"`
	UseDecoPage          int32   `gorm:"column:use_deco_page"`
	Revision             int64   `gorm:"column:revision"`
}

// TableName returns the GORM table name for photoRow.
func (photoRow) TableName() string {
	return "photos"
}

func decodePhotoIDList(data []byte) []int64 {
	if len(data) == 0 {
		return []int64{}
	}
	out := make([]int64, 0)
	if err := msgpack.Unmarshal(data, &out); err != nil || out == nil {
		return []int64{}
	}
	return out
}

func (s *Service) photoToProtocol(row *photoRow) *protocol.Photo {
	fileName := ""
	if row.FileName != nil {
		fileName = *row.FileName
	}
	return &protocol.Photo{Id: row.ID, FileName: fileName, SasToken: row.SasToken, PhotoEffectMasterId: row.PhotoEffectMasterID, Lock: row.Lock, UseAlbumPage: row.UseAlbumPage, Level: row.Level, Rarity: protocol.PhotoRarities(row.Rarity), SignMasterId: row.SignMasterID, GeneratedAt: time.UnixMilli(row.CreatedAt).UTC(), ThumbnailSasToken: row.ThumbnailSasToken, AppearedCharacterBaseMasterIds: decodePhotoIDList(row.AppearedCharacterIDs), TaggedCharacterBaseMasterIds: decodePhotoIDList(row.TaggedCharacterIDs), UseDecoPage: protocol.UseDecoPageFlag(row.UseDecoPage)}
}

func (s *Service) readPhotoRow(ctx context.Context, db *gorm.DB, accountID, photoID int64, lock bool) (*photoRow, error) {
	q := db.WithContext(ctx).Where("user_id = ? AND id = ?", accountID, photoID)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row photoRow
	if err := q.First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, photoReject(404, "photo_not_found")
		}
		return nil, err
	}
	return &row, nil
}

func (s *Service) readPhotoObject(ctx context.Context, db *gorm.DB, accountID, photoID int64) (*protocol.Photo, error) {
	row, err := s.readPhotoRow(ctx, db, accountID, photoID, false)
	if err != nil {
		return nil, err
	}
	return s.photoToProtocol(row), nil
}

func (s *Service) readCurrency(ctx context.Context, db *gorm.DB, accountID int64) (*protocol.Currency, error) {
	var protoID int64
	if err := db.WithContext(ctx).Raw(`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`, accountID).Scan(&protoID).Error; err != nil {
		return nil, err
	}
	var jewel, coin struct {
		FreeAmount int64 `gorm:"column:free_amount"`
		PaidAmount int64 `gorm:"column:paid_amount"`
	}
	_ = db.WithContext(ctx).Raw(`SELECT free_amount, paid_amount FROM asset_wallets WHERE user_id = ? AND currency_type = 1 AND currency_master_id = 0`, accountID).Scan(&jewel).Error
	_ = db.WithContext(ctx).Raw(`SELECT free_amount, paid_amount FROM asset_wallets WHERE user_id = ? AND currency_type = 2 AND currency_master_id = 0`, accountID).Scan(&coin).Error
	return &protocol.Currency{Id: protoID, Coin: int32(coin.FreeAmount), FreeJewel: int32(jewel.FreeAmount), PaidJewel: int32(jewel.PaidAmount)}, nil
}

func (s *Service) readItem(ctx context.Context, db *gorm.DB, accountID, itemMasterID int64) *protocol.Item {
	var stock int64
	_ = db.WithContext(ctx).Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, accountID, photoItemThingType, itemMasterID).Scan(&stock).Error
	return &protocol.Item{Id: itemMasterID, ItemMasterId: itemMasterID, Stock: int32(stock)}
}

func appendDataObject(list []protocol.IDataObjectUnion, obj any) []protocol.IDataObjectUnion {
	return append(list, protocol.IDataObjectUnion{Value: obj})
}

func appendAlbumLevelToUpdates(updates []protocol.IDataObjectUnion, album *protocol.Album) []protocol.IDataObjectUnion {
	return appendDataObject(updates, album)
}

/////////////////// Album Main Page Browsing ///////////////////

// AlbumMainPageNotFoundResult returns the standard empty failure payload for GetAlbumMainPage.
func AlbumMainPageNotFoundResult() *protocol.AlbumPageSearchResult {
	return &protocol.AlbumPageSearchResult{IsSuccess: false, AlbumPageResult: &protocol.AlbumPageResult{Items: []byte{}}}
}

// GetAlbumMainPage fetches another player's public published album main page by publicUserId.
func (s *Service) GetAlbumMainPage(ctx context.Context, accountID int64, targetUserID string) (*protocol.AlbumPageSearchResult, error) {
	if accountID <= 0 {
		return nil, photoReject(400, "invalid_account")
	}
	publicUserID, err := strconv.ParseInt(strings.TrimSpace(targetUserID), 10, 64)
	if err != nil || publicUserID <= 0 {
		return AlbumMainPageNotFoundResult(), nil
	}
	var targetID int64
	res := s.Deps.DB.WithContext(ctx).Raw(`SELECT id FROM auth_accounts WHERE public_user_id = ? AND status = 0`, publicUserID).Scan(&targetID)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 || targetID == 0 {
		return AlbumMainPageNotFoundResult(), nil
	}
	var row struct {
		ID                 int64  `gorm:"column:id"`
		AlbumID            int64  `gorm:"column:album_id"`
		Level              int32  `gorm:"column:level"`
		PageIndex          int32  `gorm:"column:page_index"`
		LayoutType         int32  `gorm:"column:layout_type"`
		Publishing         bool   `gorm:"column:publishing"`
		PageJSON           string `gorm:"column:page_json"`
		ItemsMessagePack   []byte `gorm:"column:items_msgpack"`
		AlbumThemeMasterID *int64 `gorm:"column:album_theme_master_id"`
	}
	qres := s.Deps.DB.WithContext(ctx).Raw(`SELECT p.id, p.album_id, s.level, p.page_index, p.layout_type, p.publishing,
		        p.page_json::text AS page_json, p.items_msgpack, p.album_theme_master_id
		 FROM user_album_states s
		 JOIN albums a ON a.user_id = s.user_id AND a.slot_index = s.current_preset_order - 1
		 JOIN album_pages p ON p.album_id = a.id
		 WHERE s.user_id = ? AND s.publish_page_number > 0
		   AND p.page_index = s.publish_page_number AND p.publishing = true
		 LIMIT 1`, targetID).Scan(&row)
	if qres.Error != nil {
		return nil, qres.Error
	}
	if qres.RowsAffected == 0 {
		return AlbumMainPageNotFoundResult(), nil
	}
	items := row.ItemsMessagePack
	if items == nil {
		items = []byte(row.PageJSON)
	}
	return &protocol.AlbumPageSearchResult{IsSuccess: true, AlbumPageResult: &protocol.AlbumPageResult{AlbumPageId: row.ID, AlbumId: row.AlbumID, Level: row.Level, Page: row.PageIndex, EditType: protocol.EditTypes(row.LayoutType), Publishing: row.Publishing, Items: items, AlbumThemeMasterId: row.AlbumThemeMasterID}}, nil
}

/////////////////// Time, Encoding, and Serialization Helpers ///////////////////

func (s *Service) nowTime() time.Time {
	if s != nil && s.Deps != nil {
		return s.Deps.Now()
	}
	return time.Now().UTC()
}

func (s *Service) nowMs() int64 {
	return s.nowTime().UnixMilli()
}

func (s *Service) masterDB() *protocol.MasterDatabase {
	if s.Deps == nil || s.Deps.MasterData == nil {
		return nil
	}
	return s.Deps.MasterData.Current()
}

func (s *Service) nextProtocolObjectID(ctx context.Context, db *gorm.DB) (int64, error) {
	var id int64
	err := db.WithContext(ctx).Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&id).Error
	if err != nil || id <= 0 {
		return 0, photoReject(500, "protocol_id_allocation_failed")
	}
	return id, nil
}

func decodeMsgpackPayload(data []byte, out any) error {
	if len(data) == 0 {
		return errors.New("album page items are missing")
	}
	raw, err := mastergory.DecompressLz4Ext(data)
	if err != nil {
		return err
	}
	return msgpack.Unmarshal(raw, out)
}

func (s *Service) logInfo(msg string, fields ...zap.Field) {
	if s.Deps.Logger != nil {
		s.Deps.Logger.Info(msg, fields...)
	}
}

func isPhotoSerializationFailure(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "40001") || strings.Contains(msg, "could not serialize") || strings.Contains(msg, "deadlock detected") || strings.Contains(msg, "40p01")
}

// Hooks contains cross-domain callbacks injected into the photo vertical slice.
type Hooks struct {
	// ReconcileMissionProgress reconciles mission progress inside tx and returns updates and cleared effects.
	ReconcileMissionProgress func(ctx context.Context, tx *gorm.DB, userID int64, progressMap map[int64]int64, nowMs int64) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error)
}

// Service implements Photo, Photos, and PhotoContent business logic.
type Service struct {
	*deps.Deps
	hooks Hooks
}

// PhotoService is an alias for Service.
type PhotoService = Service

// NewService constructs a photo Service backed by shared dependencies and hooks.
func NewService(d *deps.Deps, hooks Hooks) *Service {
	return &Service{Deps: d, hooks: hooks}
}

// NewPhotoService constructs a PhotoService backed by shared dependencies and hooks.
func NewPhotoService(d *deps.Deps, hooks Hooks) *Service {
	return NewService(d, hooks)
}

func (s *Service) reconcileMissions(ctx context.Context, tx *gorm.DB, accountID int64, progress map[int64]int64, nowMs int64) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	if s.hooks.ReconcileMissionProgress == nil {
		return nil, nil, nil
	}
	return s.hooks.ReconcileMissionProgress(ctx, tx, accountID, progress, nowMs)
}

func valueOrInt64(value *int64, fallback int64) int64 {
	if value == nil {
		return fallback
	}
	return *value
}

func masterJSTWireTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return core.MasterJSTInstant(t)
}
