package event

import (
	"context"
	"encoding/json"
	"sort"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Mission Pass Rewards ///////////////////

// MissionPassReceiveRewards claims mission pass free and unlocked premium phase rewards.
func (s *Service) MissionPassReceiveRewards(ctx context.Context, userID, missionPassID int64) (*EventMissionResult[*protocol.MissionPassRewardsResult], error) {
	res := newEMResult(&protocol.MissionPassRewardsResult{
		MissionPassRewards: []*protocol.ReceivedThing{},
		RewardResult:       protocol.MissionPassRewardStatus_NotReceived,
	})
	if s.d.MasterData == nil || s.d.MasterData.Current() == nil || s.d.MasterData.Current().MissionPassMaster == nil {
		return res, emError(404, "mission_pass_master_not_found", ErrEventMissionNotFound)
	}
	md := s.d.MasterData.Current()
	master, ok := md.MissionPassMaster.Find(missionPassID)
	if !ok {
		return res, emError(404, "mission_pass_master_not_found", ErrEventMissionNotFound)
	}
	now := s.nowTime()
	if (!master.StartDate.IsZero() && now.Before(master.StartDate)) || (!master.EndDate.IsZero() && !now.Before(master.EndDate)) {
		return res, emError(400, "mission_pass_not_active", ErrEventMissionNotEligible)
	}
	details := make([]*protocol.MissionPassDetailMaster, 0)
	if md.MissionPassDetailMaster != nil {
		for _, d := range md.MissionPassDetailMaster.All() {
			d := d
			if d.Phase > 0 && d.ClearPoint >= 0 && (d.MissionPassMasterId == nil || *d.MissionPassMasterId <= 0 || *d.MissionPassMasterId == missionPassID) {
				details = append(details, &d)
			}
		}
	}
	sort.SliceStable(details, func(i, j int) bool { return details[i].Phase < details[j].Phase })

	nowMs := now.UnixMilli()
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		var state struct {
			Points             int64  `gorm:"column:points"`
			PremiumUnlocked    bool   `gorm:"column:premium_unlocked"`
			FreeClaimedJSON    string `gorm:"column:free_claimed_json"`
			PremiumClaimedJSON string `gorm:"column:premium_claimed_json"`
			Found              int    `gorm:"column:found"`
		}
		rows, err := tx.Raw(`SELECT points, premium_unlocked, free_claimed_json::text AS free_claimed_json, premium_claimed_json::text AS premium_claimed_json, 1 AS found FROM mission_pass_states WHERE user_id = ? AND mission_pass_master_id = ? FOR UPDATE`, userID, missionPassID).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		if rows.Next() {
			if err := tx.ScanRows(rows, &state); err != nil {
				return err
			}
		}
		if state.Found == 0 {
			return emError(500, "mission_pass_state_missing", ErrEventMissionInvalid)
		}
		freeClaimed := make(map[int]bool)
		premClaimed := make(map[int]bool)
		_ = json.Unmarshal([]byte(state.FreeClaimedJSON), &freeClaimed)
		_ = json.Unmarshal([]byte(state.PremiumClaimedJSON), &premClaimed)
		points := state.Points
		if master.ItemMasterId > 0 {
			var itemQty int64
			_ = tx.Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, userID, int32(protocol.ThingTypes_Item), master.ItemMasterId).Scan(&itemQty).Error
			if itemQty > points {
				points = itemQty
			}
		}
		grants := make([]emRewardGrant, 0)
		anyClaimed := false
		notPaidSp := false
		for _, d := range details {
			if points < int64(d.ClearPoint) {
				continue
			}
			if !freeClaimed[int(d.Phase)] {
				for _, rw := range d.Rewards {
					if rw != nil && rw.ThingQuantity > 0 && !rw.IsSp {
						grants = append(grants, emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity})
					}
				}
				freeClaimed[int(d.Phase)] = true
				anyClaimed = true
			}
			if state.PremiumUnlocked && !premClaimed[int(d.Phase)] {
				for _, rw := range d.Rewards {
					if rw != nil && rw.ThingQuantity > 0 && rw.IsSp {
						grants = append(grants, emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity})
					}
				}
				premClaimed[int(d.Phase)] = true
				anyClaimed = true
			} else if !state.PremiumUnlocked {
				for _, rw := range d.Rewards {
					if rw != nil && rw.IsSp {
						notPaidSp = true
					}
				}
			}
		}
		freeArr := make([]int, 0, len(freeClaimed))
		for k := range freeClaimed {
			freeArr = append(freeArr, k)
		}
		sort.Ints(freeArr)
		premArr := make([]int, 0, len(premClaimed))
		for k := range premClaimed {
			premArr = append(premArr, k)
		}
		sort.Ints(premArr)
		freeJSON, _ := json.Marshal(freeArr)
		premJSON, _ := json.Marshal(premArr)
		if err := tx.Exec(
			`UPDATE mission_pass_states
			 SET points = ?, free_claimed_json = ?::jsonb, premium_claimed_json = ?::jsonb, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND mission_pass_master_id = ?`,
			points, string(freeJSON), string(premJSON), nowMs, userID, missionPassID,
		).Error; err != nil {
			return err
		}
		acc := newEMGrantAccumulator()
		if err := s.grantRewards(ctx, tx, userID, grants, acc); err != nil {
			return err
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload.MissionPassRewards = acc.receivedThings()
		res.Updates = append(res.Updates, acc.updates...)
		if anyClaimed {
			res.Payload.RewardResult = protocol.MissionPassRewardStatus_ReceiveSuccess
		} else if notPaidSp {
			res.Payload.RewardResult = protocol.MissionPassRewardStatus_NotPaidSpItem
		} else {
			res.Payload.RewardResult = protocol.MissionPassRewardStatus_NotReachedPoint
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, nil
}

/////////////////// Mission Point Exchange ///////////////////

// ExchangeMissionPoint exchanges paid jewel for active mission pass points.
func (s *Service) ExchangeMissionPoint(ctx context.Context, userID int64, unit int32) (*EventMissionResult[*protocol.BooleanResult], error) {
	res := newEMResult(&protocol.BooleanResult{IsSuccess: false})
	if unit <= 0 {
		return res, emError(400, "invalid_unit", ErrEventMissionInvalid)
	}
	md := s.d.MasterData.Current()
	var pass *protocol.MissionPassMaster
	if md != nil && md.MissionPassMaster != nil {
		now := s.nowTime()
		all := md.MissionPassMaster.All()
		sort.SliceStable(all, func(i, j int) bool {
			if !all[i].StartDate.Equal(all[j].StartDate) {
				return all[i].StartDate.After(all[j].StartDate)
			}
			return all[i].Id > all[j].Id
		})
		for i := range all {
			p := all[i]
			if (p.StartDate.IsZero() || !now.Before(p.StartDate)) && (p.EndDate.IsZero() || now.Before(p.EndDate)) {
				pass = &p
				break
			}
		}
	}
	if pass == nil || pass.ItemMasterId <= 0 {
		return res, emError(400, "no_active_mission_pass", ErrEventMissionNotEligible)
	}
	const paidJewelPerUnit = int64(200)
	const pointPerUnit = int64(400)
	const pointSoftLimit = int64(20000)
	const pointFinalLimit = int64(20399)
	cost := int64(unit) * paidJewelPerUnit
	gain := int64(unit) * pointPerUnit
	nowMs := s.nowMs()

	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		var paidJewel int64
		_ = tx.Raw(`SELECT paid_amount FROM asset_wallets WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0`, userID, emCurrencyJewel).Scan(&paidJewel).Error
		var curPoints int64
		_ = tx.Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, userID, int32(protocol.ThingTypes_Item), pass.ItemMasterId).Scan(&curPoints).Error
		maxPointUnits := int64(0)
		if curPoints < pointSoftLimit {
			maxPointUnits = (pointFinalLimit - curPoints) / pointPerUnit
		}
		if int64(unit) > maxPointUnits || cost > paidJewel {
			return emError(400, "insufficient_point_capacity_or_jewel", ErrEventMissionNotEligible)
		}
		res1 := tx.Exec(
			`UPDATE asset_wallets SET paid_amount = paid_amount - ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND currency_type = ? AND currency_master_id = 0 AND paid_amount >= ?`,
			cost, nowMs, userID, emCurrencyJewel, cost,
		)
		if res1.Error != nil {
			return res1.Error
		}
		if res1.RowsAffected == 0 {
			return emError(400, "insufficient_paid_jewel", ErrEventMissionNotEligible)
		}
		stock, objID, err := s.addStack(ctx, tx, userID, int32(protocol.ThingTypes_Item), pass.ItemMasterId, gain)
		if err != nil {
			return err
		}
		res.Payload.IsSuccess = true
		res.Updates = append(res.Updates,
			protocol.IDataObjectUnion{Value: &protocol.Item{Id: objID, ItemMasterId: pass.ItemMasterId, Stock: int32(stock)}},
			protocol.IDataObjectUnion{Value: s.readCurrency(ctx, tx, userID)},
		)
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, nil
}
