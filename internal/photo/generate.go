// Package photo implements Photo, Photos, and PhotoContent vertical slices.

package photo

import (
	"context"
	"crypto/rand"
	"go.uber.org/zap"
	"os"
	"sort"
	"strings"
	"time"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
)

/////////////////// Generation Planning and Rarity Rolls ///////////////////

type photoGenerationPlan struct {
	Rarity              protocol.PhotoRarities
	SignMasterID        *int64
	SignCharacterBaseID *int64
	PhotoEffectMasterID *int64
}

func resolveMinimumRarity(film protocol.FilmItemMaster) (protocol.PhotoRarities, error) {
	if film.TargetCharacterBaseMasterId != nil && *film.TargetCharacterBaseMasterId > 0 {
		return protocol.PhotoRarities_Rare5, nil
	}
	switch film.Id {
	case 510001:
		return protocol.PhotoRarities_Rare1, nil
	case 510002:
		return protocol.PhotoRarities_Rare2, nil
	case 510003:
		return protocol.PhotoRarities_Rare3, nil
	case 510004:
		return protocol.PhotoRarities_Rare4, nil
	case 510005, abilityFilmItemMasterID:
		return protocol.PhotoRarities_Rare5, nil
	default:
		return 0, photoReject(400, "film_rarity_rule_not_found")
	}
}

func rollPhotoRarity(minRarity protocol.PhotoRarities) protocol.PhotoRarities {
	roll := cryptoRandInt(10000)
	var rolled protocol.PhotoRarities
	switch {
	case roll < 5000:
		rolled = protocol.PhotoRarities_Rare1
	case roll < 8000:
		rolled = protocol.PhotoRarities_Rare2
	case roll < 9500:
		rolled = protocol.PhotoRarities_Rare3
	case roll < 9900:
		rolled = protocol.PhotoRarities_Rare4
	default:
		rolled = protocol.PhotoRarities_Rare5
	}
	if rolled < minRarity {
		return minRarity
	}
	return rolled
}

func cryptoRandInt(maxExclusive int) int {
	if maxExclusive <= 1 {
		return 0
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return int(time.Now().UnixNano() % int64(maxExclusive))
	}
	n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	return int(n % uint32(maxExclusive))
}

func (s *Service) resolveInitialPhotoEffect(characterBaseID int64) (*int64, error) {
	md := s.masterDB()
	if md == nil || md.PhotoEffectMaster == nil {
		return nil, photoReject(400, "photo_effect_master_not_found")
	}
	effectGroupID := characterBaseID*10 + 1
	candidates := make([]protocol.PhotoEffectMaster, 0)
	for _, row := range md.PhotoEffectMaster.All() {
		if row.Id > 0 && row.PhotoEffectGroupMasterId == effectGroupID {
			candidates = append(candidates, row)
		}
	}
	if len(candidates) == 0 {
		return nil, photoReject(400, "photo_effect_master_not_found")
	}
	slot := cryptoRandInt(10)
	switch slot {
	case 0, 1, 2, 3:
		typeGroupID := int64(slot + 2)
		ids := make([]int64, 0)
		for _, row := range candidates {
			if row.PhotoEffectTypeGroupMasterId != nil && *row.PhotoEffectTypeGroupMasterId == typeGroupID && row.Variety != nil && *row.Variety > 0 {
				ids = append(ids, row.Id)
			}
		}
		if len(ids) == 0 {
			return nil, photoReject(400, "photo_effect_actor_slot_invalid")
		}
		v := ids[cryptoRandInt(len(ids))]
		return &v, nil
	case 4, 5, 6, 7:
		ids := initialPhotoEffectCandidates(candidates, 8)
		if len(ids) != 4 {
			return nil, photoReject(400, "photo_effect_attribute_slots_invalid")
		}
		v := ids[slot-4]
		return &v, nil
	default:
		groupID := int64(6)
		if slot == 9 {
			groupID = 7
		}
		ids := initialPhotoEffectCandidates(candidates, groupID)
		if len(ids) != 4 {
			return nil, photoReject(400, "photo_effect_gauge_slots_invalid")
		}
		v := ids[cryptoRandInt(len(ids))]
		return &v, nil
	}
}

func initialPhotoEffectCandidates(candidates []protocol.PhotoEffectMaster, typeGroupID int64) []int64 {
	ids := make([]int64, 0, 4)
	seen := make(map[int64]bool)
	for _, row := range candidates {
		if row.PhotoEffectTypeGroupMasterId != nil && *row.PhotoEffectTypeGroupMasterId == typeGroupID && (row.Variety == nil || *row.Variety == 1) && !seen[row.Id] {
			seen[row.Id] = true
			ids = append(ids, row.Id)
		}
	}
	return ids
}

