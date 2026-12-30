package circle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Live Support Settlement ///////////////////

// SettleCircleLiveSupport applies live stamina to daily and company support points.
func (c *Service) SettleCircleLiveSupport(
	ctx context.Context,
	userID int64,
	liveCleared bool,
	staminaCost int32,
	nowMs int64,
) (int32, error) {
	if !liveCleared || staminaCost <= 0 || userID <= 0 {
		return 0, nil
	}
	var added int32
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		member, circle, err := c.findCircleMembership(ctx, tx, userID)
		if err != nil || member == nil || circle == nil {
			return err
		}
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", circle.ID).Take(&circleRecord{}).Error; err != nil {
			return err
		}
		before := int32(0)
		if member.LastActiveAt != nil && core.SameJSTDay(*member.LastActiveAt, nowMs) {
			before = member.Contribution
		}
		if before >= circleDailySupportPointLimit {
			return nil
		}
		added = min(staminaCost, circleDailySupportPointLimit-before)
		if added <= 0 {
			return nil
		}
		after := before + added
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("circle_id = ? AND user_id = ?", member.CircleID, userID).
			Updates(map[string]any{
				"contribution":   after,
				"last_active_at": nowMs,
				"updated_at":     nowMs,
				"revision":       gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		dayStart := jstDayStart(nowMs)
		var daily circleSupportDailyPointRecord
		dailyErr := tx.WithContext(ctx).
			Where("circle_id = ? AND user_id = ? AND day_started_at = ?",
				member.CircleID, userID, dayStart).
			Take(&daily).Error
		if errors.Is(dailyErr, gorm.ErrRecordNotFound) {
			if err := tx.WithContext(ctx).Create(&circleSupportDailyPointRecord{
				CircleID: member.CircleID, UserID: userID, DayStartedAt: dayStart, Points: after,
			}).Error; err != nil {
				return err
			}
		} else if dailyErr != nil {
			return dailyErr
		} else if err := tx.WithContext(ctx).Model(&circleSupportDailyPointRecord{}).
			Where("circle_id = ? AND user_id = ? AND day_started_at = ?",
				member.CircleID, userID, dayStart).
			Update("points", gorm.Expr("points + ?", added)).Error; err != nil {
			return err
		}
		company := protocol.Companies_None
		if member.SupportCompany >= int32(protocol.Companies_Sirius) &&
			member.SupportCompany <= int32(protocol.Companies_Denki) {
			company = protocol.Companies(member.SupportCompany)
		} else if circle.SupportCompany >= int32(protocol.Companies_Sirius) &&
			circle.SupportCompany <= int32(protocol.Companies_Denki) {
			company = protocol.Companies(circle.SupportCompany)
		} else if circle.CompanyMasterID != nil &&
			*circle.CompanyMasterID >= int64(protocol.Companies_Sirius) &&
			*circle.CompanyMasterID <= int64(protocol.Companies_Denki) {
			company = protocol.Companies(*circle.CompanyMasterID)
		}
		if company == protocol.Companies_None {
			return nil
		}
		if member.SupportCompany != int32(company) {
			if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
				Where("circle_id = ? AND user_id = ?", member.CircleID, userID).
				Updates(map[string]any{
					"support_company": int32(company),
					"updated_at":      nowMs,
					"revision":        gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
		}
		var state circleSupportCompanyStateRecord
		stateErr := tx.WithContext(ctx).
			Where("circle_id = ? AND company_master_id = ?", member.CircleID, int32(company)).
			Take(&state).Error
		var levelPtr, limitPtr *int32
		point := int64(0)
		if stateErr == nil {
			levelPtr = &state.Level
			limitPtr = &state.LevelLimit
			point = state.Experience
		} else if !errors.Is(stateErr, gorm.ErrRecordNotFound) {
			return stateErr
		}
		level, levelLimit, supportPoint, err := c.supportProgression(
			company, levelPtr, limitPtr, point, added,
		)
		if err != nil {
			return err
		}
		if errors.Is(stateErr, gorm.ErrRecordNotFound) {
			state = circleSupportCompanyStateRecord{
				CircleID:        member.CircleID,
				CompanyMasterID: int32(company),
			}
		}
		state.Level = level
		state.LevelLimit = levelLimit
		state.Experience = supportPoint
		state.UpdatedAt = nowMs
		return tx.WithContext(ctx).Save(&state).Error
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

/////////////////// Circle Theater Stamina ///////////////////

// ReceiveCircleTheaterStamina converts accumulated theater stamina into live
// stamina and sends the overflow to the player's inbox as stamina bottles.
func (c *Service) ReceiveCircleTheaterStamina(
	ctx context.Context,
	userID int64,
	requestID string,
) (*protocol.BooleanResult, []protocol.IDataObjectUnion, error) {
	const (
		maximumAccumulatedStamina = int64(300)
		staminaSystemLimit        = int32(3000)
		staminaBottleMasterID     = int64(110001)
		staminaBottleRecovery     = int32(30)
		theaterStaminaAssetReason = 11
		staminaRecoveryIntervalMs = int64(80 * 1000)
		theaterStaminaOperation   = "circle.receive-theater-stamina"
	)
	if userID <= 0 {
		return &protocol.BooleanResult{IsSuccess: false}, []protocol.IDataObjectUnion{}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	requestKey := ""
	if trimmed := strings.TrimSpace(requestID); trimmed != "" {
		requestKey = fmt.Sprintf("%d:%s", userID, trimmed)
	}
	operationID := ""
	if requestKey != "" {
		operationID = "circle-theater-stamina:" + requestKey
	} else {
		var randomBytes [16]byte
		if _, err := rand.Read(randomBytes[:]); err != nil {
			return nil, nil, err
		}
		operationID = "circle-theater-stamina:" + hex.EncodeToString(randomBytes[:])
	}

	var (
		result      = &protocol.BooleanResult{IsSuccess: false}
		updatedUser *protocol.User
		overflow    int32
		overflowID  int64
		replayed    bool
	)
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		if requestKey != "" {
			var replay struct {
				ResponseBlob []byte `gorm:"column:response_blob"`
			}
			if err := tx.WithContext(ctx).Raw(`
				SELECT response_blob
				FROM sys_idempotency_keys
				WHERE user_id = ? AND operation_type = ? AND request_key = ? AND status = 2
				LIMIT 1
			`, userID, theaterStaminaOperation, requestKey).Scan(&replay).Error; err != nil {
				return err
			}
			if len(replay.ResponseBlob) > 0 {
				if err := msgpack.Unmarshal(replay.ResponseBlob, result); err != nil {
					return err
				}
				replayed = true
				return nil
			}
		}
		var member circleMemberRecord
		err := tx.WithContext(ctx).Raw(`
			SELECT m.*
			FROM circle_members m
			JOIN circles c ON c.id = m.circle_id AND c.is_active
			WHERE m.user_id = ? AND m.is_active
			LIMIT 1
			FOR UPDATE
		`, userID).Scan(&member).Error
		if err != nil {
			return err
		}
		if member.CircleID <= 0 {
			return nil
		}
		if member.StaminaLastReceived <= 0 || member.StaminaLastReceived > nowMs {
			return fmt.Errorf("circle member stamina timestamp is invalid")
		}
		md := c.masterDatabase()
		if md == nil || md.CircleSupportCompanyLevelDetailMaster == nil ||
			md.CircleTheaterLevelMaster == nil || md.PlayerRankMaster == nil {
			return fmt.Errorf("circle theater stamina master is missing")
		}
		defaults := map[int32]int32{}
		for _, row := range md.CircleSupportCompanyLevelDetailMaster.All() {
			company := int32(row.Company)
			if row.Level <= 0 || company < int32(protocol.Companies_Sirius) ||
				company > int32(protocol.Companies_Denki) {
				continue
			}
			if current, exists := defaults[company]; !exists || row.Level < current {
				defaults[company] = row.Level
			}
		}
		for company := int32(protocol.Companies_Sirius); company <= int32(protocol.Companies_Denki); company++ {
			if _, exists := defaults[company]; !exists {
				return fmt.Errorf("circle support company level master is missing company=%d", company)
			}
		}
		var states []circleSupportCompanyStateRecord
		if err := tx.WithContext(ctx).
			Where("circle_id = ?", member.CircleID).
			Find(&states).Error; err != nil {
			return err
		}
		seenCompanies := map[int32]struct{}{}
		for _, state := range states {
			if state.CompanyMasterID < int32(protocol.Companies_Sirius) ||
				state.CompanyMasterID > int32(protocol.Companies_Denki) {
				return fmt.Errorf("circle support company state is invalid")
			}
			if _, exists := seenCompanies[state.CompanyMasterID]; exists {
				return fmt.Errorf("circle support company state is duplicated")
			}
			seenCompanies[state.CompanyMasterID] = struct{}{}
			defaults[state.CompanyMasterID] = state.Level
		}
		theaterLevel := int32(0)
		for _, level := range defaults {
			theaterLevel += level
		}
		var theaterMaster *protocol.CircleTheaterLevelMaster
		for _, row := range md.CircleTheaterLevelMaster.All() {
			if row.Level != theaterLevel {
				continue
			}
			if theaterMaster != nil {
				return fmt.Errorf("circle theater level master is duplicated level=%d", theaterLevel)
			}
			candidate := row
			theaterMaster = &candidate
		}
		if theaterMaster == nil || theaterMaster.StaminaBaseValue <= 0 {
			return fmt.Errorf("circle theater level master is invalid")
		}
		elapsed := nowMs - member.StaminaLastReceived
		if elapsed > math.MaxInt64/int64(theaterMaster.StaminaBaseValue) {
			return fmt.Errorf("circle theater stamina accumulation overflowed")
		}
		acquired := int64(theaterMaster.StaminaBaseValue) * elapsed / (24 * 60 * 60 * 1000)
		granted := int32(min(acquired, maximumAccumulatedStamina))
		if granted <= 0 {
			return nil
		}
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("circle_id = ? AND user_id = ?", member.CircleID, userID).
			Updates(map[string]any{
				"stamina_last_received_at": nowMs,
				"updated_at":               nowMs,
				"revision":                 gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		var profile model.UserProfile
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ?", userID).Take(&profile).Error; err != nil {
			return err
		}
		rank, found := md.PlayerRankMaster.Find(profile.PlayerRank)
		if !found || rank.MaxStamina <= 0 {
			return fmt.Errorf("player rank master has invalid max stamina rank=%d", profile.PlayerRank)
		}
		currentStamina, currentMaxRestoredAt := circleTheaterResolveStamina(
			rank.MaxStamina,
			profile.CurrentStamina,
			profile.MaxStaminaRestoredAt,
			nowMs,
			staminaRecoveryIntervalMs,
		)
		credited := min(granted, max(int32(0), staminaSystemLimit-currentStamina))
		overflow = granted - credited
		if credited > 0 {
			recoveredStamina := currentStamina + credited
			recoveredMaxRestoredAt := nowMs
			if recoveredStamina < rank.MaxStamina {
				recoveredMaxRestoredAt = currentMaxRestoredAt - int64(credited)*staminaRecoveryIntervalMs
			}
			if err := tx.WithContext(ctx).Model(&model.UserProfile{}).
				Where("user_id = ?", userID).
				Updates(map[string]any{
					"current_stamina":         recoveredStamina,
					"max_stamina_restored_at": recoveredMaxRestoredAt,
					"updated_at":              nowMs,
					"revision":                gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			var transactionID int64
			if err := tx.WithContext(ctx).Raw(`
				INSERT INTO asset_transactions (
					operation_id, user_id, reason_type, related_entity_type,
					related_entity_id, created_at, metadata_json
				) VALUES (?, ?, ?, 'CircleTheater', ?, ?, '{}'::jsonb)
				RETURNING id
			`, operationID, userID, theaterStaminaAssetReason,
				strconv.FormatInt(member.CircleID, 10), nowMs).Scan(&transactionID).Error; err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO asset_transaction_entries (
					transaction_id, resource_type, resource_master_id,
					quantity_delta, balance_after
				) VALUES (?, ?, 0, ?, ?)
			`, transactionID, int32(protocol.ThingTypes_Stamina), credited,
				recoveredStamina).Error; err != nil {
				return err
			}
		}
		if overflow > 0 {
			quantity := (overflow + staminaBottleRecovery - 1) / staminaBottleRecovery
			metadata, err := json.Marshal(map[string]any{
				"source":          "circle-theater-stamina-overflow",
				"circleId":        member.CircleID,
				"staminaOverflow": overflow,
			})
			if err != nil {
				return err
			}
			var messageID int64
			if err := tx.WithContext(ctx).Raw(`
				INSERT INTO mail_messages (
					message_type, title, body, sender_name, starts_at,
					created_at, metadata_json
				) VALUES (1, '', ?, 'circle', ?, ?, ?::jsonb)
				RETURNING id
			`, "剧团体力溢出转化为体力饮料。", nowMs, nowMs, string(metadata)).
				Scan(&messageID).Error; err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO mail_attachments (
					message_id, resource_type, resource_master_id,
					quantity, metadata_json
				) VALUES (?, ?, ?, ?, ?::jsonb)
			`, messageID, int32(protocol.ThingTypes_Item), staminaBottleMasterID,
				quantity, string(metadata)).Error; err != nil {
				return err
			}
			overflowID, err = dbpkg.NextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO mail_recipients (
					message_id, user_id, delivered_at, protocol_object_id
				) VALUES (?, ?, ?, ?)
			`, messageID, userID, nowMs, overflowID).Error; err != nil {
				return err
			}
		}
		updatedUser, err = c.readCircleTheaterStaminaUser(ctx, tx, userID, nowMs)
		if err != nil {
			return err
		}
		result.IsSuccess = true
		if requestKey != "" {
			responseBlob, err := msgpack.Marshal(result)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO sys_idempotency_keys (
					user_id, operation_type, request_key, status,
					response_blob, created_at, completed_at
				) VALUES (?, ?, ?, 2, ?, ?, ?)
			`, userID, theaterStaminaOperation, requestKey, responseBlob, nowMs, nowMs).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if replayed {
		user, err := c.readCircleTheaterStaminaUser(ctx, c.DB, userID, nowMs)
		if err != nil {
			return nil, nil, err
		}
		return result, []protocol.IDataObjectUnion{{Key: 0, Value: user}}, nil
	}
	if !result.IsSuccess {
		return result, []protocol.IDataObjectUnion{}, nil
	}
	updates := []protocol.IDataObjectUnion{{Key: 0, Value: updatedUser}}
	if overflow > 0 {
		updates = append(updates, protocol.IDataObjectUnion{Key: 41, Value: &protocol.Inbox{
			Id:             overflowID,
			ThingType:      protocol.ThingTypes_Item,
			ThingId:        staminaBottleMasterID,
			ThingQuantity:  (overflow + staminaBottleRecovery - 1) / staminaBottleRecovery,
			Title:          "",
			Description:    "剧团体力溢出转化为体力饮料。",
			SentAt:         core.JSTWireTimeFromMs(nowMs),
			ReceiveLimitAt: time.Time{},
		}})
	}
	return result, updates, nil
}

// circleTheaterResolveStamina circleTheaterResolveStamina implements the circle theater resolve stamina helper.
func circleTheaterResolveStamina(
	maximum, storedCurrent int32,
	storedMaxRestoredAt, nowMs, recoveryIntervalMs int64,
) (int32, int64) {
	if storedCurrent >= maximum {
		return storedCurrent, nowMs
	}
	if storedMaxRestoredAt <= nowMs {
		return maximum, nowMs
	}
	remaining := storedMaxRestoredAt - nowMs
	missing := int32((remaining + recoveryIntervalMs - 1) / recoveryIntervalMs)
	current := maximum - missing
	if current < 0 {
		current = 0
	}
	if current > maximum {
		current = maximum
	}
	return current, storedMaxRestoredAt
}

// readCircleTheaterStaminaUser reads circle theater stamina user.
func (c *Service) readCircleTheaterStaminaUser(
	ctx context.Context,
	db *gorm.DB,
	userID, nowMs int64,
) (*protocol.User, error) {
	var row struct {
		PublicUserID                   int64  `gorm:"column:public_user_id"`
		PlayerRank                     int32  `gorm:"column:player_rank"`
		CurrentRankPoint               int64  `gorm:"column:current_rank_point"`
		CurrentStamina                 int32  `gorm:"column:current_stamina"`
		MaxStaminaRestoredAt           int64  `gorm:"column:max_stamina_restored_at"`
		PlayerRankLimit                int32  `gorm:"column:player_rank_limit"`
		StaminaRecoverTimesWithJewel   int32  `gorm:"column:stamina_recover_times_with_jewel"`
		CircleUsageRestrictionsEndAt   *int64 `gorm:"column:circle_usage_restrictions_end_at"`
		CircleID                       *int64 `gorm:"column:circle_id"`
		GameStartAt                    int64  `gorm:"column:game_start_at"`
		HashUserID                     string `gorm:"column:hash_user_id"`
		BanLevel                       int32  `gorm:"column:ban_level"`
		TutorialStatus                 int32  `gorm:"column:tutorial_status"`
		MonthlyPayment                 int64  `gorm:"column:monthly_payment"`
		SplashLastDisplayedAt          *int64 `gorm:"column:splash_last_displayed_at"`
		IsCapedPlayerRank              bool   `gorm:"column:is_caped_player_rank"`
		RequireCapedPlayerRankAnnounce bool   `gorm:"column:require_caped_player_rank_announce"`
	}
	if err := db.WithContext(ctx).Raw(`
		SELECT a.public_user_id, p.player_rank, p.current_rank_point,
		       p.current_stamina, p.max_stamina_restored_at, p.player_rank_limit,
		       p.stamina_recover_times_with_jewel,
		       p.circle_usage_restrictions_end_at, p.circle_id, p.game_start_at,
		       p.hash_user_id, p.ban_level, p.tutorial_status, p.monthly_payment,
		       p.splash_last_displayed_at, p.is_caped_player_rank,
		       p.require_caped_player_rank_announce
		FROM user_profiles p
		JOIN auth_accounts a ON a.id = p.user_id
		WHERE p.user_id = ?
	`, userID).Scan(&row).Error; err != nil {
		return nil, err
	}
	if row.PublicUserID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	currentStamina := row.CurrentStamina
	maxRestoredAt := row.MaxStaminaRestoredAt
	if md := c.masterDatabase(); md != nil && md.PlayerRankMaster != nil {
		if rank, found := md.PlayerRankMaster.Find(row.PlayerRank); found && rank.MaxStamina > 0 {
			currentStamina, maxRestoredAt = circleTheaterResolveStamina(
				rank.MaxStamina, row.CurrentStamina, row.MaxStaminaRestoredAt, nowMs, 80*1000,
			)
		}
	}
	circleID := ""
	if row.CircleID != nil {
		circleID = strconv.FormatInt(*row.CircleID, 10)
	}
	return &protocol.User{
		Id:                             row.PublicUserID,
		PlayerRank:                     row.PlayerRank,
		CurrentRankPoint:               int32(row.CurrentRankPoint),
		CurrentStamina:                 currentStamina,
		MaxStaminaRestoredAt:           core.JSTWireTimeFromMs(maxRestoredAt),
		PaidJewel:                      0,
		FreeJewel:                      0,
		Coin:                           0,
		PlayerRankLimit:                row.PlayerRankLimit,
		StaminaRecoverTimesWithJewel:   row.StaminaRecoverTimesWithJewel,
		CircleUsageRestrictionsEndTime: core.JSTWireTimePtr(row.CircleUsageRestrictionsEndAt),
		CircleId:                       circleID,
		GameStartAt:                    core.JSTWireTimeFromMs(row.GameStartAt),
		HashUserId:                     row.HashUserID,
		BanLevel:                       protocol.BanLevels(row.BanLevel),
		TutorialStatus:                 protocol.TutorialStatus(row.TutorialStatus),
		MonthlyPayment:                 int32(row.MonthlyPayment),
		SplashLastDisplayedAt:          core.JSTWireTimePtr(row.SplashLastDisplayedAt),
		IsCapedPlayerRank:              row.IsCapedPlayerRank,
		RequireCapedPlayerRankAnnounce: row.RequireCapedPlayerRankAnnounce,
	}, nil
}
