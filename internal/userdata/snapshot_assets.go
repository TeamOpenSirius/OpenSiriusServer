package userdata

import (
	"context"
	"sort"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
)

/////////////////// Asset, Wallet, and Party Snapshot Objects ///////////////////

func (s *Service) appendAssetUserData(ctx context.Context, accountID, publicUserID int64, objects *[]protocol.IDataObjectUnion) error {
	var favoriteCostumes []struct {
		CharacterBaseMasterID int64 `gorm:"column:character_base_master_id"`
		CostumeMasterID       int64 `gorm:"column:costume_master_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT character_base_master_id, costume_master_id
		 FROM costume_favorites WHERE user_id = ?
		 ORDER BY character_base_master_id, costume_master_id`,
		accountID,
	).Scan(&favoriteCostumes).Error; err != nil {
		return err
	}
	favoriteByBase := map[int64][]int64{}
	baseOrder := make([]int64, 0)
	for _, row := range favoriteCostumes {
		if _, ok := favoriteByBase[row.CharacterBaseMasterID]; !ok {
			baseOrder = append(baseOrder, row.CharacterBaseMasterID)
		}
		favoriteByBase[row.CharacterBaseMasterID] = append(
			favoriteByBase[row.CharacterBaseMasterID], row.CostumeMasterID,
		)
	}
	sort.Slice(baseOrder, func(i, j int) bool { return baseOrder[i] < baseOrder[j] })
	for _, baseID := range baseOrder {
		*objects = append(*objects, dataObjectUnion(191, &protocol.FavoriteCostume{
			Id:                       baseID,
			CharacterBaseMasterId:    baseID,
			FavoriteCostumeMasterIds: favoriteByBase[baseID],
		}))
	}

	var stacks []struct {
		ItemType         int32 `gorm:"column:item_type"`
		ItemMasterID     int64 `gorm:"column:item_master_id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		Quantity         int64 `gorm:"column:quantity"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT item_type, item_master_id, COALESCE(protocol_object_id, 0) AS protocol_object_id, quantity
		 FROM asset_item_stacks WHERE user_id = ? AND quantity > 0
		 ORDER BY item_type, item_master_id`,
		accountID,
	).Scan(&stacks).Error; err != nil {
		return err
	}
	stacksByType := map[int32][]struct {
		ItemType         int32 `gorm:"column:item_type"`
		ItemMasterID     int64 `gorm:"column:item_master_id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		Quantity         int64 `gorm:"column:quantity"`
	}{}
	for _, row := range stacks {
		stacksByType[row.ItemType] = append(stacksByType[row.ItemType], row)
	}
	possessionIDs := func(itemType int32) []int64 {
		rows := stacksByType[itemType]
		out := make([]int64, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.ItemMasterID)
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out
	}
	for _, row := range stacksByType[int32(protocol.ThingTypes_Item)] {
		*objects = append(*objects, dataObjectUnion(27, &protocol.Item{
			Id:           row.ItemMasterID,
			ItemMasterId: row.ItemMasterID,
			Stock:        int32(row.Quantity),
		}))
	}

	var favoriteStampIDs []int64
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT stamp_master_id FROM favorite_stamps
		 WHERE user_id = ? ORDER BY ordinal`,
		accountID,
	).Scan(&favoriteStampIDs).Error; err != nil {
		return err
	}
	*objects = append(*objects, dataObjectUnion(47, &protocol.Stamp{
		Id:                     publicUserID,
		StampMasterIds:         possessionIDs(int32(protocol.ThingTypes_Stamp)),
		FavoriteStampMasterIds: favoriteStampIDs,
	}))

	for _, row := range stacksByType[int32(protocol.ThingTypes_Nameplate)] {
		objectID := row.ProtocolObjectID
		if objectID <= 0 {
			objectID = row.ItemMasterID
		}
		*objects = append(*objects, dataObjectUnion(45, &protocol.Nameplate{
			Id:                objectID,
			NamePlateMasterId: row.ItemMasterID,
		}))
	}
	for _, row := range stacksByType[int32(protocol.ThingTypes_Decoration)] {
		objectID := row.ProtocolObjectID
		if objectID <= 0 {
			objectID = row.ItemMasterID
		}
		*objects = append(*objects, dataObjectUnion(129, &protocol.Decoration{
			Id:                 objectID,
			DecorationMasterId: row.ItemMasterID,
		}))
	}
	for _, row := range stacksByType[int32(protocol.ThingTypes_AlbumTheme)] {
		objectID := row.ProtocolObjectID
		if objectID <= 0 {
			objectID = row.ItemMasterID
		}
		*objects = append(*objects, dataObjectUnion(152, &protocol.AlbumTheme{
			Id:                 objectID,
			AlbumThemeMasterId: row.ItemMasterID,
		}))
	}
	for _, itemType := range []int32{
		int32(protocol.ThingTypes_NameColor),
		int32(protocol.ThingTypes_Bomb),
		int32(protocol.ThingTypes_Note),
		int32(protocol.ThingTypes_NameBaseColor),
		int32(protocol.ThingTypes_IconFrame),
		int32(protocol.ThingTypes_HomeSkin),
	} {
		ids := possessionIDs(itemType)
		if len(ids) == 0 {
			continue
		}
		switch protocol.ThingTypes(itemType) {
		case protocol.ThingTypes_NameColor:
			*objects = append(*objects, dataObjectUnion(44, &protocol.NameColor{
				Id:                 publicUserID,
				NameColorMasterIds: ids,
			}))
		case protocol.ThingTypes_Bomb:
			*objects = append(*objects, dataObjectUnion(42, &protocol.Bomb{
				Id:            publicUserID,
				BombMasterIds: ids,
			}))
		case protocol.ThingTypes_Note:
			*objects = append(*objects, dataObjectUnion(46, &protocol.Note{
				Id:            publicUserID,
				NoteMasterIds: ids,
			}))
		case protocol.ThingTypes_NameBaseColor:
			*objects = append(*objects, dataObjectUnion(181, &protocol.NameBaseColor{
				Id:                     publicUserID,
				NameBaseColorMasterIds: ids,
			}))
		case protocol.ThingTypes_IconFrame:
			*objects = append(*objects, dataObjectUnion(182, &protocol.IconFrame{
				Id:                 publicUserID,
				IconFrameMasterIds: ids,
			}))
		case protocol.ThingTypes_HomeSkin:
			*objects = append(*objects, dataObjectUnion(189, &protocol.HomeSkin{
				Id:                publicUserID,
				HomeSkinMasterIds: ids,
			}))
		}
	}

	var posters []struct {
		ID                           int64 `gorm:"column:id"`
		PosterMasterID               int64 `gorm:"column:poster_master_id"`
		Level                        int32 `gorm:"column:level"`
		BreakthroughPhase            int32 `gorm:"column:breakthrough_phase"`
		ReleasedEpisode              int32 `gorm:"column:released_episode"`
		ItemConsumeBreakthroughCount int32 `gorm:"column:item_consume_breakthrough_count"`
		Favorite                     bool  `gorm:"column:favorite"`
		AlternativeImagePattern      int32 `gorm:"column:alternative_image_pattern"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT id, poster_master_id, level, breakthrough_phase, released_episode,
		        item_consume_breakthrough_count, favorite, alternative_image_pattern
		 FROM poster_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&posters).Error; err != nil {
		return err
	}
	for _, poster := range posters {
		*objects = append(*objects, dataObjectUnion(11, &protocol.Poster{
			Id:                           poster.ID,
			PosterMasterId:               poster.PosterMasterID,
			Level:                        poster.Level,
			BreakthroughPhase:            poster.BreakthroughPhase,
			ReleasedEpisode:              protocol.PosterEpisodeTypes(poster.ReleasedEpisode),
			ItemConsumeBreakThroughCount: poster.ItemConsumeBreakthroughCount,
			IsFavorite:                   poster.Favorite,
			AlternativeImagePattern:      poster.AlternativeImagePattern,
		}))
	}

	referenceCounts := map[int64]int32{}
	var accessoryRefs []struct {
		AccessoryInstanceID int64 `gorm:"column:accessory_instance_id"`
		Count               int32 `gorm:"column:count"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT ps.accessory_instance_id, COUNT(*)::integer AS count
		 FROM party_slots ps JOIN parties p ON p.id = ps.party_id
		 WHERE p.user_id = ? AND ps.accessory_instance_id IS NOT NULL
		 GROUP BY ps.accessory_instance_id`,
		accountID,
	).Scan(&accessoryRefs).Error; err != nil {
		return err
	}
	for _, row := range accessoryRefs {
		referenceCounts[row.AccessoryInstanceID] += row.Count
	}
	accessoryRefs = nil
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT ps.accessory_instance_id, COUNT(*)::integer AS count
		 FROM triple_cast_party_slots ps JOIN triple_cast_parties p ON p.id = ps.party_id
		 WHERE p.user_id = ? AND ps.accessory_instance_id IS NOT NULL
		 GROUP BY ps.accessory_instance_id`,
		accountID,
	).Scan(&accessoryRefs).Error; err != nil {
		return err
	}
	for _, row := range accessoryRefs {
		referenceCounts[row.AccessoryInstanceID] += row.Count
	}

	var accessories []struct {
		ID                        int64  `gorm:"column:id"`
		AccessoryMasterID         int64  `gorm:"column:accessory_master_id"`
		Level                     int32  `gorm:"column:level"`
		Locked                    bool   `gorm:"column:locked"`
		Favorite                  bool   `gorm:"column:favorite"`
		EffectIDsMsgpack          []byte `gorm:"column:effect_ids_msgpack"`
		ImportedReferenceCounting *int32 `gorm:"column:imported_reference_counting"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT id, accessory_master_id, level, locked, favorite,
		        effect_ids_msgpack, imported_reference_counting
		 FROM accessory_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&accessories).Error; err != nil {
		return err
	}
	for _, accessory := range accessories {
		referenceCounting := referenceCounts[accessory.ID]
		if accessory.ImportedReferenceCounting != nil {
			referenceCounting = *accessory.ImportedReferenceCounting
		}
		var effects []int64
		if len(accessory.EffectIDsMsgpack) > 0 {
			_ = msgpack.Unmarshal(accessory.EffectIDsMsgpack, &effects)
		}
		*objects = append(*objects, dataObjectUnion(26, &protocol.Accessory{
			Id:                accessory.ID,
			AccessoryMasterId: accessory.AccessoryMasterID,
			Level:             accessory.Level,
			Locked:            accessory.Locked,
			AccessoryEffects:  effects,
			ReferenceCounting: referenceCounting,
			IsFavorite:        accessory.Favorite,
		}))
	}

	var trophies []struct {
		ProtocolObjectID    int64 `gorm:"column:protocol_object_id"`
		TrophyMasterID      int64 `gorm:"column:trophy_master_id"`
		TrophyGroupMasterID int64 `gorm:"column:trophy_group_master_id"`
		CurrentOrder        int32 `gorm:"column:current_order"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, trophy_master_id, trophy_group_master_id, current_order
		 FROM user_trophies WHERE user_id = ? ORDER BY protocol_object_id`,
		accountID,
	).Scan(&trophies).Error; err != nil {
		return err
	}
	for _, trophy := range trophies {
		*objects = append(*objects, dataObjectUnion(63, &protocol.Trophy{
			Id:                  trophy.ProtocolObjectID,
			TrophyMasterId:      trophy.TrophyMasterID,
			TrophyGroupMasterId: trophy.TrophyGroupMasterID,
			CurrentOrder:        trophy.CurrentOrder,
		}))
	}

	var autoSell struct {
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		AutoSellRarity   int32 `gorm:"column:auto_sell_rarity"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, auto_sell_rarity
		 FROM user_accessory_auto_sell_settings WHERE user_id = ?`,
		accountID,
	).Scan(&autoSell).Error; err != nil {
		return err
	}
	if autoSell.ProtocolObjectID > 0 {
		*objects = append(*objects, dataObjectUnion(190, &protocol.AccessoryAutoSell{
			Id:             autoSell.ProtocolObjectID,
			AutoSellRarity: protocol.PossessionRarityFlag(autoSell.AutoSellRarity),
		}))
	}
	return nil
}