func (s *Service) resolveGenerationPlan(itemMasterID int64, appeared []*protocol.PhotoAppearedCharacter) (*photoGenerationPlan, error) {
	md := s.masterDB()
	if md == nil || md.ItemMaster == nil {
		return nil, photoReject(400, "item_master_not_found")
	}
	if _, ok := md.ItemMaster.Find(itemMasterID); !ok {
		return nil, photoReject(400, "item_master_not_found")
	}
	if md.FilmItemMaster == nil {
		return nil, photoReject(400, "film_item_master_not_found")
	}
	var film *protocol.FilmItemMaster
	for _, row := range md.FilmItemMaster.All() {
		if row.ItemMasterId == itemMasterID {
			copyRow := row
			film = &copyRow
			break
		}
	}
	if film == nil {
		return nil, photoReject(400, "film_item_master_not_found")
	}
	if film.TargetCharacterBaseMasterId != nil && *film.TargetCharacterBaseMasterId > 0 {
		found := false
		for _, ch := range appeared {
			if ch != nil && ch.CharacterBaseMasterId == *film.TargetCharacterBaseMasterId {
				found = true
				break
			}
		}
		if !found {
			return nil, photoReject(400, "film_target_character_missing")
		}
	}
	if md.CharacterBaseMaster != nil {
		for _, ch := range appeared {
			if ch == nil {
				continue
			}
			if _, ok := md.CharacterBaseMaster.Find(ch.CharacterBaseMasterId); !ok {
				return nil, photoReject(400, "character_base_master_not_found")
			}
		}
	}
	var mainCharacterID *int64
	for _, ch := range appeared {
		if ch != nil && ch.IsMainCharacter {
			v := ch.CharacterBaseMasterId
			mainCharacterID = &v
			break
		}
	}
	if mainCharacterID == nil && len(appeared) > 0 && appeared[0] != nil {
		v := appeared[0].CharacterBaseMasterId
		mainCharacterID = &v
	}
	minRarity, err := resolveMinimumRarity(*film)
	if err != nil {
		return nil, err
	}
	rarity := rollPhotoRarity(minRarity)
	isAbilityFilm := itemMasterID == abilityFilmItemMasterID
	var signMasterID *int64
	if !isAbilityFilm && rarity == protocol.PhotoRarities_Rare5 {
		isSpecialFilm := film.TargetCharacterBaseMasterId != nil && *film.TargetCharacterBaseMasterId > 0
		if isSpecialFilm || cryptoRandInt(10000) < 1000 {
			var signCharID *int64
			if film.TargetCharacterBaseMasterId != nil && *film.TargetCharacterBaseMasterId > 0 {
				signCharID = film.TargetCharacterBaseMasterId
			} else {
				signCharID = mainCharacterID
			}
			if signCharID != nil {
				ids := make([]int64, 0)
				if md.SignMaster != nil {
					for _, sign := range md.SignMaster.All() {
						if sign.Id > 0 && sign.CharacterBaseMasterId == *signCharID {
							ids = append(ids, sign.Id)
						}
					}
				}
				if len(ids) > 0 {
					sort.Slice(ids, func(i, j int) bool {
						return ids[i] < ids[j]
					})
					chosen := ids[cryptoRandInt(len(ids))]
					signMasterID = &chosen
				} else if isSpecialFilm {
					return nil, photoReject(400, "sign_master_not_found")
				}
			}
		}
	}
	var signCharacterBaseID *int64
	if signMasterID != nil {
		if md.SignMaster != nil {
			if sign, ok := md.SignMaster.Find(*signMasterID); ok && sign.CharacterBaseMasterId > 0 {
				v := sign.CharacterBaseMasterId
				signCharacterBaseID = &v
			}
		}
		if signCharacterBaseID == nil {
			return nil, photoReject(400, "sign_master_character_missing")
		}
	}
	var photoEffectMasterID *int64
	if isAbilityFilm || signMasterID != nil {
		if mainCharacterID == nil {
			return nil, photoReject(400, "ability_film_character_missing")
		}
		photoEffectMasterID, err = s.resolveInitialPhotoEffect(*mainCharacterID)
		if err != nil {
			return nil, err
		}
	}
	return &photoGenerationPlan{Rarity: rarity, SignMasterID: signMasterID, SignCharacterBaseID: signCharacterBaseID, PhotoEffectMasterID: photoEffectMasterID}, nil
}

