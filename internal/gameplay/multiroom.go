package gameplay

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

/////////////////// MultiRoom Types, Basics, and Room Lifecycle ///////////////////

const (
	gameplayMultiRoomOperationCreate = "multiroom.create"
	gameplayMultiRoomListLimit       = 128
	gameplayMultiRoomSearchLimit     = 128
	gameplayMultiRoomInviteLimit     = 32
	gameplayMultiRoomPublicIDLength  = 8
	gameplayMultiRoomAlphabet        = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

type gameplayMultiRoomRow struct {
	ID                int64  `gorm:"column:id"`
	HashedID          string `gorm:"column:hashed_multi_room_id"`
	OwnerUserID       int64  `gorm:"column:owner_user_id"`
	RoomName          string `gorm:"column:room_name"`
	Password          string `gorm:"column:password"`
	CanJoinMaxMember  int32  `gorm:"column:can_join_max_member"`
	StartDate         int64  `gorm:"column:start_date"`
	EndDate           int64  `gorm:"column:end_date"`
	PlayMode          int32  `gorm:"column:play_mode"`
	LiveMasterID1     int64  `gorm:"column:live_master_id_1"`
	LiveMasterID2     *int64 `gorm:"column:live_master_id_2"`
	LiveMasterID3     *int64 `gorm:"column:live_master_id_3"`
	Released          bool   `gorm:"column:released"`
	JoinedMemberCount int32  `gorm:"column:joined_member_count"`
	CreatedAt         int64  `gorm:"column:created_at"`
	UpdatedAt         int64  `gorm:"column:updated_at"`
}

type gameplayMultiRoomProfile struct {
	UserID                    int64  `gorm:"column:user_id"`
	PublicUserID              int64  `gorm:"column:public_user_id"`
	UserName                  string `gorm:"column:user_name"`
	TrophyMasterID1           *int64 `gorm:"column:trophy_master_id_1"`
	TrophyMasterID2           *int64 `gorm:"column:trophy_master_id_2"`
	TrophyMasterID3           *int64 `gorm:"column:trophy_master_id_3"`
	MainCharacterMasterID     int64  `gorm:"column:main_character_master_id"`
	MainCharacterLevel        int32  `gorm:"column:main_character_level"`
	CharacterDisplayAwakening bool   `gorm:"column:character_display_awakening_status"`
	IconFrameMasterID         int64  `gorm:"column:icon_frame_master_id"`
}

type gameplayMultiRoomMember struct {
	gameplayMultiRoomProfile
	AccountID           int64    `gorm:"column:account_id"`
	IsOwner             bool     `gorm:"column:is_owner"`
	BestScore           *int64   `gorm:"column:best_score"`
	BestAchievementRate *float64 `gorm:"column:best_achievement_rate"`
	ChallengeCount      int32    `gorm:"column:challenge_count"`
	BestRecordedAt      *int64   `gorm:"column:best_recorded_at"`
	PerfectStar         int32    `gorm:"column:perfect_star"`
	Perfect             int32    `gorm:"column:perfect"`
	Great               int32    `gorm:"column:great"`
	Good                int32    `gorm:"column:good"`
	Bad                 int32    `gorm:"column:bad"`
	Miss                int32    `gorm:"column:miss"`
}

// MultiRoomCreateOutcome bundles a created room result and its basic state update.
type MultiRoomCreateOutcome struct {
	Result *protocol.MultiRoomCreateResult
	Basic  *protocol.MultiRoomBasic
}

// MultiRoomListOutcome bundles listed rooms and cleared basic state updates.
type MultiRoomListOutcome struct {
	Rooms        []*protocol.MultiRoomInformationResult
	ClearedBasic *protocol.MultiRoomBasic
}

// MultiRoomJoinStatus enumerates the outcome codes of joining a multi-room.
type MultiRoomJoinStatus int

const (
	MultiRoomJoinSuccess MultiRoomJoinStatus = iota
	MultiRoomJoinAlreadyJoined
	MultiRoomJoinNotFound
	MultiRoomJoinFull
	MultiRoomJoinWrongPassword
)

// MultiRoomJoinOutcome reports a room join result and basic state updates.
type MultiRoomJoinOutcome struct {
	Status MultiRoomJoinStatus
	Basic  *protocol.MultiRoomBasic
}

// IsSuccess reports whether the outcome represents a successful operation.
func (outcome MultiRoomJoinOutcome) IsSuccess() bool {
	return outcome.Status == MultiRoomJoinSuccess || outcome.Status == MultiRoomJoinAlreadyJoined
}

// MultiRoomReleaseStatus enumerates the outcome codes of releasing a multi-room.
type MultiRoomReleaseStatus int

const (
	MultiRoomReleaseSuccess MultiRoomReleaseStatus = iota
	MultiRoomReleaseNotFound
	MultiRoomReleaseNotOwner
)

// MultiRoomReleaseOutcome reports a room release result and basic state updates.
type MultiRoomReleaseOutcome struct {
	Status       MultiRoomReleaseStatus
	ClearedBasic *protocol.MultiRoomBasic
}

// IsSuccess reports whether the outcome represents a successful operation.
func (outcome MultiRoomReleaseOutcome) IsSuccess() bool {
	return outcome.Status == MultiRoomReleaseSuccess
}

// MultiRoomResignationStatus enumerates the outcome codes of resigning a multi-room.
type MultiRoomResignationStatus int

const (
	MultiRoomResignationSuccess MultiRoomResignationStatus = iota
	MultiRoomResignationNotFound
	MultiRoomResignationNotMember
	MultiRoomResignationOwnerMustRelease
)

// MultiRoomResignationOutcome reports a room resignation result.
type MultiRoomResignationOutcome struct {
	Status MultiRoomResignationStatus
}

// IsSuccess reports whether the outcome represents a successful operation.
func (outcome MultiRoomResignationOutcome) IsSuccess() bool {
	return outcome.Status == MultiRoomResignationSuccess
}

// MultiRoomInviteStatus enumerates the outcome codes of inviting to a multi-room.
type MultiRoomInviteStatus int

const (
	MultiRoomInviteSuccess MultiRoomInviteStatus = iota
	MultiRoomInviteNoActiveRoom
)

// MultiRoomInviteOutcome reports an invitation result.
type MultiRoomInviteOutcome struct {
	Status       MultiRoomInviteStatus
	InvitedCount int32
}

// IsSuccess reports whether the outcome represents a successful operation.
func (outcome MultiRoomInviteOutcome) IsSuccess() bool {
	return outcome.Status == MultiRoomInviteSuccess
}

// MultiRoomLiveSettlement describes multi-room scores to settle after a live.
type MultiRoomLiveSettlement struct {
	AccountID       int64
	RoomID          int64
	LiveMasterID    int64
	Score           int64
	AchievementRate float64
	PerfectStar     int32
	Perfect         int32
	Great           int32
	Good            int32
	Bad             int32
	Miss            int32
	CompletedAtMs   int64
}

func gameplayValidateMultiRoomDates(
	startDate, endDate, now time.Time,
) error {
	startDate = gameplayNormalizeClientDate(startDate)
	endDate = gameplayNormalizeClientDate(endDate)
	if !startDate.Before(endDate) || !endDate.After(now) {
		return gameplayError(http.StatusBadRequest, "multi_room_time_range_invalid")
	}
	nowJST := now.In(core.JST)
	currentDate := time.Date(nowJST.Year(), nowJST.Month(), nowJST.Day(), 0, 0, 0, 0, core.JST)
	startJST := startDate.In(core.JST)
	startDateValue := time.Date(startJST.Year(), startJST.Month(), startJST.Day(), 0, 0, 0, 0, core.JST)
	endJST := endDate.In(core.JST)
	endDateValue := time.Date(endJST.Year(), endJST.Month(), endJST.Day(), 0, 0, 0, 0, core.JST)
	if startDateValue.Before(currentDate) || startDateValue.After(currentDate.AddDate(0, 0, 4)) ||
		endDateValue.Before(currentDate.AddDate(0, 0, 1)) ||
		endDateValue.After(currentDate.AddDate(0, 0, 14)) ||
		startDate.Minute()%10 != 0 || endDate.Minute()%10 != 0 ||
		startDate.Second() != 0 || endDate.Second() != 0 {
		return gameplayError(http.StatusBadRequest, "multi_room_time_range_invalid")
	}
	return nil
}

func (s *GameplayModesService) validateMultiRoomLives(
	live1 int64,
	live2, live3 *int64,
	now time.Time,
) ([]int64, error) {
	if live1 <= 0 {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_live_invalid")
	}
	hasSecond := live2 != nil && *live2 > 0
	hasThird := live3 != nil && *live3 > 0
	if hasSecond != hasThird {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_live_shape_invalid")
	}
	ids := []int64{live1}
	if hasSecond {
		ids = append(ids, *live2, *live3)
	}
	md := s.masterDB()
	if md == nil || md.LiveMaster == nil {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_live_invalid")
	}
	for _, id := range ids {
		live, ok := md.LiveMaster.Find(id)
		if !ok {
			return nil, gameplayError(http.StatusBadRequest, "multi_room_live_invalid")
		}
		if !live.StartDate.IsZero() && now.Before(gameplayMasterJstInstant(live.StartDate)) {
			return nil, gameplayError(http.StatusBadRequest, "multi_room_live_closed")
		}
		if !live.EndDate.IsZero() && !now.Before(gameplayMasterJstInstant(live.EndDate)) {
			return nil, gameplayError(http.StatusBadRequest, "multi_room_live_closed")
		}
	}
	return ids, nil
}

func (s *GameplayModesService) multiRoomProfile(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*gameplayMultiRoomProfile, error) {
	var profile gameplayMultiRoomProfile
	result := tx.WithContext(ctx).Raw(`
		SELECT a.id AS user_id, a.public_user_id, p.display_name AS user_name,
		       p.trophy_master_id AS trophy_master_id_1,
		       p.trophy_master_id_2, p.trophy_master_id_3,
		       COALESCE(c.character_master_id, p.icon_master_id, 0) AS main_character_master_id,
		       COALESCE(c.level, 0) AS main_character_level,
		       COALESCE(c.display_awakening_status, false) AS character_display_awakening_status,
		       COALESCE(p.icon_frame_master_id, 0) AS icon_frame_master_id
		FROM auth_accounts a
		JOIN user_profiles p ON p.user_id = a.id
		LEFT JOIN character_instances c
		  ON c.user_id = a.id AND c.protocol_object_id = p.main_u_character_id
		WHERE a.id = ?
	`, accountID).Scan(&profile)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &profile, nil
}

func gameplayMultiRoomSharedProfile(profile gameplayMultiRoomProfile) *protocol.SharedUserProfile {
	return &protocol.SharedUserProfile{
		UserId:                          strconv.FormatInt(profile.PublicUserID, 10),
		UserName:                        profile.UserName,
		TrophyMasterId1:                 profile.TrophyMasterID1,
		TrophyMasterId2:                 profile.TrophyMasterID2,
		TrophyMasterId3:                 profile.TrophyMasterID3,
		MainMCharacterId:                profile.MainCharacterMasterID,
		MainCharacterLevel:              profile.MainCharacterLevel,
		CharacterDisplayAwakeningStatus: profile.CharacterDisplayAwakening,
		IconFrameMasterId:               profile.IconFrameMasterID,
	}
}

func gameplayMultiRoomInformation(row gameplayMultiRoomRow, joinedCount int32) *protocol.MultiRoomInformationResult {
	return &protocol.MultiRoomInformationResult{
		HashedMultiRoomId: row.HashedID,
		RoomName:          row.RoomName,
		PlayMode:          protocol.MultiRoomPlayModes(row.PlayMode),
		JoinedMemberCount: joinedCount,
		CanJoinMaxMember:  row.CanJoinMaxMember,
		StartDate:         gameplayJstWireFromMs(row.StartDate),
		EndDate:           gameplayJstWireFromMs(row.EndDate),
		LiveMasterId1:     row.LiveMasterID1,
		LiveMasterId2:     row.LiveMasterID2,
		LiveMasterId3:     row.LiveMasterID3,
		HasPassword:       row.Password != "",
	}
}

func (s *GameplayModesService) loadMultiRoomBasic(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*protocol.MultiRoomBasic, error) {
	var basic struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		OwnerRoomID      string `gorm:"column:owner_multi_room_id"`
	}
	result := tx.WithContext(ctx).Raw(`
		SELECT protocol_object_id, owner_multi_room_id
		FROM multi_room_basic_states WHERE user_id = ?
	`, accountID).Scan(&basic)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &protocol.MultiRoomBasic{
		Id: basic.ProtocolObjectID, OwnerMultiRoomId: basic.OwnerRoomID,
	}, nil
}

