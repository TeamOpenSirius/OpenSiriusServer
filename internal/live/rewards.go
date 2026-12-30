// Package live implements Lives vertical slices including start, finish, scoring, and rewards.

package live

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Reward Support and Live Drops ///////////////////

func supportsLiveReward(md *protocol.MasterDatabase, typ protocol.ThingTypes, masterID int64, quantity int32) bool {
	if quantity <= 0 {
		return false
	}
	switch typ {
	case protocol.ThingTypes_Coin, protocol.ThingTypes_Jewel, protocol.ThingTypes_Stamina:
		return masterID == 0
	case protocol.ThingTypes_Item:
		if masterID <= 0 {
			return false
		}
		if md == nil || md.ItemMaster == nil {
			return true
		}
		_, ok := md.ItemMaster.Find(masterID)
		return ok
	case protocol.ThingTypes_Music:
		return masterID > 0
	case protocol.ThingTypes_Costume, protocol.ThingTypes_Trophy, protocol.ThingTypes_Stamp, protocol.ThingTypes_Nameplate, protocol.ThingTypes_NameColor, protocol.ThingTypes_NameBaseColor, protocol.ThingTypes_Decoration, protocol.ThingTypes_AlbumTheme, protocol.ThingTypes_IconFrame, protocol.ThingTypes_HomeSkin:
		return masterID > 0
	default:
		return false
	}
}

func calculateLiveCoinQuantity(score int64, staminaConsumed int32, music *protocol.MusicMaster, liveType protocol.LiveTypes) int32 {
	if score <= 0 {
		return 0
	}
	var calculated float64
	switch {
	case liveType == protocol.LiveTypes_Lesson:
		calculated = 10000
	case liveType == protocol.LiveTypes_Multi:
		calculated = math.Floor(float64(score) / 20920.0)
	case staminaConsumed > 0 && music != nil && music.StaminaConsumption > 0:
		calculated = math.Floor(float64(score) * float64(staminaConsumed) / 25000.0)
	default:
		calculated = 0
	}
	if calculated <= 0 {
		return 0
	}
	if calculated > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(calculated)
}

/////////////////// Live Drop Weighted Selection and Party Experience ///////////////////

func selectWeightedLiveDropReward(md *protocol.MasterDatabase, rewards []*protocol.LiveDropThingMaster) *protocol.LiveDropThingMaster {
	if len(rewards) == 0 {
		return nil
	}
	weights := make([]int64, len(rewards))
	var total int64
	for i, r := range rewards {
		w := int64(100)
		if r != nil && r.ThingId > 0 && md != nil {
			switch r.ThingType {
			case protocol.ThingTypes_Accessory:
				if md.AccessoryMaster != nil {
					if a, ok := md.AccessoryMaster.Find(r.ThingId); ok {
						if a.Rarity == protocol.PossessionRarities_SSR {
							w = 2
						} else if a.Rarity == protocol.PossessionRarities_SR {
							w = 15
						}
					}
				}
			case protocol.ThingTypes_Item:
				if md.ItemMaster != nil {
					if it, ok := md.ItemMaster.Find(r.ThingId); ok {
						if it.Rarity == protocol.PossessionRarities_SSR {
							w = 2
						} else if it.Rarity == protocol.PossessionRarities_SR {
							w = 15
						}
					}
				}
			}
		}
		weights[i] = w
		total += w
	}
	if total <= 0 {
		return rewards[len(rewards)-1]
	}
	rollBig, err := rand.Int(rand.Reader, big.NewInt(total))
	roll := int64(0)
	if err == nil && rollBig != nil {
		roll = rollBig.Int64()
	}
	for i, r := range rewards {
		if r != nil && supportsLiveReward(md, r.ThingType, r.ThingId, r.ThingQuantity) {
			if roll < weights[i] {
				return r
			}
			roll -= weights[i]
		}
	}
	for i := len(rewards) - 1; i >= 0; i-- {
		r := rewards[i]
		if r != nil && supportsLiveReward(md, r.ThingType, r.ThingId, r.ThingQuantity) {
			return r
		}
	}
	return nil
}

