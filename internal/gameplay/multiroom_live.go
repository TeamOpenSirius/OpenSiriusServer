package gameplay

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
)

/////////////////// MultiRoom Validation, Text Normalization, and Settlement ///////////////////

func gameplayNormalizeRoomText(value string) string {
	return strings.TrimSpace(norm.NFKC.String(value))
}

func gameplayTextElementCount(value string) int {
	runes := []rune(value)
	count := 0
	for index := 0; index < len(runes); {
		count++
		index = gameplayNextTextElement(runes, index)
	}
	return count
}

func gameplayNextTextElement(runes []rune, start int) int {
	index := start + 1
	if start+1 < len(runes) && runes[start] == '\r' && runes[start+1] == '\n' {
		index++
	}
	if gameplayIsRegionalIndicator(runes[start]) {
		if index < len(runes) && gameplayIsRegionalIndicator(runes[index]) {
			index++
		}
		return index
	}
	hangulState := gameplayHangulState(runes[start])
	afterJoiner := false
	for index < len(runes) {
		current := runes[index]
		if afterJoiner {
			index++
			afterJoiner = false
			hangulState = gameplayHangulState(runes[index-1])
			continue
		}
		if current == '\u200d' {
			index++
			afterJoiner = true
			continue
		}
		if gameplayIsTextElementExtension(current) {
			index++
			continue
		}
		if gameplayFollowsVirama(runes[index-1]) {
			index++
			hangulState = gameplayHangulState(current)
			continue
		}
		nextHangulState := gameplayHangulState(current)
		if gameplayHangulContinues(hangulState, nextHangulState) {
			hangulState = nextHangulState
			index++
			continue
		}
		if gameplayIsPrepend(runes[index-1]) {
			index++
			hangulState = nextHangulState
			continue
		}
		break
	}
	return index
}

func gameplayIsTextElementExtension(value rune) bool {
	if unicode.Is(unicode.Mn, value) || unicode.Is(unicode.Mc, value) || unicode.Is(unicode.Me, value) {
		return true
	}
	return value >= 0xFE00 && value <= 0xFE0F ||
		value >= 0xE0100 && value <= 0xE01EF ||
		value >= 0x1F3FB && value <= 0x1F3FF ||
		value >= 0xE0020 && value <= 0xE007F
}

func gameplayIsRegionalIndicator(value rune) bool {
	return value >= 0x1F1E6 && value <= 0x1F1FF
}

func gameplayIsPrepend(value rune) bool {
	return value == 0x0600 || value == 0x0601 || value == 0x0602 || value == 0x0603 ||
		value == 0x0604 || value == 0x0605 || value == 0x06DD || value == 0x070F ||
		value == 0x0890 || value == 0x0891 || value == 0x08E2 || value == 0x110BD ||
		value == 0x110CD
}

func gameplayFollowsVirama(value rune) bool {
	switch value {
	case 0x094D, 0x09CD, 0x0A4D, 0x0ACD, 0x0B4D, 0x0BCD, 0x0C4D, 0x0CCD,
		0x0D3B, 0x0D3C, 0x0D4D, 0x0DCA, 0x0E3A, 0x0F84, 0x1039, 0x103A,
		0x1714, 0x1734, 0x17D2, 0x1A60, 0x1B44, 0x1BAA, 0x1BF2, 0x1BF3,
		0x2D7F, 0xA806, 0xA8C4, 0xA953, 0xA9C0, 0xAAF6, 0xABED:
		return true
	}
	return false
}

func gameplayHangulState(value rune) int {
	switch {
	case value >= 0x1100 && value <= 0x115F || value >= 0xA960 && value <= 0xA97C:
		return 1
	case value >= 0x1160 && value <= 0x11A7 || value >= 0xD7B0 && value <= 0xD7C6:
		return 2
	case value >= 0x11A8 && value <= 0x11FF || value >= 0xD7CB && value <= 0xD7FB:
		return 3
	case value >= 0xAC00 && value <= 0xD7A3:
		if (value-0xAC00)%28 == 0 {
			return 4
		}
		return 5
	default:
		return 0
	}
}

func gameplayHangulContinues(previous, current int) bool {
	return previous == 1 && (current == 1 || current == 2 || current == 4 || current == 5) ||
		(previous == 2 || previous == 4) && (current == 2 || current == 3) ||
		(previous == 3 || previous == 5) && current == 3
}