func resolveAppearedCharacters(payload protocol.GeneratePhotoPayload) []*protocol.PhotoAppearedCharacter {
	raw := payload.AppearedCharacters
	if len(raw) == 0 && payload.CharacterBaseMasterId != nil && *payload.CharacterBaseMasterId > 0 {
		raw = []*protocol.PhotoAppearedCharacter{{CharacterBaseMasterId: *payload.CharacterBaseMasterId, IsMainCharacter: true}}
	}
	merged := make(map[int64]bool)
	order := make([]int64, 0)
	for _, ch := range raw {
		if ch == nil {
			continue
		}
		if _, exists := merged[ch.CharacterBaseMasterId]; !exists {
			order = append(order, ch.CharacterBaseMasterId)
		}
		merged[ch.CharacterBaseMasterId] = merged[ch.CharacterBaseMasterId] || ch.IsMainCharacter
	}
	out := make([]*protocol.PhotoAppearedCharacter, 0, len(order))
	for _, id := range order {
		out = append(out, &protocol.PhotoAppearedCharacter{CharacterBaseMasterId: id, IsMainCharacter: merged[id]})
	}
	return out
}

/////////////////// Photo Generation Core ///////////////////

// GeneratePhoto generates one photo synchronously, storing its JPEG files and updating film stock.
func (s *Service) GeneratePhoto(ctx context.Context, accountID int64, payload protocol.GeneratePhotoPayload) (*PhotoResponse[*protocol.GeneratePhotoResult], error) {
	return s.generateCore(ctx, accountID, nil, payload)
}

