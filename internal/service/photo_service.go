package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	mastergory "github.com/TeamOpenSirius/MasterGory"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	photoItemThingType            = 1
	photoCoinCurrencyType         = 2
	photoJewelCurrencyType        = 1
	photoLimitType                = 10
	accessoryLimitType            = 11
	photoLimitAssetReason         = 14
	maxPhotoLimitIncreaseTimes    = 19
	photoLimitIncreaseJewelCost   = 10
	photoLimitIncreasePerPhase    = 20
	abilityFilmItemMasterID       = 510006
	varietyUpItemMasterID         = 130306
	maxPhotoTagCount              = 32
	maxPresetNameLength           = 64
	maxSellBatch                  = 10
	maxGeneratePhotosBatch        = 20
	maxArrangementPageNumber      = 10
	maxAlbumLevel                 = 400
	defaultMaxOriginalPhotoBytes  = 16 * 1024 * 1024
	defaultMaxThumbnailPhotoBytes = 2 * 1024 * 1024
)

var errPhotoRejected = errors.New("photo operation rejected")

type photoError struct {
	StatusCode int
	Reason     string
}

func (e *photoError) Error() string { return e.Reason }

func (e *photoError) Unwrap() error { return errPhotoRejected }

func photoReject(statusCode int, reason string) error {
	return &photoError{StatusCode: statusCode, Reason: reason}
}

// PhotoStatusCode maps a PhotoService error to the HTTP status used by SiriusServer.
func PhotoStatusCode(err error, fallback int) int {
	var pe *photoError
	if errors.As(err, &pe) {
		return pe.StatusCode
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
	return &PhotoResponse[T]{
		Payload: payload,
		Updates: make([]protocol.IDataObjectUnion, 0),
		Deletes: make([]any, 0),
		Effects: make([]protocol.INotificationObjectUnion, 0),
	}
}

// PhotoService implements PhotoController, PhotosController, and PhotoContentController.
type PhotoService struct {
	c *Container
}

// NewPhotoService constructs a PhotoService backed by Container.
func NewPhotoService(c *Container) *PhotoService {
	return &PhotoService{c: c}
}

func (s *PhotoService) nowTime() time.Time {
	if s.c.Clock != nil {
		return s.c.Clock.NowUTC()
	}
	return time.Now().UTC()
}

func (s *PhotoService) nowMs() int64 { return s.nowTime().UnixMilli() }

func (s *PhotoService) masterDB() *protocol.MasterDatabase {
	if s.c.MasterData == nil {
		return nil
	}
	return s.c.MasterData.Current()
}

func (s *PhotoService) nextProtocolObjectID(ctx context.Context, db *gorm.DB) (int64, error) {
	var id int64
	err := db.WithContext(ctx).Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&id).Error
	if err != nil || id <= 0 {
		return 0, photoReject(500, "protocol_id_allocation_failed")
	}
	return id, nil
}

// ---------------------------------------------------------------------------
// Local photo storage (LocalPhotoStorage)
// ---------------------------------------------------------------------------

func (s *PhotoService) photoContentRoot() string {
	if root := strings.TrimSpace(os.Getenv("YMST_PHOTO_STORAGE_ROOT")); root != "" {
		return root
	}
	return filepath.Join("data", "photo-content")
}

type photoStorageWrite struct {
	FileName               string
	SasToken               string
	ThumbnailSasToken      string
	StagedImagePath        string
	StagedThumbnailPath    string
	PublishedImagePath     string
	PublishedThumbnailPath string
	StagedDir              string
}

func normalizeJpeg(data []byte, maximumBytes int, kind string) ([]byte, error) {
	if maximumBytes <= 0 {
		return nil, fmt.Errorf("photo storage %s size limit must be positive", kind)
	}
	if len(data) > maximumBytes {
		return nil, photoReject(400, kind+"_image_too_large")
	}
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 || data[2] != 0xff {
		return nil, photoReject(400, kind+"_image_is_not_jpeg")
	}
	end := -1
	for i := len(data) - 2; i >= 2; i-- {
		if data[i] == 0xff && data[i+1] == 0xd9 {
			end = i + 2
			break
		}
	}
	if end < 0 {
		return nil, photoReject(400, kind+"_image_is_incomplete")
	}
	return data[:end], nil
}

func normalizePublicPhotoFileName(value string) (string, bool) {
	name := strings.TrimSpace(value)
	if len(name) <= 4 || len(name) > 128 || utf8.RuneCountInString(name) > 128 {
		return "", false
	}
	if filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	if strings.ContainsRune(name, 0) {
		return "", false
	}
	return name, strings.EqualFold(filepath.Ext(name), ".jpg")
}

func (s *PhotoService) stagePhoto(ctx context.Context, accountID, photoID int64, imageData, thumbnailData []byte) (*photoStorageWrite, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	original, err := normalizeJpeg(imageData, defaultMaxOriginalPhotoBytes, "original")
	if err != nil {
		return nil, err
	}
	thumbnail, err := normalizeJpeg(thumbnailData, defaultMaxThumbnailPhotoBytes, "thumbnail")
	if err != nil {
		return nil, err
	}
	root := s.photoContentRoot()
	fileName := formatUUIDv4() + ".jpg"
	stagedDir := filepath.Join(root, "photo", ".staging", strconv.FormatInt(accountID, 10), strconv.FormatInt(photoID, 10)+"-"+strings.ReplaceAll(formatUUIDv4(), "-", ""))
	if err := os.MkdirAll(stagedDir, 0o755); err != nil {
		return nil, err
	}
	write := &photoStorageWrite{
		FileName:               fileName,
		SasToken:               "",
		ThumbnailSasToken:      "",
		StagedImagePath:        filepath.Join(stagedDir, "image.jpg"),
		StagedThumbnailPath:    filepath.Join(stagedDir, "image.thumbnail.jpg"),
		PublishedImagePath:     filepath.Join(root, "photo", "original", fileName),
		PublishedThumbnailPath: filepath.Join(root, "photo", "thumbnail", fileName),
		StagedDir:              stagedDir,
	}
	if err := os.WriteFile(write.StagedImagePath, original, 0o644); err != nil {
		_ = os.RemoveAll(stagedDir)
		return nil, err
	}
	if err := os.WriteFile(write.StagedThumbnailPath, thumbnail, 0o644); err != nil {
		_ = os.RemoveAll(stagedDir)
		return nil, err
	}
	return write, nil
}

func publishPhotoFile(w *photoStorageWrite, ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(w.StagedDir) }()
	if err := os.MkdirAll(filepath.Dir(w.PublishedImagePath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.PublishedThumbnailPath), 0o755); err != nil {
		return err
	}
	if err := movePhotoFile(w.StagedImagePath, w.PublishedImagePath); err != nil {
		_ = os.Remove(w.PublishedImagePath)
		_ = os.Remove(w.PublishedThumbnailPath)
		return err
	}
	if err := movePhotoFile(w.StagedThumbnailPath, w.PublishedThumbnailPath); err != nil {
		_ = os.Remove(w.PublishedImagePath)
		_ = os.Remove(w.PublishedThumbnailPath)
		return err
	}
	return nil
}

func movePhotoFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	return os.Remove(src)
}

func discardPhotoWrite(w *photoStorageWrite) {
	if w == nil {
		return
	}
	_ = os.RemoveAll(w.StagedDir)
	_ = os.Remove(w.PublishedImagePath)
	_ = os.Remove(w.PublishedThumbnailPath)
}

func (s *PhotoService) deleteStoredPhoto(accountID, photoID int64, fileName string) {
	if accountID <= 0 || photoID <= 0 {
		return
	}
	if clean, ok := normalizePublicPhotoFileName(fileName); ok {
		_ = os.Remove(filepath.Join(s.photoContentRoot(), "photo", "original", clean))
		_ = os.Remove(filepath.Join(s.photoContentRoot(), "photo", "thumbnail", clean))
	}
}

func trimPhotoIntegrityTrailer(path string) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < 34 {
		return
	}
	tail := make([]byte, 34)
	if _, err := f.ReadAt(tail, st.Size()-34); err != nil {
		return
	}
	if tail[0] == 0xff && tail[1] == 0xd9 {
		_ = f.Truncate(st.Size() - 32)
	}
}

func formatUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strings.ReplaceAll(fmt.Sprintf("%d", time.Now().UnixNano()), " ", "")
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hexStr := hex.EncodeToString(b[:])
	return hexStr[0:8] + "-" + hexStr[8:12] + "-" + hexStr[12:16] + "-" + hexStr[16:20] + "-" + hexStr[20:32]
}

// PhotoContentFile describes a resolved local photo file for HTTP serving.
type PhotoContentFile struct {
	Path         string
	ContentType  string
	Length       int64
	LastModified time.Time
	ETag         string
}

// ResolvePhotoFile resolves an unauthenticated static image request safely.
func (s *PhotoService) ResolvePhotoFile(fileName string, thumbnail bool) (*PhotoContentFile, bool) {
	decoded, err := url.PathUnescape(fileName)
	if err != nil {
		return nil, false
	}
	clean, ok := normalizePublicPhotoFileName(decoded)
	if !ok {
		return nil, false
	}
	dir := "original"
	if thumbnail {
		dir = "thumbnail"
	}
	path := filepath.Join(s.photoContentRoot(), "photo", dir, clean)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, false
	}
	trimPhotoIntegrityTrailer(path)
	if refreshed, err := os.Stat(path); err == nil {
		info = refreshed
	}
	mtime := info.ModTime().UTC()
	ticks := (mtime.UnixNano() / 100) + 621355968000000000
	return &PhotoContentFile{
		Path:         path,
		ContentType:  "image/jpeg",
		Length:       info.Size(),
		LastModified: mtime,
		ETag:         fmt.Sprintf(`"%x-%x"`, info.Size(), ticks),
	}, true
}

// ---------------------------------------------------------------------------
// State projection helpers
// ---------------------------------------------------------------------------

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

func (photoRow) TableName() string { return "photos" }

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

func (s *PhotoService) photoToProtocol(row *photoRow) *protocol.Photo {
	fileName := ""
	if row.FileName != nil {
		fileName = *row.FileName
	}
	return &protocol.Photo{
		Id:                             row.ID,
		FileName:                       fileName,
		SasToken:                       row.SasToken,
		PhotoEffectMasterId:            row.PhotoEffectMasterID,
		Lock:                           row.Lock,
		UseAlbumPage:                   row.UseAlbumPage,
		Level:                          row.Level,
		Rarity:                         protocol.PhotoRarities(row.Rarity),
		SignMasterId:                   row.SignMasterID,
		GeneratedAt:                    time.UnixMilli(row.CreatedAt).UTC(),
		ThumbnailSasToken:              row.ThumbnailSasToken,
		AppearedCharacterBaseMasterIds: decodePhotoIDList(row.AppearedCharacterIDs),
		TaggedCharacterBaseMasterIds:   decodePhotoIDList(row.TaggedCharacterIDs),
		UseDecoPage:                    protocol.UseDecoPageFlag(row.UseDecoPage),
	}
}