func gameplayMultiRoomContainsNGWord(md *protocol.MasterDatabase, value string) bool {
	if md == nil || md.NgWordMaster == nil {
		return false
	}
	normalized := strings.ToLower(norm.NFKC.String(value))
	for _, row := range md.NgWordMaster.All() {
		word := strings.TrimSpace(row.KeyWord)
		if word == "" {
			continue
		}
		word = strings.ToLower(norm.NFKC.String(word))
		if strings.Contains(normalized, word) {
			return true
		}
	}
	return false
}

func gameplayMultiRoomRequestHash(
	roomName, password string,
	maxMembers int32,
	startDate, endDate time.Time,
	playMode protocol.MultiRoomPlayModes,
	live1 int64,
	live2, live3 *int64,
) []byte {
	nullableInt64 := func(value *int64) string {
		if value == nil {
			return ""
		}
		return strconv.FormatInt(*value, 10)
	}
	source := fmt.Sprintf("%d:%s|%s|%d|%d|%d|%d|%d|%s|%s",
		len(utf16.Encode([]rune(roomName))), roomName, password, maxMembers,
		startDate.UnixMilli(), endDate.UnixMilli(), int32(playMode),
		live1, nullableInt64(live2), nullableInt64(live3))
	sum := sha256.Sum256([]byte(source))
	return sum[:]
}

func gameplayNormalizeMultiRoomRequestID(accountID int64, requestID string) *string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(requestID))
	value := fmt.Sprintf("%d:external:%X", accountID, sum)
	return &value
}

