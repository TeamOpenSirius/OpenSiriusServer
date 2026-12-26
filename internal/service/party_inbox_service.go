package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	partySlotCount            = 5
	normalPartyCount          = 12
	tripleCastPartyCount      = 12
	buffItemInvalidMasterCode = "invalid_buff_item_master"
)

// PartyInboxRejectedError reports a business-rule rejection with an HTTP status code.
type PartyInboxRejectedError struct {
	Reason     string
	StatusCode int
}

func (e *PartyInboxRejectedError) Error() string { return e.Reason }

func piReject(reason string, statusCode int) error {
	if statusCode <= 0 {
		statusCode = 400
	}
	return &PartyInboxRejectedError{Reason: reason, StatusCode: statusCode}
}

// PartyInboxResult carries a protocol payload and mutated IDataObject updates.
type PartyInboxResult[T any] struct {
	Payload         T
	Updates         []protocol.IDataObjectUnion
	Deletes         []*protocol.DeletedDataObject
	Effects         []any
	CompressUpdates bool
}

// PartyInboxFinishLessonResult carries both the legacy LessonResult payload and
// the FinishLiveResult envelope when settling through the live-session pipeline.
type PartyInboxFinishLessonResult struct {
	LessonResult     *protocol.LessonResult
	FinishLiveResult *protocol.FinishLiveResult
}

// PartyInboxService handles Parties, TripleCast party edits, Lessons, Items,
// Possessions, and Inboxes directly against the PostgreSQL schema.
type PartyInboxService struct {
	c *Container
}

// NewPartyInboxService constructs a PartyInboxService backed by the shared Container.
func NewPartyInboxService(c *Container) *PartyInboxService {
	return &PartyInboxService{c: c}
}

func (s *PartyInboxService) nowMs() int64 {
	if s.c != nil && s.c.Clock != nil {
		return s.c.Clock.NowUTC().UnixMilli()
	}
	return time.Now().UTC().UnixMilli()
}

func (s *PartyInboxService) masterDB() *protocol.MasterDatabase {
	if s.c != nil && s.c.MasterData != nil {
		return s.c.MasterData.Current()
	}
	return nil
}

func (s *PartyInboxService) withSerializableTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return s.c.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET TRANSACTION ISOLATION LEVEL SERIALIZABLE").Error; err != nil {
			return err
		}
		return fn(tx)
	})
}

func (s *PartyInboxService) withRetrySerializableTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = s.withSerializableTx(ctx, fn)
		if err == nil || !isPiRetryableTxError(err) {
			return err
		}
	}
	return err
}

func isPiRetryableTxError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{"40001", "40p01", "23505", "could not serialize", "serialization failure", "deadlock detected", "duplicate key"} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func nextPIProtocolID(tx *gorm.DB) (int64, error) {
	var id int64
	if err := tx.Raw("SELECT nextval('protocol_object_id_sequence')").Scan(&id).Error; err != nil || id <= 0 {
		return 0, fmt.Errorf("allocate protocol_object_id: %w", err)
	}
	return id, nil
}

