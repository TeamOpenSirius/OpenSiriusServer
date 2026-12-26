package service

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AccountStatusNormal  int32 = 0
	AccountStatusDeleted int32 = 1
	AccountStatusBanned  int32 = 2

	credentialTypeLoginToken int32 = 1
	credentialTypeProvider   int32 = 2

	sessionTTL          = 30 * 24 * time.Hour
	confirmationCodeTTL = 10 * time.Minute
	takeoverPBKDF2Iters = 210000
	currencyTypeJewel   = int32(1)
	currencyTypeCoin    = int32(2)

	MaxPlayerStaminaRecoveryTimes    = int32(20)
	playerStaminaRecoveryJewelCost   = int64(60)
	playerStaminaRecoverySystemLimit = int32(3000)
)

var (
	ErrAccountBanned    = errors.New("account_banned")
	ErrAccountNotFound  = errors.New("account_not_found")
	ErrInvalidBirthDate = errors.New("invalid_birth_date")
)

// AccountService handles registration, authentication, sessions, account linking, confirmation codes, and takeover.
type AccountService struct {
	c *Container
}

func init() {
	msgpack.Register(protocol.User{}, encodeProtocolUser, nil)
}

// NewAccountService constructs an AccountService backed by Container.
func NewAccountService(c *Container) *AccountService {
	return &AccountService{c: c}
}

// Register creates a new account, login token credential, initial user state rows, and an active session.
func (s *AccountService) Register(ctx context.Context, payload protocol.RegisterPayload, info apiwire.ClientInfo) (string, error) {
	name := strings.TrimSpace(payload.Name)
	if name == "" {
		name = "Player"
	}

	now := s.c.Clock.NowUTC()
	nowMs := now.UnixMilli()
	loginToken := newPrefixedToken("login", 32)
	userKey := newHexToken(16)
	accountUUID := newUUIDv4()

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var publicUserID int64
		if err := tx.Raw("SELECT nextval('public_user_id_sequence')").Scan(&publicUserID).Error; err != nil {
			// Fallback if sequence isn't created yet
			publicUserID = now.UnixNano() % 1_000_000_000_000
		}

		acc := model.AuthAccount{
			UserKey:      userKey,
			AccountUUID:  accountUUID,
			PublicUserID: publicUserID,
			Status:       AccountStatusNormal,
			CreatedAt:    nowMs,
			UpdatedAt:    nowMs,
			Revision:     1,
		}
		if err := tx.Create(&acc).Error; err != nil {
			return fmt.Errorf("create auth_account: %w", err)
		}

		cred := model.AuthCredential{
			AccountID:      acc.ID,
			CredentialType: credentialTypeLoginToken,
			Identifier:     loginToken,
			SecretHash:     auth.HashToken(loginToken),
			CreatedAt:      nowMs,
			UpdatedAt:      nowMs,
		}
		if err := tx.Create(&cred).Error; err != nil {
			return fmt.Errorf("create login_token credential: %w", err)
		}

		profile := model.UserProfile{
			UserID:               acc.ID,
			ProtocolObjectID:     1,
			DisplayName:          name,
			PlayerRank:           1,
			CurrentStamina:       newUserInitialStamina,
			MaxStaminaRestoredAt: nowMs,
			PlayerRankLimit:      defaultPlayerRankLimit,
			GameStartAt:          nowMs,
			HashUserID:           strconv.FormatInt(publicUserID, 10),
			TutorialStatus:       int32(protocol.TutorialStatus_Start),
			CreatedAt:            nowMs,
			UpdatedAt:            nowMs,
			Revision:             1,
		}
		if err := tx.Select("*").Create(&profile).Error; err != nil {
			return fmt.Errorf("create user_profile: %w", err)
		}
		if err := tx.Model(&model.UserProfile{}).
			Where("user_id = ?", acc.ID).
			UpdateColumn("tutorial_status", int32(protocol.TutorialStatus_Start)).Error; err != nil {
			return fmt.Errorf("set initial tutorial_status: %w", err)
		}

		wallets := []model.AssetWallet{
			{UserID: acc.ID, CurrencyType: currencyTypeJewel, CurrencyMasterID: 0, UpdatedAt: nowMs, Revision: 1},
			{UserID: acc.ID, CurrencyType: currencyTypeCoin, CurrencyMasterID: 0, UpdatedAt: nowMs, Revision: 1},
		}
		if err := tx.Create(&wallets).Error; err != nil {
			return fmt.Errorf("create asset_wallets: %w", err)
		}

		loginState := model.UserLoginState{
			UserID:    acc.ID,
			UpdatedAt: nowMs,
			Revision:  1,
		}
		if err := tx.Create(&loginState).Error; err != nil {
			return fmt.Errorf("create user_login_state: %w", err)
		}

		if err := tx.Exec(
			`INSERT INTO user_preferences (user_id, protocol_object_id, multi_party_id, preference_json, updated_at, revision)
			 VALUES (?, 1, 0, '{}'::jsonb, ?, 1) ON CONFLICT (user_id) DO NOTHING`,
			acc.ID, nowMs,
		).Error; err != nil {
			return fmt.Errorf("create user_preferences: %w", err)
		}

		if err := tx.Exec(
			`INSERT INTO user_home_display_preferences (user_id, protocol_object_id, updated_at, revision)
			 VALUES (?, 1, ?, 1) ON CONFLICT (user_id) DO NOTHING`,
			acc.ID, nowMs,
		).Error; err != nil {
			return fmt.Errorf("create user_home_display_preferences: %w", err)
		}

		if err := tx.Exec(
			`INSERT INTO user_notification_states (user_id, updated_at, revision)
			 VALUES (?, ?, 1) ON CONFLICT (user_id) DO NOTHING`,
			acc.ID, nowMs,
		).Error; err != nil {
			return fmt.Errorf("create user_notification_states: %w", err)
		}

		_, err := s.createSessionTx(tx, acc.ID, info, now)
		return err
	})
	if err != nil {
		return "", err
	}
	return loginToken, nil
}

// Authenticate validates a login token credential and creates a new active session.
func (s *AccountService) Authenticate(ctx context.Context, payload protocol.AuthenticatePayload, info apiwire.ClientInfo) (string, protocol.BanLevels, error) {
	token := strings.TrimSpace(payload.LoginToken)
	if token == "" || len(token) > 8192 {
		return "", protocol.BanLevels_Normal, nil
	}
	if strings.TrimSpace(payload.ApplicationVersion) != "" {
		info.ClientVersion = strings.TrimSpace(payload.ApplicationVersion)
	}

	var cred model.AuthCredential
	err := s.c.DB.WithContext(ctx).
		Where("credential_type = ? AND identifier = ?", credentialTypeLoginToken, token).
		First(&cred).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", protocol.BanLevels_Normal, nil
		}
		return "", protocol.BanLevels_Normal, err
	}

	var acc model.AuthAccount
	if err := s.c.DB.WithContext(ctx).First(&acc, cred.AccountID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", protocol.BanLevels_Normal, nil
		}
		return "", protocol.BanLevels_Normal, err
	}

	switch acc.Status {
	case AccountStatusNormal:
	case AccountStatusDeleted:
		return "", protocol.BanLevels_Normal, nil
	default:
		return "", protocol.BanLevels_Suspend, ErrAccountBanned
	}

	var accessToken string
	now := s.c.Clock.NowUTC()
	err = s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var sErr error
		accessToken, sErr = s.createSessionTx(tx, acc.ID, info, now)
		return sErr
	})
	if err != nil {
		return "", protocol.BanLevels_Normal, err
	}
	return accessToken, protocol.BanLevels_Normal, nil
}

