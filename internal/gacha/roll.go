package gacha

import (
	"context"
	"fmt"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

// RollGacha executes a transactional MasterMemory-driven gacha roll.
func (s *Service) RollGacha(
	ctx context.Context,
	userID, gachaDetailMasterID int64,
) (*protocol.GachaRollResult, error) {
	if userID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_user_id", StatusCode: 400}
	}
	if gachaDetailMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_detail", StatusCode: 400}
	}
	md := s.MasterData.Current()
	master, detail, ok := findGachaDetail(md, gachaDetailMasterID)
	if !ok {
		return nil, &GachaRejectedError{Reason: "gacha_detail_not_found", StatusCode: 400}
	}
	if master.GachaType == protocol.GachaTypes_ReRoll {
		return s.rollGachaReroll(ctx, userID, md, master, detail)
	}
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
		if err := s.validateGachaRollLimits(ctx, tx, userID, detail, periodKey); err != nil {
			return err
		}
		cost, err := s.consumeGachaCost(ctx, tx, userID, detail, nowMs)
		if err != nil {
			return err
		}
		state, err := s.ensureGachaStateForUpdate(ctx, tx, userID, master.Id, nowMs)
		if err != nil {
			return err
		}
		currentRollCount := state.DrawCount
		drawn, err := gachaDrawCandidates(catalog, detail, currentRollCount)
		if err != nil {
			return err
		}
		rewardPlan := gachaResolveRewardPlan(master, detail, currentRollCount, prizeCount)
		results, err := s.grantGachaCandidates(ctx, tx, userID, md, catalog, drawn, nowMs)
		if err != nil {
			return err
		}
		if err := s.grantGachaRewardPlan(ctx, tx, userID, md, rewardPlan, nowMs); err != nil {
			return err
		}
		newRollCount, err := s.writeGachaStateAfterDraw(
			ctx,
			tx,
			userID,
			master.Id,
			state,
			prizeCount,
			nowMs,
		)
		if err != nil {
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
		result = gachaBuildRollResult(gachaDetailMasterID, results, rewardPlan)
		operationID := fmt.Sprintf("gacha:%d:%s", userID, randomHex(16))
		if err := s.insertGachaDraw(
			ctx,
			tx,
			operationID,
			userID,
			master.Id,
			gachaDetailMasterID,
			prizeCount,
			cost,
			drawn,
			result,
			nowMs,
		); err != nil {
			return err
		}
		_ = newRollCount
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