func (s *PhotoService) readPhotoRow(ctx context.Context, db *gorm.DB, accountID, photoID int64, lock bool) (*photoRow, error) {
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

func (s *PhotoService) readPhotoObject(ctx context.Context, db *gorm.DB, accountID, photoID int64) (*protocol.Photo, error) {
	row, err := s.readPhotoRow(ctx, db, accountID, photoID, false)
	if err != nil {
		return nil, err
	}
	return s.photoToProtocol(row), nil
}

func (s *PhotoService) readCurrency(ctx context.Context, db *gorm.DB, accountID int64) (*protocol.Currency, error) {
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
	return &protocol.Currency{
		Id:        protoID,
		Coin:      int32(coin.FreeAmount),
		FreeJewel: int32(jewel.FreeAmount),
		PaidJewel: int32(jewel.PaidAmount),
	}, nil
}

func (s *PhotoService) readItem(ctx context.Context, db *gorm.DB, accountID, itemMasterID int64) *protocol.Item {
	var stock int64
	_ = db.WithContext(ctx).Raw(
		`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
		accountID, photoItemThingType, itemMasterID,
	).Scan(&stock).Error
	return &protocol.Item{Id: itemMasterID, ItemMasterId: itemMasterID, Stock: int32(stock)}
}

func appendDataObject(list []protocol.IDataObjectUnion, obj any) []protocol.IDataObjectUnion {
	return append(list, protocol.IDataObjectUnion{Value: obj})
}

func appendAlbumLevelToUpdates(updates []protocol.IDataObjectUnion, album *protocol.Album) []protocol.IDataObjectUnion {
	return appendDataObject(updates, album)
}

// ---------------------------------------------------------------------------
// PhotoGenerationRuleService + PhotoGenerationService
// ---------------------------------------------------------------------------

type photoGenerationPlan struct {
	Rarity              protocol.PhotoRarities
	SignMasterID        *int64
	SignCharacterBaseID *int64
	PhotoEffectMasterID *int64
}

func resolveMinimumRarity(film protocol.FilmItemMaster) (protocol.PhotoRarities, error) {
	if film.TargetCharacterBaseMasterId != nil && *film.TargetCharacterBaseMasterId > 0 {
		return protocol.PhotoRarities_Rare5, nil
	}
	switch film.Id {
	case 510001:
		return protocol.PhotoRarities_Rare1, nil
	case 510002:
		return protocol.PhotoRarities_Rare2, nil
	case 510003:
		return protocol.PhotoRarities_Rare3, nil
	case 510004:
		return protocol.PhotoRarities_Rare4, nil
	case 510005, abilityFilmItemMasterID:
		return protocol.PhotoRarities_Rare5, nil
	default:
		return 0, photoReject(400, "film_rarity_rule_not_found")
	}
}

func rollPhotoRarity(minRarity protocol.PhotoRarities) protocol.PhotoRarities {
	roll := cryptoRandInt(10000)
	var rolled protocol.PhotoRarities
	switch {
	case roll < 5000:
		rolled = protocol.PhotoRarities_Rare1
	case roll < 8000:
		rolled = protocol.PhotoRarities_Rare2
	case roll < 9500:
		rolled = protocol.PhotoRarities_Rare3
	case roll < 9900:
		rolled = protocol.PhotoRarities_Rare4
	default:
		rolled = protocol.PhotoRarities_Rare5
	}
	if rolled < minRarity {
		return minRarity
	}
	return rolled
}

func cryptoRandInt(maxExclusive int) int {
	if maxExclusive <= 1 {
		return 0
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return int(time.Now().UnixNano() % int64(maxExclusive))
	}
	n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	return int(n % uint32(maxExclusive))
}

func (s *PhotoService) resolveInitialPhotoEffect(characterBaseID int64) (*int64, error) {
	md := s.masterDB()
	if md == nil || md.PhotoEffectMaster == nil {
		return nil, photoReject(400, "photo_effect_master_not_found")
	}
	effectGroupID := characterBaseID*10 + 1
	candidates := make([]protocol.PhotoEffectMaster, 0)
	for _, row := range md.PhotoEffectMaster.All() {
		if row.Id > 0 && row.PhotoEffectGroupMasterId == effectGroupID {
			candidates = append(candidates, row)
		}
	}
	if len(candidates) == 0 {
		return nil, photoReject(400, "photo_effect_master_not_found")
	}
	slot := cryptoRandInt(10)
	switch slot {
	case 0, 1, 2, 3:
		typeGroupID := int64(slot + 2)
		ids := make([]int64, 0)
		for _, row := range candidates {
			if row.PhotoEffectTypeGroupMasterId != nil && *row.PhotoEffectTypeGroupMasterId == typeGroupID && row.Variety != nil && *row.Variety > 0 {
				ids = append(ids, row.Id)
			}
		}
		if len(ids) == 0 {
			return nil, photoReject(400, "photo_effect_actor_slot_invalid")
		}
		v := ids[cryptoRandInt(len(ids))]
		return &v, nil
	case 4, 5, 6, 7:
		ids := initialPhotoEffectCandidates(candidates, 8)
		if len(ids) != 4 {
			return nil, photoReject(400, "photo_effect_attribute_slots_invalid")
		}
		v := ids[slot-4]
		return &v, nil
	default:
		groupID := int64(6)
		if slot == 9 {
			groupID = 7
		}
		ids := initialPhotoEffectCandidates(candidates, groupID)
		if len(ids) != 4 {
			return nil, photoReject(400, "photo_effect_gauge_slots_invalid")
		}
		v := ids[cryptoRandInt(len(ids))]
		return &v, nil
	}
}

func initialPhotoEffectCandidates(candidates []protocol.PhotoEffectMaster, typeGroupID int64) []int64 {
	ids := make([]int64, 0, 4)
	seen := make(map[int64]bool)
	for _, row := range candidates {
		if row.PhotoEffectTypeGroupMasterId != nil && *row.PhotoEffectTypeGroupMasterId == typeGroupID &&
			(row.Variety == nil || *row.Variety == 1) && !seen[row.Id] {
			seen[row.Id] = true
			ids = append(ids, row.Id)
		}
	}
	return ids
}

func (s *PhotoService) resolveGenerationPlan(itemMasterID int64, appeared []*protocol.PhotoAppearedCharacter) (*photoGenerationPlan, error) {
	md := s.masterDB()
	if md == nil || md.ItemMaster == nil {
		return nil, photoReject(400, "item_master_not_found")
	}
	if _, ok := md.ItemMaster.Find(itemMasterID); !ok {
		return nil, photoReject(400, "item_master_not_found")
	}
	if md.FilmItemMaster == nil {
		return nil, photoReject(400, "film_item_master_not_found")
	}
	var film *protocol.FilmItemMaster
	for _, row := range md.FilmItemMaster.All() {
		if row.ItemMasterId == itemMasterID {
			copyRow := row
			film = &copyRow
			break
		}
	}
	if film == nil {
		return nil, photoReject(400, "film_item_master_not_found")
	}
	if film.TargetCharacterBaseMasterId != nil && *film.TargetCharacterBaseMasterId > 0 {
		found := false
		for _, ch := range appeared {
			if ch != nil && ch.CharacterBaseMasterId == *film.TargetCharacterBaseMasterId {
				found = true
				break
			}
		}
		if !found {
			return nil, photoReject(400, "film_target_character_missing")
		}
	}
	if md.CharacterBaseMaster != nil {
		for _, ch := range appeared {
			if ch == nil {
				continue
			}
			if _, ok := md.CharacterBaseMaster.Find(ch.CharacterBaseMasterId); !ok {
				return nil, photoReject(400, "character_base_master_not_found")
			}
		}
	}
	var mainCharacterID *int64
	for _, ch := range appeared {
		if ch != nil && ch.IsMainCharacter {
			v := ch.CharacterBaseMasterId
			mainCharacterID = &v
			break
		}
	}
	if mainCharacterID == nil && len(appeared) > 0 && appeared[0] != nil {
		v := appeared[0].CharacterBaseMasterId
		mainCharacterID = &v
	}
	minRarity, err := resolveMinimumRarity(*film)
	if err != nil {
		return nil, err
	}
	rarity := rollPhotoRarity(minRarity)
	isAbilityFilm := itemMasterID == abilityFilmItemMasterID
	var signMasterID *int64
	if !isAbilityFilm && rarity == protocol.PhotoRarities_Rare5 {
		isSpecialFilm := film.TargetCharacterBaseMasterId != nil && *film.TargetCharacterBaseMasterId > 0
		if isSpecialFilm || cryptoRandInt(10000) < 1000 {
			var signCharID *int64
			if film.TargetCharacterBaseMasterId != nil && *film.TargetCharacterBaseMasterId > 0 {
				signCharID = film.TargetCharacterBaseMasterId
			} else {
				signCharID = mainCharacterID
			}
			if signCharID != nil {
				ids := make([]int64, 0)
				if md.SignMaster != nil {
					for _, sign := range md.SignMaster.All() {
						if sign.Id > 0 && sign.CharacterBaseMasterId == *signCharID {
							ids = append(ids, sign.Id)
						}
					}
				}
				if len(ids) > 0 {
					sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
					chosen := ids[cryptoRandInt(len(ids))]
					signMasterID = &chosen
				} else if isSpecialFilm {
					return nil, photoReject(400, "sign_master_not_found")
				}
			}
		}
	}
	var signCharacterBaseID *int64
	if signMasterID != nil {
		if md.SignMaster != nil {
			if sign, ok := md.SignMaster.Find(*signMasterID); ok && sign.CharacterBaseMasterId > 0 {
				v := sign.CharacterBaseMasterId
				signCharacterBaseID = &v
			}
		}
		if signCharacterBaseID == nil {
			return nil, photoReject(400, "sign_master_character_missing")
		}
	}
	var photoEffectMasterID *int64
	if isAbilityFilm || signMasterID != nil {
		if mainCharacterID == nil {
			return nil, photoReject(400, "ability_film_character_missing")
		}
		photoEffectMasterID, err = s.resolveInitialPhotoEffect(*mainCharacterID)
		if err != nil {
			return nil, err
		}
	}
	return &photoGenerationPlan{
		Rarity:              rarity,
		SignMasterID:        signMasterID,
		SignCharacterBaseID: signCharacterBaseID,
		PhotoEffectMasterID: photoEffectMasterID,
	}, nil
}

func resolveAppearedCharacters(payload protocol.GeneratePhotoPayload) []*protocol.PhotoAppearedCharacter {
	raw := payload.AppearedCharacters
	if len(raw) == 0 && payload.CharacterBaseMasterId != nil && *payload.CharacterBaseMasterId > 0 {
		raw = []*protocol.PhotoAppearedCharacter{{
			CharacterBaseMasterId: *payload.CharacterBaseMasterId,
			IsMainCharacter:       true,
		}}
	}
	merged := make(map[int64]bool)
	order := make([]int64, 0)
	for _, ch := range raw {
		if ch == nil {
			continue
		}
		if _, exists := merged[ch.CharacterBaseMasterId]; !exists {
			order = append(order, ch.CharacterBaseMasterId)
		}
		merged[ch.CharacterBaseMasterId] = merged[ch.CharacterBaseMasterId] || ch.IsMainCharacter
	}
	out := make([]*protocol.PhotoAppearedCharacter, 0, len(order))
	for _, id := range order {
		out = append(out, &protocol.PhotoAppearedCharacter{
			CharacterBaseMasterId: id,
			IsMainCharacter:       merged[id],
		})
	}
	return out
}

// GeneratePhoto generates one photo synchronously, storing its JPEG files and updating film stock.
func (s *PhotoService) GeneratePhoto(ctx context.Context, accountID int64, payload protocol.GeneratePhotoPayload) (*PhotoResponse[*protocol.GeneratePhotoResult], error) {
	return s.generateCore(ctx, accountID, nil, payload)
}

func (s *PhotoService) generateCore(ctx context.Context, accountID int64, existingPhotoID *int64, payload protocol.GeneratePhotoPayload) (*PhotoResponse[*protocol.GeneratePhotoResult], error) {
	if accountID <= 0 {
		return nil, photoReject(400, "invalid_account")
	}
	if existingPhotoID != nil && *existingPhotoID <= 0 {
		return nil, photoReject(400, "invalid_photo_id")
	}
	if payload.ItemMasterId <= 0 {
		return nil, photoReject(400, "invalid_item_master_id")
	}
	if len(payload.ImageData) == 0 {
		return nil, photoReject(400, "empty_image_data")
	}
	if len(payload.ThumbnailImageData) == 0 {
		return nil, photoReject(400, "empty_thumbnail_image_data")
	}
	appeared := resolveAppearedCharacters(payload)
	mainCount := 0
	for _, ch := range appeared {
		if ch.CharacterBaseMasterId <= 0 {
			return nil, photoReject(400, "invalid_appeared_characters")
		}
		if ch.IsMainCharacter {
			mainCount++
		}
	}
	if mainCount > 1 {
		return nil, photoReject(400, "invalid_appeared_characters")
	}
	plan, err := s.resolveGenerationPlan(payload.ItemMasterId, appeared)
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	nowMs := now.UnixMilli()
	sort.SliceStable(appeared, func(i, j int) bool { return appeared[i].IsMainCharacter && !appeared[j].IsMainCharacter })
	appearedIDs := make([]int64, 0, len(appeared))
	for _, ch := range appeared {
		appearedIDs = append(appearedIDs, ch.CharacterBaseMasterId)
	}
	appearedBytes, err := msgpack.Marshal(appearedIDs)
	if err != nil {
		return nil, err
	}
	taggedIDs := make([]int64, 0)
	if plan.SignMasterID != nil && *plan.SignMasterID > 0 {
		if plan.SignCharacterBaseID == nil || *plan.SignCharacterBaseID <= 0 {
			return nil, photoReject(400, "sign_master_character_missing")
		}
		taggedIDs = append(taggedIDs, *plan.SignCharacterBaseID)
	}
	taggedBytes, err := msgpack.Marshal(taggedIDs)
	if err != nil {
		return nil, err
	}

	var write *photoStorageWrite
	var oldFileName string
	var photoID int64
	var remainingFilm int64
	committed := false
	defer func() {
		if !committed {
			discardPhotoWrite(write)
		}
	}()

	res := newPhotoResponse(&protocol.GeneratePhotoResult{})
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var accountExists int64
		if err := tx.Raw(`SELECT count(*) FROM auth_accounts WHERE id = ? AND status = 0`, accountID).Scan(&accountExists).Error; err != nil {
			return err
		}
		if accountExists == 0 {
			return photoReject(400, "account_not_found")
		}
		if existingPhotoID != nil {
			existing, err := s.readPhotoRow(ctx, tx, accountID, *existingPhotoID, true)
			if err != nil {
				return err
			}
			if existing.Lock {
				return photoReject(400, "photo_locked")
			}
			if existing.FileName != nil {
				oldFileName = *existing.FileName
			}
		}
		var filmQuantity int64
		filmRes := tx.Raw(
			`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`,
			accountID, photoItemThingType, payload.ItemMasterId,
		).Scan(&filmQuantity)
		if filmRes.Error != nil {
			return filmRes.Error
		}
		if filmRes.RowsAffected == 0 || filmQuantity < 1 {
			return photoReject(400, "insufficient_film_item")
		}
		remainingFilm = filmQuantity - 1
		if err := tx.Exec(
			`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
			remainingFilm, nowMs, accountID, photoItemThingType, payload.ItemMasterId,
		).Error; err != nil {
			return err
		}
		if existingPhotoID != nil {
			photoID = *existingPhotoID
		} else {
			photoID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
		}
		var stageErr error
		write, stageErr = s.stagePhoto(ctx, accountID, photoID, payload.ImageData, payload.ThumbnailImageData)
		if stageErr != nil {
			return stageErr
		}
		thumbnailKey := write.FileName + ".thumbnail"
		if strings.HasSuffix(strings.ToLower(write.FileName), ".jpg") {
			thumbnailKey = write.FileName[:len(write.FileName)-4] + ".thumbnail.jpg"
		}
		if existingPhotoID != nil {
			err = tx.Exec(
				`UPDATE photos SET image_key = ?, thumbnail_key = ?, file_name = ?, sas_token = ?, thumbnail_sas_token = ?,
				 photo_effect_master_id = ?, lock = false, use_album_page = NULL, level = 1, rarity = ?, sign_master_id = ?,
				 appeared_character_base_master_ids = ?, tagged_character_base_master_ids = ?, use_deco_page = 0,
				 photo_json = '{}'::jsonb, created_at = ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND id = ?`,
				write.FileName, thumbnailKey, write.FileName, write.SasToken, write.ThumbnailSasToken,
				plan.PhotoEffectMasterID, int32(plan.Rarity), plan.SignMasterID,
				appearedBytes, taggedBytes, nowMs, nowMs, accountID, photoID,
			).Error
		} else {
			err = tx.Exec(
				`INSERT INTO photos (id, user_id, photo_spot_master_id, image_key, thumbnail_key, photo_json, favorite,
				 created_at, updated_at, file_name, sas_token, thumbnail_sas_token, photo_effect_master_id, lock,
				 use_album_page, level, rarity, sign_master_id, appeared_character_base_master_ids,
				 tagged_character_base_master_ids, use_deco_page, revision)
				 VALUES (?, ?, NULL, ?, ?, '{}'::jsonb, false, ?, ?, ?, ?, ?, ?, false, NULL, 1, ?, ?, ?, ?, 0, 1)`,
				photoID, accountID, write.FileName, thumbnailKey, nowMs, nowMs, write.FileName,
				write.SasToken, write.ThumbnailSasToken, plan.PhotoEffectMasterID, int32(plan.Rarity), plan.SignMasterID,
				appearedBytes, taggedBytes,
			).Error
		}
		if err != nil {
			return err
		}
		album, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{
			{Value: &protocol.Item{Id: payload.ItemMasterId, ItemMasterId: payload.ItemMasterId, Stock: int32(remainingFilm)}},
			{Value: &protocol.Photo{
				Id:                             photoID,
				FileName:                       write.FileName,
				SasToken:                       write.SasToken,
				PhotoEffectMasterId:            plan.PhotoEffectMasterID,
				Lock:                           false,
				UseAlbumPage:                   nil,
				Level:                          1,
				Rarity:                         plan.Rarity,
				SignMasterId:                   plan.SignMasterID,
				GeneratedAt:                    now.UTC(),
				ThumbnailSasToken:              write.ThumbnailSasToken,
				AppearedCharacterBaseMasterIds: appearedIDs,
				TaggedCharacterBaseMasterIds:   taggedIDs,
				UseDecoPage:                    protocol.UseDecoPageFlag_None,
			}},
		}
		updates = appendAlbumLevelToUpdates(updates, album)
		mUpdates, mEffects, err := s.applyPhotoGenerationMissions(ctx, tx, accountID, nowMs, plan.Rarity)
		if err != nil {
			return err
		}
		var mainBaseID *int64
		for _, ch := range appeared {
			if ch.IsMainCharacter {
				v := ch.CharacterBaseMasterId
				mainBaseID = &v
				break
			}
		}
		cUpdates, err := s.reconcileCharacterPhotoMissions(ctx, tx, accountID, appearedIDs, mainBaseID, nowMs)
		if err != nil {
			return err
		}
		updates = mergePhotoMissionUpdates(updates, append(mUpdates, cUpdates...))
		res.Updates = updates
		res.Effects = mEffects
		res.Payload = &protocol.GeneratePhotoResult{
			PhotoId:             photoID,
			FileName:            write.FileName,
			SasToken:            write.SasToken,
			Rarity:              plan.Rarity,
			SignMasterId:        plan.SignMasterID,
			PhotoEffectMasterId: plan.PhotoEffectMasterID,
		}
		if err := publishPhotoFile(write, ctx); err != nil {
			return err
		}
		bUpdates, bEffects, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, true, false)
		if err != nil {
			return err
		}
		res.Updates = mergePhotoMissionUpdates(res.Updates, bUpdates)
		res.Effects = mergePhotoEffects(res.Effects, bEffects)
		return nil
	})
	if err != nil {
		return nil, err
	}
	committed = true
	if existingPhotoID != nil && strings.TrimSpace(oldFileName) != "" {
		s.deleteStoredPhoto(accountID, photoID, oldFileName)
	}
	s.logInfo("photo generated", zap.Int64("account_id", accountID), zap.Int64("photo_id", photoID), zap.Int64("item_master_id", payload.ItemMasterId), zap.Int32("rarity", int32(plan.Rarity)))
	return res, nil
}