// Login validates the bearer/session token, updates login timestamps, and returns LoginResult.
func (s *AccountService) Login(ctx context.Context, rawToken string) (*protocol.LoginResult, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, nil
	}
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var sess model.AuthSession
	err := s.c.DB.WithContext(ctx).
		Where("access_token_hash = ? AND revoked_at IS NULL AND expires_at > ?", auth.HashToken(rawToken), nowMs).
		First(&sess).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}

	_ = s.c.DB.WithContext(ctx).Model(&model.AuthAccount{}).
		Where("id = ?", sess.AccountID).
		Update("last_login_at", nowMs).Error
	_ = s.c.DB.WithContext(ctx).Model(&model.AuthSession{}).
		Where("id = ?", sess.ID).
		Update("last_used_at", nowMs).Error

	return &protocol.LoginResult{
		InvalidedStarPasses:             []protocol.StarPassTypes{},
		LoginPassNotification:           protocol.LoginPassNotificationTypes_None,
		IsApproachingLoginPassInvalided: false,
		InvalidedItemMasterIds:          []int64{},
		ApproachingItemMasterIds:        []int64{},
		StoryEventPointExchangeResult:   []*protocol.StoryEventPointExchangeResult{},
	}, nil
}

// GetCurrentUser returns the protocol User object for the authenticated account.
func (s *AccountService) GetCurrentUser(ctx context.Context, accountID int64) (*protocol.User, error) {
	var profile model.UserProfile
	if err := s.c.DB.WithContext(ctx).First(&profile, "user_id = ?", accountID).Error; err != nil {
		return nil, err
	}
	var wallets []model.AssetWallet
	if err := s.c.DB.WithContext(ctx).Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
		return nil, err
	}
	var account model.AuthAccount
	if err := s.c.DB.WithContext(ctx).Select("public_user_id").First(&account, accountID).Error; err != nil {
		return nil, err
	}
	user := ToProtocolUser(&profile, wallets)
	user.Id = account.PublicUserID
	user.HashUserId = strconv.FormatInt(account.PublicUserID, 10)
	return user, nil
}

func (s *AccountService) masterDB() *protocol.MasterDatabase {
	if s == nil || s.c == nil || s.c.MasterData == nil {
		return nil
	}
	return s.c.MasterData.Current()
}

func (s *AccountService) ensureInitialized(ctx context.Context, accountID int64) error {
	var characterCount int64
	if err := s.c.DB.WithContext(ctx).Table("character_instances").
		Where("user_id = ?", accountID).
		Count(&characterCount).Error; err != nil {
		return err
	}
	if characterCount > 0 {
		return nil
	}
	return NewUserDataService(s.c).EnsureInitialized(ctx, accountID)
}

func protocolUserWithoutBalances(profile *model.UserProfile, wallets []model.AssetWallet, publicUserID int64) *protocol.User {
	user := ToProtocolUser(profile, wallets)
	user.Id = publicUserID
	user.HashUserId = strconv.FormatInt(publicUserID, 10)
	user.PaidJewel = 0
	user.FreeJewel = 0
	user.Coin = 0
	return user
}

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

// RecoverStaminaByJewel mirrors PlayerStaminaRecoveryService.RecoverByJewelAsync.
func (s *AccountService) RecoverStaminaByJewel(ctx context.Context, accountID int64, times int32) (*protocol.User, *protocol.Currency, error) {
	if times <= 0 || times > MaxPlayerStaminaRecoveryTimes {
		return nil, nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_recovery_times"}
	}
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, nil, err
	}

	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var updatedUser *protocol.User
	var updatedCurrency *protocol.Currency

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var profile model.UserProfile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&profile, "user_id = ?", accountID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return &DomainError{StatusCode: http.StatusNotFound, Reason: "player_not_found"}
			}
			return err
		}
		if profile.StaminaRecoverTimesWithJewel < 0 {
			return &DomainError{StatusCode: http.StatusInternalServerError, Reason: "invalid_stamina_recovery_state"}
		}

		totalRecovery := int64(0)
		for index := int32(1); index <= times; index++ {
			totalRecovery += playerStaminaRecoveryAmount(profile.StaminaRecoverTimesWithJewel + index)
		}
		maxStamina := maxStaminaForRank(s.masterDB(), profile.PlayerRank)
		effectiveCurrent, effectiveMaxRestoredAt := resolvePiStamina(
			profile.CurrentStamina,
			maxStamina,
			profile.MaxStaminaRestoredAt,
			nowMs,
		)
		recoveredCurrent := int64(effectiveCurrent) + totalRecovery
		if recoveredCurrent > int64(playerStaminaRecoverySystemLimit) {
			return &DomainError{StatusCode: http.StatusConflict, Reason: "stamina_system_limit_exceeded"}
		}
		maxRestoredAt := effectiveMaxRestoredAt - totalRecovery*80*1000
		if recoveredCurrent >= int64(maxStamina) {
			maxRestoredAt = nowMs
		}

		var jewel model.AssetWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", accountID, currencyTypeJewel).
			First(&jewel).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return &DomainError{StatusCode: http.StatusConflict, Reason: "insufficient_jewel"}
			}
			return err
		}
		required := int64(times) * playerStaminaRecoveryJewelCost
		if jewel.FreeAmount+jewel.PaidAmount < required {
			return &DomainError{StatusCode: http.StatusConflict, Reason: "insufficient_jewel"}
		}
		freeUsed := min(jewel.FreeAmount, required)
		paidUsed := required - freeUsed
		jewel.FreeAmount -= freeUsed
		jewel.PaidAmount -= paidUsed
		jewel.UpdatedAt = nowMs
		jewel.Revision++
		if err := tx.Model(&jewel).
			Select("free_amount", "paid_amount", "updated_at", "revision").
			Updates(&jewel).Error; err != nil {
			return err
		}

		profile.CurrentStamina = int32(recoveredCurrent)
		profile.MaxStaminaRestoredAt = maxRestoredAt
		profile.StaminaRecoverTimesWithJewel += times
		profile.UpdatedAt = nowMs
		profile.Revision++
		if err := tx.Model(&profile).
			Select("current_stamina", "max_stamina_restored_at", "stamina_recover_times_with_jewel", "updated_at", "revision").
			Updates(&profile).Error; err != nil {
			return err
		}

		var publicUserID int64
		if err := tx.Model(&model.AuthAccount{}).
			Where("id = ?", accountID).
			Select("public_user_id").
			Scan(&publicUserID).Error; err != nil {
			return err
		}
		var wallets []model.AssetWallet
		if err := tx.Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
			return err
		}
		updatedUser = protocolUserWithoutBalances(&profile, wallets, publicUserID)
		updatedCurrency = protocolCurrency(profile.ProtocolObjectID, wallets)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return updatedUser, updatedCurrency, nil
}

