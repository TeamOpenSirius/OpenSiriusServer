package account

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Registration and Authentication ///////////////////

// Register creates a new account, login token credential, initial user state rows, and an active session.
func (s *Service) Register(ctx context.Context, payload protocol.RegisterPayload, info apiwire.ClientInfo) (string, error) {
	name := strings.TrimSpace(payload.Name)
	if name == "" {
		name = "Player"
	}

	now := s.Now()
	nowMs := now.UnixMilli()
	loginToken := newPrefixedToken("login", 32)
	userKey := newHexToken(16)
	accountUUID := newUUIDv4()

	err := dbpkg.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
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
func (s *Service) Authenticate(ctx context.Context, payload protocol.AuthenticatePayload, info apiwire.ClientInfo) (string, protocol.BanLevels, error) {
	token := strings.TrimSpace(payload.LoginToken)
	if token == "" || len(token) > 8192 {
		return "", protocol.BanLevels_Normal, nil
	}
	if strings.TrimSpace(payload.ApplicationVersion) != "" {
		info.ClientVersion = strings.TrimSpace(payload.ApplicationVersion)
	}

	var (
		accountID    int64
		metadataJSON *string
	)
	gt := s.Config.Auth.GameTicket
	prefix := strings.TrimSpace(gt.Prefix)
	if prefix == "" {
		prefix = "snet:gt:"
	}
	if gt.Enabled && strings.HasPrefix(token, prefix) {
		ticket, ok := s.verifyGameTicket(strings.TrimPrefix(token, prefix))
		if !ok {
			return "", protocol.BanLevels_Normal, nil
		}
		accountID = ticket.AccountID
		metaBytes, err := json.Marshal(map[string]any{
			"NetIdentity": map[string]any{
				"NetId":          ticket.NetUserID,
				"OwnershipEpoch": ticket.OwnershipEpoch,
				"Admin":          ticket.IsAdmin,
			},
		})
		if err == nil {
			ms := string(metaBytes)
			metadataJSON = &ms
		}
	} else {
		var cred model.AuthCredential
		err := s.DB.WithContext(ctx).
			Where("credential_type = ? AND identifier = ?", credentialTypeLoginToken, token).
			First(&cred).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", protocol.BanLevels_Normal, nil
			}
			return "", protocol.BanLevels_Normal, err
		}
		accountID = cred.AccountID
	}

	var acc model.AuthAccount
	if err := s.DB.WithContext(ctx).First(&acc, accountID).Error; err != nil {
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
	now := s.Now()
	if err := dbpkg.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
		var sErr error
		accessToken, sErr = s.createSessionTx(tx, acc.ID, info, now, metadataJSON)
		return sErr
	}); err != nil {
		return "", protocol.BanLevels_Normal, err
	}
	return accessToken, protocol.BanLevels_Normal, nil
}

type gameTicketIdentity struct {
	AccountID      int64
	NetUserID      int64
	OwnershipEpoch int64
	IsAdmin        bool
}

