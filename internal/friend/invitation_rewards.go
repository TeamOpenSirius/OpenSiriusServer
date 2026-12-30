package friend

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Invitation Reward Validation ///////////////////

// isValidThingType reports whether valid thing type.
func isValidThingType(value protocol.ThingTypes) bool {
	switch value {
	case protocol.ThingTypes_Item,
		protocol.ThingTypes_Character,
		protocol.ThingTypes_Poster,
		protocol.ThingTypes_Accessory,
		protocol.ThingTypes_Costume,
		protocol.ThingTypes_Trophy,
		protocol.ThingTypes_Stamp,
		protocol.ThingTypes_Nameplate,
		protocol.ThingTypes_NameColor,
		protocol.ThingTypes_Bomb,
		protocol.ThingTypes_Note,
		protocol.ThingTypes_Coin,
		protocol.ThingTypes_Jewel,
		protocol.ThingTypes_Music,
		protocol.ThingTypes_Stamina,
		protocol.ThingTypes_Decoration,
		protocol.ThingTypes_AlbumTheme,
		protocol.ThingTypes_NameBaseColor,
		protocol.ThingTypes_IconFrame,
		protocol.ThingTypes_HomeSkin:
		return true
	default:
		return false
	}
}

/////////////////// Invitation Reward Claims ///////////////////

