package party

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Grant Projection Flushing ///////////////////

// flushGrantProjections adds canonical projections for all dirty grant state.
func (s *Service) flushGrantProjections(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	acc *grantAccumulator,
) error {
	if acc.currencyDirty {
		var row struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT protocol_object_id FROM user_profiles WHERE user_id = ?`,
			accountID,
		).Scan(&row).Error; err != nil {
			return err
		}
		wallets := readWalletTotals(ctx, tx, accountID)
		acc.addUpdate("currency", protocol.IDataObjectUnion{Value: &protocol.Currency{
			Id:        row.ProtocolObjectID,
			Coin:      int32(wallets[2][1]),
			FreeJewel: int32(wallets[1][1]),
			PaidJewel: int32(wallets[1][0]),
		}})
	}
	if acc.userDirty {
		user, err := s.readProtocolUser(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if user != nil {
			acc.addUpdate("user", protocol.IDataObjectUnion{Value: user})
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
			if err := tx.WithContext(ctx).Raw(
				`SELECT item_master_id, quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id IN ?`,
				accountID,
				int32(itemType),
				ids,
			).Scan(&rows).Error; err != nil {
				return err
			}
			stockMap := map[int64]int64{}
			for _, row := range rows {
				stockMap[row.ItemMasterID] = row.Quantity
			}
			for _, id := range ids {
				acc.addUpdate(
					fmt.Sprintf("item:%d", id),
					protocol.IDataObjectUnion{Value: &protocol.Item{
						Id:           id,
						ItemMasterId: id,
						Stock:        int32(stockMap[id]),
					}},
				)
			}
			continue
		}
		switch itemType {
		case protocol.ThingTypes_Nameplate:
			for _, masterID := range ids {
				acc.addUpdate(
					fmt.Sprintf("nameplate:%d", masterID),
					protocol.IDataObjectUnion{Value: &protocol.Nameplate{
						Id:                masterID,
						NamePlateMasterId: masterID,
					}},
				)
			}
		case protocol.ThingTypes_Decoration:
			for _, masterID := range ids {
				acc.addUpdate(
					fmt.Sprintf("decoration:%d", masterID),
					protocol.IDataObjectUnion{Value: &protocol.Decoration{
						Id:                 masterID,
						DecorationMasterId: masterID,
					}},
				)
			}
		case protocol.ThingTypes_AlbumTheme:
			for _, masterID := range ids {
				acc.addUpdate(
					fmt.Sprintf("albumTheme:%d", masterID),
					protocol.IDataObjectUnion{Value: &protocol.AlbumTheme{
						Id:                 masterID,
						AlbumThemeMasterId: masterID,
					}},
				)
			}
		case protocol.ThingTypes_NameColor:
			all, err := s.readAllMasterIDsForItemType(ctx, tx, accountID, itemType)
			if err != nil {
				return err
			}
			user, _ := s.readProtocolUser(ctx, tx, accountID)
			var protocolID int64
			if user != nil {
				protocolID = user.Id
			}
			acc.addUpdate("nameColor", protocol.IDataObjectUnion{Value: &protocol.NameColor{
				Id: protocolID, NameColorMasterIds: all,
			}})
		case protocol.ThingTypes_NameBaseColor:
			all, err := s.readAllMasterIDsForItemType(ctx, tx, accountID, itemType)
			if err != nil {
				return err
			}
			user, _ := s.readProtocolUser(ctx, tx, accountID)
			var protocolID int64
			if user != nil {
				protocolID = user.Id
			}
			acc.addUpdate("nameBaseColor", protocol.IDataObjectUnion{Value: &protocol.NameBaseColor{
				Id: protocolID, NameBaseColorMasterIds: all,
			}})
		case protocol.ThingTypes_IconFrame:
			all, err := s.readAllMasterIDsForItemType(ctx, tx, accountID, itemType)
			if err != nil {
				return err
			}
			user, _ := s.readProtocolUser(ctx, tx, accountID)
			var protocolID int64
			if user != nil {
				protocolID = user.Id
			}
			acc.addUpdate("iconFrame", protocol.IDataObjectUnion{Value: &protocol.IconFrame{
				Id: protocolID, IconFrameMasterIds: all,
			}})
		case protocol.ThingTypes_HomeSkin:
			all, err := s.readAllMasterIDsForItemType(ctx, tx, accountID, itemType)
			if err != nil {
				return err
			}
			user, _ := s.readProtocolUser(ctx, tx, accountID)
			var protocolID int64
			if user != nil {
				protocolID = user.Id
			}
			acc.addUpdate("homeSkin", protocol.IDataObjectUnion{Value: &protocol.HomeSkin{
				Id: protocolID, HomeSkinMasterIds: all,
			}})
		case protocol.ThingTypes_Stamp:
			stamp, err := s.readStampState(ctx, tx, accountID)
			if err != nil {
				return err
			}
			acc.addUpdate("stamp", protocol.IDataObjectUnion{Value: stamp})
		}
	}

	for masterID := range acc.charMasterIDs {
		charUpdates, err := s.readCharacterProjectionsByMaster(
			ctx,
			tx,
			accountID,
			masterID,
		)
		if err != nil {
			return err
		}
		for key, update := range charUpdates {
			acc.addUpdate(key, update)
		}
	}
	for masterID := range acc.posterMasterIDs {
		posterUpdates, err := s.readPosterProjectionsByMaster(
			ctx,
			tx,
			accountID,
			masterID,
		)
		if err != nil {
			return err
		}
		for _, update := range posterUpdates {
			poster := update.Value.(*protocol.Poster)
			acc.addUpdate(fmt.Sprintf("poster:%d", poster.Id), update)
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
			FROM user_trophies WHERE user_id = ? AND trophy_master_id IN ?`,
			accountID,
			ids,
		).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			acc.addUpdate(
				fmt.Sprintf("trophy:%d", row.TrophyMasterID),
				protocol.IDataObjectUnion{Value: &protocol.Trophy{
					Id:                  row.ProtocolObjectID,
					TrophyMasterId:      row.TrophyMasterID,
					TrophyGroupMasterId: row.TrophyGroupMasterID,
					CurrentOrder:        row.CurrentOrder,
				}},
			)
		}
	}
	return nil
}

