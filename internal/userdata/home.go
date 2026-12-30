package userdata

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Notifications and Login Bonus ///////////////////

// GetNotifications returns notifications for the given account.
func (s *Service) GetNotifications(ctx context.Context, accountID int64) ([]*protocol.NotificationResult, error) {
	return s.queryNotifications(ctx, &accountID, false)
}

// GetAnonymousNotifications returns public/anonymous notifications.
func (s *Service) GetAnonymousNotifications(ctx context.Context, inTitle bool) ([]*protocol.NotificationResult, error) {
	return s.queryNotifications(ctx, nil, inTitle)
}

type fileNotificationDoc struct {
	ID            int64           `json:"id"`
	Title         string          `json:"title"`
	Body          json.RawMessage `json:"body"`
	BannerPath    string          `json:"bannerPath"`
	PostingAt     string          `json:"postingAt"`
	LastUpdatedAt string          `json:"lastUpdatedAt"`
	TabCategory   any             `json:"tabCategory"`
	Category      any             `json:"category"`
	Order         int32           `json:"order"`
	Enabled       *bool           `json:"enabled"`
	ShowInTitle   *bool           `json:"showInTitle"`
	ShowInHome    *bool           `json:"showInHome"`
	IsConfirm     bool            `json:"isConfirmation"`
}

func (s *Service) loadFileNotifications() []fileNotificationDoc {
	dirs := []string{}
	if s != nil && s.d != nil && strings.TrimSpace(s.d.Config.Notifications.Directory) != "" {
		dirs = append(dirs, strings.TrimSpace(s.d.Config.Notifications.Directory))
	}
	dirs = append(dirs, filepath.Join("Data", "notifications"), "notifications")

	var dir string
	for _, d := range dirs {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			dir = d
			break
		}
	}
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var docs []fileNotificationDoc
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		// Strip UTF-8 BOM if present.
		raw = []byte(strings.TrimPrefix(string(raw), "\uFEFF"))
		var doc fileNotificationDoc
		if err := json.Unmarshal(raw, &doc); err != nil || doc.ID <= 0 {
			continue
		}
		if doc.Enabled != nil && !*doc.Enabled {
			continue
		}
		docs = append(docs, doc)
	}
	sort.Slice(docs, func(i, j int) bool {
		if docs[i].Order != docs[j].Order {
			return docs[i].Order < docs[j].Order
		}
		if docs[i].PostingAt != docs[j].PostingAt {
			return docs[i].PostingAt > docs[j].PostingAt
		}
		return docs[i].ID > docs[j].ID
	})
	return docs
}

func parseNotificationTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Now().UTC()
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC()
	}
	return time.Now().UTC()
}

func parseNotificationTabCategory(v any) protocol.NotificationTabCategory {
	switch x := v.(type) {
	case float64:
		return protocol.NotificationTabCategory(int32(x))
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "important", "1":
			return protocol.NotificationTabCategory_Important
		case "updateinformation", "update", "2":
			return protocol.NotificationTabCategory_UpdateInformation
		case "buginformation", "bug", "3":
			return protocol.NotificationTabCategory_BugInformation
		}
	}
	return protocol.NotificationTabCategory_Important
}

func parseNotificationCategory(v any) protocol.NotificationCategory {
	switch x := v.(type) {
	case float64:
		return protocol.NotificationCategory(int32(x))
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "notification", "1":
			return protocol.NotificationCategory_Notification
		case "update", "2":
			return protocol.NotificationCategory_Update
		case "campaign", "3":
			return protocol.NotificationCategory_Campaign
		case "event", "4":
			return protocol.NotificationCategory_Event
		case "gacha", "5":
			return protocol.NotificationCategory_Gacha
		case "bug", "6":
			return protocol.NotificationCategory_Bug
		}
	}
	return protocol.NotificationCategory_Notification
}

func parseNotificationBody(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "[]"
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	return trimmed
}