// ReceiveFriendInvitationRewards grants all currently claimable stage rewards.
func (c *Service) ReceiveFriendInvitationRewards(
	ctx context.Context,
	userID int64,
	missionMasterIDs []int64,
) ([]*protocol.ReceivedThing, []protocol.IDataObjectUnion, error) {
	if len(missionMasterIDs) == 0 || len(missionMasterIDs) > 64 {
		return nil, nil, &DomainStateError{Reason: "invalid_mission_master_ids", StatusCode: 400}
	}
	requestedIDs := make([]int64, 0, len(missionMasterIDs))
	seenRequested := map[int64]struct{}{}
	for _, id := range missionMasterIDs {
		if id <= 0 {
			return nil, nil, &DomainStateError{Reason: "invalid_mission_master_ids", StatusCode: 400}
		}
		if _, exists := seenRequested[id]; !exists {
			seenRequested[id] = struct{}{}
			requestedIDs = append(requestedIDs, id)
		}
	}
	nowTime := c.Clock.NowUTC()
	nowMs := nowTime.UnixMilli()
	md := c.masterDatabase()
	if md == nil || md.FriendInvitationMissionMaster == nil {
		return nil, nil, &DomainStateError{
			Reason: "invitation_mission_master_not_found", StatusCode: 404,
		}
	}
	received := make([]*protocol.ReceivedThing, 0)
	updates := make([]protocol.IDataObjectUnion, 0)
	err := dbpkg.WithSerializableTx(ctx, c.DB, func(tx *gorm.DB) error {
		var state friendInvitationStateRecord
		err := tx.WithContext(ctx).Where("user_id = ?", userID).Take(&state).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return &DomainStateError{Reason: "invitation_state_missing", StatusCode: 500}
		}
		if err != nil {
			return err
		}
		progress, err := c.readFriendInvitationProgress(ctx, tx, userID, state)
		if err != nil {
			return err
		}
		stateDocument := parseInvitationStateJSON(state.StateJSON)
		receivedStageIDs := invitationReceivedStageIDsFromJSON(stateDocument)
		importedReceived, err := c.readInvitationReceivedStageIDs(ctx, tx, userID, state.StateJSON)
		if err != nil {
			return err
		}
		for id := range importedReceived {
			receivedStageIDs[id] = struct{}{}
		}
		claimedStages := 0
		type rewardRequest struct {
			thingType protocol.ThingTypes
			masterID  int64
			quantity  int64
		}
		rewards := make([]rewardRequest, 0)
		missionObjects := make([]*protocol.FriendInvitationMission, 0)
		for _, missionID := range requestedIDs {
			master, found := md.FriendInvitationMissionMaster.Find(missionID)
			if !found {
				return &DomainStateError{
					Reason: "invitation_mission_master_not_found", StatusCode: 404,
				}
			}
			startAt := core.MasterJSTInstant(master.StartDate)
			endAt := core.MasterJSTInstant(master.EndDate)
			if master.StartDate.IsZero() || master.EndDate.IsZero() ||
				nowTime.Before(startAt) || !nowTime.Before(endAt) {
				return &DomainStateError{
					Reason: "invitation_mission_not_active", StatusCode: 400,
				}
			}
			currentCount := resolveFriendInvitationCurrentCount(missionID, progress)
			stages := append([]*protocol.FriendInvitationMissionStageMaster(nil), master.Stages...)
			sort.Slice(stages, func(i, j int) bool {
				if stages[i].MissionStageOrder != stages[j].MissionStageOrder {
					return stages[i].MissionStageOrder < stages[j].MissionStageOrder
				}
				return stages[i].Id < stages[j].Id
			})
			for _, stage := range stages {
				if stage == nil || stage.Id <= 0 {
					continue
				}
				cleared := currentCount >= stage.GoalCount
				_, stageReceived := receivedStageIDs[stage.Id]
				if cleared && !stageReceived {
					if len(stage.Rewards) == 0 {
						return &DomainStateError{
							Reason: "invitation_mission_reward_missing", StatusCode: 500,
						}
					}
					for _, reward := range stage.Rewards {
						if reward == nil || !isValidThingType(reward.ThingType) ||
							reward.ThingId <= 0 || reward.ThingQuantity <= 0 {
							return &DomainStateError{
								Reason: "invalid_invitation_mission_reward", StatusCode: 500,
							}
						}
						rewards = append(rewards, rewardRequest{
							thingType: reward.ThingType,
							masterID:  reward.ThingId,
							quantity:  int64(reward.ThingQuantity),
						})
					}
					claimedStages++
					receivedStageIDs[stage.Id] = struct{}{}
					stageReceived = true
				}
				missionObjects = append(missionObjects, &protocol.FriendInvitationMission{
					Id:                                   stage.Id,
					FriendInvitationMissionMasterId:      missionID,
					FriendInvitationMissionStageMasterId: stage.Id,
					CurrentCount:                         currentCount,
					IsCleared:                            cleared && !stageReceived,
					IsRewardReceived:                     stageReceived,
				})
			}
		}
		if claimedStages == 0 {
			return &DomainStateError{
				Reason: "invitation_mission_reward_not_claimable", StatusCode: 409,
			}
		}
		requestedQuantity := int64(0)
		creditedQuantity := int64(0)
		granted := make([]*protocol.ReceivedThing, 0)
		rewardCurrencies := false
		itemIDs := make(map[int64]struct{})
		for _, reward := range rewards {
			requestedQuantity += reward.quantity
			grantMasterID := reward.masterID
			if reward.thingType == protocol.ThingTypes_Jewel ||
				reward.thingType == protocol.ThingTypes_Coin ||
				reward.thingType == protocol.ThingTypes_Stamina {
				grantMasterID = 0
				rewardCurrencies = true
			}
			if reward.thingType == protocol.ThingTypes_Item {
				itemIDs[reward.masterID] = struct{}{}
			}
			if c.hooks.GrantThing == nil {
				return errors.New("friend reward grant hook is not configured")
			}
			things, err := c.hooks.GrantThing(
				ctx, tx, userID, md, reward.thingType,
				grantMasterID, reward.quantity, nowMs,
			)
			if err != nil {
				return err
			}
			granted = append(granted, things...)
			for _, thing := range things {
				creditedQuantity += int64(thing.Quantity)
			}
		}
		if creditedQuantity != requestedQuantity {
			return &DomainStateError{
				Reason: "invitation_mission_reward_not_fully_credited", StatusCode: 409,
			}
		}
		stageIDList := make([]int64, 0, len(receivedStageIDs))
		for id := range receivedStageIDs {
			stageIDList = append(stageIDList, id)
		}
		sort.Slice(stageIDList, func(i, j int) bool { return stageIDList[i] < stageIDList[j] })
		encoded, err := json.Marshal(stageIDList)
		if err != nil {
			return err
		}
		stateDocument["receivedStageIds"] = encoded
		stateJSON, err := json.Marshal(stateDocument)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&friendInvitationStateRecord{}).
			Where("user_id = ?", userID).
			Updates(map[string]any{
				"state_json": string(stateJSON),
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		received = groupReceivedThings(granted)
		if rewardCurrencies {
			currency, err := c.readCurrencyUpdate(ctx, tx, userID, true)
			if err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Key: 128, Value: currency})
		}
		itemIDList := make([]int64, 0, len(itemIDs))
		for itemID := range itemIDs {
			itemIDList = append(itemIDList, itemID)
		}
		sort.Slice(itemIDList, func(i, j int) bool { return itemIDList[i] < itemIDList[j] })
		for _, itemID := range itemIDList {
			var quantity int64
			if err := tx.WithContext(ctx).Raw(`
				SELECT quantity FROM asset_item_stacks
				WHERE user_id = ? AND item_type = ? AND item_master_id = ?
			`, userID, int32(protocol.ThingTypes_Item), itemID).Scan(&quantity).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Key: 27, Value: &protocol.Item{
				Id: itemID, ItemMasterId: itemID, Stock: int32(quantity),
			}})
		}
		for _, mission := range missionObjects {
			updates = append(updates, protocol.IDataObjectUnion{Key: 180, Value: mission})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return received, updates, nil
}

