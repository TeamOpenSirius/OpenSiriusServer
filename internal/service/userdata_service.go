package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
)

const (
	MaxStaminaRecoverTimesPerRequest = 100
	staminaRecoveryJewelCostPerTime  = int64(50)
	staminaRecoveryAmountPerTime     = int32(100)
)

// DomainError carries an HTTP status code and reason string for handler responses.
type DomainError struct {
	StatusCode int
	Reason     string
}

func (e *DomainError) Error() string { return e.Reason }

// UserDataService handles MasterData manifest, user snapshot assembly, notifications,
// login bonus, player actions, and profile editing.
type UserDataService struct {
	c *Container
}

// NewUserDataService constructs a UserDataService backed by Container.
func NewUserDataService(c *Container) *UserDataService {
	return &UserDataService{c: c}
}

// BuildMasterDataManifest returns the current MasterData manifest.
func (s *UserDataService) BuildMasterDataManifest() *protocol.MasterDataManifest {
	return &protocol.MasterDataManifest{
		Uri:              "mastermemory.db",
		SasToken:         "",
		Version:          "1.0.0-oss",
		PublishTimestamp: s.c.Clock.NowUTC().UnixMilli(),
	}
}

// BuildUserDataSnapshot builds the initial /api/data/user snapshot array for accountID.
func (s *UserDataService) BuildUserDataSnapshot(ctx context.Context, accountID int64) ([]any, error) {
	objects := make([]any, 0, 16)

	var profile model.UserProfile
	if err := s.c.DB.WithContext(ctx).First(&profile, "user_id = ?", accountID).Error; err != nil {
		return nil, err
	}
	var wallets []model.AssetWallet
	if err := s.c.DB.WithContext(ctx).Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
		return nil, err
	}

	objects = append(objects, ToProtocolUser(&profile, wallets))

	var paidJewel, freeJewel, coin int32
	for _, w := range wallets {
		switch w.CurrencyType {
		case currencyTypeJewel:
			paidJewel += int32(w.PaidAmount)
			freeJewel += int32(w.FreeAmount)
		case currencyTypeCoin:
			coin += int32(w.FreeAmount + w.PaidAmount)
		}
	}
	objects = append(objects, &protocol.Currency{
		Id:        accountID,
		Coin:      coin,
		FreeJewel: freeJewel,
		PaidJewel: paidJewel,
	})

	objects = append(objects, toProtocolUserProfile(&profile))

	// UserPreference
	var prefRow struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		MultiPartyID     int64 `gorm:"column:multi_party_id"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, multi_party_id FROM user_preferences WHERE user_id = ?`, accountID,
	).Scan(&prefRow).Error; err == nil && prefRow.ProtocolObjectID > 0 {
		var birthPtr *time.Time
		if profile.BirthDate != nil {
			t := time.UnixMilli(*profile.BirthDate).UTC()
			birthPtr = &t
		}
		objects = append(objects, &protocol.UserPreference{
			Id:           prefRow.ProtocolObjectID,
			MultiPartyId: prefRow.MultiPartyID,
			BirthDate:    birthPtr,
		})
	}

	// HomeDisplayPreference + HomeBGM
	if homePref, homeBgm, err := s.loadHomeDisplayAndBGM(ctx, accountID); err == nil {
		if homePref != nil {
			objects = append(objects, homePref)
		}
		if homeBgm != nil {
			objects = append(objects, homeBgm)
		}
	}

	// Notification read state
	if notif, err := s.loadNotificationState(ctx, accountID); err == nil && notif != nil {
		objects = append(objects, notif)
	}

	// GameHints
	var hintRows []struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		PageCategory     int32 `gorm:"column:page_category"`
		Viewed           bool  `gorm:"column:viewed"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, page_category, viewed FROM user_game_hints WHERE user_id = ? ORDER BY hint_master_id`,
		accountID,
	).Scan(&hintRows).Error; err == nil {
		for _, h := range hintRows {
			objects = append(objects, &protocol.GameHint{
				Id:             h.ProtocolObjectID,
				PageCategory:   protocol.PageCategories(h.PageCategory),
				HasAlreadyRead: h.Viewed,
			})
		}
	}

	return objects, nil
}