// SetHomeBGM mirrors HomeBgmService.SetAsync.
func (s *AccountService) SetHomeBGM(
	ctx context.Context,
	accountID, bgmMasterID int64,
	selectionType protocol.HomeBGMSelectionTypes,
	detailMasterID int64,
) (*protocol.HomeBGM, error) {
	if accountID <= 0 || bgmMasterID <= 0 || detailMasterID < 0 ||
		(selectionType != protocol.HomeBGMSelectionTypes_UserSelect &&
			selectionType != protocol.HomeBGMSelectionTypes_Random) {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_request"}
	}
	normalizedDetailID := detailMasterID
	if selectionType == protocol.HomeBGMSelectionTypes_Random {
		normalizedDetailID = 0
	}
	md := s.masterDB()
	if md == nil || md.HomeBGMMaster == nil {
		return nil, &DomainError{StatusCode: http.StatusInternalServerError, Reason: "master_data_unavailable"}
	}
	if _, ok := md.HomeBGMMaster.Find(bgmMasterID); !ok {
		return nil, &DomainError{StatusCode: http.StatusNotFound, Reason: "home_bgm_master_not_found"}
	}
	if normalizedDetailID > 0 {
		if md.HomeBGMDetailMaster == nil {
			return nil, &DomainError{StatusCode: http.StatusNotFound, Reason: "home_bgm_detail_master_not_found"}
		}
		detail, ok := md.HomeBGMDetailMaster.Find(normalizedDetailID)
		if !ok {
			return nil, &DomainError{StatusCode: http.StatusNotFound, Reason: "home_bgm_detail_master_not_found"}
		}
		if detail.HomeBGMMasterId != bgmMasterID {
			return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "home_bgm_detail_mismatch"}
		}
	}
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}

	nowMs := s.c.Clock.NowUTC().UnixMilli()
	detail := nullablePositive(normalizedDetailID)
	res := s.c.DB.WithContext(ctx).Exec(
		`UPDATE user_home_display_preferences
		 SET bgm_master_id = ?, bgm_selection_type = ?, bgm_detail_master_id = ?,
		     updated_at = ?, revision = revision + 1
		 WHERE user_id = ?`,
		bgmMasterID, int32(selectionType), detail, nowMs, accountID,
	)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, &DomainError{StatusCode: http.StatusInternalServerError, Reason: "home_preference_not_found"}
	}
	return &protocol.HomeBGM{
		HomeBGMMasterId:       bgmMasterID,
		SelectionType:         selectionType,
		HomeBGMDetailMasterId: detail,
	}, nil
}

// UpdateHomeTransitionTime mirrors HomeTransitionService.UpdateLastTransitionTimeAsync.
func (s *AccountService) UpdateHomeTransitionTime(ctx context.Context, accountID int64, at time.Time) (*protocol.User, error) {
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	atMs := at.UTC().UnixMilli()
	var updatedUser *protocol.User
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		res := tx.Exec(
			`UPDATE user_profiles
			 SET splash_last_displayed_at = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ?`,
			atMs, atMs, accountID,
		)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return &DomainError{StatusCode: http.StatusInternalServerError, Reason: "profile_not_found"}
		}
		var profile model.UserProfile
		if err := tx.First(&profile, "user_id = ?", accountID).Error; err != nil {
			return err
		}
		var wallets []model.AssetWallet
		if err := tx.Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
			return err
		}
		var publicUserID int64
		if err := tx.Model(&model.AuthAccount{}).
			Where("id = ?", accountID).
			Select("public_user_id").
			Scan(&publicUserID).Error; err != nil {
			return err
		}
		updatedUser = protocolUserWithoutBalances(&profile, wallets, publicUserID)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updatedUser, nil
}