/////////////////// Reward Grouping and Currency Projection ///////////////////

// groupReceivedThings groups received things.
func groupReceivedThings(things []*protocol.ReceivedThing) []*protocol.ReceivedThing {
	type key struct {
		thingType protocol.ThingTypes
		masterID  int64
	}
	order := make([]key, 0)
	quantities := make(map[key]int64)
	for _, thing := range things {
		masterID := int64(0)
		if thing.Id != nil {
			masterID = *thing.Id
		}
		current := key{thingType: thing.Type, masterID: masterID}
		if _, exists := quantities[current]; !exists {
			order = append(order, current)
		}
		quantities[current] += int64(thing.Quantity)
	}
	result := make([]*protocol.ReceivedThing, 0, len(order))
	for _, current := range order {
		var id *int64
		if current.thingType != protocol.ThingTypes_Jewel &&
			current.thingType != protocol.ThingTypes_Coin &&
			current.thingType != protocol.ThingTypes_Stamina {
			value := current.masterID
			id = &value
		} else {
			value := int64(0)
			id = &value
		}
		result = append(result, &protocol.ReceivedThing{
			Type:     current.thingType,
			Id:       id,
			Quantity: int32(quantities[current]),
		})
	}
	return result
}

// readCurrencyUpdate reads currency update.
func (c *Service) readCurrencyUpdate(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	coinFreeOnly bool,
) (*protocol.Currency, error) {
	var profileID int64
	if err := db.WithContext(ctx).Raw(
		"SELECT protocol_object_id FROM user_profiles WHERE user_id = ?", userID,
	).Scan(&profileID).Error; err != nil {
		return nil, err
	}
	var wallets []model.AssetWallet
	if err := db.WithContext(ctx).
		Where("user_id = ? AND currency_master_id = 0 AND currency_type IN (?, ?)",
			userID, currencyTypeJewel, currencyTypeCoin).
		Find(&wallets).Error; err != nil {
		return nil, err
	}
	var jewel, coin model.AssetWallet
	for _, wallet := range wallets {
		switch wallet.CurrencyType {
		case currencyTypeJewel:
			jewel = wallet
		case currencyTypeCoin:
			coin = wallet
		}
	}
	coinAmount := coin.FreeAmount + coin.PaidAmount
	if coinFreeOnly {
		coinAmount = coin.FreeAmount
	}
	return &protocol.Currency{
		Id:        profileID,
		Coin:      int32(coinAmount),
		FreeJewel: int32(jewel.FreeAmount),
		PaidJewel: int32(jewel.PaidAmount),
	}, nil
}