// GetNotifications returns notifications visible to the authenticated account.
func (s *UserDataService) GetNotifications(ctx context.Context, accountID int64) ([]*protocol.NotificationResult, error) {
	return s.queryNotifications(ctx, &accountID)
}

// GetAnonymousNotifications returns public/anonymous notifications.
func (s *UserDataService) GetAnonymousNotifications(ctx context.Context, _ bool) ([]*protocol.NotificationResult, error) {
	return s.queryNotifications(ctx, nil)
}

func (s *UserDataService) queryNotifications(ctx context.Context, accountID *int64) ([]*protocol.NotificationResult, error) {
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
		err = s.c.DB.WithContext(ctx).Raw(
			`SELECT protocol_notification_id, notification_type, tab_category, title, payload_json, created_at
			 FROM notifications WHERE user_id IS NULL OR user_id = ? ORDER BY created_at DESC LIMIT 100`,
			*accountID,
		).Scan(&rows).Error
	} else {
		err = s.c.DB.WithContext(ctx).Raw(
			`SELECT protocol_notification_id, notification_type, tab_category, title, payload_json, created_at
			 FROM notifications WHERE user_id IS NULL ORDER BY created_at DESC LIMIT 100`,
		).Scan(&rows).Error
	}
	if err != nil {
		return []*protocol.NotificationResult{}, nil
	}

	out := make([]*protocol.NotificationResult, 0, len(rows))
	for i, r := range rows {
		title := ""
		if r.Title != nil {
			title = *r.Title
		}
		banner := ""
		if r.PayloadJSON != nil {
			var meta map[string]any
			if json.Unmarshal([]byte(*r.PayloadJSON), &meta) == nil {
				if v, ok := meta["banner_path"].(string); ok {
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
			Order:                   int32(i + 1),
		})
	}
	return out, nil
}