func (s *GameplayModesService) ensureMultiRoomBasic(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	now int64,
) (*protocol.MultiRoomBasic, error) {
	basic, err := s.loadMultiRoomBasic(ctx, tx, accountID)
	if err != nil || basic != nil {
		return basic, err
	}
	protocolID, err := db.NextProtocolObjectID(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO multi_room_basic_states
			(user_id, protocol_object_id, owner_multi_room_id, updated_at, revision)
		VALUES (?, ?, '', ?, 1)
	`, accountID, protocolID, now).Error; err != nil {
		return nil, err
	}
	return &protocol.MultiRoomBasic{Id: protocolID, OwnerMultiRoomId: ""}, nil
}

func (s *GameplayModesService) setMultiRoomOwnerBasic(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	ownerRoomID string,
	now int64,
) (*protocol.MultiRoomBasic, error) {
	basic, err := s.loadMultiRoomBasic(ctx, tx, accountID)
	if err != nil {
		return nil, err
	}
	if basic == nil {
		protocolID, err := db.NextProtocolObjectID(ctx, tx)
		if err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO multi_room_basic_states
				(user_id, protocol_object_id, owner_multi_room_id, updated_at, revision)
			VALUES (?, ?, ?, ?, 1)
		`, accountID, protocolID, ownerRoomID, now).Error; err != nil {
			return nil, err
		}
		return &protocol.MultiRoomBasic{Id: protocolID, OwnerMultiRoomId: ownerRoomID}, nil
	}
	if err := tx.WithContext(ctx).Exec(`
		UPDATE multi_room_basic_states
		SET owner_multi_room_id = ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ?
	`, ownerRoomID, now, accountID).Error; err != nil {
		return nil, err
	}
	basic.OwnerMultiRoomId = ownerRoomID
	return basic, nil
}