// verifyGameTicket validates an HS256 JWT login ticket and returns its account and ownership identity.
func (s *Service) verifyGameTicket(rawJWT string) (gameTicketIdentity, bool) {
	gt := s.Config.Auth.GameTicket
	key := strings.TrimSpace(gt.SigningKey)
	if key == "" {
		return gameTicketIdentity{}, false
	}
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return gameTicketIdentity{}, false
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return gameTicketIdentity{}, false
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "HS256" {
		return gameTicketIdentity{}, false
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return gameTicketIdentity{}, false
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if subtle.ConstantTimeCompare(sigBytes, mac.Sum(nil)) != 1 {
		return gameTicketIdentity{}, false
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return gameTicketIdentity{}, false
	}
	var claims struct {
		Iss            string `json:"iss"`
		Aud            string `json:"aud"`
		Sub            string `json:"sub"`
		Exp            int64  `json:"exp"`
		Nbf            int64  `json:"nbf"`
		GameAccountID  string `json:"game_account_id"`
		OwnershipEpoch string `json:"ownership_epoch"`
		TicketType     string `json:"ticket_type"`
		NetAdmin       string `json:"net_admin"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return gameTicketIdentity{}, false
	}

	expectedIss := strings.TrimSpace(gt.Issuer)
	if expectedIss == "" {
		expectedIss = "SiriusNet"
	}
	expectedAud := strings.TrimSpace(gt.Audience)
	if expectedAud == "" {
		expectedAud = "Sirius.WDS"
	}
	if claims.Iss != expectedIss || claims.Aud != expectedAud {
		return gameTicketIdentity{}, false
	}
	if claims.TicketType != "" && claims.TicketType != "wds" {
		return gameTicketIdentity{}, false
	}
	nowUnix := s.Now().Unix()
	const leeway = int64(30)
	if claims.Exp > 0 && nowUnix > claims.Exp+leeway {
		return gameTicketIdentity{}, false
	}
	if claims.Nbf > 0 && nowUnix+leeway < claims.Nbf {
		return gameTicketIdentity{}, false
	}
	id, err := strconv.ParseInt(strings.TrimSpace(claims.GameAccountID), 10, 64)
	if err != nil || id <= 0 {
		return gameTicketIdentity{}, false
	}
	netID, _ := strconv.ParseInt(strings.TrimSpace(claims.Sub), 10, 64)
	epoch, _ := strconv.ParseInt(strings.TrimSpace(claims.OwnershipEpoch), 10, 64)
	return gameTicketIdentity{
		AccountID:      id,
		NetUserID:      netID,
		OwnershipEpoch: epoch,
		IsAdmin:        strings.EqualFold(strings.TrimSpace(claims.NetAdmin), "true"),
	}, true
}

// Login validates the bearer/session token, updates login timestamps, and returns LoginResult.
func (s *Service) Login(ctx context.Context, rawToken string) (*protocol.LoginResult, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, nil
	}
	nowMs := s.NowMs()
	var sess model.AuthSession
	err := s.DB.WithContext(ctx).
		Where("access_token_hash = ? AND revoked_at IS NULL AND expires_at > ?", auth.HashToken(rawToken), nowMs).
		First(&sess).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}

	_ = s.DB.WithContext(ctx).Model(&model.AuthAccount{}).
		Where("id = ?", sess.AccountID).
		Update("last_login_at", nowMs).Error
	_ = s.DB.WithContext(ctx).Model(&model.AuthSession{}).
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

/////////////////// Birth Date and Confirmation Codes ///////////////////

// UpdateBirthDate persists the user's birth date and returns the updated UserPreference.
func (s *Service) UpdateBirthDate(ctx context.Context, accountID int64, birthDate time.Time) (*protocol.UserPreference, error) {
	if birthDate.IsZero() || birthDate.Year() < 1900 || birthDate.After(s.Now()) {
		return nil, ErrInvalidBirthDate
	}
	utc := birthDate.UTC()
	nowMs := s.NowMs()
	ms := utc.UnixMilli()
	month := int32(utc.Month())
	day := int32(utc.Day())

	var multiPartyID int64
	var prefObjID int64
	err := dbpkg.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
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
func (s *Service) GetOrCreateConfirmationCode(ctx context.Context, accountID int64) (*protocol.TimedConfirmationCode, error) {
	now := s.Now()
	nowMs := now.UnixMilli()
	var existing struct {
		ProtectedCode []byte `gorm:"column:protected_code"`
		ExpiresAt     int64  `gorm:"column:expires_at"`
	}
	err := s.DB.WithContext(ctx).Raw(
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
	if err := s.DB.WithContext(ctx).Exec(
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

/////////////////// Account Linking and Deletion ///////////////////

// ConnectAccount links an external authentication provider token to the account.
func (s *Service) ConnectAccount(ctx context.Context, accountID int64, provider protocol.AuthenticationProviders, token string) (bool, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return false, nil
	}
	nowMs := s.NowMs()
	identifier := fmt.Sprintf("provider:%d:%s", provider, token)
	cred := model.AuthCredential{
		AccountID:      accountID,
		CredentialType: credentialTypeProvider,
		Identifier:     identifier,
		SecretHash:     auth.HashToken(token),
		CreatedAt:      nowMs,
		UpdatedAt:      nowMs,
	}
	if err := s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&cred).Error; err != nil {
		return false, err
	}
	return true, nil
}

// DisconnectAccount removes linked credentials for the given provider.
func (s *Service) DisconnectAccount(ctx context.Context, accountID int64, provider protocol.AuthenticationProviders) (bool, error) {
	prefix := fmt.Sprintf("provider:%d:%%", provider)
	res := s.DB.WithContext(ctx).
		Where("account_id = ? AND credential_type = ? AND identifier LIKE ?", accountID, credentialTypeProvider, prefix).
		Delete(&model.AuthCredential{})
	return res.Error == nil, res.Error
}

// DeleteAccount marks the account deleted and revokes all active sessions.
func (s *Service) DeleteAccount(ctx context.Context, accountID int64) error {
	nowMs := s.NowMs()
	return dbpkg.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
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

/////////////////// Account Takeover ///////////////////

// CreateTransitionToken creates a signed/random transition token for precedence or rooot handoff.
func (s *Service) CreateTransitionToken(accountID int64, purpose string) string {
	raw := fmt.Sprintf("%s:%d:%s", purpose, accountID, newHexToken(16))
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// TakeOverWithAccountConnect resolves an account linked to provider+token and issues a fresh login token.
func (s *Service) TakeOverWithAccountConnect(ctx context.Context, provider protocol.AuthenticationProviders, token string) (*protocol.TakeOverAccountResult, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return FailedTakeOverAccount(), nil
	}
	identifier := fmt.Sprintf("provider:%d:%s", provider, token)
	var cred model.AuthCredential
	if err := s.DB.WithContext(ctx).
		Where("credential_type = ? AND identifier = ?", credentialTypeProvider, identifier).
		First(&cred).Error; err != nil {
		return FailedTakeOverAccount(), nil
	}
	return s.issueTakeOverResult(ctx, cred.AccountID)
}

// RegisterTakeOverPassword stores a PBKDF2-hashed takeover password and returns a linkage code.
func (s *Service) RegisterTakeOverPassword(ctx context.Context, accountID int64, password string) (*protocol.TakeOverCodeResult, error) {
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
	nowMs := s.NowMs()
	if err := s.DB.WithContext(ctx).Exec(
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
func (s *Service) GetTakeOverAccount(ctx context.Context, linkageCode, password string) (*protocol.TakeOverAccountResult, error) {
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
	if err := s.DB.WithContext(ctx).Raw(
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

// issueTakeOverResult issues a fresh login token for a normal, initialized account.
func (s *Service) issueTakeOverResult(ctx context.Context, accountID int64) (*protocol.TakeOverAccountResult, error) {
	var acc model.AuthAccount
	if err := s.DB.WithContext(ctx).First(&acc, accountID).Error; err != nil || acc.Status != AccountStatusNormal {
		return FailedTakeOverAccount(), nil
	}
	var profile model.UserProfile
	if err := s.DB.WithContext(ctx).First(&profile, "user_id = ?", accountID).Error; err != nil {
		return FailedTakeOverAccount(), nil
	}

	loginToken := newPrefixedToken("login", 32)
	nowMs := s.NowMs()
	cred := model.AuthCredential{
		AccountID:      accountID,
		CredentialType: credentialTypeLoginToken,
		Identifier:     loginToken,
		SecretHash:     auth.HashToken(loginToken),
		CreatedAt:      nowMs,
		UpdatedAt:      nowMs,
	}
	if err := s.DB.WithContext(ctx).Create(&cred).Error; err != nil {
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

/////////////////// Session Persistence ///////////////////

// createSessionTx revokes prior sessions and creates a new active session inside tx.
func (s *Service) createSessionTx(tx *gorm.DB, accountID int64, info apiwire.ClientInfo, now time.Time, metadataJSON ...*string) (string, error) {
	nowMs := now.UnixMilli()
	accessToken := newPrefixedToken("sess", 32)
	sessID := newHexToken(16)
	var clientVersion *string
	if info.ClientVersion != "" {
		cv := info.ClientVersion
		clientVersion = &cv
	}
	var meta *string
	if len(metadataJSON) > 0 {
		meta = metadataJSON[0]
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
		MetadataJSON:    meta,
	}
	if err := tx.Create(&sess).Error; err != nil {
		return "", fmt.Errorf("create auth_session: %w", err)
	}
	return accessToken, nil
}
