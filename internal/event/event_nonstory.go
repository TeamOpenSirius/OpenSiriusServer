package event

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"sort"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Event Box Gacha ///////////////////

// ResetEventBoxGacha resets a box gacha's state.
func (s *Service) ResetEventBoxGacha(ctx context.Context, userID, boxGachaMasterID int64) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	md := s.d.MasterData.Current()
	if md == nil || md.EventBoxGachaMaster == nil {
		return res, emError(404, "box_gacha_master_not_found", ErrEventMissionNotFound)
	}
	gacha, ok := md.EventBoxGachaMaster.Find(boxGachaMasterID)
	if !ok {
		return res, emError(404, "box_gacha_master_not_found", ErrEventMissionNotFound)
	}
	nowMs := s.nowMs()
	err := s.d.DB.WithContext(ctx).Exec(
		`INSERT INTO event_box_gacha_states (user_id, event_master_id, box_index, draw_count, remaining_json, updated_at)
		 VALUES (?, ?, 1, 0, '{}', ?)
		 ON CONFLICT (user_id, event_master_id)
		 DO UPDATE SET box_index = 1, draw_count = 0, remaining_json = '{}', updated_at = EXCLUDED.updated_at`,
		userID, gacha.EventMasterId, nowMs,
	).Error
	res.Payload.IsSuccess = err == nil
	return res, err
}

// RollEventBoxGacha consumes box gacha item stacks and rolls prizes.
func (s *Service) RollEventBoxGacha(ctx context.Context, userID, detailMasterID int64) (*EventMissionResult[*protocol.EventBoxGachaRollResult], error) {
	res := newEMResult(&protocol.EventBoxGachaRollResult{
		ReceivedThings:                      []*protocol.ReceivedThing{},
		DrawnEventBoxGachaBoxThingMasterIds: []int64{},
	})
	md := s.d.MasterData.Current()
	if md == nil || md.EventBoxGachaMaster == nil || md.EventBoxGachaBoxMaster == nil {
		return res, emError(404, "box_gacha_master_not_found", ErrEventMissionNotFound)
	}
	var gacha *protocol.EventBoxGachaMaster
	var detail *protocol.EventBoxGachaDetailMaster
	for _, g := range md.EventBoxGachaMaster.All() {
		for _, d := range g.Details {
			if d != nil && d.Id == detailMasterID {
				gg := g
				gacha = &gg
				detail = d
				break
			}
		}
		if gacha != nil {
			break
		}
	}
	if gacha == nil || detail == nil || gacha.EventMasterId <= 0 || gacha.RequiredItemMasterId <= 0 {
		return res, emError(404, "box_gacha_detail_master_not_found", ErrEventMissionNotFound)
	}
	prizeCount := int64(detail.PrizeCount)
	if prizeCount < 1 {
		prizeCount = 1
	}
	reqQty := int64(gacha.RequiredQuantity)
	if reqQty < 1 {
		reqQty = 1
	}
	cost := reqQty * prizeCount

	var boxes []protocol.EventBoxGachaBoxMaster
	for _, b := range md.EventBoxGachaBoxMaster.All() {
		if b.EventBoxGachaMasterId == gacha.Id && b.Id > 0 {
			boxes = append(boxes, b)
		}
	}
	sort.SliceStable(boxes, func(i, j int) bool {
		if boxes[i].Order != boxes[j].Order {
			return boxes[i].Order < boxes[j].Order
		}
		return boxes[i].Id < boxes[j].Id
	})
	if len(boxes) == 0 || len(boxes[0].BoxThings) == 0 {
		return res, emError(500, "box_gacha_box_master_not_found", ErrEventMissionInvalid)
	}
	things := make([]*protocol.EventBoxGachaBoxThingMaster, 0, len(boxes[0].BoxThings))
	for _, t := range boxes[0].BoxThings {
		if t != nil && t.ThingId > 0 && t.ThingQuantity > 0 {
			things = append(things, t)
		}
	}
	if len(things) == 0 {
		return res, emError(500, "box_gacha_box_things_empty", ErrEventMissionInvalid)
	}
	nowMs := s.nowMs()
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		stock, objID, err := s.consumeStack(ctx, tx, userID, gacha.RequiredItemMasterId, cost)
		if err != nil {
			return err
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.Item{
			Id: objID, ItemMasterId: gacha.RequiredItemMasterId, Stock: int32(stock),
		}})
		var remainingJSON string
		var drawCount int32
		var bxRow struct {
			RemainingJSON string `gorm:"column:remaining_json"`
			DrawCount     int32  `gorm:"column:draw_count"`
		}
		_ = tx.Raw(`SELECT remaining_json::text AS remaining_json, draw_count FROM event_box_gacha_states WHERE user_id = ? AND event_master_id = ? FOR UPDATE`, userID, gacha.EventMasterId).Scan(&bxRow).Error
		remainingJSON = bxRow.RemainingJSON
		drawCount = bxRow.DrawCount
		remaining := make(map[int64]int)
		if json.Unmarshal([]byte(remainingJSON), &remaining) != nil || len(remaining) == 0 {
			for _, t := range things {
				remaining[t.Id] = int(t.ThingQuantity)
			}
		}
		rng := rand.New(rand.NewSource(userID*2654435761 ^ nowMs ^ detailMasterID))
		grants := make([]emRewardGrant, 0, prizeCount)
		for i := int64(0); i < prizeCount; i++ {
			pool := make([]*protocol.EventBoxGachaBoxThingMaster, 0)
			for _, t := range things {
				if remaining[t.Id] > 0 {
					pool = append(pool, t)
				}
			}
			chosen := things
			if len(pool) > 0 {
				chosen = pool
			}
			pick := chosen[rng.Intn(len(chosen))]
			if len(pool) > 0 {
				remaining[pick.Id]--
			}
			grants = append(grants, emRewardGrant{Type: pick.ThingType, MasterID: pick.ThingId, Quantity: pick.ThingQuantity})
			res.Payload.DrawnEventBoxGachaBoxThingMasterIds = append(res.Payload.DrawnEventBoxGachaBoxThingMasterIds, pick.ThingId)
		}
		drawCount += int32(prizeCount)
		remBytes, _ := json.Marshal(remaining)
		if err := tx.Exec(
			`INSERT INTO event_box_gacha_states (user_id, event_master_id, box_index, draw_count, remaining_json, updated_at)
			 VALUES (?, ?, 1, ?, ?::jsonb, ?)
			 ON CONFLICT (user_id, event_master_id)
			 DO UPDATE SET draw_count = EXCLUDED.draw_count, remaining_json = EXCLUDED.remaining_json, updated_at = EXCLUDED.updated_at`,
			userID, gacha.EventMasterId, drawCount, string(remBytes), nowMs,
		).Error; err != nil {
			return err
		}
		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		res.Payload.ReceivedThings = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) consumeStack(ctx context.Context, db *gorm.DB, userID, itemMasterID, cost int64) (int64, int64, error) {
	var row emItemStackRow
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND item_type = ? AND item_master_id = ?", userID, int32(protocol.ThingTypes_Item), itemMasterID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, 0, emError(409, "insufficient_box_gacha_item", ErrEventMissionConflict)
	}
	if err != nil {
		return 0, 0, err
	}
	if row.Quantity < cost {
		return 0, 0, emError(409, "insufficient_box_gacha_item", ErrEventMissionConflict)
	}
	row.Quantity -= cost
	if err := db.WithContext(ctx).Exec(
		`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`,
		row.Quantity, s.nowMs(), userID, int32(protocol.ThingTypes_Item), itemMasterID,
	).Error; err != nil {
		return 0, 0, err
	}
	objID := row.ProtocolObjectID
	if objID <= 0 {
		objID = itemMasterID
	}
	return row.Quantity, objID, nil
}