func (s *Service) grantPartyCharacterExperience(tx *gorm.DB, accountID int64, partyID *int64, isLesson, isCleared bool, staminaCost int32, score int64, now int64, md *protocol.MasterDatabase) ([]protocol.IDataObjectUnion, error) {
	_ = score
	var rows []characterInstanceRow
	pid := int64(0)
	if partyID != nil {
		pid = *partyID
	}
	if isLesson && pid <= 0 {
		_ = tx.Raw(`SELECT ci.id, ci.user_id, ci.protocol_object_id, ci.character_master_id, ci.character_base_id,
			ci.character_base_master_id, ci.level, ci.experience, ci.sense_level, ci.bloom_level, ci.awakening_level,
			COALESCE(ci.favorite, false) AS favorite FROM character_instances ci WHERE ci.user_id = ? ORDER BY ci.id LIMIT 1`, accountID).Scan(&rows).Error
	} else {
		rows = s.loadPartyCharacters(tx, accountID, pid, false)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	gain := int64(staminaCost) * 50
	if gain == 0 && isCleared {
		gain = 500
	}
	if isLesson {
		gain = 1500
	}
	if gain <= 0 {
		return nil, nil
	}
	nowTime := time.UnixMilli(now)
	out := make([]protocol.IDataObjectUnion, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		applyCharacterLiveExperience(md, row, gain, nowTime)
		protoID := row.ProtocolObjectID
		if protoID <= 0 {
			protoID = row.ID
		}
		baseID := int64(0)
		if row.CharacterBaseMasterID != nil {
			baseID = *row.CharacterBaseMasterID
		} else if row.CharacterBaseID != nil {
			baseID = *row.CharacterBaseID
		}
		if err := tx.Exec(`UPDATE character_instances SET experience = ?, level = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`, row.Experience, row.Level, now, accountID, row.ID).Error; err != nil {
			return nil, err
		}
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Character{Id: protoID, CharacterMasterId: row.CharacterMasterID, Level: row.Level, CurrentExperience: int32(row.Experience), TalentStage: row.BloomLevel, AwakeningPhase: row.AwakeningLevel, SenseLevel: row.SenseLevel, CharacterBaseId: baseID, IsFavorite: row.Favorite}})
	}
	return out, nil
}

