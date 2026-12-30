// Package photo implements Photo, Photos, and PhotoContent vertical slices.

package photo

import (
	"context"
	"sort"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

/////////////////// Mission Reconciliation Helpers ///////////////////

func mergePhotoMissionUpdates(updates []protocol.IDataObjectUnion, missionUpdates []protocol.IDataObjectUnion) []protocol.IDataObjectUnion {
	for _, mu := range missionUpdates {
		m, ok := mu.Value.(*protocol.Mission)
		if !ok || m == nil {
			updates = append(updates, mu)
			continue
		}
		filtered := updates[:0]
		for _, existing := range updates {
			if em, ok := existing.Value.(*protocol.Mission); ok && em != nil && em.MissionMasterId == m.MissionMasterId {
				continue
			}
			filtered = append(filtered, existing)
		}
		updates = append(filtered, mu)
	}
	return updates
}

func (s *Service) applyPhotoGenerationMissions(ctx context.Context, tx *gorm.DB, accountID int64, nowMs int64, rarity protocol.PhotoRarities) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	progress := make(map[int64]int64)
	increments := map[int64]int64{200300: 1}
	comebackID := int64(0)
	_ = tx.WithContext(ctx).Raw(`SELECT comeback_campaign_id FROM user_login_states WHERE user_id = ?`, accountID).Scan(&comebackID).Error
	if comebackID == 1 && int32(rarity) >= 3 {
		increments[300050] = 1
	}
	for mid, inc := range increments {
		var cur int64
		_ = tx.WithContext(ctx).Raw(`SELECT COALESCE(SUM(progress), 0) FROM mission_progress WHERE user_id = ? AND mission_master_id = ?`, accountID, mid).Scan(&cur).Error
		progress[mid] = cur + inc
	}
	var photoCount int64
	_ = tx.WithContext(ctx).Raw(`SELECT count(*) FROM photos WHERE user_id = ?`, accountID).Scan(&photoCount).Error
	progress[10] = photoCount
	return s.reconcileMissions(ctx, tx, accountID, progress, nowMs)
}

func mergePhotoEffects(dst, src []protocol.INotificationObjectUnion) []protocol.INotificationObjectUnion {
	for _, e := range src {
		mc, ok := e.Value.(*protocol.MissionCleared)
		if !ok || mc == nil {
			dst = append(dst, e)
			continue
		}
		exists := false
		for _, existing := range dst {
			em, ok := existing.Value.(*protocol.MissionCleared)
			if ok && em != nil && em.MissionMasterId == mc.MissionMasterId && em.MissionStageMasterId == mc.MissionStageMasterId {
				exists = true
				break
			}
		}
		if !exists {
			dst = append(dst, e)
		}
	}
	return dst
}

func (s *Service) reconcileBeginnerPhotoMissions(ctx context.Context, tx *gorm.DB, accountID int64, nowMs int64, includePhotos, includeAlbum bool) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	if !includePhotos && !includeAlbum {
		return nil, nil, nil
	}
	progress := make(map[int64]int64)
	if includePhotos {
		var levels []int32
		if err := tx.WithContext(ctx).Raw(`SELECT level FROM photos WHERE user_id = ?`, accountID).Scan(&levels).Error; err != nil {
			return nil, nil, err
		}
		progress[10] = int64(len(levels))
		var hasLevel2 int64
		_ = tx.WithContext(ctx).Raw(`SELECT count(*) FROM photos WHERE user_id = ? AND level >= 2`, accountID).Scan(&hasLevel2).Error
		if hasLevel2 > 0 {
			progress[26] = 1
		} else {
			progress[26] = 0
		}
	}
	if includeAlbum {
		assignments, err := s.readActiveAssignments(ctx, tx, accountID)
		if err != nil {
			return nil, nil, err
		}
		if len(assignments) > 0 {
			progress[11] = 1
		} else {
			progress[11] = 0
		}
	}
	return s.reconcileMissions(ctx, tx, accountID, progress, nowMs)
}