func (s *PhotoService) logInfo(msg string, fields ...zap.Field) {
	if s.c.Logger != nil {
		s.c.Logger.Info(msg, fields...)
	}
}

// ---------------------------------------------------------------------------
// Mission progress helpers (shared by generation, level-up, and albums)
// ---------------------------------------------------------------------------

func mergePhotoMissionUpdates(updates []protocol.IDataObjectUnion, missionUpdates []protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	for _, mu := range missionUpdates {
		m, ok := mu.Value.(*protocol.Mission)
		if !ok || m == nil {
			updates = append(updates, mu)
			continue
		}
		filtered := updates[:0]
		for _, existing := range updates {
			if em, ok := existing.Value.(*protocol.Mission); ok && em != nil && em.MissionMasterId == m.MissionMasterId {
				continue
			}
			filtered = append(filtered, existing)
		}
		updates = append(filtered, mu)
	}
	return updates
}

func (s *PhotoService) applyPhotoGenerationMissions(ctx context.Context, tx *gorm.DB, accountID int64, nowMs int64, rarity protocol.PhotoRarities) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	emSvc := NewEventsMissionsService(s.c)
	progress := make(map[int64]int64)
	increments := map[int64]int64{200300: 1}
	comebackID := int64(0)
	_ = tx.WithContext(ctx).Raw(`SELECT comeback_campaign_id FROM user_login_states WHERE user_id = ?`, accountID).Scan(&comebackID).Error
	if comebackID == 1 && int32(rarity) >= 3 {
		increments[300050] = 1
	}
	for mid, inc := range increments {
		var cur int64
		_ = tx.WithContext(ctx).Raw(`SELECT COALESCE(SUM(progress), 0) FROM mission_progress WHERE user_id = ? AND mission_master_id = ?`, accountID, mid).Scan(&cur).Error
		progress[mid] = cur + inc
	}
	var photoCount int64
	_ = tx.WithContext(ctx).Raw(`SELECT count(*) FROM photos WHERE user_id = ?`, accountID).Scan(&photoCount).Error
	progress[10] = photoCount
	return emSvc.ReconcileMissionProgress(ctx, tx, accountID, progress, nowMs)
}

func mergePhotoEffects(dst, src []protocol.INotificationObjectUnion) []protocol.INotificationObjectUnion {
	for _, e := range src {
		mc, ok := e.Value.(*protocol.MissionCleared)
		if !ok || mc == nil {
			dst = append(dst, e)
			continue
		}
		exists := false
		for _, existing := range dst {
			em, ok := existing.Value.(*protocol.MissionCleared)
			if ok && em != nil && em.MissionMasterId == mc.MissionMasterId && em.MissionStageMasterId == mc.MissionStageMasterId {
				exists = true
				break
			}
		}
		if !exists {
			dst = append(dst, e)
		}
	}
	return dst
}

func (s *PhotoService) reconcileBeginnerPhotoMissions(ctx context.Context, tx *gorm.DB, accountID int64, nowMs int64, includePhotos, includeAlbum bool) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	if !includePhotos && !includeAlbum {
		return nil, nil, nil
	}
	progress := make(map[int64]int64)
	if includePhotos {
		var levels []int32
		if err := tx.WithContext(ctx).Raw(`SELECT level FROM photos WHERE user_id = ?`, accountID).Scan(&levels).Error; err != nil {
			return nil, nil, err
		}
		progress[10] = int64(len(levels))
		var hasLevel2 int64
		_ = tx.WithContext(ctx).Raw(`SELECT count(*) FROM photos WHERE user_id = ? AND level >= 2`, accountID).Scan(&hasLevel2).Error
		if hasLevel2 > 0 {
			progress[26] = 1
		} else {
			progress[26] = 0
		}
	}
	if includeAlbum {
		assignments, err := s.readActiveAssignments(ctx, tx, accountID)
		if err != nil {
			return nil, nil, err
		}
		if len(assignments) > 0 {
			progress[11] = 1
		} else {
			progress[11] = 0
		}
	}
	emSvc := NewEventsMissionsService(s.c)
	return emSvc.ReconcileMissionProgress(ctx, tx, accountID, progress, nowMs)
}