func allocatePIProtocolIDs(tx *gorm.DB, count int) ([]int64, error) {
	if count <= 0 {
		return nil, nil
	}
	ids := make([]int64, count)
	if err := tx.Raw("SELECT nextval('protocol_object_id_sequence') FROM generate_series(1, ?)", count).Scan(&ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func piGameDayPeriodKey(nowMs int64) string {
	jst := time.FixedZone("JST", 9*60*60)
	gameDay := time.UnixMilli(nowMs).In(jst).Add(-5 * time.Hour)
	return "daily:" + gameDay.Format("2006-01-02")
}

func piGameDayDateKey(nowMs int64) string {
	jst := time.FixedZone("JST", 9*60*60)
	gameDay := time.UnixMilli(nowMs).In(jst).Add(-5 * time.Hour)
	return gameDay.Format("2006-01-02")
}

func piUniqueInt64(vals []int64) []int64 {
	seen := make(map[int64]struct{}, len(vals))
	out := make([]int64, 0, len(vals))
	for _, v := range vals {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func piTimePtr(ms *int64) *time.Time {
	if ms == nil || *ms <= 0 {
		return nil
	}
	t := time.UnixMilli(*ms).UTC()
	return &t
}

// --- Parties ---

type piPartyRow struct {
	ID               int64  `gorm:"column:id"`
	UserID           int64  `gorm:"column:user_id"`
	ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
	PartyType        int32  `gorm:"column:party_type"`
	SlotIndex        int32  `gorm:"column:slot_index"`
	Name             string `gorm:"column:name"`
	LeaderPosition   int32  `gorm:"column:leader_position"`
}

type piPartySlotRow struct {
	InternalSlotID          int64  `gorm:"column:-"`
	ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
	Position                int32  `gorm:"column:position"`
	CharacterInstanceID     *int64 `gorm:"column:character_instance_id"`
	CharacterProtocolID     int64  `gorm:"column:character_protocol_id"`
	PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
	AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
	CostumeMasterID         *int64 `gorm:"column:costume_master_id"`
	BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
}

func (s *PartyInboxService) findNormalPartyForUpdate(ctx context.Context, tx *gorm.DB, accountID, partyProtocolID int64) (*piPartyRow, error) {
	var party piPartyRow
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Raw(`SELECT id, user_id, protocol_object_id, party_type, slot_index, name, leader_position
			FROM parties WHERE user_id = ? AND protocol_object_id = ? AND party_type = 0 FOR UPDATE`, accountID, partyProtocolID).
		Scan(&party).Error
	if err != nil {
		return nil, err
	}
	if party.ID <= 0 {
		return nil, piReject("party_not_found", 400)
	}
	return &party, nil
}

func (s *PartyInboxService) loadNormalPartySlots(ctx context.Context, tx *gorm.DB, accountID, internalPartyID int64) ([]piPartySlotRow, error) {
	var slots []piPartySlotRow
	err := tx.WithContext(ctx).Raw(`
		SELECT ps.protocol_object_id, ps.position, ps.character_instance_id,
		       COALESCE(c.protocol_object_id, 0) AS character_protocol_id,
		       ps.poster_instance_id, ps.accessory_instance_id, ps.costume_master_id,
		       COALESCE(ps.bonus_ability_enable_flags, 0) AS bonus_ability_enable_flags
		FROM party_slots ps
		LEFT JOIN character_instances c ON c.id = ps.character_instance_id AND c.user_id = ?
		WHERE ps.party_id = ?
		ORDER BY ps.position`, accountID, internalPartyID).Scan(&slots).Error
	return slots, err
}

func (s *PartyInboxService) loadNormalPartyByOrder(ctx context.Context, tx *gorm.DB, accountID int64, order int32) (*piPartyRow, error) {
	var party piPartyRow
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Raw(`SELECT id, user_id, protocol_object_id, party_type, slot_index, name, leader_position
			FROM parties WHERE user_id = ? AND party_type = 0 AND slot_index = ? FOR UPDATE`, accountID, order).
		Scan(&party).Error
	if err != nil {
		return nil, err
	}
	if party.ID <= 0 {
		return nil, piReject("party_not_found", 400)
	}
	return &party, nil
}

func partyProtocol(p *piPartyRow) *protocol.Party {
	return &protocol.Party{
		Id:             p.ProtocolObjectID,
		Order:          p.SlotIndex,
		Name:           p.Name,
		LeaderPosition: p.LeaderPosition,
	}
}

func partySlotProtocol(partyProtocolID int64, s *piPartySlotRow) *protocol.PartySlot {
	return &protocol.PartySlot{
		Id:                      s.ProtocolObjectID,
		PartyId:                 partyProtocolID,
		Position:                s.Position,
		CharacterId:             s.CharacterProtocolID,
		PosterId:                s.PosterInstanceID,
		AccessoryId:             s.AccessoryInstanceID,
		BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(s.BonusAbilityEnableFlags),
	}
}

func (s *PartyInboxService) buildNormalPartyUpdates(ctx context.Context, tx *gorm.DB, accountID int64, party *piPartyRow, affectedAccessoryInternalIDs []int64) ([]protocol.IDataObjectUnion, error) {
	slots, err := s.loadNormalPartySlots(ctx, tx, accountID, party.ID)
	if err != nil {
		return nil, err
	}
	updates := []protocol.IDataObjectUnion{{Value: partyProtocol(party)}}
	for i := range slots {
		updates = append(updates, protocol.IDataObjectUnion{Value: partySlotProtocol(party.ProtocolObjectID, &slots[i])})
	}
	accUpdates, err := s.buildAccessoryUpdatesByInternalIDs(ctx, tx, accountID, affectedAccessoryInternalIDs)
	if err != nil {
		return nil, err
	}
	return append(updates, accUpdates...), nil
}

func (s *PartyInboxService) buildAccessoryUpdatesByInternalIDs(ctx context.Context, tx *gorm.DB, accountID int64, ids []int64) ([]protocol.IDataObjectUnion, error) {
	ids = piUniqueInt64(ids)
	if len(ids) == 0 {
		return nil, nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var rows []struct {
		ID                        int64  `gorm:"column:id"`
		AccessoryMasterID         int64  `gorm:"column:accessory_master_id"`
		Level                     int32  `gorm:"column:level"`
		Locked                    bool   `gorm:"column:locked"`
		Favorite                  bool   `gorm:"column:favorite"`
		EffectIDsMsgpack          []byte `gorm:"column:effect_ids_msgpack"`
		ImportedReferenceCounting *int32 `gorm:"column:imported_reference_counting"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, accessory_master_id, level, locked, favorite,
		       effect_ids_msgpack, imported_reference_counting
		FROM accessory_instances WHERE user_id = ? AND id IN ? ORDER BY id`, accountID, ids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	refCounts := map[int64]int32{}
	var refs []struct {
		ID    int64 `gorm:"column:id"`
		Count int32 `gorm:"column:cnt"`
	}
	_ = tx.WithContext(ctx).Raw(`
		SELECT accessory_instance_id AS id, COUNT(*)::integer AS cnt FROM (
			SELECT ps.accessory_instance_id FROM party_slots ps
			JOIN parties p ON p.id = ps.party_id WHERE p.user_id = ? AND ps.accessory_instance_id IS NOT NULL
			UNION ALL
			SELECT ts.accessory_instance_id FROM triple_cast_party_slots ts
			JOIN triple_cast_parties tp ON tp.id = ts.party_id WHERE tp.user_id = ? AND ts.accessory_instance_id IS NOT NULL
		) t GROUP BY accessory_instance_id`, accountID, accountID).Scan(&refs).Error
	for _, r := range refs {
		refCounts[r.ID] += r.Count
	}
	out := make([]protocol.IDataObjectUnion, 0, len(rows))
	for _, row := range rows {
		var effects []int64
		if len(row.EffectIDsMsgpack) > 0 {
			_ = msgpack.Unmarshal(row.EffectIDsMsgpack, &effects)
		}
		refCount := refCounts[row.ID]
		if row.ImportedReferenceCounting != nil {
			refCount = *row.ImportedReferenceCounting
		}
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Accessory{
			Id:                row.ID,
			AccessoryMasterId: row.AccessoryMasterID,
			Level:             row.Level,
			Locked:            row.Locked,
			AccessoryEffects:  effects,
			ReferenceCounting: refCount,
			IsFavorite:        row.Favorite,
		}})
	}
	return out, nil
}

// ChangePartyName renames a normal party.
func (s *PartyInboxService) ChangePartyName(ctx context.Context, accountID, partyID int64, name string) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || partyID <= 0 {
		return nil, piReject("party_not_found", 400)
	}
	if strings.TrimSpace(name) == "" {
		return nil, piReject("invalid_name", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		party, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID)
		if err != nil {
			return err
		}
		res := tx.WithContext(ctx).Exec(`UPDATE parties SET name = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0`, name, s.nowMs(), party.ID, accountID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return piReject("party_not_found", 400)
		}
		party.Name = name
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         []protocol.IDataObjectUnion{{Value: partyProtocol(party)}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PartyInboxService) validateNormalPartyEdit(ctx context.Context, tx *gorm.DB, accountID int64, party *piPartyRow, current []piPartySlotRow, payload *protocol.EditPartyPayload, recommended bool) (map[int64]int64, map[int64]*int64, map[int64]*int64, error) {
	if payload == nil || payload.PartySlots == nil {
		return nil, nil, nil, piReject("slot_set_mismatch", 400)
	}
	if recommended {
		if len(payload.PartySlots) != partySlotCount {
			return nil, nil, nil, piReject("slot_set_mismatch", 400)
		}
		if payload.SenseNotationMasterId != nil && *payload.SenseNotationMasterId <= 0 {
			return nil, nil, nil, piReject("invalid_sense_notation_master", 400)
		}
		if payload.MusicMasterId != nil && *payload.MusicMasterId <= 0 {
			return nil, nil, nil, piReject("invalid_music_master", 400)
		}
		md := s.masterDB()
		if md != nil && payload.SenseNotationMasterId != nil && md.SenseNotationMaster != nil {
			if _, ok := md.SenseNotationMaster.Find(*payload.SenseNotationMasterId); !ok {
				return nil, nil, nil, piReject("sense_notation_master_not_found", 400)
			}
		}
		if md != nil && payload.MusicMasterId != nil && md.MusicMaster != nil {
			musicRow, ok := md.MusicMaster.Find(*payload.MusicMasterId)
			if !ok {
				return nil, nil, nil, piReject("music_master_not_found", 400)
			}
			if payload.VocalVersion != nil {
				indexed := map[int32]bool{}
				if md.MusicVocalVersionMaster != nil {
					for _, v := range md.MusicVocalVersionMaster.All() {
						if v.MusicMasterId == *payload.MusicMasterId {
							indexed[v.VocalVersion] = true
						}
					}
				}
				for _, vv := range musicRow.VocalVersions {
					if vv != nil {
						indexed[vv.VocalVersion] = true
					}
				}
				if len(indexed) > 0 && !indexed[*payload.VocalVersion] {
					return nil, nil, nil, piReject("invalid_vocal_version", 400)
				}
			}
		}
	} else if len(current) != partySlotCount || len(payload.PartySlots) != partySlotCount {
		return nil, nil, nil, piReject("slot_set_mismatch", 400)
	}

	positions := map[int32]bool{}
	currentByProto := map[int64]piPartySlotRow{}
	for _, sl := range current {
		positions[sl.Position] = true
		currentByProto[sl.ProtocolObjectID] = sl
	}
	if !recommended {
		for p := int32(1); p <= partySlotCount; p++ {
			if !positions[p] {
				return nil, nil, nil, piReject("slot_set_mismatch", 400)
			}
		}
	}

	slotIDs := map[int64]bool{}
	charIDs := map[int64]bool{}
	posterIDs := map[int64]bool{}
	accessoryIDs := map[int64]bool{}
	for _, req := range payload.PartySlots {
		if req == nil {
			return nil, nil, nil, piReject("slot_set_mismatch", 400)
		}
		if slotIDs[req.UPartySlotId] {
			return nil, nil, nil, piReject("slot_set_mismatch", 400)
		}
		slotIDs[req.UPartySlotId] = true
		if _, ok := currentByProto[req.UPartySlotId]; !ok {
			if recommended {
				return nil, nil, nil, piReject("foreign_slot", 400)
			}
			return nil, nil, nil, piReject("foreign_slot", 400)
		}
		if req.UCharacterId <= 0 {
			return nil, nil, nil, piReject("character_not_owned", 400)
		}
		if charIDs[req.UCharacterId] {
			return nil, nil, nil, piReject("duplicate_character", 400)
		}
		charIDs[req.UCharacterId] = true
		if req.UPosterId != nil {
			if recommended && posterIDs[*req.UPosterId] {
				return nil, nil, nil, piReject("duplicate_poster", 400)
			}
			posterIDs[*req.UPosterId] = true
		}
		if req.UAccessoryId != nil {
			if recommended && accessoryIDs[*req.UAccessoryId] {
				return nil, nil, nil, piReject("duplicate_accessory", 400)
			}
			accessoryIDs[*req.UAccessoryId] = true
		}
		if int64(req.BonusAbilityEnableFlags)&^int64(protocol.BonusAbilityEnableFlags_All) != 0 {
			return nil, nil, nil, piReject("invalid_bonus_flags", 400)
		}
	}
	for id := range currentByProto {
		if !slotIDs[id] {
			return nil, nil, nil, piReject("slot_set_mismatch", 400)
		}
	}

	if payload.LeaderPosition != nil {
		if *payload.LeaderPosition < 1 || *payload.LeaderPosition > partySlotCount || !positions[*payload.LeaderPosition] {
			return nil, nil, nil, piReject("invalid_leader", 400)
		}
	}

	charInternal := map[int64]int64{}
	if len(charIDs) > 0 {
		keys := make([]int64, 0, len(charIDs))
		for k := range charIDs {
			keys = append(keys, k)
		}
		var rows []struct {
			ID               int64 `gorm:"column:id"`
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT id, protocol_object_id FROM character_instances WHERE user_id = ? AND protocol_object_id IN ?`, accountID, keys).Scan(&rows).Error; err != nil {
			return nil, nil, nil, err
		}
		for _, r := range rows {
			charInternal[r.ProtocolObjectID] = r.ID
		}
	}
	if len(charInternal) != len(charIDs) {
		return nil, nil, nil, piReject("character_not_owned", 400)
	}

	resolveOwned := func(table string, ids map[int64]bool, reason string) (map[int64]*int64, error) {
		out := map[int64]*int64{}
		if len(ids) == 0 {
			return out, nil
		}
		keys := make([]int64, 0, len(ids))
		for k := range ids {
			keys = append(keys, k)
		}
		var found []int64
		query := fmt.Sprintf("SELECT id FROM %s WHERE user_id = ? AND id IN ?", table)
		if err := tx.WithContext(ctx).Raw(query, accountID, keys).Scan(&found).Error; err != nil {
			return nil, err
		}
		for _, id := range found {
			v := id
			out[id] = &v
		}
		if len(out) != len(ids) {
			return nil, piReject(reason, 400)
		}
		return out, nil
	}
	posterMap, err := resolveOwned("poster_instances", posterIDs, "poster_not_owned")
	if err != nil {
		return nil, nil, nil, err
	}
	accMap, err := resolveOwned("accessory_instances", accessoryIDs, "accessory_not_owned")
	if err != nil {
		return nil, nil, nil, err
	}
	return charInternal, posterMap, accMap, nil
}

func (s *PartyInboxService) applyNormalPartyEdit(ctx context.Context, accountID, partyID int64, payload *protocol.EditPartyPayload, recommended bool) (*PartyInboxResult[*protocol.BooleanResult], error) {
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		var exists int64
		if err := tx.WithContext(ctx).Raw(`SELECT id FROM auth_accounts WHERE id = ?`, accountID).Scan(&exists).Error; err != nil || exists == 0 {
			if err != nil {
				return err
			}
			return piReject("party_not_found", 400)
		}
		party, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID)
		if err != nil {
			return err
		}
		beforeSlots, err := s.loadNormalPartySlots(ctx, tx, accountID, party.ID)
		if err != nil {
			return err
		}
		charInternal, posterInternal, accInternal, err := s.validateNormalPartyEdit(ctx, tx, accountID, party, beforeSlots, payload, recommended)
		if err != nil {
			return err
		}

		prevByProto := map[int64]piPartySlotRow{}
		for _, sl := range beforeSlots {
			prevByProto[sl.ProtocolObjectID] = sl
		}
		changedSlotCount := 0
		var affectedAccInternal []int64
		for _, req := range payload.PartySlots {
			before := prevByProto[req.UPartySlotId]
			var beforeAcc *int64 = before.AccessoryInstanceID
			afterAcc := accInternalPtr(accInternal, req.UAccessoryId)
			if !ptrInt64Eq(beforeAcc, afterAcc) {
				if beforeAcc != nil {
					affectedAccInternal = append(affectedAccInternal, *beforeAcc)
				}
				if afterAcc != nil {
					affectedAccInternal = append(affectedAccInternal, *afterAcc)
				}
			}
			bonusBefore := protocol.BonusAbilityEnableFlags(before.BonusAbilityEnableFlags)
			if before.CharacterProtocolID != req.UCharacterId ||
				!ptrInt64Eq(before.PosterInstanceID, req.UPosterId) ||
				!ptrInt64Eq(beforeAcc, req.UAccessoryId) ||
				bonusBefore != req.BonusAbilityEnableFlags {
				changedSlotCount++
			}
		}
		leaderChanged := payload.LeaderPosition != nil && *payload.LeaderPosition != party.LeaderPosition

		now := s.nowMs()
		if !recommended && changedSlotCount == 0 && !leaderChanged {
			updates, err := s.buildNormalPartyUpdates(ctx, tx, accountID, party, nil)
			if err != nil {
				return err
			}
			out = PartyInboxResult[*protocol.BooleanResult]{
				Payload:         &protocol.BooleanResult{IsSuccess: true},
				Updates:         updates,
				CompressUpdates: false,
			}
			return nil
		}

		for _, req := range payload.PartySlots {
			cid := charInternal[req.UCharacterId]
			pid := posterInternalPtr(posterInternal, req.UPosterId)
			aid := accInternalPtr(accInternal, req.UAccessoryId)
			if err := tx.WithContext(ctx).Exec(`
				UPDATE party_slots SET character_instance_id = ?, poster_instance_id = ?,
					accessory_instance_id = ?, bonus_ability_enable_flags = ?, revision = revision + 1
				WHERE party_id = ? AND protocol_object_id = ?`,
				cid, pid, aid, int64(req.BonusAbilityEnableFlags), party.ID, req.UPartySlotId).Error; err != nil {
				return err
			}
		}
		leaderPos := party.LeaderPosition
		if payload.LeaderPosition != nil {
			leaderPos = *payload.LeaderPosition
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE parties SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0`, leaderPos, now, party.ID, accountID).Error; err != nil {
			return err
		}
		party.LeaderPosition = leaderPos
		updates, err := s.buildNormalPartyUpdates(ctx, tx, accountID, party, affectedAccInternal)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         updates,
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func ptrInt64Eq(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func accInternalPtr(m map[int64]*int64, req *int64) *int64 {
	if req == nil {
		return nil
	}
	return m[*req]
}

func posterInternalPtr(m map[int64]*int64, req *int64) *int64 {
	if req == nil {
		return nil
	}
	return m[*req]
}

// EditParty applies a manual party edit (or recommended edit when recommended=true).
func (s *PartyInboxService) EditParty(ctx context.Context, accountID, partyID int64, payload *protocol.EditPartyPayload, recommended bool) (*PartyInboxResult[*protocol.BooleanResult], error) {
	return s.applyNormalPartyEdit(ctx, accountID, partyID, payload, recommended)
}

// CopyParty copies one normal party's slots, bonus flags, costumes, and leader to another.
func (s *PartyInboxService) CopyParty(ctx context.Context, accountID int64, srcOrder, destOrder int32) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if srcOrder < 0 || srcOrder >= normalPartyCount || destOrder < 0 || destOrder >= normalPartyCount {
		return nil, piReject("invalid_order", 400)
	}
	if srcOrder == destOrder {
		return nil, piReject("same_party", 400)
	}
	// C# provisions default characters and 12 normal parties (orders 0..11) at
	// account registration; ensure Go's deferred initialization has run first.
	if s.c != nil {
		if err := NewUserDataService(s.c).EnsureInitialized(ctx, accountID); err != nil {
			return nil, err
		}
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		first, second := srcOrder, destOrder
		if first > second {
			first, second = second, first
		}
		if _, err := s.loadNormalPartyByOrder(ctx, tx, accountID, first); err != nil {
			return err
		}
		if _, err := s.loadNormalPartyByOrder(ctx, tx, accountID, second); err != nil {
			return err
		}
		src, err := s.loadNormalPartyByOrder(ctx, tx, accountID, srcOrder)
		if err != nil {
			return err
		}
		dst, err := s.loadNormalPartyByOrder(ctx, tx, accountID, destOrder)
		if err != nil {
			return err
		}
		srcSlots, err := s.loadNormalPartySlots(ctx, tx, accountID, src.ID)
		if err != nil {
			return err
		}
		dstBefore, err := s.loadNormalPartySlots(ctx, tx, accountID, dst.ID)
		if err != nil {
			return err
		}
		if len(srcSlots) != partySlotCount || len(dstBefore) != partySlotCount {
			return piReject("slot_set_mismatch", 400)
		}
		srcByPos := map[int32]piPartySlotRow{}
		for _, sl := range srcSlots {
			srcByPos[sl.Position] = sl
		}
		var affectedAcc []int64
		for _, d := range dstBefore {
			srcSlot, ok := srcByPos[d.Position]
			if !ok {
				return piReject("slot_set_mismatch", 400)
			}
			if d.AccessoryInstanceID != nil {
				affectedAcc = append(affectedAcc, *d.AccessoryInstanceID)
			}
			if srcSlot.AccessoryInstanceID != nil {
				affectedAcc = append(affectedAcc, *srcSlot.AccessoryInstanceID)
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE party_slots SET character_instance_id = ?, poster_instance_id = ?,
					accessory_instance_id = ?, costume_master_id = ?, bonus_ability_enable_flags = ?,
					revision = revision + 1
				WHERE party_id = ? AND position = ?`,
				srcSlot.CharacterInstanceID, srcSlot.PosterInstanceID, srcSlot.AccessoryInstanceID,
				srcSlot.CostumeMasterID, srcSlot.BonusAbilityEnableFlags, dst.ID, d.Position).Error; err != nil {
				return err
			}
		}
		now := s.nowMs()
		if err := tx.WithContext(ctx).Exec(`UPDATE parties SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0`, src.LeaderPosition, now, dst.ID, accountID).Error; err != nil {
			return err
		}
		dst.LeaderPosition = src.LeaderPosition
		updates, err := s.buildNormalPartyUpdates(ctx, tx, accountID, dst, affectedAcc)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         updates,
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func validatePositionSet(current []piPartySlotRow, requested []*protocol.EditPositionSlotPayload) (map[int64]int32, error) {
	if len(current) != partySlotCount || len(requested) != partySlotCount {
		return nil, piReject("slot_set_mismatch", 400)
	}
	currentPos := map[int32]bool{}
	currentIDs := map[int64]bool{}
	for _, sl := range current {
		if currentPos[sl.Position] || sl.Position < 1 || sl.Position > partySlotCount {
			return nil, piReject("slot_set_mismatch", 400)
		}
		currentPos[sl.Position] = true
		currentIDs[sl.ProtocolObjectID] = true
	}
	seenIDs := map[int64]bool{}
	positions := map[int32]int{}
	out := make(map[int64]int32, len(requested))
	for _, req := range requested {
		if req == nil || seenIDs[req.UPartySlotId] {
			return nil, piReject("slot_set_mismatch", 400)
		}
		seenIDs[req.UPartySlotId] = true
		if !currentIDs[req.UPartySlotId] {
			return nil, piReject("foreign_slot", 400)
		}
		if req.Position < 1 || req.Position > partySlotCount {
			return nil, piReject("invalid_position", 400)
		}
		positions[req.Position]++
		out[req.UPartySlotId] = req.Position
	}
	for p := int32(1); p <= partySlotCount; p++ {
		if positions[p] != 1 {
			return nil, piReject("invalid_position", 400)
		}
	}
	return out, nil
}

// EditPartyPosition updates slot positions after full permutation validation.
func (s *PartyInboxService) EditPartyPosition(ctx context.Context, accountID, partyID int64, slots []*protocol.EditPositionSlotPayload) (*PartyInboxResult[*protocol.BooleanResult], error) {
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		party, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID)
		if err != nil {
			return err
		}
		before, err := s.loadNormalPartySlots(ctx, tx, accountID, party.ID)
		if err != nil {
			return err
		}
		positions, err := validatePositionSet(before, slots)
		if err != nil {
			return err
		}
		now := s.nowMs()
		caseSQL, caseArgs := buildPositionCaseSQL(positions)
		if err := tx.WithContext(ctx).Exec(
			`UPDATE party_slots SET position = CASE protocol_object_id `+caseSQL+` END, revision = revision + 1 WHERE party_id = ?`,
			append(caseArgs, party.ID)...,
		).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE parties SET updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ? AND party_type = 0`,
			now, party.ID, accountID).Error; err != nil {
			return err
		}
		updates, err := s.buildNormalPartyUpdates(ctx, tx, accountID, party, nil)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         updates,
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetPartyLeader updates the normal party's leader position.
func (s *PartyInboxService) SetPartyLeader(ctx context.Context, accountID, partyID int64, leaderPosition int32) (*PartyInboxResult[*protocol.BooleanResult], error) {
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		party, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID)
		if err != nil {
			return err
		}
		if leaderPosition < 1 || leaderPosition > partySlotCount {
			return piReject("invalid_leader", 400)
		}
		var occupied int64
		if err := tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM party_slots WHERE party_id = ? AND position = ?`, party.ID, leaderPosition).Scan(&occupied).Error; err != nil {
			return err
		}
		if occupied != 1 {
			return piReject("invalid_leader", 400)
		}
		res := tx.WithContext(ctx).Exec(`UPDATE parties SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND party_type = 0`, leaderPosition, s.nowMs(), party.ID, accountID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return piReject("party_not_found", 400)
		}
		party.LeaderPosition = leaderPosition
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         []protocol.IDataObjectUnion{{Value: partyProtocol(party)}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetMultiParty sets the user's multi-party preference to the given normal party.
func (s *PartyInboxService) SetMultiParty(ctx context.Context, accountID, partyID int64) (*PartyInboxResult[*protocol.BooleanResult], error) {
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		if _, err := s.findNormalPartyForUpdate(ctx, tx, accountID, partyID); err != nil {
			return err
		}
		now := s.nowMs()
		res := tx.WithContext(ctx).Exec(`UPDATE user_preferences SET multi_party_id = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
			partyID, now, accountID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return piReject("party_not_found", 400)
		}
		var row struct {
			ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
			BirthDate        *int64 `gorm:"column:birth_date"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT pref.protocol_object_id, up.birth_date
			FROM user_preferences pref
			JOIN user_profiles up ON up.user_id = pref.user_id
			WHERE pref.user_id = ?`, accountID).Scan(&row).Error; err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.UserPreference{
				Id:           row.ProtocolObjectID,
				MultiPartyId: partyID,
				BirthDate:    piTimePtr(row.BirthDate),
			}}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// --- TripleCast parties ---

func (s *PartyInboxService) ensureTripleCastParties(ctx context.Context, tx *gorm.DB, accountID int64, now int64) error {
	var chars []struct {
		ID               int64 `gorm:"column:id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id FROM character_instances
		WHERE user_id = ? ORDER BY character_master_id, protocol_object_id`, accountID).Scan(&chars).Error; err != nil {
		return err
	}
	if len(chars) == 0 {
		return piReject("triple_cast_characters_missing", 400)
	}
	type tcPartyBrief struct {
		ID         int64 `gorm:"column:id"`
		PartyOrder int32 `gorm:"column:party_order"`
	}
	var parties []tcPartyBrief
	if err := tx.WithContext(ctx).Raw(`SELECT id, party_order FROM triple_cast_parties WHERE user_id = ?`, accountID).Scan(&parties).Error; err != nil {
		return err
	}
	existingByOrder := map[int32]int64{}
	for _, p := range parties {
		existingByOrder[p.PartyOrder] = p.ID
	}
	type tcSlotBrief struct {
		PartyID  int64 `gorm:"column:party_id"`
		Position int32 `gorm:"column:position"`
	}
	var existingSlots []tcSlotBrief
	if err := tx.WithContext(ctx).Raw(`
		SELECT ts.party_id, ts.position FROM triple_cast_party_slots ts
		JOIN triple_cast_parties tp ON tp.id = ts.party_id WHERE tp.user_id = ?`, accountID).Scan(&existingSlots).Error; err != nil {
		return err
	}
	occupied := map[int64]map[int32]bool{}
	for _, sl := range existingSlots {
		if occupied[sl.PartyID] == nil {
			occupied[sl.PartyID] = map[int32]bool{}
		}
		occupied[sl.PartyID][sl.Position] = true
	}

	missingPartyOrders := []int32{}
	missingSlotCount := 0
	for order := int32(0); order < tripleCastPartyCount; order++ {
		pid, ok := existingByOrder[order]
		if !ok {
			missingPartyOrders = append(missingPartyOrders, order)
			missingSlotCount += partySlotCount
			continue
		}
		for pos := int32(1); pos <= partySlotCount; pos++ {
			if !occupied[pid][pos] {
				missingSlotCount++
			}
		}
	}
	totalIDs := len(missingPartyOrders) + missingSlotCount
	ids, err := allocatePIProtocolIDs(tx, totalIDs)
	if err != nil {
		return err
	}
	idIdx := 0
	for _, order := range missingPartyOrders {
		protoID := ids[idIdx]
		idIdx++
		name := fmt.Sprintf("グループ%d", order+1)
		var pid int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO triple_cast_parties (user_id, protocol_object_id, party_order, name, leader_position, created_at, updated_at, revision)
			VALUES (?, ?, ?, ?, 1, ?, ?, 1) RETURNING id`,
			accountID, protoID, order, name, now, now).Scan(&pid).Error; err != nil {
			return err
		}
		existingByOrder[order] = pid
	}
	for order := int32(0); order < tripleCastPartyCount; order++ {
		pid := existingByOrder[order]
		for pos := int32(1); pos <= partySlotCount; pos++ {
			if occupied[pid][pos] {
				continue
			}
			slotProtoID := ids[idIdx]
			idIdx++
			charID := chars[(int(order)*5+int(pos)-1)%len(chars)].ID
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_party_slots (party_id, protocol_object_id, position, character_instance_id, bonus_ability_enable_flags, created_at, updated_at, revision)
				VALUES (?, ?, ?, ?, 0, ?, ?, 1)`,
				pid, slotProtoID, pos, charID, now, now).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *PartyInboxService) loadTripleCastParty(ctx context.Context, tx *gorm.DB, accountID int64, partyOrder int32, forUpdate bool) (*piPartyRow, []piPartySlotRow, error) {
	lockSQL := ""
	if forUpdate {
		lockSQL = " FOR UPDATE"
	}
	var party piPartyRow
	err := tx.WithContext(ctx).Raw(`
		SELECT id, user_id, protocol_object_id, 0 AS party_type, party_order AS slot_index, name, leader_position
		FROM triple_cast_parties WHERE user_id = ? AND party_order = ?`+lockSQL, accountID, partyOrder).Scan(&party).Error
	if err != nil {
		return nil, nil, err
	}
	if party.ID <= 0 {
		return nil, nil, piReject("party_not_found", 400)
	}
	var slots []piPartySlotRow
	err = tx.WithContext(ctx).Raw(`
		SELECT ts.id AS internal_slot_id, ts.protocol_object_id, ts.position, ts.character_instance_id,
		       COALESCE(c.protocol_object_id, 0) AS character_protocol_id,
		       ts.poster_instance_id, ts.accessory_instance_id, NULL::bigint AS costume_master_id,
		       COALESCE(ts.bonus_ability_enable_flags, 0) AS bonus_ability_enable_flags
		FROM triple_cast_party_slots ts
		JOIN character_instances c ON c.id = ts.character_instance_id AND c.user_id = ?
		WHERE ts.party_id = ?
		ORDER BY ts.position`, accountID, party.ID).Scan(&slots).Error
	if err != nil {
		return nil, nil, err
	}
	return &party, slots, nil
}

func (s *PartyInboxService) buildTripleCastPartyUpdates(party *piPartyRow, slots []piPartySlotRow) []protocol.IDataObjectUnion {
	out := []protocol.IDataObjectUnion{{Value: &protocol.TripleCastParty{
		Id:             party.ProtocolObjectID,
		Order:          party.SlotIndex,
		Name:           party.Name,
		LeaderPosition: party.LeaderPosition,
	}}}
	sorted := append([]piPartySlotRow(nil), slots...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Position < sorted[j].Position })
	for i := range sorted {
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.TripleCastPartySlot{
			Id:                      sorted[i].ProtocolObjectID,
			PartyId:                 party.ProtocolObjectID,
			Position:                sorted[i].Position,
			CharacterId:             sorted[i].CharacterProtocolID,
			PosterId:                sorted[i].PosterInstanceID,
			AccessoryId:             sorted[i].AccessoryInstanceID,
			BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(sorted[i].BonusAbilityEnableFlags),
		}})
	}
	return out
}

func validateTripleCastOrder(accountID int64, partyOrder int32) error {
	if accountID <= 0 || partyOrder < 0 || partyOrder >= tripleCastPartyCount {
		return piReject("invalid_order", 400)
	}
	return nil
}

// TripleCastEditParty applies a full 5-slot edit to a TripleCast party.
func (s *PartyInboxService) TripleCastEditParty(ctx context.Context, accountID int64, partyOrder int32, payload *protocol.EditPartyPayload) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if payload == nil || payload.PartySlots == nil || len(payload.PartySlots) != partySlotCount {
		return nil, piReject("slot_set_mismatch", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if err := s.ensureTripleCastParties(ctx, tx, accountID, now); err != nil {
			return err
		}
		party, before, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, true)
		if err != nil {
			return err
		}
		currentByProto := map[int64]piPartySlotRow{}
		positions := map[int32]bool{}
		for _, sl := range before {
			currentByProto[sl.ProtocolObjectID] = sl
			positions[sl.Position] = true
		}
		seenSlots := map[int64]bool{}
		charIDs := map[int64]bool{}
		posterIDs := map[int64]bool{}
		accIDs := map[int64]bool{}
		for _, req := range payload.PartySlots {
			if req == nil || seenSlots[req.UPartySlotId] {
				return piReject("slot_set_mismatch", 400)
			}
			seenSlots[req.UPartySlotId] = true
			if _, ok := currentByProto[req.UPartySlotId]; !ok {
				return piReject("foreign_slot", 400)
			}
			if req.UCharacterId <= 0 {
				return piReject("character_not_owned", 400)
			}
			charIDs[req.UCharacterId] = true
			if req.UPosterId != nil {
				if posterIDs[*req.UPosterId] {
					return piReject("duplicate_poster", 400)
				}
				posterIDs[*req.UPosterId] = true
			}
			if req.UAccessoryId != nil {
				if accIDs[*req.UAccessoryId] {
					return piReject("duplicate_accessory", 400)
				}
				accIDs[*req.UAccessoryId] = true
			}
			if int64(req.BonusAbilityEnableFlags)&^int64(protocol.BonusAbilityEnableFlags_All) != 0 {
				return piReject("invalid_bonus_flags", 400)
			}
		}
		if len(charIDs) != partySlotCount {
			return piReject("duplicate_character", 400)
		}
		if payload.LeaderPosition != nil && (*payload.LeaderPosition < 1 || *payload.LeaderPosition > partySlotCount || !positions[*payload.LeaderPosition]) {
			return piReject("invalid_leader", 400)
		}

		charMap := map[int64]int64{}
		keys := make([]int64, 0, len(charIDs))
		for k := range charIDs {
			keys = append(keys, k)
		}
		var charRows []struct {
			ID               int64 `gorm:"column:id"`
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT id, protocol_object_id FROM character_instances WHERE user_id = ? AND protocol_object_id IN ?`, accountID, keys).Scan(&charRows).Error; err != nil {
			return err
		}
		for _, r := range charRows {
			charMap[r.ProtocolObjectID] = r.ID
		}
		if len(charMap) != len(charIDs) {
			return piReject("character_not_owned", 400)
		}
		checkOwned := func(table string, idSet map[int64]bool, reason string) error {
			if len(idSet) == 0 {
				return nil
			}
			ks := make([]int64, 0, len(idSet))
			for k := range idSet {
				ks = append(ks, k)
			}
			var cnt int64
			if err := tx.WithContext(ctx).Raw(fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE user_id = ? AND id IN ?`, table), accountID, ks).Scan(&cnt).Error; err != nil {
				return err
			}
			if int(cnt) != len(idSet) {
				return piReject(reason, 400)
			}
			return nil
		}
		if err := checkOwned("poster_instances", posterIDs, "poster_not_owned"); err != nil {
			return err
		}
		if err := checkOwned("accessory_instances", accIDs, "accessory_not_owned"); err != nil {
			return err
		}

		for _, req := range payload.PartySlots {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE triple_cast_party_slots SET character_instance_id = ?, poster_instance_id = ?,
					accessory_instance_id = ?, bonus_ability_enable_flags = ?, updated_at = ?, revision = revision + 1
				WHERE party_id = ? AND protocol_object_id = ?`,
				charMap[req.UCharacterId], req.UPosterId, req.UAccessoryId, int64(req.BonusAbilityEnableFlags), now, party.ID, req.UPartySlotId).Error; err != nil {
				return err
			}
		}
		leaderPos := party.LeaderPosition
		if payload.LeaderPosition != nil {
			leaderPos = *payload.LeaderPosition
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE triple_cast_parties SET leader_position = ?, updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ?`,
			leaderPos, now, party.ID, accountID).Error; err != nil {
			return err
		}
		_, after, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, false)
		if err != nil {
			return err
		}
		party.LeaderPosition = leaderPos
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         s.buildTripleCastPartyUpdates(party, after),
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TripleCastEditBasic assigns a TripleCast party order to one of the three group slots.
func (s *PartyInboxService) TripleCastEditBasic(ctx context.Context, accountID int64, partyOrder int32, groupOrder protocol.TripleCastGroupOrder) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if groupOrder < protocol.TripleCastGroupOrder_First || groupOrder > protocol.TripleCastGroupOrder_Third {
		return nil, piReject("invalid_order", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		var cnt int64
		if err := tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM triple_cast_parties WHERE user_id = ? AND party_order = ?`, accountID, partyOrder).Scan(&cnt).Error; err != nil {
			return err
		}
		if cnt == 0 {
			return piReject("party_not_found", 400)
		}
		var row struct {
			ProtocolObjectID   int64  `gorm:"column:protocol_object_id"`
			StarEnrollCount    int32  `gorm:"column:star_enroll_count"`
			DaiStarEnrollCount int32  `gorm:"column:dai_star_enroll_count"`
			CurrentClassType   int32  `gorm:"column:current_class_type"`
			BestClassType      int32  `gorm:"column:best_class_type"`
			LastSeasonID       *int64 `gorm:"column:last_joined_triple_cast_season_master_id"`
			Order1             *int32 `gorm:"column:party_order_1"`
			Order2             *int32 `gorm:"column:party_order_2"`
			Order3             *int32 `gorm:"column:party_order_3"`
		}
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(`
			SELECT protocol_object_id, star_enroll_count, dai_star_enroll_count, current_class_type, best_class_type,
			       last_joined_triple_cast_season_master_id, party_order_1, party_order_2, party_order_3
			FROM triple_cast_user_basics WHERE user_id = ? FOR UPDATE`, accountID).Scan(&row).Error
		if err != nil {
			return err
		}
		if row.ProtocolObjectID == 0 {
			return piReject("triple_cast_basic_not_found", 400)
		}
		orders := []*int32{row.Order1, row.Order2, row.Order3}
		target := int(groupOrder)
		for i := 0; i < 3; i++ {
			if i != target && orders[i] != nil && *orders[i] == partyOrder {
				orders[i] = nil
			}
		}
		v := partyOrder
		orders[target] = &v
		now := s.nowMs()
		if err := tx.WithContext(ctx).Exec(`
			UPDATE triple_cast_user_basics SET party_order_1 = ?, party_order_2 = ?, party_order_3 = ?,
				updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
			orders[0], orders[1], orders[2], now, accountID).Error; err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.TripleCastBasic{
				Id:                                 row.ProtocolObjectID,
				StarEnrollCount:                    row.StarEnrollCount,
				DaiStarEnrollCount:                 row.DaiStarEnrollCount,
				CurrentClassType:                   protocol.LeagueClassTypes(row.CurrentClassType),
				BestClassType:                      protocol.LeagueClassTypes(row.BestClassType),
				LastJoinedTripleCastSeasonMasterId: row.LastSeasonID,
				PartyOrder1:                        orders[0],
				PartyOrder2:                        orders[1],
				PartyOrder3:                        orders[2],
			}}},
			CompressUpdates: false,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TripleCastEditSlotPosition updates TripleCast party slot positions.
func (s *PartyInboxService) TripleCastEditSlotPosition(ctx context.Context, accountID int64, partyOrder int32, slots []*protocol.EditPositionSlotPayload) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if slots == nil {
		return nil, piReject("slot_set_mismatch", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if err := s.ensureTripleCastParties(ctx, tx, accountID, now); err != nil {
			return err
		}
		party, before, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, true)
		if err != nil {
			return err
		}
		positions, err := validatePositionSet(before, slots)
		if err != nil {
			return err
		}
		caseSQL, caseArgs := buildPositionCaseSQL(positions)
		if err := tx.WithContext(ctx).Exec(
			`UPDATE triple_cast_party_slots SET position = CASE protocol_object_id `+caseSQL+` END, updated_at = ?, revision = revision + 1 WHERE party_id = ?`,
			append(append([]any{}, caseArgs...), now, party.ID)...,
		).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE triple_cast_parties SET updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ?`,
			now, party.ID, accountID).Error; err != nil {
			return err
		}
		_, after, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, false)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload:         &protocol.BooleanResult{IsSuccess: true},
			Updates:         s.buildTripleCastPartyUpdates(party, after),
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TripleCastSetLeaderPosition sets a TripleCast party's leader position.
func (s *PartyInboxService) TripleCastSetLeaderPosition(ctx context.Context, accountID int64, partyOrder, leaderPosition int32) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if leaderPosition < 1 || leaderPosition > partySlotCount {
		return nil, piReject("invalid_leader", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if err := s.ensureTripleCastParties(ctx, tx, accountID, now); err != nil {
			return err
		}
		party, before, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, true)
		if err != nil {
			return err
		}
		found := false
		for _, sl := range before {
			if sl.Position == leaderPosition {
				found = true
				break
			}
		}
		if !found {
			return piReject("invalid_leader", 400)
		}
		res := tx.WithContext(ctx).Exec(`UPDATE triple_cast_parties SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ?`, leaderPosition, now, party.ID, accountID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return piReject("invalid_leader", 400)
		}
		party.LeaderPosition = leaderPosition
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.TripleCastParty{
				Id:             party.ProtocolObjectID,
				Order:          party.SlotIndex,
				Name:           party.Name,
				LeaderPosition: leaderPosition,
			}}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TripleCastChangeName renames a TripleCast party.
func (s *PartyInboxService) TripleCastChangeName(ctx context.Context, accountID int64, partyOrder int32, name string) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if err := validateTripleCastOrder(accountID, partyOrder); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, piReject("invalid_name", 400)
	}
	// TripleCastPartyInitializer needs owned characters; C# accounts receive the
	// default character roster at registration.
	if s.c != nil {
		if err := NewUserDataService(s.c).EnsureInitialized(ctx, accountID); err != nil {
			return nil, err
		}
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if err := s.ensureTripleCastParties(ctx, tx, accountID, now); err != nil {
			return err
		}
		res := tx.WithContext(ctx).Exec(`UPDATE triple_cast_parties SET name = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND party_order = ?`, name, now, accountID, partyOrder)
		if res.Error != nil {
			return res.Error
		}
		party, _, err := s.loadTripleCastParty(ctx, tx, accountID, partyOrder, false)
		if err != nil {
			return err
		}
		party.Name = name
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.TripleCastParty{
				Id:             party.ProtocolObjectID,
				Order:          party.SlotIndex,
				Name:           party.Name,
				LeaderPosition: party.LeaderPosition,
			}}},
			CompressUpdates: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Lessons ---

type piCharacterRow struct {
	ID                           int64  `gorm:"column:id"`
	ProtocolObjectID             int64  `gorm:"column:protocol_object_id"`
	CharacterMasterID            int64  `gorm:"column:character_master_id"`
	CharacterBaseID              *int64 `gorm:"column:character_base_id"`
	CharacterBaseMasterID        *int64 `gorm:"column:character_base_master_id"`
	CostumeMasterID              *int64 `gorm:"column:costume_master_id"`
	Level                        int32  `gorm:"column:level"`
	StarRank                     int32  `gorm:"column:star_rank"`
	TotalStarPoint               int64  `gorm:"column:total_star_point"`
	KeyMissionLevel              int32  `gorm:"column:key_mission_level"`
	PortalCharacterID            int64  `gorm:"column:portal_character_id"`
	PortalDisplayAwakeningStatus bool   `gorm:"column:portal_display_awakening_status"`
}

func (s *PartyInboxService) loadCharacterBaseRows(ctx context.Context, tx *gorm.DB, accountID, baseMasterID int64) ([]piCharacterRow, error) {
	var rows []piCharacterRow
	err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, character_master_id, character_base_id,
		       character_base_master_id, costume_master_id, level, star_rank,
		       total_star_point, key_mission_level, portal_character_id, portal_display_awakening_status
		FROM character_instances WHERE user_id = ? AND character_base_master_id = ?
		ORDER BY id`, accountID, baseMasterID).Scan(&rows).Error
	return rows, err
}

func representsCharacterBase(row piCharacterRow, baseMasterID int64, md *protocol.MasterDatabase) bool {
	if row.CharacterBaseMasterID != nil && *row.CharacterBaseMasterID == baseMasterID {
		return true
	}
	if md != nil && md.CharacterMaster != nil {
		if cm, ok := md.CharacterMaster.Find(row.CharacterMasterID); ok && cm.SecondaryCharacterBaseMasterId != nil {
			return *cm.SecondaryCharacterBaseMasterId == baseMasterID
		}
	}
	return false
}

func lessonSlotCountForStarRank(starRank int32) int32 {
	switch {
	case starRank <= 4:
		return 1
	case starRank <= 14:
		return 2
	case starRank <= 24:
		return 3
	case starRank <= 34:
		return 4
	default:
		return 5
	}
}

func resolveLessonLeader(stored int32, occupied []int32) int32 {
	valid := map[int32]bool{}
	for _, p := range occupied {
		if p >= 1 && p <= 5 {
			valid[p] = true
		}
	}
	if valid[stored] {
		return stored
	}
	for p := int32(1); p <= 5; p++ {
		if valid[p] {
			return p
		}
	}
	return 0
}

func (s *PartyInboxService) loadLessonState(ctx context.Context, tx *gorm.DB, accountID, baseMasterID int64) (*protocol.CharacterLesson, bool, error) {
	var lessonRow struct {
		BestScore               int64 `gorm:"column:best_score"`
		LeaderPosition          int32 `gorm:"column:leader_position"`
		RewardReceivedHighScore int64 `gorm:"column:reward_received_high_score"`
	}
	res := tx.WithContext(ctx).Raw(`
		SELECT best_score, leader_position, reward_received_high_score
		FROM user_character_lessons WHERE user_id = ? AND character_base_master_id = ?`,
		accountID, baseMasterID).Scan(&lessonRow)
	if res.Error != nil {
		return nil, false, res.Error
	}
	exists := res.RowsAffected > 0
	byPos := map[int32]*int64{}
	if exists {
		var slotRows []struct {
			Position         int32  `gorm:"column:position"`
			CharacterProtoID *int64 `gorm:"column:character_protocol_id"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT s.position, c.protocol_object_id AS character_protocol_id
			FROM user_character_lesson_slots s
			LEFT JOIN character_instances c ON c.id = s.character_instance_id AND c.user_id = s.user_id
			WHERE s.user_id = ? AND s.character_base_master_id = ?`,
			accountID, baseMasterID).Scan(&slotRows).Error; err != nil {
			return nil, false, err
		}
		for _, r := range slotRows {
			byPos[r.Position] = r.CharacterProtoID
		}
	}
	slots := make([]*protocol.CharacterLessonSlot, 0, 5)
	occupied := []int32{}
	for pos := int32(1); pos <= 5; pos++ {
		cid := byPos[pos]
		if cid != nil && *cid > 0 {
			v := *cid
			cid = &v
			occupied = append(occupied, pos)
		} else {
			cid = nil
		}
		slots = append(slots, &protocol.CharacterLessonSlot{Position: pos, SetCharacterId: cid})
	}
	return &protocol.CharacterLesson{
		CharacterBaseMasterId:   baseMasterID,
		SetCharacters:           slots,
		BestScore:               lessonRow.BestScore,
		LeaderPosition:          resolveLessonLeader(lessonRow.LeaderPosition, occupied),
		RewardReceivedHighScore: lessonRow.RewardReceivedHighScore,
	}, exists, nil
}

func (s *PartyInboxService) ensureLessonPartySlots(ctx context.Context, tx *gorm.DB, accountID, baseMasterID, defaultInstanceID int64, now int64) error {
	res := tx.WithContext(ctx).Exec(`
		INSERT INTO user_character_lessons (user_id, character_base_master_id, best_score, leader_position, reward_received_high_score, created_at, updated_at, revision)
		VALUES (?, ?, 0, 1, 0, ?, ?, 1)
		ON CONFLICT (user_id, character_base_master_id) DO NOTHING`, accountID, baseMasterID, now, now)
	if res.Error != nil {
		return res.Error
	}
	for pos := int32(1); pos <= 5; pos++ {
		var cid *int64
		if pos == 1 {
			v := defaultInstanceID
			cid = &v
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO user_character_lesson_slots (user_id, character_base_master_id, position, character_instance_id, updated_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (user_id, character_base_master_id, position) DO NOTHING`,
			accountID, baseMasterID, pos, cid, now).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *PartyInboxService) validateLessonBaseMaster(baseMasterID int64) error {
	md := s.masterDB()
	if md != nil && md.CharacterBaseMaster != nil {
		if _, ok := md.CharacterBaseMaster.Find(baseMasterID); !ok {
			return piReject("character_base_master_not_found", 404)
		}
	}
	return nil
}

// CreateLessonParty creates or backfills a character lesson party without overwriting edited slots.
func (s *PartyInboxService) CreateLessonParty(ctx context.Context, accountID, baseMasterID int64) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || baseMasterID <= 0 {
		return nil, piReject("invalid_character_base_master_id", 400)
	}
	if err := s.validateLessonBaseMaster(baseMasterID); err != nil {
		return nil, err
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		state, exists, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		var fallbackID *int64
		for _, slot := range state.SetCharacters {
			if slot.SetCharacterId != nil {
				var internalID int64
				if err := tx.WithContext(ctx).Raw(`SELECT id FROM character_instances WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`,
					accountID, *slot.SetCharacterId).Scan(&internalID).Error; err != nil {
					return err
				}
				if internalID > 0 {
					fallbackID = &internalID
					break
				}
			}
		}
		if fallbackID == nil || !exists {
			var selected []struct{ ID int64 }
			if err := tx.WithContext(ctx).Raw(`SELECT id FROM character_instances WHERE user_id = ? AND character_base_master_id = ?
				ORDER BY character_master_id, protocol_object_id LIMIT 1`, accountID, baseMasterID).Scan(&selected).Error; err != nil {
				return err
			}
			if len(selected) == 0 {
				return piReject("no_owned_character_for_base", 400)
			}
			fallbackID = &selected[0].ID
		}
		if err := s.ensureLessonPartySlots(ctx, tx, accountID, baseMasterID, *fallbackID, now); err != nil {
			return err
		}
		updated, _, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: updated}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetLessonParty sets unlocked character lesson slots with full ownership and leader validation.
func (s *PartyInboxService) SetLessonParty(ctx context.Context, accountID, baseMasterID int64, payload *protocol.SetLessonPartyPayload) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, piReject("invalid_account", 400)
	}
	if err := s.validateLessonBaseMaster(baseMasterID); err != nil {
		return nil, err
	}
	if payload == nil || payload.Slots == nil {
		return nil, piReject("lesson_party_slots_missing", 400)
	}
	slots := payload.Slots
	orders := map[int32]bool{}
	charProtoIDs := map[int64]bool{}
	for _, sl := range slots {
		if sl == nil || sl.CharacterId <= 0 {
			return nil, piReject("lesson_party_character_id_invalid", 400)
		}
		if orders[sl.Order] {
			return nil, piReject("lesson_party_position_duplicated", 400)
		}
		orders[sl.Order] = true
		if charProtoIDs[sl.CharacterId] {
			return nil, piReject("lesson_party_character_duplicated", 400)
		}
		charProtoIDs[sl.CharacterId] = true
	}

	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		baseRows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		if len(baseRows) == 0 {
			return piReject("no_owned_character_for_base", 400)
		}
		maxStarRank := int32(0)
		for _, r := range baseRows {
			if r.StarRank > maxStarRank {
				maxStarRank = r.StarRank
			}
		}
		unlockedCount := lessonSlotCountForStarRank(maxStarRank)
		if int32(len(slots)) > unlockedCount {
			return piReject("lesson_party_position_locked", 400)
		}
		for _, sl := range slots {
			if sl.Order < 1 || sl.Order > unlockedCount {
				return piReject("lesson_party_position_locked", 400)
			}
		}
		ownedByProto := map[int64]piCharacterRow{}
		for _, r := range baseRows {
			ownedByProto[r.ProtocolObjectID] = r
		}
		if len(charProtoIDs) > 0 {
			ids := make([]int64, 0, len(charProtoIDs))
			for id := range charProtoIDs {
				ids = append(ids, id)
			}
			var extra []piCharacterRow
			if err := tx.WithContext(ctx).Raw(`
				SELECT id, protocol_object_id, character_master_id, character_base_id,
				       character_base_master_id, costume_master_id, level, star_rank,
				       total_star_point, key_mission_level, portal_character_id, portal_display_awakening_status
				FROM character_instances WHERE user_id = ? AND protocol_object_id IN ?`, accountID, ids).Scan(&extra).Error; err != nil {
				return err
			}
			for _, r := range extra {
				ownedByProto[r.ProtocolObjectID] = r
			}
		}
		md := s.masterDB()
		hasTarget := false
		for _, sl := range slots {
			row, ok := ownedByProto[sl.CharacterId]
			if !ok {
				return piReject("lesson_party_character_not_owned", 400)
			}
			if representsCharacterBase(row, baseMasterID, md) {
				hasTarget = true
			}
		}
		if !hasTarget {
			return piReject("lesson_target_character_missing", 400)
		}

		_, exists, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		if !exists {
			var defaultID int64
			for _, r := range baseRows {
				if representsCharacterBase(r, baseMasterID, md) {
					defaultID = r.ID
					break
				}
			}
			if err := s.ensureLessonPartySlots(ctx, tx, accountID, baseMasterID, defaultID, now); err != nil {
				return err
			}
		}

		replaceMap := map[int32]int64{}
		for _, sl := range slots {
			replaceMap[sl.Order] = ownedByProto[sl.CharacterId].ID
		}
		changed := false
		for pos := int32(1); pos <= unlockedCount; pos++ {
			var wanted *int64
			if id, ok := replaceMap[pos]; ok {
				v := id
				wanted = &v
			}
			var currentID *int64
			err := tx.WithContext(ctx).Raw(`SELECT character_instance_id FROM user_character_lesson_slots
				WHERE user_id = ? AND character_base_master_id = ? AND position = ?`, accountID, baseMasterID, pos).Scan(&currentID).Error
			if err != nil {
				return err
			}
			if !ptrInt64Eq(currentID, wanted) {
				changed = true
			}
			if err := tx.WithContext(ctx).Exec(`UPDATE user_character_lesson_slots SET character_instance_id = ?, updated_at = ?
				WHERE user_id = ? AND character_base_master_id = ? AND position = ?`, wanted, now, accountID, baseMasterID, pos).Error; err != nil {
				return err
			}
		}
		if changed {
			if err := tx.WithContext(ctx).Exec(`UPDATE user_character_lessons SET updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND character_base_master_id = ?`, now, accountID, baseMasterID).Error; err != nil {
				return err
			}
		}
		updated, _, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: updated}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetLessonPartyLeader updates the leader position of a character lesson party.
func (s *PartyInboxService) SetLessonPartyLeader(ctx context.Context, accountID, baseMasterID int64, leaderPosition int32) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, piReject("invalid_account", 400)
	}
	if err := s.validateLessonBaseMaster(baseMasterID); err != nil {
		return nil, err
	}
	if leaderPosition < 1 || leaderPosition > 5 {
		return nil, piReject("lesson_leader_position_invalid", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		_, exists, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		if !exists {
			return piReject("lesson_party_not_found", 404)
		}
		var occupied int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT COUNT(*) FROM user_character_lesson_slots s
			JOIN character_instances c ON c.id = s.character_instance_id AND c.user_id = s.user_id
			WHERE s.user_id = ? AND s.character_base_master_id = ? AND s.position = ?`,
			accountID, baseMasterID, leaderPosition).Scan(&occupied).Error; err != nil {
			return err
		}
		if occupied == 0 {
			return piReject("lesson_leader_slot_empty", 400)
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE user_character_lessons SET leader_position = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND character_base_master_id = ?`, leaderPosition, now, accountID, baseMasterID).Error; err != nil {
			return err
		}
		updated, _, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: updated}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SkipLesson retires the caller's active lesson session without granting lesson rewards or consuming attempts.
func (s *PartyInboxService) SkipLesson(ctx context.Context, accountID int64) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, piReject("invalid_account", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if err := tx.WithContext(ctx).Exec(`
			UPDATE live_sessions SET state = ?, completed_at = ?, retired_at = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND state = ? AND mode IN (?, ?)`,
			liveSessionStateRetired, now, now, now, accountID, liveSessionStateStarted, csLiveModeLesson, LiveModeLesson).Error; err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PartyInboxService) activeBuffValue(ctx context.Context, tx *gorm.DB, accountID int64, effectType protocol.CampaignEffectTypes, nowMs int64) (int32, error) {
	var buffMasterID int64
	if err := tx.WithContext(ctx).Raw(`SELECT buff_item_master_id FROM user_buff_item_statuses
		WHERE user_id = ? AND effect_type = ? AND valid_until > ? LIMIT 1`, accountID, int32(effectType), nowMs).Scan(&buffMasterID).Error; err != nil {
		return 0, err
	}
	if buffMasterID <= 0 {
		return 0, nil
	}
	md := s.masterDB()
	if md != nil && md.BuffItemMaster != nil {
		if row, ok := md.BuffItemMaster.Find(buffMasterID); ok && row.EffectValue > 0 {
			return row.EffectValue, nil
		}
	}
	return 0, nil
}

func (s *PartyInboxService) lessonAvailability(ctx context.Context, tx *gorm.DB, accountID int64, nowMs int64) (usedCount, remaining int32, err error) {
	periodKey := piGameDayPeriodKey(nowMs)
	var used int64
	if err = tx.WithContext(ctx).Raw(`SELECT COALESCE(SUM(play_count), 0) FROM daily_lesson_states
		WHERE user_id = ? AND period_key IN (?, ?)`, accountID, periodKey, piGameDayDateKey(nowMs)).Scan(&used).Error; err != nil {
		return 0, 0, err
	}
	var reserved int64
	if err = tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM live_sessions
		WHERE user_id = ? AND mode = ? AND state = ? AND expires_at > ?`,
		accountID, csLiveModeLesson, liveSessionStateStarted, nowMs).Scan(&reserved).Error; err != nil {
		return 0, 0, err
	}
	bonus := int32(0)
	md := s.masterDB()
	nowT := time.UnixMilli(nowMs)
	if md != nil && md.CampaignMaster != nil {
		for _, c := range md.CampaignMaster.All() {
			if c.CampaignEffectType != protocol.CampaignEffectTypes_LessonCount || c.CampaignEffectValue <= 0 {
				continue
			}
			if !c.StartDate.IsZero() && !c.EndDate.IsZero() && (nowT.Before(c.StartDate) || !nowT.Before(c.EndDate)) {
				continue
			}
			if c.CampaignEffectValue > bonus {
				bonus = c.CampaignEffectValue
			}
		}
	}
	buffBonus, err := s.activeBuffValue(ctx, tx, accountID, protocol.CampaignEffectTypes_LessonCount, nowMs)
	if err != nil {
		return 0, 0, err
	}
	totalLimit := int64(1) + int64(bonus) + int64(buffBonus)
	rem := totalLimit - used - reserved
	if rem < 0 {
		rem = 0
	}
	return int32(used), int32(rem), nil
}

func readCharacterBaseFromRows(rows []piCharacterRow, baseMasterID int64) *protocol.CharacterBase {
	var baseID int64
	var costumeMasterID *int64
	var starRank, keyMissionLevel int32
	var totalStarPoint int64
	var portalDisplay bool
	portalCharacterID := int64(0)
	var minMasterID int64 = math.MaxInt64
	for _, r := range rows {
		if r.CharacterBaseID != nil && *r.CharacterBaseID > 0 && (baseID == 0 || *r.CharacterBaseID < baseID) {
			baseID = *r.CharacterBaseID
		}
		if r.StarRank > starRank {
			starRank = r.StarRank
		}
		if r.TotalStarPoint > totalStarPoint {
			totalStarPoint = r.TotalStarPoint
		}
		if r.KeyMissionLevel > keyMissionLevel {
			keyMissionLevel = r.KeyMissionLevel
		}
		if r.CostumeMasterID != nil && *r.CostumeMasterID > 0 && (costumeMasterID == nil || *r.CostumeMasterID < *costumeMasterID) {
			v := *r.CostumeMasterID
			costumeMasterID = &v
		}
		if r.PortalDisplayAwakeningStatus {
			portalDisplay = true
		}
		if r.CharacterMasterID < minMasterID {
			minMasterID = r.CharacterMasterID
		}
	}
	if portalCharacterID <= 0 {
		for _, r := range rows {
			if r.PortalCharacterID == r.CharacterMasterID && (portalCharacterID == 0 || r.PortalCharacterID < portalCharacterID) {
				portalCharacterID = r.PortalCharacterID
			}
		}
	}
	if portalCharacterID <= 0 {
		for _, r := range rows {
			if r.PortalCharacterID == r.ProtocolObjectID && (portalCharacterID == 0 || r.CharacterMasterID < portalCharacterID) {
				portalCharacterID = r.CharacterMasterID
			}
		}
	}
	if portalCharacterID <= 0 && minMasterID != math.MaxInt64 {
		portalCharacterID = minMasterID
	}
	return &protocol.CharacterBase{
		Id:                           baseID,
		CharacterBaseMasterId:        baseMasterID,
		StarRank:                     starRank,
		TotalStarPoint:               int32(totalStarPoint),
		CostumeMasterId:              costumeMasterID,
		KeyMissionLevel:              keyMissionLevel,
		PortalCharacterId:            portalCharacterID,
		PortalDisplayAwakeningStatus: portalDisplay,
	}
}

func (s *PartyInboxService) settleLessonPoints(
	ctx context.Context,
	tx *gorm.DB,
	accountID, baseMasterID, score int64,
	nowMs int64,
	updates *[]protocol.IDataObjectUnion,
) (*protocol.StarPointResult, error) {
	rows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	if err != nil || len(rows) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, piReject("lesson_character_not_found", 500)
	}
	beforeBase := readCharacterBaseFromRows(rows, baseMasterID)
	var lessonBonus float64
	_ = tx.WithContext(ctx).Raw(`SELECT COALESCE(MAX(value), 0) FROM user_bonuses WHERE user_id = ? AND bonus_type = 2`, accountID).Scan(&lessonBonus).Error
	buffBonus, err := s.activeBuffValue(ctx, tx, accountID, protocol.CampaignEffectTypes_StarPoint, nowMs)
	if err != nil {
		return nil, err
	}
	lessonBonus += float64(buffBonus)

	rankBefore := beforeBase.StarRank
	if rankBefore < 0 {
		rankBefore = 0
	}
	var threshold int64
	md := s.masterDB()
	if md != nil && md.CharacterStarRankMaster != nil {
		if m, ok := md.CharacterStarRankMaster.Find(rankBefore); ok {
			threshold = m.NextRankPoint
		}
	}
	if threshold <= 0 {
		return nil, piReject("lesson_star_rank_master_not_found", 500)
	}
	var acquired int32
	if score > 0 {
		v := math.Floor(float64(threshold) * 30.0 / 100.0 * 40.0 / 100.0 * (1.0 + lessonBonus/100.0))
		if v < 1 {
			v = 1
		}
		acquired = int32(v)
	}

	point := beforeBase.TotalStarPoint + acquired
	newRank := rankBefore
	validRanks := map[int32]bool{}
	requirements := map[int32]int64{}
	if md != nil && md.CharacterStarRankMaster != nil {
		for _, m := range md.CharacterStarRankMaster.All() {
			if m.Rank >= 0 {
				validRanks[m.Rank] = true
				if m.NextRankPoint > 0 {
					requirements[m.Rank] = m.NextRankPoint
				}
			}
		}
	}
	for {
		req, ok := requirements[newRank]
		if !ok || int64(point) < req || !validRanks[newRank+1] {
			break
		}
		point -= int32(req)
		newRank++
	}
	if err := tx.WithContext(ctx).Exec(`
		UPDATE character_instances SET star_rank = ?, total_star_point = ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND character_base_master_id = ?`, newRank, point, nowMs, accountID, baseMasterID).Error; err != nil {
		return nil, err
	}

	rankRewards := s.buildStarRankRewards(baseMasterID, rankBefore, newRank)
	receivedRewards := []*protocol.ReceivedThing{}
	if len(rankRewards) > 0 {
		grantRes, err := s.grantRewards(ctx, tx, accountID, rankRewards, nowMs)
		if err != nil {
			return nil, err
		}
		*updates = append(*updates, grantRes.updates...)
		receivedRewards = mergeReceivedThings(rankRewards)
	}

	afterRows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	if err != nil {
		return nil, err
	}
	*updates = append(*updates, protocol.IDataObjectUnion{Value: readCharacterBaseFromRows(afterRows, baseMasterID)})
	return &protocol.StarPointResult{
		RankBefore:        rankBefore,
		RankAfter:         newRank,
		StarPointBefore:   beforeBase.TotalStarPoint,
		StarPointAfter:    point,
		StarPointAcquired: acquired,
		ReceivedReward:    receivedRewards,
	}, nil
}

func (s *PartyInboxService) buildStarRankRewards(baseMasterID int64, rankBefore, rankAfter int32) []thingGrantSpec {
	if rankAfter <= rankBefore {
		return nil
	}
	md := s.masterDB()
	if md == nil || md.StarRankRewardMaster == nil || md.CharacterStarRankRewardGroupMaster == nil {
		return nil
	}
	type rankEntry struct {
		rank    int32
		groupID int64
	}
	var entries []rankEntry
	for _, row := range md.StarRankRewardMaster.All() {
		if row.CharacterBaseMasterId == baseMasterID && row.Rank > rankBefore && row.Rank <= rankAfter && row.CharacterStarRankRewardGroupMasterId > 0 {
			entries = append(entries, rankEntry{rank: row.Rank, groupID: row.CharacterStarRankRewardGroupMasterId})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rank < entries[j].rank })
	var out []thingGrantSpec
	for _, e := range entries {
		group, ok := md.CharacterStarRankRewardGroupMaster.Find(e.groupID)
		if !ok {
			continue
		}
		for _, rw := range group.Rewards {
			if rw != nil && rw.ThingQuantity > 0 {
				out = append(out, thingGrantSpec{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: int64(rw.ThingQuantity)})
			}
		}
	}
	return out
}

func mergeReceivedThings(specs []thingGrantSpec) []*protocol.ReceivedThing {
	type key struct {
		t  protocol.ThingTypes
		id int64
	}
	totals := map[key]int64{}
	order := []key{}
	for _, sp := range specs {
		if sp.Quantity <= 0 {
			continue
		}
		k := key{t: sp.Type, id: sp.MasterID}
		if _, ok := totals[k]; !ok {
			order = append(order, k)
		}
		totals[k] += sp.Quantity
	}
	out := make([]*protocol.ReceivedThing, 0, len(order))
	for _, k := range order {
		out = append(out, receivedThing(k.t, k.id, totals[k]))
	}
	return out
}

func (s *PartyInboxService) grantLessonHighScoreRewards(ctx context.Context, tx *gorm.DB, accountID, baseMasterID, rewardReceivedHighScore, highScoreAfter int64, nowMs int64, updates *[]protocol.IDataObjectUnion) (int64, []*protocol.ReceivedThing, error) {
	md := s.masterDB()
	if md == nil || md.CharacterLessonScoreRewardMaster == nil {
		return rewardReceivedHighScore, []*protocol.ReceivedThing{}, nil
	}
	type thresholdRow struct {
		id      int64
		score   int64
		groupID int64
	}
	var reached []thresholdRow
	for _, row := range md.CharacterLessonScoreRewardMaster.All() {
		if row.CharacterBaseMasterId == baseMasterID && row.RequiredScore > 0 &&
			row.RequiredScore > rewardReceivedHighScore && row.RequiredScore <= highScoreAfter &&
			row.LessonScoreGroupMasterId > 0 {
			reached = append(reached, thresholdRow{id: row.Id, score: row.RequiredScore, groupID: row.LessonScoreGroupMasterId})
		}
	}
	if len(reached) == 0 {
		return rewardReceivedHighScore, []*protocol.ReceivedThing{}, nil
	}
	sort.Slice(reached, func(i, j int) bool {
		if reached[i].score != reached[j].score {
			return reached[i].score < reached[j].score
		}
		return reached[i].id < reached[j].id
	})
	var specs []thingGrantSpec
	for _, t := range reached {
		if md.LessonScoreRewardGroupMaster == nil {
			return 0, nil, piReject("lesson_score_reward_group_not_found", 500)
		}
		group, ok := md.LessonScoreRewardGroupMaster.Find(t.groupID)
		if !ok {
			return 0, nil, piReject("lesson_score_reward_group_not_found", 500)
		}
		for _, rw := range group.Rewards {
			if rw == nil || rw.ThingQuantity <= 0 {
				return 0, nil, piReject("invalid_lesson_score_reward", 500)
			}
			specs = append(specs, thingGrantSpec{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: int64(rw.ThingQuantity)})
		}
	}
	if len(specs) > 0 {
		grantRes, err := s.grantRewards(ctx, tx, accountID, specs, nowMs)
		if err != nil {
			return 0, nil, err
		}
		*updates = append(*updates, grantRes.updates...)
	}
	var jewelQty int64
	var jewelAdded bool
	received := make([]*protocol.ReceivedThing, 0, len(specs))
	for _, sp := range specs {
		if sp.Type == protocol.ThingTypes_Jewel {
			jewelQty += sp.Quantity
			if jewelAdded {
				continue
			}
			jewelAdded = true
			received = append(received, receivedThing(sp.Type, sp.MasterID, jewelQty))
			continue
		}
		received = append(received, receivedThing(sp.Type, sp.MasterID, sp.Quantity))
	}
	maxReached := reached[len(reached)-1].score
	return maxReached, received, nil
}

func (s *PartyInboxService) buildLessonFinishUpdates(ctx context.Context, tx *gorm.DB, accountID, baseMasterID int64, nowMs int64) ([]protocol.IDataObjectUnion, error) {
	rows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	if err != nil || len(rows) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, piReject("lesson_character_not_found", 500)
	}
	lessonProto, _, err := s.loadLessonState(ctx, tx, accountID, baseMasterID)
	if err != nil {
		return nil, err
	}
	used, remaining, err := s.lessonAvailability(ctx, tx, accountID, nowMs)
	if err != nil {
		return nil, err
	}
	var publicUserID int64
	if err := tx.WithContext(ctx).Raw(`SELECT public_user_id FROM auth_accounts WHERE id = ?`, accountID).Scan(&publicUserID).Error; err != nil {
		return nil, err
	}
	limits := map[int32]int32{}
	var limitRows []struct {
		LimitType    int32 `gorm:"column:limit_type"`
		CurrentValue int64 `gorm:"column:current_value"`
	}
	_ = tx.WithContext(ctx).Raw(`SELECT limit_type, SUM(current_value) AS current_value FROM user_limits
		WHERE user_id = ? AND period_key IN (?, ?) AND limit_type IN (1, 3)
		GROUP BY limit_type`, accountID, piGameDayPeriodKey(nowMs), piGameDayDateKey(nowMs)).Scan(&limitRows).Error
	for _, lr := range limitRows {
		limits[lr.LimitType] += int32(lr.CurrentValue)
	}
	refreshedAt := time.UnixMilli(nowMs).In(time.FixedZone("JST", 9*60*60))
	return []protocol.IDataObjectUnion{
		{Value: readCharacterBaseFromRows(rows, baseMasterID)},
		{Value: lessonProto},
		{Value: &protocol.DailyLimit{
			Id:                            publicUserID,
			AutoPlayTimes:                 limits[1],
			DailyLessonTimes:              used,
			LastRefreshedAt:               &refreshedAt,
			MusicCourseFreeChallengeTimes: limits[3],
		}},
		{Value: &protocol.DailyLesson{TimesLeft: remaining}},
	}, nil
}

func extractLessonBaseMasterIDFromSession(partySnapshotJSON string, startPayload []byte) (int64, bool) {
	if strings.TrimSpace(partySnapshotJSON) != "" && partySnapshotJSON != "{}" {
		var m map[string]any
		if err := json.Unmarshal([]byte(partySnapshotJSON), &m); err == nil {
			for _, key := range []string{"CharacterBaseMasterId", "characterBaseMasterId", "character_base_master_id"} {
				if v, ok := m[key]; ok {
					switch n := v.(type) {
					case float64:
						if int64(n) > 0 {
							return int64(n), true
						}
					case int64:
						if n > 0 {
							return n, true
						}
					}
				}
			}
		}
	}
	if len(startPayload) > 0 {
		var sp struct {
			CharacterBaseMasterId int32 `msgpack:"CharacterBaseMasterId"`
		}
		if err := msgpack.Unmarshal(startPayload, &sp); err == nil && sp.CharacterBaseMasterId > 0 {
			return int64(sp.CharacterBaseMasterId), true
		}
		var m map[string]any
		if err := json.Unmarshal(startPayload, &m); err == nil {
			for _, key := range []string{"CharacterBaseMasterId", "characterBaseMasterId"} {
				if v, ok := m[key].(float64); ok && int64(v) > 0 {
					return int64(v), true
				}
			}
		}
	}
	return 0, false
}

// FinishLesson settles a character lesson session with PostgreSQL transactionality,
// high-score threshold rewards, star-point rank progression, and daily lesson state.
// Matches C# LessonsController.Finish which returns BooleanResult plus IDataObject updates.
func (s *PartyInboxService) FinishLesson(ctx context.Context, accountID int64, payload *protocol.FinishLessonPayload) (*PartyInboxResult[*protocol.BooleanResult], error) {
	res, err := s.FinishLessonDetailed(ctx, accountID, payload)
	if err != nil {
		return nil, err
	}
	return &PartyInboxResult[*protocol.BooleanResult]{
		Payload:         &protocol.BooleanResult{IsSuccess: true},
		Updates:         res.Updates,
		CompressUpdates: false,
	}, nil
}

// FinishLessonDetailed runs Lesson settlement and also returns a FinishLiveResult
// envelope carrying LessonResult for clients using the live finish shape.
func (s *PartyInboxService) FinishLessonDetailed(ctx context.Context, accountID int64, payload *protocol.FinishLessonPayload) (*LessonSettlementResponse, error) {
	if accountID <= 0 || payload == nil || payload.Score < 0 || payload.MaxCombo < 0 || payload.Judges == nil {
		return nil, piReject("invalid_payload", 400)
	}
	reqHash := sha256.Sum256(mustMarshalMsgpack(payload))
	var out LessonSettlementResponse
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		var sess struct {
			ID                string `gorm:"column:id"`
			State             int32  `gorm:"column:state"`
			ExpiresAt         int64  `gorm:"column:expires_at"`
			PartySnapshotJSON string `gorm:"column:party_snapshot_json"`
			StartPayload      []byte `gorm:"column:start_payload"`
			RequestHash       []byte `gorm:"column:request_hash"`
			ResultHash        []byte `gorm:"column:result_hash"`
			ResponseBlob      []byte `gorm:"column:response_blob"`
		}
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(`
			SELECT id, state, expires_at, COALESCE(party_snapshot_json, '{}') AS party_snapshot_json,
			       COALESCE(start_payload, ''::bytea) AS start_payload,
			       request_hash, result_hash, response_blob
			FROM live_sessions
			WHERE user_id = ? AND mode IN (?, ?)
			ORDER BY started_at DESC, id DESC LIMIT 1 FOR UPDATE`,
			accountID, csLiveModeLesson, LiveModeLesson).Scan(&sess).Error
		if err != nil {
			return err
		}
		if sess.ID == "" {
			return piReject("lesson_session_not_found", 400)
		}
		baseMasterID, ok := extractLessonBaseMasterIDFromSession(sess.PartySnapshotJSON, sess.StartPayload)
		if !ok || baseMasterID <= 0 {
			return piReject("lesson_session_corrupt", 500)
		}
		if sess.State == liveSessionStateCompleted {
			if len(sess.ResultHash) > 0 && !equalBytes(sess.ResultHash, reqHash[:]) {
				return piReject("lesson_finish_conflict", 400)
			}
			updates, err := s.buildLessonFinishUpdates(ctx, tx, accountID, baseMasterID, now)
			if err != nil {
				return err
			}
			lr := &protocol.LessonResult{}
			if len(sess.ResponseBlob) > 0 {
				_ = msgpack.Unmarshal(sess.ResponseBlob, lr)
			}
			if lr.CharacterBaseMasterId == 0 {
				lr = s.buildCurrentLessonResult(ctx, tx, accountID, baseMasterID)
			}
			out = LessonSettlementResponse{
				Updates:      updates,
				LessonResult: lr,
				FinishLiveResult: &protocol.FinishLiveResult{
					LessonResult:      lr,
					LeagueRewards:     []*protocol.ReceivedThing{},
					AuditionRewards:   []*protocol.ReceivedThing{},
					StoryEventRewards: []*protocol.ReceivedThing{},
				},
			}
			return nil
		}
		if sess.State != liveSessionStateStarted {
			return piReject("lesson_session_not_started", 400)
		}
		if sess.ExpiresAt <= now {
			_ = tx.WithContext(ctx).Exec(`UPDATE live_sessions SET state = ?, completed_at = ?, updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ?`,
				liveSessionStateExpired, now, now, sess.ID, accountID).Error
			return piReject("lesson_session_expired", 400)
		}

		settleRes, err := s.settleLessonCore(ctx, tx, accountID, baseMasterID, payload.Score, now)
		if err != nil {
			return err
		}
		blob := mustMarshalMsgpack(settleRes.LessonResult)
		res := tx.WithContext(ctx).Exec(`
			UPDATE live_sessions SET state = ?, completed_at = ?, result_hash = ?, response_blob = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND user_id = ? AND state = ?`,
			liveSessionStateCompleted, now, reqHash[:], blob, now, sess.ID, accountID, liveSessionStateStarted)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return piReject("lesson_finish_conflict", 400)
		}
		lr := settleRes.LessonResult
		out = LessonSettlementResponse{
			Updates:      settleRes.Updates,
			LessonResult: lr,
			FinishLiveResult: &protocol.FinishLiveResult{
				LessonResult:      lr,
				LeagueRewards:     []*protocol.ReceivedThing{},
				AuditionRewards:   []*protocol.ReceivedThing{},
				StoryEventRewards: []*protocol.ReceivedThing{},
			},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// LessonSettlementResponse bundles Lesson Finish settlement outputs.
type LessonSettlementResponse struct {
	Updates          []protocol.IDataObjectUnion
	LessonResult     *protocol.LessonResult
	FinishLiveResult *protocol.FinishLiveResult
}

func (s *PartyInboxService) buildCurrentLessonResult(ctx context.Context, tx *gorm.DB, accountID, baseMasterID int64) *protocol.LessonResult {
	var best int64
	_ = tx.WithContext(ctx).Raw(`SELECT COALESCE(best_score, 0) FROM user_character_lessons WHERE user_id = ? AND character_base_master_id = ?`, accountID, baseMasterID).Scan(&best).Error
	rows, _ := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	base := readCharacterBaseFromRows(rows, baseMasterID)
	return &protocol.LessonResult{
		CharacterBaseMasterId: baseMasterID,
		HighScoreBefore:       best,
		HighScoreAfter:        best,
		HighScoreRewards:      []*protocol.ReceivedThing{},
		StarPointResult: &protocol.StarPointResult{
			RankBefore:        base.StarRank,
			RankAfter:         base.StarRank,
			StarPointBefore:   base.TotalStarPoint,
			StarPointAfter:    base.TotalStarPoint,
			StarPointAcquired: 0,
			ReceivedReward:    []*protocol.ReceivedThing{},
		},
	}
}

func (s *PartyInboxService) settleLessonCore(ctx context.Context, tx *gorm.DB, accountID, baseMasterID, score, nowMs int64) (*LessonSettlementResponse, error) {
	var rewardReceivedHighScore int64
	lessonRow := tx.WithContext(ctx).Raw(`SELECT best_score FROM user_character_lessons WHERE user_id = ? AND character_base_master_id = ? FOR UPDATE`,
		accountID, baseMasterID).Row()
	var highScoreBefore int64
	if err := lessonRow.Scan(&highScoreBefore); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, piReject("lesson_party_not_created", 500)
		}
		return nil, err
	}
	if err := tx.WithContext(ctx).Raw(`SELECT reward_received_high_score FROM user_character_lessons WHERE user_id = ? AND character_base_master_id = ?`,
		accountID, baseMasterID).Scan(&rewardReceivedHighScore).Error; err != nil {
		return nil, err
	}
	highScoreAfter := highScoreBefore
	if score > highScoreAfter {
		highScoreAfter = score
	}

	var updates []protocol.IDataObjectUnion
	starPointResult, err := s.settleLessonPoints(ctx, tx, accountID, baseMasterID, score, nowMs, &updates)
	if err != nil {
		return nil, err
	}
	rewardHighScoreAfter, highScoreRewards, err := s.grantLessonHighScoreRewards(ctx, tx, accountID, baseMasterID, rewardReceivedHighScore, highScoreAfter, nowMs, &updates)
	if err != nil {
		return nil, err
	}

	periodKey := piGameDayPeriodKey(nowMs)
	plainKey := piGameDayDateKey(nowMs)
	// Match the period_key style already present for this user if present.
	var existingKey string
	_ = tx.WithContext(ctx).Raw(`SELECT period_key FROM daily_lesson_states
		WHERE user_id = ? AND lesson_master_id = ? AND period_key IN (?, ?) LIMIT 1`,
		accountID, baseMasterID, periodKey, plainKey).Scan(&existingKey).Error
	if existingKey != "" {
		periodKey = existingKey
	} else if existingPlainKeyPresent(ctx, tx, accountID, plainKey) {
		periodKey = plainKey
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO daily_lesson_states (user_id, lesson_master_id, period_key, play_count, best_score, updated_at)
		VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT (user_id, lesson_master_id, period_key) DO UPDATE SET
			play_count = daily_lesson_states.play_count + 1,
			best_score = GREATEST(daily_lesson_states.best_score, EXCLUDED.best_score),
			updated_at = EXCLUDED.updated_at`,
		accountID, baseMasterID, periodKey, score, nowMs).Error; err != nil {
		return nil, err
	}
	if err := tx.WithContext(ctx).Exec(`
		UPDATE user_character_lessons SET best_score = GREATEST(best_score, ?),
			reward_received_high_score = GREATEST(reward_received_high_score, ?), updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND character_base_master_id = ?`,
		score, rewardHighScoreAfter, nowMs, accountID, baseMasterID).Error; err != nil {
		return nil, err
	}

	finishUpdates, err := s.buildLessonFinishUpdates(ctx, tx, accountID, baseMasterID, nowMs)
	if err != nil {
		return nil, err
	}
	// Keep canonical CharacterBase/CharacterLesson from finishUpdates and append
	// reward-granted updates (deduplicating objects by union key + id).
	merged := dedupePIUpdates(append(finishUpdates, filterBaseAndLessonUpdates(updates)...))
	lr := &protocol.LessonResult{
		CharacterBaseMasterId: baseMasterID,
		StarPointResult:       starPointResult,
		HighScoreRewards:      highScoreRewards,
		HighScoreBefore:       highScoreBefore,
		HighScoreAfter:        highScoreAfter,
	}
	return &LessonSettlementResponse{Updates: merged, LessonResult: lr}, nil
}

func existingPlainKeyPresent(ctx context.Context, tx *gorm.DB, accountID int64, plainKey string) bool {
	var cnt int64
	_ = tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM daily_lesson_states WHERE user_id = ? AND period_key = ?`, accountID, plainKey).Scan(&cnt).Error
	return cnt > 0
}

