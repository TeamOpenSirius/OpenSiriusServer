package shop

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Market State And Result ///////////////////

// GetOrRefreshMarket initializes or refreshes the user's daily market slots.
func (s *Service) GetOrRefreshMarket(
	ctx context.Context,
	userID int64,
) (*protocol.MarketResult, []protocol.IDataObjectUnion, error) {
	if userID <= 0 {
		return nil, nil, &ShopRejectedError{Reason: "invalid_user_id", StatusCode: 400}
	}

	now := s.nowUTC()
	nowMs := now.UnixMilli()
	refreshBoundaryMs := marketAutomaticRefreshBoundary(now).UnixMilli()
	groups := marketMasterGroups(s.MasterData.Current())

	var result *protocol.MarketResult
	var updates []protocol.IDataObjectUnion
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var accountID int64
		if err := tx.WithContext(ctx).
			Raw(`SELECT id FROM auth_accounts WHERE id = ?`, userID).
			Scan(&accountID).Error; err != nil {
			return err
		}
		if accountID == 0 {
			return fmt.Errorf("market account does not exist account_id=%d", userID)
		}

		var state userMarketStateRecord
		stateErr := tx.WithContext(ctx).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ?", userID).
			Take(&state).Error
		if stateErr != nil && !errors.Is(stateErr, gorm.ErrRecordNotFound) {
			return stateErr
		}

		if errors.Is(stateErr, gorm.ErrRecordNotFound) {
			protocolObjectID, err := db.NextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			state = userMarketStateRecord{
				UserID:           userID,
				ProtocolObjectID: protocolObjectID,
				Generation:       1,
				LastRefreshedAt:  nowMs,
				RefreshTimes:     0,
				UpdatedAt:        nowMs,
				Revision:         1,
			}
			if err := tx.WithContext(ctx).Create(&state).Error; err != nil {
				return err
			}
			if err := replaceMarketSlots(
				ctx,
				tx,
				userID,
				state.Generation,
				groups,
				nowMs,
			); err != nil {
				return err
			}
		} else {
			slots, err := readMarketSlots(ctx, tx, userID, state.Generation)
			if err != nil {
				return err
			}
			automaticRefresh := state.LastRefreshedAt < refreshBoundaryMs
			invalidSlots := !marketSlotsValid(slots, groups)
			dailyRefreshReset :=
				marketDailyPeriodKey(time.UnixMilli(state.LastRefreshedAt)) !=
					marketDailyPeriodKey(now)
			if automaticRefresh || invalidSlots || dailyRefreshReset {
				previousGeneration := state.Generation
				if automaticRefresh || invalidSlots {
					state.Generation++
				}
				if automaticRefresh || dailyRefreshReset {
					state.LastRefreshedAt = nowMs
				}
				if dailyRefreshReset {
					state.RefreshTimes = 0
				}
				state.UpdatedAt = nowMs
				update := tx.WithContext(ctx).
					Model(&userMarketStateRecord{}).
					Where("user_id = ? AND generation = ?", userID, previousGeneration).
					Updates(map[string]any{
						"generation":        state.Generation,
						"last_refreshed_at": state.LastRefreshedAt,
						"refresh_times":     state.RefreshTimes,
						"updated_at":        nowMs,
						"revision":          gorm.Expr("revision + 1"),
					})
				if update.Error != nil {
					return update.Error
				}
				if update.RowsAffected != 1 {
					return fmt.Errorf("concurrent market generation update was rejected")
				}
				if automaticRefresh || invalidSlots {
					if err := tx.WithContext(ctx).
						Where("user_id = ?", userID).
						Delete(&userMarketSlotRecord{}).Error; err != nil {
						return err
					}
					if err := replaceMarketSlots(
						ctx,
						tx,
						userID,
						state.Generation,
						groups,
						nowMs,
					); err != nil {
						return err
					}
				}
			}
		}

		finalSlots, err := readMarketSlots(ctx, tx, userID, state.Generation)
		if err != nil {
			return err
		}
		things := make([]*protocol.MarketThing, 0, len(finalSlots))
		for _, slot := range finalSlots {
			var discountPercent *int32
			if slot.DiscountPercent != nil {
				value := *slot.DiscountPercent
				discountPercent = &value
			}
			things = append(things, &protocol.MarketThing{
				FrameNumber:              slot.FrameNumber,
				MarketFrameThingMasterId: slot.MarketFrameThingMasterID,
				HasPurchased:             slot.HasPurchased,
				DiscountPercent:          discountPercent,
			})
		}
		result = &protocol.MarketResult{
			Things:                  things,
			RequiredJewelForRefresh: marketRequiredJewelForRefresh(state.RefreshTimes),
		}
		updates = []protocol.IDataObjectUnion{{
			Key: 64,
			Value: &protocol.Market{
				Id:              state.ProtocolObjectID,
				LastRefreshedAt: core.JSTWireTimeFromMs(state.LastRefreshedAt),
				RefreshTimes:    state.RefreshTimes,
			},
		}}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return result, updates, nil
}

/////////////////// Market Master And Slot Helpers ///////////////////