func (s *PhotoService) reconcileCharacterPhotoMissions(ctx context.Context, tx *gorm.DB, accountID int64, appearedIDs []int64, mainBaseID *int64, nowMs int64) ([]protocol.IDataObjectUnion, error) {
	if len(appearedIDs) == 0 {
		return nil, nil
	}
	rows := make([]struct {
		ID                    int64  `gorm:"column:id"`
		CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
	}, 0)
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, character_base_master_id FROM character_instances
		 WHERE user_id = ? AND character_base_master_id IN ? AND character_base_master_id > 0 ORDER BY id`,
		accountID, appearedIDs,
	).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	byBase := make(map[int64][]int64)
	for _, r := range rows {
		if r.CharacterBaseMasterID != nil {
			byBase[*r.CharacterBaseMasterID] = append(byBase[*r.CharacterBaseMasterID], r.ID)
		}
	}
	updates := make([]protocol.IDataObjectUnion, 0)
	for baseID, instIDs := range byBase {
		var existing struct {
			ID                   int64 `gorm:"column:id"`
			Progress             int64 `gorm:"column:progress"`
			CurrentStageMasterID int64 `gorm:"column:current_stage_master_id"`
			ClearedStageOrder    int32 `gorm:"column:cleared_stage_order"`
			RewardStageOrder     int32 `gorm:"column:reward_received_stage_order"`
			CompletedLevel       int32 `gorm:"column:completed_level"`
			ProtocolObjectID     int64 `gorm:"column:protocol_object_id"`
		}
		inc := int64(0)
		if mainBaseID != nil && *mainBaseID == baseID {
			inc = 1
		}
		err := tx.WithContext(ctx).Raw(
			`SELECT id, progress, current_stage_master_id, cleared_stage_order, reward_received_stage_order,
			        completed_level, protocol_object_id
			 FROM character_missions WHERE character_instance_id IN ? AND mission_master_id = 9
			 ORDER BY id LIMIT 1 FOR UPDATE`,
			instIDs,
		).Scan(&existing).Error
		if err != nil {
			return nil, err
		}
		if existing.ID == 0 {
			if inc == 0 {
				continue
			}
			protoID, err := s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return nil, err
			}
			var stageID int64
			_ = tx.WithContext(ctx).Raw(`SELECT current_stage_master_id FROM character_missions WHERE character_instance_id = ? LIMIT 1`, instIDs[0]).Scan(&stageID).Error
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO character_missions
				 (user_id, character_instance_id, mission_master_id, progress, status, current_stage_master_id, protocol_object_id, updated_at, revision)
				 VALUES (?, ?, 9, ?, 0, ?, ?, ?, 1)`,
				accountID, instIDs[0], inc, stageID, protoID, nowMs,
			).Error; err != nil {
				return nil, err
			}
			existing.ProtocolObjectID = protoID
			existing.Progress = inc
			existing.CurrentStageMasterID = stageID
		} else {
			existing.Progress += inc
			if err := tx.WithContext(ctx).Exec(
				`UPDATE character_missions SET progress = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
				existing.Progress, nowMs, existing.ID,
			).Error; err != nil {
				return nil, err
			}
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.CharacterMission{
			Id:                       existing.ProtocolObjectID,
			CharacterBaseMasterId:    baseID,
			CharacterMissionMasterId: 9,
			CurrentStageMasterId:     existing.CurrentStageMasterID,
			CurrentCount:             existing.Progress,
			ClearedStageOrder:        existing.ClearedStageOrder,
			RewardReceivedStageOrder: existing.RewardStageOrder,
			CompletedLevel:           existing.CompletedLevel,
		}})
	}
	return updates, nil
}

// ---------------------------------------------------------------------------
// PhotoManagementService: Sell, LevelUp, GeneratePhotos, Regenerate, SwitchLock
// ---------------------------------------------------------------------------

func (s *PhotoService) grantItemRewards(ctx context.Context, tx *gorm.DB, accountID int64, rewards map[int64]int64, nowMs int64) ([]protocol.IDataObjectUnion, error) {
	ids := make([]int64, 0, len(rewards))
	for id, qty := range rewards {
		if qty > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	updates := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, itemMasterID := range ids {
		qty := rewards[itemMasterID]
		var row struct {
			Quantity int64 `gorm:"column:quantity"`
		}
		res := tx.WithContext(ctx).Raw(
			`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`,
			accountID, photoItemThingType, itemMasterID,
		).Scan(&row)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			protoID, err := s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return nil, err
			}
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, protocol_object_id, acquired_at, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, ?, ?, 1)`,
				accountID, photoItemThingType, itemMasterID, qty, protoID, nowMs, nowMs,
			).Error; err != nil {
				return nil, err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(
				`UPDATE asset_item_stacks SET quantity = quantity + ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
				qty, nowMs, accountID, photoItemThingType, itemMasterID,
			).Error; err != nil {
				return nil, err
			}
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: s.readItem(ctx, tx, accountID, itemMasterID)})
	}
	return updates, nil
}

func (s *PhotoService) resolveSellRewards(photos []photoRow) (map[int64]int64, error) {
	md := s.masterDB()
	if md == nil || md.PhotoLevelUpItemGroupMaster == nil {
		return nil, photoReject(500, "photo_sell_master_not_found")
	}
	type groupKey struct {
		rarity    string
		baseLevel int32
	}
	masters := make(map[groupKey]protocol.PhotoLevelUpItemGroupMaster)
	for _, row := range md.PhotoLevelUpItemGroupMaster.All() {
		if row.BaseLevel <= 0 || row.Rarity < protocol.PhotoRarities_Rare1 || row.Rarity > protocol.PhotoRarities_Rare5 {
			continue
		}
		key := groupKey{rarity: fmt.Sprintf("Rare%d", int32(row.Rarity)), baseLevel: row.BaseLevel}
		if _, ok := masters[key]; !ok {
			masters[key] = row
		}
	}
	type photoGroup struct {
		rarity int32
		level  int32
	}
	counts := make(map[photoGroup]int64)
	for _, p := range photos {
		counts[photoGroup{rarity: p.Rarity, level: p.Level}]++
	}
	rewards := make(map[int64]int64)
	for pg, count := range counts {
		rarityName := fmt.Sprintf("Rare%d", pg.rarity)
		master, found := masters[groupKey{rarity: rarityName, baseLevel: pg.level}]
		if !found {
			var bestLevel int32 = -1
			for k, m := range masters {
				if k.rarity == rarityName && k.baseLevel <= pg.level && k.baseLevel > bestLevel {
					bestLevel = k.baseLevel
					master = m
					found = true
				}
			}
		}
		if !found {
			return nil, photoReject(500, "photo_sell_master_not_found")
		}
		if len(master.Items) == 0 {
			return nil, photoReject(500, "photo_sell_master_invalid")
		}
		for _, item := range master.Items {
			if item == nil || item.ItemMasterId <= 0 || item.RequiredQuantity <= 0 {
				return nil, photoReject(500, "photo_sell_master_invalid")
			}
			rewards[item.ItemMasterId] += int64(item.RequiredQuantity) * count
		}
	}
	return rewards, nil
}

// SellPhotos sells up to 10 unlocked photos, granting master-defined rewards.
func (s *PhotoService) SellPhotos(ctx context.Context, accountID int64, photoIDs []int64) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || len(photoIDs) == 0 || len(photoIDs) > maxSellBatch {
		return nil, photoReject(400, "invalid_photo_ids")
	}
	seen := make(map[int64]bool)
	ids := make([]int64, 0, len(photoIDs))
	for _, id := range photoIDs {
		if id <= 0 {
			return nil, photoReject(400, "invalid_photo_ids")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	nowMs := s.nowMs()
	deletedFiles := make([]struct {
		id       int64
		fileName string
	}, 0, len(ids))
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		rows := make([]photoRow, 0, len(ids))
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND id IN ?", accountID, ids).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != len(ids) {
			return photoReject(404, "photo_not_found")
		}
		for _, row := range rows {
			if row.Lock {
				return photoReject(409, "photo_locked")
			}
		}
		rewards, err := s.resolveSellRewards(rows)
		if err != nil {
			return err
		}
		grantUpdates, err := s.grantItemRewards(ctx, tx, accountID, rewards, nowMs)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`DELETE FROM photos WHERE user_id = ? AND id IN ?`, accountID, ids).Error; err != nil {
			return err
		}
		album, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		res.Updates = append(grantUpdates, protocol.IDataObjectUnion{Value: album})
		deletes := make([]any, 0, len(rows))
		for _, row := range rows {
			deletes = append(deletes, &protocol.DeletedDataObject{TypeName: "Photo", Id: row.ID})
			fn := ""
			if row.FileName != nil {
				fn = *row.FileName
			}
			deletedFiles = append(deletedFiles, struct {
				id       int64
				fileName string
			}{id: row.ID, fileName: fn})
		}
		res.Deletes = deletes
		bUpdates, _, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, true, false)
		res.Updates = mergePhotoMissionUpdates(res.Updates, bUpdates)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, f := range deletedFiles {
		s.deleteStoredPhoto(accountID, f.id, f.fileName)
	}
	return res, nil
}

// LevelUpPhoto raises a photo's level to AfterLevel, charging coin and items.
func (s *PhotoService) LevelUpPhoto(ctx context.Context, accountID int64, payload protocol.LevelUpPhotoPayload) (*PhotoResponse[*protocol.LevelUpPhotoResult], error) {
	if accountID <= 0 || payload.PhotoId <= 0 || payload.AfterLevel <= 0 {
		return nil, photoReject(400, "invalid_photo_level_up")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.LevelUpPhotoResult{})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, payload.PhotoId, true)
		if err != nil {
			return err
		}
		beforeLevel := photo.Level
		if beforeLevel < 0 {
			beforeLevel = 0
		}
		if payload.AfterLevel <= beforeLevel {
			return photoReject(409, "photo_level_not_increased")
		}
		md := s.masterDB()
		if md == nil || md.PhotoLevelUpItemGroupMaster == nil {
			return photoReject(500, "photo_level_up_master_not_found")
		}
		masters := md.PhotoLevelUpItemGroupMaster.All()
		var totalCoin int64
		itemCosts := make(map[int64]int64)
		for level := beforeLevel; level < payload.AfterLevel; level++ {
			var step *protocol.PhotoLevelUpItemGroupMaster
			for i := range masters {
				if masters[i].Rarity == protocol.PhotoRarities(photo.Rarity) && masters[i].BaseLevel == level {
					step = &masters[i]
					break
				}
			}
			if step == nil {
				return photoReject(500, "photo_level_up_master_not_found")
			}
			totalCoin += int64(step.RequiredCoin)
			for _, item := range step.Items {
				if item != nil && item.ItemMasterId > 0 && item.RequiredQuantity > 0 {
					itemCosts[item.ItemMasterId] += int64(item.RequiredQuantity)
				}
			}
		}
		if totalCoin > 0 {
			var freeAmount int64
			wres := tx.WithContext(ctx).Raw(
				`SELECT free_amount FROM asset_wallets WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0 FOR UPDATE`,
				accountID, photoCoinCurrencyType,
			).Scan(&freeAmount)
			if wres.Error != nil {
				return wres.Error
			}
			if wres.RowsAffected == 0 || freeAmount < totalCoin {
				return photoReject(409, "insufficient_coin")
			}
			if err := tx.WithContext(ctx).Exec(
				`UPDATE asset_wallets SET free_amount = free_amount - ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0`,
				totalCoin, nowMs, accountID, photoCoinCurrencyType,
			).Error; err != nil {
				return err
			}
		}
		itemIDs := make([]int64, 0, len(itemCosts))
		for itemID := range itemCosts {
			itemIDs = append(itemIDs, itemID)
		}
		sort.Slice(itemIDs, func(i, j int) bool { return itemIDs[i] < itemIDs[j] })
		for _, itemID := range itemIDs {
			cost := itemCosts[itemID]
			var qty int64
			ires := tx.WithContext(ctx).Raw(
				`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`,
				accountID, photoItemThingType, itemID,
			).Scan(&qty)
			if ires.Error != nil {
				return ires.Error
			}
			if ires.RowsAffected == 0 || qty < cost {
				return photoReject(409, "insufficient_item")
			}
			if err := tx.WithContext(ctx).Exec(
				`UPDATE asset_item_stacks SET quantity = quantity - ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
				cost, nowMs, accountID, photoItemThingType, itemID,
			).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE photos SET level = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`,
			payload.AfterLevel, nowMs, accountID, payload.PhotoId,
		).Error; err != nil {
			return err
		}
		album, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		updatedPhoto := *photo
		updatedPhoto.Level = payload.AfterLevel
		updates := []protocol.IDataObjectUnion{
			{Value: s.photoToProtocol(&updatedPhoto)},
			{Value: album},
		}
		if totalCoin > 0 {
			currency, err := s.readCurrency(ctx, tx, accountID)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: currency})
		}
		for _, itemID := range itemIDs {
			updates = append(updates, protocol.IDataObjectUnion{Value: s.readItem(ctx, tx, accountID, itemID)})
		}
		emSvc := NewEventsMissionsService(s.c)
		progress := make(map[int64]int64)
		var curLevelUp int64
		_ = tx.WithContext(ctx).Raw(`SELECT COALESCE(SUM(progress), 0) FROM mission_progress WHERE user_id = ? AND mission_master_id = 200400`, accountID).Scan(&curLevelUp).Error
		progress[200400] = curLevelUp + int64(payload.AfterLevel-beforeLevel)
		if payload.AfterLevel >= 2 {
			progress[26] = 1
		} else {
			progress[26] = 0
		}
		var comebackID int64
		_ = tx.WithContext(ctx).Raw(`SELECT comeback_campaign_id FROM user_login_states WHERE user_id = ?`, accountID).Scan(&comebackID).Error
		if comebackID == 2 {
			var curComeback int64
			_ = tx.WithContext(ctx).Raw(`SELECT COALESCE(SUM(progress), 0) FROM mission_progress WHERE user_id = ? AND mission_master_id = 300120`, accountID).Scan(&curComeback).Error
			progress[300120] = curComeback + int64(payload.AfterLevel-beforeLevel)
		}
		mUpdates, mEffects, err := emSvc.ReconcileMissionProgress(ctx, tx, accountID, progress, nowMs)
		if err != nil {
			return err
		}
		res.Updates = mergePhotoMissionUpdates(updates, mUpdates)
		res.Effects = mEffects
		res.Payload = &protocol.LevelUpPhotoResult{
			PhotoId:     payload.PhotoId,
			BeforeLevel: beforeLevel,
			AfterLevel:  payload.AfterLevel,
		}
		bUpdates, bEffects, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, true, false)
		res.Updates = mergePhotoMissionUpdates(res.Updates, bUpdates)
		res.Effects = mergePhotoEffects(res.Effects, bEffects)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// GeneratePhotos generates up to 20 photos, returning combined updates and effects.
func (s *PhotoService) GeneratePhotos(ctx context.Context, accountID int64, payloads []protocol.GeneratePhotoPayload) (*PhotoResponse[[]*protocol.GeneratePhotoResult], error) {
	if accountID <= 0 || len(payloads) == 0 || len(payloads) > maxGeneratePhotosBatch {
		return nil, photoReject(400, "invalid_generate_photos_payload")
	}
	results := make([]*protocol.GeneratePhotoResult, 0, len(payloads))
	updates := make([]protocol.IDataObjectUnion, 0)
	effects := make([]protocol.INotificationObjectUnion, 0)
	for _, payload := range payloads {
		res, err := s.GeneratePhoto(ctx, accountID, payload)
		if err != nil {
			return nil, err
		}
		results = append(results, res.Payload)
		updates = append(updates, res.Updates...)
		effects = append(effects, res.Effects...)
	}
	out := newPhotoResponse(results)
	out.Updates = updates
	out.Effects = effects
	return out, nil
}

// RegeneratePhoto regenerates an existing unlocked photo, reusing stored images if omitted.
func (s *PhotoService) RegeneratePhoto(ctx context.Context, accountID int64, photoID int64, payload protocol.GeneratePhotoPayload) (*PhotoResponse[*protocol.GeneratePhotoResult], error) {
	if accountID <= 0 || photoID <= 0 {
		return nil, photoReject(400, "invalid_regenerate_payload")
	}
	photo, err := s.readPhotoRow(ctx, s.c.DB, accountID, photoID, false)
	if err != nil {
		return nil, err
	}
	if photo.Lock {
		return nil, photoReject(409, "photo_locked")
	}
	storedName := ""
	if photo.FileName != nil {
		storedName = *photo.FileName
	}
	if len(payload.ImageData) == 0 || len(payload.ThumbnailImageData) == 0 {
		if strings.TrimSpace(storedName) == "" {
			return nil, photoReject(409, "photo_content_unavailable")
		}
		orig, okOrig := s.ResolvePhotoFile(storedName, false)
		thumb, okThumb := s.ResolvePhotoFile(storedName, true)
		if !okOrig || !okThumb {
			return nil, photoReject(409, "photo_content_unavailable")
		}
		if len(payload.ImageData) == 0 {
			data, err := os.ReadFile(orig.Path)
			if err != nil {
				return nil, photoReject(409, "photo_content_unavailable")
			}
			payload.ImageData = data
		}
		if len(payload.ThumbnailImageData) == 0 {
			data, err := os.ReadFile(thumb.Path)
			if err != nil {
				return nil, photoReject(409, "photo_content_unavailable")
			}
			payload.ThumbnailImageData = data
		}
	}
	return s.generateCore(ctx, accountID, &photoID, payload)
}

// SwitchPhotoLock toggles the lock flag on a photo.
func (s *PhotoService) SwitchPhotoLock(ctx context.Context, accountID, photoID int64) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || photoID <= 0 {
		return nil, photoReject(400, "invalid_photo_id")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, photoID, true)
		if err != nil {
			return err
		}
		photo.Lock = !photo.Lock
		photo.UpdatedAt = nowMs
		photo.Revision++
		if err := tx.WithContext(ctx).Exec(
			`UPDATE photos SET lock = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`,
			photo.Lock, nowMs, accountID, photoID,
		).Error; err != nil {
			return err
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: s.photoToProtocol(photo)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// FinishGeneratePhoto completes synchronous generation (idempotent success).
func (s *PhotoService) FinishGeneratePhoto(ctx context.Context, accountID int64) (*protocol.BooleanResult, error) {
	if accountID <= 0 {
		return nil, photoReject(401, "unauthorized")
	}
	return &protocol.BooleanResult{IsSuccess: true}, nil
}

// ---------------------------------------------------------------------------
// PhotoEditService: SetCharacterBaseTags, ChangePhotoAbility, AbilityVarietyUp
// ---------------------------------------------------------------------------

func (s *PhotoService) SetCharacterBaseTags(ctx context.Context, accountID int64, payload protocol.SetPhotoTagPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.PhotoId <= 0 {
		return nil, photoReject(400, "invalid_photo_id")
	}
	tagIDs := payload.CharacterBaseIds
	if tagIDs == nil {
		tagIDs = []int64{}
	}
	if len(tagIDs) > maxPhotoTagCount {
		return nil, photoReject(400, "invalid_tags")
	}
	seen := make(map[int64]bool, len(tagIDs))
	for _, id := range tagIDs {
		if id <= 0 || seen[id] {
			return nil, photoReject(400, "invalid_tags")
		}
		seen[id] = true
	}
	md := s.masterDB()
	if md != nil && md.CharacterBaseMaster != nil {
		for _, id := range tagIDs {
			if _, ok := md.CharacterBaseMaster.Find(id); !ok {
				return nil, photoReject(404, "character_base_master_not_found")
			}
		}
	}
	tagBytes, err := msgpack.Marshal(tagIDs)
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, payload.PhotoId, true)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE photos SET tagged_character_base_master_ids = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`,
			tagBytes, nowMs, accountID, payload.PhotoId,
		).Error; err != nil {
			return err
		}
		photo.TaggedCharacterIDs = tagBytes
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: s.photoToProtocol(photo)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *PhotoService) consumeItem(ctx context.Context, tx *gorm.DB, accountID, itemMasterID int64, quantity int32, nowMs int64) error {
	if quantity <= 0 {
		return nil
	}
	var stock int64
	res := tx.WithContext(ctx).Raw(
		`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`,
		accountID, photoItemThingType, itemMasterID,
	).Scan(&stock)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 || stock < int64(quantity) {
		return photoReject(409, "insufficient_item")
	}
	return tx.WithContext(ctx).Exec(
		`UPDATE asset_item_stacks SET quantity = quantity - ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
		quantity, nowMs, accountID, photoItemThingType, itemMasterID,
	).Error
}

// ChangePhotoAbility consumes a change item to switch the photo's ability type group.
func (s *PhotoService) ChangePhotoAbility(ctx context.Context, accountID int64, payload protocol.ChangePhotoAbilityPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.PhotoId <= 0 || payload.ItemMasterId <= 0 || payload.PhotoEffectTypeGroupMasterId <= 0 {
		return nil, photoReject(400, "invalid_change_ability_request")
	}
	md := s.masterDB()
	if md == nil || md.PhotoEffectTypeGroupMaster == nil {
		return nil, photoReject(404, "photo_effect_type_group_not_found")
	}
	var typeGroup *protocol.PhotoEffectTypeGroupMaster
	for _, row := range md.PhotoEffectTypeGroupMaster.All() {
		if row.Id == payload.PhotoEffectTypeGroupMasterId {
			copyRow := row
			typeGroup = &copyRow
			break
		}
	}
	if typeGroup == nil {
		return nil, photoReject(404, "photo_effect_type_group_not_found")
	}
	if !typeGroup.CanUseItem {
		return nil, photoReject(409, "photo_effect_type_group_not_changeable")
	}
	var changeItem *protocol.PhotoEffectChangeItemMaster
	if md.PhotoEffectChangeItemMaster != nil {
		for _, row := range md.PhotoEffectChangeItemMaster.All() {
			if row.ItemMasterId == payload.ItemMasterId &&
				row.PhotoEffectTypeGroupMasterId == payload.PhotoEffectTypeGroupMasterId &&
				row.RequiredQuantity > 0 {
				copyRow := row
				changeItem = &copyRow
				break
			}
		}
	}
	if changeItem == nil {
		return nil, photoReject(400, "invalid_change_item")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, payload.PhotoId, true)
		if err != nil {
			return err
		}
		current, err := s.getCurrentPhotoEffect(photo)
		if err != nil {
			return err
		}
		candidates := make([]protocol.PhotoEffectMaster, 0)
		for _, row := range md.PhotoEffectMaster.All() {
			if row.Id > 0 && row.PhotoEffectGroupMasterId == current.PhotoEffectGroupMasterId &&
				row.PhotoEffectTypeGroupMasterId != nil && *row.PhotoEffectTypeGroupMasterId == payload.PhotoEffectTypeGroupMasterId {
				candidates = append(candidates, row)
			}
		}
		if len(candidates) == 0 {
			return photoReject(409, "photo_effect_not_available_for_character")
		}
		sort.Slice(candidates, func(i, j int) bool {
			vi, vj := int32(0), int32(0)
			if candidates[i].Variety != nil {
				vi = *candidates[i].Variety
			}
			if candidates[j].Variety != nil {
				vj = *candidates[j].Variety
			}
			if vi != vj {
				return vi < vj
			}
			return candidates[i].Id < candidates[j].Id
		})
		newEffectID := candidates[0].Id
		if err := s.consumeItem(ctx, tx, accountID, payload.ItemMasterId, changeItem.RequiredQuantity, nowMs); err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE photos SET photo_effect_master_id = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`,
			newEffectID, nowMs, accountID, payload.PhotoId,
		).Error; err != nil {
			return err
		}
		photo.PhotoEffectMasterID = &newEffectID
		res.Updates = []protocol.IDataObjectUnion{
			{Value: s.photoToProtocol(photo)},
			{Value: s.readItem(ctx, tx, accountID, payload.ItemMasterId)},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *PhotoService) getCurrentPhotoEffect(photo *photoRow) (*protocol.PhotoEffectMaster, error) {
	if photo.PhotoEffectMasterID == nil {
		return nil, photoReject(409, "photo_has_no_effect")
	}
	md := s.masterDB()
	if md == nil || md.PhotoEffectMaster == nil {
		return nil, photoReject(500, "photo_effect_master_missing")
	}
	effect, ok := md.PhotoEffectMaster.Find(*photo.PhotoEffectMasterID)
	if !ok {
		return nil, photoReject(500, "photo_effect_master_missing")
	}
	return &effect, nil
}

// AbilityVarietyUp raises a photo ability's variety level using item 130306.
func (s *PhotoService) AbilityVarietyUp(ctx context.Context, accountID int64, payload protocol.AbilityVarietyUpPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.PhotoId <= 0 || payload.VarietyTo <= 0 || payload.ItemMasterId <= 0 {
		return nil, photoReject(400, "invalid_variety_up_request")
	}
	if payload.ItemMasterId != varietyUpItemMasterID {
		return nil, photoReject(400, "invalid_variety_up_item")
	}
	md := s.masterDB()
	if md == nil || md.PhotoEffectMaster == nil {
		return nil, photoReject(500, "photo_effect_master_missing")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		photo, err := s.readPhotoRow(ctx, tx, accountID, payload.PhotoId, true)
		if err != nil {
			return err
		}
		current, err := s.getCurrentPhotoEffect(photo)
		if err != nil {
			return err
		}
		if current.Variety == nil || *current.Variety <= 0 {
			return photoReject(409, "photo_effect_has_no_variety")
		}
		currentVariety := *current.Variety
		if payload.VarietyTo <= currentVariety {
			res.Updates = []protocol.IDataObjectUnion{{Value: s.photoToProtocol(photo)}}
			return nil
		}
		if md.PhotoEffectTypeGroupMaster == nil || current.PhotoEffectTypeGroupMasterId == nil {
			return photoReject(500, "photo_effect_type_group_not_found")
		}
		tg, ok := md.PhotoEffectTypeGroupMaster.Find(*current.PhotoEffectTypeGroupMasterId)
		if !ok {
			return photoReject(500, "photo_effect_type_group_not_found")
		}
		if tg.PhotoEffectMaxVariety <= 0 || payload.VarietyTo > tg.PhotoEffectMaxVariety {
			return photoReject(400, "variety_exceeds_max")
		}
		var totalCost int64
		stepCount := 0
		if md.PhotoEffectVarietyUpDetailMaster != nil {
			for _, row := range md.PhotoEffectVarietyUpDetailMaster.All() {
				if row.PhotoEffectTypeGroupMasterId == *current.PhotoEffectTypeGroupMasterId &&
					row.CurrentVariety >= currentVariety && row.CurrentVariety < payload.VarietyTo && row.RequiredQuantity > 0 {
					totalCost += int64(row.RequiredQuantity)
					stepCount++
				}
			}
		}
		if int32(stepCount) != payload.VarietyTo-currentVariety {
			return photoReject(500, "variety_up_master_incomplete")
		}
		var newEffectID int64
		for _, row := range md.PhotoEffectMaster.All() {
			if row.Id > 0 && row.PhotoEffectGroupMasterId == current.PhotoEffectGroupMasterId &&
				row.PhotoEffectTypeGroupMasterId != nil && *row.PhotoEffectTypeGroupMasterId == *current.PhotoEffectTypeGroupMasterId &&
				row.Variety != nil && *row.Variety == payload.VarietyTo {
				newEffectID = row.Id
				break
			}
		}
		if newEffectID == 0 {
			return photoReject(409, "photo_effect_variety_not_available")
		}
		if err := s.consumeItem(ctx, tx, accountID, payload.ItemMasterId, int32(totalCost), nowMs); err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE photos SET photo_effect_master_id = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`,
			newEffectID, nowMs, accountID, payload.PhotoId,
		).Error; err != nil {
			return err
		}
		photo.PhotoEffectMasterID = &newEffectID
		res.Updates = []protocol.IDataObjectUnion{
			{Value: s.photoToProtocol(photo)},
			{Value: s.readItem(ctx, tx, accountID, payload.ItemMasterId)},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// WatchMusicVideo and WatchTheaterStory
// ---------------------------------------------------------------------------

var jstZone = time.FixedZone("JST", 9*60*60)

func masterJstWireTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), jstZone).UTC()
}

// WatchMusicVideo marks a music video as watched, creating user_music_videos if missing.
func (s *PhotoService) WatchMusicVideo(ctx context.Context, accountID, musicVideoMasterID int64) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || musicVideoMasterID <= 0 {
		return nil, photoReject(400, "invalid_parameter")
	}
	md := s.masterDB()
	if md == nil || md.MusicVideoMaster == nil {
		return nil, photoReject(404, "music_video_master_not_found")
	}
	master, ok := md.MusicVideoMaster.Find(musicVideoMasterID)
	if !ok || master.Id <= 0 || master.MusicMasterId <= 0 || master.DisplayStartAt.IsZero() {
		return nil, photoReject(404, "music_video_master_not_found")
	}
	now := s.nowTime()
	startAt := masterJstWireTime(master.DisplayStartAt)
	if startAt.After(now) || (master.DisplayEndAt != nil && !master.DisplayEndAt.IsZero() && !now.Before(masterJstWireTime(*master.DisplayEndAt))) {
		return nil, photoReject(404, "music_video_master_not_found")
	}
	nowMs := now.UnixMilli()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Exec(`SET TRANSACTION ISOLATION LEVEL SERIALIZABLE`).Error; err != nil {
			return err
		}
		var row struct {
			ID               int64 `gorm:"column:id"`
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		qerr := tx.WithContext(ctx).Raw(
			`SELECT id, protocol_object_id FROM user_music_videos WHERE user_id = ? AND music_video_master_id = ? FOR UPDATE`,
			accountID, musicVideoMasterID,
		).Scan(&row).Error
		if qerr != nil {
			return qerr
		}
		protoID := row.ProtocolObjectID
		if row.ID == 0 {
			var err error
			protoID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO user_music_videos (user_id, protocol_object_id, music_video_master_id, first_watched_at, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, 1)`,
				accountID, protoID, musicVideoMasterID, nowMs, nowMs,
			).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(
				`UPDATE user_music_videos SET updated_at = ?, revision = revision + 1 WHERE id = ?`,
				nowMs, row.ID,
			).Error; err != nil {
				return err
			}
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.MusicVideo{
			Id: protoID, MusicVideoMasterId: musicVideoMasterID,
		}})
		return nil
	})
	if err != nil {
		if isSerializationFailure(err) {
			return s.WatchMusicVideo(ctx, accountID, musicVideoMasterID)
		}
		return nil, err
	}
	return res, nil
}