func (s *Service) queryNotifications(ctx context.Context, accountID *int64, inTitle bool) ([]*protocol.NotificationResult, error) {
	seen := map[int64]bool{}
	out := make([]*protocol.NotificationResult, 0, 16)

	defaultBanner := "Notification/Banner00004"
	if s != nil && s.d != nil && strings.TrimSpace(s.d.Config.Notifications.DefaultBannerPath) != "" {
		defaultBanner = strings.TrimSpace(s.d.Config.Notifications.DefaultBannerPath)
	}

	for _, doc := range s.loadFileNotifications() {
		if inTitle && doc.ShowInTitle != nil && !*doc.ShowInTitle {
			continue
		}
		if !inTitle && doc.ShowInHome != nil && !*doc.ShowInHome {
			continue
		}
		if seen[doc.ID] {
			continue
		}
		seen[doc.ID] = true
		banner := strings.TrimSpace(doc.BannerPath)
		if banner == "" {
			banner = defaultBanner
		}
		postingAt := parseNotificationTime(doc.PostingAt)
		updatedAt := parseNotificationTime(doc.LastUpdatedAt)
		if doc.LastUpdatedAt == "" {
			updatedAt = postingAt
		}
		out = append(out, &protocol.NotificationResult{
			Id:                      doc.ID,
			BannerPath:              banner,
			Title:                   doc.Title,
			PostingAt:               postingAt,
			LastUpdatedAt:           updatedAt,
			NotificationTabCategory: parseNotificationTabCategory(doc.TabCategory),
			NotificationCategory:    parseNotificationCategory(doc.Category),
			IsConfirmation:          doc.IsConfirm,
			Order:                   doc.Order,
		})
	}

	var rows []struct {
		ProtocolNotificationID int64   `gorm:"column:protocol_notification_id"`
		NotificationType       int32   `gorm:"column:notification_type"`
		TabCategory            int32   `gorm:"column:tab_category"`
		Title                  *string `gorm:"column:title"`
		PayloadJSON            *string `gorm:"column:payload_json"`
		CreatedAt              int64   `gorm:"column:created_at"`
	}
	var err error
	if accountID != nil {
		err = s.d.DB.WithContext(ctx).Raw(
			`SELECT protocol_notification_id, notification_type, tab_category, title, payload_json, created_at
			 FROM notifications WHERE user_id IS NULL OR user_id = ? ORDER BY created_at DESC LIMIT 100`,
			*accountID,
		).Scan(&rows).Error
	} else {
		err = s.d.DB.WithContext(ctx).Raw(
			`SELECT protocol_notification_id, notification_type, tab_category, title, payload_json, created_at
			 FROM notifications WHERE user_id IS NULL ORDER BY created_at DESC LIMIT 100`,
		).Scan(&rows).Error
	}
	if err == nil {
		for i, r := range rows {
			if seen[r.ProtocolNotificationID] {
				continue
			}
			seen[r.ProtocolNotificationID] = true
			title := ""
			if r.Title != nil {
				title = *r.Title
			}
			banner := defaultBanner
			if r.PayloadJSON != nil {
				var meta map[string]any
				if json.Unmarshal([]byte(*r.PayloadJSON), &meta) == nil {
					if v, ok := meta["banner_path"].(string); ok && v != "" {
						banner = v
					}
				}
			}
			t := time.UnixMilli(r.CreatedAt).UTC()
			out = append(out, &protocol.NotificationResult{
				Id:                      r.ProtocolNotificationID,
				BannerPath:              banner,
				Title:                   title,
				PostingAt:               t,
				LastUpdatedAt:           t,
				NotificationTabCategory: protocol.NotificationTabCategory(r.TabCategory),
				NotificationCategory:    protocol.NotificationCategory(r.NotificationType),
				IsConfirmation:          false,
				Order:                   int32(len(out) + i + 1),
			})
		}
	}
	return out, nil
}