func (s *Service) generateCore(ctx context.Context, accountID int64, existingPhotoID *int64, payload protocol.GeneratePhotoPayload) (*PhotoResponse[*protocol.GeneratePhotoResult], error) {
	if accountID <= 0 {
		return nil, photoReject(400, "invalid_account")
	}
	if existingPhotoID != nil && *existingPhotoID <= 0 {
		return nil, photoReject(400, "invalid_photo_id")
	}
	if payload.ItemMasterId <= 0 {
		return nil, photoReject(400, "invalid_item_master_id")
	}
	if len(payload.ImageData) == 0 {
		return nil, photoReject(400, "empty_image_data")
	}
	if len(payload.ThumbnailImageData) == 0 {
		return nil, photoReject(400, "empty_thumbnail_image_data")
	}
	appeared := resolveAppearedCharacters(payload)
	mainCount := 0
	for _, ch := range appeared {
		if ch.CharacterBaseMasterId <= 0 {
			return nil, photoReject(400, "invalid_appeared_characters")
		}
		if ch.IsMainCharacter {
			mainCount++
		}
	}
	if mainCount > 1 {
		return nil, photoReject(400, "invalid_appeared_characters")
	}
	plan, err := s.resolveGenerationPlan(payload.ItemMasterId, appeared)
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	nowMs := now.UnixMilli()
	sort.SliceStable(appeared, func(i, j int) bool {
		return appeared[i].IsMainCharacter && !appeared[j].IsMainCharacter
	})
	appearedIDs := make([]int64, 0, len(appeared))
	for _, ch := range appeared {
		appearedIDs = append(appearedIDs, ch.CharacterBaseMasterId)
	}
	appearedBytes, err := msgpack.Marshal(appearedIDs)
	if err != nil {
		return nil, err
	}
	taggedIDs := make([]int64, 0)
	if plan.SignMasterID != nil && *plan.SignMasterID > 0 {
		if plan.SignCharacterBaseID == nil || *plan.SignCharacterBaseID <= 0 {
			return nil, photoReject(400, "sign_master_character_missing")
		}
		taggedIDs = append(taggedIDs, *plan.SignCharacterBaseID)
	}
	taggedBytes, err := msgpack.Marshal(taggedIDs)
	if err != nil {
		return nil, err
	}
	var write *photoStorageWrite
	var oldFileName string
	var photoID int64
	var remainingFilm int64
	committed := false
	defer func() {
		if !committed {
			discardPhotoWrite(write)
		}
	}()
	res := newPhotoResponse(&protocol.GeneratePhotoResult{})
	err = dbpkg.WithTx(ctx, s.Deps.DB, func(tx *gorm.DB) error {
		var accountExists int64
		if err := tx.Raw(`SELECT count(*) FROM auth_accounts WHERE id = ? AND status = 0`, accountID).Scan(&accountExists).Error; err != nil {
			return err
		}
		if accountExists == 0 {
			return photoReject(400, "account_not_found")
		}
		if existingPhotoID != nil {
			existing, err := s.readPhotoRow(ctx, tx, accountID, *existingPhotoID, true)
			if err != nil {
				return err
			}
			if existing.Lock {
				return photoReject(400, "photo_locked")
			}
			if existing.FileName != nil {
				oldFileName = *existing.FileName
			}
		}
		var filmQuantity int64
		filmRes := tx.Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ? FOR UPDATE`, accountID, photoItemThingType, payload.ItemMasterId).Scan(&filmQuantity)
		if filmRes.Error != nil {
			return filmRes.Error
		}
		if filmRes.RowsAffected == 0 || filmQuantity < 1 {
			return photoReject(400, "insufficient_film_item")
		}
		remainingFilm = filmQuantity - 1
		if err := tx.Exec(`UPDATE asset_item_stacks SET quantity = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, remainingFilm, nowMs, accountID, photoItemThingType, payload.ItemMasterId).Error; err != nil {
			return err
		}
		if existingPhotoID != nil {
			photoID = *existingPhotoID
		} else {
			photoID, err = s.nextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
		}
		var stageErr error
		write, stageErr = s.stagePhoto(ctx, accountID, photoID, payload.ImageData, payload.ThumbnailImageData)
		if stageErr != nil {
			return stageErr
		}
		thumbnailKey := write.FileName + ".thumbnail"
		if strings.HasSuffix(strings.ToLower(write.FileName), ".jpg") {
			thumbnailKey = write.FileName[:len(write.FileName)-4] + ".thumbnail.jpg"
		}
		if existingPhotoID != nil {
			err = tx.Exec(`UPDATE photos SET image_key = ?, thumbnail_key = ?, file_name = ?, sas_token = ?, thumbnail_sas_token = ?,
				 photo_effect_master_id = ?, lock = false, use_album_page = NULL, level = 1, rarity = ?, sign_master_id = ?,
				 appeared_character_base_master_ids = ?, tagged_character_base_master_ids = ?, use_deco_page = 0,
				 photo_json = '{}'::jsonb, created_at = ?, updated_at = ?, revision = revision + 1
				 WHERE user_id = ? AND id = ?`, write.FileName, thumbnailKey, write.FileName, write.SasToken, write.ThumbnailSasToken, plan.PhotoEffectMasterID, int32(plan.Rarity), plan.SignMasterID, appearedBytes, taggedBytes, nowMs, nowMs, accountID, photoID).Error
		} else {
			err = tx.Exec(`INSERT INTO photos (id, user_id, photo_spot_master_id, image_key, thumbnail_key, photo_json, favorite,
				 created_at, updated_at, file_name, sas_token, thumbnail_sas_token, photo_effect_master_id, lock,
				 use_album_page, level, rarity, sign_master_id, appeared_character_base_master_ids,
				 tagged_character_base_master_ids, use_deco_page, revision)
				 VALUES (?, ?, NULL, ?, ?, '{}'::jsonb, false, ?, ?, ?, ?, ?, ?, false, NULL, 1, ?, ?, ?, ?, 0, 1)`, photoID, accountID, write.FileName, thumbnailKey, nowMs, nowMs, write.FileName, write.SasToken, write.ThumbnailSasToken, plan.PhotoEffectMasterID, int32(plan.Rarity), plan.SignMasterID, appearedBytes, taggedBytes).Error
		}
		if err != nil {
			return err
		}
		album, err := s.synchronizeAlbumLevel(ctx, tx, accountID, nowMs)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: &protocol.Item{Id: payload.ItemMasterId, ItemMasterId: payload.ItemMasterId, Stock: int32(remainingFilm)}}, {Value: &protocol.Photo{Id: photoID, FileName: write.FileName, SasToken: write.SasToken, PhotoEffectMasterId: plan.PhotoEffectMasterID, Lock: false, UseAlbumPage: nil, Level: 1, Rarity: plan.Rarity, SignMasterId: plan.SignMasterID, GeneratedAt: now.UTC(), ThumbnailSasToken: write.ThumbnailSasToken, AppearedCharacterBaseMasterIds: appearedIDs, TaggedCharacterBaseMasterIds: taggedIDs, UseDecoPage: protocol.UseDecoPageFlag_None}}}
		updates = appendAlbumLevelToUpdates(updates, album)
		mUpdates, mEffects, err := s.applyPhotoGenerationMissions(ctx, tx, accountID, nowMs, plan.Rarity)
		if err != nil {
			return err
		}
		var mainBaseID *int64
		for _, ch := range appeared {
			if ch.IsMainCharacter {
				v := ch.CharacterBaseMasterId
				mainBaseID = &v
				break
			}
		}
		cUpdates, err := s.reconcileCharacterPhotoMissions(ctx, tx, accountID, appearedIDs, mainBaseID, nowMs)
		if err != nil {
			return err
		}
		updates = mergePhotoMissionUpdates(updates, append(mUpdates, cUpdates...))
		res.Updates = updates
		res.Effects = mEffects
		res.Payload = &protocol.GeneratePhotoResult{PhotoId: photoID, FileName: write.FileName, SasToken: write.SasToken, Rarity: plan.Rarity, SignMasterId: plan.SignMasterID, PhotoEffectMasterId: plan.PhotoEffectMasterID}
		if err := publishPhotoFile(write, ctx); err != nil {
			return err
		}
		bUpdates, bEffects, err := s.reconcileBeginnerPhotoMissions(ctx, tx, accountID, nowMs, true, false)
		if err != nil {
			return err
		}
		res.Updates = mergePhotoMissionUpdates(res.Updates, bUpdates)
		res.Effects = mergePhotoEffects(res.Effects, bEffects)
		return nil
	})
	if err != nil {
		return nil, err
	}
	committed = true
	if existingPhotoID != nil && strings.TrimSpace(oldFileName) != "" {
		s.deleteStoredPhoto(accountID, photoID, oldFileName)
	}
	s.logInfo("photo generated", zap.Int64("account_id", accountID), zap.Int64("photo_id", photoID), zap.Int64("item_master_id", payload.ItemMasterId), zap.Int32("rarity", int32(plan.Rarity)))
	return res, nil
}