func isSerializationFailure(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "40001") || strings.Contains(msg, "could not serialize") || strings.Contains(msg, "deadlock detected") || strings.Contains(msg, "40p01")
}

// WatchTheaterStory marks a theater story as viewed after validating period and chapter prerequisites.
func (s *PhotoService) WatchTheaterStory(ctx context.Context, accountID, theaterStoryMasterID int64) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || theaterStoryMasterID <= 0 {
		return nil, photoReject(400, "invalid_parameter")
	}
	md := s.masterDB()
	if md == nil || md.TheaterStoryMaster == nil {
		return nil, photoReject(400, "theater_story_master_not_found")
	}
	var story *protocol.TheaterStoryMaster
	for _, row := range md.TheaterStoryMaster.All() {
		if row.Id == theaterStoryMasterID {
			copyRow := row
			story = &copyRow
			break
		}
	}
	if story == nil {
		return nil, photoReject(400, "theater_story_master_not_found")
	}
	if story.DisplayStartAt.IsZero() || story.DisplayEndAt.IsZero() {
		return nil, photoReject(400, "theater_story_master_invalid_display_period")
	}
	now := s.nowTime()
	startAt := time.Date(story.DisplayStartAt.Year(), story.DisplayStartAt.Month(), story.DisplayStartAt.Day(), story.DisplayStartAt.Hour(), story.DisplayStartAt.Minute(), story.DisplayStartAt.Second(), story.DisplayStartAt.Nanosecond(), time.UTC)
	endAt := time.Date(story.DisplayEndAt.Year(), story.DisplayEndAt.Month(), story.DisplayEndAt.Day(), story.DisplayEndAt.Hour(), story.DisplayEndAt.Minute(), story.DisplayEndAt.Second(), story.DisplayEndAt.Nanosecond(), time.UTC)
	if now.Before(startAt) || !now.Before(endAt) {
		return nil, photoReject(400, "theater_story_not_available")
	}
	type chapterInfo struct {
		RequiredID int64
	}
	chapters := make([]chapterInfo, 0)
	if md.TheaterChapterMaster != nil {
		for _, ch := range md.TheaterChapterMaster.All() {
			for _, id := range ch.TheaterStoryMasterIds {
				if id == theaterStoryMasterID {
					chapters = append(chapters, chapterInfo{RequiredID: ch.RequiredReadEpisodeMasterId})
					break
				}
			}
		}
	}
	if len(chapters) == 0 {
		return nil, photoReject(400, "theater_chapter_master_not_found")
	}
	nowMs := now.UnixMilli()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Exec(`SET TRANSACTION ISOLATION LEVEL SERIALIZABLE`).Error; err != nil {
			return err
		}
		requiredIDs := make([]int64, 0)
		hasNoPrereq := false
		seen := make(map[int64]bool)
		for _, ch := range chapters {
			if ch.RequiredID > 0 {
				if !seen[ch.RequiredID] {
					seen[ch.RequiredID] = true
					requiredIDs = append(requiredIDs, ch.RequiredID)
				}
			} else {
				hasNoPrereq = true
			}
		}
		hasRead := hasNoPrereq
		if !hasRead && len(requiredIDs) > 0 {
			var cnt int64
			if err := tx.WithContext(ctx).Raw(
				`SELECT count(*) FROM story_episode_states WHERE user_id = ? AND episode_master_id IN ? AND status >= 2`,
				accountID, requiredIDs,
			).Scan(&cnt).Error; err != nil {
				return err
			}
			hasRead = cnt > 0
		}
		if !hasRead {
			return photoReject(400, "required_episode_not_read")
		}
		var row struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
			Status           int32 `gorm:"column:status"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT protocol_object_id, status FROM theater_story_states WHERE user_id = ? AND theater_story_master_id = ? FOR UPDATE`,
			accountID, theaterStoryMasterID,
		).Scan(&row).Error; err != nil {
			return err
		}
		protoID := row.ProtocolObjectID
		if protoID == 0 {
			var err error
			protoID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO theater_story_states (user_id, theater_story_master_id, status, viewed_at, protocol_object_id, updated_at, revision)
				 VALUES (?, ?, 1, ?, ?, ?, 1)`,
				accountID, theaterStoryMasterID, nowMs, protoID, nowMs,
			).Error; err != nil {
				return err
			}
		} else if row.Status <= 0 {
			if err := tx.WithContext(ctx).Exec(
				`UPDATE theater_story_states SET status = 1, viewed_at = ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND theater_story_master_id = ?`,
				nowMs, nowMs, accountID, theaterStoryMasterID,
			).Error; err != nil {
				return err
			}
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.TheaterStory{
			Id: protoID, TheaterStoryMasterId: theaterStoryMasterID,
		}})
		return nil
	})
	if err != nil {
		if isSerializationFailure(err) {
			return s.WatchTheaterStory(ctx, accountID, theaterStoryMasterID)
		}
		return nil, err
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// AlbumPhotoUsageSynchronizer
// ---------------------------------------------------------------------------

func isSupportedArrangementPage(page int32) bool {
	return (page >= 1 && page <= maxArrangementPageNumber) || (page >= 101 && page <= 100+maxArrangementPageNumber)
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

type albumPageRow struct {
	ID                 int64  `gorm:"column:id"`
	AlbumID            int64  `gorm:"column:album_id"`
	PageIndex          int32  `gorm:"column:page_index"`
	LayoutType         int32  `gorm:"column:layout_type"`
	PageJSON           string `gorm:"column:page_json"`
	ItemsMessagePack   []byte `gorm:"column:items_msgpack"`
	Publishing         bool   `gorm:"column:publishing"`
	AlbumThemeMasterID *int64 `gorm:"column:album_theme_master_id"`
	UpdatedAt          int64  `gorm:"column:updated_at"`
	Revision           int64  `gorm:"column:revision"`
	SlotIndex          int32  `gorm:"column:slot_index"`
	UserID             int64  `gorm:"column:user_id"`
}

func (p *albumPageRow) toProtocol() *protocol.AlbumPage {
	items := p.ItemsMessagePack
	if items == nil {
		items = []byte(p.PageJSON)
	}
	return &protocol.AlbumPage{
		Id:                 p.ID,
		Page:               p.PageIndex,
		EditType:           protocol.EditTypes(p.LayoutType),
		Publishing:         p.Publishing,
		Items:              items,
		AlbumThemeMasterId: p.AlbumThemeMasterID,
	}
}

func decodeAlbumPagePhotoIDs(page *albumPageRow) ([]int64, error) {
	switch protocol.EditTypes(page.LayoutType) {
	case protocol.EditTypes_SimpleEdit:
		var params protocol.AlbumSimpleEditParameters
		if err := decodeMsgpackPayload(page.ItemsMessagePack, &params); err != nil {
			return nil, err
		}
		photos := append([]*protocol.AlbumSimpleEditPhoto(nil), params.Photos...)
		sort.SliceStable(photos, func(i, j int) bool {
			if photos[i] == nil {
				return false
			}
			if photos[j] == nil {
				return true
			}
			return photos[i].Order < photos[j].Order
		})
		ids := make([]int64, 0, len(photos))
		seen := make(map[int64]bool)
		for _, item := range photos {
			if item != nil && item.PhotoId > 0 && !seen[item.PhotoId] {
				seen[item.PhotoId] = true
				ids = append(ids, item.PhotoId)
			}
		}
		return ids, nil
	case protocol.EditTypes_DetailEdit:
		var params protocol.AlbumDetailEditParameters
		if err := decodeMsgpackPayload(page.ItemsMessagePack, &params); err != nil {
			return nil, err
		}
		ids := make([]int64, 0)
		seen := make(map[int64]bool)
		for _, item := range params.Items {
			if item != nil && item.AlbumItemType == protocol.AlbumItemTypes_Photo && item.ItemId > 0 && !seen[item.ItemId] {
				seen[item.ItemId] = true
				ids = append(ids, item.ItemId)
			}
		}
		return ids, nil
	default:
		return nil, nil
	}
}

func (s *PhotoService) readActiveAssignments(ctx context.Context, db *gorm.DB, accountID int64) (map[int64]int32, error) {
	var presetOrder int32
	if err := db.WithContext(ctx).Raw(`SELECT current_preset_order FROM user_album_states WHERE user_id = ?`, accountID).Scan(&presetOrder).Error; err != nil {
		return nil, err
	}
	var pages []albumPageRow
	if err := db.WithContext(ctx).Raw(
		`SELECT p.id, p.album_id, p.page_index, p.layout_type, p.page_json::text AS page_json,
		        p.items_msgpack, p.publishing, p.album_theme_master_id, p.updated_at, p.revision
		 FROM album_pages p
		 JOIN albums a ON a.id = p.album_id
		 WHERE a.user_id = ? AND a.slot_index = ?
		   AND ((p.page_index >= 1 AND p.page_index <= 10) OR (p.page_index >= 101 AND p.page_index <= 110))
		 ORDER BY a.slot_index, p.page_index, p.id`,
		accountID, presetOrder-1,
	).Scan(&pages).Error; err != nil {
		return nil, err
	}
	assignments := make(map[int64]int32)
	for i := range pages {
		ids, err := decodeAlbumPagePhotoIDs(&pages[i])
		if err != nil {
			return nil, photoReject(500, "album_page_items_invalid")
		}
		for _, photoID := range ids {
			if current, ok := assignments[photoID]; !ok || pages[i].PageIndex < current {
				assignments[photoID] = pages[i].PageIndex
			}
		}
	}
	return assignments, nil
}

func (s *PhotoService) applyAssignments(ctx context.Context, db *gorm.DB, accountID int64, assignments map[int64]int32, nowMs int64) ([]int64, error) {
	rows := make([]photoRow, 0)
	if err := db.WithContext(ctx).Where("user_id = ?", accountID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	owned := make(map[int64]bool, len(rows))
	for _, r := range rows {
		owned[r.ID] = true
	}
	for id := range assignments {
		if !owned[id] {
			return nil, photoReject(500, "album_page_photo_not_owned")
		}
	}
	changed := make([]int64, 0)
	for _, row := range rows {
		var target *int32
		if v, ok := assignments[row.ID]; ok {
			vv := v
			target = &vv
		}
		if !int32PtrEqual(row.UseAlbumPage, target) {
			if err := db.WithContext(ctx).Exec(
				`UPDATE photos SET use_album_page = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`,
				target, nowMs, accountID, row.ID,
			).Error; err != nil {
				return nil, err
			}
			changed = append(changed, row.ID)
		}
	}
	return changed, nil
}

func int32PtrEqual(a, b *int32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s *PhotoService) synchronizeAlbumLevel(ctx context.Context, db *gorm.DB, accountID int64, nowMs int64) (*protocol.Album, error) {
	var state struct {
		ProtocolObjectID   int64 `gorm:"column:protocol_object_id"`
		Level              int32 `gorm:"column:level"`
		PublishPageNumber  int32 `gorm:"column:publish_page_number"`
		CurrentPresetOrder int32 `gorm:"column:current_preset_order"`
	}
	res := db.WithContext(ctx).Raw(
		`SELECT protocol_object_id, level, publish_page_number, current_preset_order FROM user_album_states WHERE user_id = ? FOR UPDATE`,
		accountID,
	).Scan(&state)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, photoReject(404, "album_not_found")
	}
	var sumLevel int64
	if err := db.WithContext(ctx).Raw(`SELECT COALESCE(SUM(level), 0) FROM photos WHERE user_id = ?`, accountID).Scan(&sumLevel).Error; err != nil {
		return nil, err
	}
	if sumLevel < 0 {
		sumLevel = 0
	}
	if sumLevel > maxAlbumLevel {
		sumLevel = maxAlbumLevel
	}
	level := int32(sumLevel)
	if state.Level != level {
		if err := db.WithContext(ctx).Exec(
			`UPDATE user_album_states SET level = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
			level, nowMs, accountID,
		).Error; err != nil {
			return nil, err
		}
	}
	return &protocol.Album{
		Id:                 state.ProtocolObjectID,
		Level:              level,
		PublishPageNumber:  state.PublishPageNumber,
		CurrentPresetOrder: state.CurrentPresetOrder,
	}, nil
}