/////////////////// Trial Party Event ///////////////////

// EditTrialPartyEventParty validates and persists a trial party event stage party.
func (s *Service) EditTrialPartyEventParty(ctx context.Context, userID int64, payload protocol.EditTrialPartyEventStagePartyPayload) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	if payload.TrialPartyEventStageMasterId <= 0 || len(payload.Slots) == 0 || len(payload.Slots) > 5 {
		return res, emError(400, "invalid_trial_party_payload", ErrEventMissionInvalid)
	}
	positions := make(map[int32]bool)
	for _, slot := range payload.Slots {
		if slot == nil || slot.Position < 1 || slot.Position > 5 || positions[slot.Position] || slot.TrialPartyCharacterMasterId <= 0 {
			return res, emError(400, "invalid_trial_party_slots", ErrEventMissionInvalid)
		}
		positions[slot.Position] = true
	}
	if payload.LeaderPosition < 1 || payload.LeaderPosition > 5 || !positions[payload.LeaderPosition] {
		return res, emError(400, "invalid_trial_party_slots", ErrEventMissionInvalid)
	}
	stageID := payload.TrialPartyEventStageMasterId
	nowMs := s.nowMs()
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		protoID := stageID
		if err := tx.Exec(
			`INSERT INTO trial_party_event_stage_parties (user_id, protocol_object_id, trial_party_event_stage_master_id, leader_position, created_at, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?, ?, 1)
			 ON CONFLICT (user_id, trial_party_event_stage_master_id)
			 DO UPDATE SET leader_position = EXCLUDED.leader_position, updated_at = EXCLUDED.updated_at, revision = trial_party_event_stage_parties.revision + 1`,
			userID, protoID, stageID, payload.LeaderPosition, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
		if err := tx.Exec(`DELETE FROM trial_party_event_stage_party_slots WHERE user_id = ? AND party_protocol_object_id = ?`, userID, protoID).Error; err != nil {
			return err
		}
		for _, slot := range payload.Slots {
			if err := tx.Exec(
				`INSERT INTO trial_party_event_stage_party_slots
				 (user_id, party_protocol_object_id, protocol_object_id, position, trial_party_character_master_id, trial_party_poster_master_id, trial_party_accessory_master_id, created_at, updated_at, revision)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
				userID, protoID, stageID*100+int64(slot.Position), slot.Position,
				slot.TrialPartyCharacterMasterId, slot.TrialPartyPosterMasterId, slot.TrialPartyAccessoryMasterId, nowMs, nowMs,
			).Error; err != nil {
				return err
			}
		}
		return nil
	})
	res.Payload.IsSuccess = err == nil
	return res, err
}