// GetNotificationContent fetches a single notification's full content by protocol notification ID.
func (s *UserDataService) GetNotificationContent(ctx context.Context, notificationID int64) (*protocol.NotificationContentResult, error) {
	if notificationID <= 0 {
		return nil, nil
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
	err := s.c.DB.WithContext(ctx).Raw(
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
func (s *UserDataService) UpdateNotificationReadTime(ctx context.Context, accountID int64, payload protocol.ReadNotificationPayload) (*protocol.Notification, error) {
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
	nowMs := s.c.Clock.NowUTC().UnixMilli()

	err := s.c.DB.WithContext(ctx).Exec(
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
func (s *UserDataService) CheckReceiveLoginBonus(_ context.Context, _ int64) ([]*protocol.LoginBonusResult, []any, error) {
	return []*protocol.LoginBonusResult{}, []any{}, nil
}

// RecoverStaminaByJewel spends jewels to recover player stamina.
func (s *UserDataService) RecoverStaminaByJewel(ctx context.Context, accountID int64, times int32) (*protocol.User, *protocol.Currency, error) {
	cost := int64(times) * staminaRecoveryJewelCostPerTime
	gain := times * staminaRecoveryAmountPerTime
	nowMs := s.c.Clock.NowUTC().UnixMilli()

	var updatedUser *protocol.User
	var updatedCurrency *protocol.Currency

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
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
func (s *UserDataService) UpdateHomeDisplayPreference(ctx context.Context, accountID int64, p protocol.UpdateHomeDisplayPreferencePayload) (*protocol.HomeDisplayPreference, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	valOrZero := func(v *int64) int64 {
		if v == nil {
			return 0
		}
		return *v
	}
	res := s.c.DB.WithContext(ctx).Exec(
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
func (s *UserDataService) SetHomeBGM(ctx context.Context, accountID, bgmMasterID int64, selType protocol.HomeBGMSelectionTypes, detailMasterID int64) (*protocol.HomeBGM, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var detailPtr *int64
	if detailMasterID > 0 {
		d := detailMasterID
		detailPtr = &d
	}
	if err := s.c.DB.WithContext(ctx).Exec(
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
func (s *UserDataService) UpdateTutorial(ctx context.Context, accountID int64, status protocol.TutorialStatus) (*protocol.User, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	res := s.c.DB.WithContext(ctx).Model(&model.UserProfile{}).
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
	return NewAccountService(s.c).GetCurrentUser(ctx, accountID)
}

// UpdateSplashLastDisplayTime updates splash_last_displayed_at on user_profiles.
func (s *UserDataService) UpdateSplashLastDisplayTime(ctx context.Context, accountID int64, at time.Time) (*protocol.User, error) {
	atMs := at.UTC().UnixMilli()
	if err := s.c.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"splash_last_displayed_at": atMs,
			"updated_at":               atMs,
		}).Error; err != nil {
		return nil, err
	}
	return NewAccountService(s.c).GetCurrentUser(ctx, accountID)
}

// MarkGameHintsRead marks the given page categories as read and returns the updated GameHint objects.
func (s *UserDataService) MarkGameHintsRead(ctx context.Context, accountID int64, categories []protocol.PageCategories) ([]*protocol.GameHint, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	out := make([]*protocol.GameHint, 0, len(categories))
	for _, cat := range categories {
		catVal := int32(cat)
		if err := s.c.DB.WithContext(ctx).Exec(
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
func (s *UserDataService) ReleasePlayerRankCap(ctx context.Context, accountID int64) ([]any, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	if err := s.c.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"is_caped_player_rank":               false,
			"require_caped_player_rank_announce": false,
			"updated_at":                         nowMs,
		}).Error; err != nil {
		return nil, err
	}
	user, err := NewAccountService(s.c).GetCurrentUser(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return []any{user}, nil
}

// UpdateCapedPlayerRankAnnounce clears require_caped_player_rank_announce on user_profiles.
func (s *UserDataService) UpdateCapedPlayerRankAnnounce(ctx context.Context, accountID int64) (*protocol.User, error) {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	if err := s.c.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"require_caped_player_rank_announce": false,
			"updated_at":                         nowMs,
		}).Error; err != nil {
		return nil, err
	}
	return NewAccountService(s.c).GetCurrentUser(ctx, accountID)
}

// EditProfile updates editable profile fields on user_profiles and returns the updated UserProfile.
func (s *UserDataService) EditProfile(ctx context.Context, accountID int64, p protocol.EditUserProfilePayload) (*protocol.UserProfile, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" || len([]rune(name)) > 20 {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_name"}
	}
	intro := strings.TrimSpace(p.Introduction)
	if len([]rune(intro)) > 100 {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_introduction"}
	}

	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var profile model.UserProfile
	if err := s.c.DB.WithContext(ctx).First(&profile, "user_id = ?", accountID).Error; err != nil {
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

	if err := s.c.DB.WithContext(ctx).Save(&profile).Error; err != nil {
		return nil, err
	}
	return toProtocolUserProfile(&profile), nil
}

func (s *UserDataService) loadHomeDisplayAndBGM(ctx context.Context, accountID int64) (*protocol.HomeDisplayPreference, *protocol.HomeBGM, error) {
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
	err := s.c.DB.WithContext(ctx).Raw(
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

func (s *UserDataService) loadNotificationState(ctx context.Context, accountID int64) (*protocol.Notification, error) {
	var row struct {
		UserID          int64  `gorm:"column:user_id"`
		ImportantReadAt *int64 `gorm:"column:important_read_at"`
		UpdateReadAt    *int64 `gorm:"column:update_read_at"`
		BugReadAt       *int64 `gorm:"column:bug_read_at"`
	}
	err := s.c.DB.WithContext(ctx).Raw(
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
	return &protocol.UserProfile{
		Id:                    p.ProtocolObjectID,
		Name:                  p.DisplayName,
		Introduction:          p.Comment,
		MainUCharacterId:      p.MainUCharacterID,
		MNameplateId:          p.NameplateMasterID,
		MNameColorId:          nameColorID,
		MTrophyId1:            p.TrophyMasterID,
		MTrophyId2:            p.TrophyMasterID2,
		MTrophyId3:            p.TrophyMasterID3,
		PlayerRate:            p.PlayerRateExact,
		IsPublicPlayerRate:    p.IsPublicPlayerRate,
		IsPublicAlbumMainPage: p.IsPublicAlbumMainPage,
		MainCharacterMasterId: mainCharMasterID,
		IconFrameMasterId:     iconFrameMasterID,
	}
}