func (s *Service) reconcileCharacterPhotoMissions(ctx context.Context, tx *gorm.DB, accountID int64, appearedIDs []int64, mainBaseID *int64, nowMs int64) ([]protocol.IDataObjectUnion, error) {
	if len(appearedIDs) == 0 {
		return nil, nil
	}
	rows := make([]struct {
		ID                    int64  `gorm:"column:id"`
		CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
	}, 0)
	if err := tx.WithContext(ctx).Raw(`SELECT id, character_base_master_id FROM character_instances
		 WHERE user_id = ? AND character_base_master_id IN ? AND character_base_master_id > 0 ORDER BY id`, accountID, appearedIDs).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	byBase := make(map[int64][]int64)
	for _, r := range rows {
		if r.CharacterBaseMasterID != nil {
			byBase[*r.CharacterBaseMasterID] = append(byBase[*r.CharacterBaseMasterID], r.ID)
		}
	}
	updates := make([]protocol.IDataObjectUnion, 0)
	for baseID, instIDs := range byBase {
		var existing struct {
			CharacterInstanceID  int64 `gorm:"column:character_instance_id"`
			Progress             int64 `gorm:"column:progress"`
			CurrentStageMasterID int64 `gorm:"column:current_stage_master_id"`
			ClearedStageOrder    int32 `gorm:"column:cleared_stage_order"`
			RewardStageOrder     int32 `gorm:"column:reward_received_stage_order"`
			CompletedLevel       int32 `gorm:"column:completed_level"`
			ProtocolObjectID     int64 `gorm:"column:protocol_object_id"`
		}
		inc := int64(0)
		if mainBaseID != nil && *mainBaseID == baseID {
			inc = 1
		}
		err := tx.WithContext(ctx).Raw(`SELECT character_instance_id, progress, current_stage_master_id, cleared_stage_order, reward_received_stage_order,
			        completed_level, protocol_object_id
			 FROM character_missions WHERE character_instance_id IN ? AND mission_master_id = 9
			 ORDER BY character_instance_id LIMIT 1 FOR UPDATE`, instIDs).Scan(&existing).Error
		if err != nil {
			return nil, err
		}
		if existing.CharacterInstanceID == 0 {
			if inc == 0 {
				continue
			}
			protoID, err := s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return nil, err
			}
			var stageID int64
			_ = tx.WithContext(ctx).Raw(`SELECT current_stage_master_id FROM character_missions WHERE character_instance_id = ? LIMIT 1`, instIDs[0]).Scan(&stageID).Error
			if err := tx.WithContext(ctx).Exec(`INSERT INTO character_missions
				 (user_id, character_instance_id, mission_master_id, progress, status, current_stage_master_id, protocol_object_id, updated_at, revision)
				 VALUES (?, ?, 9, ?, 0, ?, ?, ?, 1)`, accountID, instIDs[0], inc, stageID, protoID, nowMs).Error; err != nil {
				return nil, err
			}
			existing.ProtocolObjectID = protoID
			existing.Progress = inc
			existing.CurrentStageMasterID = stageID
		} else {
			existing.Progress += inc
			if err := tx.WithContext(ctx).Exec(`UPDATE character_missions SET progress = ?, updated_at = ?, revision = revision + 1 WHERE character_instance_id = ? AND mission_master_id = 9`, existing.Progress, nowMs, existing.CharacterInstanceID).Error; err != nil {
				return nil, err
			}
		}
		updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.CharacterMission{Id: existing.ProtocolObjectID, CharacterBaseMasterId: baseID, CharacterMissionMasterId: 9, CurrentStageMasterId: existing.CurrentStageMasterID, CurrentCount: existing.Progress, ClearedStageOrder: existing.ClearedStageOrder, RewardReceivedStageOrder: existing.RewardStageOrder, CompletedLevel: existing.CompletedLevel}})
	}
	return updates, nil
}

/////////////////// Album Page Records and Assignments ///////////////////