// readProtocolUser reads a protocol user projection.
func (s *Service) readProtocolUser(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
) (*protocol.User, error) {
	var profile model.UserProfile
	if err := tx.WithContext(ctx).Raw(
		`SELECT * FROM user_profiles WHERE user_id = ?`,
		accountID,
	).Scan(&profile).Error; err != nil {
		return nil, err
	}
	if profile.UserID == 0 {
		return nil, nil
	}
	var publicUserID int64
	_ = tx.WithContext(ctx).Raw(
		`SELECT public_user_id FROM auth_accounts WHERE id = ?`,
		accountID,
	).Scan(&publicUserID).Error
	profile.UserID = publicUserID
	var wallets []model.AssetWallet
	_ = tx.WithContext(ctx).Raw(
		`SELECT * FROM asset_wallets WHERE user_id = ?`,
		accountID,
	).Scan(&wallets).Error
	return toProtocolUser(&profile, wallets), nil
}

// readCharacterProjectionsByMaster reads character projections for a master.
func (s *Service) readCharacterProjectionsByMaster(
	ctx context.Context,
	tx *gorm.DB,
	accountID, characterMasterID int64,
) (map[string]protocol.IDataObjectUnion, error) {
	var row piCharacterRow
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, character_master_id, character_base_id,
		       character_base_master_id, costume_master_id, level, star_rank,
		       total_star_point, key_mission_level, portal_character_id, portal_display_awakening_status
		FROM character_instances WHERE user_id = ? AND character_master_id = ?
		ORDER BY protocol_object_id LIMIT 1`,
		accountID,
		characterMasterID,
	).Scan(&row).Error; err != nil {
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
	out[fmt.Sprintf("characterBase:%d", baseMasterID)] = protocol.IDataObjectUnion{
		Value: readCharacterBaseFromRows(rows, baseMasterID),
	}
	var characters []struct {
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
		FROM character_instances WHERE user_id = ? AND character_base_master_id = ? ORDER BY protocol_object_id`,
		accountID,
		baseMasterID,
	).Scan(&characters).Error; err != nil {
		return nil, err
	}
	baseID := int64(0)
	if row.CharacterBaseID != nil {
		baseID = *row.CharacterBaseID
	}
	for _, character := range characters {
		out[fmt.Sprintf("character:%d", character.ProtocolObjectID)] = protocol.IDataObjectUnion{
			Value: &protocol.Character{
				Id:                character.ProtocolObjectID,
				CharacterMasterId: character.CharacterMasterID,
				Level:             character.Level,
				CurrentExperience: int32(character.Experience),
				TalentStage:       character.TalentStage,
				AwakeningPhase:    character.AwakeningLevel,
				CharacterBaseId:   baseID,
				SenseLevel:        character.SenseLevel,
			},
		}
	}
	return out, nil
}