// GetNotificationContent fetches a single notification's full content by protocol notification ID.
func (s *Service) GetNotificationContent(ctx context.Context, notificationID int64) (*protocol.NotificationContentResult, error) {
	if notificationID <= 0 {
		return nil, nil
	}
	for _, doc := range s.loadFileNotifications() {
		if doc.ID == notificationID {
			postingAt := parseNotificationTime(doc.PostingAt)
			updatedAt := parseNotificationTime(doc.LastUpdatedAt)
			if doc.LastUpdatedAt == "" {
				updatedAt = postingAt
			}
			return &protocol.NotificationContentResult{
				Id:                      doc.ID,
				Body:                    parseNotificationBody(doc.Body),
				Title:                   doc.Title,
				PostingAt:               postingAt,
				LastUpdatedAt:           updatedAt,
				NotificationTabCategory: parseNotificationTabCategory(doc.TabCategory),
				NotificationCategory:    parseNotificationCategory(doc.Category),
				BannerPath:              doc.BannerPath,
			}, nil
		}
	}
	var row struct {
		ProtocolNotificationID int64   `gorm:"column:protocol_notification_id"`
		NotificationType       int32   `gorm:"column:notification_type"`
		TabCategory            int32   `gorm:"column:tab_category"`
		Title                  *string `gorm:"column:title"`
		Body                   *string `gorm:"column:body"`
		PayloadJSON            *string `gorm:"column:payload_json"`
		CreatedAt              int64   `gorm:"column:created_at"`
	}
	err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_notification_id, notification_type, tab_category, title, body, payload_json, created_at
		 FROM notifications WHERE protocol_notification_id = ? LIMIT 1`,
		notificationID,
	).Scan(&row).Error
	if err != nil || row.ProtocolNotificationID == 0 {
		return nil, nil
	}
	title, body, banner := "", "", ""
	if row.Title != nil {
		title = *row.Title
	}
	if row.Body != nil {
		body = *row.Body
	}
	if row.PayloadJSON != nil {
		var meta map[string]any
		if json.Unmarshal([]byte(*row.PayloadJSON), &meta) == nil {
			if v, ok := meta["banner_path"].(string); ok {
				banner = v
			}
		}
	}
	t := time.UnixMilli(row.CreatedAt).UTC()
	return &protocol.NotificationContentResult{
		Id:                      row.ProtocolNotificationID,
		Body:                    body,
		Title:                   title,
		PostingAt:               t,
		LastUpdatedAt:           t,
		NotificationTabCategory: protocol.NotificationTabCategory(row.TabCategory),
		NotificationCategory:    protocol.NotificationCategory(row.NotificationType),
		BannerPath:              banner,
	}, nil
}

// UpdateNotificationReadTime persists the last-read timestamp for a notification tab category.
func (s *Service) UpdateNotificationReadTime(ctx context.Context, accountID int64, payload protocol.ReadNotificationPayload) (*protocol.Notification, error) {
	col := ""
	switch payload.TabCategory {
	case protocol.NotificationTabCategory_Important:
		col = "important_read_at"
	case protocol.NotificationTabCategory_UpdateInformation:
		col = "update_read_at"
	case protocol.NotificationTabCategory_BugInformation:
		col = "bug_read_at"
	default:
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_tab_category"}
	}
	readAtMs := payload.ReadAt.UTC().UnixMilli()
	nowMs := s.d.Clock.NowUTC().UnixMilli()

	err := s.d.DB.WithContext(ctx).Exec(
		`INSERT INTO user_notification_states (user_id, `+col+`, updated_at, revision)
		 VALUES (?, ?, ?, 1)
		 ON CONFLICT (user_id) DO UPDATE
		 SET `+col+` = EXCLUDED.`+col+`, updated_at = EXCLUDED.updated_at, revision = user_notification_states.revision + 1`,
		accountID, readAtMs, nowMs,
	).Error
	if err != nil {
		return nil, err
	}
	return s.loadNotificationState(ctx, accountID)
}

// CheckReceiveLoginBonus returns pending login bonus grants (empty when none are configured).
func (s *Service) CheckReceiveLoginBonus(_ context.Context, _ int64) ([]*protocol.LoginBonusResult, []any, error) {
	return []*protocol.LoginBonusResult{}, []any{}, nil
}

// RecoverStaminaByJewel spends jewels to recover player stamina.

/////////////////// Home Preferences and Player State ///////////////////

// RecoverStaminaByJewel consumes paid/free jewels to restore stamina.
func (s *Service) RecoverStaminaByJewel(ctx context.Context, accountID int64, times int32) (*protocol.User, *protocol.Currency, error) {
	cost := int64(times) * staminaRecoveryJewelCostPerTime
	gain := times * staminaRecoveryAmountPerTime
	nowMs := s.d.Clock.NowUTC().UnixMilli()

	var updatedUser *protocol.User
	var updatedCurrency *protocol.Currency

	err := db.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		var profile model.UserProfile
		if err := tx.First(&profile, "user_id = ?", accountID).Error; err != nil {
			return err
		}
		var jewel model.AssetWallet
		if err := tx.Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", accountID, currencyTypeJewel).
			First(&jewel).Error; err != nil {
			return &DomainError{StatusCode: http.StatusBadRequest, Reason: "insufficient_jewel"}
		}
		totalJewel := jewel.FreeAmount + jewel.PaidAmount
		if totalJewel < cost {
			return &DomainError{StatusCode: http.StatusBadRequest, Reason: "insufficient_jewel"}
		}
		// Spend free jewel first, then paid jewel
		remaining := cost
		if jewel.FreeAmount >= remaining {
			jewel.FreeAmount -= remaining
			remaining = 0
		} else {
			remaining -= jewel.FreeAmount
			jewel.FreeAmount = 0
			jewel.PaidAmount -= remaining
		}
		jewel.UpdatedAt = nowMs
		if err := tx.Save(&jewel).Error; err != nil {
			return err
		}

		profile.CurrentStamina += gain
		profile.StaminaRecoverTimesWithJewel += times
		profile.UpdatedAt = nowMs
		if err := tx.Save(&profile).Error; err != nil {
			return err
		}

		var wallets []model.AssetWallet
		if err := tx.Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
			return err
		}
		updatedUser = ToProtocolUser(&profile, wallets)
		updatedCurrency = &protocol.Currency{
			Id:        accountID,
			Coin:      updatedUser.Coin,
			FreeJewel: updatedUser.FreeJewel,
			PaidJewel: updatedUser.PaidJewel,
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return updatedUser, updatedCurrency, nil
}

// UpdateHomeDisplayPreference updates user_home_display_preferences and returns the updated object.
func (s *Service) UpdateHomeDisplayPreference(ctx context.Context, accountID int64, p protocol.UpdateHomeDisplayPreferencePayload) (*protocol.HomeDisplayPreference, error) {
	nowMs := s.d.Clock.NowUTC().UnixMilli()
	valOrZero := func(v *int64) int64 {
		if v == nil {
			return 0
		}
		return *v
	}
	res := s.d.DB.WithContext(ctx).Exec(
		`INSERT INTO user_home_display_preferences (
			user_id, protocol_object_id, character_base_master_id, costume_master_id,
			member_character_base_master_id, story_character_base_master_id, shop_character_base_master_id,
			member_costume_master_id, story_costume_master_id, shop_costume_master_id,
			illust_character_master_id, display_awakening_status, home_character_display_type,
			login_bonus_character_base_master_id, login_bonus_costume_master_id, updated_at, revision
		) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id) DO UPDATE SET
			character_base_master_id = EXCLUDED.character_base_master_id,
			costume_master_id = EXCLUDED.costume_master_id,
			member_character_base_master_id = EXCLUDED.member_character_base_master_id,
			story_character_base_master_id = EXCLUDED.story_character_base_master_id,
			shop_character_base_master_id = EXCLUDED.shop_character_base_master_id,
			member_costume_master_id = EXCLUDED.member_costume_master_id,
			story_costume_master_id = EXCLUDED.story_costume_master_id,
			shop_costume_master_id = EXCLUDED.shop_costume_master_id,
			illust_character_master_id = EXCLUDED.illust_character_master_id,
			display_awakening_status = EXCLUDED.display_awakening_status,
			home_character_display_type = EXCLUDED.home_character_display_type,
			login_bonus_character_base_master_id = EXCLUDED.login_bonus_character_base_master_id,
			login_bonus_costume_master_id = EXCLUDED.login_bonus_costume_master_id,
			updated_at = EXCLUDED.updated_at,
			revision = user_home_display_preferences.revision + 1`,
		accountID,
		valOrZero(p.HomeCharacterBaseMasterId),
		valOrZero(p.HomeCostumeMasterId),
		valOrZero(p.MemberCharacterBaseMasterId),
		valOrZero(p.StoryCharacterBaseMasterId),
		valOrZero(p.ShopCharacterBaseMasterId),
		valOrZero(p.MemberCostumeMasterId),
		valOrZero(p.StoryCostumeMasterId),
		valOrZero(p.ShopCostumeMasterId),
		p.IllustCharacterMasterId,
		p.DisplayAwakeningStatus,
		int32(p.HomeCharacterDisplayType),
		valOrZero(p.LoginBonusCharacterBaseMasterId),
		valOrZero(p.LoginBonusSpineCostumeMasterId),
		nowMs,
	)
	if res.Error != nil {
		return nil, res.Error
	}
	pref, _, err := s.loadHomeDisplayAndBGM(ctx, accountID)
	return pref, err
}

// SetHomeBGM updates the player's home BGM preference.
func (s *Service) SetHomeBGM(ctx context.Context, accountID, bgmMasterID int64, selType protocol.HomeBGMSelectionTypes, detailMasterID int64) (*protocol.HomeBGM, error) {
	nowMs := s.d.Clock.NowUTC().UnixMilli()
	var detailPtr *int64
	if detailMasterID > 0 {
		d := detailMasterID
		detailPtr = &d
	}
	if err := s.d.DB.WithContext(ctx).Exec(
		`INSERT INTO user_home_display_preferences (user_id, protocol_object_id, bgm_master_id, bgm_selection_type, bgm_detail_master_id, updated_at, revision)
		 VALUES (?, 1, ?, ?, ?, ?, 1)
		 ON CONFLICT (user_id) DO UPDATE SET
		 	bgm_master_id = EXCLUDED.bgm_master_id,
		 	bgm_selection_type = EXCLUDED.bgm_selection_type,
		 	bgm_detail_master_id = EXCLUDED.bgm_detail_master_id,
		 	updated_at = EXCLUDED.updated_at,
		 	revision = user_home_display_preferences.revision + 1`,
		accountID, bgmMasterID, int32(selType), detailPtr, nowMs,
	).Error; err != nil {
		return nil, err
	}
	return &protocol.HomeBGM{
		HomeBGMMasterId:       bgmMasterID,
		SelectionType:         selType,
		HomeBGMDetailMasterId: detailPtr,
	}, nil
}

// UpdateTutorial persists tutorial_status on user_profiles and returns the updated User.
func (s *Service) UpdateTutorial(ctx context.Context, accountID int64, status protocol.TutorialStatus) (*protocol.User, error) {
	nowMs := s.d.Clock.NowUTC().UnixMilli()
	res := s.d.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"tutorial_status": int32(status),
			"updated_at":      nowMs,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, &DomainError{StatusCode: http.StatusInternalServerError, Reason: "profile_not_found"}
	}
	return s.getCurrentUser(ctx, accountID)
}

// UpdateSplashLastDisplayTime updates splash_last_displayed_at on user_profiles.
func (s *Service) UpdateSplashLastDisplayTime(ctx context.Context, accountID int64, at time.Time) (*protocol.User, error) {
	atMs := at.UTC().UnixMilli()
	if err := s.d.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"splash_last_displayed_at": atMs,
			"updated_at":               atMs,
		}).Error; err != nil {
		return nil, err
	}
	return s.getCurrentUser(ctx, accountID)
}

// MarkGameHintsRead marks the given page categories as read and returns the updated GameHint objects.
func (s *Service) MarkGameHintsRead(ctx context.Context, accountID int64, categories []protocol.PageCategories) ([]*protocol.GameHint, error) {
	nowMs := s.d.Clock.NowUTC().UnixMilli()
	out := make([]*protocol.GameHint, 0, len(categories))
	for _, cat := range categories {
		catVal := int32(cat)
		if err := s.d.DB.WithContext(ctx).Exec(
			`INSERT INTO user_game_hints (user_id, hint_master_id, page_category, viewed, protocol_object_id, updated_at, revision)
			 VALUES (?, ?, ?, true, ?, ?, 1)
			 ON CONFLICT (user_id, hint_master_id) DO UPDATE SET viewed = true, updated_at = EXCLUDED.updated_at, revision = user_game_hints.revision + 1`,
			accountID, int64(catVal), catVal, int64(catVal), nowMs,
		).Error; err != nil {
			return nil, err
		}
		out = append(out, &protocol.GameHint{
			Id:             int64(catVal),
			PageCategory:   cat,
			HasAlreadyRead: true,
		})
	}
	return out, nil
}

// ReleasePlayerRankCap clears the rank cap flag on user_profiles.
func (s *Service) ReleasePlayerRankCap(ctx context.Context, accountID int64) ([]any, error) {
	nowMs := s.d.Clock.NowUTC().UnixMilli()
	if err := s.d.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"is_caped_player_rank":               false,
			"require_caped_player_rank_announce": false,
			"updated_at":                         nowMs,
		}).Error; err != nil {
		return nil, err
	}
	user, err := s.getCurrentUser(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return []any{user}, nil
}

// UpdateCapedPlayerRankAnnounce clears require_caped_player_rank_announce on user_profiles.
func (s *Service) UpdateCapedPlayerRankAnnounce(ctx context.Context, accountID int64) (*protocol.User, error) {
	nowMs := s.d.Clock.NowUTC().UnixMilli()
	if err := s.d.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"require_caped_player_rank_announce": false,
			"updated_at":                         nowMs,
		}).Error; err != nil {
		return nil, err
	}
	return s.getCurrentUser(ctx, accountID)
}

// EditProfile updates editable profile fields on user_profiles and returns the updated UserProfile.
func (s *Service) EditProfile(ctx context.Context, accountID int64, p protocol.EditUserProfilePayload) (*protocol.UserProfile, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" || len([]rune(name)) > 20 {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_name"}
	}
	intro := strings.TrimSpace(p.Introduction)
	if len([]rune(intro)) > 100 {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_introduction"}
	}

	nowMs := s.d.Clock.NowUTC().UnixMilli()
	var profile model.UserProfile
	if err := s.d.DB.WithContext(ctx).First(&profile, "user_id = ?", accountID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, &DomainError{StatusCode: http.StatusNotFound, Reason: "profile_not_found"}
		}
		return nil, err
	}

	profile.DisplayName = name
	profile.Comment = intro
	if p.MainUCharacterId > 0 {
		profile.MainUCharacterID = p.MainUCharacterId
	}
	if p.MainCharacterMasterId > 0 {
		id := p.MainCharacterMasterId
		profile.FavoriteCharacterMasterID = &id
	}
	profile.NameplateMasterID = p.MNameplateId
	if p.MNameColorId > 0 {
		id := p.MNameColorId
		profile.NameColorMasterID = &id
	}
	profile.TrophyMasterID = p.MTrophyId1
	profile.TrophyMasterID2 = p.MTrophyId2
	profile.TrophyMasterID3 = p.MTrophyId3
	profile.IsPublicPlayerRate = p.IsPublicPlayerRate
	if p.IconFrameMasterId > 0 {
		id := p.IconFrameMasterId
		profile.IconFrameMasterID = &id
	}
	profile.UpdatedAt = nowMs

	if err := s.d.DB.WithContext(ctx).Save(&profile).Error; err != nil {
		return nil, err
	}
	return toProtocolUserProfile(&profile), nil
}

/////////////////// Home and Notification Load Helpers ///////////////////

func (s *Service) loadHomeDisplayAndBGM(ctx context.Context, accountID int64) (*protocol.HomeDisplayPreference, *protocol.HomeBGM, error) {
	var row struct {
		ProtocolObjectID                int64  `gorm:"column:protocol_object_id"`
		CharacterBaseMasterID           int64  `gorm:"column:character_base_master_id"`
		CostumeMasterID                 int64  `gorm:"column:costume_master_id"`
		MemberCharacterBaseMasterID     int64  `gorm:"column:member_character_base_master_id"`
		StoryCharacterBaseMasterID      int64  `gorm:"column:story_character_base_master_id"`
		ShopCharacterBaseMasterID       int64  `gorm:"column:shop_character_base_master_id"`
		MemberCostumeMasterID           int64  `gorm:"column:member_costume_master_id"`
		StoryCostumeMasterID            int64  `gorm:"column:story_costume_master_id"`
		ShopCostumeMasterID             int64  `gorm:"column:shop_costume_master_id"`
		IllustCharacterMasterID         int64  `gorm:"column:illust_character_master_id"`
		DisplayAwakeningStatus          bool   `gorm:"column:display_awakening_status"`
		HomeCharacterDisplayType        int32  `gorm:"column:home_character_display_type"`
		LoginBonusCharacterBaseMasterID int64  `gorm:"column:login_bonus_character_base_master_id"`
		LoginBonusCostumeMasterID       int64  `gorm:"column:login_bonus_costume_master_id"`
		BGMMasterID                     *int64 `gorm:"column:bgm_master_id"`
		BGMSelectionType                int32  `gorm:"column:bgm_selection_type"`
		BGMDetailMasterID               *int64 `gorm:"column:bgm_detail_master_id"`
	}
	err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, character_base_master_id, costume_master_id,
		        member_character_base_master_id, story_character_base_master_id, shop_character_base_master_id,
		        member_costume_master_id, story_costume_master_id, shop_costume_master_id,
		        illust_character_master_id, display_awakening_status, home_character_display_type,
		        login_bonus_character_base_master_id, login_bonus_costume_master_id,
		        bgm_master_id, bgm_selection_type, bgm_detail_master_id
		 FROM user_home_display_preferences WHERE user_id = ?`,
		accountID,
	).Scan(&row).Error
	if err != nil || row.ProtocolObjectID == 0 {
		return nil, nil, err
	}
	ptrIfPos := func(v int64) *int64 {
		if v <= 0 {
			return nil
		}
		x := v
		return &x
	}
	pref := &protocol.HomeDisplayPreference{
		Id:                              row.ProtocolObjectID,
		HomeCharacterBaseMasterId:       ptrIfPos(row.CharacterBaseMasterID),
		MemberCharacterBaseMasterId:     ptrIfPos(row.MemberCharacterBaseMasterID),
		StoryCharacterBaseMasterId:      ptrIfPos(row.StoryCharacterBaseMasterID),
		ShopCharacterBaseMasterId:       ptrIfPos(row.ShopCharacterBaseMasterID),
		HomeCostumeMasterId:             ptrIfPos(row.CostumeMasterID),
		MemberCostumeMasterId:           ptrIfPos(row.MemberCostumeMasterID),
		StoryCostumeMasterId:            ptrIfPos(row.StoryCostumeMasterID),
		ShopCostumeMasterId:             ptrIfPos(row.ShopCostumeMasterID),
		IllustCharacterMasterId:         row.IllustCharacterMasterID,
		DisplayAwakeningStatus:          row.DisplayAwakeningStatus,
		HomeCharacterDisplayType:        protocol.HomeCharacterDisplayTypes(row.HomeCharacterDisplayType),
		LoginBonusCharacterBaseMasterId: ptrIfPos(row.LoginBonusCharacterBaseMasterID),
		LoginBonusCostumeMasterId:       ptrIfPos(row.LoginBonusCostumeMasterID),
	}
	var bgm *protocol.HomeBGM
	if row.BGMMasterID != nil {
		sel := protocol.HomeBGMSelectionTypes(row.BGMSelectionType)
		if sel != protocol.HomeBGMSelectionTypes_Random {
			sel = protocol.HomeBGMSelectionTypes_UserSelect
		}
		bgm = &protocol.HomeBGM{
			HomeBGMMasterId:       *row.BGMMasterID,
			SelectionType:         sel,
			HomeBGMDetailMasterId: row.BGMDetailMasterID,
		}
	}
	return pref, bgm, nil
}

func (s *Service) loadNotificationState(ctx context.Context, accountID int64) (*protocol.Notification, error) {
	var row struct {
		UserID          int64  `gorm:"column:user_id"`
		ImportantReadAt *int64 `gorm:"column:important_read_at"`
		UpdateReadAt    *int64 `gorm:"column:update_read_at"`
		BugReadAt       *int64 `gorm:"column:bug_read_at"`
	}
	err := s.d.DB.WithContext(ctx).Raw(
		`SELECT user_id, important_read_at, update_read_at, bug_read_at FROM user_notification_states WHERE user_id = ?`,
		accountID,
	).Scan(&row).Error
	if err != nil || row.UserID == 0 {
		return nil, err
	}
	toTime := func(ms *int64) time.Time {
		if ms == nil || *ms <= 0 {
			return time.Unix(0, 0).UTC()
		}
		return time.UnixMilli(*ms).UTC()
	}
	return &protocol.Notification{
		Id:              row.UserID,
		ImportantReadAt: toTime(row.ImportantReadAt),
		UpdateReadAt:    toTime(row.UpdateReadAt),
		BugReadAt:       toTime(row.BugReadAt),
	}, nil
}