// GrantLiveRewards grants currency, item, music, and other supported things to an account
// within an existing transaction, returning protocol data updates and whether profile fields changed.
// Other vertical slices (e.g. gameplay) can pass this method directly as a reward hook.
func (s *Service) GrantLiveRewards(tx *gorm.DB, accountID int64, grants []LiveRewardGrant, md *protocol.MasterDatabase, now int64) ([]protocol.IDataObjectUnion, bool, error) {
	merged := map[[2]int64]int64{}
	for _, g := range grants {
		if !supportsLiveReward(md, g.Type, g.MasterID, g.Quantity) {
			continue
		}
		key := [2]int64{int64(g.Type), g.MasterID}
		merged[key] += int64(g.Quantity)
	}
	keys := make([][2]int64, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	updates := map[string]protocol.IDataObjectUnion{}
	var profileChanged bool
	walletChanged := false
	for _, k := range keys {
		typ, masterID, qty := protocol.ThingTypes(k[0]), k[1], merged[k]
		switch typ {
		case protocol.ThingTypes_Coin, protocol.ThingTypes_Jewel:
			currencyType := currencyTypeCoin
			if typ == protocol.ThingTypes_Jewel {
				currencyType = currencyTypeJewel
			}
			if err := tx.Exec(`
				INSERT INTO asset_wallets (user_id, currency_type, currency_master_id, paid_amount, free_amount, updated_at, revision)
				VALUES (?, ?, 0, 0, ?, ?, 1)
				ON CONFLICT (user_id, currency_type, currency_master_id)
				DO UPDATE SET free_amount = asset_wallets.free_amount + EXCLUDED.free_amount,
					updated_at = EXCLUDED.updated_at, revision = asset_wallets.revision + 1
			`, accountID, currencyType, qty, now).Error; err != nil {
				return nil, false, err
			}
			walletChanged = true
		case protocol.ThingTypes_Item:
			if err := tx.Exec(`
				INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, acquired_at, updated_at, revision)
				VALUES (?, ?, ?, ?, ?, ?, 1)
				ON CONFLICT (user_id, item_type, item_master_id)
				DO UPDATE SET quantity = asset_item_stacks.quantity + EXCLUDED.quantity,
					updated_at = EXCLUDED.updated_at, revision = asset_item_stacks.revision + 1
			`, accountID, int32(protocol.ThingTypes_Item), masterID, qty, now, now).Error; err != nil {
				return nil, false, err
			}
			var stock int64
			if err := tx.Raw(`SELECT quantity FROM asset_item_stacks WHERE user_id = ? AND item_type = ? AND item_master_id = ?`, accountID, int32(protocol.ThingTypes_Item), masterID).Scan(&stock).Error; err != nil {
				return nil, false, err
			}
			updates[fmt.Sprintf("item:%d", masterID)] = protocol.IDataObjectUnion{Value: &protocol.Item{Id: masterID, ItemMasterId: masterID, Stock: int32(stock)}}
		case protocol.ThingTypes_Music:
			var protoID int64
			_ = tx.Raw(`SELECT protocol_object_id FROM music_states WHERE user_id = ? AND music_master_id = ?`, accountID, masterID).Scan(&protoID).Error
			if protoID <= 0 {
				protoID = s.allocateProtocolID(tx)
			}
			if err := tx.Exec(`
				INSERT INTO music_states (user_id, music_master_id, protocol_object_id, unlocked, vocal_version, updated_at, revision)
				VALUES (?, ?, ?, true, 1, ?, 1)
				ON CONFLICT (user_id, music_master_id)
				DO UPDATE SET unlocked = true, updated_at = EXCLUDED.updated_at, revision = music_states.revision + 1
			`, accountID, masterID, protoID, now).Error; err != nil {
				return nil, false, err
			}
			updates[fmt.Sprintf("music:%d", masterID)] = protocol.IDataObjectUnion{Value: &protocol.Music{Id: protoID, MusicMasterId: masterID, VocalVersion: 1, IsPossession: true}}
		case protocol.ThingTypes_Stamina:
			if err := tx.Exec(`UPDATE user_profiles SET current_stamina = LEAST(?, current_stamina + ?), updated_at = ?, revision = revision + 1 WHERE user_id = ?`, maximumStoredStamina, qty, now, accountID).Error; err != nil {
				return nil, false, err
			}
			profileChanged = true
		default:
			if err := tx.Exec(`
				INSERT INTO asset_item_stacks (user_id, item_type, item_master_id, quantity, acquired_at, updated_at, revision)
				VALUES (?, ?, ?, ?, ?, ?, 1)
				ON CONFLICT (user_id, item_type, item_master_id)
				DO UPDATE SET quantity = GREATEST(asset_item_stacks.quantity, EXCLUDED.quantity),
					updated_at = EXCLUDED.updated_at, revision = asset_item_stacks.revision + 1
			`, accountID, int32(typ), masterID, qty, now, now).Error; err != nil {
				return nil, false, err
			}
		}
	}
	if walletChanged {
		var paidJewel, freeJewel, coin int64
		if err := tx.Raw(`SELECT COALESCE(SUM(CASE WHEN currency_type = ? THEN paid_amount ELSE 0 END), 0), COALESCE(SUM(CASE WHEN currency_type = ? THEN free_amount ELSE 0 END), 0), COALESCE(SUM(CASE WHEN currency_type = ? THEN free_amount + paid_amount ELSE 0 END), 0) FROM asset_wallets WHERE user_id = ?`, currencyTypeJewel, currencyTypeJewel, currencyTypeCoin, accountID).Row().Scan(&paidJewel, &freeJewel, &coin); err == nil {
			updates["currency"] = protocol.IDataObjectUnion{Value: &protocol.Currency{Id: accountID, Coin: int32(coin), FreeJewel: int32(freeJewel), PaidJewel: int32(paidJewel)}}
		}
	}
	out := make([]protocol.IDataObjectUnion, 0, len(updates))
	for _, k := range sortedStringKeys(updates) {
		out = append(out, updates[k])
	}
	return out, profileChanged, nil
}

func (s *Service) grantLiveRewards(tx *gorm.DB, accountID int64, grants []liveRewardGrant, md *protocol.MasterDatabase, now int64) ([]protocol.IDataObjectUnion, bool, error) {
	return s.GrantLiveRewards(tx, accountID, grants, md, now)
}

func (s *Service) finishLivePhaseThree(r *finishLiveRun) error {
	accountID := r.accountID
	achievement := r.achievement
	beforeLamp := r.beforeLamp
	effectiveCleared := r.effectiveCleared
	effectiveScore := r.effectiveScore
	grants := r.grants
	isAudition := r.isAudition
	isAutoPlay := r.isAutoPlay
	isGhost := r.isGhost
	isHighScore := r.isHighScore
	isLesson := r.isLesson
	isMultiRoom := r.isMultiRoom
	isMusicCourse := r.isMusicCourse
	live := r.live
	liveDropThings := r.liveDropThings
	liveRate := r.liveRate
	music := r.music
	previousAchievementRate := r.previousAchievementRate
	previousLiveRate := r.previousLiveRate
	profileChanged := r.profileChanged
	profileRow := r.profileRow
	progress := r.progress
	rankPointAcquired := r.rankPointAcquired
	recordsPerformance := r.recordsPerformance
	result := r.result
	sess := r.sess
	spRateResult := r.spRateResult
	staminaBeforeRankReward := r.staminaBeforeRankReward
	staminaCost := r.staminaCost
	startMeta := r.startMeta
	thisLamp := r.thisLamp
	totalAfter := r.totalAfter
	totalBefore := r.totalBefore
	ctx := r.ctx
	input := r.input
	now := r.now
	md := r.md
	tx := r.tx
	userID := r.userID
	_, _, _, _, _, _ = ctx, input, now, md, tx, userID
	defer func() {
		r.accountID = accountID
		r.achievement = achievement
		r.beforeLamp = beforeLamp
		r.effectiveCleared = effectiveCleared
		r.effectiveScore = effectiveScore
		r.grants = grants
		r.isAudition = isAudition
		r.isAutoPlay = isAutoPlay
		r.isGhost = isGhost
		r.isHighScore = isHighScore
		r.isLesson = isLesson
		r.isMultiRoom = isMultiRoom
		r.isMusicCourse = isMusicCourse
		r.live = live
		r.liveDropThings = liveDropThings
		r.liveRate = liveRate
		r.music = music
		r.previousAchievementRate = previousAchievementRate
		r.previousLiveRate = previousLiveRate
		r.profileChanged = profileChanged
		r.profileRow = profileRow
		r.progress = progress
		r.rankPointAcquired = rankPointAcquired
		r.recordsPerformance = recordsPerformance
		r.result = result
		r.sess = sess
		r.spRateResult = spRateResult
		r.staminaBeforeRankReward = staminaBeforeRankReward
		r.staminaCost = staminaCost
		r.startMeta = startMeta
		r.thisLamp = thisLamp
		r.totalAfter = totalAfter
		r.totalBefore = totalBefore
		r.tx = tx
	}()
	if isAudition {
		rankPointAcquired = 0
	} else if isLesson {
		rankPointAcquired = lessonRankPointReward
	} else {
		rankPointAcquired = staminaCost
	}
	if !isMultiRoom {
		progress = calculatePlayerRankProgression(md, profileRow.PlayerRank, profileRow.CurrentRankPoint, int64(rankPointAcquired), profileRow.PlayerRankLimit)
	}
	if recordsPerformance && !isMultiRoom {
		var totalAfterRaw float64
		_ = tx.Raw(`SELECT COALESCE(SUM(best_notation_rate), 0) FROM (SELECT best_notation_rate FROM live_stage_states WHERE user_id = ? AND best_notation_rate > 0 ORDER BY best_notation_rate DESC LIMIT ?) t`, accountID, playerRateBestCount).Row().Scan(&totalAfterRaw)
		totalAfter := math.Round(totalAfterRaw*100) / 100
		profileRow.PlayerRateExact = totalAfter
		if totalAfter > profileRow.MaxPlayerRateExact {
			profileRow.MaxPlayerRateExact = totalAfter
		}
		profileRow.PlayerRate = int64(math.Round(totalAfter))
		if profileRow.PlayerRate > profileRow.MaxPlayerRate {
			profileRow.MaxPlayerRate = profileRow.PlayerRate
		}
		profileRow.PlayerRank = progress.RankAfter
		profileRow.CurrentRankPoint = progress.RankPointAfter
		profileRow.PlayerExperience += int64(rankPointAcquired)
		profileChanged = true
		if err := tx.Exec(`UPDATE user_profiles SET player_rate = ?, max_player_rate = ?, player_rate_exact = ?, max_player_rate_exact = ?, player_rank = ?, current_rank_point = ?, player_experience = player_experience + ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, profileRow.PlayerRate, profileRow.MaxPlayerRate, profileRow.PlayerRateExact, profileRow.MaxPlayerRateExact, profileRow.PlayerRank, profileRow.CurrentRankPoint, int64(rankPointAcquired), now, accountID).Error; err != nil {
			return err
		}
	} else if !isMultiRoom && rankPointAcquired > 0 {
		progress.RankBefore = profileRow.PlayerRank
		progress.RankPointBefore = profileRow.CurrentRankPoint
		progress.RankAfter = progress.RankBefore
		progress.RankPointAfter = progress.RankPointBefore + int64(rankPointAcquired)
		if err := tx.Exec(`UPDATE user_profiles SET current_rank_point = current_rank_point + ?, player_experience = player_experience + ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, rankPointAcquired, rankPointAcquired, now, accountID).Error; err != nil {
			return err
		}
		profileRow.CurrentRankPoint = progress.RankPointAfter
		profileChanged = true
	}
	if progress.StaminaRecovery > 0 && !isMultiRoom {
		staminaBeforeRankReward = profileRow.CurrentStamina
		newStamina := profileRow.CurrentStamina + progress.StaminaRecovery
		if newStamina > maximumStoredStamina {
			newStamina = maximumStoredStamina
		}
		if err := tx.Exec(`UPDATE user_profiles SET current_stamina = ?, max_stamina_restored_at = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, newStamina, now, now, accountID).Error; err != nil {
			return err
		}
		profileRow.CurrentStamina = newStamina
		profileChanged = true
	}
	if recordsPerformance && !isMultiRoom {
		charExpUpdates, err := s.grantPartyCharacterExperience(tx, accountID, sess.PartyID, isLesson, effectiveCleared, staminaCost, effectiveScore, now, md)
		if err != nil {
			return err
		}
		for _, u := range charExpUpdates {
			if ch, ok := u.Value.(*protocol.Character); ok {
				r.addUpdate(fmt.Sprintf("char:%d", ch.Id), u)
			}
		}
	}
	liveDropThings = make([]*protocol.LiveDropThing, 0)
	grantsLiveDrops := !isAudition && !isGhost && !isMultiRoom && sess.Mode != csLiveModeTrialParty && sess.Mode != csLiveModeTripleCast
	recordsRewardAchievement := recordsPerformance && effectiveCleared && input.AnotherMasterID == nil
	grants = make([]liveRewardGrant, 0, 8)
	if recordsRewardAchievement && live != nil && music != nil && md != nil {
		if music.RewardRuleMasterId > 0 && md.RewardRuleMaster != nil {
			if rule, ok := md.RewardRuleMaster.Find(music.RewardRuleMasterId); ok {
				type candidate struct {
					threshold float64
					index     int
					row       protocol.AchivementRateRewardMaster
				}
				var candidates []candidate
				for idx, rw := range rule.AchivementRateRewards {
					if rw == nil || rw.Difficulty != live.Difficulty {
						continue
					}
					thr, err := strconv.ParseFloat(rw.AchivementRate, 64)
					if err == nil && thr <= achievement.ThisTime {
						candidates = append(candidates, candidate{threshold: thr, index: idx, row: *rw})
					}
				}
				sort.Slice(candidates, func(i, j int) bool {
					return candidates[i].threshold < candidates[j].threshold
				})
				for _, c := range candidates {
					achievementID := live.Id*1000 + int64(c.index) + 1
					var existingCount int64
					_ = tx.Raw(`SELECT COUNT(*) FROM live_achievements WHERE user_id = ? AND achievement_master_id = ?`, accountID, achievementID).Row().Scan(&existingCount)
					if existingCount > 0 {
						continue
					}
					progressVal := int32(math.Round(c.threshold * 100))
					if err := tx.Exec(`INSERT INTO live_achievements (user_id, achievement_master_id, progress, claimed_at, updated_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (user_id, achievement_master_id) DO NOTHING`, accountID, achievementID, progressVal, now, now).Error; err != nil {
						return err
					}
					grants = append(grants, liveRewardGrant{Type: c.row.ThingType, MasterID: c.row.ThingId, Quantity: c.row.ThingQuantity})
				}
			}
		}
	}
	settingID := sess.LiveSettingID
	if startMeta.SettingID > 0 {
		settingID = startMeta.SettingID
	}
	setting := findLiveSettingMaster(md, settingID, live, sess.Mode)
	if grantsLiveDrops {
		if setting != nil && setting.LiveDropFrameGroupMasterId > 0 && md != nil && md.LiveDropFrameGroupMaster != nil {
			if group, ok := md.LiveDropFrameGroupMaster.Find(setting.LiveDropFrameGroupMasterId); ok {
				frames := append([]*protocol.LiveDropFrameMaster(nil), group.DropFrames...)
				sort.Slice(frames, func(i, j int) bool {
					return frames[i].Order < frames[j].Order
				})
				nowTime := time.UnixMilli(now)
				for _, frame := range frames {
					if frame == nil || !isLiveDropFrameActive(frame, nowTime) {
						continue
					}
					if !liveDropConditionMet(frame.FrameLotCondition, frame.FrameLotConditionValue, staminaCost > 0, effectiveScore, input.StarActCount, achievement.ThisTime) {
						continue
					}
					row := selectWeightedLiveDropReward(md, frame.Rewards)
					if row == nil || row.ThingQuantity <= 0 {
						continue
					}
					qty := row.ThingQuantity
					if !frame.UnaffectedIncreaseEffect && row.ThingType == protocol.ThingTypes_Item && staminaCost > 0 && music != nil && music.StaminaConsumption > 0 {
						qty = int32(math.Floor(float64(qty) * float64(staminaCost) / float64(music.StaminaConsumption)))
					}
					if qty <= 0 || !supportsLiveReward(md, row.ThingType, row.ThingId, qty) {
						continue
					}
					grants = append(grants, liveRewardGrant{Type: row.ThingType, MasterID: row.ThingId, Quantity: qty})
					dt := protocol.LiveDropTypes_Normal
					if row.IsSpecialFallThing {
						dt = protocol.LiveDropTypes_Special
					}
					orderID := frame.Id
					if orderID <= 0 {
						orderID = int64(frame.Order)
					}
					liveDropThings = append(liveDropThings, &protocol.LiveDropThing{ReceivedThing: &protocol.ReceivedThing{Type: row.ThingType, Id: ptrInt64(row.ThingId), Quantity: qty, SentInbox: false}, Order: orderID, LiveDropType: dt, IsFixedDrop: false})
				}
			}
		}
		liveType := protocol.LiveTypes_Normal
		if setting != nil {
			liveType = setting.LiveType
		}
		coinQty := calculateLiveCoinQuantity(effectiveScore, staminaCost, music, liveType)
		if coinQty > 0 {
			grants = append(grants, liveRewardGrant{Type: protocol.ThingTypes_Coin, MasterID: 0, Quantity: coinQty})
			liveDropThings = append(liveDropThings, &protocol.LiveDropThing{ReceivedThing: &protocol.ReceivedThing{Type: protocol.ThingTypes_Coin, Id: ptrInt64(0), Quantity: coinQty, SentInbox: false}, Order: 0, LiveDropType: protocol.LiveDropTypes_Normal, IsFixedDrop: false})
		}
	}
	if !isAudition && r.effectiveCleared && staminaCost > 0 {
		mpUpdates, err := s.grantMissionPassPointAsync(ctx, tx, accountID, staminaCost, now)
		if err != nil {
			return err
		}
		for i, u := range mpUpdates {
			r.addUpdate(fmt.Sprintf("missionPassGrant:%d", i), u)
		}
	}
	grantUpdates, grantProfileChanged, err := s.grantLiveRewards(tx, accountID, grants, md, now)
	if err != nil {
		return err
	}
	profileChanged = profileChanged || grantProfileChanged
	for i, u := range grantUpdates {
		r.addUpdate(fmt.Sprintf("grant:%d", i), u)
	}
	for i, u := range s.updateLiveDropLimits(tx, accountID, sess, md, now) {
		r.addUpdate(fmt.Sprintf("dropLimit:%d", i), u)
	}
	var totalAfterVal float64
	_ = tx.Raw(`SELECT COALESCE(SUM(best_notation_rate), 0) FROM (SELECT best_notation_rate FROM live_stage_states WHERE user_id = ? AND best_notation_rate > 0 ORDER BY best_notation_rate DESC LIMIT ?) t`, accountID, playerRateBestCount).Row().Scan(&totalAfterVal)
	totalAfter = math.Round(totalAfterVal*100) / 100
	if totalAfter != totalBefore || profileRow.PlayerRateExact != totalAfter {
		profileRow.PlayerRateExact = totalAfter
		profileRow.PlayerRate = int64(math.Floor(totalAfter))
		profileChanged = true
		_ = tx.Exec(`UPDATE user_profiles SET player_rate = ?, player_rate_exact = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, profileRow.PlayerRate, profileRow.PlayerRateExact, now, accountID).Error
	}
	var achievementRateAverage float64
	_ = tx.Raw(`SELECT COALESCE(AVG(best_achievement_rate), 0) FROM live_stage_states WHERE user_id = ? AND best_achievement_rate > 0`, accountID).Row().Scan(&achievementRateAverage)
	if profileChanged || totalAfter != totalBefore {
		var wallets []model.AssetWallet
		_ = tx.Where("user_id = ?", accountID).Find(&wallets).Error
		r.addUpdate("user", protocol.IDataObjectUnion{Value: toProtocolUser(&profileRow, wallets)})
		r.addUpdate("userProfile", protocol.IDataObjectUnion{Value: toProtocolUserProfile(&profileRow)})
	}
	if result == nil {
		result = &protocol.FinishLiveResult{}
	}
	if result.LeagueRewards == nil {
		result.LeagueRewards = []*protocol.ReceivedThing{}
	}
	if input.AnotherMasterID == nil {
		result.RateResult = nil
		if !isAutoPlay {
			result.RateResult = &protocol.RateResult{AchievementRateResult: &protocol.RateUpdateResult{BestEver: previousAchievementRate, ThisTime: achievement.ThisTime}, LiveRateResult: &protocol.RateUpdateResult{BestEver: previousLiveRate, ThisTime: liveRate}, TotalRateBefore: totalBefore, TotalRateAfter: totalAfter}
		}
		if !isAudition && !isGhost && !isMultiRoom && !isMusicCourse {
			result.PlayerRankPointResult = &protocol.PlayerRankPointResult{RankBefore: progress.RankBefore, RankAfter: progress.RankAfter, RankPointBefore: int32(progress.RankPointBefore), RankPointAfter: int32(progress.RankPointAfter), RankPointAcquired: int32(progress.RankPointAcquired), StaminaBefore: staminaBeforeRankReward}
		}
		result.ClearLamp = thisLamp
		if isMultiRoom {
			result.ClearLamp = protocol.ClearLamps_None
		}
		result.BeforeClearLamp = beforeLamp
		result.RateGrade = calculateRateGrade(achievement.ThisTime)
	}
	result.IsHighScore = isHighScore
	result.AuditionBeforePhase = 0
	result.AuditionAfterPhase = 0
	if result.AuditionRewards == nil {
		result.AuditionRewards = []*protocol.ReceivedThing{}
	}
	if result.StoryEventRewards == nil {
		result.StoryEventRewards = []*protocol.ReceivedThing{}
	}
	result.EventResult = &protocol.EventResult{}
	if input.AnotherMasterID == nil {
		result.AchievementRateAverage = achievementRateAverage
	}
	if startMeta.AuditionID != nil {
		result.AuditionMasterId = startMeta.AuditionID
	}
	result.SpRateUpdateResult = spRateResult
	result.PosterDropUpPercent = 0
	result.LiveDropThings = liveDropThings
	if isLesson && result.LessonResult == nil {
		var charBaseID int64
		if sess.ID != "" {
			var snapText string
			_ = tx.Raw(`SELECT COALESCE(party_snapshot_json::text, '') FROM live_sessions WHERE id = ?`, sess.ID).Row().Scan(&snapText)
			if snapText != "" {
				var snap map[string]struct {
					CharacterBaseMasterId int64 `json:"CharacterBaseMasterId"`
				}
				if json.Unmarshal([]byte(snapText), &snap) == nil {
					if a1, ok := snap["1"]; ok && a1.CharacterBaseMasterId > 0 {
						charBaseID = a1.CharacterBaseMasterId
					}
				}
			}
		}
		var rankBefore, ptBefore int32
		if charBaseID > 0 {
			var charRow struct {
				StarRank       int32 `gorm:"column:star_rank"`
				TotalStarPoint int64 `gorm:"column:total_star_point"`
			}
			if err := tx.Raw(`SELECT COALESCE(MAX(star_rank), 1) AS star_rank, COALESCE(MAX(total_star_point), 0) AS total_star_point FROM character_instances WHERE user_id = ? AND character_base_master_id = ?`, accountID, charBaseID).Scan(&charRow).Error; err != nil {
				return err
			}
			rankBefore, ptBefore = charRow.StarRank, int32(charRow.TotalStarPoint)
		}
		var prevBest int64
		_ = tx.Raw(`SELECT COALESCE(MAX(best_score), 0) FROM daily_lesson_states WHERE user_id = ? AND lesson_master_id = ?`, accountID, r.liveMasterID).Row().Scan(&prevBest)
		afterBest := prevBest
		if effectiveScore > afterBest {
			afterBest = effectiveScore
		}
		result.LessonResult = &protocol.LessonResult{
			CharacterBaseMasterId: charBaseID,
			StarPointResult: &protocol.StarPointResult{
				RankBefore:        rankBefore,
				RankAfter:         rankBefore,
				StarPointBefore:   ptBefore,
				StarPointAfter:    ptBefore,
				StarPointAcquired: 0,
				ReceivedReward:    []*protocol.ReceivedThing{},
			},
			HighScoreRewards: []*protocol.ReceivedThing{},
			HighScoreBefore:  prevBest,
			HighScoreAfter:   afterBest,
		}
	}
	r.result = result
	r.effectiveScore = effectiveScore
	if err := s.settleCompetitionLive(r); err != nil {
		return err
	}
	effectiveScore = r.effectiveScore
	if r.isHighScore {
		isHighScore = true
		result.IsHighScore = true
	}
	if result.LeagueResult == nil {
		result.LeagueResult = &protocol.LeagueResult{}
	}
	if result.AccessoryAutoSellConvertThings == nil {
		result.AccessoryAutoSellConvertThings = []*protocol.AccessoryAutoSellConvertThing{}
	}
	return nil
}