func (s *PhotoService) readOwnedPhotosProtocol(ctx context.Context, db *gorm.DB, accountID int64) ([]*protocol.Photo, error) {
	rows := make([]photoRow, 0)
	if err := db.WithContext(ctx).Where("user_id = ?", accountID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.Photo, 0, len(rows))
	for i := range rows {
		out = append(out, s.photoToProtocol(&rows[i]))
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// AlbumArrangingService + AlbumPublishingService
// ---------------------------------------------------------------------------

func decodeDetailEditParameters(payload []byte) (*protocol.AlbumDetailEditParameters, error) {
	var params protocol.AlbumDetailEditParameters
	if err := decodeMsgpackPayload(payload, &params); err == nil && params.Items != nil {
		return &params, nil
	}
	// Fallback for clients sending compact 10-field items or extra parameter fields.
	raw, err := mastergory.DecompressLz4Ext(payload)
	if err != nil {
		raw = payload
	}
	dec := msgpack.NewDecoder(bytes.NewReader(raw))
	n, err := dec.DecodeArrayLen()
	if err != nil || n < 1 {
		return nil, errors.New("invalid detail parameters")
	}
	itemCount, err := dec.DecodeArrayLen()
	if err != nil {
		return nil, err
	}
	items := make([]*protocol.AlbumDetailEditItem, 0, itemCount)
	for i := 0; i < itemCount; i++ {
		itemBytes, err := dec.DecodeRaw()
		if err != nil {
			return nil, err
		}
		var item protocol.AlbumDetailEditItem
		if err := msgpack.Unmarshal(itemBytes, &item); err == nil {
			items = append(items, &item)
			continue
		}
		var compact protocol.DetailEditItemPayload
		if err := msgpack.Unmarshal(itemBytes, &compact); err != nil {
			return nil, err
		}
		items = append(items, &protocol.AlbumDetailEditItem{
			ItemId:        compact.ItemId,
			AlbumItemType: compact.AlbumItemType,
			X:             float32(compact.X),
			Y:             float32(compact.Y),
			Rotate:        float32(compact.Rotate),
			Scale:         compact.Scale,
			Layer:         compact.Layer,
			Visible:       compact.Visible,
			Lock:          compact.Lock,
		})
	}
	return &protocol.AlbumDetailEditParameters{Items: items}, nil
}

// ArrangeSimpleArranging saves a simple-edit album page (AlbumSimpleArranging).
func (s *PhotoService) ArrangeSimple(ctx context.Context, accountID int64, payload protocol.AlbumArrangingPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.Page <= 0 || payload.Items == nil {
		return nil, photoReject(400, "invalid_payload")
	}
	var params protocol.AlbumSimpleEditParameters
	if err := decodeMsgpackPayload(payload.Items, &params); err != nil {
		return nil, photoReject(400, "invalid_items_messagepack")
	}
	if params.Photos == nil {
		return nil, photoReject(400, "photos_missing")
	}
	photoIDs := make([]int64, 0, len(params.Photos))
	seenPhoto := make(map[int64]bool)
	seenOrder := make(map[int32]bool)
	for _, item := range params.Photos {
		if item == nil || item.PhotoId <= 0 || item.Order < 0 || seenPhoto[item.PhotoId] || seenOrder[item.Order] {
			return nil, photoReject(400, "invalid_photos")
		}
		seenPhoto[item.PhotoId] = true
		seenOrder[item.Order] = true
		photoIDs = append(photoIDs, item.PhotoId)
	}
	sort.Slice(photoIDs, func(i, j int) bool { return photoIDs[i] < photoIDs[j] })
	return s.persistArrangement(ctx, accountID, payload, protocol.EditTypes_SimpleEdit, photoIDs, &params, nil)
}

// ArrangeDetail saves a detail-edit album page (AlbumDetailArranging).
func (s *PhotoService) ArrangeDetail(ctx context.Context, accountID int64, payload protocol.AlbumArrangingPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.Page <= 0 || payload.Items == nil {
		return nil, photoReject(400, "invalid_payload")
	}
	params, err := decodeDetailEditParameters(payload.Items)
	if err != nil {
		return nil, photoReject(400, "invalid_items_messagepack")
	}
	if params.Items == nil {
		return nil, photoReject(400, "invalid_items")
	}
	photoIDs := make([]int64, 0)
	seen := make(map[int64]bool)
	for _, item := range params.Items {
		if item == nil || item.ItemId <= 0 {
			return nil, photoReject(400, "invalid_items")
		}
		if item.AlbumItemType == protocol.AlbumItemTypes_Photo && !seen[item.ItemId] {
			seen[item.ItemId] = true
			photoIDs = append(photoIDs, item.ItemId)
		}
	}
	sort.Slice(photoIDs, func(i, j int) bool { return photoIDs[i] < photoIDs[j] })
	return s.persistArrangement(ctx, accountID, payload, protocol.EditTypes_DetailEdit, photoIDs, nil, params)
}

func (s *PhotoService) persistArrangement(ctx context.Context, accountID int64, payload protocol.AlbumArrangingPayload, editType protocol.EditTypes, photoIDs []int64, simple *protocol.AlbumSimpleEditParameters, detail *protocol.AlbumDetailEditParameters) (*PhotoResponse[*protocol.BooleanResult], error) {
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		state, err := s.readAlbumState(ctx, tx, accountID, true)
		if err != nil {
			if PhotoStatusCode(err, 0) == 404 {
				return photoReject(400, "album_not_found")
			}
			return err
		}
		if state.CurrentPresetOrder <= 0 {
			return photoReject(400, "invalid_current_preset_order")
		}
		if !isSupportedArrangementPage(payload.Page) {
			return photoReject(400, "album_page_not_unlocked")
		}
		presetIndex := state.CurrentPresetOrder - 1
		var presetCount int64
		if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM album_presets WHERE user_id = ? AND preset_index = ?`, accountID, presetIndex).Scan(&presetCount).Error; err != nil {
			return err
		}
		if presetCount != 1 {
			return photoReject(400, "album_preset_not_found_or_ambiguous")
		}
		photos := make(map[int64]photoRow)
		if len(photoIDs) > 0 {
			var rows []photoRow
			if err := tx.WithContext(ctx).Where("user_id = ? AND id IN ?", accountID, photoIDs).Find(&rows).Error; err != nil {
				return err
			}
			for _, r := range rows {
				photos[r.ID] = r
			}
		}
		if len(photos) != len(photoIDs) {
			return photoReject(400, "photo_not_owned")
		}
		lookupPhoto := func(id int64) (photoRow, error) {
			p, ok := photos[id]
			if !ok || p.FileName == nil || strings.TrimSpace(*p.FileName) == "" {
				return photoRow{}, photoReject(400, "photo_content_not_available")
			}
			return p, nil
		}
		if simple != nil {
			for _, item := range simple.Photos {
				p, err := lookupPhoto(item.PhotoId)
				if err != nil {
					return err
				}
				item.FileName = *p.FileName
				item.SasToken = p.SasToken
				item.SignMasterId = p.SignMasterID
			}
		}
		if detail != nil {
			for _, item := range detail.Items {
				if item != nil && item.AlbumItemType == protocol.AlbumItemTypes_Photo {
					p, err := lookupPhoto(item.ItemId)
					if err != nil {
						return err
					}
					item.FileName = *p.FileName
					item.SasToken = p.SasToken
					item.SignMasterId = p.SignMasterID
				}
			}
		}
		var storedItems []byte
		if simple != nil {
			storedItems, err = msgpack.Marshal(simple)
		} else {
			storedItems, err = msgpack.Marshal(detail)
		}
		if err != nil {
			return err
		}
		_, pageID, err := s.upsertAlbumPage(ctx, tx, accountID, presetIndex, payload.Page, int32(editType), storedItems, payload.Publishing, payload.MAlbumThemeId, nowMs)
		if err != nil {
			return err
		}
		assignments, err := s.readActiveAssignments(ctx, tx, accountID)
		if err != nil {
			return err
		}
		changedIDs, err := s.applyAssignments(ctx, tx, accountID, assignments, nowMs)
		if err != nil {
			return err
		}
		synchronized, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		var pageRow albumPageRow
		if err := tx.WithContext(ctx).Raw(`SELECT id, page_index, layout_type, page_json::text AS page_json, items_msgpack, publishing, album_theme_master_id FROM album_pages WHERE id = ?`, pageID).Scan(&pageRow).Error; err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{
			{Value: synchronized},
			{Value: pageRow.toProtocol()},
		}
		bUpdates, _, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, false, true)
		if err != nil {
			return err
		}
		updates = mergePhotoMissionUpdates(updates, bUpdates)
		if len(changedIDs) > 0 {
			var changedRows []photoRow
			if err := tx.WithContext(ctx).Where("user_id = ? AND id IN ?", accountID, changedIDs).Order("id").Find(&changedRows).Error; err != nil {
				return err
			}
			for i := range changedRows {
				updates = append(updates, protocol.IDataObjectUnion{Value: s.photoToProtocol(&changedRows[i])})
			}
		}
		res.Updates = updates
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

type albumStateRow struct {
	ProtocolObjectID          int64 `gorm:"column:protocol_object_id"`
	Level                     int32 `gorm:"column:level"`
	PublishPageNumber         int32 `gorm:"column:publish_page_number"`
	CurrentPresetOrder        int32 `gorm:"column:current_preset_order"`
	AcquirablePhotoLimitPhase int32 `gorm:"column:acquirable_photo_limit_phase"`
}

func (s *PhotoService) readAlbumState(ctx context.Context, db *gorm.DB, accountID int64, forUpdate bool) (*albumStateRow, error) {
	q := `SELECT protocol_object_id, level, publish_page_number, current_preset_order, acquirable_photo_limit_phase FROM user_album_states WHERE user_id = ?`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	var state albumStateRow
	res := db.WithContext(ctx).Raw(q, accountID).Scan(&state)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, photoReject(404, "album_not_found")
	}
	return &state, nil
}

func (s *PhotoService) upsertAlbumPage(ctx context.Context, tx *gorm.DB, accountID int64, presetIndex, pageIndex, layoutType int32, storedItems []byte, publishing bool, themeID *int64, nowMs int64) (int64, int64, error) {
	var albumID int64
	res := tx.WithContext(ctx).Raw(`SELECT id FROM albums WHERE user_id = ? AND slot_index = ? FOR UPDATE`, accountID, presetIndex).Scan(&albumID)
	if res.Error != nil {
		return 0, 0, res.Error
	}
	if res.RowsAffected == 0 {
		var err error
		albumID, err = s.nextProtocolObjectID(ctx, tx)
		if err != nil {
			return 0, 0, err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO albums (id, user_id, slot_index, title, album_theme_master_id, album_effect_master_id, cover_photo_id, updated_at, revision)
			 VALUES (?, ?, ?, '', ?, NULL, NULL, ?, ?)`,
			albumID, accountID, presetIndex, themeID, nowMs, 1,
		).Error; err != nil {
			return 0, 0, err
		}
	} else {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE albums SET album_theme_master_id = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
			themeID, nowMs, albumID,
		).Error; err != nil {
			return 0, 0, err
		}
	}
	var pageID int64
	pres := tx.WithContext(ctx).Raw(`SELECT id FROM album_pages WHERE album_id = ? AND page_index = ? FOR UPDATE`, albumID, pageIndex).Scan(&pageID)
	if pres.Error != nil {
		return 0, 0, pres.Error
	}
	pageJSON := "{}"
	if pres.RowsAffected == 0 {
		pageID, err := s.nextProtocolObjectID(ctx, tx)
		if err != nil {
			return 0, 0, err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO album_pages (id, album_id, page_index, layout_type, page_json, items_msgpack, publishing, album_theme_master_id, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?::jsonb, ?, ?, ?, ?, 1)`,
			pageID, albumID, pageIndex, layoutType, pageJSON, storedItems, publishing, themeID, nowMs,
		).Error; err != nil {
			return 0, 0, err
		}
	} else {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE album_pages SET layout_type = ?, items_msgpack = ?, publishing = ?, album_theme_master_id = ?, updated_at = ?, revision = revision + 1
			 WHERE id = ?`,
			layoutType, storedItems, publishing, themeID, nowMs, pageID,
		).Error; err != nil {
			return 0, 0, err
		}
	}
	return albumID, pageID, nil
}

