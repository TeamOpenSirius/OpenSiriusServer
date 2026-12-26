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
	return ToProtocolUser(&profile, wallets), nil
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
