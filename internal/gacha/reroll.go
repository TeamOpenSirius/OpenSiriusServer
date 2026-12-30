package gacha

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Reroll Result Queries ///////////////////

// GetReRollGachaResults returns saved reroll results for the given gacha detail ID.
func (s *Service) GetReRollGachaResults(
	ctx context.Context,
	userID, gachaDetailMasterID int64,
) (*protocol.GachaRollResult, error) {
	if gachaDetailMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_detail", StatusCode: 400}
	}
	md := s.MasterData.Current()
	master, _, ok := findGachaDetail(md, gachaDetailMasterID)
	if !ok || master.GachaType != protocol.GachaTypes_ReRoll {
		return nil, &GachaRejectedError{Reason: "not_reroll_gacha", StatusCode: 400}
	}
	var session gachaRerollSessionRecord
	err := s.DB.WithContext(ctx).
		Where("user_id = ? AND gacha_detail_master_id = ?", userID, gachaDetailMasterID).
		First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		var obj model.ProtocolDataObject
		legacyErr := s.DB.WithContext(ctx).
			Where(
				"user_id = ? AND object_type = ? AND object_key = ?",
				userID,
				"gacha_reroll",
				strconv.FormatInt(gachaDetailMasterID, 10),
			).
			First(&obj).Error
		if errors.Is(legacyErr, gorm.ErrRecordNotFound) {
			return nil, &GachaRejectedError{Reason: "reroll_not_started", StatusCode: 400}
		}
		if legacyErr != nil {
			return nil, legacyErr
		}
		var result protocol.GachaRollResult
		if err := json.Unmarshal([]byte(obj.PayloadJSON), &result); err != nil {
			return nil, err
		}
		return &result, nil
	}
	if err != nil {
		return nil, err
	}
	var candidateCount int64
	if err := s.DB.WithContext(ctx).Model(&gachaRerollCandidateRecord{}).
		Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
		Count(&candidateCount).Error; err != nil {
		return nil, err
	}
	if candidateCount == 0 {
		return nil, &GachaRejectedError{Reason: "reroll_result_not_found", StatusCode: 400}
	}
	var result protocol.GachaRollResult
	if err := json.Unmarshal([]byte(session.CurrentResultJSON), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

/////////////////// Reroll Decisions And Rolls ///////////////////

// DecideReRollGacha commits the current reroll candidates.
func (s *Service) DecideReRollGacha(
	ctx context.Context,
	userID, gachaDetailMasterID int64,
) (bool, error) {
	if gachaDetailMasterID <= 0 {
		return false, &GachaRejectedError{Reason: "invalid_gacha_detail", StatusCode: 400}
	}
	md := s.MasterData.Current()
	master, detail, ok := findGachaDetail(md, gachaDetailMasterID)
	if !ok || master.GachaType != protocol.GachaTypes_ReRoll {
		return false, &GachaRejectedError{Reason: "not_reroll_gacha", StatusCode: 400}
	}
	catalog, err := s.requireGachaCatalog(ctx, userID, master.Id)
	if err != nil {
		return false, err
	}
	nowMs := s.nowUTC().UnixMilli()
	err = s.withTx(ctx, func(tx *gorm.DB) error {
		var session gachaRerollSessionRecord
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND gacha_detail_master_id = ?", userID, gachaDetailMasterID).
			First(&session).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return &GachaRejectedError{Reason: "reroll_not_started", StatusCode: 400}
		}
		if err != nil {
			return err
		}
		if session.IsDecided {
			return nil
		}
		var candidateRows []gachaRerollCandidateRecord
		if err := tx.WithContext(ctx).
			Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
			Order("sequence").
			Find(&candidateRows).Error; err != nil {
			return err
		}
		if len(candidateRows) == 0 || len(candidateRows) != int(detail.PrizeCount) {
			return &GachaRejectedError{Reason: "reroll_result_not_found", StatusCode: 400}
		}
		drawn := make([]gachaDrawCandidate, 0, len(candidateRows))
		for _, row := range candidateRows {
			var pickup *int32
			for _, thing := range master.Things {
				if thing != nil && thing.ThingId == row.ResultMasterID &&
					thing.ThingType == protocol.ThingTypes(row.ResultType) {
					if thing.PickupOrder != nil {
						value := *thing.PickupOrder
						pickup = &value
					}
					break
				}
			}
			rarity := 0
			if row.Rarity != nil {
				rarity = int(*row.Rarity)
			}
			drawn = append(drawn, gachaDrawCandidate{
				Candidate: gachaCandidate{
					ThingMasterID: row.ResultMasterID,
					Type:          protocol.ThingTypes(row.ResultType),
					Quantity:      int32(row.Quantity),
					Rarity:        rarity,
					PickupOrder:   pickup,
				},
				IsGuaranteed: row.IsGuaranteed,
			})
		}
		state, err := s.ensureGachaStateForUpdate(ctx, tx, userID, master.Id, nowMs)
		if err != nil {
			return err
		}
		currentRollCount := state.DrawCount
		rewardPlan := gachaResolveRewardPlan(master, detail, currentRollCount, detail.PrizeCount)
		results, err := s.grantGachaCandidates(ctx, tx, userID, md, catalog, drawn, nowMs)
		if err != nil {
			return err
		}
		if err := s.grantGachaRewardPlan(ctx, tx, userID, md, rewardPlan, nowMs); err != nil {
			return err
		}
		if _, err := s.writeGachaStateAfterDraw(
			ctx,
			tx,
			userID,
			master.Id,
			state,
			detail.PrizeCount,
			nowMs,
		); err != nil {
			return err
		}
		result := gachaBuildRollResult(gachaDetailMasterID, results, rewardPlan)
		operationID := fmt.Sprintf("gacha-reroll-decide:%d:%s", userID, randomHex(16))
		cost := gachaCost{
			TicketMasterID: session.TicketMasterID,
			TicketCount:    session.TicketQuantity,
		}
		if err := s.insertGachaDraw(
			ctx,
			tx,
			operationID,
			userID,
			master.Id,
			gachaDetailMasterID,
			detail.PrizeCount,
			cost,
			drawn,
			result,
			nowMs,
		); err != nil {
			return err
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return tx.WithContext(ctx).Model(&gachaRerollSessionRecord{}).
			Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
			Updates(map[string]any{
				"is_decided":          true,
				"current_result_json": string(raw),
				"decided_at":          nowMs,
				"updated_at":          nowMs,
				"revision":            gorm.Expr("revision + 1"),
			}).Error
	})
	if err != nil {
		return false, err
	}
	_ = s.DB.WithContext(ctx).
		Where(
			"user_id = ? AND object_type = ? AND object_key = ?",
			userID,
			"gacha_reroll",
			strconv.FormatInt(gachaDetailMasterID, 10),
		).
		Delete(&model.ProtocolDataObject{}).Error
	return true, nil
}

// rollGachaReroll starts a reroll session or replaces its current candidate set.
func (s *Service) rollGachaReroll(
	ctx context.Context,
	userID int64,
	md *protocol.MasterDatabase,
	master *protocol.GachaMaster,
	detail *protocol.GachaDetailMaster,
) (*protocol.GachaRollResult, error) {
	catalog, err := s.requireGachaCatalog(ctx, userID, master.Id)
	if err != nil {
		return nil, err
	}
	prizeCount := detail.PrizeCount
	if prizeCount <= 0 || len(catalog.Candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_lineup", StatusCode: 400}
	}
	nowTime := s.nowUTC()
	nowMs := nowTime.UnixMilli()
	periodKey := gachaDailyPeriodKey(nowTime)
	var result *protocol.GachaRollResult
	err = s.withTx(ctx, func(tx *gorm.DB) error {
		var session gachaRerollSessionRecord
		err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
			First(&session).Error
		sessionExists := err == nil
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if sessionExists && session.IsDecided {
			return &GachaRejectedError{Reason: "reroll_already_decided", StatusCode: 400}
		}
		if !sessionExists {
			var formalDrawCount int64
			if err := tx.WithContext(ctx).Model(&gachaDrawRecord{}).
				Where("user_id = ? AND gacha_detail_master_id = ?", userID, detail.Id).
				Count(&formalDrawCount).Error; err != nil {
				return err
			}
			if formalDrawCount > 0 {
				return &GachaRejectedError{
					Reason:     "reroll_legacy_already_committed",
					StatusCode: 400,
				}
			}
			if err := s.validateGachaRollLimits(ctx, tx, userID, detail, periodKey); err != nil {
				return err
			}
			cost, err := s.consumeGachaCost(ctx, tx, userID, detail, nowMs)
			if err != nil {
				return err
			}
			currentRollCount, err := s.currentGachaDrawCount(ctx, tx, userID, master.Id)
			if err != nil {
				return err
			}
			drawn, err := gachaDrawCandidates(catalog, detail, currentRollCount)
			if err != nil {
				return err
			}
			rewardPlan := gachaResolveRewardPlan(master, detail, currentRollCount, prizeCount)
			result = gachaBuildRollResult(
				detail.Id,
				emptyGachaCandidateResults(drawn),
				rewardPlan,
			)
			raw, err := json.Marshal(result)
			if err != nil {
				return err
			}
			operationID := fmt.Sprintf("gacha-reroll-start:%d:%s", userID, randomHex(16))
			session = gachaRerollSessionRecord{
				UserID:              userID,
				GachaMasterID:       master.Id,
				GachaDetailMasterID: detail.Id,
				InitialOperationID:  operationID,
				TicketMasterID:      cost.TicketMasterID,
				TicketQuantity:      cost.TicketCount,
				CurrentResultJSON:   string(raw),
				CreatedAt:           nowMs,
				UpdatedAt:           nowMs,
				Revision:            1,
			}
			if err := tx.WithContext(ctx).Create(&session).Error; err != nil {
				return err
			}
			if err := s.replaceGachaRerollCandidates(ctx, tx, userID, master.Id, drawn); err != nil {
				return err
			}
			if err := s.incrementGachaDetailUsage(
				ctx,
				tx,
				userID,
				detail.Id,
				periodKey,
				nowMs,
			); err != nil {
				return err
			}
			_ = s.upsertProtocolObject(
				ctx,
				tx,
				userID,
				"gacha_reroll",
				strconv.FormatInt(detail.Id, 10),
				detail.Id,
				string(raw),
				nowMs,
			)
			return nil
		}

		if master.ReRollLimit != nil {
			if *master.ReRollLimit < 0 {
				return &GachaRejectedError{Reason: "invalid_reroll_limit", StatusCode: 400}
			}
			if session.RerollCount >= int64(*master.ReRollLimit) {
				return &GachaRejectedError{Reason: "reroll_limit_reached", StatusCode: 400}
			}
		}
		currentRollCount, err := s.currentGachaDrawCount(ctx, tx, userID, master.Id)
		if err != nil {
			return err
		}
		drawn, err := gachaDrawCandidates(catalog, detail, currentRollCount)
		if err != nil {
			return err
		}
		rewardPlan := gachaResolveRewardPlan(master, detail, currentRollCount, prizeCount)
		result = gachaBuildRollResult(
			session.GachaDetailMasterID,
			emptyGachaCandidateResults(drawn),
			rewardPlan,
		)
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if err := s.replaceGachaRerollCandidates(ctx, tx, userID, master.Id, drawn); err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&gachaRerollSessionRecord{}).
			Where("user_id = ? AND gacha_master_id = ?", userID, master.Id).
			Updates(map[string]any{
				"reroll_count":        gorm.Expr("reroll_count + 1"),
				"current_result_json": string(raw),
				"updated_at":          nowMs,
				"revision":            gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		_ = s.upsertProtocolObject(
			ctx,
			tx,
			userID,
			"gacha_reroll",
			strconv.FormatInt(detail.Id, 10),
			detail.Id,
			string(raw),
			nowMs,
		)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

/////////////////// Reroll Candidate Persistence ///////////////////

func emptyGachaCandidateResults(
	drawn []gachaDrawCandidate,
) []*protocol.GachaThingResult {
	out := make([]*protocol.GachaThingResult, 0, len(drawn))
	for _, entry := range drawn {
		out = append(out, &protocol.GachaThingResult{
			ReceivedThings: []*protocol.ReceivedThing{
				ReceivedThing(
					entry.Candidate.Type,
					entry.Candidate.ThingMasterID,
					int64(entry.Candidate.Quantity),
				),
			},
			AdditionalReceivedThings: []*protocol.ReceivedThing{},
		})
	}
	return out
}

func (s *Service) replaceGachaRerollCandidates(
	ctx context.Context,
	tx *gorm.DB,
	userID, masterID int64,
	drawn []gachaDrawCandidate,
) error {
	if err := tx.WithContext(ctx).
		Where("user_id = ? AND gacha_master_id = ?", userID, masterID).
		Delete(&gachaRerollCandidateRecord{}).Error; err != nil {
		return err
	}
	rows := make([]gachaRerollCandidateRecord, 0, len(drawn))
	for index, entry := range drawn {
		rarity := int32(entry.Candidate.Rarity)
		rows = append(rows, gachaRerollCandidateRecord{
			UserID:         userID,
			GachaMasterID:  masterID,
			Sequence:       int32(index + 1),
			ResultType:     int32(entry.Candidate.Type),
			ResultMasterID: entry.Candidate.ThingMasterID,
			Quantity:       int64(entry.Candidate.Quantity),
			Rarity:         &rarity,
			IsGuaranteed:   entry.IsGuaranteed,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.WithContext(ctx).Create(&rows).Error
}
