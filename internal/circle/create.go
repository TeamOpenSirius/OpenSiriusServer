package circle

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
)

/////////////////// Validation Helpers ///////////////////

// containsNGWord reports whether ng word.
func (c *Service) containsNGWord(value string) bool {
	if value == "" {
		return false
	}
	md := c.masterDatabase()
	if md == nil || md.NgWordMaster == nil {
		return false
	}
	normalized := strings.ToLower(norm.NFKC.String(value))
	for _, row := range md.NgWordMaster.All() {
		word := strings.TrimSpace(row.KeyWord)
		if word == "" {
			continue
		}
		if strings.Contains(normalized, strings.ToLower(norm.NFKC.String(word))) {
			return true
		}
	}
	return false
}

// newCircleHashedID creates a new circle hashed id.
func (c *Service) newCircleHashedID(ctx context.Context, db *gorm.DB) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		candidate := "c_" + hex.EncodeToString(raw)
		var count int64
		if err := db.WithContext(ctx).Model(&circleRecord{}).
			Where("hashed_id = ?", candidate).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not allocate a unique circle public identifier")
}

/////////////////// Circle Creation ///////////////////

// CreateCircle creates a circle and enrolls the creator as leader.
func (c *Service) CreateCircle(
	ctx context.Context,
	userID int64,
	payload protocol.CirclePayload,
) (*protocol.CreateCircleResult, error) {
	return c.CreateCircleWithRequestID(ctx, userID, payload, "")
}