// SetAlbumPublishing updates profile publicity, album publish page, and page publishing flags.
func (s *PhotoService) SetAlbumPublishing(ctx context.Context, accountID int64, payload protocol.SetAlbumPublishingPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.PublishPageNumber <= 0 {
		return nil, photoReject(400, "invalid_album_publishing_payload")
	}
	if payload.PublishPageNumber > maxArrangementPageNumber {
		return nil, photoReject(400, "album_page_not_unlocked")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		state, err := s.readAlbumState(ctx, tx, accountID, true)
		if err != nil {
			if PhotoStatusCode(err, 0) == 404 {
				return photoReject(400, "album_not_found")
			}
			return err
		}
		if state.CurrentPresetOrder <= 0 {
			return photoReject(400, "invalid_current_preset_order")
		}
		presetIndex := state.CurrentPresetOrder - 1
		var presetCount int64
		if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM album_presets WHERE user_id = ? AND preset_index = ?`, accountID, presetIndex).Scan(&presetCount).Error; err != nil {
			return err
		}
		if presetCount != 1 {
			return photoReject(400, "album_preset_not_found_or_ambiguous")
		}
		emptySimple, err := msgpack.Marshal(&protocol.AlbumSimpleEditParameters{Photos: []*protocol.AlbumSimpleEditPhoto{}})
		if err != nil {
			return err
		}
		var albumID int64
		resA := tx.WithContext(ctx).Raw(`SELECT id FROM albums WHERE user_id = ? AND slot_index = ? FOR UPDATE`, accountID, presetIndex).Scan(&albumID)
		if resA.Error != nil {
			return resA.Error
		}
		if resA.RowsAffected == 0 {
			albumID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO albums (id, user_id, slot_index, title, updated_at, revision) VALUES (?, ?, ?, '', ?, 1)`,
				albumID, accountID, presetIndex, nowMs,
			).Error; err != nil {
				return err
			}
		}
		var pageID int64
		resP := tx.WithContext(ctx).Raw(`SELECT id FROM album_pages WHERE album_id = ? AND page_index = ?`, albumID, payload.PublishPageNumber).Scan(&pageID)
		if resP.Error != nil {
			return resP.Error
		}
		if resP.RowsAffected == 0 {
			pageID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO album_pages (id, album_id, page_index, layout_type, page_json, items_msgpack, publishing, updated_at, revision)
				 VALUES (?, ?, ?, ?, '{}'::jsonb, ?, false, ?, 1)`,
				pageID, albumID, payload.PublishPageNumber, int32(protocol.EditTypes_SimpleEdit), emptySimple, nowMs,
			).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE user_profiles SET is_public_album_main_page = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
			payload.Publishing, nowMs, accountID,
		).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE user_album_states SET publish_page_number = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
			payload.PublishPageNumber, nowMs, accountID,
		).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE album_pages SET publishing = CASE WHEN page_index = ? THEN ? ELSE FALSE END,
			 updated_at = ?, revision = revision + 1 WHERE album_id = ?`,
			payload.PublishPageNumber, payload.Publishing, nowMs, albumID,
		).Error; err != nil {
			return err
		}
		profileObj, err := s.readUserProfileForPublishing(ctx, tx, accountID)
		if err != nil {
			return err
		}
		synchronized, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: profileObj}, {Value: synchronized}}
		var pages []albumPageRow
		if err := tx.WithContext(ctx).Raw(
			`SELECT id, page_index, layout_type, page_json::text AS page_json, items_msgpack, publishing, album_theme_master_id
			 FROM album_pages WHERE album_id = ? ORDER BY page_index, id`,
			albumID,
		).Scan(&pages).Error; err != nil {
			return err
		}
		for i := range pages {
			updates = append(updates, protocol.IDataObjectUnion{Value: pages[i].toProtocol()})
		}
		res.Updates = updates
		bUpdates, _, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, false, true)
		res.Updates = mergePhotoMissionUpdates(res.Updates, bUpdates)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *PhotoService) readUserProfileForPublishing(ctx context.Context, db *gorm.DB, accountID int64) (*protocol.UserProfile, error) {
	var row struct {
		ProtocolObjectID        int64   `gorm:"column:protocol_object_id"`
		DisplayName             string  `gorm:"column:display_name"`
		Comment                 string  `gorm:"column:comment"`
		MainUCharacterID        int64   `gorm:"column:main_u_character_id"`
		NameplateMasterID       *int64  `gorm:"column:nameplate_master_id"`
		NameColorMasterID       *int64  `gorm:"column:name_color_master_id"`
		NameBaseColorMasterID   *int64  `gorm:"column:name_base_color_master_id"`
		TrophyMasterID          *int64  `gorm:"column:trophy_master_id"`
		TrophyMasterID2         *int64  `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3         *int64  `gorm:"column:trophy_master_id_3"`
		PlayerRateExact         float64 `gorm:"column:player_rate_exact"`
		IsPublicPlayerRate      bool    `gorm:"column:is_public_player_rate"`
		TotalSpCount            int32   `gorm:"column:total_sp_count"`
		IsPublicAlbumMainPage   bool    `gorm:"column:is_public_album_main_page"`
		FavoriteCharacterMaster *int64  `gorm:"column:favorite_character_master_id"`
		IconFrameMasterID       *int64  `gorm:"column:icon_frame_master_id"`
		IsPublicActivityLog     bool    `gorm:"column:is_public_activity_log"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT protocol_object_id, display_name, comment, main_u_character_id, nameplate_master_id,
		        name_color_master_id, name_base_color_master_id, trophy_master_id, trophy_master_id_2,
		        trophy_master_id_3, player_rate_exact, is_public_player_rate, total_sp_count,
		        is_public_album_main_page, favorite_character_master_id, icon_frame_master_id,
		        is_public_activity_log
		 FROM user_profiles WHERE user_id = ?`,
		accountID,
	).Scan(&row).Error; err != nil {
		return nil, err
	}
	charMasterID := int64(0)
	if row.MainUCharacterID > 0 {
		_ = db.WithContext(ctx).Raw(`SELECT character_master_id FROM character_instances WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`, accountID, row.MainUCharacterID).Scan(&charMasterID).Error
	}
	if charMasterID == 0 && row.FavoriteCharacterMaster != nil {
		charMasterID = *row.FavoriteCharacterMaster
	}
	homeSkinID := int64(0)
	_ = db.WithContext(ctx).Raw(`SELECT COALESCE(home_skin_master_id, 0) FROM user_home_display_preferences WHERE user_id = ?`, accountID).Scan(&homeSkinID).Error
	leagueClass := int32(0)
	_ = db.WithContext(ctx).Raw(`SELECT current_class_type FROM league_user_basics WHERE user_id = ?`, accountID).Scan(&leagueClass).Error
	return &protocol.UserProfile{
		Id:                    row.ProtocolObjectID,
		Name:                  row.DisplayName,
		Introduction:          row.Comment,
		MainUCharacterId:      row.MainUCharacterID,
		MNameplateId:          row.NameplateMasterID,
		MNameColorId:          1,
		MTrophyId1:            row.TrophyMasterID,
		MTrophyId2:            row.TrophyMasterID2,
		MTrophyId3:            row.TrophyMasterID3,
		PlayerRate:            row.PlayerRateExact,
		IsPublicPlayerRate:    row.IsPublicPlayerRate,
		LeagueClass:           protocol.LeagueClassTypes(leagueClass),
		TotalSpCount:          row.TotalSpCount,
		IsPublicAlbumMainPage: row.IsPublicAlbumMainPage,
		MainCharacterMasterId: charMasterID,
		NameBaseColorMasterId: valueOr(row.NameBaseColorMasterID, 0),
		IconFrameMasterId:     valueOr(row.IconFrameMasterID, 0),
		HomeSkinMasterId:      homeSkinID,
		IsPublicActivityLog:   row.IsPublicActivityLog,
	}, nil
}

// ---------------------------------------------------------------------------
// PhotoAlbumService: Reset, Presets, GetMainPage, IncreaseAcquirablePhotoLimit
// ---------------------------------------------------------------------------

// AlbumReset deletes arranged pages for the active preset (or all presets) and clears usage flags.
func (s *PhotoService) AlbumReset(ctx context.Context, accountID int64, isAllReset bool) (*protocol.BooleanResult, error) {
	if accountID <= 0 {
		return nil, photoReject(400, "invalid_account")
	}
	nowMs := s.nowMs()
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		state, err := s.readAlbumState(ctx, tx, accountID, true)
		if err != nil {
			return err
		}
		if isAllReset {
			if err := tx.WithContext(ctx).Exec(
				`DELETE FROM album_pages WHERE album_id IN (SELECT id FROM albums WHERE user_id = ?)`,
				accountID,
			).Error; err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`UPDATE user_album_states SET publish_page_number = 0, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
				nowMs, accountID,
			).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(
				`DELETE FROM album_pages WHERE album_id IN (SELECT id FROM albums WHERE user_id = ? AND slot_index = ?)`,
				accountID, state.CurrentPresetOrder-1,
			).Error; err != nil {
				return err
			}
		}
		assignments, err := s.readActiveAssignments(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if _, err := s.applyAssignments(ctx, tx, accountID, assignments, nowMs); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &protocol.BooleanResult{IsSuccess: true}, nil
}