// SettleMultiRoomLiveResult settles multi-room live results and persists per-member rankings.
func (s *GameplayModesService) SettleMultiRoomLiveResult(
	ctx context.Context,
	request MultiRoomLiveSettlement,
) error {
	if request.AccountID <= 0 {
		return gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if request.RoomID <= 0 || request.LiveMasterID <= 0 || request.Score < 0 {
		return gameplayError(http.StatusBadRequest, "multi_room_result_invalid")
	}
	now := request.CompletedAtMs
	if now <= 0 {
		now = s.nowMs()
	}
	return s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var room struct {
			PlayMode      int32  `gorm:"column:play_mode"`
			LiveMasterID1 int64  `gorm:"column:live_master_id_1"`
			LiveMasterID2 *int64 `gorm:"column:live_master_id_2"`
			LiveMasterID3 *int64 `gorm:"column:live_master_id_3"`
		}
		result := tx.WithContext(ctx).Raw(`
			SELECT play_mode, live_master_id_1, live_master_id_2, live_master_id_3
			FROM multi_rooms WHERE id = ?
		`, request.RoomID).Scan(&room)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gameplayError(http.StatusNotFound, "multi_room_not_found")
		}
		var memberCount int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM multi_room_members WHERE room_id = ? AND user_id = ?
		`, request.RoomID, request.AccountID).Scan(&memberCount).Error; err != nil {
			return err
		}
		if memberCount == 0 {
			return gameplayError(http.StatusBadRequest, "multi_room_not_member")
		}
		validLive := request.LiveMasterID == room.LiveMasterID1 ||
			(room.LiveMasterID2 != nil && request.LiveMasterID == *room.LiveMasterID2) ||
			(room.LiveMasterID3 != nil && request.LiveMasterID == *room.LiveMasterID3)
		if !validLive {
			return gameplayError(http.StatusBadRequest, "multi_room_live_invalid")
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO multi_room_attempt_live_results
				(room_id, user_id, live_master_id, score, achievement_rate,
				 perfect_star, perfect, great, good, bad, miss, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (room_id, user_id, live_master_id)
			DO UPDATE SET score = EXCLUDED.score,
				achievement_rate = EXCLUDED.achievement_rate,
				perfect_star = EXCLUDED.perfect_star,
				perfect = EXCLUDED.perfect,
				great = EXCLUDED.great,
				good = EXCLUDED.good,
				bad = EXCLUDED.bad,
				miss = EXCLUDED.miss,
				updated_at = EXCLUDED.updated_at
		`, request.RoomID, request.AccountID, request.LiveMasterID, request.Score,
			request.AchievementRate, request.PerfectStar, request.Perfect, request.Great,
			request.Good, request.Bad, request.Miss, now).Error; err != nil {
			return err
		}
		requiredCount := 1
		if room.LiveMasterID2 != nil && *room.LiveMasterID2 > 0 {
			requiredCount++
		}
		if room.LiveMasterID3 != nil && *room.LiveMasterID3 > 0 {
			requiredCount++
		}
		var attempts []struct {
			Score           int64   `gorm:"column:score"`
			AchievementRate float64 `gorm:"column:achievement_rate"`
			PerfectStar     int32   `gorm:"column:perfect_star"`
			Perfect         int32   `gorm:"column:perfect"`
			Great           int32   `gorm:"column:great"`
			Good            int32   `gorm:"column:good"`
			Bad             int32   `gorm:"column:bad"`
			Miss            int32   `gorm:"column:miss"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT score, achievement_rate, perfect_star, perfect, great, good, bad, miss
			FROM multi_room_attempt_live_results
			WHERE room_id = ? AND user_id = ?
		`, request.RoomID, request.AccountID).Scan(&attempts).Error; err != nil {
			return err
		}
		if len(attempts) < requiredCount {
			return nil
		}
		var aggregate struct {
			Score           int64
			AchievementRate float64
			PerfectStar     int32
			Perfect         int32
			Great           int32
			Good            int32
			Bad             int32
			Miss            int32
		}
		for _, attempt := range attempts {
			aggregate.Score += attempt.Score
			aggregate.AchievementRate += attempt.AchievementRate
			aggregate.PerfectStar += attempt.PerfectStar
			aggregate.Perfect += attempt.Perfect
			aggregate.Great += attempt.Great
			aggregate.Good += attempt.Good
			aggregate.Bad += attempt.Bad
			aggregate.Miss += attempt.Miss
		}
		var current struct {
			BestScore           *int64   `gorm:"column:best_score"`
			BestAchievementRate *float64 `gorm:"column:best_achievement_rate"`
		}
		currentResult := tx.WithContext(ctx).Raw(`
			SELECT best_score, best_achievement_rate
			FROM multi_room_user_results WHERE room_id = ? AND user_id = ?
		`, request.RoomID, request.AccountID).Scan(&current)
		if currentResult.Error != nil {
			return currentResult.Error
		}
		improved := currentResult.RowsAffected == 0
		if !improved {
			if protocol.MultiRoomPlayModes(room.PlayMode) == protocol.MultiRoomPlayModes_Score {
				improved = current.BestScore == nil || aggregate.Score > *current.BestScore
			} else {
				improved = current.BestAchievementRate == nil ||
					aggregate.AchievementRate > *current.BestAchievementRate
			}
		}
		if currentResult.RowsAffected == 0 {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO multi_room_user_results
					(room_id, user_id, best_score, best_achievement_rate, challenge_count,
					 best_recorded_at, perfect_star, perfect, great, good, bad, miss,
					 updated_at, revision)
				VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, 1)
			`, request.RoomID, request.AccountID, aggregate.Score, aggregate.AchievementRate,
				now, aggregate.PerfectStar, aggregate.Perfect, aggregate.Great,
				aggregate.Good, aggregate.Bad, aggregate.Miss, now).Error; err != nil {
				return err
			}
		} else if improved {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE multi_room_user_results
				SET best_score = ?, best_achievement_rate = ?, challenge_count = challenge_count + 1,
				    best_recorded_at = ?, perfect_star = ?, perfect = ?, great = ?, good = ?,
				    bad = ?, miss = ?, updated_at = ?, revision = revision + 1
				WHERE room_id = ? AND user_id = ?
			`, aggregate.Score, aggregate.AchievementRate, now, aggregate.PerfectStar,
				aggregate.Perfect, aggregate.Great, aggregate.Good, aggregate.Bad,
				aggregate.Miss, now, request.RoomID, request.AccountID).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE multi_room_user_results
				SET challenge_count = challenge_count + 1, updated_at = ?, revision = revision + 1
				WHERE room_id = ? AND user_id = ?
			`, now, request.RoomID, request.AccountID).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Exec(`
			DELETE FROM multi_room_attempt_live_results
			WHERE room_id = ? AND user_id = ?
		`, request.RoomID, request.AccountID).Error; err != nil {
			return err
		}
		return nil
	})
}