func (s *GameplayModesService) clearMultiRoomOwnerBasic(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	now int64,
) (*protocol.MultiRoomBasic, error) {
	basic, err := s.loadMultiRoomBasic(ctx, tx, accountID)
	if err != nil || basic == nil || basic.Id <= 0 {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		UPDATE multi_room_basic_states
		SET owner_multi_room_id = '', updated_at = ?, revision = revision + 1
		WHERE user_id = ?
	`, now, accountID).Error; err != nil {
		return nil, err
	}
	basic.OwnerMultiRoomId = ""
	return basic, nil
}

func (s *GameplayModesService) buildMultiRoomCreateResult(
	command protocol.CreateMultiRoomPayload,
	roomName, password, hashedID string,
	startDate, endDate time.Time,
	profile gameplayMultiRoomProfile,
) *protocol.MultiRoomCreateResult {
	information := &protocol.MultiRoomInformationResult{
		HashedMultiRoomId: hashedID,
		RoomName:          roomName,
		PlayMode:          command.PlayMode,
		JoinedMemberCount: 1,
		CanJoinMaxMember:  command.CanJoinMaxMember,
		StartDate:         startDate.UTC(),
		EndDate:           endDate.UTC(),
		LiveMasterId1:     command.LiveMasterId1,
		LiveMasterId2:     command.LiveMasterId2,
		LiveMasterId3:     command.LiveMasterId3,
		HasPassword:       password != "",
	}
	ranking := &protocol.MultiRoomRanking{
		UserId:         strconv.FormatInt(profile.PublicUserID, 10),
		Rank:           0,
		IsOwner:        true,
		UserProfile:    gameplayMultiRoomSharedProfile(profile),
		PartyInfo:      nil,
		NoteResult:     nil,
		Score:          nil,
		BestRecordDate: nil,
	}
	return &protocol.MultiRoomCreateResult{
		HashedMultiRoomId: hashedID,
		RoomDetail: &protocol.MultiRoomDetailResult{
			MultiRoomInformationResult: information,
			MultiRoomRankings:          []*protocol.MultiRoomRanking{ranking},
			IsFinished:                 false,
			Password:                   password,
		},
	}
}

// CreateMultiRoom creates a new multi-room with validation and idempotency.
func (s *GameplayModesService) CreateMultiRoom(
	ctx context.Context,
	accountID int64,
	request protocol.CreateMultiRoomPayload,
	requestID string,
) (*MultiRoomCreateOutcome, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	roomName := gameplayNormalizeRoomText(request.RoomName)
	if roomName == "" || gameplayTextElementCount(roomName) > 32 ||
		gameplayMultiRoomContainsNGWord(s.masterDB(), roomName) {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_name_invalid")
	}
	password := strings.TrimSpace(request.Password)
	if password != "" {
		if len(password) != 4 {
			return nil, gameplayError(http.StatusBadRequest, "multi_room_password_invalid")
		}
		for _, char := range []byte(password) {
			if char < '0' || char > '9' {
				return nil, gameplayError(http.StatusBadRequest, "multi_room_password_invalid")
			}
		}
	}
	switch request.CanJoinMaxMember {
	case 16, 32, 64, 128:
	default:
		return nil, gameplayError(http.StatusBadRequest, "multi_room_member_count_invalid")
	}
	if request.PlayMode != protocol.MultiRoomPlayModes_AchievementRate &&
		request.PlayMode != protocol.MultiRoomPlayModes_Score {
		return nil, gameplayError(http.StatusBadRequest, "multi_room_play_mode_invalid")
	}
	now := s.nowTime()
	if err := gameplayValidateMultiRoomDates(request.StartDate, request.EndDate, now); err != nil {
		return nil, err
	}
	startDate := gameplayNormalizeClientDate(request.StartDate)
	endDate := gameplayNormalizeClientDate(request.EndDate)
	if _, err := s.validateMultiRoomLives(
		request.LiveMasterId1, request.LiveMasterId2, request.LiveMasterId3, now,
	); err != nil {
		return nil, err
	}
	requestHash := gameplayMultiRoomRequestHash(
		roomName, password, request.CanJoinMaxMember, startDate, endDate,
		request.PlayMode, request.LiveMasterId1, request.LiveMasterId2, request.LiveMasterId3,
	)
	requestKey := gameplayNormalizeMultiRoomRequestID(accountID, requestID)
	nowMs := now.UnixMilli()
	var outcome *MultiRoomCreateOutcome
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		if requestKey != nil {
			var replay struct {
				RequestHash []byte `gorm:"column:request_hash"`
				Response    []byte `gorm:"column:response_blob"`
			}
			result := tx.WithContext(ctx).Raw(`
				SELECT request_hash, response_blob FROM sys_idempotency_keys
				WHERE operation_type = ? AND request_key = ? AND status = 2
			`, gameplayMultiRoomOperationCreate, *requestKey).Scan(&replay)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected > 0 {
				if len(replay.RequestHash) == 0 || !bytes.Equal(replay.RequestHash, requestHash) ||
					len(replay.Response) == 0 {
					return gameplayError(http.StatusConflict, "multi_room_idempotency_conflict")
				}
				var createResult protocol.MultiRoomCreateResult
				if err := msgpack.Unmarshal(replay.Response, &createResult); err != nil {
					return err
				}
				basic, err := s.loadMultiRoomBasic(ctx, tx, accountID)
				if err != nil {
					return err
				}
				if basic == nil {
					return gameplayError(http.StatusInternalServerError, "multi_room_basic_missing")
				}
				outcome = &MultiRoomCreateOutcome{Result: &createResult, Basic: basic}
				return nil
			}
		}

		profile, err := s.multiRoomProfile(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if profile == nil || profile.PublicUserID <= 0 {
			return gameplayError(http.StatusBadRequest, "multi_room_owner_missing")
		}
		if err := tx.WithContext(ctx).Exec(`
			UPDATE multi_rooms
			SET released = true, updated_at = ?, revision = revision + 1
			WHERE owner_user_id = ? AND NOT released AND end_date <= ?
		`, nowMs, accountID, nowMs).Error; err != nil {
			return err
		}
		var activeCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_rooms
			WHERE owner_user_id = ? AND NOT released AND end_date > ?
		`, accountID, nowMs).Scan(&activeCount).Error; err != nil {
			return err
		}
		if activeCount > 0 {
			return gameplayError(http.StatusConflict, "multi_room_owner_active")
		}
		hashedID := ""
		for attempt := 0; attempt < 16; attempt++ {
			var randomBytes [gameplayMultiRoomPublicIDLength]byte
			if _, err := rand.Read(randomBytes[:]); err != nil {
				return err
			}
			value := make([]byte, gameplayMultiRoomPublicIDLength)
			for index, randomByte := range randomBytes {
				value[index] = gameplayMultiRoomAlphabet[int(randomByte)%len(gameplayMultiRoomAlphabet)]
			}
			candidate := string(value)
			var exists int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT COUNT(*) FROM multi_rooms WHERE hashed_multi_room_id = ?
			`, candidate).Scan(&exists).Error; err != nil {
				return err
			}
			if exists == 0 {
				hashedID = candidate
				break
			}
		}
		if hashedID == "" {
			return gameplayError(http.StatusInternalServerError, "multi_room_id_allocation_failed")
		}
		var roomID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO multi_rooms
				(hashed_multi_room_id, owner_user_id, room_name, password,
				 can_join_max_member, start_date, end_date, play_mode,
				 live_master_id_1, live_master_id_2, live_master_id_3,
				 released, joined_member_count, created_at, updated_at, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, false, 1, ?, ?, 1)
			RETURNING id
		`, hashedID, accountID, roomName, password, request.CanJoinMaxMember,
			startDate.UnixMilli(), endDate.UnixMilli(), int32(request.PlayMode),
			request.LiveMasterId1, request.LiveMasterId2, request.LiveMasterId3,
			nowMs, nowMs).Scan(&roomID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO multi_room_members (room_id, user_id, is_owner, joined_at)
			VALUES (?, ?, true, ?)
		`, roomID, accountID, nowMs).Error; err != nil {
			return err
		}
		basic, err := s.setMultiRoomOwnerBasic(ctx, tx, accountID, hashedID, nowMs)
		if err != nil {
			return err
		}
		createResult := s.buildMultiRoomCreateResult(
			request, roomName, password, hashedID, startDate, endDate, *profile,
		)
		if requestKey != nil {
			responseBlob, err := msgpack.Marshal(createResult)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO sys_idempotency_keys
					(user_id, operation_type, request_key, request_hash, status,
					 response_blob, created_at, completed_at)
				VALUES (?, ?, ?, ?, 2, ?, ?, ?)
			`, accountID, gameplayMultiRoomOperationCreate, *requestKey, requestHash,
				responseBlob, nowMs, nowMs).Error; err != nil {
				return err
			}
		}
		outcome = &MultiRoomCreateOutcome{Result: createResult, Basic: basic}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}