// ChangeAlbumPreset switches the active preset and returns client cache updates and deletes.
func (s *PhotoService) ChangeAlbumPreset(ctx context.Context, accountID int64, presetOrder int32) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || presetOrder <= 0 {
		return nil, photoReject(400, "invalid_preset_order")
	}
	var res *PhotoResponse[*protocol.BooleanResult]
	err := s.withSerializableRetry(ctx, func(tx *gorm.DB) error {
		nowMs := s.nowMs()
		var presetCount int64
		if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM album_presets WHERE user_id = ? AND preset_index = ?`, accountID, presetOrder-1).Scan(&presetCount).Error; err != nil {
			return err
		}
		if presetCount != 1 {
			return photoReject(404, "preset_not_found")
		}
		_, err := s.readAlbumState(ctx, tx, accountID, true)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE user_album_states SET current_preset_order = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
			presetOrder, nowMs, accountID,
		).Error; err != nil {
			return err
		}
		assignments, err := s.readActiveAssignments(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if _, err := s.applyAssignments(ctx, tx, accountID, assignments, nowMs); err != nil {
			return err
		}
		synchronized, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		synchronized.CurrentPresetOrder = presetOrder
		var pages []albumPageRow
		if err := tx.WithContext(ctx).Raw(
			`SELECT p.id, p.album_id, p.page_index, p.layout_type, p.page_json::text AS page_json,
			        p.items_msgpack, p.publishing, p.album_theme_master_id, a.slot_index
			 FROM album_pages p JOIN albums a ON a.id = p.album_id
			 WHERE a.user_id = ? ORDER BY p.page_index, p.id`,
			accountID,
		).Scan(&pages).Error; err != nil {
			return err
		}
		out := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
		out.Updates = append(out.Updates, protocol.IDataObjectUnion{Value: synchronized})
		deletes := make([]protocol.IDataObjectUnion, 0)
		for i := range pages {
			obj := pages[i].toProtocol()
			if pages[i].SlotIndex == presetOrder-1 {
				out.Updates = append(out.Updates, protocol.IDataObjectUnion{Value: obj})
			} else {
				deletes = append(deletes, protocol.IDataObjectUnion{Value: obj})
			}
		}
		photos, err := s.readOwnedPhotosProtocol(ctx, tx, accountID)
		if err != nil {
			return err
		}
		for _, p := range photos {
			out.Updates = append(out.Updates, protocol.IDataObjectUnion{Value: p})
		}
		bUpdates, _, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, false, true)
		if err != nil {
			return err
		}
		out.Updates = mergePhotoMissionUpdates(out.Updates, bUpdates)
		out.Deletes = deletes
		res = out
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// SetAlbumPresetName renames a preset (max 64 UTF-16 code units, matching C# string.Length).
func (s *PhotoService) SetAlbumPresetName(ctx context.Context, accountID int64, presetOrder int32, name string) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || presetOrder <= 0 {
		return nil, photoReject(400, "invalid_preset_order")
	}
	trimmed := strings.TrimSpace(name)
	if utf16Len(trimmed) > maxPresetNameLength {
		return nil, photoReject(400, "preset_name_too_long")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.withSerializableRetry(ctx, func(tx *gorm.DB) error {
		var row struct {
			PresetJSON       string `gorm:"column:preset_json"`
			ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		}
		pres := tx.WithContext(ctx).Raw(
			`SELECT preset_json::text AS preset_json, protocol_object_id FROM album_presets WHERE user_id = ? AND preset_index = ? FOR UPDATE`,
			accountID, presetOrder-1,
		).Scan(&row)
		if pres.Error != nil {
			return pres.Error
		}
		if pres.RowsAffected == 0 {
			return photoReject(404, "preset_not_found")
		}
		values := make(map[string]any)
		if err := json.Unmarshal([]byte(row.PresetJSON), &values); err != nil || values == nil {
			values = make(map[string]any)
		}
		values["name"] = trimmed
		encoded, err := json.Marshal(values)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`UPDATE album_presets SET preset_json = ?::jsonb, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND preset_index = ?`,
			string(encoded), nowMs, accountID, presetOrder-1,
		).Error; err != nil {
			return err
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.AlbumPreset{
			Id: row.ProtocolObjectID, Order: presetOrder, Name: trimmed,
		}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func (s *PhotoService) withSerializableRetry(ctx context.Context, fn func(tx *gorm.DB) error) error {
	const maxAttempts = 5
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		lastErr = s.c.WithTx(ctx, func(tx *gorm.DB) error {
			if err := tx.WithContext(ctx).Exec(`SET TRANSACTION ISOLATION LEVEL SERIALIZABLE`).Error; err != nil {
				return err
			}
			return fn(tx)
		})
		if lastErr == nil || !isSerializationFailure(lastErr) || ctx.Err() != nil {
			return lastErr
		}
		time.Sleep(time.Duration(10*(attempt+1)) * time.Millisecond)
	}
	return lastErr
}

// AlbumMainPageNotFoundResult returns the standard empty failure payload for GetAlbumMainPage.
func AlbumMainPageNotFoundResult() *protocol.AlbumPageSearchResult {
	return &protocol.AlbumPageSearchResult{
		IsSuccess:       false,
		AlbumPageResult: &protocol.AlbumPageResult{Items: []byte{}},
	}
}

// MaxPhotoLimitIncreaseTimes is the maximum photo limit increase phase (C# MaximumPhotoLimitIncreaseTimes).
const MaxPhotoLimitIncreaseTimes = maxPhotoLimitIncreaseTimes

// GetAlbumMainPage fetches another player's public published album main page by publicUserId.
func (s *PhotoService) GetAlbumMainPage(ctx context.Context, accountID int64, targetUserID string) (*protocol.AlbumPageSearchResult, error) {
	if accountID <= 0 {
		return nil, photoReject(400, "invalid_account")
	}
	publicUserID, err := strconv.ParseInt(strings.TrimSpace(targetUserID), 10, 64)
	if err != nil || publicUserID <= 0 {
		return AlbumMainPageNotFoundResult(), nil
	}
	var targetID int64
	res := s.c.DB.WithContext(ctx).Raw(
		`SELECT id FROM auth_accounts WHERE public_user_id = ? AND status = 0`,
		publicUserID,
	).Scan(&targetID)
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
	qres := s.c.DB.WithContext(ctx).Raw(
		`SELECT p.id, p.album_id, s.level, p.page_index, p.layout_type, p.publishing,
		        p.page_json::text AS page_json, p.items_msgpack, p.album_theme_master_id
		 FROM user_album_states s
		 JOIN albums a ON a.user_id = s.user_id AND a.slot_index = s.current_preset_order - 1
		 JOIN album_pages p ON p.album_id = a.id
		 WHERE s.user_id = ? AND s.publish_page_number > 0
		   AND p.page_index = s.publish_page_number AND p.publishing = true
		 LIMIT 1`,
		targetID,
	).Scan(&row)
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
	return &protocol.AlbumPageSearchResult{
		IsSuccess: true,
		AlbumPageResult: &protocol.AlbumPageResult{
			AlbumPageId:        row.ID,
			AlbumId:            row.AlbumID,
			Level:              row.Level,
			Page:               row.PageIndex,
			EditType:           protocol.EditTypes(row.LayoutType),
			Publishing:         row.Publishing,
			Items:              items,
			AlbumThemeMasterId: row.AlbumThemeMasterID,
		},
	}, nil
}

// IncreaseAcquirablePhotoLimit raises the photo possession limit using jewels (10 per phase, +20 cap).
func (s *PhotoService) IncreaseAcquirablePhotoLimit(ctx context.Context, accountID int64, toPhase int32) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || toPhase <= 0 || toPhase > maxPhotoLimitIncreaseTimes {
		return nil, photoReject(400, "invalid_phase")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var currentTimes int64
		lres := tx.WithContext(ctx).Raw(
			`SELECT current_value FROM user_limits WHERE user_id = ? AND limit_type = ? AND limit_master_id = 0 AND period_key = 'lifetime' FOR UPDATE`,
			accountID, photoLimitType,
		).Scan(&currentTimes)
		if lres.Error != nil {
			return lres.Error
		}
		limitExists := lres.RowsAffected > 0
		if toPhase > int32(currentTimes) {
			increaseTimes := int64(toPhase) - currentTimes
			requiredJewel := increaseTimes * photoLimitIncreaseJewelCost
			var wallet struct {
				FreeAmount int64 `gorm:"column:free_amount"`
				PaidAmount int64 `gorm:"column:paid_amount"`
			}
			wres := tx.WithContext(ctx).Raw(
				`SELECT free_amount, paid_amount FROM asset_wallets WHERE user_id = ? AND currency_type = 1 AND currency_master_id = 0 FOR UPDATE`,
				accountID,
			).Scan(&wallet)
			if wres.Error != nil {
				return wres.Error
			}
			if wres.RowsAffected == 0 || wallet.FreeAmount+wallet.PaidAmount < requiredJewel {
				return photoReject(409, "insufficient_jewel")
			}
			freeUsed := wallet.FreeAmount
			if freeUsed > requiredJewel {
				freeUsed = requiredJewel
			}
			paidUsed := requiredJewel - freeUsed
			if err := tx.WithContext(ctx).Exec(
				`UPDATE asset_wallets SET free_amount = free_amount - ?, paid_amount = paid_amount - ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND currency_type = 1 AND currency_master_id = 0`,
				freeUsed, paidUsed, nowMs, accountID,
			).Error; err != nil {
				return err
			}
			maximumValue := int64(toPhase) * photoLimitIncreasePerPhase
			if !limitExists {
				if err := tx.WithContext(ctx).Exec(
					`INSERT INTO user_limits (user_id, limit_type, limit_master_id, period_key, current_value, maximum_value, updated_at, revision)
					 VALUES (?, ?, 0, 'lifetime', ?, ?, ?, 1)`,
					accountID, photoLimitType, toPhase, maximumValue, nowMs,
				).Error; err != nil {
					return err
				}
			} else {
				if err := tx.WithContext(ctx).Exec(
					`UPDATE user_limits SET current_value = ?, maximum_value = ?, updated_at = ?, revision = revision + 1
					 WHERE user_id = ? AND limit_type = ? AND limit_master_id = 0 AND period_key = 'lifetime'`,
					toPhase, maximumValue, nowMs, accountID, photoLimitType,
				).Error; err != nil {
					return err
				}
			}
			if _, err := s.readAlbumState(ctx, tx, accountID, true); err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`UPDATE user_album_states SET acquirable_photo_limit_phase = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
				toPhase, nowMs, accountID,
			).Error; err != nil {
				return err
			}
			metaJSON, _ := json.Marshal(map[string]any{
				"increasedTimesBefore": currentTimes,
				"increasedTimesAfter":  toPhase,
				"increaseTimes":        increaseTimes,
				"additionalLimit":      maximumValue,
				"freeJewelUsed":        freeUsed,
				"paidJewelUsed":        paidUsed,
			})
			operationID := fmt.Sprintf("photo.limit-increase:%d:%d", accountID, toPhase)
			var txID int64
			if err := tx.WithContext(ctx).Raw(
				`INSERT INTO asset_transactions (operation_id, user_id, reason_type, related_entity_type, related_entity_id, created_at, metadata_json)
				 VALUES (?, ?, ?, 'PhotoLimitIncrease', ?, ?, ?::jsonb)
				 ON CONFLICT (operation_id) DO UPDATE SET metadata_json = EXCLUDED.metadata_json
				 RETURNING id`,
				operationID, accountID, photoLimitAssetReason, strconv.FormatInt(int64(toPhase), 10), nowMs, string(metaJSON),
			).Scan(&txID).Error; err != nil {
				return err
			}
			if txID > 0 {
				_ = tx.WithContext(ctx).Exec(`DELETE FROM asset_transaction_entries WHERE transaction_id = ?`, txID).Error
				if err := tx.WithContext(ctx).Exec(
					`INSERT INTO asset_transaction_entries (transaction_id, resource_type, resource_master_id, paid_delta, free_delta)
					 VALUES (?, 13, 0, ?, ?)`,
					txID, -paidUsed, -freeUsed,
				).Error; err != nil {
					return err
				}
			}
		}
		currency, limitObj, err := s.readPhotoLimitResult(ctx, tx, accountID)
		if err != nil {
			return err
		}
		res.Updates = []protocol.IDataObjectUnion{{Value: currency}, {Value: limitObj}}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *PhotoService) readPhotoLimitResult(ctx context.Context, db *gorm.DB, accountID int64) (*protocol.Currency, *protocol.Limit, error) {
	currency, err := s.readCurrency(ctx, db, accountID)
	if err != nil {
		return nil, nil, err
	}
	limitObjID := currency.Id
	var importedLimitID int64
	_ = db.WithContext(ctx).Raw(`SELECT COALESCE(MAX(limit_object_id), 0) FROM official_user_imports WHERE account_id = ?`, accountID).Scan(&importedLimitID).Error
	if importedLimitID > 0 {
		limitObjID = importedLimitID
	}
	var rows []struct {
		LimitType    int32 `gorm:"column:limit_type"`
		CurrentValue int64 `gorm:"column:current_value"`
		MaximumValue int64 `gorm:"column:maximum_value"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT limit_type, current_value, COALESCE(maximum_value, 0) AS maximum_value
		 FROM user_limits WHERE user_id = ? AND limit_master_id = 0 AND period_key = 'lifetime' AND limit_type IN (?, ?)`,
		accountID, photoLimitType, accessoryLimitType,
	).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	out := &protocol.Limit{Id: limitObjID}
	for _, r := range rows {
		switch r.LimitType {
		case photoLimitType:
			out.AdditionalAcquirablePhotoLimit = int32(r.MaximumValue)
			out.AcquirablePhotoLimitIncreasedTimes = int32(r.CurrentValue)
		case accessoryLimitType:
			out.AdditionalAcquirableAccessoryLimit = int32(r.MaximumValue)
			out.AcquirableAccessoryLimitIncreasedTimes = int32(r.CurrentValue)
		}
	}
	return currency, out, nil
}