// MarkGameHintsRead mirrors GameHintService.MarkReadAsync.
func (s *AccountService) MarkGameHintsRead(ctx context.Context, accountID int64, categories []protocol.PageCategories) ([]*protocol.GameHint, error) {
	if len(categories) == 0 {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_payload"}
	}
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}

	ordered := make([]protocol.PageCategories, 0, len(categories))
	seen := make(map[protocol.PageCategories]bool, len(categories))
	for _, category := range categories {
		if !seen[category] {
			seen[category] = true
			ordered = append(ordered, category)
		}
	}
	masterIDs := make(map[protocol.PageCategories]int64)
	if md := s.masterDB(); md != nil && md.GameHintMaster != nil {
		for _, master := range md.GameHintMaster.All() {
			if master.Id > 0 {
				if _, exists := masterIDs[master.PageCategory]; !exists {
					masterIDs[master.PageCategory] = master.Id
				}
			}
		}
	}

	nowMs := s.c.Clock.NowUTC().UnixMilli()
	out := make([]*protocol.GameHint, 0, len(ordered))
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		type gameHintRow struct {
			HintMasterID     int64 `gorm:"column:hint_master_id"`
			PageCategory     int32 `gorm:"column:page_category"`
			Viewed           bool  `gorm:"column:viewed"`
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		categoryValues := make([]int32, 0, len(ordered))
		for _, category := range ordered {
			categoryValues = append(categoryValues, int32(category))
		}
		var rows []gameHintRow
		if err := tx.Raw(
			`SELECT hint_master_id, page_category, viewed, protocol_object_id
			 FROM user_game_hints
			 WHERE user_id = ? AND page_category IN ?
			 ORDER BY protocol_object_id`,
			accountID, categoryValues,
		).Scan(&rows).Error; err != nil {
			return err
		}
		byCategory := make(map[int32]gameHintRow, len(rows))
		for _, row := range rows {
			if _, exists := byCategory[row.PageCategory]; !exists {
				byCategory[row.PageCategory] = row
			}
		}
		for _, category := range ordered {
			categoryValue := int32(category)
			row, exists := byCategory[categoryValue]
			if !exists {
				var protocolObjectID int64
				if err := tx.Raw("SELECT nextval('protocol_object_id_sequence')").Scan(&protocolObjectID).Error; err != nil {
					return err
				}
				hintMasterID, ok := masterIDs[category]
				if !ok {
					hintMasterID = -int64(categoryValue)
				}
				if err := tx.Exec(
					`INSERT INTO user_game_hints
					 (user_id, hint_master_id, page_category, viewed, protocol_object_id, updated_at, revision)
					 VALUES (?, ?, ?, true, ?, ?, 1)`,
					accountID, hintMasterID, categoryValue, protocolObjectID, nowMs,
				).Error; err != nil {
					return err
				}
				row.HintMasterID = hintMasterID
				row.PageCategory = categoryValue
				row.Viewed = true
				row.ProtocolObjectID = protocolObjectID
			} else if !row.Viewed {
				if err := tx.Exec(
					`UPDATE user_game_hints
					 SET viewed = true, updated_at = ?, revision = revision + 1
					 WHERE user_id = ? AND hint_master_id = ?`,
					nowMs, accountID, row.HintMasterID,
				).Error; err != nil {
					return err
				}
			}
			out = append(out, &protocol.GameHint{
				Id:             row.ProtocolObjectID,
				PageCategory:   category,
				HasAlreadyRead: true,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// EditProfile mirrors ProfileEditService.EditAsync and its profile-mission reconciliation.
func (s *AccountService) EditProfile(
	ctx context.Context,
	accountID int64,
	payload protocol.EditUserProfilePayload,
) (*protocol.UserProfile, []protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	name := strings.TrimSpace(payload.Name)
	if name == "" || (payload.MainUCharacterId <= 0 && payload.MainCharacterMasterId <= 0) ||
		payload.HomeSkinMasterId < 0 {
		return nil, nil, nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_profile_edit"}
	}
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, nil, nil, err
	}

	nowMs := s.c.Clock.NowUTC().UnixMilli()
	var mainCharacter struct {
		ID                     int64 `gorm:"column:id"`
		ProtocolObjectID       int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID      int64 `gorm:"column:character_master_id"`
		DisplayAwakeningStatus bool  `gorm:"column:display_awakening_status"`
	}
	var profileRow struct {
		ProtocolObjectID      int64   `gorm:"column:protocol_object_id"`
		DisplayName           string  `gorm:"column:display_name"`
		Comment               string  `gorm:"column:comment"`
		MainUCharacterID      int64   `gorm:"column:main_u_character_id"`
		NameplateMasterID     *int64  `gorm:"column:nameplate_master_id"`
		NameColorMasterID     *int64  `gorm:"column:name_color_master_id"`
		TrophyMasterID        *int64  `gorm:"column:trophy_master_id"`
		TrophyMasterID2       *int64  `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3       *int64  `gorm:"column:trophy_master_id_3"`
		PlayerRateExact       float64 `gorm:"column:player_rate_exact"`
		IsPublicPlayerRate    bool    `gorm:"column:is_public_player_rate"`
		TotalSpCount          int32   `gorm:"column:total_sp_count"`
		IsPublicAlbumMainPage bool    `gorm:"column:is_public_album_main_page"`
		IconFrameMasterID     *int64  `gorm:"column:icon_frame_master_id"`
	}
	var homeSkinMasterID *int64
	var missionUpdates []protocol.IDataObjectUnion
	var effects []protocol.INotificationObjectUnion

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		var profile model.UserProfile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&profile, "user_id = ?", accountID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return &DomainError{StatusCode: http.StatusNotFound, Reason: "profile_not_found"}
			}
			return err
		}

		if payload.MainCharacterMasterId > 0 {
			if err := tx.Raw(
				`SELECT id, protocol_object_id, character_master_id, display_awakening_status
				 FROM character_instances
				 WHERE user_id = ? AND character_master_id = ?
				 ORDER BY protocol_object_id
				 LIMIT 1`,
				accountID, payload.MainCharacterMasterId,
			).Scan(&mainCharacter).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Raw(
				`SELECT id, protocol_object_id, character_master_id, display_awakening_status
				 FROM character_instances
				 WHERE user_id = ? AND protocol_object_id = ?
				 ORDER BY protocol_object_id
				 LIMIT 1`,
				accountID, payload.MainUCharacterId,
			).Scan(&mainCharacter).Error; err != nil {
				return err
			}
		}
		if mainCharacter.ID == 0 {
			return &DomainError{StatusCode: http.StatusBadRequest, Reason: "character_not_owned"}
		}

		var home struct {
			UserID           int64  `gorm:"column:user_id"`
			HomeSkinMasterID *int64 `gorm:"column:home_skin_master_id"`
		}
		if err := tx.Raw(
			`SELECT user_id, home_skin_master_id
			 FROM user_home_display_preferences
			 WHERE user_id = ?
			 FOR UPDATE`,
			accountID,
		).Scan(&home).Error; err != nil {
			return err
		}
		if home.UserID == 0 {
			return &DomainError{StatusCode: http.StatusInternalServerError, Reason: "home_preference_not_found"}
		}

		homeSkinMasterID = nullablePositive(payload.HomeSkinMasterId)
		if err := tx.Exec(
			`UPDATE user_home_display_preferences
			 SET home_skin_master_id = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ?`,
			homeSkinMasterID, nowMs, accountID,
		).Error; err != nil {
			return err
		}

		if mainCharacter.DisplayAwakeningStatus != payload.DisplayAwakeningStatus {
			mainCharacter.DisplayAwakeningStatus = payload.DisplayAwakeningStatus
			if err := tx.Exec(
				`UPDATE character_instances
				 SET display_awakening_status = ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND id = ?`,
				payload.DisplayAwakeningStatus, nowMs, accountID, mainCharacter.ID,
			).Error; err != nil {
				return err
			}
		}

		if err := tx.Model(&model.UserProfile{}).
			Where("user_id = ?", accountID).
			Updates(map[string]any{
				"display_name":                 name,
				"comment":                      payload.Introduction,
				"main_u_character_id":          mainCharacter.ProtocolObjectID,
				"favorite_character_master_id": mainCharacter.CharacterMasterID,
				"nameplate_master_id":          payload.MNameplateId,
				"name_color_master_id":         payload.NameBaseColorMasterid,
				"trophy_master_id":             payload.MTrophyId1,
				"trophy_master_id_2":           payload.MTrophyId2,
				"trophy_master_id_3":           payload.MTrophyId3,
				"is_public_player_rate":        payload.IsPublicPlayerRate,
				"icon_frame_master_id":         payload.IconFrameMasterId,
				"updated_at":                   nowMs,
				"revision":                     gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}

		if err := tx.Raw(
			`SELECT protocol_object_id, display_name, COALESCE(comment, '') AS comment,
			        main_u_character_id, nameplate_master_id, name_color_master_id,
			        trophy_master_id, trophy_master_id_2, trophy_master_id_3,
			        player_rate_exact, is_public_player_rate, total_sp_count,
			        is_public_album_main_page, icon_frame_master_id
			 FROM user_profiles
			 WHERE user_id = ?`,
			accountID,
		).Scan(&profileRow).Error; err != nil {
			return err
		}

		var err error
		missionUpdates, effects, err = s.reconcileProfileBeginnerMissions(ctx, tx, accountID, nowMs)
		return err
	})
	if err != nil {
		return nil, nil, nil, err
	}

	var classType int32
	_ = s.c.DB.WithContext(ctx).Raw(
		`SELECT current_class_type FROM league_user_basics WHERE user_id = ?`,
		accountID,
	).Scan(&classType).Error

	var nameColorMasterID, iconFrameMasterID, homeSkinID int64
	if profileRow.NameColorMasterID != nil {
		nameColorMasterID = *profileRow.NameColorMasterID
	}
	if profileRow.IconFrameMasterID != nil {
		iconFrameMasterID = *profileRow.IconFrameMasterID
	}
	if homeSkinMasterID != nil {
		homeSkinID = *homeSkinMasterID
	}
	updated := &protocol.UserProfile{
		Id:                     profileRow.ProtocolObjectID,
		Name:                   profileRow.DisplayName,
		Introduction:           profileRow.Comment,
		MainUCharacterId:       profileRow.MainUCharacterID,
		MNameplateId:           profileRow.NameplateMasterID,
		MNameColorId:           1,
		MTrophyId1:             profileRow.TrophyMasterID,
		MTrophyId2:             profileRow.TrophyMasterID2,
		MTrophyId3:             profileRow.TrophyMasterID3,
		PlayerRate:             profileRow.PlayerRateExact,
		IsPublicPlayerRate:     profileRow.IsPublicPlayerRate,
		LeagueClass:            protocol.LeagueClassTypes(classType),
		TotalSpCount:           profileRow.TotalSpCount,
		IsPublicAlbumMainPage:  profileRow.IsPublicAlbumMainPage,
		MainCharacterMasterId:  mainCharacter.CharacterMasterID,
		DisplayAwakeningStatus: mainCharacter.DisplayAwakeningStatus,
		IsPublicActivityLog:    false,
		NameBaseColorMasterId:  nameColorMasterID,
		IconFrameMasterId:      iconFrameMasterID,
		HomeSkinMasterId:       homeSkinID,
	}
	return updated, missionUpdates, effects, nil
}

func loadProfileMissionRow(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	master *protocol.MissionMaster,
	now time.Time,
) (*emMissionRow, error) {
	var row emMissionRow
	if err := tx.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id,
		        updated_at, revision
		 FROM mission_progress
		 WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
		accountID, master.Id, emMissionPeriodKey(*master, now),
	).Scan(&row).Error; err != nil {
		return nil, err
	}
	if row.UserID == 0 {
		return nil, nil
	}
	return &row, nil
}

func missionRowIsCleared(row *emMissionRow) bool {
	return row != nil && (row.Status >= emStatusCleared || row.ClaimedAt != nil)
}

func (s *AccountService) reconcileProfileBeginnerMissions(
	ctx context.Context,
	tx *gorm.DB,
	accountID, nowMs int64,
) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	md := s.masterDB()
	if md == nil || md.MissionMaster == nil {
		return nil, nil, nil
	}
	now := time.UnixMilli(nowMs).UTC()
	masters := make(map[int64]*protocol.MissionMaster, 42)
	for _, master := range md.MissionMaster.All() {
		if master.MissionCategory != protocol.MissionCategories_Beginner ||
			master.Id < 1 || master.Id > 42 || !emMissionIsActive(master, now) {
			continue
		}
		value := master
		masters[master.Id] = &value
	}
	if len(masters) == 0 {
		return nil, nil, nil
	}

	var profile struct {
		PlayerRank      int64    `gorm:"column:player_rank"`
		Nameplate       *int64   `gorm:"column:nameplate_master_id"`
		Trophy1         *int64   `gorm:"column:trophy_master_id"`
		Trophy2         *int64   `gorm:"column:trophy_master_id_2"`
		Trophy3         *int64   `gorm:"column:trophy_master_id_3"`
		Comment         string   `gorm:"column:comment"`
		PlayerRateExact *float64 `gorm:"column:player_rate_exact"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT player_rank, nameplate_master_id, trophy_master_id,
		        trophy_master_id_2, trophy_master_id_3,
		        COALESCE(comment, '') AS comment, player_rate_exact
		 FROM user_profiles
		 WHERE user_id = ?`,
		accountID,
	).Scan(&profile).Error; err != nil {
		return nil, nil, err
	}
	positive := func(value *int64) bool { return value != nil && *value > 0 }
	nameplateOrTrophy := int64(0)
	if positive(profile.Nameplate) || positive(profile.Trophy1) ||
		positive(profile.Trophy2) || positive(profile.Trophy3) {
		nameplateOrTrophy = 1
	}
	commentSet := int64(0)
	if strings.TrimSpace(profile.Comment) != "" {
		commentSet = 1
	}
	playerRate := int64(0)
	if profile.PlayerRateExact != nil && *profile.PlayerRateExact > 0 {
		playerRate = int64(*profile.PlayerRateExact)
	}
	metricOrder := []int64{7, 13, 19, 25, 31, 37, 27, 28, 29}
	metricValues := map[int64]int64{
		7:  profile.PlayerRank,
		13: profile.PlayerRank,
		19: profile.PlayerRank,
		25: profile.PlayerRank,
		31: profile.PlayerRank,
		37: profile.PlayerRank,
		27: nameplateOrTrophy,
		28: commentSet,
		29: playerRate,
	}

	em := NewEventsMissionsService(s.c)
	touched := make(map[int64]bool, len(masters))
	pendingCleared := make(map[int64]int64)
	apply := func(masterID, value int64, replaceValue bool) error {
		master, ok := masters[masterID]
		if !ok {
			return nil
		}
		before, err := loadProfileMissionRow(ctx, tx, accountID, master, now)
		if err != nil {
			return err
		}
		if err := em.emUpsertMissionProgress(
			ctx, tx, accountID, masterID, value, true, replaceValue, nowMs,
		); err != nil {
			return err
		}
		after, err := loadProfileMissionRow(ctx, tx, accountID, master, now)
		if err != nil {
			return err
		}
		if after == nil {
			return nil
		}
		touched[masterID] = true
		if !missionRowIsCleared(before) && missionRowIsCleared(after) && after.ClaimedAt == nil {
			pendingCleared[masterID] = after.CurrentStageMasterID
		}
		return nil
	}

	for _, masterID := range metricOrder {
		if err := apply(masterID, metricValues[masterID], false); err != nil {
			return nil, nil, err
		}
	}

	rows, err := em.loadMissionRows(ctx, tx, accountID, false)
	if err != nil {
		return nil, nil, err
	}
	completed := make(map[int64]bool)
	for _, row := range rows {
		if row.PeriodKey != "permanent" || row.MissionMasterID < 1 || row.MissionMasterID > 42 {
			continue
		}
		if row.ClaimedAt != nil {
			completed[row.MissionMasterID] = true
			continue
		}
		master, ok := masters[row.MissionMasterID]
		if !ok {
			continue
		}
		stages := emSortedStages(master)
		stageIndex := emFindStageIndex(stages, row.CurrentStageMasterID)
		if row.Status >= emStatusCleared && stageIndex >= 0 &&
			stages[stageIndex].StageGoalValue > 0 &&
			row.Progress >= stages[stageIndex].StageGoalValue {
			completed[row.MissionMasterID] = true
		}
	}

	for _, aggregateID := range []int64{6, 12, 18, 24, 30, 36, 42} {
		if _, ok := masters[aggregateID]; !ok {
			continue
		}
		count := int64(0)
		for completedID := range completed {
			if aggregateID == 42 {
				if completedID >= 1 && completedID <= 41 {
					count++
				}
			} else if completedID >= aggregateID-5 && completedID < aggregateID {
				count++
			}
		}
		if err := apply(aggregateID, count, true); err != nil {
			return nil, nil, err
		}
		master := masters[aggregateID]
		row, err := loadProfileMissionRow(ctx, tx, accountID, master, now)
		if err != nil {
			return nil, nil, err
		}
		if row != nil && row.Status >= emStatusCleared {
			completed[aggregateID] = true
		} else {
			delete(completed, aggregateID)
		}
	}

	updates, effects, err := em.emCollectTouchedMissions(ctx, tx, accountID, touched, pendingCleared, now)
	if err != nil {
		return nil, nil, err
	}
	for i := range updates {
		updates[i].Key = 48
	}
	return updates, effects, nil
}

// IsAllowedTutorialStatus reports whether status matches a TutorialStatus value accepted by the server.
func (s *AccountService) IsAllowedTutorialStatus(status protocol.TutorialStatus) bool {
	switch status {
	case protocol.TutorialStatus_Start,
		protocol.TutorialStatus_TutorialDownLoad,
		protocol.TutorialStatus_MainScenario,
		protocol.TutorialStatus_TheaterMovie,
		protocol.TutorialStatus_Home,
		protocol.TutorialStatus_InGame,
		protocol.TutorialStatus_MiniTalk,
		protocol.TutorialStatus_Finish:
		return true
	default:
		return false
	}
}

// ValidateHomeDisplayPreference mirrors HomeDisplayPreferenceService input validation.
func (s *AccountService) ValidateHomeDisplayPreference(p protocol.UpdateHomeDisplayPreferencePayload) bool {
	if p.HomeCharacterDisplayType != protocol.HomeCharacterDisplayTypes_CharacterModel &&
		p.HomeCharacterDisplayType != protocol.HomeCharacterDisplayTypes_Illust {
		return false
	}
	positive := func(v *int64) bool {
		return v == nil || *v > 0
	}
	if !positive(p.HomeCharacterBaseMasterId) ||
		!positive(p.MemberCharacterBaseMasterId) ||
		!positive(p.StoryCharacterBaseMasterId) ||
		!positive(p.ShopCharacterBaseMasterId) ||
		!positive(p.LoginBonusCharacterBaseMasterId) ||
		!positive(p.HomeCostumeMasterId) ||
		!positive(p.MemberCostumeMasterId) ||
		!positive(p.StoryCostumeMasterId) ||
		!positive(p.ShopCostumeMasterId) ||
		!positive(p.LoginBonusSpineCostumeMasterId) {
		return false
	}
	if p.IllustCharacterMasterId < 0 ||
		(p.HomeCharacterDisplayType == protocol.HomeCharacterDisplayTypes_Illust && p.IllustCharacterMasterId <= 0) {
		return false
	}
	return true
}

// ValidateEditProfile mirrors ProfileEditService input validation before character ownership checks.
func (s *AccountService) ValidateEditProfile(p protocol.EditUserProfilePayload) bool {
	if strings.TrimSpace(p.Name) == "" {
		return false
	}
	if p.MainUCharacterId <= 0 && p.MainCharacterMasterId <= 0 {
		return false
	}
	return p.HomeSkinMasterId >= 0
}

// UpdateBirthDate persists the user's birth date and returns the updated UserPreference.
func (s *AccountService) UpdateBirthDate(ctx context.Context, accountID int64, birthDate time.Time) (*protocol.UserPreference, error) {
	if birthDate.IsZero() || birthDate.Year() < 1900 || birthDate.After(s.c.Clock.NowUTC()) {
		return nil, ErrInvalidBirthDate
	}
	utc := birthDate.UTC()
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	ms := utc.UnixMilli()
	month := int32(utc.Month())
	day := int32(utc.Day())

	var multiPartyID int64
	var prefObjID int64
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.Model(&model.UserProfile{}).Where("user_id = ?", accountID).Updates(map[string]any{
			"birth_date":     ms,
			"birthday_month": month,
			"birthday_day":   day,
			"updated_at":     nowMs,
		}).Error; err != nil {
			return err
		}

		var row struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
			MultiPartyID     int64 `gorm:"column:multi_party_id"`
		}
		if err := tx.Raw(
			`UPDATE user_preferences SET updated_at = ? WHERE user_id = ? RETURNING protocol_object_id, multi_party_id`,
			nowMs, accountID,
		).Scan(&row).Error; err != nil {
			return err
		}
		prefObjID = row.ProtocolObjectID
		if prefObjID == 0 {
			prefObjID = 1
		}
		multiPartyID = row.MultiPartyID
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &protocol.UserPreference{
		Id:           prefObjID,
		MultiPartyId: multiPartyID,
		BirthDate:    &utc,
	}, nil
}

// GetOrCreateConfirmationCode returns a valid timed confirmation code, creating one if missing or expired.
func (s *AccountService) GetOrCreateConfirmationCode(ctx context.Context, accountID int64) (*protocol.TimedConfirmationCode, error) {
	now := s.c.Clock.NowUTC()
	nowMs := now.UnixMilli()
	var existing struct {
		ProtectedCode []byte `gorm:"column:protected_code"`
		ExpiresAt     int64  `gorm:"column:expires_at"`
	}
	err := s.c.DB.WithContext(ctx).Raw(
		`SELECT protected_code, expires_at FROM account_confirmation_codes WHERE account_id = ?`,
		accountID,
	).Scan(&existing).Error
	if err == nil && existing.ExpiresAt > nowMs && len(existing.ProtectedCode) > 0 {
		rem := int32((existing.ExpiresAt - nowMs) / 1000)
		return &protocol.TimedConfirmationCode{
			ConfirmationCode: string(existing.ProtectedCode),
			RemainingSeconds: rem,
		}, nil
	}

	code := randomDigits(8)
	expiresAt := now.Add(confirmationCodeTTL).UnixMilli()
	codeHash := sha256.Sum256([]byte(code))
	if err := s.c.DB.WithContext(ctx).Exec(
		`INSERT INTO account_confirmation_codes (account_id, protected_code, code_hash, issued_at, expires_at, updated_at, revision)
		 VALUES (?, ?, ?, ?, ?, ?, 1)
		 ON CONFLICT (account_id) DO UPDATE
		 SET protected_code = EXCLUDED.protected_code,
		     code_hash = EXCLUDED.code_hash,
		     issued_at = EXCLUDED.issued_at,
		     expires_at = EXCLUDED.expires_at,
		     updated_at = EXCLUDED.updated_at,
		     revision = account_confirmation_codes.revision + 1`,
		accountID, []byte(code), codeHash[:], nowMs, expiresAt, nowMs,
	).Error; err != nil {
		return nil, err
	}

	return &protocol.TimedConfirmationCode{
		ConfirmationCode: code,
		RemainingSeconds: int32(confirmationCodeTTL.Seconds()),
	}, nil
}

// ConnectAccount links an external authentication provider token to the account.
func (s *AccountService) ConnectAccount(ctx context.Context, accountID int64, provider protocol.AuthenticationProviders, token string) (bool, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return false, nil
	}
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	identifier := fmt.Sprintf("provider:%d:%s", provider, token)
	cred := model.AuthCredential{
		AccountID:      accountID,
		CredentialType: credentialTypeProvider,
		Identifier:     identifier,
		SecretHash:     auth.HashToken(token),
		CreatedAt:      nowMs,
		UpdatedAt:      nowMs,
	}
	if err := s.c.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&cred).Error; err != nil {
		return false, err
	}
	return true, nil
}

// DisconnectAccount removes linked credentials for the given provider.
func (s *AccountService) DisconnectAccount(ctx context.Context, accountID int64, provider protocol.AuthenticationProviders) (bool, error) {
	prefix := fmt.Sprintf("provider:%d:%%", provider)
	res := s.c.DB.WithContext(ctx).
		Where("account_id = ? AND credential_type = ? AND identifier LIKE ?", accountID, credentialTypeProvider, prefix).
		Delete(&model.AuthCredential{})
	return res.Error == nil, res.Error
}

// DeleteAccount marks the account deleted and revokes all active sessions.
func (s *AccountService) DeleteAccount(ctx context.Context, accountID int64) error {
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	return s.c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.Model(&model.AuthAccount{}).Where("id = ?", accountID).Updates(map[string]any{
			"status":     AccountStatusDeleted,
			"updated_at": nowMs,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&model.AuthSession{}).
			Where("account_id = ? AND revoked_at IS NULL", accountID).
			Update("revoked_at", nowMs).Error
	})
}

// CreateTransitionToken creates a signed/random transition token for precedence or rooot handoff.
func (s *AccountService) CreateTransitionToken(accountID int64, purpose string) string {
	raw := fmt.Sprintf("%s:%d:%s", purpose, accountID, newHexToken(16))
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// TakeOverWithAccountConnect resolves an account linked to provider+token and issues a fresh login token.
func (s *AccountService) TakeOverWithAccountConnect(ctx context.Context, provider protocol.AuthenticationProviders, token string) (*protocol.TakeOverAccountResult, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return FailedTakeOverAccount(), nil
	}
	identifier := fmt.Sprintf("provider:%d:%s", provider, token)
	var cred model.AuthCredential
	if err := s.c.DB.WithContext(ctx).
		Where("credential_type = ? AND identifier = ?", credentialTypeProvider, identifier).
		First(&cred).Error; err != nil {
		return FailedTakeOverAccount(), nil
	}
	return s.issueTakeOverResult(ctx, cred.AccountID)
}

// RegisterTakeOverPassword stores a PBKDF2-hashed takeover password and returns a linkage code.
func (s *AccountService) RegisterTakeOverPassword(ctx context.Context, accountID int64, password string) (*protocol.TakeOverCodeResult, error) {
	password = strings.TrimSpace(password)
	if len(password) < 4 {
		return &protocol.TakeOverCodeResult{IsSuccess: false, LinkageCode: ""}, nil
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	hash, err := pbkdf2.Key(sha256.New, password, salt, takeoverPBKDF2Iters, 32)
	if err != nil {
		return nil, err
	}

	linkageCode := randomDigits(12)
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	if err := s.c.DB.WithContext(ctx).Exec(
		`INSERT INTO account_takeover_credentials (account_id, linkage_code, password_hash, password_salt, password_iterations, created_at, updated_at, revision)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 1)
		 ON CONFLICT (account_id) DO UPDATE
		 SET linkage_code = EXCLUDED.linkage_code,
		     password_hash = EXCLUDED.password_hash,
		     password_salt = EXCLUDED.password_salt,
		     password_iterations = EXCLUDED.password_iterations,
		     updated_at = EXCLUDED.updated_at,
		     revision = account_takeover_credentials.revision + 1`,
		accountID, linkageCode, hash, salt, takeoverPBKDF2Iters, nowMs, nowMs,
	).Error; err != nil {
		return nil, err
	}
	return &protocol.TakeOverCodeResult{
		IsSuccess:   true,
		LinkageCode: linkageCode,
	}, nil
}

// GetTakeOverAccount verifies a linkage code and password and returns a fresh login token.
func (s *AccountService) GetTakeOverAccount(ctx context.Context, linkageCode, password string) (*protocol.TakeOverAccountResult, error) {
	linkageCode = strings.TrimSpace(linkageCode)
	password = strings.TrimSpace(password)
	if linkageCode == "" || password == "" {
		return FailedTakeOverAccount(), nil
	}
	var row struct {
		AccountID          int64  `gorm:"column:account_id"`
		PasswordHash       []byte `gorm:"column:password_hash"`
		PasswordSalt       []byte `gorm:"column:password_salt"`
		PasswordIterations int    `gorm:"column:password_iterations"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT account_id, password_hash, password_salt, password_iterations FROM account_takeover_credentials WHERE linkage_code = ?`,
		linkageCode,
	).Scan(&row).Error; err != nil || row.AccountID == 0 {
		return FailedTakeOverAccount(), nil
	}
	derived, err := pbkdf2.Key(sha256.New, password, row.PasswordSalt, row.PasswordIterations, len(row.PasswordHash))
	if err != nil || subtle.ConstantTimeCompare(derived, row.PasswordHash) != 1 {
		return FailedTakeOverAccount(), nil
	}
	return s.issueTakeOverResult(ctx, row.AccountID)
}

func (s *AccountService) issueTakeOverResult(ctx context.Context, accountID int64) (*protocol.TakeOverAccountResult, error) {
	var acc model.AuthAccount
	if err := s.c.DB.WithContext(ctx).First(&acc, accountID).Error; err != nil || acc.Status != AccountStatusNormal {
		return FailedTakeOverAccount(), nil
	}
	var profile model.UserProfile
	if err := s.c.DB.WithContext(ctx).First(&profile, "user_id = ?", accountID).Error; err != nil {
		return FailedTakeOverAccount(), nil
	}

	loginToken := newPrefixedToken("login", 32)
	nowMs := s.c.Clock.NowUTC().UnixMilli()
	cred := model.AuthCredential{
		AccountID:      accountID,
		CredentialType: credentialTypeLoginToken,
		Identifier:     loginToken,
		SecretHash:     auth.HashToken(loginToken),
		CreatedAt:      nowMs,
		UpdatedAt:      nowMs,
	}
	if err := s.c.DB.WithContext(ctx).Create(&cred).Error; err != nil {
		return nil, err
	}

	return &protocol.TakeOverAccountResult{
		IsSuccess:  true,
		UserId:     fmt.Sprintf("%d", acc.PublicUserID),
		Name:       profile.DisplayName,
		Rank:       profile.PlayerRank,
		LoginToken: loginToken,
	}, nil
}

// FailedTakeOverAccount returns the canonical failed TakeOverAccountResult.
func FailedTakeOverAccount() *protocol.TakeOverAccountResult {
	return &protocol.TakeOverAccountResult{
		IsSuccess:  false,
		UserId:     "",
		Name:       "",
		Rank:       0,
		LoginToken: "",
	}
}

func (s *AccountService) createSessionTx(tx *gorm.DB, accountID int64, info apiwire.ClientInfo, now time.Time) (string, error) {
	nowMs := now.UnixMilli()
	accessToken := newPrefixedToken("sess", 32)
	sessID := newHexToken(16)
	var clientVersion *string
	if info.ClientVersion != "" {
		cv := info.ClientVersion
		clientVersion = &cv
	}
	// V0051 enforces a single active (revoked_at IS NULL) session per account.
	if err := tx.Model(&model.AuthSession{}).
		Where("account_id = ? AND revoked_at IS NULL", accountID).
		Update("revoked_at", nowMs).Error; err != nil {
		return "", fmt.Errorf("revoke existing auth_sessions: %w", err)
	}
	sess := model.AuthSession{
		ID:              sessID,
		AccountID:       accountID,
		AccessTokenHash: auth.HashToken(accessToken),
		IssuedAt:        nowMs,
		ExpiresAt:       now.Add(sessionTTL).UnixMilli(),
		ClientVersion:   clientVersion,
	}
	if err := tx.Create(&sess).Error; err != nil {
		return "", fmt.Errorf("create auth_session: %w", err)
	}
	return accessToken, nil
}

// ToProtocolUser converts a DB UserProfile and AssetWallets into protocol.User.
func ToProtocolUser(p *model.UserProfile, wallets []model.AssetWallet) *protocol.User {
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
	circleID := ""
	if p.CircleID != nil {
		circleID = fmt.Sprintf("%d", *p.CircleID)
	}
	var circleRestrictEnd time.Time
	if p.CircleUsageRestrictionsEndAt != nil {
		circleRestrictEnd = accountJSTWireTime(*p.CircleUsageRestrictionsEndAt)
	}
	var splashAt time.Time
	if p.SplashLastDisplayedAt != nil {
		splashAt = accountJSTWireTime(*p.SplashLastDisplayedAt)
	}
	return &protocol.User{
		Id:                             p.UserID,
		PlayerRank:                     p.PlayerRank,
		CurrentRankPoint:               int32(p.CurrentRankPoint),
		CurrentStamina:                 p.CurrentStamina,
		MaxStaminaRestoredAt:           accountJSTWireTime(p.MaxStaminaRestoredAt),
		PaidJewel:                      paidJewel,
		FreeJewel:                      freeJewel,
		Coin:                           coin,
		PlayerRankLimit:                p.PlayerRankLimit,
		StaminaRecoverTimesWithJewel:   p.StaminaRecoverTimesWithJewel,
		CircleUsageRestrictionsEndTime: circleRestrictEnd,
		CircleId:                       circleID,
		GameStartAt:                    accountJSTWireTime(p.GameStartAt),
		HashUserId:                     p.HashUserID,
		BanLevel:                       protocol.BanLevels(p.BanLevel),
		TutorialStatus:                 protocol.TutorialStatus(p.TutorialStatus),
		MonthlyPayment:                 int32(p.MonthlyPayment),
		SplashLastDisplayedAt:          splashAt,
		IsCapedPlayerRank:              p.IsCapedPlayerRank,
		RequireCapedPlayerRankAnnounce: p.RequireCapedPlayerRankAnnounce,
	}
}

func accountJSTWireTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	jst := time.UnixMilli(ms).In(core.JST)
	return time.Date(
		jst.Year(), jst.Month(), jst.Day(),
		jst.Hour(), jst.Minute(), jst.Second(), jst.Nanosecond(),
		time.UTC,
	)
}

func encodeProtocolUser(enc *msgpack.Encoder, value reflect.Value) error {
	user := value.Interface().(protocol.User)
	if err := enc.EncodeArrayLen(20); err != nil {
		return err
	}
	if err := enc.EncodeInt64(user.Id); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.PlayerRank); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.CurrentRankPoint); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.CurrentStamina); err != nil {
		return err
	}
	if err := enc.EncodeTime(user.MaxStaminaRestoredAt.UTC()); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.PaidJewel); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.FreeJewel); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.Coin); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.PlayerRankLimit); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.StaminaRecoverTimesWithJewel); err != nil {
		return err
	}
	if err := enc.EncodeTime(user.CircleUsageRestrictionsEndTime.UTC()); err != nil {
		return err
	}
	if user.CircleId == "" {
		if err := enc.EncodeNil(); err != nil {
			return err
		}
	} else if err := enc.EncodeString(user.CircleId); err != nil {
		return err
	}
	if err := enc.EncodeTime(user.GameStartAt.UTC()); err != nil {
		return err
	}
	if err := enc.EncodeString(user.HashUserId); err != nil {
		return err
	}
	if err := enc.EncodeInt32(int32(user.BanLevel)); err != nil {
		return err
	}
	if err := enc.EncodeInt32(int32(user.TutorialStatus)); err != nil {
		return err
	}
	if err := enc.EncodeInt32(user.MonthlyPayment); err != nil {
		return err
	}
	if err := enc.EncodeTime(user.SplashLastDisplayedAt.UTC()); err != nil {
		return err
	}
	if err := enc.EncodeBool(user.IsCapedPlayerRank); err != nil {
		return err
	}
	return enc.EncodeBool(user.RequireCapedPlayerRankAnnounce)
}

func newPrefixedToken(prefix string, nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return prefix + "_" + base64.RawURLEncoding.EncodeToString(b)
}

func newHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newUUIDv4() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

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