// marketMasterGroups groups market master candidates by their frame number.
func marketMasterGroups(md *protocol.MasterDatabase) []marketMasterGroup {
	if md == nil || md.MarketFrameThingMaster == nil {
		return []marketMasterGroup{}
	}
	grouped := make(map[int64][]protocol.MarketFrameThingMaster)
	for _, master := range md.MarketFrameThingMaster.All() {
		if master.Id <= 0 {
			continue
		}
		frameNumber := master.Id / 100
		if frameNumber <= 0 {
			continue
		}
		grouped[frameNumber] = append(grouped[frameNumber], master)
	}
	frameNumbers := make([]int64, 0, len(grouped))
	for frameNumber := range grouped {
		frameNumbers = append(frameNumbers, frameNumber)
	}
	sort.Slice(frameNumbers, func(i, j int) bool {
		return frameNumbers[i] < frameNumbers[j]
	})
	groups := make([]marketMasterGroup, 0, len(frameNumbers))
	for _, frameNumber := range frameNumbers {
		candidates := grouped[frameNumber]
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].Id < candidates[j].Id
		})
		groups = append(groups, marketMasterGroup{
			frameNumber: frameNumber,
			candidates:  candidates,
		})
	}
	return groups
}

// marketSlotsValid checks that persisted slots still match the loaded master catalog.
func marketSlotsValid(
	slots []userMarketSlotRecord,
	groups []marketMasterGroup,
) bool {
	if len(slots) != len(groups) {
		return false
	}
	validMasters := make(map[int64]map[int64]struct{}, len(groups))
	for _, group := range groups {
		masters := make(map[int64]struct{}, len(group.candidates))
		for _, candidate := range group.candidates {
			masters[candidate.Id] = struct{}{}
		}
		validMasters[group.frameNumber] = masters
	}
	for _, slot := range slots {
		masters, ok := validMasters[slot.FrameNumber]
		if !ok {
			return false
		}
		if _, ok := masters[slot.MarketFrameThingMasterID]; !ok {
			return false
		}
	}
	return true
}

// replaceMarketSlots deterministically selects and stores one candidate per frame.
func replaceMarketSlots(
	ctx context.Context,
	tx *gorm.DB,
	userID, generation int64,
	groups []marketMasterGroup,
	nowMs int64,
) error {
	if len(groups) == 0 {
		return nil
	}
	rows := make([]userMarketSlotRecord, 0, len(groups))
	for _, group := range groups {
		if len(group.candidates) == 0 {
			continue
		}
		candidateIndex := resolveMarketCandidateIndex(
			userID,
			generation,
			group.frameNumber,
			len(group.candidates),
		)
		rows = append(rows, userMarketSlotRecord{
			UserID:                   userID,
			Generation:               generation,
			FrameNumber:              group.frameNumber,
			MarketFrameThingMasterID: group.candidates[candidateIndex].Id,
			CreatedAt:                nowMs,
			UpdatedAt:                nowMs,
			Revision:                 1,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.WithContext(ctx).Create(&rows).Error
}

func readMarketSlots(
	ctx context.Context,
	tx *gorm.DB,
	userID, generation int64,
) ([]userMarketSlotRecord, error) {
	slots := make([]userMarketSlotRecord, 0)
	err := tx.WithContext(ctx).
		Where("user_id = ? AND generation = ?", userID, generation).
		Order("frame_number ASC").
		Find(&slots).Error
	return slots, err
}

func resolveMarketCandidateIndex(
	userID, generation, frameNumber int64,
	candidateCount int,
) int {
	value := uint64(userID)
	value ^= uint64(generation) * uint64(0x9E3779B97F4A7C15)
	value ^= uint64(frameNumber) * uint64(0xBF58476D1CE4E5B9)
	value = (value ^ (value >> 30)) * uint64(0xBF58476D1CE4E5B9)
	value = (value ^ (value >> 27)) * uint64(0x94D049BB133111EB)
	value ^= value >> 31
	return int(value % uint64(candidateCount))
}

// marketAutomaticRefreshBoundary returns the latest scheduled market refresh boundary.
func marketAutomaticRefreshBoundary(now time.Time) time.Time {
	jst := now.In(core.JST)
	date := time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, core.JST)
	switch {
	case jst.Hour() >= 23:
		return date.Add(23 * time.Hour)
	case jst.Hour() >= 11:
		return date.Add(11 * time.Hour)
	default:
		return date.AddDate(0, 0, -1).Add(23 * time.Hour)
	}
}

func marketDailyPeriodKey(now time.Time) string {
	return "daily:" + now.In(core.JST).Add(-5*time.Hour).Format("2006-01-02")
}

func marketRequiredJewelForRefresh(refreshTimes int32) *int32 {
	prices := [...]int32{10, 20, 30, 30, 30, 50, 50, 50, 50, 50}
	if refreshTimes < 0 || refreshTimes >= int32(len(prices)) {
		return nil
	}
	value := prices[refreshTimes]
	return &value
}

// EmptyMarketResult returns an empty MarketResult.
func (s *Service) EmptyMarketResult() *protocol.MarketResult {
	return &protocol.MarketResult{Things: []*protocol.MarketThing{}}
}
