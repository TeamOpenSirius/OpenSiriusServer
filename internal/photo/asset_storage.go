// Package photo implements Photo, Photos, and PhotoContent vertical slices.

package photo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Local Photo Storage ///////////////////

func (s *Service) photoContentRoot() string {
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

func (s *Service) stagePhoto(ctx context.Context, accountID, photoID int64, imageData, thumbnailData []byte) (*photoStorageWrite, error) {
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
	write := &photoStorageWrite{FileName: fileName, SasToken: "", ThumbnailSasToken: "", StagedImagePath: filepath.Join(stagedDir, "image.jpg"), StagedThumbnailPath: filepath.Join(stagedDir, "image.thumbnail.jpg"), PublishedImagePath: filepath.Join(root, "photo", "original", fileName), PublishedThumbnailPath: filepath.Join(root, "photo", "thumbnail", fileName), StagedDir: stagedDir}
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
	defer func() {
		_ = os.RemoveAll(w.StagedDir)
	}()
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

func (s *Service) deleteStoredPhoto(accountID, photoID int64, fileName string) {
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
func (s *Service) ResolvePhotoFile(fileName string, thumbnail bool) (*PhotoContentFile, bool) {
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
	return &PhotoContentFile{Path: path, ContentType: "image/jpeg", Length: info.Size(), LastModified: mtime, ETag: fmt.Sprintf(`"%x-%x"`, info.Size(), ticks)}, true
}

/////////////////// Music Video and Theater Story Viewing ///////////////////

// WatchMusicVideo marks a music video as watched, creating user_music_videos if missing.
func (s *Service) WatchMusicVideo(ctx context.Context, accountID, musicVideoMasterID int64) (*PhotoResponse[*protocol.BooleanResult], error) {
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
	startAt := masterJSTWireTime(master.DisplayStartAt)
	if startAt.After(now) || (master.DisplayEndAt != nil && !master.DisplayEndAt.IsZero() && !now.Before(masterJSTWireTime(*master.DisplayEndAt))) {
		return nil, photoReject(404, "music_video_master_not_found")
	}
	nowMs := now.UnixMilli()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Exec(`SET TRANSACTION ISOLATION LEVEL SERIALIZABLE`).Error; err != nil {
			return err
		}
		var row struct {
			ID               int64 `gorm:"column:id"`
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		qerr := tx.WithContext(ctx).Raw(`SELECT id, protocol_object_id FROM user_music_videos WHERE user_id = ? AND music_video_master_id = ? FOR UPDATE`, accountID, musicVideoMasterID).Scan(&row).Error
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
			if err := tx.WithContext(ctx).Exec(`INSERT INTO user_music_videos (user_id, protocol_object_id, music_video_master_id, first_watched_at, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, 1)`, accountID, protoID, musicVideoMasterID, nowMs, nowMs).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(`UPDATE user_music_videos SET updated_at = ?, revision = revision + 1 WHERE id = ?`, nowMs, row.ID).Error; err != nil {
				return err
			}
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.MusicVideo{Id: protoID, MusicVideoMasterId: musicVideoMasterID}})
		return nil
	})
	if err != nil {
		if isPhotoSerializationFailure(err) {
			return s.WatchMusicVideo(ctx, accountID, musicVideoMasterID)
		}
		return nil, err
	}
	return res, nil
}

// WatchTheaterStory marks a theater story as viewed after validating period and chapter prerequisites.
func (s *Service) WatchTheaterStory(ctx context.Context, accountID, theaterStoryMasterID int64) (*PhotoResponse[*protocol.BooleanResult], error) {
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
	now := s.nowTime()
	if !s.Config.Episodes.IsIgnoreDisplayPeriod() {
		if story.DisplayStartAt.IsZero() || story.DisplayEndAt.IsZero() {
			return nil, photoReject(400, "theater_story_master_invalid_display_period")
		}
		startAt := time.Date(story.DisplayStartAt.Year(), story.DisplayStartAt.Month(), story.DisplayStartAt.Day(), story.DisplayStartAt.Hour(), story.DisplayStartAt.Minute(), story.DisplayStartAt.Second(), story.DisplayStartAt.Nanosecond(), time.UTC)
		endAt := time.Date(story.DisplayEndAt.Year(), story.DisplayEndAt.Month(), story.DisplayEndAt.Day(), story.DisplayEndAt.Hour(), story.DisplayEndAt.Minute(), story.DisplayEndAt.Second(), story.DisplayEndAt.Nanosecond(), time.UTC)
		if now.Before(startAt) || !now.Before(endAt) {
			return nil, photoReject(400, "theater_story_not_available")
		}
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
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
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
			if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM story_episode_states WHERE user_id = ? AND episode_master_id IN ? AND status >= 1`, accountID, requiredIDs).Scan(&cnt).Error; err != nil {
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
		if err := tx.WithContext(ctx).Raw(`SELECT protocol_object_id, status FROM theater_story_states WHERE user_id = ? AND theater_story_master_id = ? FOR UPDATE`, accountID, theaterStoryMasterID).Scan(&row).Error; err != nil {
			return err
		}
		protoID := row.ProtocolObjectID
		if protoID == 0 {
			var err error
			protoID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`INSERT INTO theater_story_states (user_id, theater_story_master_id, status, viewed_at, protocol_object_id, updated_at, revision)
				 VALUES (?, ?, 1, ?, ?, ?, 1)`, accountID, theaterStoryMasterID, nowMs, protoID, nowMs).Error; err != nil {
				return err
			}
		} else if row.Status <= 0 {
			if err := tx.WithContext(ctx).Exec(`UPDATE theater_story_states SET status = 1, viewed_at = ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND theater_story_master_id = ?`, nowMs, nowMs, accountID, theaterStoryMasterID).Error; err != nil {
				return err
			}
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.TheaterStory{Id: protoID, TheaterStoryMasterId: theaterStoryMasterID}})
		return nil
	})
	if err != nil {
		if isPhotoSerializationFailure(err) {
			return s.WatchTheaterStory(ctx, accountID, theaterStoryMasterID)
		}
		return nil, err
	}
	return res, nil
}