func filterBaseAndLessonUpdates(in []protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	out := make([]protocol.IDataObjectUnion, 0, len(in))
	for _, u := range in {
		switch u.Value.(type) {
		case *protocol.CharacterBase, *protocol.CharacterLesson:
			continue
		default:
			out = append(out, u)
		}
	}
	return out
}

func dedupePIUpdates(in []protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	out := make([]protocol.IDataObjectUnion, 0, len(in))
	seen := map[string]int{}
	for _, u := range in {
		key := fmt.Sprintf("%T:%v", u.Value, piObjectID(u.Value))
		if idx, ok := seen[key]; ok {
			out[idx] = u
			continue
		}
		seen[key] = len(out)
		out = append(out, u)
	}
	return out
}

func piObjectID(v any) int64 {
	switch p := v.(type) {
	case interface{ GetId() int64 }:
		return p.GetId()
	}
	return 0
}

func mustMarshalMsgpack(v any) []byte {
	b, _ := msgpack.Marshal(v)
	return b
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// --- Items ---

func resolveBuffEffectType(rows []protocol.BuffItemMaster, master *protocol.BuffItemMaster) protocol.CampaignEffectTypes {
	isValid := func(t int32) bool {
		switch protocol.CampaignEffectTypes(t) {
		case protocol.CampaignEffectTypes_LiveReward, protocol.CampaignEffectTypes_LessonReward,
			protocol.CampaignEffectTypes_StarPoint, protocol.CampaignEffectTypes_RankPoint,
			protocol.CampaignEffectTypes_AccessoryDropRate, protocol.CampaignEffectTypes_LessonCount:
			return true
		default:
			return false
		}
	}
	if isValid(master.EffectType) {
		return protocol.CampaignEffectTypes(master.EffectType)
	}
	type typedRow struct{ id, t int32 }
	var valid []typedRow
	for _, r := range rows {
		if r.Id > 0 && isValid(r.EffectType) {
			valid = append(valid, typedRow{id: int32(r.Id), t: r.EffectType})
		}
	}
	sort.Slice(valid, func(i, j int) bool { return valid[i].id < valid[j].id })
	var before, after *typedRow
	for i := range valid {
		if valid[i].id < int32(master.Id) {
			v := valid[i]
			before = &v
		}
		if valid[i].id > int32(master.Id) && after == nil {
			v := valid[i]
			after = &v
		}
	}
	if before != nil && after != nil && before.t == after.t {
		return protocol.CampaignEffectTypes(before.t)
	}
	return protocol.CampaignEffectTypes_ForDisplay
}

func buffValidUntilMs(nowMs int64, validDays int32) int64 {
	jst := time.FixedZone("JST", 9*60*60)
	gameDate := time.UnixMilli(nowMs).In(jst).Add(-5 * time.Hour)
	base := time.Date(gameDate.Year(), gameDate.Month(), gameDate.Day(), 0, 0, 0, 0, time.Local)
	_ = base
	jstMidnight := time.Date(gameDate.Year(), gameDate.Month(), gameDate.Day(), 0, 0, 0, 0, jst)
	valid := jstMidnight.AddDate(0, 0, int(validDays)).Add(5 * time.Hour)
	return valid.UnixMilli()
}

func (s *PartyInboxService) consumePIItem(ctx context.Context, tx *gorm.DB, accountID, itemMasterID, qty int64, nowMs int64) (int64, error) {
	var current int64
	err := tx.WithContext(ctx).Raw(`
		SELECT quantity FROM asset_item_stacks
		WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`,
		accountID, int32(protocol.ThingTypes_Item), itemMasterID).Scan(&current).Error
	if err != nil {
		return 0, err
	}
	if current < qty {
		return 0, piReject("insufficient_item", 409)
	}
	remaining := current - qty
	if err := tx.WithContext(ctx).Exec(`
		UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
		remaining, nowMs, accountID, int32(protocol.ThingTypes_Item), itemMasterID).Error; err != nil {
		return 0, err
	}
	return remaining, nil
}

// UseBuffItem consumes one buff item and activates its user_buff_item_statuses row.
func (s *PartyInboxService) UseBuffItem(ctx context.Context, accountID, itemMasterID int64) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if itemMasterID <= 0 {
		return nil, piReject("invalid_item_master_id", 400)
	}
	md := s.masterDB()
	if md == nil || md.BuffItemMaster == nil {
		return nil, piReject(buffItemInvalidMasterCode, 500)
	}
	var matched *protocol.BuffItemMaster
	for _, row := range md.BuffItemMaster.All() {
		if row.ItemMasterId == itemMasterID {
			r := row
			matched = &r
			break
		}
	}
	if matched == nil || matched.Id <= 0 || matched.EffectValue <= 0 || matched.Duration <= 0 {
		return nil, piReject("buff_item_master_not_found", 500)
	}
	effectType := resolveBuffEffectType(md.BuffItemMaster.All(), matched)
	if effectType == protocol.CampaignEffectTypes_ForDisplay {
		return nil, piReject(buffItemInvalidMasterCode, 500)
	}

	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		stock, err := s.consumePIItem(ctx, tx, accountID, itemMasterID, 1, now)
		if err != nil {
			return err
		}
		validUntil := buffValidUntilMs(now, matched.Duration)
		var rowID int64
		err = tx.WithContext(ctx).Raw(`SELECT id FROM user_buff_item_statuses WHERE user_id = ? AND effect_type = ? FOR UPDATE`,
			accountID, int32(effectType)).Scan(&rowID).Error
		if err != nil {
			return err
		}
		if rowID > 0 {
			if err := tx.WithContext(ctx).Exec(`UPDATE user_buff_item_statuses SET buff_item_master_id = ?, valid_until = ?, updated_at = ?, revision = revision + 1
				WHERE id = ?`, matched.Id, validUntil, now, rowID).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Raw(`
				INSERT INTO user_buff_item_statuses (user_id, effect_type, buff_item_master_id, valid_until, created_at, updated_at, revision)
				VALUES (?, ?, ?, ?, ?, ?, 1) RETURNING id`,
				accountID, int32(effectType), matched.Id, validUntil, now, now).Scan(&rowID).Error; err != nil {
				return err
			}
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{
				{Value: &protocol.Item{Id: itemMasterID, ItemMasterId: itemMasterID, Stock: int32(stock)}},
				{Value: &protocol.BuffItemStatus{
					Id:               rowID,
					EffectType:       effectType,
					BuffItemMasterId: matched.Id,
					ValidUntil:       time.UnixMilli(validUntil).UTC(),
				}},
			},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PartyInboxService) addAssetTransaction(ctx context.Context, tx *gorm.DB, accountID int64, operationID string, reasonType int32, entityType string, metadata map[string]any, entries []assetTxEntry) error {
	if operationID == "" {
		return nil
	}
	var txID int64
	metaBytes, _ := json.Marshal(metadata)
	if err := tx.WithContext(ctx).Raw(`
		INSERT INTO asset_transactions (operation_id, user_id, reason_type, related_entity_type, created_at, metadata_json)
		VALUES (?, ?, ?, ?, ?, ?::jsonb) ON CONFLICT (operation_id) DO NOTHING RETURNING id`,
		operationID, accountID, reasonType, entityType, s.nowMs(), string(metaBytes)).Scan(&txID).Error; err != nil {
		return err
	}
	if txID == 0 {
		_ = tx.WithContext(ctx).Raw(`SELECT id FROM asset_transactions WHERE operation_id = ?`, operationID).Scan(&txID).Error
	}
	if txID == 0 {
		return nil
	}
	for _, e := range entries {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO asset_transaction_entries (transaction_id, resource_type, resource_master_id, quantity_delta, balance_after)
			VALUES (?, ?, ?, ?, ?)`,
			txID, int32(e.ResourceType), e.ResourceMasterID, e.QuantityDelta, e.BalanceAfter).Error; err != nil {
			return err
		}
	}
	return nil
}