// readPosterProjectionsByMaster reads poster projections for a master.
func (s *Service) readPosterProjectionsByMaster(
	ctx context.Context,
	tx *gorm.DB,
	accountID, posterMasterID int64,
) ([]protocol.IDataObjectUnion, error) {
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
		FROM poster_instances WHERE user_id = ? AND poster_master_id = ? ORDER BY id`,
		accountID,
		posterMasterID,
	).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]protocol.IDataObjectUnion, 0, len(rows))
	for _, row := range rows {
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Poster{
			Id:                           row.ID,
			PosterMasterId:               row.PosterMasterID,
			Level:                        row.Level,
			BreakthroughPhase:            row.BreakthroughPhase,
			ReleasedEpisode:              protocol.PosterEpisodeTypes(row.ReleasedEpisode),
			ItemConsumeBreakThroughCount: row.ItemConsumeBreakthroughCount,
			IsFavorite:                   row.Favorite,
			AlternativeImagePattern:      row.AlternativeImagePattern,
		}})
	}
	return out, nil
}

/////////////////// Inbox Receiving ///////////////////

// ReceiveInboxes grants all claimable attachments for requested inbox IDs.
func (s *Service) ReceiveInboxes(
	ctx context.Context,
	accountID int64,
	inboxIDs []int64,
) (*PartyInboxResult[*protocol.InboxReceiveResult], error) {
	if accountID <= 0 {
		return &PartyInboxResult[*protocol.InboxReceiveResult]{
			Payload: &protocol.InboxReceiveResult{
				ReceivedThings:      []*protocol.ReceivedThing{},
				HasNotReceiveThings: true,
			},
		}, nil
	}
	if inboxIDs == nil {
		return nil, reject("invalid_inbox_ids", 400)
	}
	requested := uniqueInt64(inboxIDs)
	if len(requested) == 0 {
		return &PartyInboxResult[*protocol.InboxReceiveResult]{
			Payload: &protocol.InboxReceiveResult{
				ReceivedThings:      []*protocol.ReceivedThing{},
				HasNotReceiveThings: false,
			},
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
			Payload: &protocol.InboxReceiveResult{
				ReceivedThings:      []*protocol.ReceivedThing{},
				HasNotReceiveThings: true,
			},
		}, nil
	}

	var out PartyInboxResult[*protocol.InboxReceiveResult]
	err := s.withRetrySerializableTx(ctx, func(tx *gorm.DB) error {
		now := s.NowMs()
		nowTime := time.UnixMilli(now).UTC()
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
			first := groups[groupOrder[i]][0]
			second := groups[groupOrder[j]][0]
			if first.DeliveredAt != second.DeliveredAt {
				return first.DeliveredAt < second.DeliveredAt
			}
			return first.MessageID < second.MessageID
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
			groupRows := groups[id]
			allClaimable := true
			info := groupInfo{inboxID: id, rows: groupRows}
			for _, row := range groupRows {
				if !s.inboxRowClaimable(&row, now) {
					allClaimable = false
				}
				switch protocol.ThingTypes(row.ResourceType) {
				case protocol.ThingTypes_Stamina:
					info.stamina += row.Quantity
				case protocol.ThingTypes_Coin:
					info.coin += row.Quantity
				case protocol.ThingTypes_Jewel:
					info.freeJewel += row.Quantity
				}
			}
			info.claimable = allClaimable
			if allClaimable {
				staticCandidates = append(staticCandidates, info)
			}
		}

		needsCapacity := false
		for _, info := range staticCandidates {
			if info.stamina != 0 || info.coin != 0 || info.freeJewel != 0 {
				needsCapacity = true
				break
			}
		}
		var accepted []groupInfo
		if !needsCapacity {
			accepted = staticCandidates
		} else {
			var profile struct {
				PlayerRank           int32 `gorm:"column:player_rank"`
				CurrentStamina       int32 `gorm:"column:current_stamina"`
				MaxStaminaRestoredAt int64 `gorm:"column:max_stamina_restored_at"`
			}
			if err := tx.WithContext(ctx).Raw(
				`SELECT player_rank, current_stamina, max_stamina_restored_at FROM user_profiles WHERE user_id = ?`,
				accountID,
			).Scan(&profile).Error; err != nil {
				return err
			}
			staminaNow, _ := resolvePiStamina(
				profile.CurrentStamina,
				maxStaminaForRank(s.masterDB(), profile.PlayerRank),
				profile.MaxStaminaRestoredAt,
				now,
			)
			stamina := int64(staminaNow)
			wallets := readWalletTotals(ctx, tx, accountID)
			coin := wallets[2][0] + wallets[2][1]
			freeJewel := wallets[1][1]
			for _, info := range staticCandidates {
				if stamina+info.stamina > maximumStoredStamina ||
					coin+info.coin > 999999999 ||
					freeJewel+info.freeJewel > int64(math.MaxInt32) {
					continue
				}
				accepted = append(accepted, info)
				stamina += info.stamina
				coin += info.coin
				freeJewel += info.freeJewel
			}
		}

		specTotals := map[thingGrantSpec]int64{}
		specOrder := []thingGrantSpec{}
		claimedMessageIDs := map[int64]bool{}
		for _, info := range accepted {
			for _, row := range info.rows {
				if row.AttachmentID == nil {
					continue
				}
				spec := thingGrantSpec{
					Type:     protocol.ThingTypes(row.ResourceType),
					MasterID: row.ResourceMasterID,
					Quantity: row.Quantity,
				}
				if _, ok := specTotals[spec]; !ok {
					specOrder = append(specOrder, spec)
				}
				specTotals[spec] += row.Quantity
				claimedMessageIDs[row.MessageID] = true
			}
		}
		specs := make([]thingGrantSpec, 0, len(specOrder))
		for _, spec := range specOrder {
			spec.Quantity = specTotals[spec]
			specs = append(specs, spec)
		}
		grantResult, err := s.grantRewards(ctx, tx, accountID, specs, now)
		if err != nil {
			return err
		}

		if len(claimedMessageIDs) > 0 {
			messageIDs := make([]int64, 0, len(claimedMessageIDs))
			for id := range claimedMessageIDs {
				messageIDs = append(messageIDs, id)
			}
			if err := tx.WithContext(ctx).Exec(`
				UPDATE mail_recipients SET claimed_at = ?, read_at = COALESCE(read_at, ?)
				WHERE user_id = ? AND message_id IN ? AND claimed_at IS NULL AND deleted_at IS NULL`,
				now,
				now,
				accountID,
				messageIDs,
			).Error; err != nil {
				return err
			}
		}

		updates := append([]protocol.IDataObjectUnion{}, grantResult.updates...)
		for _, info := range accepted {
			var first *piInboxRow
			for index := range info.rows {
				row := &info.rows[index]
				if row.AttachmentID == nil {
					continue
				}
				if first == nil ||
					(first.AttachmentID != nil && *row.AttachmentID < *first.AttachmentID) {
					first = row
				}
			}
			if first == nil {
				continue
			}
			isTimeLimited := first.ExpiresAt != nil && *first.ExpiresAt > 0
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.Inbox{
				Id:             info.inboxID,
				ThingType:      protocol.ThingTypes(first.ResourceType),
				ThingId:        first.ResourceMasterID,
				ThingQuantity:  int32(first.Quantity),
				IsTimeLimited:  isTimeLimited,
				HasReceived:    true,
				Title:          first.Title,
				Description:    first.Body,
				SentAt:         time.UnixMilli(first.DeliveredAt).UTC(),
				ReceivedAt:     &nowTime,
				ReceiveLimitAt: timeOrZero(first.ExpiresAt),
			}})
		}
		received := grantResult.received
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