func (s *Service) appendPartyUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var parties []struct {
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		SlotIndex        int32  `gorm:"column:slot_index"`
		Name             string `gorm:"column:name"`
		LeaderPosition   int32  `gorm:"column:leader_position"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, slot_index, name, leader_position
		 FROM parties WHERE user_id = ? AND party_type = 0
		 ORDER BY slot_index, protocol_object_id`,
		accountID,
	).Scan(&parties).Error; err != nil {
		return err
	}
	for _, party := range parties {
		*objects = append(*objects, dataObjectUnion(6, &protocol.Party{
			Id:             party.ProtocolObjectID,
			Order:          party.SlotIndex,
			Name:           party.Name,
			LeaderPosition: party.LeaderPosition,
		}))
	}

	var slots []struct {
		ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
		PartyProtocolObjectID   int64  `gorm:"column:party_protocol_object_id"`
		Position                int32  `gorm:"column:position"`
		CharacterProtocolID     int64  `gorm:"column:character_protocol_id"`
		PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
		AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
		BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT ps.protocol_object_id, p.protocol_object_id AS party_protocol_object_id,
		        ps.position, COALESCE(c.protocol_object_id, 0) AS character_protocol_id,
		        ps.poster_instance_id, ps.accessory_instance_id,
		        ps.bonus_ability_enable_flags
		 FROM party_slots ps
		 JOIN parties p ON p.id = ps.party_id
		 LEFT JOIN character_instances c ON c.id = ps.character_instance_id
		 WHERE p.user_id = ? AND p.party_type = 0
		 ORDER BY p.slot_index, ps.position`,
		accountID,
	).Scan(&slots).Error; err != nil {
		return err
	}
	for _, slot := range slots {
		*objects = append(*objects, dataObjectUnion(7, &protocol.PartySlot{
			Id:                      slot.ProtocolObjectID,
			PartyId:                 slot.PartyProtocolObjectID,
			Position:                slot.Position,
			CharacterId:             slot.CharacterProtocolID,
			PosterId:                slot.PosterInstanceID,
			AccessoryId:             slot.AccessoryInstanceID,
			BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusAbilityEnableFlags),
		}))
	}
	return nil
}

/////////////////// Social Block, Inbox, and Album Objects ///////////////////

func (s *Service) appendBlockedUsers(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	var rows []struct {
		PublicUserID int64 `gorm:"column:public_user_id"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT blocked.public_user_id
		 FROM social_blocks b
		 JOIN auth_accounts blocked ON blocked.id = b.blocked_user_id
		 WHERE b.user_id = ?
		 ORDER BY blocked.public_user_id`,
		accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		*objects = append(*objects, dataObjectUnion(188, &protocol.UserBlock{
			Id:          row.PublicUserID,
			BlockUserId: strconv.FormatInt(row.PublicUserID, 10),
		}))
	}
	return nil
}

func (s *Service) appendInboxUserData(ctx context.Context, accountID int64, objects *[]protocol.IDataObjectUnion) error {
	nowMs := s.d.Clock.NowUTC().UnixMilli()
	var rows []struct {
		RecipientProtocolObjectID int64  `gorm:"column:recipient_protocol_object_id"`
		MessageID                 int64  `gorm:"column:message_id"`
		AttachmentID              *int64 `gorm:"column:attachment_id"`
		ResourceType              int32  `gorm:"column:resource_type"`
		ResourceMasterID          int64  `gorm:"column:resource_master_id"`
		Quantity                  int64  `gorm:"column:quantity"`
		ProtocolIsTimeLimited     *bool  `gorm:"column:protocol_is_time_limited"`
		Title                     string `gorm:"column:title"`
		Body                      string `gorm:"column:body"`
		DeliveredAt               int64  `gorm:"column:delivered_at"`
		ClaimedAt                 *int64 `gorm:"column:claimed_at"`
		ExpiresAt                 *int64 `gorm:"column:expires_at"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT r.protocol_object_id AS recipient_protocol_object_id,
		        m.id AS message_id, a.id AS attachment_id,
		        COALESCE(a.resource_type, 0) AS resource_type,
		        COALESCE(a.resource_master_id, 0) AS resource_master_id,
		        COALESCE(a.quantity, 0) AS quantity,
		        m.protocol_is_time_limited, m.title, m.body,
		        r.delivered_at, r.claimed_at, m.expires_at
		 FROM mail_recipients r
		 JOIN mail_messages m ON m.id = r.message_id
		 LEFT JOIN mail_attachments a ON a.message_id = m.id
		 WHERE r.user_id = ? AND r.deleted_at IS NULL
		   AND m.starts_at <= ?
		   AND (m.expires_at IS NULL OR m.expires_at >= ?)
		 ORDER BY r.delivered_at, m.id, a.id`,
		accountID, nowMs, nowMs,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		objectID := row.RecipientProtocolObjectID
		if objectID <= 0 {
			if row.AttachmentID != nil {
				objectID = *row.AttachmentID
			} else {
				objectID = row.MessageID
			}
		}
		thingType := protocol.ThingTypes(0)
		if row.AttachmentID != nil {
			thingType = protocol.ThingTypes(row.ResourceType)
		}
		isTimeLimited := row.ExpiresAt != nil
		if row.ProtocolIsTimeLimited != nil {
			isTimeLimited = *row.ProtocolIsTimeLimited
		}
		*objects = append(*objects, dataObjectUnion(41, &protocol.Inbox{
			Id:             objectID,
			ThingType:      thingType,
			ThingId:        row.ResourceMasterID,
			ThingQuantity:  int32(row.Quantity),
			IsTimeLimited:  isTimeLimited,
			HasReceived:    row.ClaimedAt != nil,
			Title:          row.Title,
			Description:    row.Body,
			SentAt:         unixMilliTime(row.DeliveredAt),
			ReceivedAt:     unixMilliTimePtr(row.ClaimedAt),
			ReceiveLimitAt: unixMilliTimeValue(row.ExpiresAt),
		}))
	}
	return nil
}