/////////////////// Batch Generation and Regeneration ///////////////////

// GeneratePhotos generates up to 20 photos, returning combined updates and effects.
func (s *Service) GeneratePhotos(ctx context.Context, accountID int64, payloads []protocol.GeneratePhotoPayload) (*PhotoResponse[[]*protocol.GeneratePhotoResult], error) {
	if accountID <= 0 || len(payloads) == 0 || len(payloads) > maxGeneratePhotosBatch {
		return nil, photoReject(400, "invalid_generate_photos_payload")
	}
	results := make([]*protocol.GeneratePhotoResult, 0, len(payloads))
	updates := make([]protocol.IDataObjectUnion, 0)
	effects := make([]protocol.INotificationObjectUnion, 0)
	for _, payload := range payloads {
		res, err := s.GeneratePhoto(ctx, accountID, payload)
		if err != nil {
			return nil, err
		}
		results = append(results, res.Payload)
		updates = append(updates, res.Updates...)
		effects = append(effects, res.Effects...)
	}
	out := newPhotoResponse(results)
	out.Updates = updates
	out.Effects = effects
	return out, nil
}

// RegeneratePhoto regenerates an existing unlocked photo, reusing stored images if omitted.
func (s *Service) RegeneratePhoto(ctx context.Context, accountID int64, photoID int64, payload protocol.GeneratePhotoPayload) (*PhotoResponse[*protocol.GeneratePhotoResult], error) {
	if accountID <= 0 || photoID <= 0 {
		return nil, photoReject(400, "invalid_regenerate_payload")
	}
	photo, err := s.readPhotoRow(ctx, s.Deps.DB, accountID, photoID, false)
	if err != nil {
		return nil, err
	}
	if photo.Lock {
		return nil, photoReject(409, "photo_locked")
	}
	storedName := ""
	if photo.FileName != nil {
		storedName = *photo.FileName
	}
	if len(payload.ImageData) == 0 || len(payload.ThumbnailImageData) == 0 {
		if strings.TrimSpace(storedName) == "" {
			return nil, photoReject(409, "photo_content_unavailable")
		}
		orig, okOrig := s.ResolvePhotoFile(storedName, false)
		thumb, okThumb := s.ResolvePhotoFile(storedName, true)
		if !okOrig || !okThumb {
			return nil, photoReject(409, "photo_content_unavailable")
		}
		if len(payload.ImageData) == 0 {
			data, err := os.ReadFile(orig.Path)
			if err != nil {
				return nil, photoReject(409, "photo_content_unavailable")
			}
			payload.ImageData = data
		}
		if len(payload.ThumbnailImageData) == 0 {
			data, err := os.ReadFile(thumb.Path)
			if err != nil {
				return nil, photoReject(409, "photo_content_unavailable")
			}
			payload.ThumbnailImageData = data
		}
	}
	return s.generateCore(ctx, accountID, &photoID, payload)
}
