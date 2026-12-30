package gacha

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Random And Numeric Helpers ///////////////////

func randomUint64() uint64 {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return uint64(time.Now().UnixNano())
	}
	return binary.LittleEndian.Uint64(raw[:])
}

func randomUnitFloat() float64 {
	return float64(randomUint64()>>11) / float64(uint64(1)<<53)
}

func randomIndex(length int) int {
	if length <= 1 {
		return 0
	}
	return int(randomUint64() % uint64(length))
}

func randomHex(byteCount int) string {
	raw := make([]byte, byteCount)
	if _, err := rand.Read(raw); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(raw)
}

func clampInt32(value int64) int32 {
	if value < 0 {
		return 0
	}
	if value > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(value)
}

func minInt32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

/////////////////// Protocol Object Persistence ///////////////////

// upsertProtocolObject replaces the payload for one user-scoped protocol object key.
func (s *Service) upsertProtocolObject(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	objectType, objectKey string,
	protocolID int64,
	payloadJSON string,
	nowMs int64,
) error {
	row := model.ProtocolDataObject{
		UserID:           userID,
		ObjectType:       objectType,
		ObjectKey:        objectKey,
		ProtocolObjectID: protocolID,
		PayloadJSON:      payloadJSON,
		UpdatedAt:        nowMs,
		Revision:         1,
	}
	return tx.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "user_id"},
				{Name: "object_type"},
				{Name: "object_key"},
			},
			DoUpdates: clause.Assignments(map[string]any{
				"protocol_object_id": protocolID,
				"payload_json":       payloadJSON,
				"updated_at":         nowMs,
				"revision":           gorm.Expr("protocol_data_objects.revision + 1"),
			}),
		}).
		Create(&row).Error
}