type albumPageRow struct {
	ID                 int64  `gorm:"column:id"`
	AlbumID            int64  `gorm:"column:album_id"`
	PageIndex          int32  `gorm:"column:page_index"`
	LayoutType         int32  `gorm:"column:layout_type"`
	PageJSON           string `gorm:"column:page_json"`
	ItemsMessagePack   []byte `gorm:"column:items_msgpack"`
	Publishing         bool   `gorm:"column:publishing"`
	AlbumThemeMasterID *int64 `gorm:"column:album_theme_master_id"`
	UpdatedAt          int64  `gorm:"column:updated_at"`
	Revision           int64  `gorm:"column:revision"`
	SlotIndex          int32  `gorm:"column:slot_index"`
	UserID             int64  `gorm:"column:user_id"`
}

func (p *albumPageRow) toProtocol() *protocol.AlbumPage {
	items := p.ItemsMessagePack
	if items == nil {
		items = []byte(p.PageJSON)
	}
	return &protocol.AlbumPage{Id: p.ID, Page: p.PageIndex, EditType: protocol.EditTypes(p.LayoutType), Publishing: p.Publishing, Items: items, AlbumThemeMasterId: p.AlbumThemeMasterID}
}

func decodeAlbumPagePhotoIDs(page *albumPageRow) ([]int64, error) {
	switch protocol.EditTypes(page.LayoutType) {
	case protocol.EditTypes_SimpleEdit:
		var params protocol.AlbumSimpleEditParameters
		if err := decodeMsgpackPayload(page.ItemsMessagePack, &params); err != nil {
			return nil, err
		}
		photos := append([]*protocol.AlbumSimpleEditPhoto(nil), params.Photos...)
		sort.SliceStable(photos, func(i, j int) bool {
			if photos[i] == nil {
				return false
			}
			if photos[j] == nil {
				return true
			}
			return photos[i].Order < photos[j].Order
		})
		ids := make([]int64, 0, len(photos))
		seen := make(map[int64]bool)
		for _, item := range photos {
			if item != nil && item.PhotoId > 0 && !seen[item.PhotoId] {
				seen[item.PhotoId] = true
				ids = append(ids, item.PhotoId)
			}
		}
		return ids, nil
	case protocol.EditTypes_DetailEdit:
		var params protocol.AlbumDetailEditParameters
		if err := decodeMsgpackPayload(page.ItemsMessagePack, &params); err != nil {
			return nil, err
		}
		ids := make([]int64, 0)
		seen := make(map[int64]bool)
		for _, item := range params.Items {
			if item != nil && item.AlbumItemType == protocol.AlbumItemTypes_Photo && item.ItemId > 0 && !seen[item.ItemId] {
				seen[item.ItemId] = true
				ids = append(ids, item.ItemId)
			}
		}
		return ids, nil
	default:
		return nil, nil
	}
}