type assetTxEntry struct {
	ResourceType     protocol.ThingTypes
	ResourceMasterID int64
	QuantityDelta    int64
	BalanceAfter     int64
}

func piOperationID(prefix string, accountID int64, requestID string) string {
	trimmed := strings.TrimSpace(requestID)
	if trimmed == "" {
		return fmt.Sprintf("%s:%d:%d", prefix, accountID, time.Now().UnixNano())
	}
	if len(trimmed) > 128 {
		return ""
	}
	return prefix + ":" + strconv.FormatInt(accountID, 10) + ":" + trimmed
}

// UseStaminaRecoveryItems consumes stamina recovery items and credits stamina up to the system limit.
func (s *PartyInboxService) UseStaminaRecoveryItems(ctx context.Context, accountID int64, items []*protocol.UseStaminaRecoveryItem, requestID string) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if len(items) == 0 || len(items) > 20 {
		return nil, piReject("invalid_recovery_items", 400)
	}
	seen := map[int64]bool{}
	for _, it := range items {
		if it == nil || it.ItemMasterId <= 0 || it.Quantity <= 0 {
			return nil, piReject("invalid_recovery_items", 400)
		}
		if seen[it.ItemMasterId] {
			return nil, piReject("duplicate_recovery_item", 400)
		}
		seen[it.ItemMasterId] = true
	}
	md := s.masterDB()
	totalRecovery := int64(0)
	for _, it := range items {
		if md == nil || md.StaminaRecoveryItemMaster == nil {
			return nil, piReject("stamina_recovery_item_master_not_found", 404)
		}
		m, ok := md.StaminaRecoveryItemMaster.Find(it.ItemMasterId)
		if !ok || m.RecoveryAmount <= 0 {
			return nil, piReject("stamina_recovery_item_master_not_found", 404)
		}
		totalRecovery += int64(m.RecoveryAmount) * int64(it.Quantity)
	}
	operationID := piOperationID("item.stamina-recovery", accountID, requestID)
	if strings.TrimSpace(requestID) != "" && operationID == "" {
		return nil, piReject("invalid_request_id", 400)
	}

	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		var replayCount int64
		_ = tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM asset_transactions WHERE operation_id = ? AND user_id = ? AND related_entity_type = ?`,
			operationID, accountID, "StaminaRecoveryItemUse").Scan(&replayCount).Error
		itemIDs := make([]int64, 0, len(items))
		for _, it := range items {
			itemIDs = append(itemIDs, it.ItemMasterId)
		}
		if replayCount > 0 {
			updates, err := s.readStaminaRecoveryUpdates(ctx, tx, accountID, itemIDs)
			if err != nil {
				return err
			}
			out = PartyInboxResult[*protocol.BooleanResult]{Payload: &protocol.BooleanResult{IsSuccess: true}, Updates: updates}
			return nil
		}

		profile, err := s.loadProfileForUpdate(ctx, tx, accountID)
		if err != nil || profile == nil {
			if err != nil {
				return err
			}
			return piReject("player_not_found", 404)
		}
		stocks := map[int64]int64{}
		var rows []struct {
			ItemMasterID int64 `gorm:"column:item_master_id"`
			Quantity     int64 `gorm:"column:quantity"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id IN ? FOR UPDATE`,
			accountID, int32(protocol.ThingTypes_Item), itemIDs).Scan(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			stocks[r.ItemMasterID] = r.Quantity
		}
		for _, it := range items {
			if stocks[it.ItemMasterId] < int64(it.Quantity) {
				return piReject("insufficient_item", 409)
			}
		}

		maxStamina := maxStaminaForRank(md, profile.PlayerRank)
		effCurrent, effMaxAt := resolvePiStamina(profile.CurrentStamina, maxStamina, profile.MaxStaminaRestoredAt, now)
		if effCurrent+int32(totalRecovery) > maximumStoredStamina {
			return piReject("stamina_system_limit_exceeded", 409)
		}
		newCurrent := effCurrent + int32(totalRecovery)
		newMaxAt := effMaxAt
		if newCurrent >= maxStamina {
			newMaxAt = now
		} else {
			newMaxAt = effMaxAt - totalRecovery*80*1000
		}
		for _, it := range items {
			rem := stocks[it.ItemMasterId] - int64(it.Quantity)
			if err := tx.WithContext(ctx).Exec(`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
				rem, now, accountID, int32(protocol.ThingTypes_Item), it.ItemMasterId).Error; err != nil {
				return err
			}
			stocks[it.ItemMasterId] = rem
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE user_profiles SET current_stamina = ?, max_stamina_restored_at = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ?`, newCurrent, newMaxAt, now, accountID).Error; err != nil {
			return err
		}
		entries := make([]assetTxEntry, 0, len(items)+1)
		for _, it := range items {
			entries = append(entries, assetTxEntry{
				ResourceType:     protocol.ThingTypes_Item,
				ResourceMasterID: it.ItemMasterId,
				QuantityDelta:    -int64(it.Quantity),
				BalanceAfter:     stocks[it.ItemMasterId],
			})
		}
		entries = append(entries, assetTxEntry{
			ResourceType:  protocol.ThingTypes_Stamina,
			QuantityDelta: int64(newCurrent - effCurrent),
			BalanceAfter:  int64(newCurrent),
		})
		if err := s.addAssetTransaction(ctx, tx, accountID, operationID, 17, "StaminaRecoveryItemUse", map[string]any{
			"totalRecovery": totalRecovery, "staminaBefore": effCurrent, "staminaAfter": newCurrent,
		}, entries); err != nil {
			return err
		}
		updates, err := s.readStaminaRecoveryUpdates(ctx, tx, accountID, itemIDs)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{Payload: &protocol.BooleanResult{IsSuccess: true}, Updates: updates}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func resolvePiStamina(storedCurrent, maximum int32, storedMaxRestoredAt, nowMs int64) (int32, int64) {
	const interval = int64(80 * 1000)
	if storedCurrent >= maximum {
		return storedCurrent, nowMs
	}
	if storedMaxRestoredAt <= nowMs {
		return maximum, nowMs
	}
	remaining := storedMaxRestoredAt - nowMs
	missing := (remaining + interval - 1) / interval
	cur := int64(maximum) - missing
	if cur < 0 {
		cur = 0
	}
	if cur > int64(maximum) {
		cur = int64(maximum)
	}
	return int32(cur), storedMaxRestoredAt
}

func (s *PartyInboxService) loadProfileForUpdate(ctx context.Context, tx *gorm.DB, accountID int64) (*model.UserProfile, error) {
	var p model.UserProfile
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(`SELECT * FROM user_profiles WHERE user_id = ? FOR UPDATE`, accountID).Scan(&p).Error
	if err != nil {
		return nil, err
	}
	if p.UserID == 0 {
		return nil, nil
	}
	return &p, nil
}

func (s *PartyInboxService) readStaminaRecoveryUpdates(ctx context.Context, tx *gorm.DB, accountID int64, itemIDs []int64) ([]protocol.IDataObjectUnion, error) {
	profile, err := s.loadProfileForUpdate(ctx, tx, accountID)
	if err != nil || profile == nil {
		if err != nil {
			return nil, err
		}
		return nil, piReject("player_not_found", 404)
	}
	var publicUserID int64
	_ = tx.WithContext(ctx).Raw(`SELECT public_user_id FROM auth_accounts WHERE id = ?`, accountID).Scan(&publicUserID).Error
	profile.UserID = publicUserID
	var wallets []model.AssetWallet
	_ = tx.WithContext(ctx).Raw(`SELECT * FROM asset_wallets WHERE user_id = ?`, accountID).Scan(&wallets).Error
	updates := []protocol.IDataObjectUnion{{Value: ToProtocolUser(profile, wallets)}}
	stocks := map[int64]int64{}
	if len(itemIDs) > 0 {
		var rows []struct {
			ItemMasterID int64 `gorm:"column:item_master_id"`
			Quantity     int64 `gorm:"column:quantity"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id IN ?`,
			accountID, int32(protocol.ThingTypes_Item), itemIDs).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			stocks[r.ItemMasterID] = r.Quantity
		}
	}
	for _, id := range itemIDs {
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Item{Id: id, ItemMasterId: id, Stock: int32(stocks[id])}})
	}
	return updates, nil
}

// ExchangeCharacterPiece converts character pieces into Dugong item 140000.
func (s *PartyInboxService) ExchangeCharacterPiece(ctx context.Context, accountID int64, itemMasterIDs []int64, requestID string) (*PartyInboxResult[*protocol.ReceivedThing], error) {
	if len(itemMasterIDs) == 0 || len(itemMasterIDs) > 100 {
		return nil, piReject("invalid_item_count", 400)
	}
	seen := map[int64]bool{}
	for _, id := range itemMasterIDs {
		if id <= 0 {
			return nil, piReject("invalid_item_master_id", 400)
		}
		if seen[id] {
			return nil, piReject("duplicate_item_master_id", 400)
		}
		seen[id] = true
	}
	const rewardItemID int64 = 140000
	md := s.masterDB()
	if md == nil || md.ItemMaster == nil {
		return nil, piReject("reward_item_master_not_found", 400)
	}
	if _, ok := md.ItemMaster.Find(rewardItemID); !ok {
		return nil, piReject("reward_item_master_not_found", 400)
	}
	type plan struct {
		itemMasterID      int64
		characterMasterID int64
		requiredAmount    int64
	}
	plans := make([]plan, 0, len(itemMasterIDs))
	if md.CharacterPieceMaster == nil {
		return nil, piReject("character_piece_master_not_found", 400)
	}
	for _, itemID := range itemMasterIDs {
		m, ok := md.CharacterPieceMaster.Find(itemID)
		if !ok || m.ItemMasterId <= 0 {
			return nil, piReject("character_piece_master_not_found", 400)
		}
		if m.CharacterMasterId <= 0 || m.DugongRequiredAmount <= 0 {
			return nil, piReject("invalid_character_piece_master", 400)
		}
		plans = append(plans, plan{itemMasterID: itemID, characterMasterID: m.CharacterMasterId, requiredAmount: int64(m.DugongRequiredAmount)})
	}
	operationID := piOperationID("item.character-piece-exchange", accountID, requestID)
	if strings.TrimSpace(requestID) != "" && operationID == "" {
		return nil, piReject("invalid_request_id", 400)
	}

	var out PartyInboxResult[*protocol.ReceivedThing]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if operationID != "" {
			var replayQty int64
			_ = tx.WithContext(ctx).Raw(`
				SELECT COALESCE(SUM(e.quantity_delta), 0)
				FROM asset_transaction_entries e
				JOIN asset_transactions t ON t.id = e.transaction_id
				WHERE t.operation_id = ? AND t.user_id = ? AND t.related_entity_type = ?
				  AND e.resource_type = ? AND e.resource_master_id = ? AND e.quantity_delta > 0`,
				operationID, accountID, "CharacterPieceExchange", int32(protocol.ThingTypes_Item), rewardItemID).Scan(&replayQty).Error
			if replayQty > 0 {
				ids := make([]int64, 0, len(plans)+1)
				for _, p := range plans {
					ids = append(ids, p.itemMasterID)
				}
				ids = append(ids, rewardItemID)
				updates, err := s.readItemUpdates(ctx, tx, accountID, ids)
				if err != nil {
					return err
				}
				out = PartyInboxResult[*protocol.ReceivedThing]{
					Payload: receivedThing(protocol.ThingTypes_Item, rewardItemID, replayQty),
					Updates: updates,
				}
				return nil
			}
		}

		charMasterIDs := make([]int64, 0, len(plans))
		for _, p := range plans {
			charMasterIDs = append(charMasterIDs, p.characterMasterID)
		}
		talentStages := map[int64]int32{}
		var talentRows []struct {
			CharacterMasterID int64 `gorm:"column:character_master_id"`
			TalentStage       int32 `gorm:"column:talent_stage"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT character_master_id, MAX(talent_stage)::integer AS talent_stage
			FROM character_instances WHERE user_id = ? AND character_master_id IN ?
			GROUP BY character_master_id`, accountID, charMasterIDs).Scan(&talentRows).Error; err != nil {
			return err
		}
		for _, r := range talentRows {
			talentStages[r.CharacterMasterID] = r.TalentStage
		}
		for _, p := range plans {
			stage, ok := talentStages[p.characterMasterID]
			if !ok {
				return piReject("character_not_owned", 400)
			}
			if stage < 5 {
				return piReject("talent_stage_too_low", 400)
			}
		}

		itemIDs := make([]int64, 0, len(plans)+1)
		for _, p := range plans {
			itemIDs = append(itemIDs, p.itemMasterID)
		}
		itemIDs = append(itemIDs, rewardItemID)
		stocks := map[int64]int64{}
		var rows []struct {
			ItemMasterID int64 `gorm:"column:item_master_id"`
			Quantity     int64 `gorm:"column:quantity"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id IN ? FOR UPDATE`,
			accountID, int32(protocol.ThingTypes_Item), itemIDs).Scan(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			stocks[r.ItemMasterID] = r.Quantity
		}
		type deduction struct{ itemID, qty int64 }
		var deductions []deduction
		totalConsumed, totalConvert := int64(0), int64(0)
		for _, p := range plans {
			convertCount := stocks[p.itemMasterID] / p.requiredAmount
			if convertCount <= 0 {
				return piReject("insufficient_character_piece", 400)
			}
			consume := convertCount * p.requiredAmount
			deductions = append(deductions, deduction{itemID: p.itemMasterID, qty: consume})
			totalConsumed += consume
			totalConvert += convertCount
		}
		if totalConvert <= 0 || totalConvert > math.MaxInt32 {
			return piReject("reward_quantity_overflow", 400)
		}
		for _, d := range deductions {
			stocks[d.itemID] -= d.qty
			if err := tx.WithContext(ctx).Exec(`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
				stocks[d.itemID], now, accountID, int32(protocol.ThingTypes_Item), d.itemID).Error; err != nil {
				return err
			}
		}
		stocks[rewardItemID] += totalConvert
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, acquired_at, updated_at, revision, protocol_object_id)
			VALUES (?, ?, ?, ?, ?, ?, 1, 0)
			ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
				quantity = EXCLUDED.quantity, updated_at = EXCLUDED.updated_at, revision = asset_item_stacks.revision + 1`,
			accountID, int32(protocol.ThingTypes_Item), rewardItemID, stocks[rewardItemID], now, now).Error; err != nil {
			return err
		}
		entries := make([]assetTxEntry, 0, len(deductions)+1)
		for _, d := range deductions {
			entries = append(entries, assetTxEntry{
				ResourceType:     protocol.ThingTypes_Item,
				ResourceMasterID: d.itemID,
				QuantityDelta:    -d.qty,
				BalanceAfter:     stocks[d.itemID],
			})
		}
		entries = append(entries, assetTxEntry{
			ResourceType:     protocol.ThingTypes_Item,
			ResourceMasterID: rewardItemID,
			QuantityDelta:    totalConvert,
			BalanceAfter:     stocks[rewardItemID],
		})
		if err := s.addAssetTransaction(ctx, tx, accountID, operationID, 16, "CharacterPieceExchange", map[string]any{
			"requestedItemMasterIds": itemMasterIDs, "totalConsumed": totalConsumed, "rewardQuantity": totalConvert,
		}, entries); err != nil {
			return err
		}
		updates, err := s.readItemUpdates(ctx, tx, accountID, itemIDs)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.ReceivedThing]{
			Payload: receivedThing(protocol.ThingTypes_Item, rewardItemID, totalConvert),
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PartyInboxService) readItemUpdates(ctx context.Context, tx *gorm.DB, accountID int64, itemMasterIDs []int64) ([]protocol.IDataObjectUnion, error) {
	ids := piUniqueInt64(itemMasterIDs)
	stocks := map[int64]int64{}
	if len(ids) > 0 {
		var rows []struct {
			ItemMasterID int64 `gorm:"column:item_master_id"`
			Quantity     int64 `gorm:"column:quantity"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks
			WHERE user_id = ? AND item_type = ? AND item_master_id IN ?`,
			accountID, int32(protocol.ThingTypes_Item), ids).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			stocks[r.ItemMasterID] = r.Quantity
		}
	}
	out := make([]protocol.IDataObjectUnion, 0, len(ids))
	for _, id := range ids {
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Item{Id: id, ItemMasterId: id, Stock: int32(stocks[id])}})
	}
	return out, nil
}

// --- Possessions ---

// SetCostumeFavorite sets or clears a costume favorite for a character base.
func (s *PartyInboxService) SetCostumeFavorite(ctx context.Context, accountID, costumeMasterID, baseMasterID int64, favorite bool) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if costumeMasterID <= 0 || baseMasterID <= 0 {
		return nil, piReject("invalid_costume_favorite_request", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		md := s.masterDB()
		costumeID := costumeMasterID
		if md != nil && md.CostumeMaster != nil {
			if _, ok := md.CostumeMaster.Find(costumeID); !ok {
				var resolved int64
				if err := tx.WithContext(ctx).Raw(`SELECT costume_master_id FROM costume_instances WHERE user_id = ? AND id = ? LIMIT 1`, accountID, costumeID).Scan(&resolved).Error; err != nil {
					return err
				}
				if resolved <= 0 {
					return piReject("costume_master_not_found", 404)
				}
				if _, ok2 := md.CostumeMaster.Find(resolved); !ok2 {
					return piReject("costume_master_not_found", 404)
				}
				costumeID = resolved
			}
		} else {
			var existsCostume int64
			if err := tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM costume_instances WHERE user_id = ? AND (costume_master_id = ? OR id = ?)`, accountID, costumeID, costumeID).Scan(&existsCostume).Error; err != nil {
				return err
			}
			if existsCostume == 0 {
				return piReject("costume_master_not_found", 404)
			}
		}

		baseID := baseMasterID
		if md != nil && md.CharacterBaseMaster != nil {
			if _, ok := md.CharacterBaseMaster.Find(baseID); !ok {
				var resolved int64
				if err := tx.WithContext(ctx).Raw(`SELECT character_base_master_id FROM character_instances
					WHERE user_id = ? AND character_base_id = ? AND character_base_master_id IS NOT NULL LIMIT 1`, accountID, baseID).Scan(&resolved).Error; err != nil {
					return err
				}
				if resolved <= 0 {
					return piReject("character_base_master_not_found", 404)
				}
				if _, ok2 := md.CharacterBaseMaster.Find(resolved); !ok2 {
					return piReject("character_base_master_not_found", 404)
				}
				baseID = resolved
			}
		}

		now := s.nowMs()
		if favorite {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO costume_favorites (user_id, costume_master_id, character_base_master_id, updated_at)
				VALUES (?, ?, ?, ?)
				ON CONFLICT (user_id, costume_master_id, character_base_master_id) DO UPDATE SET updated_at = EXCLUDED.updated_at`,
				accountID, costumeID, baseID, now).Error; err != nil {
				return err
			}
		} else {
			if err := tx.WithContext(ctx).Exec(`
				DELETE FROM costume_favorites WHERE user_id = ? AND costume_master_id = ? AND character_base_master_id = ?`,
				accountID, costumeID, baseID).Error; err != nil {
				return err
			}
		}
		var ids []int64
		if err := tx.WithContext(ctx).Raw(`
			SELECT costume_master_id FROM costume_favorites
			WHERE user_id = ? AND character_base_master_id = ? ORDER BY costume_master_id`,
			accountID, baseID).Scan(&ids).Error; err != nil {
			return err
		}
		if ids == nil {
			ids = []int64{}
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: &protocol.FavoriteCostume{
				Id:                       baseID,
				CharacterBaseMasterId:    baseID,
				FavoriteCostumeMasterIds: ids,
			}}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PartyInboxService) readStampState(ctx context.Context, tx *gorm.DB, accountID int64) (*protocol.Stamp, error) {
	var publicUserID int64
	if err := tx.WithContext(ctx).Raw(`SELECT public_user_id FROM auth_accounts WHERE id = ?`, accountID).Scan(&publicUserID).Error; err != nil {
		return nil, err
	}
	objID := publicUserID
	var importedStampObjID *int64
	_ = tx.WithContext(ctx).Raw(`SELECT stamp_object_id FROM official_user_imports WHERE account_id = ? LIMIT 1`, accountID).Scan(&importedStampObjID).Error
	if importedStampObjID != nil && *importedStampObjID > 0 {
		objID = *importedStampObjID
	}
	owned := []int64{}
	if err := tx.WithContext(ctx).Raw(`
		SELECT item_master_id FROM asset_item_stacks
		WHERE user_id = ? AND item_type = ? AND quantity > 0 ORDER BY item_master_id`,
		accountID, int32(protocol.ThingTypes_Stamp)).Scan(&owned).Error; err != nil {
		return nil, err
	}
	favorites := []int64{}
	if err := tx.WithContext(ctx).Raw(`
		SELECT stamp_master_id FROM favorite_stamps WHERE user_id = ? ORDER BY ordinal, stamp_master_id`,
		accountID).Scan(&favorites).Error; err != nil {
		return nil, err
	}
	return &protocol.Stamp{
		Id:                     objID,
		StampMasterIds:         piUniqueInt64(owned),
		FavoriteStampMasterIds: favorites,
	}, nil
}

// AddFavoriteStamp adds an owned (or default) stamp to favorites.
func (s *PartyInboxService) AddFavoriteStamp(ctx context.Context, accountID, stampID int64) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || stampID <= 0 {
		return nil, piReject("invalid_stamp_master_id", 400)
	}
	md := s.masterDB()
	var isDefault bool
	if md != nil && md.StampMaster != nil {
		m, ok := md.StampMaster.Find(stampID)
		if !ok {
			return nil, piReject("stamp_master_not_found", 404)
		}
		isDefault = m.IsDefault
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		if md == nil || md.StampMaster == nil {
			var stampExists int64
			_ = tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM asset_item_stacks WHERE user_id = ? AND item_master_id = ? AND item_type = ?`, accountID, stampID, int32(protocol.ThingTypes_Stamp)).Scan(&stampExists).Error
			if stampExists > 0 {
				isDefault = true
			}
		}
		owned := isDefault
		if !owned {
			var qty int64
			if err := tx.WithContext(ctx).Raw(`SELECT COALESCE(quantity, 0) FROM asset_item_stacks
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
				accountID, int32(protocol.ThingTypes_Stamp), stampID).Scan(&qty).Error; err != nil {
				return err
			}
			owned = qty > 0
		}
		if !owned {
			return piReject("stamp_not_owned", 409)
		}
		var maxOrdinal sql.NullInt64
		if err := tx.WithContext(ctx).Raw(`SELECT MAX(ordinal) FROM favorite_stamps WHERE user_id = ?`, accountID).Scan(&maxOrdinal).Error; err != nil {
			return err
		}
		nextOrdinal := int64(1)
		if maxOrdinal.Valid {
			nextOrdinal = maxOrdinal.Int64 + 1
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO favorite_stamps (user_id, stamp_master_id, ordinal, updated_at)
			VALUES (?, ?, ?, ?) ON CONFLICT (user_id, stamp_master_id) DO NOTHING`,
			accountID, stampID, nextOrdinal, now).Error; err != nil {
			return err
		}
		mUpdates, mEffects, err := s.reconcileStampMissions(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		stamp, err := s.readStampState(ctx, tx, accountID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: append([]protocol.IDataObjectUnion{{Value: stamp}}, mUpdates...),
			Effects: mEffects,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// RemoveFavoriteStamp removes a stamp from favorites.
func (s *PartyInboxService) RemoveFavoriteStamp(ctx context.Context, accountID, stampID int64) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 || stampID <= 0 {
		return nil, piReject("invalid_stamp_master_id", 400)
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Exec(`DELETE FROM favorite_stamps WHERE user_id = ? AND stamp_master_id = ?`, accountID, stampID).Error; err != nil {
			return err
		}
		rows, err := s.readStampOrderRows(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if err := s.normalizeStampOrdinals(ctx, tx, accountID, rows, s.nowMs()); err != nil {
			return err
		}
		mUpdates, mEffects, err := s.reconcileStampMissions(ctx, tx, accountID, s.nowMs())
		if err != nil {
			return err
		}
		stamp, err := s.readStampState(ctx, tx, accountID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: append([]protocol.IDataObjectUnion{{Value: stamp}}, mUpdates...),
			Effects: mEffects,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *PartyInboxService) readStampOrderRows(ctx context.Context, tx *gorm.DB, accountID int64) ([]struct {
	StampMasterID int64 `gorm:"column:stamp_master_id"`
	Ordinal       int32 `gorm:"column:ordinal"`
}, error) {
	var rows []struct {
		StampMasterID int64 `gorm:"column:stamp_master_id"`
		Ordinal       int32 `gorm:"column:ordinal"`
	}
	err := tx.WithContext(ctx).Raw(`SELECT stamp_master_id, ordinal FROM favorite_stamps WHERE user_id = ? ORDER BY ordinal`, accountID).Scan(&rows).Error
	return rows, err
}

func (s *PartyInboxService) normalizeStampOrdinals(ctx context.Context, tx *gorm.DB, accountID int64, rows []struct {
	StampMasterID int64 `gorm:"column:stamp_master_id"`
	Ordinal       int32 `gorm:"column:ordinal"`
}, nowMs int64) error {
	if len(rows) == 0 {
		return nil
	}
	maxOrd := int32(0)
	for _, r := range rows {
		if r.Ordinal > maxOrd {
			maxOrd = r.Ordinal
		}
	}
	for i, r := range rows {
		if err := tx.WithContext(ctx).Exec(`UPDATE favorite_stamps SET ordinal = ?, updated_at = ? WHERE user_id = ? AND stamp_master_id = ?`,
			maxOrd+int32(i)+1, nowMs, accountID, r.StampMasterID).Error; err != nil {
			return err
		}
	}
	for i, r := range rows {
		if err := tx.WithContext(ctx).Exec(`UPDATE favorite_stamps SET ordinal = ? WHERE user_id = ? AND stamp_master_id = ?`,
			i+1, accountID, r.StampMasterID).Error; err != nil {
			return err
		}
	}
	return nil
}

// SortFavoriteStamps reorders favorite stamps matching the exact current favorite set.
func (s *PartyInboxService) SortFavoriteStamps(ctx context.Context, accountID int64, stampMasterIDs []int64) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if stampMasterIDs == nil || len(piUniqueInt64(stampMasterIDs)) != len(stampMasterIDs) {
		return nil, piReject("invalid_favorite_stamp_order", 400)
	}
	for _, id := range stampMasterIDs {
		if id <= 0 {
			return nil, piReject("invalid_favorite_stamp_order", 400)
		}
	}
	var out PartyInboxResult[*protocol.BooleanResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		rows, err := s.readStampOrderRows(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if len(rows) != len(stampMasterIDs) {
			return piReject("favorite_stamp_set_mismatch", 409)
		}
		currentSet := map[int64]bool{}
		maxOrd := int32(0)
		for _, r := range rows {
			currentSet[r.StampMasterID] = true
			if r.Ordinal > maxOrd {
				maxOrd = r.Ordinal
			}
		}
		for _, id := range stampMasterIDs {
			if !currentSet[id] {
				return piReject("favorite_stamp_set_mismatch", 409)
			}
		}
		now := s.nowMs()
		for i, id := range stampMasterIDs {
			if err := tx.WithContext(ctx).Exec(`UPDATE favorite_stamps SET ordinal = ?, updated_at = ? WHERE user_id = ? AND stamp_master_id = ?`,
				maxOrd+int32(i)+1, now, accountID, id).Error; err != nil {
				return err
			}
		}
		for i, id := range stampMasterIDs {
			if err := tx.WithContext(ctx).Exec(`UPDATE favorite_stamps SET ordinal = ? WHERE user_id = ? AND stamp_master_id = ?`,
				i+1, accountID, id).Error; err != nil {
				return err
			}
		}
		mUpdates, mEffects, err := s.reconcileStampMissions(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		stamp, err := s.readStampState(ctx, tx, accountID)
		if err != nil {
			return err
		}
		out = PartyInboxResult[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: append([]protocol.IDataObjectUnion{{Value: stamp}}, mUpdates...),
			Effects: mEffects,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// reconcileStampMissions mirrors PossessionFavoriteService's
// ReconcileBeginnerAsync(BeginnerMissionArea.Stamps) plus C#'s
// MissionResponseSynchronizationFilter merge. C# tracks every existing permanent
// mission row in 1..42 during reconciliation and merges those committed rows
// into the response alongside MissionCleared notifications for new completions.
func (s *PartyInboxService) reconcileStampMissions(ctx context.Context, tx *gorm.DB, accountID, nowMs int64) ([]protocol.IDataObjectUnion, []any, error) {
	emSvc := NewEventsMissionsService(s.c)
	md := s.masterDB()
	masters := make(map[int64]bool, 42)
	now := time.UnixMilli(nowMs)
	if md != nil && md.MissionMaster != nil {
		for _, m := range md.MissionMaster.All() {
			if m.MissionCategory == protocol.MissionCategories_Beginner && m.Id >= 1 && m.Id <= 42 && emMissionIsActive(m, now) {
				masters[m.Id] = true
			}
		}
	}
	if len(masters) == 0 {
		return nil, nil, nil
	}

	// Pre-existing permanent rows 1..42 tracked by BeginnerMissionProgress.cs.
	var existingIDs []int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT mission_master_id FROM mission_progress
		WHERE user_id = ? AND period_key = 'permanent' AND mission_master_id >= 1 AND mission_master_id <= 42`,
		accountID).Scan(&existingIDs).Error; err != nil {
		return nil, nil, err
	}
	touched := make(map[int64]bool, len(existingIDs)+8)
	for _, id := range existingIDs {
		touched[id] = true
	}

	pendingCleared := make(map[int64]int64)
	upsertOne := func(id, value int64, setAtLeast, replaceValue bool) error {
		if !masters[id] {
			return nil
		}
		m, ok := emSvc.findMissionMaster(id)
		if !ok {
			return nil
		}
		stages := emSortedStages(m)
		if len(stages) == 0 {
			return nil
		}
		periodKey := emMissionPeriodKey(*m, now)
		var rows []emMissionRow
		if err := tx.WithContext(ctx).Raw(
			`SELECT user_id, mission_master_id, period_key, progress, target, status,
			        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
			 FROM mission_progress WHERE user_id = ? AND mission_master_id = ? AND period_key = ? FOR UPDATE`,
			accountID, id, periodKey,
		).Scan(&rows).Error; err != nil {
			return err
		}
		wasCleared := false
		if len(rows) > 0 {
			wasCleared = rows[0].Status >= emStatusCleared || rows[0].ClaimedAt != nil
		}
		if err := emSvc.emUpsertMissionProgress(ctx, tx, accountID, id, value, setAtLeast, replaceValue, nowMs); err != nil {
			return err
		}
		touched[id] = true
		var after []emMissionRow
		if err := tx.WithContext(ctx).Raw(
			`SELECT user_id, mission_master_id, period_key, progress, target, status,
			        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
			 FROM mission_progress WHERE user_id = ? AND mission_master_id = ? AND period_key = ?`,
			accountID, id, periodKey,
		).Scan(&after).Error; err != nil {
			return err
		}
		if !wasCleared && len(after) > 0 {
			r := &after[0]
			if r.Status >= emStatusCleared || r.ClaimedAt != nil {
				pendingCleared[id] = r.CurrentStageMasterID
			}
		}
		return nil
	}

	var stampCount int64
	if err := tx.WithContext(ctx).Raw(`SELECT COUNT(*) FROM favorite_stamps WHERE user_id = ?`, accountID).Scan(&stampCount).Error; err != nil {
		return nil, nil, err
	}
	metric21 := int64(0)
	if stampCount > 0 {
		metric21 = 1
	}
	if err := upsertOne(21, metric21, true, false); err != nil {
		return nil, nil, err
	}

	type completedRow struct {
		MissionMasterID      int64  `gorm:"column:mission_master_id"`
		Progress             int64  `gorm:"column:progress"`
		Status               int32  `gorm:"column:status"`
		ClaimedAt            *int64 `gorm:"column:claimed_at"`
		CurrentStageMasterID int64  `gorm:"column:current_stage_master_id"`
	}
	var completedRows []completedRow
	if err := tx.WithContext(ctx).Raw(
		`SELECT mission_master_id, progress, status, claimed_at, current_stage_master_id FROM mission_progress
		 WHERE user_id = ? AND period_key = 'permanent' AND mission_master_id >= 1 AND mission_master_id <= 42`,
		accountID,
	).Scan(&completedRows).Error; err != nil {
		return nil, nil, err
	}
	completedSet := make(map[int64]bool)
	for _, r := range completedRows {
		done := r.ClaimedAt != nil
		if m, ok := emSvc.findMissionMaster(r.MissionMasterID); ok {
			stages := emSortedStages(m)
			if idx := emFindStageIndex(stages, r.CurrentStageMasterID); idx >= 0 {
				done = done || (r.Status >= emStatusCleared && stages[idx].StageGoalValue > 0 && r.Progress >= stages[idx].StageGoalValue)
			}
		}
		if done {
			completedSet[r.MissionMasterID] = true
		}
	}
	for _, id := range []int64{6, 12, 18, 24, 30, 36, 42} {
		if !masters[id] {
			continue
		}
		var count int64
		for cid := range completedSet {
			if id == 42 {
				if cid <= 41 {
					count++
				}
			} else if cid >= id-5 && cid < id {
				count++
			}
		}
		if err := upsertOne(id, count, true, true); err != nil {
			return nil, nil, err
		}
		m, ok := emSvc.findMissionMaster(id)
		if ok {
			stages := emSortedStages(m)
			if len(stages) > 0 && count < stages[0].StageGoalValue {
				delete(completedSet, id)
			} else {
				completedSet[id] = true
			}
		}
	}

	touchedIDs := make([]int64, 0, len(touched))
	for id := range touched {
		touchedIDs = append(touchedIDs, id)
	}
	sort.Slice(touchedIDs, func(i, j int) bool { return touchedIDs[i] < touchedIDs[j] })
	var finalRows []emMissionRow
	if err := tx.WithContext(ctx).Raw(
		`SELECT user_id, mission_master_id, period_key, progress, target, status,
		        completed_at, claimed_at, current_stage_master_id, protocol_object_id, updated_at, revision
		 FROM mission_progress WHERE user_id = ? AND mission_master_id IN ?`,
		accountID, touchedIDs,
	).Scan(&finalRows).Error; err != nil {
		return nil, nil, err
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(finalRows))
	effects := make([]any, 0)
	for i := range finalRows {
		r := &finalRows[i]
		m, ok := emSvc.findMissionMaster(r.MissionMasterID)
		if !ok || r.PeriodKey != emMissionPeriodKey(*m, now) || r.ProtocolObjectID <= 0 {
			continue
		}
		stageIdx := -1
		for j, st := range m.Stages {
			if st != nil && st.Id == r.CurrentStageMasterID {
				stageIdx = j
				break
			}
		}
		if stageIdx < 0 {
			continue
		}
		stageGoal := m.Stages[stageIdx].StageGoalValue
		isCleared := r.ClaimedAt != nil || (stageGoal > 0 && r.Progress >= stageGoal)
		isRewardReceived := r.ClaimedAt != nil
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Mission{
			Id:                          r.ProtocolObjectID,
			IsCleared:                   isCleared,
			IsRewardReceived:            isRewardReceived,
			MissionCurrentCount:         r.Progress,
			MissionMasterId:             r.MissionMasterID,
			CurrentMissionStageMasterId: r.CurrentStageMasterID,
		}})
		if isCleared && !isRewardReceived {
			if stg, found := pendingCleared[r.MissionMasterID]; found && stg == r.CurrentStageMasterID {
				effects = append(effects, protocol.INotificationObjectUnion{Key: 0, Value: &protocol.MissionCleared{
					MissionMasterId:      r.MissionMasterID,
					MissionStageMasterId: r.CurrentStageMasterID,
				}})
			}
		}
	}
	return updates, effects, nil
}

// --- Inboxes & Reward Granting ---

type thingGrantSpec struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int64
}

func (s *PartyInboxService) supportsThing(spec thingGrantSpec) bool {
	if spec.Quantity <= 0 || spec.Quantity > math.MaxInt32 {
		return false
	}
	md := s.masterDB()
	switch spec.Type {
	case protocol.ThingTypes_Jewel, protocol.ThingTypes_Coin, protocol.ThingTypes_Stamina:
		return spec.MasterID == 0
	case protocol.ThingTypes_Item:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.ItemMaster != nil {
			_, ok := md.ItemMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Character:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.CharacterMaster != nil {
			_, ok := md.CharacterMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Poster:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.PosterMaster != nil {
			_, ok := md.PosterMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Costume:
		if spec.Quantity != 1 || spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.CostumeMaster != nil {
			_, ok := md.CostumeMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Accessory:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.AccessoryMaster != nil {
			_, ok := md.AccessoryMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Trophy:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.TrophyMaster != nil {
			_, ok := md.TrophyMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Stamp:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.StampMaster != nil {
			_, ok := md.StampMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Nameplate:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.NameplateMaster != nil {
			_, ok := md.NameplateMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_NameColor:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.NameColorMaster != nil {
			_, ok := md.NameColorMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_Decoration:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.DecorationMaster != nil {
			_, ok := md.DecorationMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_AlbumTheme:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.AlbumThemeMaster != nil {
			_, ok := md.AlbumThemeMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_NameBaseColor:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.NameBaseColorMaster != nil {
			_, ok := md.NameBaseColorMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_IconFrame:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.IconFrameMaster != nil {
			_, ok := md.IconFrameMaster.Find(spec.MasterID)
			return ok
		}
		return true
	case protocol.ThingTypes_HomeSkin:
		if spec.MasterID <= 0 {
			return false
		}
		if md != nil && md.HomeSkinMaster != nil {
			_, ok := md.HomeSkinMaster.Find(spec.MasterID)
			return ok
		}
		return true
	default:
		return false
	}
}

type grantAccumulator struct {
	updates         []protocol.IDataObjectUnion
	updateIndex     map[string]int
	received        []*protocol.ReceivedThing
	currencyDirty   bool
	userDirty       bool
	typedDirty      map[protocol.ThingTypes]map[int64]bool
	charMasterIDs   map[int64]bool
	posterMasterIDs map[int64]bool
	accMasterIDs    map[int64]bool
	trophyIDs       map[int64]bool
}

func newGrantAccumulator() *grantAccumulator {
	return &grantAccumulator{
		updateIndex:     map[string]int{},
		typedDirty:      map[protocol.ThingTypes]map[int64]bool{},
		charMasterIDs:   map[int64]bool{},
		posterMasterIDs: map[int64]bool{},
		accMasterIDs:    map[int64]bool{},
		trophyIDs:       map[int64]bool{},
	}
}

func (a *grantAccumulator) addUpdate(key string, u protocol.IDataObjectUnion) {
	if idx, ok := a.updateIndex[key]; ok {
		a.updates[idx] = u
		return
	}
	a.updateIndex[key] = len(a.updates)
	a.updates = append(a.updates, u)
}

func (s *PartyInboxService) grantRewards(ctx context.Context, tx *gorm.DB, accountID int64, specs []thingGrantSpec, nowMs int64) (*grantAccumulator, error) {
	acc := newGrantAccumulator()
	md := s.masterDB()
	for _, sp := range specs {
		if !s.supportsThing(sp) {
			return nil, piReject("unsupported_reward", 400)
		}
		switch sp.Type {
		case protocol.ThingTypes_Jewel, protocol.ThingTypes_Coin:
			currencyType := currencyTypeJewel
			limit := int64(math.MaxInt32)
			if sp.Type == protocol.ThingTypes_Coin {
				currencyType = currencyTypeCoin
				limit = 999999999
			}
			credited, err := addWalletCapped(ctx, tx, accountID, currencyType, sp.Quantity, limit, nowMs)
			if err != nil {
				return nil, err
			}
			if credited > 0 {
				acc.received = append(acc.received, receivedThing(sp.Type, sp.MasterID, credited))
			}
			acc.currencyDirty = true
		case protocol.ThingTypes_Stamina:
			credited, err := addStaminaCapped(ctx, tx, accountID, sp.Quantity, md, nowMs)
			if err != nil {
				return nil, err
			}
			if credited > 0 {
				acc.received = append(acc.received, receivedThing(sp.Type, sp.MasterID, credited))
			}
			acc.userDirty = true
		case protocol.ThingTypes_Item:
			if err := s.grantItemStackWithMeta(ctx, tx, accountID, sp.Type, sp.MasterID, sp.Quantity, false, nowMs); err != nil {
				return nil, err
			}
			acc.markTyped(sp.Type, sp.MasterID)
			acc.received = append(acc.received, receivedThing(sp.Type, sp.MasterID, sp.Quantity))
			if sp.MasterID == 610001 {
				if err := s.applyRankLimitItem(ctx, tx, accountID, sp.Quantity, md, nowMs); err != nil {
					return nil, err
				}
				acc.userDirty = true
			}
		case protocol.ThingTypes_Character:
			for i := int64(0); i < sp.Quantity; i++ {
				things, err := s.grantCharacterUnit(ctx, tx, accountID, md, sp.MasterID, nowMs)
				if err != nil {
					return nil, err
				}
				acc.received = append(acc.received, things...)
			}
			acc.charMasterIDs[sp.MasterID] = true
		case protocol.ThingTypes_Poster:
			for i := int64(0); i < sp.Quantity; i++ {
				things, err := s.grantPosterUnit(ctx, tx, accountID, md, sp.MasterID, nowMs)
				if err != nil {
					return nil, err
				}
				acc.received = append(acc.received, things...)
			}
			acc.posterMasterIDs[sp.MasterID] = true
		case protocol.ThingTypes_Costume:
			var newIDs []int64
			if err := tx.WithContext(ctx).Raw(`
				INSERT INTO costume_instances (user_id, costume_master_id, acquired_at, updated_at, revision)
				VALUES (?, ?, ?, ?, 1)
				ON CONFLICT (user_id, costume_master_id) DO NOTHING RETURNING id`,
				accountID, sp.MasterID, nowMs, nowMs).Scan(&newIDs).Error; err != nil {
				return nil, err
			}
			for _, id := range newIDs {
				acc.addUpdate(fmt.Sprintf("costume:%d", id), protocol.IDataObjectUnion{Value: &protocol.Costume{Id: id, CostumeMasterId: sp.MasterID}})
			}
			acc.received = append(acc.received, receivedThing(sp.Type, sp.MasterID, sp.Quantity))
		case protocol.ThingTypes_Accessory:
			for i := int64(0); i < sp.Quantity; i++ {
				var id int64
				if err := tx.WithContext(ctx).Raw(`
					INSERT INTO accessory_instances (user_id, accessory_master_id, level, experience, locked, acquired_at, updated_at, revision, favorite)
					VALUES (?, ?, 1, 0, false, ?, ?, 1, false) RETURNING id`,
					accountID, sp.MasterID, nowMs, nowMs).Scan(&id).Error; err != nil {
					return nil, err
				}
				acc.addUpdate(fmt.Sprintf("accessory:%d", id), protocol.IDataObjectUnion{Value: &protocol.Accessory{
					Id: id, AccessoryMasterId: sp.MasterID, Level: 1,
				}})
			}
			acc.received = append(acc.received, receivedThing(sp.Type, sp.MasterID, sp.Quantity))
		case protocol.ThingTypes_Trophy:
			if err := s.grantTrophyRow(ctx, tx, accountID, md, sp.MasterID, nowMs); err != nil {
				return nil, err
			}
			acc.trophyIDs[sp.MasterID] = true
			acc.received = append(acc.received, receivedThing(sp.Type, sp.MasterID, sp.Quantity))
		default:
			if err := s.grantItemStackWithMeta(ctx, tx, accountID, sp.Type, sp.MasterID, 1, true, nowMs); err != nil {
				return nil, err
			}
			acc.markTyped(sp.Type, sp.MasterID)
			acc.received = append(acc.received, receivedThing(sp.Type, sp.MasterID, sp.Quantity))
		}
	}

	if err := s.flushGrantProjections(ctx, tx, accountID, acc); err != nil {
		return nil, err
	}
	return acc, nil
}

func (a *grantAccumulator) markTyped(t protocol.ThingTypes, masterID int64) {
	if a.typedDirty[t] == nil {
		a.typedDirty[t] = map[int64]bool{}
	}
	a.typedDirty[t][masterID] = true
}

func addWalletCapped(ctx context.Context, tx *gorm.DB, accountID int64, currencyType int32, amount, limit, nowMs int64) (int64, error) {
	var freeAmount int64
	err := tx.WithContext(ctx).Raw(`
		SELECT free_amount FROM asset_wallets WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0 FOR UPDATE`,
		accountID, currencyType).Scan(&freeAmount).Error
	if err != nil {
		return 0, err
	}
	space := limit - freeAmount
	if space < 0 {
		space = 0
	}
	credited := amount
	if credited > space {
		credited = space
	}
	if credited <= 0 {
		return 0, nil
	}
	if err := tx.WithContext(ctx).Exec(`
		INSERT INTO asset_wallets (user_id, currency_type, currency_master_id, paid_amount, free_amount, updated_at, revision)
		VALUES (?, ?, 0, 0, ?, ?, 1)
		ON CONFLICT (user_id, currency_type, currency_master_id) DO UPDATE SET
			free_amount = asset_wallets.free_amount + EXCLUDED.free_amount,
			updated_at = EXCLUDED.updated_at, revision = asset_wallets.revision + 1`,
		accountID, currencyType, credited, nowMs).Error; err != nil {
		return 0, err
	}
	return credited, nil
}

func addStaminaCapped(ctx context.Context, tx *gorm.DB, accountID int64, amount int64, md *protocol.MasterDatabase, nowMs int64) (int64, error) {
	var p struct {
		PlayerRank           int32 `gorm:"column:player_rank"`
		CurrentStamina       int32 `gorm:"column:current_stamina"`
		MaxStaminaRestoredAt int64 `gorm:"column:max_stamina_restored_at"`
	}
	if err := tx.WithContext(ctx).Raw(`SELECT player_rank, current_stamina, max_stamina_restored_at FROM user_profiles WHERE user_id = ? FOR UPDATE`, accountID).Scan(&p).Error; err != nil {
		return 0, err
	}
	maxStamina := maxStaminaForRank(md, p.PlayerRank)
	effCurrent, effMaxAt := resolvePiStamina(p.CurrentStamina, maxStamina, p.MaxStaminaRestoredAt, nowMs)
	space := int64(maximumStoredStamina) - int64(effCurrent)
	if space < 0 {
		space = 0
	}
	credited := amount
	if credited > space {
		credited = space
	}
	if credited == 0 {
		return 0, nil
	}
	newCurrent := effCurrent + int32(credited)
	newMaxAt := effMaxAt
	if newCurrent >= maxStamina {
		newMaxAt = nowMs
	} else {
		newMaxAt = effMaxAt - credited*80*1000
	}
	if err := tx.WithContext(ctx).Exec(`UPDATE user_profiles SET current_stamina = ?, max_stamina_restored_at = ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ?`, newCurrent, newMaxAt, nowMs, accountID).Error; err != nil {
		return 0, err
	}
	return credited, nil
}

func (s *PartyInboxService) applyRankLimitItem(ctx context.Context, tx *gorm.DB, accountID int64, qty int64, md *protocol.MasterDatabase, nowMs int64) error {
	maxLimit := int32(50)
	if md != nil && md.AuditionMaster != nil {
		nowT := time.UnixMilli(nowMs)
		count := 0
		for _, a := range md.AuditionMaster.All() {
			if a.Id <= 0 {
				continue
			}
			if !a.DisplayStartAt.IsZero() && !a.DisplayEndAt.IsZero() && (nowT.Before(a.DisplayStartAt) || !nowT.Before(a.DisplayEndAt)) {
				continue
			}
			count++
		}
		maxLimit = int32(50 + count)
	}
	return tx.WithContext(ctx).Exec(`
		UPDATE user_profiles SET player_rank_limit = LEAST(player_rank_limit + ?, ?),
			is_caped_player_rank = false, require_caped_player_rank_announce = false,
			updated_at = ?, revision = revision + 1
		WHERE user_id = ?`, qty, maxLimit, nowMs, accountID).Error
}

func (s *PartyInboxService) grantItemStackWithMeta(ctx context.Context, tx *gorm.DB, accountID int64, itemType protocol.ThingTypes, masterID, qty int64, unique bool, nowMs int64) error {
	if unique {
		return tx.WithContext(ctx).Exec(`
			INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, acquired_at, updated_at, revision, protocol_object_id)
			VALUES (?, ?, ?, 1, ?, ?, 1, 0)
			ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
				quantity = GREATEST(asset_item_stacks.quantity, 1), updated_at = EXCLUDED.updated_at, revision = asset_item_stacks.revision + 1`,
			accountID, int32(itemType), masterID, nowMs, nowMs).Error
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, acquired_at, updated_at, revision, protocol_object_id)
		VALUES (?, ?, ?, ?, ?, ?, 1, 0)
		ON CONFLICT (user_id, item_type, item_master_id) DO UPDATE SET
			quantity = asset_item_stacks.quantity + EXCLUDED.quantity, updated_at = EXCLUDED.updated_at, revision = asset_item_stacks.revision + 1`,
		accountID, int32(itemType), masterID, qty, nowMs, nowMs).Error
}

func (s *PartyInboxService) grantCharacterUnit(ctx context.Context, tx *gorm.DB, accountID int64, md *protocol.MasterDatabase, masterID, nowMs int64) ([]*protocol.ReceivedThing, error) {
	acquired, err := s.c.acquireCharacterInstance(ctx, tx, accountID, md, masterID, nowMs)
	if err != nil {
		return nil, err
	}
	if acquired {
		return []*protocol.ReceivedThing{receivedThing(protocol.ThingTypes_Character, masterID, 1)}, nil
	}
	if md == nil || md.CharacterMaster == nil {
		return nil, piReject("character_master_not_found", 500)
	}
	cm, ok := md.CharacterMaster.Find(masterID)
	if !ok {
		return nil, piReject("character_master_not_found", 500)
	}
	if cm.Rarity == protocol.CharacterRarities_Rare1 {
		return []*protocol.ReceivedThing{receivedThing(protocol.ThingTypes_Character, masterID, 1)}, nil
	}
	amount := int64(0)
	switch characterRarityNumber(cm.Rarity) {
	case 2:
		amount = 1
	case 3:
		amount = 10
	case 4:
		amount = 100
	}
	if amount <= 0 {
		return nil, piReject("character_duplicate_conversion_missing", 500)
	}
	if err := s.c.addItemStack(ctx, tx, accountID, itemTypeThing, 140000, amount, nowMs); err != nil {
		return nil, err
	}
	out := []*protocol.ReceivedThing{receivedThingWithOriginal(protocol.ThingTypes_Item, 140000, amount, protocol.ThingTypes_Character, masterID)}
	if characterRarityNumber(cm.Rarity) == 4 {
		daiPieceID := findCharacterPieceItemMasterID(md, masterID, protocol.TalentBloomItemTypes_ActorDaiPiece)
		if daiPieceID > 0 {
			if err := s.c.addItemStack(ctx, tx, accountID, itemTypeThing, daiPieceID, 40, nowMs); err != nil {
				return nil, err
			}
			out = append(out, receivedThingWithOriginal(protocol.ThingTypes_Item, daiPieceID, 40, protocol.ThingTypes_Character, masterID))
		}
	}
	return out, nil
}

func (s *PartyInboxService) grantPosterUnit(ctx context.Context, tx *gorm.DB, accountID int64, md *protocol.MasterDatabase, masterID, nowMs int64) ([]*protocol.ReceivedThing, error) {
	primary, additional, _, _, err := s.c.grantPosterCopy(ctx, tx, accountID, md, masterID, nowMs)
	if err != nil {
		return nil, err
	}
	out := []*protocol.ReceivedThing{primary}
	out = append(out, additional...)
	return out, nil
}

func (s *PartyInboxService) grantTrophyRow(ctx context.Context, tx *gorm.DB, accountID int64, md *protocol.MasterDatabase, trophyID, nowMs int64) error {
	if md == nil || md.TrophyMaster == nil {
		return piReject("trophy_master_not_found", 500)
	}
	m, ok := md.TrophyMaster.Find(trophyID)
	if !ok {
		return piReject("trophy_master_not_found", 500)
	}
	protoID, err := nextPIProtocolID(tx)
	if err != nil {
		return err
	}
	return tx.WithContext(ctx).Exec(`
		INSERT INTO user_trophies (user_id, protocol_object_id, trophy_master_id, trophy_group_master_id, current_order, acquired_at, updated_at, revision)
		VALUES (?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id, trophy_master_id) DO NOTHING`,
		accountID, protoID, trophyID, m.TrophyGroupMasterId, m.Order, nowMs, nowMs).Error
}

func (s *PartyInboxService) flushGrantProjections(ctx context.Context, tx *gorm.DB, accountID int64, acc *grantAccumulator) error {
	if acc.currencyDirty {
		var row struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`, accountID).Scan(&row).Error; err != nil {
			return err
		}
		wallets := readWalletTotals(ctx, tx, accountID)
		acc.addUpdate("currency", protocol.IDataObjectUnion{Value: &protocol.Currency{
			Id: row.ProtocolObjectID, Coin: int32(wallets[2][1]), FreeJewel: int32(wallets[1][1]), PaidJewel: int32(wallets[1][0]),
		}})
	}
	if acc.userDirty {
		u, err := s.readProtocolUser(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if u != nil {
			acc.addUpdate("user", protocol.IDataObjectUnion{Value: u})
		}
	}
	for itemType, masters := range acc.typedDirty {
		ids := make([]int64, 0, len(masters))
		for id := range masters {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if itemType == protocol.ThingTypes_Item {
			var rows []struct {
				ItemMasterID int64 `gorm:"column:item_master_id"`
				Quantity     int64 `gorm:"column:quantity"`
			}
			if err := tx.WithContext(ctx).Raw(`SELECT item_master_id, quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id IN ?`,
				accountID, int32(itemType), ids).Scan(&rows).Error; err != nil {
				return err
			}
			stockMap := map[int64]int64{}
			for _, r := range rows {
				stockMap[r.ItemMasterID] = r.Quantity
			}
			for _, id := range ids {
				acc.addUpdate(fmt.Sprintf("item:%d", id), protocol.IDataObjectUnion{Value: &protocol.Item{Id: id, ItemMasterId: id, Stock: int32(stockMap[id])}})
			}
			continue
		}
		switch itemType {
		case protocol.ThingTypes_Nameplate:
			for _, masterID := range ids {
				acc.addUpdate(fmt.Sprintf("nameplate:%d", masterID), protocol.IDataObjectUnion{Value: &protocol.Nameplate{Id: masterID, NamePlateMasterId: masterID}})
			}
		case protocol.ThingTypes_Decoration:
			for _, masterID := range ids {
				acc.addUpdate(fmt.Sprintf("decoration:%d", masterID), protocol.IDataObjectUnion{Value: &protocol.Decoration{Id: masterID, DecorationMasterId: masterID}})
			}
		case protocol.ThingTypes_AlbumTheme:
			for _, masterID := range ids {
				acc.addUpdate(fmt.Sprintf("albumTheme:%d", masterID), protocol.IDataObjectUnion{Value: &protocol.AlbumTheme{Id: masterID, AlbumThemeMasterId: masterID}})
			}
		case protocol.ThingTypes_NameColor:
			all, err := s.readAllMasterIDsForItemType(ctx, tx, accountID, itemType)
			if err != nil {
				return err
			}
			u, _ := s.readProtocolUser(ctx, tx, accountID)
			var pid int64
			if u != nil {
				pid = u.Id
			}
			acc.addUpdate("nameColor", protocol.IDataObjectUnion{Value: &protocol.NameColor{Id: pid, NameColorMasterIds: all}})
		case protocol.ThingTypes_NameBaseColor:
			all, err := s.readAllMasterIDsForItemType(ctx, tx, accountID, itemType)
			if err != nil {
				return err
			}
			u, _ := s.readProtocolUser(ctx, tx, accountID)
			var pid int64
			if u != nil {
				pid = u.Id
			}
			acc.addUpdate("nameBaseColor", protocol.IDataObjectUnion{Value: &protocol.NameBaseColor{Id: pid, NameBaseColorMasterIds: all}})
		case protocol.ThingTypes_IconFrame:
			all, err := s.readAllMasterIDsForItemType(ctx, tx, accountID, itemType)
			if err != nil {
				return err
			}
			u, _ := s.readProtocolUser(ctx, tx, accountID)
			var pid int64
			if u != nil {
				pid = u.Id
			}
			acc.addUpdate("iconFrame", protocol.IDataObjectUnion{Value: &protocol.IconFrame{Id: pid, IconFrameMasterIds: all}})
		case protocol.ThingTypes_HomeSkin:
			all, err := s.readAllMasterIDsForItemType(ctx, tx, accountID, itemType)
			if err != nil {
				return err
			}
			u, _ := s.readProtocolUser(ctx, tx, accountID)
			var pid int64
			if u != nil {
				pid = u.Id
			}
			acc.addUpdate("homeSkin", protocol.IDataObjectUnion{Value: &protocol.HomeSkin{Id: pid, HomeSkinMasterIds: all}})
		case protocol.ThingTypes_Stamp:
			stamp, err := s.readStampState(ctx, tx, accountID)
			if err != nil {
				return err
			}
			acc.addUpdate("stamp", protocol.IDataObjectUnion{Value: stamp})
		}
	}

	for masterID := range acc.charMasterIDs {
		charUpdates, err := s.readCharacterProjectionsByMaster(ctx, tx, accountID, masterID)
		if err != nil {
			return err
		}
		for key, u := range charUpdates {
			acc.addUpdate(key, u)
		}
	}
	for masterID := range acc.posterMasterIDs {
		posterUpdates, err := s.readPosterProjectionsByMaster(ctx, tx, accountID, masterID)
		if err != nil {
			return err
		}
		for _, u := range posterUpdates {
			p := u.Value.(*protocol.Poster)
			acc.addUpdate(fmt.Sprintf("poster:%d", p.Id), u)
		}
	}
	if len(acc.trophyIDs) > 0 {
		ids := make([]int64, 0, len(acc.trophyIDs))
		for id := range acc.trophyIDs {
			ids = append(ids, id)
		}
		var rows []struct {
			ProtocolObjectID    int64 `gorm:"column:protocol_object_id"`
			TrophyMasterID      int64 `gorm:"column:trophy_master_id"`
			TrophyGroupMasterID int64 `gorm:"column:trophy_group_master_id"`
			CurrentOrder        int32 `gorm:"column:current_order"`
		}
		if err := tx.WithContext(ctx).Raw(`SELECT protocol_object_id, trophy_master_id, trophy_group_master_id, current_order
			FROM user_trophies WHERE user_id = ? AND trophy_master_id IN ?`, accountID, ids).Scan(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			acc.addUpdate(fmt.Sprintf("trophy:%d", r.TrophyMasterID), protocol.IDataObjectUnion{Value: &protocol.Trophy{
				Id: r.ProtocolObjectID, TrophyMasterId: r.TrophyMasterID, TrophyGroupMasterId: r.TrophyGroupMasterID, CurrentOrder: r.CurrentOrder,
			}})
		}
	}
	return nil
}

func (s *PartyInboxService) readAllMasterIDsForItemType(ctx context.Context, tx *gorm.DB, accountID int64, itemType protocol.ThingTypes) ([]int64, error) {
	var ids []int64
	if err := tx.WithContext(ctx).Raw(`SELECT DISTINCT item_master_id FROM asset_item_stacks
		WHERE user_id = ? AND item_type = ? AND quantity > 0 ORDER BY item_master_id`,
		accountID, int32(itemType)).Scan(&ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func readWalletTotals(ctx context.Context, tx *gorm.DB, accountID int64) map[int32][2]int64 {
	out := map[int32][2]int64{}
	var rows []model.AssetWallet
	_ = tx.WithContext(ctx).Raw(`SELECT * FROM asset_wallets WHERE user_id = ? AND currency_master_id = 0`, accountID).Scan(&rows).Error
	for _, r := range rows {
		out[r.CurrencyType] = [2]int64{r.PaidAmount, r.FreeAmount}
	}
	return out
}

func (s *PartyInboxService) readProtocolUser(ctx context.Context, tx *gorm.DB, accountID int64) (*protocol.User, error) {
	var p model.UserProfile
	if err := tx.WithContext(ctx).Raw(`SELECT * FROM user_profiles WHERE user_id = ?`, accountID).Scan(&p).Error; err != nil {
		return nil, err
	}
	if p.UserID == 0 {
		return nil, nil
	}
	var publicUserID int64
	_ = tx.WithContext(ctx).Raw(`SELECT public_user_id FROM auth_accounts WHERE id = ?`, accountID).Scan(&publicUserID).Error
	p.UserID = publicUserID
	var wallets []model.AssetWallet
	_ = tx.WithContext(ctx).Raw(`SELECT * FROM asset_wallets WHERE user_id = ?`, accountID).Scan(&wallets).Error
	return ToProtocolUser(&p, wallets), nil
}

func (s *PartyInboxService) readCharacterProjectionsByMaster(ctx context.Context, tx *gorm.DB, accountID, charMasterID int64) (map[string]protocol.IDataObjectUnion, error) {
	var row piCharacterRow
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, character_master_id, character_base_id,
		       character_base_master_id, costume_master_id, level, star_rank,
		       total_star_point, key_mission_level, portal_character_id, portal_display_awakening_status
		FROM character_instances WHERE user_id = ? AND character_master_id = ?
		ORDER BY protocol_object_id LIMIT 1`, accountID, charMasterID).Scan(&row).Error; err != nil {
		return nil, err
	}
	out := map[string]protocol.IDataObjectUnion{}
	if row.ID <= 0 || row.CharacterBaseMasterID == nil {
		return out, nil
	}
	baseMasterID := *row.CharacterBaseMasterID
	rows, err := s.loadCharacterBaseRows(ctx, tx, accountID, baseMasterID)
	if err != nil {
		return nil, err
	}
	out[fmt.Sprintf("characterBase:%d", baseMasterID)] = protocol.IDataObjectUnion{Value: readCharacterBaseFromRows(rows, baseMasterID)}
	var chars []struct {
		ID                int64  `gorm:"column:id"`
		ProtocolObjectID  int64  `gorm:"column:protocol_object_id"`
		CharacterMasterID int64  `gorm:"column:character_master_id"`
		Level             int32  `gorm:"column:level"`
		Experience        int64  `gorm:"column:experience"`
		TalentStage       int32  `gorm:"column:talent_stage"`
		AwakeningLevel    int32  `gorm:"column:awakening_level"`
		SenseLevel        int32  `gorm:"column:sense_level"`
		CostumeMasterID   *int64 `gorm:"column:costume_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(`SELECT id, protocol_object_id, character_master_id, level, experience,
		talent_stage, awakening_level, sense_level, costume_master_id
		FROM character_instances WHERE user_id = ? AND character_base_master_id = ? ORDER BY protocol_object_id`, accountID, baseMasterID).Scan(&chars).Error; err != nil {
		return nil, err
	}
	baseID := int64(0)
	if row.CharacterBaseID != nil {
		baseID = *row.CharacterBaseID
	}
	for _, c := range chars {
		out[fmt.Sprintf("character:%d", c.ProtocolObjectID)] = protocol.IDataObjectUnion{Value: &protocol.Character{
			Id:                c.ProtocolObjectID,
			CharacterMasterId: c.CharacterMasterID,
			Level:             c.Level,
			CurrentExperience: int32(c.Experience),
			TalentStage:       c.TalentStage,
			AwakeningPhase:    c.AwakeningLevel,
			CharacterBaseId:   baseID,
			SenseLevel:        c.SenseLevel,
		}}
	}
	return out, nil
}

func (s *PartyInboxService) readPosterProjectionsByMaster(ctx context.Context, tx *gorm.DB, accountID, posterMasterID int64) ([]protocol.IDataObjectUnion, error) {
	var rows []struct {
		ID                           int64 `gorm:"column:id"`
		PosterMasterID               int64 `gorm:"column:poster_master_id"`
		Level                        int32 `gorm:"column:level"`
		BreakthroughPhase            int32 `gorm:"column:breakthrough_phase"`
		ReleasedEpisode              int32 `gorm:"column:released_episode"`
		ItemConsumeBreakthroughCount int32 `gorm:"column:item_consume_breakthrough_count"`
		Favorite                     bool  `gorm:"column:favorite"`
		AlternativeImagePattern      int32 `gorm:"column:alternative_image_pattern"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, poster_master_id, level, breakthrough_phase, released_episode,
		       item_consume_breakthrough_count, favorite, alternative_image_pattern
		FROM poster_instances WHERE user_id = ? AND poster_master_id = ? ORDER BY id`, accountID, posterMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]protocol.IDataObjectUnion, 0, len(rows))
	for _, r := range rows {
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Poster{
			Id:                           r.ID,
			PosterMasterId:               r.PosterMasterID,
			Level:                        r.Level,
			BreakthroughPhase:            r.BreakthroughPhase,
			ReleasedEpisode:              protocol.PosterEpisodeTypes(r.ReleasedEpisode),
			ItemConsumeBreakThroughCount: r.ItemConsumeBreakthroughCount,
			IsFavorite:                   r.Favorite,
			AlternativeImagePattern:      r.AlternativeImagePattern,
		}})
	}
	return out, nil
}

type piInboxRow struct {
	InboxID          int64  `gorm:"column:inbox_id"`
	MessageID        int64  `gorm:"column:message_id"`
	AttachmentID     *int64 `gorm:"column:attachment_id"`
	ResourceType     int32  `gorm:"column:resource_type"`
	ResourceMasterID int64  `gorm:"column:resource_master_id"`
	Quantity         int64  `gorm:"column:quantity"`
	Title            string `gorm:"column:title"`
	Body             string `gorm:"column:body"`
	DeliveredAt      int64  `gorm:"column:delivered_at"`
	ClaimedAt        *int64 `gorm:"column:claimed_at"`
	DeletedAt        *int64 `gorm:"column:deleted_at"`
	StartsAt         int64  `gorm:"column:starts_at"`
	ExpiresAt        *int64 `gorm:"column:expires_at"`
}

func (r *piInboxRow) withinWindow(now int64) bool {
	return r.ClaimedAt == nil && r.DeletedAt == nil &&
		r.StartsAt <= now && (r.ExpiresAt == nil || *r.ExpiresAt >= now)
}

func (s *PartyInboxService) inboxRowClaimable(r *piInboxRow, now int64) bool {
	if !r.withinWindow(now) || r.AttachmentID == nil {
		return false
	}
	return s.supportsThing(thingGrantSpec{
		Type:     protocol.ThingTypes(r.ResourceType),
		MasterID: r.ResourceMasterID,
		Quantity: r.Quantity,
	})
}

// CheckInboxPackages verifies inbox packages and returns IsSuccess=true (matching C# behavior).
func (s *PartyInboxService) CheckInboxPackages(ctx context.Context, accountID int64) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, piReject("invalid_account", 401)
	}
	now := s.nowMs()
	// Evaluate pending packages to mirror C# validation path; result payload is IsSuccess=true.
	rows, err := s.queryInboxRows(ctx, s.c.DB, accountID, nil, now, false)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		_ = s.inboxRowClaimable(&rows[i], now)
	}
	return &PartyInboxResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

func (s *PartyInboxService) queryInboxRows(ctx context.Context, db *gorm.DB, accountID int64, protocolIDs []int64, now int64, onlyUnclaimed bool) ([]piInboxRow, error) {
	query := `
		SELECT r.protocol_object_id AS inbox_id, m.id AS message_id, a.id AS attachment_id,
		       COALESCE(a.resource_type, 0) AS resource_type,
		       COALESCE(a.resource_master_id, 0) AS resource_master_id,
		       COALESCE(a.quantity, 0) AS quantity,
		       m.title, m.body, r.delivered_at, r.claimed_at, r.deleted_at, m.starts_at, m.expires_at
		FROM mail_recipients r
		JOIN mail_messages m ON m.id = r.message_id
		LEFT JOIN mail_attachments a ON a.message_id = m.id
		WHERE r.user_id = ?`
	args := []any{accountID}
	if len(protocolIDs) > 0 {
		query += ` AND r.protocol_object_id IN ?`
		args = append(args, protocolIDs)
	}
	if onlyUnclaimed {
		query += ` AND r.claimed_at IS NULL AND r.deleted_at IS NULL AND m.starts_at <= ? AND (m.expires_at IS NULL OR m.expires_at >= ?)`
		args = append(args, now, now)
	}
	query += ` ORDER BY r.delivered_at, m.id, a.id`
	var rows []piInboxRow
	err := db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error
	return rows, err
}

// ReceiveInboxes receives the specified inbox message protocol IDs, granting all rewards in one transaction.
func (s *PartyInboxService) ReceiveInboxes(ctx context.Context, accountID int64, inboxIDs []int64) (*PartyInboxResult[*protocol.InboxReceiveResult], error) {
	if accountID <= 0 {
		return &PartyInboxResult[*protocol.InboxReceiveResult]{
			Payload: &protocol.InboxReceiveResult{ReceivedThings: []*protocol.ReceivedThing{}, HasNotReceiveThings: true},
		}, nil
	}
	if inboxIDs == nil {
		return nil, piReject("invalid_inbox_ids", 400)
	}
	requested := piUniqueInt64(inboxIDs)
	if len(requested) == 0 {
		return &PartyInboxResult[*protocol.InboxReceiveResult]{
			Payload: &protocol.InboxReceiveResult{ReceivedThings: []*protocol.ReceivedThing{}, HasNotReceiveThings: false},
		}, nil
	}
	positive := make([]int64, 0, len(requested))
	for _, id := range requested {
		if id > 0 {
			positive = append(positive, id)
		}
	}
	if len(positive) == 0 {
		return &PartyInboxResult[*protocol.InboxReceiveResult]{
			Payload: &protocol.InboxReceiveResult{ReceivedThings: []*protocol.ReceivedThing{}, HasNotReceiveThings: true},
		}, nil
	}

	var out PartyInboxResult[*protocol.InboxReceiveResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.nowMs()
		nowT := time.UnixMilli(now).UTC()
		rows, err := s.queryInboxRows(ctx, tx, accountID, positive, now, false)
		if err != nil {
			return err
		}
		groups := map[int64][]piInboxRow{}
		groupOrder := []int64{}
		for _, row := range rows {
			if _, ok := groups[row.InboxID]; !ok {
				groupOrder = append(groupOrder, row.InboxID)
			}
			groups[row.InboxID] = append(groups[row.InboxID], row)
		}
		sort.Slice(groupOrder, func(i, j int) bool {
			a, b := groups[groupOrder[i]][0].DeliveredAt, groups[groupOrder[j]][0].DeliveredAt
			if a != b {
				return a < b
			}
			return groups[groupOrder[i]][0].MessageID < groups[groupOrder[j]][0].MessageID
		})

		type groupInfo struct {
			inboxID   int64
			rows      []piInboxRow
			stamina   int64
			coin      int64
			freeJewel int64
			claimable bool
		}
		var staticCandidates []groupInfo
		for _, id := range groupOrder {
			grp := groups[id]
			allClaimable := true
			gi := groupInfo{inboxID: id, rows: grp}
			for _, r := range grp {
				if !s.inboxRowClaimable(&r, now) {
					allClaimable = false
				}
				switch protocol.ThingTypes(r.ResourceType) {
				case protocol.ThingTypes_Stamina:
					gi.stamina += r.Quantity
				case protocol.ThingTypes_Coin:
					gi.coin += r.Quantity
				case protocol.ThingTypes_Jewel:
					gi.freeJewel += r.Quantity
				}
			}
			gi.claimable = allClaimable
			if allClaimable {
				staticCandidates = append(staticCandidates, gi)
			}
		}

		// Filter by possession capacity (stamina, coin, free jewel).
		needsCapacity := false
		for _, gi := range staticCandidates {
			if gi.stamina != 0 || gi.coin != 0 || gi.freeJewel != 0 {
				needsCapacity = true
				break
			}
		}
		var accepted []groupInfo
		if !needsCapacity {
			accepted = staticCandidates
		} else {
			var prof struct {
				PlayerRank           int32 `gorm:"column:player_rank"`
				CurrentStamina       int32 `gorm:"column:current_stamina"`
				MaxStaminaRestoredAt int64 `gorm:"column:max_stamina_restored_at"`
			}
			if err := tx.WithContext(ctx).Raw(`SELECT player_rank, current_stamina, max_stamina_restored_at FROM user_profiles WHERE user_id = ?`, accountID).Scan(&prof).Error; err != nil {
				return err
			}
			staminaNow, _ := resolvePiStamina(prof.CurrentStamina, maxStaminaForRank(s.masterDB(), prof.PlayerRank), prof.MaxStaminaRestoredAt, now)
			stamina := int64(staminaNow)
			wallets := readWalletTotals(ctx, tx, accountID)
			coin := wallets[2][0] + wallets[2][1]
			freeJewel := wallets[1][1]
			for _, gi := range staticCandidates {
				if stamina+gi.stamina > maximumStoredStamina ||
					coin+gi.coin > 999999999 ||
					freeJewel+gi.freeJewel > int64(math.MaxInt32) {
					continue
				}
				accepted = append(accepted, gi)
				stamina += gi.stamina
				coin += gi.coin
				freeJewel += gi.freeJewel
			}
		}

		specTotals := map[thingGrantSpec]int64{}
		specOrder := []thingGrantSpec{}
		claimedMessageIDs := map[int64]bool{}
		for _, gi := range accepted {
			for _, r := range gi.rows {
				if r.AttachmentID == nil {
					continue
				}
				spec := thingGrantSpec{Type: protocol.ThingTypes(r.ResourceType), MasterID: r.ResourceMasterID, Quantity: r.Quantity}
				if _, ok := specTotals[spec]; !ok {
					specOrder = append(specOrder, spec)
				}
				specTotals[spec] += r.Quantity
				claimedMessageIDs[r.MessageID] = true
			}
		}
		specs := make([]thingGrantSpec, 0, len(specOrder))
		for _, sp := range specOrder {
			sp.Quantity = specTotals[sp]
			specs = append(specs, sp)
		}
		grantRes, err := s.grantRewards(ctx, tx, accountID, specs, now)
		if err != nil {
			return err
		}

		if len(claimedMessageIDs) > 0 {
			msgIDs := make([]int64, 0, len(claimedMessageIDs))
			for id := range claimedMessageIDs {
				msgIDs = append(msgIDs, id)
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE mail_recipients SET claimed_at = ?, read_at = COALESCE(read_at, ?)
				WHERE user_id = ? AND message_id IN ? AND claimed_at IS NULL AND deleted_at IS NULL`,
				now, now, accountID, msgIDs).Error; err != nil {
				return err
			}
		}

		updates := append([]protocol.IDataObjectUnion{}, grantRes.updates...)
		for _, gi := range accepted {
			var first *piInboxRow
			for i := range gi.rows {
				if gi.rows[i].AttachmentID == nil {
					continue
				}
				if first == nil || (gi.rows[i].AttachmentID != nil && first.AttachmentID != nil && *gi.rows[i].AttachmentID < *first.AttachmentID) {
					first = &gi.rows[i]
				}
			}
			if first == nil {
				continue
			}
			isTimeLimited := first.ExpiresAt != nil && *first.ExpiresAt > 0
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Inbox{
				Id:             gi.inboxID,
				ThingType:      protocol.ThingTypes(first.ResourceType),
				ThingId:        first.ResourceMasterID,
				ThingQuantity:  int32(first.Quantity),
				IsTimeLimited:  isTimeLimited,
				HasReceived:    true,
				Title:          first.Title,
				Description:    first.Body,
				SentAt:         time.UnixMilli(first.DeliveredAt).UTC(),
				ReceivedAt:     &nowT,
				ReceiveLimitAt: timeOrZero(first.ExpiresAt),
			}})
		}
		received := grantRes.received
		if received == nil {
			received = []*protocol.ReceivedThing{}
		}
		out = PartyInboxResult[*protocol.InboxReceiveResult]{
			Payload: &protocol.InboxReceiveResult{
				ReceivedThings:      received,
				HasNotReceiveThings: len(accepted) != len(requested),
			},
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func timeOrZero(ms *int64) time.Time {
	if ms == nil || *ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(*ms).UTC()
}

func buildPositionCaseSQL(positions map[int64]int32) (string, []any) {
	keys := make([]int64, 0, len(positions))
	for k := range positions {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var sb strings.Builder
	args := make([]any, 0, len(keys)*2)
	for _, k := range keys {
		sb.WriteString(" WHEN ? THEN ?")
		args = append(args, k, positions[k])
	}
	return sb.String(), args
}