// CreateCircleWithRequestID creates a circle with the C# server's request-id
// idempotency contract.
func (c *Service) CreateCircleWithRequestID(
	ctx context.Context,
	userID int64,
	payload protocol.CirclePayload,
	requestID string,
) (*protocol.CreateCircleResult, error) {
	failed := func(status protocol.CircleResultStatus) (*protocol.CreateCircleResult, error) {
		return &protocol.CreateCircleResult{ResultStatus: status, CircleHashedId: ""}, nil
	}
	name := strings.TrimSpace(payload.Name)
	comment := strings.TrimSpace(payload.Comment)
	if name == "" || socialGraphemeLength(name) > 32 ||
		socialGraphemeLength(comment) > 256 ||
		(payload.EntryType != protocol.EntryTypes_Free && payload.EntryType != protocol.EntryTypes_Approval) ||
		!isPlayTimeDefined(payload.PlayTimeStartType) ||
		!isPlayTimeDefined(payload.PlayTimeEndType) {
		return failed(protocol.CircleResultStatus_InvalidParameter)
	}
	md := c.masterDatabase()
	if payload.CompanyMasterId != nil {
		if *payload.CompanyMasterId <= 0 || md == nil || md.CompanyMaster == nil {
			return failed(protocol.CircleResultStatus_InvalidParameter)
		}
		if _, ok := md.CompanyMaster.Find(*payload.CompanyMasterId); !ok {
			return failed(protocol.CircleResultStatus_InvalidParameter)
		}
	}
	if payload.CharacterBaseMasterId != nil {
		if *payload.CharacterBaseMasterId <= 0 || md == nil || md.CharacterBaseMaster == nil {
			return failed(protocol.CircleResultStatus_InvalidParameter)
		}
		if _, ok := md.CharacterBaseMaster.Find(*payload.CharacterBaseMasterId); !ok {
			return failed(protocol.CircleResultStatus_InvalidParameter)
		}
	}
	if md == nil || md.PosterMaster == nil {
		return failed(protocol.CircleResultStatus_InvalidParameter)
	}
	if _, ok := md.PosterMaster.Find(defaultCircleBannerPosterID); !ok {
		return failed(protocol.CircleResultStatus_InvalidParameter)
	}
	if c.containsNGWord(name) || c.containsNGWord(comment) {
		return failed(protocol.CircleResultStatus_NgWord)
	}
	if md.CircleSupportCompanyLevelDetailMaster == nil ||
		md.CircleSupportCompanyLevelLimitMaster == nil {
		return nil, fmt.Errorf("circle support company master is incomplete")
	}
	initialLevel := int32(0)
	for _, row := range md.CircleSupportCompanyLevelDetailMaster.All() {
		if row.Level > 0 && (initialLevel == 0 || row.Level < initialLevel) {
			initialLevel = row.Level
		}
	}
	initialLimit := int32(0)
	for _, row := range md.CircleSupportCompanyLevelLimitMaster.All() {
		if row.Level > 0 && (initialLimit == 0 || row.Level < initialLimit) {
			initialLimit = row.Level
		}
	}
	if initialLevel <= 0 || initialLimit <= 0 {
		return nil, fmt.Errorf("circle support company master is incomplete")
	}
	initialLimit--
	requestKey := ""
	if trimmed := strings.TrimSpace(requestID); trimmed != "" {
		requestDigest := sha256.Sum256([]byte(trimmed))
		requestKey = fmt.Sprintf("%d:external:%s", userID, strings.ToUpper(hex.EncodeToString(requestDigest[:])))
	}
	requestHashSource := fmt.Sprintf(
		"%d:%s|%d:%s|%d|%d|%d|%s|%s",
		socialUTF16Length(name), name,
		socialUTF16Length(comment), comment,
		int32(payload.PlayTimeStartType),
		int32(payload.PlayTimeEndType),
		int32(payload.EntryType),
		socialOptionalInt64String(payload.CompanyMasterId),
		socialOptionalInt64String(payload.CharacterBaseMasterId),
	)
	requestHash := sha256.Sum256([]byte(requestHashSource))
	nowMs := c.Clock.NowUTC().UnixMilli()
	var createdID int64
	var replayResult *protocol.CreateCircleResult
	replayed := false
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		if requestKey != "" {
			var replay struct {
				RequestHash  []byte `gorm:"column:request_hash"`
				ResponseBlob []byte `gorm:"column:response_blob"`
			}
			lookup := tx.WithContext(ctx).Raw(`
				SELECT request_hash, response_blob
				FROM sys_idempotency_keys
				WHERE operation_type = 'circle.create'
				  AND request_key = ?
				  AND status = 2
				LIMIT 1
			`, requestKey).Scan(&replay)
			if lookup.Error != nil {
				return lookup.Error
			}
			if lookup.RowsAffected > 0 {
				if len(replay.RequestHash) == 0 ||
					string(replay.RequestHash) != string(requestHash[:]) ||
					len(replay.ResponseBlob) == 0 {
					replayResult = &protocol.CreateCircleResult{
						ResultStatus:   protocol.CircleResultStatus_RequestIllegal,
						CircleHashedId: "",
					}
				} else {
					var decoded protocol.CreateCircleResult
					if err := msgpack.Unmarshal(replay.ResponseBlob, &decoded); err != nil {
						return err
					}
					replayResult = &decoded
				}
				replayed = true
				return nil
			}
		}
		var profile model.UserProfile
		err := tx.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if profile.CircleID != nil && *profile.CircleID > 0 {
			return nil
		}
		var activeMembership int64
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("user_id = ? AND is_active = ?", userID, true).
			Count(&activeMembership).Error; err != nil {
			return err
		}
		if activeMembership > 0 {
			return nil
		}
		hashedID, err := c.newCircleHashedID(ctx, tx)
		if err != nil {
			return err
		}
		circle := circleRecord{
			Name:                name,
			Description:         comment,
			OwnerUserID:         userID,
			JoinPolicy:          int32(payload.EntryType),
			MemberLimit:         defaultCircleMemberLimit,
			TheaterLevel:        1,
			CreatedAt:           nowMs,
			UpdatedAt:           nowMs,
			Revision:            1,
			HashedID:            &hashedID,
			PlayTimeStartType:   int32(payload.PlayTimeStartType),
			PlayTimeEndType:     int32(payload.PlayTimeEndType),
			RequiredPlayerRank:  0,
			CompanyMasterID:     payload.CompanyMasterId,
			CharacterBaseMaster: payload.CharacterBaseMasterId,
			IsActive:            true,
			IsPublishRanking:    false,
			VisibleActivityLog:  true,
			SupportCompany:      int32(protocol.Companies_None),
		}
		if err := tx.WithContext(ctx).Create(&circle).Error; err != nil {
			return err
		}
		createdID = circle.ID
		if err := tx.WithContext(ctx).Create(&circleMemberRecord{
			CircleID:            circle.ID,
			UserID:              userID,
			Role:                int32(protocol.CircleAuthorities_Leader),
			JoinedAt:            nowMs,
			Contribution:        0,
			LastActiveAt:        &nowMs,
			IsActive:            true,
			StaminaLastReceived: nowMs,
			UpdatedAt:           nowMs,
			Revision:            1,
		}).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO circle_banners (
				circle_id, poster_master_id, x1, y1, x2, y2,
				rotation_angle, display_poster_string, banner_ratio, updated_at
			) VALUES (?, ?, 0, 0, 1, 1, 0, true, 1, ?)
		`, circle.ID, defaultCircleBannerPosterID, nowMs).Error; err != nil {
			return err
		}
		for _, company := range circleCompanies {
			if err := tx.WithContext(ctx).Create(&circleSupportCompanyStateRecord{
				CircleID:          circle.ID,
				CompanyMasterID:   int32(company),
				Level:             initialLevel,
				LevelLimit:        initialLimit,
				Experience:        0,
				LimitCoinQuantity: 0,
				UpdatedAt:         nowMs,
			}).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Model(&model.UserProfile{}).
			Where("user_id = ?", userID).
			Updates(map[string]any{
				"circle_id":  circle.ID,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		if requestKey != "" {
			createResult := &protocol.CreateCircleResult{
				ResultStatus:   protocol.CircleResultStatus_CreateSuccess,
				CircleHashedId: strconv.FormatInt(circle.ID, 10),
			}
			responseBlob, err := msgpack.Marshal(createResult)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO sys_idempotency_keys (
					user_id, operation_type, request_key, request_hash, status,
					response_blob, created_at, completed_at
				) VALUES (?, 'circle.create', ?, ?, 2, ?, ?, ?)
			`, userID, requestKey, requestHash[:], responseBlob, nowMs, nowMs).Error; err != nil {
				return err
			}
		}
		if err := c.reconcileCircleBeginnerMissions(ctx, tx, userID, nowMs); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if replayed {
		return replayResult, nil
	}
	if createdID == 0 {
		var profile model.UserProfile
		err := c.DB.WithContext(ctx).Where("user_id = ?", userID).Take(&profile).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return failed(protocol.CircleResultStatus_DataNotFound)
		}
		if err != nil {
			return nil, err
		}
		var activeMembership int64
		_ = c.DB.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("user_id = ? AND is_active = ?", userID, true).
			Count(&activeMembership).Error
		if profile.CircleID != nil && *profile.CircleID > 0 || activeMembership > 0 {
			return failed(protocol.CircleResultStatus_AlreadyJoinAnyCircle)
		}
		return failed(protocol.CircleResultStatus_DataNotFound)
	}
	return &protocol.CreateCircleResult{
		ResultStatus:   protocol.CircleResultStatus_CreateSuccess,
		CircleHashedId: strconv.FormatInt(createdID, 10),
	}, nil
}