func (s *Service) applyAssignments(ctx context.Context, db *gorm.DB, accountID int64, assignments map[int64]int32, nowMs int64) ([]int64, error) {
	rows := make([]photoRow, 0)
	if err := db.WithContext(ctx).Where("user_id = ?", accountID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	owned := make(map[int64]bool, len(rows))
	for _, r := range rows {
		owned[r.ID] = true
	}
	for id := range assignments {
		if !owned[id] {
			return nil, photoReject(500, "album_page_photo_not_owned")
		}
	}
	changed := make([]int64, 0)
	for _, row := range rows {
		var target *int32
		if v, ok := assignments[row.ID]; ok {
			vv := v
			target = &vv
		}
		if !int32PtrEqual(row.UseAlbumPage, target) {
			if err := db.WithContext(ctx).Exec(`UPDATE photos SET use_album_page = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`, target, nowMs, accountID, row.ID).Error; err != nil {
				return nil, err
			}
			changed = append(changed, row.ID)
		}
	}
	return changed, nil
}

func int32PtrEqual(a, b *int32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

/////////////////// Album Publishing and Level Synchronization ///////////////////

func (s *Service) synchronizeAlbumLevel(ctx context.Context, db *gorm.DB, accountID int64, nowMs int64) (*protocol.Album, error) {
	var state struct {
		ProtocolObjectID   int64 `gorm:"column:protocol_object_id"`
		Level              int32 `gorm:"column:level"`
		PublishPageNumber  int32 `gorm:"column:publish_page_number"`
		CurrentPresetOrder int32 `gorm:"column:current_preset_order"`
	}
	res := db.WithContext(ctx).Raw(`SELECT protocol_object_id, level, publish_page_number, current_preset_order FROM user_album_states WHERE user_id = ? FOR UPDATE`, accountID).Scan(&state)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, photoReject(404, "album_not_found")
	}
	var sumLevel int64
	if err := db.WithContext(ctx).Raw(`SELECT COALESCE(SUM(level), 0) FROM photos WHERE user_id = ?`, accountID).Scan(&sumLevel).Error; err != nil {
		return nil, err
	}
	if sumLevel < 0 {
		sumLevel = 0
	}
	if sumLevel > maxAlbumLevel {
		sumLevel = maxAlbumLevel
	}
	level := int32(sumLevel)
	if state.Level != level {
		if err := db.WithContext(ctx).Exec(`UPDATE user_album_states SET level = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, level, nowMs, accountID).Error; err != nil {
			return nil, err
		}
	}
	return &protocol.Album{Id: state.ProtocolObjectID, Level: level, PublishPageNumber: state.PublishPageNumber, CurrentPresetOrder: state.CurrentPresetOrder}, nil
}

func (s *Service) readOwnedPhotosProtocol(ctx context.Context, db *gorm.DB, accountID int64) ([]*protocol.Photo, error) {
	rows := make([]photoRow, 0)
	if err := db.WithContext(ctx).Where("user_id = ?", accountID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*protocol.Photo, 0, len(rows))
	for i := range rows {
		out = append(out, s.photoToProtocol(&rows[i]))
	}
	return out, nil
}

// SetAlbumPublishing updates profile publicity, album publish page, and page publishing flags.
func (s *Service) SetAlbumPublishing(ctx context.Context, accountID int64, payload protocol.SetAlbumPublishingPayload) (*PhotoResponse[*protocol.BooleanResult], error) {
	if accountID <= 0 || payload.PublishPageNumber <= 0 {
		return nil, photoReject(400, "invalid_album_publishing_payload")
	}
	if payload.PublishPageNumber > maxArrangementPageNumber {
		return nil, photoReject(400, "album_page_not_unlocked")
	}
	nowMs := s.nowMs()
	res := newPhotoResponse(&protocol.BooleanResult{IsSuccess: true})
	err := dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		state, err := s.readAlbumState(ctx, tx, accountID, true)
		if err != nil {
			if PhotoStatusCode(err, 0) == 404 {
				return photoReject(400, "album_not_found")
			}
			return err
		}
		if state.CurrentPresetOrder <= 0 {
			return photoReject(400, "invalid_current_preset_order")
		}
		presetIndex := state.CurrentPresetOrder - 1
		var presetCount int64
		if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM album_presets WHERE user_id = ? AND preset_index = ?`, accountID, presetIndex).Scan(&presetCount).Error; err != nil {
			return err
		}
		if presetCount != 1 {
			return photoReject(400, "album_preset_not_found_or_ambiguous")
		}
		emptySimple, err := msgpack.Marshal(&protocol.AlbumSimpleEditParameters{Photos: []*protocol.AlbumSimpleEditPhoto{}})
		if err != nil {
			return err
		}
		var albumID int64
		resA := tx.WithContext(ctx).Raw(`SELECT id FROM albums WHERE user_id = ? AND slot_index = ? FOR UPDATE`, accountID, presetIndex).Scan(&albumID)
		if resA.Error != nil {
			return resA.Error
		}
		if resA.RowsAffected == 0 {
			albumID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`INSERT INTO albums (id, user_id, slot_index, title, updated_at, revision) VALUES (?, ?, ?, '', ?, 1)`, albumID, accountID, presetIndex, nowMs).Error; err != nil {
				return err
			}
		}
		var pageID int64
		resP := tx.WithContext(ctx).Raw(`SELECT id FROM album_pages WHERE album_id = ? AND page_index = ?`, albumID, payload.PublishPageNumber).Scan(&pageID)
		if resP.Error != nil {
			return resP.Error
		}
		if resP.RowsAffected == 0 {
			pageID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`INSERT INTO album_pages (id, album_id, page_index, layout_type, page_json, items_msgpack, publishing, updated_at, revision)
				 VALUES (?, ?, ?, ?, '{}'::jsonb, ?, false, ?, 1)`, pageID, albumID, payload.PublishPageNumber, int32(protocol.EditTypes_SimpleEdit), emptySimple, nowMs).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE user_profiles SET is_public_album_main_page = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, payload.Publishing, nowMs, accountID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE user_album_states SET publish_page_number = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, payload.PublishPageNumber, nowMs, accountID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`UPDATE album_pages SET publishing = CASE WHEN page_index = ? THEN ? ELSE FALSE END,
			 updated_at = ?, revision = revision + 1 WHERE album_id = ?`, payload.PublishPageNumber, payload.Publishing, nowMs, albumID).Error; err != nil {
			return err
		}
		profileObj, err := s.readUserProfileForPublishing(ctx, tx, accountID)
		if err != nil {
			return err
		}
		synchronized, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: profileObj}, {Value: synchronized}}
		var pages []albumPageRow
		if err := tx.WithContext(ctx).Raw(`SELECT id, page_index, layout_type, page_json::text AS page_json, items_msgpack, publishing, album_theme_master_id
			 FROM album_pages WHERE album_id = ? ORDER BY page_index, id`, albumID).Scan(&pages).Error; err != nil {
			return err
		}
		for i := range pages {
			updates = append(updates, protocol.IDataObjectUnion{Value: pages[i].toProtocol()})
		}
		res.Updates = updates
		bUpdates, _, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, false, true)
		res.Updates = mergePhotoMissionUpdates(res.Updates, bUpdates)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) readUserProfileForPublishing(ctx context.Context, db *gorm.DB, accountID int64) (*protocol.UserProfile, error) {
	var row struct {
		ProtocolObjectID        int64   `gorm:"column:protocol_object_id"`
		DisplayName             string  `gorm:"column:display_name"`
		Comment                 string  `gorm:"column:comment"`
		MainUCharacterID        int64   `gorm:"column:main_u_character_id"`
		NameplateMasterID       *int64  `gorm:"column:nameplate_master_id"`
		NameColorMasterID       *int64  `gorm:"column:name_color_master_id"`
		NameBaseColorMasterID   *int64  `gorm:"column:name_base_color_master_id"`
		TrophyMasterID          *int64  `gorm:"column:trophy_master_id"`
		TrophyMasterID2         *int64  `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3         *int64  `gorm:"column:trophy_master_id_3"`
		PlayerRateExact         float64 `gorm:"column:player_rate_exact"`
		IsPublicPlayerRate      bool    `gorm:"column:is_public_player_rate"`
		TotalSpCount            int32   `gorm:"column:total_sp_count"`
		IsPublicAlbumMainPage   bool    `gorm:"column:is_public_album_main_page"`
		FavoriteCharacterMaster *int64  `gorm:"column:favorite_character_master_id"`
		IconFrameMasterID       *int64  `gorm:"column:icon_frame_master_id"`
		IsPublicActivityLog     bool    `gorm:"column:is_public_activity_log"`
	}
	if err := db.WithContext(ctx).Raw(`SELECT protocol_object_id, display_name, comment, main_u_character_id, nameplate_master_id,
		        name_color_master_id, name_base_color_master_id, trophy_master_id, trophy_master_id_2,
		        trophy_master_id_3, player_rate_exact, is_public_player_rate, total_sp_count,
		        is_public_album_main_page, favorite_character_master_id, icon_frame_master_id,
		        is_public_activity_log
		 FROM user_profiles WHERE user_id = ?`, accountID).Scan(&row).Error; err != nil {
		return nil, err
	}
	charMasterID := int64(0)
	if row.MainUCharacterID > 0 {
		_ = db.WithContext(ctx).Raw(`SELECT character_master_id FROM character_instances WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`, accountID, row.MainUCharacterID).Scan(&charMasterID).Error
	}
	if charMasterID == 0 && row.FavoriteCharacterMaster != nil {
		charMasterID = *row.FavoriteCharacterMaster
	}
	homeSkinID := int64(0)
	_ = db.WithContext(ctx).Raw(`SELECT COALESCE(home_skin_master_id, 0) FROM user_home_display_preferences WHERE user_id = ?`, accountID).Scan(&homeSkinID).Error
	leagueClass := int32(0)
	_ = db.WithContext(ctx).Raw(`SELECT current_class_type FROM league_user_basics WHERE user_id = ?`, accountID).Scan(&leagueClass).Error
	return &protocol.UserProfile{Id: row.ProtocolObjectID, Name: row.DisplayName, Introduction: row.Comment, MainUCharacterId: row.MainUCharacterID, MNameplateId: row.NameplateMasterID, MNameColorId: 1, MTrophyId1: row.TrophyMasterID, MTrophyId2: row.TrophyMasterID2, MTrophyId3: row.TrophyMasterID3, PlayerRate: row.PlayerRateExact, IsPublicPlayerRate: row.IsPublicPlayerRate, LeagueClass: protocol.LeagueClassTypes(leagueClass), TotalSpCount: row.TotalSpCount, IsPublicAlbumMainPage: row.IsPublicAlbumMainPage, MainCharacterMasterId: charMasterID, NameBaseColorMasterId: valueOrInt64(row.NameBaseColorMasterID, 0), IconFrameMasterId: valueOrInt64(row.IconFrameMasterID, 0), HomeSkinMasterId: homeSkinID, IsPublicActivityLog: row.IsPublicActivityLog}, nil
}

// ReadActiveAssignments returns the map of active album photo IDs to their lowest page index for the account current preset.
func ReadActiveAssignments(ctx context.Context, db *gorm.DB, accountID int64) (map[int64]int32, error) {
	var presetOrder int32
	if err := db.WithContext(ctx).Raw(`SELECT current_preset_order FROM user_album_states WHERE user_id = ?`, accountID).Scan(&presetOrder).Error; err != nil {
		return nil, err
	}
	var pages []albumPageRow
	if err := db.WithContext(ctx).Raw(`SELECT p.id, p.album_id, p.page_index, p.layout_type, p.page_json::text AS page_json,
		        p.items_msgpack, p.publishing, p.album_theme_master_id, p.updated_at, p.revision
		 FROM album_pages p
		 JOIN albums a ON a.id = p.album_id
		 WHERE a.user_id = ? AND a.slot_index = ?
		   AND ((p.page_index >= 1 AND p.page_index <= 10) OR (p.page_index >= 101 AND p.page_index <= 110))
		 ORDER BY a.slot_index, p.page_index, p.id`, accountID, presetOrder-1).Scan(&pages).Error; err != nil {
		return nil, err
	}
	assignments := make(map[int64]int32)
	for i := range pages {
		ids, err := decodeAlbumPagePhotoIDs(&pages[i])
		if err != nil {
			return nil, photoReject(500, "album_page_items_invalid")
		}
		for _, photoID := range ids {
			if current, ok := assignments[photoID]; !ok || pages[i].PageIndex < current {
				assignments[photoID] = pages[i].PageIndex
			}
		}
	}
	return assignments, nil
}

// ReadActiveAssignments returns the map of active album photo IDs to their lowest page index for the account current preset.
func (s *Service) ReadActiveAssignments(ctx context.Context, db *gorm.DB, accountID int64) (map[int64]int32, error) {
	return ReadActiveAssignments(ctx, db, accountID)
}

func (s *Service) readActiveAssignments(ctx context.Context, db *gorm.DB, accountID int64) (map[int64]int32, error) {
	return ReadActiveAssignments(ctx, db, accountID)
}
