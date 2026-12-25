package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	liveSessionStateStarted   = 1
	liveSessionStateCompleted = 2
	liveSessionStateRetired   = 3
	liveSessionStateExpired   = 4

	liveSessionLifetimeMs = 60 * 60 * 1000
	maximumStoredStamina  = 3000
	lessonRankPointReward = 1500
	playerRateBestCount   = 30
	customLiveMarkerBase  = -9_000_000_000
)

type achievementCalculation struct {
	ThisTime         float64
	IsAllPerfect     bool
	IsAllPerfectPlus bool
	NoteCount        int
}

func calculateAchievementRateFromBlocks(blocks []*protocol.BaseScoreBlock) achievementCalculation {
	var good, great, perfect, perfectStar, total int
	for _, b := range blocks {
		if b == nil {
			continue
		}
		total++
		switch b.TimingType {
		case protocol.TimingTypes_GOOD:
			good++
		case protocol.TimingTypes_GREAT:
			great++
		case protocol.TimingTypes_PERFECT:
			perfect++
		case protocol.TimingTypes_PERFECT_STAR:
			perfectStar++
		}
	}
	if total == 0 {
		return achievementCalculation{}
	}
	weighted := float64(good)*0.5 + float64(great)*0.8 + float64(perfect) + float64(perfectStar)*1.01
	return achievementCalculation{
		ThisTime:         weighted * 100.0 / float64(total),
		IsAllPerfect:     perfect+perfectStar == total,
		IsAllPerfectPlus: perfectStar == total,
		NoteCount:        total,
	}
}

// estimateAchievementFromSummary approximates achievement rate when only aggregate
// score/combo values are available (the legacy FinishLive entry point).
func estimateAchievementFromSummary(score int64, maxCombo int32, noteCount int32, isCleared bool) achievementCalculation {
	_ = score
	if noteCount <= 0 || maxCombo <= 0 {
		return achievementCalculation{NoteCount: int(noteCount)}
	}
	if maxCombo > noteCount {
		maxCombo = noteCount
	}
	comboRatio := float64(maxCombo) / float64(noteCount)
	rate := 97.5 + comboRatio*2.5
	if !isCleared {
		rate = 60.0 * comboRatio
	}
	if rate > 101 {
		rate = 101
	}
	return achievementCalculation{
		ThisTime:     rate,
		IsAllPerfect: isCleared && maxCombo >= noteCount,
		NoteCount:    int(noteCount),
	}
}

func strongerClearLamp(a, b protocol.ClearLamps) protocol.ClearLamps {
	pa, pb := clearLampPriority(a), clearLampPriority(b)
	if pa >= pb {
		return pa
	}
	return pb
}

func clearLampPriority(lamp protocol.ClearLamps) protocol.ClearLamps {
	if lamp >= protocol.ClearLamps_None && lamp <= protocol.ClearLamps_AllPerfectMulti3 {
		return lamp
	}
	return protocol.ClearLamps_None
}

func calculateClearLamp(isCleared bool, maxCombo, noteCount int32, achievement achievementCalculation) protocol.ClearLamps {
	if !isCleared {
		return protocol.ClearLamps_None
	}
	if noteCount > 0 && maxCombo >= noteCount {
		if achievement.IsAllPerfectPlus || achievement.IsAllPerfect {
			return protocol.ClearLamps_AllPerfect
		}
		return protocol.ClearLamps_FullCombo
	}
	return protocol.ClearLamps_Clear
}

func calculateRateGrade(rate float64) protocol.AchievementRateGrades {
	switch {
	case rate > 101:
		return protocol.AchievementRateGrades_None
	case rate >= 100.95:
		return protocol.AchievementRateGrades_SSS
	case rate >= 100.75:
		return protocol.AchievementRateGrades_SSPlus
	case rate >= 100.5:
		return protocol.AchievementRateGrades_SS
	case rate >= 100.25:
		return protocol.AchievementRateGrades_SPlus
	case rate >= 100:
		return protocol.AchievementRateGrades_S
	case rate >= 98:
		return protocol.AchievementRateGrades_APlus
	case rate >= 95:
		return protocol.AchievementRateGrades_A
	case rate >= 90:
		return protocol.AchievementRateGrades_B
	case rate >= 80:
		return protocol.AchievementRateGrades_C
	default:
		return protocol.AchievementRateGrades_None
	}
}

func liveDifficultyRate(difficulty protocol.MusicDifficulties) float64 {
	switch difficulty {
	case protocol.MusicDifficulties_Normal:
		return 0.95
	case protocol.MusicDifficulties_Hard:
		return 0.97
	case protocol.MusicDifficulties_Extra:
		return 1.0
	case protocol.MusicDifficulties_Stella, protocol.MusicDifficulties_Olivier:
		return 1.05
	default:
		return 1.0
	}
}

func isRatedLive(live *protocol.LiveMaster, music *protocol.MusicMaster) bool {
	if live == nil || music == nil || music.IsLongVersion {
		return false
	}
	return live.Difficulty >= protocol.MusicDifficulties_Normal && live.Difficulty <= protocol.MusicDifficulties_Stella
}

func calculateLiveRate(live *protocol.LiveMaster, music *protocol.MusicMaster, achievementRate float64) float64 {
	if !isRatedLive(live, music) || achievementRate < 97.5 {
		return 0
	}
	breakpoints := [][2]float64{
		{101, 6.05}, {100.95, 6}, {100.75, 4.5}, {100.5, 3}, {100.25, 2.25},
		{100, 1.5}, {99, .75}, {98, 0}, {97.5, -1},
	}
	adjustment := breakpoints[len(breakpoints)-1][1]
	if achievementRate >= breakpoints[0][0] {
		adjustment = breakpoints[0][1]
	} else {
		for i := 0; i < len(breakpoints)-1; i++ {
			high, low := breakpoints[i], breakpoints[i+1]
			if achievementRate >= low[0] && achievementRate <= high[0] {
				adjustment = low[1] + (achievementRate-low[0])/(high[0]-low[0])*(high[1]-low[1])
				break
			}
		}
	}
	rating := float64(live.Level) + adjustment
	if achievementRate >= 101 {
		return rating
	}
	return math.Floor((rating+math.SmallestNonzeroFloat64)*100) / 100
}

var olivierAchievementStarRows = []struct {
	threshold float64
	points    [10]int32
}{
	{100.90, [10]int32{59, 69, 79, 89, 99, 109, 118, 128, 138, 148}},
	{100.85, [10]int32{58, 68, 78, 88, 98, 108, 116, 126, 136, 146}},
	{100.80, [10]int32{57, 67, 77, 87, 97, 106, 114, 124, 134, 144}},
	{100.75, [10]int32{56, 66, 76, 86, 96, 104, 112, 122, 132, 142}},
	{100.70, [10]int32{55, 65, 75, 85, 94, 102, 110, 120, 130, 140}},
	{100.60, [10]int32{54, 64, 74, 84, 92, 100, 108, 118, 128, 138}},
	{100.50, [10]int32{53, 63, 73, 82, 90, 98, 106, 116, 126, 135}},
	{100.40, [10]int32{52, 62, 72, 80, 88, 96, 104, 114, 124, 132}},
	{100.30, [10]int32{51, 61, 70, 78, 86, 94, 102, 112, 121, 129}},
	{100.20, [10]int32{50, 60, 68, 76, 84, 92, 100, 110, 118, 126}},
	{100.10, [10]int32{49, 58, 66, 74, 82, 90, 98, 107, 115, 123}},
	{100.00, [10]int32{48, 56, 64, 72, 80, 88, 96, 104, 112, 120}},
}

func olivierMaxPoint(level int32) int32 {
	if level < 101 || level > 110 {
		return 0
	}
	return 10*(level-101) + 70
}

func olivierAchievementStar(level int32, rate float64) int32 {
	maximum := olivierMaxPoint(level)
	if maximum <= 0 {
		return 0
	}
	olivierLevel := int(level - 100)
	if rate > 101 {
		rate = 101
	} else if rate < 0 {
		rate = 0
	}
	if rate >= 100.95 {
		return maximum
	}
	for _, row := range olivierAchievementStarRows {
		if rate >= row.threshold {
			return row.points[olivierLevel-1]
		}
	}
	wholeRate := int32(math.Floor(rate))
	var point int32
	switch {
	case wholeRate >= 99:
		point = 7*int32(olivierLevel) + 36
	case wholeRate >= 98:
		point = 7*int32(olivierLevel) + 33
	case wholeRate >= 95:
		point = 6*int32(olivierLevel) + 23 + 3*(wholeRate-95)
	case wholeRate >= 90:
		point = 5*int32(olivierLevel) + 7 + 3*(wholeRate-90)
	case wholeRate >= 80:
		point = 4*int32(olivierLevel) - 24 + 3*(wholeRate-80)
	default:
		point = 0
	}
	if point < 0 {
		return 0
	}
	if point > maximum {
		return maximum
	}
	return point
}

func olivierAccuracyStar(nonPerfectPlusCount int32) int32 {
	thresholds := [...]int32{100, 75, 50, 30, 10}
	var stars int32
	for _, t := range thresholds {
		if nonPerfectPlusCount <= t {
			stars++
		}
	}
	return stars
}

func olivierLampStar(lamp protocol.ClearLamps) int32 {
	switch lamp {
	case protocol.ClearLamps_AllPerfect:
		return 5
	case protocol.ClearLamps_FullCombo:
		return 2
	default:
		return 0
	}
}

type rankProgression struct {
	RankBefore        int32
	RankAfter         int32
	RankPointBefore   int64
	RankPointAfter    int64
	RankPointAcquired int64
	StaminaRecovery   int32
}

func calculatePlayerRankProgression(md *protocol.MasterDatabase, rank int32, rankPoint, acquired int64, rankLimit int32) rankProgression {
	result := rankProgression{
		RankBefore:        rank,
		RankAfter:         rank,
		RankPointBefore:   rankPoint,
		RankPointAfter:    rankPoint,
		RankPointAcquired: acquired,
	}
	if rank <= 0 {
		rank = 1
	}
	if rankPoint < 0 {
		rankPoint = 0
	}
	if acquired < 0 {
		acquired = 0
	}
	maxMasterRank := int32(1)
	thresholds := map[int32]int32{}
	maxStaminaByRank := map[int32]int32{}
	if md != nil && md.PlayerRankMaster != nil {
		for _, row := range md.PlayerRankMaster.All() {
			if row.Rank <= 0 || !row.IsReleasedRank {
				continue
			}
			thresholds[row.Rank] = row.PointToLevelUp
			maxStaminaByRank[row.Rank] = row.MaxStamina
			if row.Rank > maxMasterRank {
				maxMasterRank = row.Rank
			}
		}
	}
	effectiveLimit := rankLimit
	if effectiveLimit <= 0 || effectiveLimit > maxMasterRank {
		effectiveLimit = maxMasterRank
	}
	if rank > effectiveLimit {
		rank = effectiveLimit
	}
	point := rankPoint + acquired
	for rank < effectiveLimit {
		threshold, ok := thresholds[rank]
		if !ok || threshold <= 0 || point < int64(threshold) {
			break
		}
		if _, exists := thresholds[rank+1]; !exists {
			break
		}
		point -= int64(threshold)
		result.StaminaRecovery += maxStaminaByRank[rank+1]
		rank++
	}
	result.RankAfter = rank
	result.RankPointAfter = point
	return result
}

type characterInstanceRow struct {
	ID                    int64  `gorm:"column:id"`
	UserID                int64  `gorm:"column:user_id"`
	ProtocolObjectID      int64  `gorm:"column:protocol_object_id"`
	CharacterMasterID     int64  `gorm:"column:character_master_id"`
	CharacterBaseID       *int64 `gorm:"column:character_base_id"`
	CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
	Level                 int32  `gorm:"column:level"`
	Experience            int64  `gorm:"column:experience"`
	SenseLevel            int32  `gorm:"column:sense_level"`
	BloomLevel            int32  `gorm:"column:bloom_level"`
	AwakeningLevel        int32  `gorm:"column:awakening_level"`
	Favorite              bool   `gorm:"column:favorite"`
}

func characterRarityExpScalar(md *protocol.MasterDatabase, characterMasterID int64) float64 {
	if md != nil && md.CharacterMaster != nil {
		if cm, ok := md.CharacterMaster.Find(characterMasterID); ok {
			switch cm.Rarity {
			case protocol.CharacterRarities_Rare1:
				return 0.3
			case protocol.CharacterRarities_Rare2:
				return 0.5
			case protocol.CharacterRarities_Rare3:
				return 0.8
			}
		}
	}
	return 1.0
}

func applyCharacterLiveExperience(md *protocol.MasterDatabase, row *characterInstanceRow, gain int64, now time.Time) {
	if gain <= 0 {
		return
	}
	row.Experience += gain
	if md == nil || md.CharacterLevelMaster == nil {
		return
	}
	scalar := characterRarityExpScalar(md, row.CharacterMasterID)
	thresholds := map[int32]int64{}
	var maxLevel int32 = 1
	for _, lv := range md.CharacterLevelMaster.All() {
		if lv.Level <= 0 || lv.ExperienceToLevelUp < 0 || !lv.StartDate.IsZero() && lv.StartDate.After(now) {
			continue
		}
		thresholds[lv.Level] = int64(math.Floor(float64(lv.ExperienceToLevelUp) * scalar))
		if lv.Level > maxLevel {
			maxLevel = lv.Level
		}
	}
	level := row.Level
	if level <= 0 {
		level = 1
	}
	for level < maxLevel {
		need, ok := thresholds[level]
		if !ok || need <= 0 || row.Experience < need {
			break
		}
		row.Experience -= need
		level++
	}
	if level >= maxLevel {
		row.Experience = 0
	}
	row.Level = level
}

type liveRewardGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int32
}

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
	case protocol.ThingTypes_Costume, protocol.ThingTypes_Trophy, protocol.ThingTypes_Stamp,
		protocol.ThingTypes_Nameplate, protocol.ThingTypes_NameColor, protocol.ThingTypes_NameBaseColor,
		protocol.ThingTypes_Decoration, protocol.ThingTypes_AlbumTheme, protocol.ThingTypes_IconFrame,
		protocol.ThingTypes_HomeSkin:
		return masterID > 0
	default:
		return false
	}
}

func (s *LiveService) grantLiveRewards(tx *gorm.DB, accountID int64, grants []liveRewardGrant, md *protocol.MasterDatabase, now int64) ([]protocol.IDataObjectUnion, bool, error) {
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

func sortedStringKeys(m map[string]protocol.IDataObjectUnion) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (s *LiveService) allocateProtocolID(tx *gorm.DB) int64 {
	var id int64
	if err := tx.Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&id).Error; err == nil && id > 0 {
		return id
	}
	return 1
}

func (s *LiveService) resolveAccountID(ctx context.Context, db *gorm.DB, userID int64) (int64, error) {
	var accountID int64
	err := db.WithContext(ctx).Raw(`
		SELECT id FROM auth_accounts
		WHERE id = ? OR public_user_id = ?
		ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END
		LIMIT 1
	`, userID, userID, userID).Scan(&accountID).Error
	if err == nil && accountID > 0 {
		return accountID, nil
	}
	return userID, nil
}

func isCustomLiveMarker(marker int64) bool {
	return marker <= customLiveMarkerBase-700_000_000 && marker >= customLiveMarkerBase-889_999_999
}

type startPayloadMeta struct {
	SettingID      int64
	AutoPlay       bool
	StaminaRatio   int32
	UseStamina     bool
	StoryChallenge bool
	AuditionID     *int64
}

func parseStartPayloadMeta(raw []byte) startPayloadMeta {
	var meta startPayloadMeta
	if len(raw) == 0 {
		return meta
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return meta
	}
	toInt64 := func(v any) int64 {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int64:
			return n
		case string:
			vv, _ := strconv.ParseInt(n, 10, 64)
			return vv
		}
		return 0
	}
	for _, key := range []string{"LiveSettingMasterId", "liveSettingMasterId", "mLiveSettingId"} {
		if v, ok := m[key]; ok {
			meta.SettingID = toInt64(v)
			break
		}
	}
	for _, key := range []string{"IsAutoPlay", "isAutoPlay"} {
		if v, ok := m[key].(bool); ok {
			meta.AutoPlay = v
		}
	}
	for _, key := range []string{"UseStamina", "useStamina"} {
		if v, ok := m[key].(bool); ok {
			meta.UseStamina = v
		}
	}
	for _, key := range []string{"StaminaConsumptionRatio", "staminaConsumptionRatio"} {
		if v, ok := m[key]; ok {
			meta.StaminaRatio = int32(toInt64(v))
		}
	}
	for _, key := range []string{"IsStoryEventChallenge", "isStoryEventChallenge"} {
		if v, ok := m[key].(bool); ok {
			meta.StoryChallenge = v
		}
	}
	for _, key := range []string{"AuditionMasterId", "auditionMasterId"} {
		if v, ok := m[key]; ok && v != nil {
			if id := toInt64(v); id > 0 {
				meta.AuditionID = &id
			}
		}
	}
	return meta
}

type finishLiveStoredResponse struct {
	Payload *protocol.FinishLiveResult
	Updates []protocol.IDataObjectUnion
	Effects []any
}

func marshalStoredFinishResponse(payload *protocol.FinishLiveResult, updates []protocol.IDataObjectUnion, effects []any) []byte {
	raw, _ := msgpack.Marshal(&finishLiveStoredResponse{Payload: payload, Updates: updates, Effects: effects})
	return raw
}

func unmarshalStoredFinishResponse(raw []byte) (*finishLiveStoredResponse, error) {
	var stored finishLiveStoredResponse
	if err := msgpack.Unmarshal(raw, &stored); err != nil {
		return nil, err
	}
	if stored.Payload == nil {
		return nil, fmt.Errorf("stored live response payload is nil")
	}
	return &stored, nil
}

func activePeriodKeyJST(nowMs int64) string {
	jst := time.FixedZone("JST", 9*60*60)
	return time.UnixMilli(nowMs).In(jst).Format("2006-01-02")
}

func dropGroupPeriodKey(dropGroupID int64) string {
	return fmt.Sprintf("drop:%d", dropGroupID)
}

func normalizeDecimalString(v string) string {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return v
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

const (
	csLiveModeNormal      = 1
	csLiveModeAudition    = 2
	csLiveModeLeague      = 3
	csLiveModeConcert     = 4
	csLiveModeBonus       = 5
	csLiveModeGhost       = 6
	csLiveModeTrialParty  = 7
	csLiveModeLesson      = 8
	csLiveModeMusicCourse = 9
	csLiveModeTripleCast  = 10
	csLiveModeMultiLive   = 11
	csLiveModeMultiRoom   = 12
)

func toCSharpLiveMode(mode int32) int32 {
	switch mode {
	case LiveModeNormal:
		return csLiveModeNormal
	case LiveModeLesson:
		return csLiveModeLesson
	case LiveModeGhost:
		return csLiveModeGhost
	case LiveModeMultiLive:
		return csLiveModeMultiLive
	case LiveModeConcert:
		return csLiveModeConcert
	case LiveModeBonus:
		return csLiveModeBonus
	case LiveModeTripleCast:
		return csLiveModeTripleCast
	case LiveModeMusicCourse, LiveModeTournament:
		return csLiveModeMusicCourse
	case LiveModeTrialParty:
		return csLiveModeTrialParty
	case LiveModeMultiRoom:
		return csLiveModeMultiRoom
	default:
		return csLiveModeNormal
	}
}

func liveMaxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

type liveSessionRow struct {
	ID             string `gorm:"column:id"`
	UserID         int64  `gorm:"column:user_id"`
	LiveMasterID   int64  `gorm:"column:live_master_id"`
	MusicMasterID  int64  `gorm:"column:music_master_id"`
	Difficulty     int32  `gorm:"column:difficulty"`
	PartyID        *int64 `gorm:"column:party_id"`
	LiveSettingID  int64  `gorm:"column:live_setting_master_id"`
	StaminaCost    int32  `gorm:"column:stamina_cost"`
	StaminaBefore  int32  `gorm:"column:stamina_before"`
	StaminaSettled bool   `gorm:"column:stamina_settled"`
	State          int32  `gorm:"column:state"`
	StartedAt      int64  `gorm:"column:started_at"`
	ExpiresAt      int64  `gorm:"column:expires_at"`
	ActiveLiveID   *int64 `gorm:"column:active_live_id"`
	Mode           int32  `gorm:"column:mode"`
	IsAutoPlay     bool   `gorm:"column:is_auto_play"`
	StartPayload   []byte `gorm:"column:start_payload"`
	RequestHash    []byte `gorm:"column:request_hash"`
	ResponseBlob   []byte `gorm:"column:response_blob"`
}

const liveSessionSelectColumns = `id, user_id, live_master_id, music_master_id, difficulty, party_id, live_setting_master_id,
	stamina_cost, stamina_before, stamina_settled, state, started_at, expires_at, active_live_id, mode, is_auto_play,
	start_payload, request_hash, response_blob`

func (s *LiveService) masterDB() *protocol.MasterDatabase {
	if s.c != nil && s.c.MasterData != nil {
		return s.c.MasterData.Current()
	}
	return nil
}

func maxStaminaForRank(md *protocol.MasterDatabase, rank int32) int32 {
	maxStamina := int32(100)
	if md != nil && md.PlayerRankMaster != nil {
		if row, ok := md.PlayerRankMaster.Find(rank); ok && row.MaxStamina > 0 {
			return row.MaxStamina
		}
	}
	return maxStamina
}

func recoverProfileStaminaFields(current, maxStamina int32, restoredAt, now int64) (int32, int64) {
	if current >= maxStamina || restoredAt <= 0 {
		return current, restoredAt
	}
	rec := (now - restoredAt) / (80 * 1000)
	if rec <= 0 {
		return current, restoredAt
	}
	newCurrent := int64(current) + rec
	if newCurrent >= int64(maxStamina) {
		return maxStamina, now
	}
	return int32(newCurrent), restoredAt + rec*80*1000
}

func findLiveMaster(md *protocol.MasterDatabase, id int64) *protocol.LiveMaster {
	if md != nil && md.LiveMaster != nil && id > 0 {
		if row, ok := md.LiveMaster.Find(id); ok {
			return &row
		}
	}
	return nil
}

func findMusicMaster(md *protocol.MasterDatabase, id int64) *protocol.MusicMaster {
	if md != nil && md.MusicMaster != nil && id > 0 {
		if row, ok := md.MusicMaster.Find(id); ok {
			return &row
		}
	}
	return nil
}

func decodeJSONMap(raw []byte) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

func jsonInt64Ptr(m map[string]any, keys ...string) *int64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				vv := int64(n)
				return &vv
			case int64:
				vv := n
				return &vv
			case string:
				if parsed, err := strconv.ParseInt(n, 10, 64); err == nil {
					return &parsed
				}
			}
		}
	}
	return nil
}

func jsonBoolVal(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k].(bool); ok {
			return v
		}
	}
	return false
}

func (s *LiveService) startLiveSession(
	ctx context.Context,
	userID int64,
	liveMasterID int64,
	partyID int64,
	mode int32,
	useStamina bool,
	staminaRatio int32,
	payload any,
) (*protocol.LiveUnit, *model.UserProfile, error) {
	if userID <= 0 || liveMasterID < 0 || s.c == nil || s.c.DB == nil {
		return nil, nil, ErrLiveInvalidArgument
	}
	now := s.nowMs()
	md := s.masterDB()
	live := findLiveMaster(md, liveMasterID)
	musicMasterID := int64(0)
	difficulty := int32(0)
	if live != nil {
		musicMasterID = live.MusicMasterId
		difficulty = int32(live.Difficulty)
	}
	music := findMusicMaster(md, musicMasterID)
	csMode := toCSharpLiveMode(mode)
	liveSettingID := int64(0)
	isAutoPlay := false
	isStoryChallenge := false
	useStaminaInput := useStamina
	staminaRatioInput := staminaRatio
	var startPayloadBytes []byte
	if payload != nil {
		if rawJSON, err := json.Marshal(payload); err == nil {
			meta := parseStartPayloadMeta(rawJSON)
			liveSettingID = meta.SettingID
			isAutoPlay = meta.AutoPlay
			isStoryChallenge = meta.StoryChallenge
			if meta.UseStamina {
				useStaminaInput = true
			}
			if meta.StaminaRatio > 0 {
				staminaRatioInput = meta.StaminaRatio
			}
			if m := decodeJSONMap(rawJSON); m != nil {
				if id := jsonInt64Ptr(m, "LeagueMasterId", "leagueMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeLeague
				} else if id := jsonInt64Ptr(m, "ConcertStageMasterId", "concertStageMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeConcert
				} else if id := jsonInt64Ptr(m, "BonusLiveStageMasterId", "bonusLiveStageMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeBonus
				} else if id := jsonInt64Ptr(m, "GhostLiveMasterId", "ghostLiveMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeGhost
				} else if id := jsonInt64Ptr(m, "TrialPartyEventStageMasterId", "trialPartyEventStageMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeTrialParty
				} else if meta.AuditionID != nil && *meta.AuditionID > 0 {
					csMode = csLiveModeAudition
				}
			}
		}
		startPayloadBytes, _ = msgpack.Marshal(payload)
	}
	if len(startPayloadBytes) == 0 {
		startPayloadBytes = []byte("{}")
	}
	if liveSettingID <= 0 {
		if setting := findLiveSettingMaster(md, 0, live, csMode); setting != nil {
			liveSettingID = setting.Id
		}
	}

	staminaCost := int32(0)
	baseStamina := int32(0)
	if music != nil && !music.IsLongVersion {
		baseStamina = music.StaminaConsumption
	}
	if baseStamina <= 0 && staminaRatioInput > 0 {
		baseStamina = staminaRatioInput
	}
	if baseStamina > 0 {
		switch {
		case music != nil && music.IsLongVersion:
			staminaCost = 0
		case csMode == csLiveModeNormal && !isStoryChallenge:
			ratio := int32(1)
			if useStaminaInput && staminaRatioInput > 0 {
				ratio = staminaRatioInput
			}
			staminaCost = baseStamina * ratio
		case useStaminaInput:
			ratio := staminaRatioInput
			if ratio <= 0 {
				ratio = 1
			}
			if ratio > 100 {
				ratio = 100
			}
			staminaCost = baseStamina * ratio
		}
	}
	if staminaCost < 0 {
		return nil, nil, ErrLiveInvalidArgument
	}

	var updatedProfile *model.UserProfile
	var unit *protocol.LiveUnit
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		accountID, err := s.resolveAccountID(ctx, tx, userID)
		if err != nil {
			return err
		}
		var profile model.UserProfile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", accountID).First(&profile).Error; err != nil {
			return err
		}
		maxStamina := maxStaminaForRank(md, profile.PlayerRank)
		recCurrent, recAt := recoverProfileStaminaFields(profile.CurrentStamina, maxStamina, profile.MaxStaminaRestoredAt, now)
		profile.CurrentStamina = recCurrent
		profile.MaxStaminaRestoredAt = recAt
		staminaBefore := profile.CurrentStamina
		if staminaCost > 0 {
			if profile.CurrentStamina < staminaCost {
				return &InsufficientStaminaError{Required: staminaCost, Current: profile.CurrentStamina}
			}
			profile.CurrentStamina -= staminaCost
			profile.MaxStaminaRestoredAt = now
			profile.UpdatedAt = now
			profile.Revision++
			if err := tx.Model(&model.UserProfile{}).Where("user_id = ?", accountID).Updates(map[string]any{
				"current_stamina": profile.CurrentStamina, "max_stamina_restored_at": now,
				"updated_at": now, "revision": gorm.Expr("revision + 1"),
			}).Error; err != nil {
				return err
			}
			updatedProfile = &profile
		}

		// Replay an identical active start without double-consuming stamina.
		var activeRows []liveSessionRow
		if err := tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? AND state = ? AND expires_at > ? ORDER BY started_at DESC LIMIT 1`, accountID, liveSessionStateStarted, now).Scan(&activeRows).Error; err == nil && len(activeRows) > 0 {
			active := activeRows[0]
			if string(active.StartPayload) == string(startPayloadBytes) && active.ActiveLiveID != nil {
				unit = s.buildLiveUnit(accountID, partyID, live, music, *active.ActiveLiveID, mode == LiveModeLesson || csMode == csLiveModeLesson)
				return nil
			}
		}
		if err := tx.Exec(`UPDATE live_sessions SET state = ?, completed_at = COALESCE(completed_at, ?), retired_at = COALESCE(retired_at, ?), updated_at = ?, revision = revision + 1 WHERE user_id = ? AND state = ? AND expires_at > ?`,
			liveSessionStateRetired, now, now, now, accountID, liveSessionStateStarted, now).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE live_sessions SET state = ?, completed_at = COALESCE(completed_at, ?), updated_at = ?, revision = revision + 1 WHERE user_id = ? AND state = ? AND expires_at <= ?`,
			liveSessionStateExpired, now, now, accountID, liveSessionStateStarted, now).Error; err != nil {
			return err
		}

		activeLiveID := s.allocateProtocolID(tx)
		unit = s.buildLiveUnit(accountID, partyID, live, music, activeLiveID, mode == LiveModeLesson || csMode == csLiveModeLesson)
		var partyPtr *int64
		if partyID > 0 {
			var internalPartyID int64
			if err := tx.Raw(`SELECT id FROM parties WHERE user_id = ? AND (protocol_object_id = ? OR id = ?) LIMIT 1`, accountID, partyID, partyID).Scan(&internalPartyID).Error; err == nil && internalPartyID > 0 {
				partyPtr = &internalPartyID
			}
		}
		snapshotJSON := "{}"
		if unit != nil && len(unit.Actors) > 0 {
			if b, err := json.Marshal(unit.Actors); err == nil {
				snapshotJSON = string(b)
			}
		}
		return tx.Exec(`
			INSERT INTO live_sessions (
				id, user_id, live_master_id, difficulty, party_id, party_snapshot_json, stamina_cost, state,
				nonce, started_at, expires_at, music_master_id, live_setting_master_id, start_payload, stamina_before,
				stamina_settled, mode, is_auto_play, active_live_id, updated_at, revision
			) VALUES (?, ?, ?, ?, ?, ?::jsonb, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		`, newOpaqueID("live_"), accountID, liveMasterID, difficulty, partyPtr, snapshotJSON, staminaCost,
			liveSessionStateStarted, newOpaqueID("nonce_"), now, now+liveSessionLifetimeMs, musicMasterID, liveSettingID,
			startPayloadBytes, staminaBefore, true, csMode, isAutoPlay, activeLiveID, now).Error
	})
	if err != nil {
		return nil, nil, err
	}
	return unit, updatedProfile, nil
}

func (s *LiveService) buildLiveUnit(accountID, partyID int64, live *protocol.LiveMaster, music *protocol.MusicMaster, activeLiveID int64, isLesson bool) *protocol.LiveUnit {
	unit := EmptyLiveUnit(activeLiveID)
	unit.BaseScorePercentage = 100
	unit.MaxPrincipal = 1000
	if live != nil {
		unit.BaseScoreDifficultyAutoCoefficient = liveDifficultyRate(live.Difficulty)
	}
	if isLesson {
		unit.BaseScoreDifficultyAutoCoefficient = 1.05
	}
	rows := s.loadPartyCharacters(s.c.DB, accountID, partyID, isLesson)
	md := s.masterDB()
	var totalStatus int32
	for i, ch := range rows {
		baseID := int64(0)
		if ch.CharacterBaseMasterID != nil {
			baseID = *ch.CharacterBaseMasterID
		} else if ch.CharacterBaseID != nil {
			baseID = *ch.CharacterBaseID
		}
		status := &protocol.Status{}
		if md != nil && md.CharacterMaster != nil {
			if cm, ok := md.CharacterMaster.Find(ch.CharacterMasterID); ok && cm.MinLevelStatus != nil {
				scale := float64(liveMaxInt32(ch.Level, 1)) / 10.0
				status.Vocal = int32(float64(cm.MinLevelStatus.Vocal) * scale)
				status.Expression = int32(float64(cm.MinLevelStatus.Expression) * scale)
				status.Concentration = int32(float64(cm.MinLevelStatus.Concentration) * scale)
			}
		}
		if status.Vocal == 0 && status.Expression == 0 && status.Concentration == 0 {
			base := 100 * ch.Level
			status.Vocal, status.Expression, status.Concentration = base, base, base
		}
		status.TotalStatus = status.Vocal + status.Expression + status.Concentration
		totalStatus += status.TotalStatus
		id := ch.ProtocolObjectID
		if id <= 0 {
			id = ch.ID
		}
		unit.Actors[int32(i+1)] = &protocol.Actor{
			Id: id, CharacterBaseMasterId: baseID, CharacterMasterId: ch.CharacterMasterID,
			AwakeningPhase: ch.AwakeningLevel, TalentStage: ch.BloomLevel, Position: int32(i + 1),
			SenseLevel: ch.SenseLevel, BaseStatus: status, CurrentStatus: status,
		}
	}
	unit.TotalStatus = totalStatus
	return unit
}

func (s *LiveService) loadPartyCharacters(db *gorm.DB, accountID, partyID int64, isLesson bool) []characterInstanceRow {
	const baseCols = `ci.id, ci.user_id, ci.protocol_object_id, ci.character_master_id, ci.character_base_id,
		ci.character_base_master_id, ci.level, ci.experience, ci.sense_level, ci.bloom_level, ci.awakening_level,
		COALESCE(ci.favorite, false) AS favorite`
	var rows []characterInstanceRow
	if isLesson && partyID <= 0 {
		_ = db.Raw(`SELECT `+baseCols+` FROM character_instances ci WHERE ci.user_id = ? ORDER BY ci.id LIMIT 1`, accountID).Scan(&rows).Error
		return rows
	}
	if partyID > 0 {
		_ = db.Raw(`SELECT `+baseCols+` FROM party_slots ps JOIN parties p ON p.id = ps.party_id
			JOIN character_instances ci ON ci.id = ps.character_instance_id
			WHERE p.user_id = ? AND (p.protocol_object_id = ? OR p.id = ?) ORDER BY ps.position LIMIT 5`, accountID, partyID, partyID).Scan(&rows).Error
	}
	if len(rows) == 0 {
		limit := 5
		_ = limit
		_ = db.Raw(`SELECT `+baseCols+` FROM character_instances ci WHERE ci.user_id = ? ORDER BY ci.id LIMIT 5`, accountID).Scan(&rows).Error
	}
	return rows
}

func (s *LiveService) startTripleCastSession(ctx context.Context, userID, liveMasterID, tripleCastMasterID int64) (*protocol.StartTripleCastLiveResult, error) {
	if userID <= 0 || liveMasterID <= 0 || tripleCastMasterID <= 0 || s.c == nil || s.c.DB == nil {
		return nil, ErrLiveInvalidArgument
	}
	md := s.masterDB()
	live := findLiveMaster(md, liveMasterID)
	if live == nil {
		return nil, ErrLiveInvalidArgument
	}
	var triple *protocol.TripleCastMaster
	if md != nil && md.TripleCastMaster != nil {
		if row, ok := md.TripleCastMaster.Find(tripleCastMasterID); ok {
			triple = &row
		}
	}
	if triple == nil {
		return nil, ErrLiveNotFound
	}
	if triple.MusicMasterId <= 0 || live.MusicMasterId != triple.MusicMasterId {
		return nil, ErrLiveInvalidArgument
	}
	if live.Difficulty <= protocol.MusicDifficulties_None || live.Difficulty > triple.MaxDifficulty {
		return nil, ErrLiveInvalidArgument
	}
	music := findMusicMaster(md, triple.MusicMasterId)
	now := s.nowMs()
	startPayloadBytes, _ := msgpack.Marshal(protocol.StartTripleCastLivePayload{MLiveId: liveMasterID, MTripleCastId: tripleCastMasterID})
	result := &protocol.StartTripleCastLiveResult{LiveUnits: make([]*protocol.LiveUnitWithOrder, 3)}

	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		accountID, err := s.resolveAccountID(ctx, tx, userID)
		if err != nil {
			return err
		}
		if err := tx.Exec(`SELECT 1 FROM auth_accounts WHERE id = ? FOR UPDATE`, accountID).Error; err != nil {
			return err
		}
		reqHash := sha256.Sum256(startPayloadBytes)
		var active liveSessionRow
		_ = tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? AND state = ? AND expires_at > ? ORDER BY started_at DESC LIMIT 1`, accountID, liveSessionStateStarted, now).Scan(&active).Error
		if active.ID != "" {
			if active.Mode == csLiveModeTripleCast && len(active.RequestHash) == 32 && string(active.RequestHash) == string(reqHash[:]) && len(active.ResponseBlob) > 0 {
				if err := msgpack.Unmarshal(active.ResponseBlob, result); err == nil {
					return nil
				}
			}
			return ErrLiveConflict
		}
		var basic struct {
			PartyOrder1 *int32 `gorm:"column:party_order_1"`
			PartyOrder2 *int32 `gorm:"column:party_order_2"`
			PartyOrder3 *int32 `gorm:"column:party_order_3"`
		}
		_ = tx.Raw(`SELECT party_order_1, party_order_2, party_order_3 FROM triple_cast_user_basics WHERE user_id = ?`, accountID).Scan(&basic).Error
		if basic.PartyOrder1 == nil || basic.PartyOrder2 == nil || basic.PartyOrder3 == nil ||
			*basic.PartyOrder1 == *basic.PartyOrder2 || *basic.PartyOrder1 == *basic.PartyOrder3 || *basic.PartyOrder2 == *basic.PartyOrder3 {
			return ErrLiveConflict
		}
		partyOrders := [3]int32{*basic.PartyOrder1, *basic.PartyOrder2, *basic.PartyOrder3}
		activeLiveID := s.allocateProtocolID(tx)
		seenChars := map[int64]bool{}
		for order := 0; order < 3; order++ {
			var partyInternalID int64
			if err := tx.Raw(`SELECT id FROM triple_cast_parties WHERE user_id = ? AND party_order = ?`, accountID, partyOrders[order]).Scan(&partyInternalID).Error; err != nil || partyInternalID <= 0 {
				return ErrLiveNotFound
			}
			rows := s.loadTripleCastPartyCharacters(tx, accountID, partyInternalID)
			if len(rows) != 5 {
				return ErrLiveConflict
			}
			base := s.buildActorUnitFromRows(rows, live, activeLiveID, false)
			for _, ch := range rows {
				if seenChars[ch.ID] {
					return ErrLiveConflict
				}
				seenChars[ch.ID] = true
			}
			result.LiveUnits[order] = &protocol.LiveUnitWithOrder{
				Actors: base.Actors, TimeEvents: base.TimeEvents, PossibleSenses: base.PossibleSenses,
				StartEffects: base.StartEffects, StarAct: base.StarAct, TotalStatus: base.TotalStatus,
				StarActSenseLightCount: base.StarActSenseLightCount, MaxPrincipal: base.MaxPrincipal,
				IsFirstPlayOlivier: base.IsFirstPlayOlivier, BaseScorePercentage: base.BaseScorePercentage,
				BaseScoreDifficultyAutoCoefficient: base.BaseScoreDifficultyAutoCoefficient,
				UActiveLiveId:                      activeLiveID, Order: int32(order),
			}
		}
		_ = music
		resultBlob, _ := msgpack.Marshal(result)
		return tx.Exec(`
			INSERT INTO live_sessions (
				id, user_id, live_master_id, difficulty, party_id, party_snapshot_json, stamina_cost, state,
				nonce, started_at, expires_at, music_master_id, live_setting_master_id, start_payload, stamina_before,
				stamina_settled, mode, is_auto_play, active_live_id, request_hash, response_blob, updated_at, revision
			) VALUES (?, ?, ?, ?, NULL, '{}'::jsonb, 0, ?, ?, ?, ?, ?, 0, ?, 0, true, ?, false, ?, ?, ?, ?, 1)
		`, newOpaqueID("tc_"), accountID, liveMasterID, int32(live.Difficulty), liveSessionStateStarted,
			newOpaqueID("nonce_"), now, now+liveSessionLifetimeMs, live.MusicMasterId, startPayloadBytes,
			csLiveModeTripleCast, activeLiveID, reqHash[:], resultBlob, now).Error
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *LiveService) loadTripleCastPartyCharacters(db *gorm.DB, accountID, partyID int64) []characterInstanceRow {
	var rows []characterInstanceRow
	_ = db.Raw(`SELECT ci.id, ci.user_id, ci.protocol_object_id, ci.character_master_id, ci.character_base_id,
		ci.character_base_master_id, ci.level, ci.experience, ci.sense_level, ci.bloom_level, ci.awakening_level,
		COALESCE(ci.favorite, false) AS favorite
		FROM triple_cast_party_slots ts JOIN character_instances ci ON ci.id = ts.character_instance_id
		WHERE ts.party_id = ? AND ci.user_id = ? ORDER BY ts.position LIMIT 5`, partyID, accountID).Scan(&rows).Error
	return rows
}

func (s *LiveService) buildActorUnitFromRows(rows []characterInstanceRow, live *protocol.LiveMaster, activeLiveID int64, isLesson bool) *protocol.LiveUnit {
	unit := EmptyLiveUnit(activeLiveID)
	unit.BaseScorePercentage = 100
	unit.MaxPrincipal = 1000
	if live != nil {
		unit.BaseScoreDifficultyAutoCoefficient = liveDifficultyRate(live.Difficulty)
	}
	if isLesson {
		unit.BaseScoreDifficultyAutoCoefficient = 1.05
	}
	md := s.masterDB()
	var totalStatus int32
	for i, ch := range rows {
		baseID := int64(0)
		if ch.CharacterBaseMasterID != nil {
			baseID = *ch.CharacterBaseMasterID
		} else if ch.CharacterBaseID != nil {
			baseID = *ch.CharacterBaseID
		}
		status := &protocol.Status{}
		if md != nil && md.CharacterMaster != nil {
			if cm, ok := md.CharacterMaster.Find(ch.CharacterMasterID); ok && cm.MinLevelStatus != nil {
				scale := float64(liveMaxInt32(ch.Level, 1)) / 10.0
				status.Vocal = int32(float64(cm.MinLevelStatus.Vocal) * scale)
				status.Expression = int32(float64(cm.MinLevelStatus.Expression) * scale)
				status.Concentration = int32(float64(cm.MinLevelStatus.Concentration) * scale)
			}
		}
		if status.Vocal == 0 && status.Expression == 0 && status.Concentration == 0 {
			base := 100 * ch.Level
			status.Vocal, status.Expression, status.Concentration = base, base, base
		}
		status.TotalStatus = status.Vocal + status.Expression + status.Concentration
		totalStatus += status.TotalStatus
		id := ch.ProtocolObjectID
		if id <= 0 {
			id = ch.ID
		}
		unit.Actors[int32(i+1)] = &protocol.Actor{
			Id: id, CharacterBaseMasterId: baseID, CharacterMasterId: ch.CharacterMasterID,
			AwakeningPhase: ch.AwakeningLevel, TalentStage: ch.BloomLevel, Position: int32(i + 1),
			SenseLevel: ch.SenseLevel, BaseStatus: status, CurrentStatus: status,
		}
	}
	unit.TotalStatus = totalStatus
	return unit
}

type finishLiveInput struct {
	Score           int64
	MaxCombo        int32
	IsCleared       bool
	IsAutoPlay      bool
	BaseScoreBlocks []*protocol.BaseScoreBlock
	SenseScore      int64
	StarActScore    int64
	StarActCount    int32
	AdditionalScore int64
	HasBlocks       bool
	SessionID       *string
	AnotherMasterID *int64
}

func calculateTotalScoreFromBlocks(base []*protocol.BaseScoreBlock, senseScore, starActScore int64) int64 {
	if len(base) == 0 {
		return senseScore + starActScore
	}
	var sum int64
	for _, b := range base {
		if b != nil {
			sum += b.Score
		}
	}
	return sum + senseScore + starActScore
}

func (s *LiveService) finishAnotherNotationSession(ctx context.Context, userID, anotherMasterID int64, payload *finishLiveInput) (*protocol.FinishLiveResult, error) {
	if userID <= 0 || anotherMasterID == 0 {
		return nil, ErrLiveInvalidArgument
	}
	if isCustomLiveMarker(anotherMasterID) {
		res := neutralFinishLiveResult()
		res.ClearLamp = protocol.ClearLamps_None
		if payload != nil {
			ach := calculateAchievementRateFromBlocks(payload.BaseScoreBlocks)
			res.ClearLamp = calculateClearLamp(payload.IsCleared, payload.MaxCombo, int32(ach.NoteCount), ach)
			res.RateGrade = calculateRateGrade(ach.ThisTime)
			res.AchievementRateAverage = ach.ThisTime
			if !payload.IsAutoPlay {
				res.RateResult = &protocol.RateResult{
					AchievementRateResult: &protocol.RateUpdateResult{ThisTime: ach.ThisTime},
					LiveRateResult:        &protocol.RateUpdateResult{},
				}
			}
		}
		return res, nil
	}
	md := s.masterDB()
	var musicMasterID int64
	var difficulty protocol.MusicDifficulties
	if md != nil && md.AnotherNotationMaster != nil {
		an, ok := md.AnotherNotationMaster.Find(anotherMasterID)
		if !ok || an.MusicMasterId <= 0 {
			return nil, ErrLiveInvalidArgument
		}
		musicMasterID = an.MusicMasterId
		difficulty = an.Difficulty
	}
	if payload == nil {
		payload = &finishLiveInput{IsCleared: true}
	}
	payload.AnotherMasterID = &anotherMasterID
	if len(payload.BaseScoreBlocks) > 0 {
		payload.HasBlocks = true
		payload.Score = calculateTotalScoreFromBlocks(payload.BaseScoreBlocks, payload.SenseScore, payload.StarActScore)
		var maxCombo int32
		for _, b := range payload.BaseScoreBlocks {
			if b != nil && b.Combo > maxCombo {
				maxCombo = b.Combo
			}
		}
		payload.MaxCombo = maxCombo
		last := payload.BaseScoreBlocks[len(payload.BaseScoreBlocks)-1]
		if last != nil {
			payload.IsCleared = last.Life > 0
		}
	}
	// Check if this bridges an active Music Course session.
	accountID, err := s.resolveAccountID(ctx, s.c.DB, userID)
	if err != nil {
		return nil, err
	}
	var sess liveSessionRow
	now := s.nowMs()
	_ = s.c.DB.WithContext(ctx).Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? ORDER BY started_at DESC, id DESC LIMIT 1`, accountID).Scan(&sess).Error
	belongsToCourse := sess.ID != "" && sess.Mode == csLiveModeMusicCourse &&
		((sess.State == liveSessionStateStarted && sess.ExpiresAt > now) || sess.State == liveSessionStateCompleted) &&
		sess.MusicMasterID == musicMasterID && sess.IsAutoPlay == payload.IsAutoPlay &&
		sess.Difficulty == int32(difficulty)
	if belongsToCourse {
		sid := sess.ID
		payload.SessionID = &sid
		return s.finishLiveCore(ctx, userID, payload)
	}
	return s.finishLiveCore(ctx, userID, payload)
}

func (s *LiveService) finishLiveCore(ctx context.Context, userID int64, input *finishLiveInput) (*protocol.FinishLiveResult, error) {
	if s.c == nil || s.c.DB == nil {
		return nil, ErrLiveNotFound
	}
	if input.Score < 0 || input.MaxCombo < 0 {
		return nil, ErrLiveInvalidArgument
	}
	now := s.nowMs()
	md := s.masterDB()
	var result *protocol.FinishLiveResult
	err := s.c.WithTx(ctx, func(tx *gorm.DB) error {
		accountID, err := s.resolveAccountID(ctx, tx, userID)
		if err != nil {
			return err
		}
		if err := tx.Exec(`SELECT 1 FROM auth_accounts WHERE id = ? FOR UPDATE`, accountID).Error; err != nil {
			return err
		}
		var sess liveSessionRow
		if input.SessionID != nil {
			err = tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? AND id = ? LIMIT 1 FOR UPDATE`, accountID, *input.SessionID).Scan(&sess).Error
		} else if input.AnotherMasterID != nil {
			err = tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? AND mode = ? AND state = ? ORDER BY started_at DESC LIMIT 1 FOR UPDATE`, accountID, csLiveModeMusicCourse, liveSessionStateStarted).Scan(&sess).Error
		} else {
			err = tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? ORDER BY started_at DESC, id DESC LIMIT 1 FOR UPDATE`, accountID).Scan(&sess).Error
		}
		if err != nil || sess.ID == "" {
			if input.AnotherMasterID != nil {
				// Standalone Another Notation has no StartLive session.
				var musicMasterID int64
				var difficulty protocol.MusicDifficulties
				if md != nil && md.AnotherNotationMaster != nil {
					if an, ok := md.AnotherNotationMaster.Find(*input.AnotherMasterID); ok {
						musicMasterID, difficulty = an.MusicMasterId, an.Difficulty
					}
				}
				sess = liveSessionRow{
					ID: "", UserID: accountID, LiveMasterID: 0, MusicMasterID: musicMasterID,
					Difficulty: int32(difficulty), State: liveSessionStateStarted, StartedAt: now,
					ExpiresAt: now + liveSessionLifetimeMs, Mode: csLiveModeMusicCourse, LiveSettingID: 0,
				}
			} else {
				return ErrLiveNotFound
			}
		}

		requestBytes, _ := json.Marshal(struct {
			Score   int64
			Combo   int32
			Cleared bool
			LiveID  int64
			Another *int64
		}{input.Score, input.MaxCombo, input.IsCleared, sess.LiveMasterID, input.AnotherMasterID})
		reqHash := sha256.Sum256(requestBytes)

		if sess.ID != "" {
			if sess.State == liveSessionStateCompleted {
				if len(sess.RequestHash) == 32 && string(sess.RequestHash) == string(reqHash[:]) && len(sess.ResponseBlob) > 0 {
					if stored, err := unmarshalStoredFinishResponse(sess.ResponseBlob); err == nil {
						result = stored.Payload
						return nil
					}
				}
				return ErrLiveConflict
			}
			if sess.State != liveSessionStateStarted {
				return ErrLiveConflict
			}
			if sess.ExpiresAt > 0 && sess.ExpiresAt <= now {
				_ = tx.Exec(`UPDATE live_sessions SET state = ?, completed_at = ?, updated_at = ?, revision = revision + 1 WHERE id = ? AND user_id = ?`, liveSessionStateExpired, now, now, sess.ID, accountID).Error
				return ErrLiveConflict
			}
		}

		liveMasterID := sess.LiveMasterID
		live := findLiveMaster(md, liveMasterID)
		musicMasterID := sess.MusicMasterID
		difficulty := protocol.MusicDifficulties(sess.Difficulty)
		if live != nil {
			musicMasterID = live.MusicMasterId
			difficulty = live.Difficulty
		}
		if input.AnotherMasterID != nil {
			if md != nil && md.AnotherNotationMaster != nil {
				if an, ok := md.AnotherNotationMaster.Find(*input.AnotherMasterID); ok {
					musicMasterID = an.MusicMasterId
					difficulty = an.Difficulty
				}
			}
		}
		music := findMusicMaster(md, musicMasterID)
		startMeta := parseStartPayloadMeta(sess.StartPayload)
		isAudition := sess.Mode == csLiveModeAudition || startMeta.AuditionID != nil
		isAutoPlay := sess.IsAutoPlay || input.IsAutoPlay || startMeta.AutoPlay
		recordsPerformance := !isAutoPlay
		isGhost := sess.Mode == csLiveModeGhost
		isMultiRoom := sess.Mode == csLiveModeMultiRoom
		isMusicCourse := sess.Mode == csLiveModeMusicCourse
		isLesson := sess.Mode == csLiveModeLesson

		effectiveScore := input.Score
		effectiveMaxCombo := input.MaxCombo
		if input.HasBlocks && len(input.BaseScoreBlocks) > 0 {
			effectiveScore = calculateTotalScoreFromBlocks(input.BaseScoreBlocks, input.SenseScore, input.StarActScore)
			var maxC int32
			for _, b := range input.BaseScoreBlocks {
				if b != nil && b.Combo > maxC {
					maxC = b.Combo
				}
			}
			effectiveMaxCombo = maxC
			if last := input.BaseScoreBlocks[len(input.BaseScoreBlocks)-1]; last != nil {
				input.IsCleared = last.Life > 0
			}
		}
		if effectiveScore < 0 {
			return ErrLiveInvalidArgument
		}

		var achievement achievementCalculation
		if len(input.BaseScoreBlocks) > 0 {
			achievement = calculateAchievementRateFromBlocks(input.BaseScoreBlocks)
		} else {
			noteCount := int32(0)
			if live != nil {
				noteCount = live.NoteCount
			}
			achievement = estimateAchievementFromSummary(effectiveScore, effectiveMaxCombo, noteCount, input.IsCleared)
		}
		effectiveCleared := input.IsCleared

		profileRow := model.UserProfile{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", accountID).First(&profileRow).Error; err != nil {
			return err
		}
		staminaCost := sess.StaminaCost
		profileChanged := false
		if !sess.StaminaSettled {
			consume := staminaCost
			if consume > profileRow.CurrentStamina {
				consume = profileRow.CurrentStamina
			}
			if consume < 0 {
				consume = 0
			}
			staminaCost = consume
			profileRow.CurrentStamina -= consume
			profileRow.MaxStaminaRestoredAt = now
			if err := tx.Exec(`UPDATE user_profiles SET current_stamina = ?, max_stamina_restored_at = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, profileRow.CurrentStamina, now, now, accountID).Error; err != nil {
				return err
			}
			profileChanged = true
		}
		staminaBeforeRankReward := profileRow.CurrentStamina

		recordsOrdinaryPerformance := recordsPerformance && !isMultiRoom && input.AnotherMasterID == nil
		recordsStageBest := recordsPerformance && !isMultiRoom && input.AnotherMasterID == nil && liveMasterID > 0
		thisLamp := protocol.ClearLamps_None
		if recordsOrdinaryPerformance {
			thisLamp = calculateClearLamp(effectiveCleared, effectiveMaxCombo, int32(achievement.NoteCount), achievement)
		}
		liveRate := float64(0)
		if recordsOrdinaryPerformance {
			liveRate = calculateLiveRate(live, music, achievement.ThisTime)
		}

		difficultyInt := int32(difficulty)
		type stageRow struct {
			ProtocolObjectID    int64   `gorm:"column:protocol_object_id"`
			PlayCount           int64   `gorm:"column:play_count"`
			ClearCount          int64   `gorm:"column:clear_count"`
			BestScore           int64   `gorm:"column:best_score"`
			BestCombo           int32   `gorm:"column:best_combo"`
			FullCombo           bool    `gorm:"column:full_combo"`
			AllPerfect          bool    `gorm:"column:all_perfect"`
			FirstClearedAt      *int64  `gorm:"column:first_cleared_at"`
			BestAchievementRate float64 `gorm:"column:best_achievement_rate"`
			BestNotationRate    float64 `gorm:"column:best_notation_rate"`
			BestLiveRate        float64 `gorm:"column:best_live_rate"`
			ClearLamp           int32   `gorm:"column:clear_lamp"`
		}
		var stage stageRow
		if liveMasterID > 0 {
			_ = tx.Raw(`SELECT protocol_object_id, play_count, clear_count, best_score, best_combo, full_combo, all_perfect, first_cleared_at, best_achievement_rate, best_notation_rate, best_live_rate, clear_lamp
				FROM live_stage_states WHERE user_id = ? AND live_master_id = ? AND difficulty = ?`, accountID, liveMasterID, difficultyInt).Scan(&stage).Error
		}

		var totalBeforeRaw float64
		_ = tx.Raw(`SELECT COALESCE(SUM(best_notation_rate), 0) FROM (SELECT best_notation_rate FROM live_stage_states WHERE user_id = ? AND best_notation_rate > 0 ORDER BY best_notation_rate DESC LIMIT ?) t`, accountID, playerRateBestCount).Row().Scan(&totalBeforeRaw)
		totalBefore := math.Round(totalBeforeRaw*100) / 100
		beforeLamp := protocol.ClearLamps(stage.ClearLamp)
		bestLamp := beforeLamp
		if recordsOrdinaryPerformance {
			bestLamp = strongerClearLamp(beforeLamp, thisLamp)
		}
		previousAchievementRate := stage.BestAchievementRate
		previousLiveRate := stage.BestLiveRate
		bestAchievement := previousAchievementRate
		if recordsPerformance {
			bestAchievement = math.Max(previousAchievementRate, achievement.ThisTime)
		}
		bestLiveRate := previousLiveRate
		if recordsOrdinaryPerformance {
			bestLiveRate = math.Max(previousLiveRate, liveRate)
		}
		bestRateGrade := calculateRateGrade(bestAchievement)
		isHighScore := false
		protocolObjectID := stage.ProtocolObjectID
		if recordsStageBest && protocolObjectID <= 0 {
			protocolObjectID = s.allocateProtocolID(tx)
		}

		updates := make([]protocol.IDataObjectUnion, 0, 16)
		updateKeys := map[string]bool{}
		addUpdate := func(key string, obj protocol.IDataObjectUnion) {
			if updateKeys[key] {
				return
			}
			updateKeys[key] = true
			updates = append(updates, obj)
		}

		if recordsStageBest {
			playCount := stage.PlayCount + 1
			clearCount := stage.ClearCount
			if effectiveCleared {
				clearCount++
			}
			bestScore := effectiveScore
			if stage.BestScore > bestScore {
				bestScore = stage.BestScore
			}
			bestCombo := liveMaxInt32(stage.BestCombo, effectiveMaxCombo)
			fullCombo := stage.FullCombo || thisLamp == protocol.ClearLamps_FullCombo || thisLamp == protocol.ClearLamps_AllPerfect
			allPerfect := stage.AllPerfect || thisLamp == protocol.ClearLamps_AllPerfect
			firstCleared := stage.FirstClearedAt
			if firstCleared == nil && effectiveCleared {
				t := now
				firstCleared = &t
			}
			noteRateBest := math.Max(stage.BestNotationRate, bestLiveRate)
			if err := tx.Exec(`
				INSERT INTO live_stage_states (
					user_id, live_master_id, difficulty, clear_count, best_score, best_rank, best_combo, full_combo,
					all_perfect, first_cleared_at, last_played_at, updated_at, revision, protocol_object_id, play_count,
					best_achievement_rate, best_notation_rate, best_live_rate, rate_grade, clear_lamp, status
				) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, 2)
				ON CONFLICT (user_id, live_master_id, difficulty) DO UPDATE SET
					clear_count = EXCLUDED.clear_count, best_score = EXCLUDED.best_score,
					best_combo = EXCLUDED.best_combo, full_combo = EXCLUDED.full_combo, all_perfect = EXCLUDED.all_perfect,
					first_cleared_at = COALESCE(live_stage_states.first_cleared_at, EXCLUDED.first_cleared_at),
					last_played_at = EXCLUDED.last_played_at, updated_at = EXCLUDED.updated_at,
					revision = live_stage_states.revision + 1, play_count = EXCLUDED.play_count,
					best_achievement_rate = EXCLUDED.best_achievement_rate, best_notation_rate = EXCLUDED.best_notation_rate,
					best_live_rate = EXCLUDED.best_live_rate, rate_grade = EXCLUDED.rate_grade, clear_lamp = EXCLUDED.clear_lamp
			`, accountID, liveMasterID, difficultyInt, clearCount, bestScore, bestCombo, fullCombo, allPerfect,
				firstCleared, now, now, protocolObjectID, playCount, bestAchievement, noteRateBest, bestLiveRate,
				int32(bestRateGrade), int32(bestLamp)).Error; err != nil {
				return err
			}
			addUpdate("live", protocol.IDataObjectUnion{Value: &protocol.Live{
				Id: protocolObjectID, LiveMasterId: liveMasterID, TimesCompleted: int32(playCount),
				AchievementRate: float32(bestAchievement), NotationRate: float32(noteRateBest),
				ClearLamp: bestLamp, Status: protocol.LiveReleaseStatus_None, RateGrade: bestRateGrade,
			}})
		} else if !isAudition && !isMultiRoom && stage.ProtocolObjectID > 0 && recordsPerformance {
			_ = tx.Exec(`UPDATE live_stage_states SET play_count = play_count + 1, last_played_at = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND live_master_id = ? AND difficulty = ?`, now, now, accountID, liveMasterID, difficultyInt).Error
		}

		var anotherBeforeLamp protocol.ClearLamps
		if input.AnotherMasterID != nil {
			var anState struct {
				ProtocolObjectID int64   `gorm:"column:protocol_object_id"`
				ClearLamp        int32   `gorm:"column:clear_lamp"`
				RateGrade        int32   `gorm:"column:rate_grade"`
				AchievementRate  float64 `gorm:"column:achievement_rate"`
			}
			_ = tx.Raw(`SELECT protocol_object_id, clear_lamp, rate_grade, achievement_rate::float8 AS achievement_rate FROM another_notation_states WHERE user_id = ? AND another_notation_master_id = ?`, accountID, *input.AnotherMasterID).Scan(&anState).Error
			anotherBeforeLamp = protocol.ClearLamps(anState.ClearLamp)
			currentLamp := protocol.ClearLamps_None
			if !isAutoPlay {
				currentLamp = calculateClearLamp(effectiveCleared, effectiveMaxCombo, int32(achievement.NoteCount), achievement)
			}
			mergedLamp := strongerClearLamp(anotherBeforeLamp, currentLamp)
			mergedRate := math.Max(anState.AchievementRate, achievement.ThisTime)
			mergedGrade := int32(calculateRateGrade(mergedRate))
			if anState.RateGrade > mergedGrade {
				mergedGrade = anState.RateGrade
			}
			anProtoID := anState.ProtocolObjectID
			if anProtoID <= 0 {
				anProtoID = *input.AnotherMasterID
			}
			if err := tx.Exec(`
				INSERT INTO another_notation_states (user_id, another_notation_master_id, protocol_object_id, clear_lamp, rate_grade, achievement_rate, updated_at, revision)
				VALUES (?, ?, ?, ?, ?, ?, ?, 1)
				ON CONFLICT (user_id, another_notation_master_id) DO UPDATE SET
					clear_lamp = EXCLUDED.clear_lamp, rate_grade = EXCLUDED.rate_grade,
					achievement_rate = EXCLUDED.achievement_rate, updated_at = EXCLUDED.updated_at,
					revision = another_notation_states.revision + 1
			`, accountID, *input.AnotherMasterID, anProtoID, int32(mergedLamp), mergedGrade, mergedRate, now).Error; err != nil {
				return err
			}
			beforeLamp = anotherBeforeLamp
			bestLamp = currentLamp
			thisLamp = currentLamp
			result = neutralFinishLiveResult()
			result.ClearLamp = currentLamp
			result.BeforeClearLamp = anotherBeforeLamp
			result.RateGrade = calculateRateGrade(achievement.ThisTime)
			result.AchievementRateAverage = achievement.ThisTime
			if !isAutoPlay {
				result.RateResult = &protocol.RateResult{
					AchievementRateResult: &protocol.RateUpdateResult{BestEver: anState.AchievementRate, ThisTime: achievement.ThisTime},
					LiveRateResult:        &protocol.RateUpdateResult{},
				}
			}
			addUpdate(fmt.Sprintf("another:%d", *input.AnotherMasterID), protocol.IDataObjectUnion{Value: &protocol.AnotherNotation{
				Id: anProtoID, AnotherNotationMasterId: *input.AnotherMasterID,
				ClearLamp: mergedLamp, RateGrade: protocol.AchievementRateGrades(mergedGrade),
				AchievementRatePercentRecord: normalizeDecimalString(strconv.FormatFloat(mergedRate, 'f', -1, 64)),
			}})
		}

		// Music state progression (possession, Stella release, Olivier status).
		if !isMultiRoom && musicMasterID > 0 && recordsPerformance {
			var musicProtoID int64
			var musicUnlocked, stellaReleased bool
			var olivierStatus int32
			var vocalVersion int32 = 1
			_ = tx.Raw(`SELECT protocol_object_id, unlocked, stella_released, olivier_release_status, vocal_version FROM music_states WHERE user_id = ? AND music_master_id = ?`, accountID, musicMasterID).Row().Scan(&musicProtoID, &musicUnlocked, &stellaReleased, &olivierStatus, &vocalVersion)
			grantsPossession := sess.Mode != csLiveModeMultiLive
			newOlivier := olivierStatus
			if difficulty == protocol.MusicDifficulties_Stella && effectiveCleared && bestAchievement >= 100 && olivierStatus == 0 {
				newOlivier = int32(protocol.OlivierReleaseStatuses_Challengeable)
			}
			if difficulty == protocol.MusicDifficulties_Olivier && effectiveCleared && olivierStatus == int32(protocol.OlivierReleaseStatuses_Challengeable) {
				newOlivier = int32(protocol.OlivierReleaseStatuses_Purchasable)
			}
			newStella := stellaReleased || difficulty == protocol.MusicDifficulties_Stella
			if musicProtoID <= 0 {
				musicProtoID = s.allocateProtocolID(tx)
			}
			unlocked := musicUnlocked || grantsPossession
			if err := tx.Exec(`
				INSERT INTO music_states (user_id, music_master_id, protocol_object_id, unlocked, play_count, last_played_at, stella_released, olivier_release_status, vocal_version, updated_at, revision)
				VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, 1)
				ON CONFLICT (user_id, music_master_id) DO UPDATE SET
					play_count = music_states.play_count + 1, last_played_at = EXCLUDED.last_played_at,
					unlocked = music_states.unlocked OR EXCLUDED.unlocked,
					stella_released = music_states.stella_released OR EXCLUDED.stella_released,
					olivier_release_status = GREATEST(music_states.olivier_release_status, EXCLUDED.olivier_release_status),
					updated_at = EXCLUDED.updated_at, revision = music_states.revision + 1
			`, accountID, musicMasterID, musicProtoID, unlocked, now, newStella, newOlivier, vocalVersion, now).Error; err != nil {
				return err
			}
			if !musicUnlocked || newOlivier != olivierStatus || newStella != stellaReleased {
				addUpdate(fmt.Sprintf("music:%d", musicMasterID), protocol.IDataObjectUnion{Value: &protocol.Music{
					Id: musicProtoID, MusicMasterId: musicMasterID, StellaReleased: newStella,
					VocalVersion: vocalVersion, OlivierReleaseStatus: protocol.OlivierReleaseStatuses(newOlivier),
					IsPossession: unlocked,
				}})
			}
		}

		// Olivier SP Rate (song stars).
		var spRateResult *protocol.SpRateUpdateResult
		isOlivier := difficulty == protocol.MusicDifficulties_Olivier && (music == nil || !music.IsLongVersion)
		if recordsPerformance && isOlivier && (sess.Mode == csLiveModeNormal || isLesson) {
			var nonPerfectStar int32
			if len(input.BaseScoreBlocks) > 0 {
				for _, b := range input.BaseScoreBlocks {
					if b != nil && b.TimingType != protocol.TimingTypes_None && b.TimingType != protocol.TimingTypes_PERFECT_STAR {
						nonPerfectStar++
					}
				}
			} else if achievement.NoteCount > 0 {
				nonPerfectStar = int32(achievement.NoteCount) - effectiveMaxCombo
				if nonPerfectStar < 0 {
					nonPerfectStar = 0
				}
			}
			type spRow struct {
				LiveMasterID     int64 `gorm:"column:live_master_id"`
				ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
				Point            int32 `gorm:"column:point"`
				AchievementStar  int32 `gorm:"column:achievement_star"`
				AccuracyStar     int32 `gorm:"column:accuracy_star"`
				LampStar         int32 `gorm:"column:lamp_star"`
			}
			var rates []spRow
			_ = tx.Raw(`SELECT live_master_id, protocol_object_id, point, achievement_star, accuracy_star, lamp_star FROM sp_rate_states WHERE user_id = ?`, accountID).Scan(&rates).Error
			var previous *spRow
			var totalSpBefore int32
			for i := range rates {
				totalSpBefore += rates[i].Point
				if rates[i].LiveMasterID == liveMasterID {
					previous = &rates[i]
				}
			}
			var prevPoint int32
			if previous != nil {
				prevPoint = previous.Point
			}
			if !effectiveCleared || live == nil || live.Level < 101 || live.Level > 110 {
				spRateResult = &protocol.SpRateUpdateResult{
					BestEver: prevPoint, ThisTime: 0, BestEverTotal: totalSpBefore, ThisTimeTotal: totalSpBefore,
				}
			} else {
				curAchStar := olivierAchievementStar(live.Level, achievement.ThisTime)
				curAccStar := olivierAccuracyStar(nonPerfectStar)
				curLampStar := olivierLampStar(thisLamp)
				var prevAch, prevAcc, prevLamp int32
				if previous != nil {
					prevAch, prevAcc, prevLamp = previous.AchievementStar, previous.AccuracyStar, previous.LampStar
					if prevAch == 0 && prevAcc == 0 && prevLamp == 0 && prevPoint > 0 {
						prevAch = olivierAchievementStar(live.Level, previousAchievementRate)
						prevLamp = olivierLampStar(beforeLamp)
						legacy := prevPoint - prevAch - prevLamp
						if legacy >= 0 && legacy <= 5 {
							prevAcc = legacy
						}
					} else {
						maxPrevAch := olivierAchievementStar(live.Level, previousAchievementRate)
						if prevAch > maxPrevAch {
							prevAch = maxPrevAch
						}
					}
				}
				savedAch := liveMaxInt32(prevAch, curAchStar)
				savedAcc := liveMaxInt32(prevAcc, curAccStar)
				savedLamp := liveMaxInt32(prevLamp, curLampStar)
				bestPoint := savedAch + savedAcc + savedLamp
				if mx := olivierMaxPoint(live.Level); bestPoint > mx {
					bestPoint = mx
				}
				totalSpAfter := totalSpBefore - prevPoint + bestPoint
				spRateResult = &protocol.SpRateUpdateResult{
					BestEver: prevPoint, ThisTime: bestPoint, BestEverTotal: totalSpBefore, ThisTimeTotal: totalSpAfter,
				}
				if previous == nil || bestPoint > prevPoint || prevAch != savedAch || prevAcc != savedAcc || prevLamp != savedLamp {
					spProtoID := int64(0)
					if previous != nil {
						spProtoID = previous.ProtocolObjectID
					}
					if spProtoID <= 0 {
						spProtoID = s.allocateProtocolID(tx)
					}
					if err := tx.Exec(`
						INSERT INTO sp_rate_states (user_id, live_master_id, protocol_object_id, point, achievement_star, accuracy_star, lamp_star, updated_at, revision)
						VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1)
						ON CONFLICT (user_id, live_master_id) DO UPDATE SET
							point = EXCLUDED.point, achievement_star = EXCLUDED.achievement_star,
							accuracy_star = EXCLUDED.accuracy_star, lamp_star = EXCLUDED.lamp_star,
							updated_at = EXCLUDED.updated_at, revision = sp_rate_states.revision + 1
					`, accountID, liveMasterID, spProtoID, bestPoint, savedAch, savedAcc, savedLamp, now).Error; err != nil {
						return err
					}
					addUpdate(fmt.Sprintf("sp:%d", liveMasterID), protocol.IDataObjectUnion{Value: &protocol.SpRate{Id: spProtoID, LiveMasterId: liveMasterID, Point: bestPoint}})
				}
				var storedSpCount int64
				_ = tx.Raw(`SELECT total_sp_count FROM user_profiles WHERE user_id = ?`, accountID).Row().Scan(&storedSpCount)
				if storedSpCount != int64(totalSpAfter) {
					profileChanged = true
					if err := tx.Exec(`UPDATE user_profiles SET total_sp_count = ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`, totalSpAfter, now, accountID).Error; err != nil {
						return err
					}
				}
			}
		}

		if recordsPerformance && effectiveCleared && difficulty == protocol.MusicDifficulties_Olivier && live != nil {
			var sumRow struct {
				ProtocolObjectID     int64 `gorm:"column:protocol_object_id"`
				OlivierReleasedCount int32 `gorm:"column:olivier_released_count"`
				OlivierClearedLevel  int32 `gorm:"column:olivier_cleared_level"`
			}
			_ = tx.Raw(`SELECT protocol_object_id, olivier_released_count, olivier_cleared_level FROM live_achievement_summaries WHERE user_id = ?`, accountID).Scan(&sumRow).Error
			releasedCount := sumRow.OlivierReleasedCount
			_ = tx.Raw(`SELECT COUNT(*) FROM music_states WHERE user_id = ? AND olivier_release_status >= ?`, accountID, int32(protocol.OlivierReleaseStatuses_Purchasable)).Row().Scan(&releasedCount)
			clearedLevel := sumRow.OlivierClearedLevel
			if clearedLevel > 0 && clearedLevel < 100 {
				clearedLevel += 100
			}
			if live.Level > clearedLevel {
				clearedLevel = live.Level
			}
			sumProtoID := sumRow.ProtocolObjectID
			if sumProtoID <= 0 {
				sumProtoID = s.allocateProtocolID(tx)
			}
			if err := tx.Exec(`
				INSERT INTO live_achievement_summaries (user_id, protocol_object_id, olivier_released_count, olivier_cleared_level, updated_at, revision)
				VALUES (?, ?, ?, ?, ?, 1)
				ON CONFLICT (user_id) DO UPDATE SET olivier_released_count = EXCLUDED.olivier_released_count,
					olivier_cleared_level = EXCLUDED.olivier_cleared_level, updated_at = EXCLUDED.updated_at,
					revision = live_achievement_summaries.revision + 1
			`, accountID, sumProtoID, releasedCount, clearedLevel, now).Error; err != nil {
				return err
			}
			addUpdate("liveAchievementSummary", protocol.IDataObjectUnion{Value: &protocol.LiveAchievement{
				Id: sumProtoID, OlivierReleasedCount: releasedCount, OlivierClearedLevel: clearedLevel,
			}})
		}

		// Player rank EXP progression.
		var rankPointAcquired int32
		if isAudition {
			rankPointAcquired = 0
		} else if isLesson {
			rankPointAcquired = lessonRankPointReward
		} else {
			rankPointAcquired = staminaCost
		}
		var progress rankProgression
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
			if err := tx.Exec(`UPDATE user_profiles SET player_rate = ?, max_player_rate = ?, player_rate_exact = ?, max_player_rate_exact = ?, player_rank = ?, current_rank_point = ?, player_experience = player_experience + ?, updated_at = ?, revision = revision + 1 WHERE user_id = ?`,
				profileRow.PlayerRate, profileRow.MaxPlayerRate, profileRow.PlayerRateExact, profileRow.MaxPlayerRateExact,
				profileRow.PlayerRank, profileRow.CurrentRankPoint, int64(rankPointAcquired), now, accountID).Error; err != nil {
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

		// Character EXP rewards (party members gain EXP from Live runs).
		if recordsPerformance && !isMultiRoom {
			charExpUpdates, err := s.grantPartyCharacterExperience(tx, accountID, sess.PartyID, isLesson, effectiveCleared, staminaCost, effectiveScore, now, md)
			if err != nil {
				return err
			}
			for _, u := range charExpUpdates {
				if ch, ok := u.Value.(*protocol.Character); ok {
					addUpdate(fmt.Sprintf("char:%d", ch.Id), u)
				}
			}
		}

		// LiveAchievement rewards and LiveDrop frames + fixed coin drops.
		liveDropThings := make([]*protocol.LiveDropThing, 0)
		grantsLiveDrops := !isAudition && !isGhost && !isMultiRoom && sess.Mode != csLiveModeTrialParty && sess.Mode != csLiveModeTripleCast
		recordsRewardAchievement := recordsPerformance && effectiveCleared && input.AnotherMasterID == nil
		grants := make([]liveRewardGrant, 0, 8)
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
					sort.Slice(candidates, func(i, j int) bool { return candidates[i].threshold < candidates[j].threshold })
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
					sort.Slice(frames, func(i, j int) bool { return frames[i].Order < frames[j].Order })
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
						liveDropThings = append(liveDropThings, &protocol.LiveDropThing{
							ReceivedThing: &protocol.ReceivedThing{Type: row.ThingType, Id: ptrInt64(row.ThingId), Quantity: qty, SentInbox: false},
							Order:         orderID, LiveDropType: dt, IsFixedDrop: false,
						})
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
				liveDropThings = append(liveDropThings, &protocol.LiveDropThing{
					ReceivedThing: &protocol.ReceivedThing{Type: protocol.ThingTypes_Coin, Id: ptrInt64(0), Quantity: coinQty, SentInbox: false},
					Order:         0, LiveDropType: protocol.LiveDropTypes_Normal, IsFixedDrop: false,
				})
			}
		}
		grantUpdates, grantProfileChanged, err := s.grantLiveRewards(tx, accountID, grants, md, now)
		if err != nil {
			return err
		}
		profileChanged = profileChanged || grantProfileChanged
		for i, u := range grantUpdates {
			addUpdate(fmt.Sprintf("grant:%d", i), u)
		}
		for i, u := range s.updateLiveDropLimits(tx, accountID, sess, md, now) {
			addUpdate(fmt.Sprintf("dropLimit:%d", i), u)
		}

		// Aggregate profile and rating updates.
		var totalAfterVal float64
		_ = tx.Raw(`SELECT COALESCE(SUM(best_notation_rate), 0) FROM (SELECT best_notation_rate FROM live_stage_states WHERE user_id = ? AND best_notation_rate > 0 ORDER BY best_notation_rate DESC LIMIT ?) t`, accountID, playerRateBestCount).Row().Scan(&totalAfterVal)
		totalAfter := math.Round(totalAfterVal*100) / 100
		var achievementRateAverage float64
		_ = tx.Raw(`SELECT COALESCE(AVG(best_achievement_rate), 0) FROM live_stage_states WHERE user_id = ? AND best_achievement_rate > 0`, accountID).Row().Scan(&achievementRateAverage)

		if profileChanged || totalAfter != totalBefore {
			var wallets []model.AssetWallet
			_ = tx.Where("user_id = ?", accountID).Find(&wallets).Error
			addUpdate("user", protocol.IDataObjectUnion{Value: ToProtocolUser(&profileRow, wallets)})
			addUpdate("userProfile", protocol.IDataObjectUnion{Value: toProtocolUserProfile(&profileRow)})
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
				result.RateResult = &protocol.RateResult{
					AchievementRateResult: &protocol.RateUpdateResult{BestEver: previousAchievementRate, ThisTime: achievement.ThisTime},
					LiveRateResult:        &protocol.RateUpdateResult{BestEver: previousLiveRate, ThisTime: liveRate},
					TotalRateBefore:       totalBefore,
					TotalRateAfter:        totalAfter,
				}
			}
			if !isAudition && !isGhost && !isMultiRoom && !isMusicCourse {
				result.PlayerRankPointResult = &protocol.PlayerRankPointResult{
					RankBefore:        progress.RankBefore,
					RankAfter:         progress.RankAfter,
					RankPointBefore:   int32(progress.RankPointBefore),
					RankPointAfter:    int32(progress.RankPointAfter),
					RankPointAcquired: int32(progress.RankPointAcquired),
					StaminaBefore:     staminaBeforeRankReward,
				}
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
		if result.LeagueResult == nil {
			result.LeagueResult = &protocol.LeagueResult{}
		}
		if result.AccessoryAutoSellConvertThings == nil {
			result.AccessoryAutoSellConvertThings = []*protocol.AccessoryAutoSellConvertThing{}
		}

		responseBlob := marshalStoredFinishResponse(result, updates, nil)
		resultJSON, _ := json.Marshal(map[string]any{
			"noteCount": achievement.NoteCount, "isCleared": effectiveCleared, "starActCount": input.StarActCount,
			"thisLamp": int32(thisLamp), "bestLamp": int32(bestLamp), "isPersonalBest": effectiveScore > stage.BestScore,
		})
		baseScore := input.Score
		if input.HasBlocks || input.SenseScore > 0 || input.StarActScore > 0 {
			baseScore = effectiveScore - input.SenseScore - input.StarActScore
		}
		var resultID int64
		if err := tx.Raw(`
			INSERT INTO live_results (
				session_id, user_id, star_act_score, accepted_at, clear_lamp, request_hash, request_blob, response_blob,
				score, max_combo, is_cleared, clear_type, before_clear_lamp, rate_grade, achievement_rate, live_rate,
				total_rate_before, total_rate_after, is_high_score, base_score, sense_score, additional_score, result_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id
		`, sessionOrSynthetic(sess.ID), accountID, input.StarActScore, now, int32(bestLamp), reqHash[:], requestBytes, responseBlob,
			effectiveScore, effectiveMaxCombo, effectiveCleared, int32(bestLamp), int32(beforeLamp), int32(result.RateGrade),
			achievement.ThisTime, liveRate, totalBefore, totalAfter, isHighScore, baseScore, input.SenseScore, input.AdditionalScore, string(resultJSON)).Row().Scan(&resultID); err != nil {
			return err
		}
		for _, g := range grants {
			if supportsLiveReward(md, g.Type, g.MasterID, g.Quantity) {
				_ = tx.Exec(`INSERT INTO live_result_rewards (live_result_id, resource_type, resource_master_id, quantity) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, resultID, int32(g.Type), g.MasterID, g.Quantity).Error
			}
		}
		if sess.ID != "" {
			if err := tx.Exec(`UPDATE live_sessions SET state = ?, completed_at = ?, result_hash = ?, response_blob = ?, stamina_cost = ?, stamina_settled = true, updated_at = ?, revision = revision + 1 WHERE user_id = ? AND id = ?`,
				liveSessionStateCompleted, now, reqHash[:], responseBlob, staminaCost, now, accountID, sess.ID).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func sessionOrSynthetic(id string) string {
	if id != "" {
		return id
	}
	return newOpaqueID("local_")
}

func neutralFinishLiveResult() *protocol.FinishLiveResult {
	return &protocol.FinishLiveResult{
		LeagueRewards:                  []*protocol.ReceivedThing{},
		AuditionRewards:                []*protocol.ReceivedThing{},
		StoryEventRewards:              []*protocol.ReceivedThing{},
		LiveDropThings:                 []*protocol.LiveDropThing{},
		AccessoryAutoSellConvertThings: []*protocol.AccessoryAutoSellConvertThing{},
	}
}

func findLiveSettingMaster(md *protocol.MasterDatabase, settingID int64, live *protocol.LiveMaster, mode int32) *protocol.LiveSettingMaster {
	if md == nil || md.LiveSettingMaster == nil {
		return nil
	}
	if settingID > 0 {
		if row, ok := md.LiveSettingMaster.Find(settingID); ok {
			return &row
		}
	}
	preferredType := protocol.LiveTypes_Normal
	switch mode {
	case csLiveModeMultiLive:
		preferredType = protocol.LiveTypes_Multi
	case csLiveModeLesson:
		preferredType = protocol.LiveTypes_Lesson
	case csLiveModeAudition:
		preferredType = protocol.LiveTypes_Audition
	case csLiveModeLeague:
		preferredType = protocol.LiveTypes_League
	case csLiveModeConcert:
		preferredType = protocol.LiveTypes_Concert
	case csLiveModeBonus:
		preferredType = protocol.LiveTypes_BonusLive
	case csLiveModeMusicCourse:
		preferredType = protocol.LiveTypes_CourseMode
	case csLiveModeTripleCast:
		preferredType = protocol.LiveTypes_TripleCast
	case csLiveModeGhost:
		preferredType = protocol.LiveTypes_GhostLive
	case csLiveModeTrialParty:
		preferredType = protocol.LiveTypes_Trial
	}
	for _, row := range md.LiveSettingMaster.All() {
		if row.LiveType == preferredType {
			r := row
			return &r
		}
	}
	return nil
}

func isLiveDropFrameActive(frame *protocol.LiveDropFrameMaster, now time.Time) bool {
	if frame.StartDate != nil && !frame.StartDate.IsZero() && now.Before(*frame.StartDate) {
		return false
	}
	if frame.EndDate != nil && !frame.EndDate.IsZero() && !now.Before(*frame.EndDate) {
		return false
	}
	return true
}

func liveDropConditionMet(cond protocol.FrameLotConditionTypes, value *int32, consumedStamina bool, score int64, starActCount int32, achievementRate float64) bool {
	condVal := int64(0)
	if value != nil {
		condVal = int64(*value)
	}
	switch cond {
	case protocol.FrameLotConditionTypes_None:
		return true
	case protocol.FrameLotConditionTypes_ConsumeStamina:
		return consumedStamina
	case protocol.FrameLotConditionTypes_ScoreWithConsumeStamina:
		return consumedStamina && score >= condVal
	case protocol.FrameLotConditionTypes_StarActCountWithConsumeStamina:
		return consumedStamina && int64(starActCount) >= condVal
	case protocol.FrameLotConditionTypes_AchievementRateWithConsumeStamina:
		return consumedStamina && achievementRate >= float64(condVal)
	default:
		return false
	}
}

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

func (s *LiveService) grantPartyCharacterExperience(tx *gorm.DB, accountID int64, partyID *int64, isLesson, isCleared bool, staminaCost int32, score int64, now int64, md *protocol.MasterDatabase) ([]protocol.IDataObjectUnion, error) {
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
		out = append(out, protocol.IDataObjectUnion{Value: &protocol.Character{
			Id: protoID, CharacterMasterId: row.CharacterMasterID, Level: row.Level,
			CurrentExperience: int32(row.Experience), TalentStage: row.BloomLevel,
			AwakeningPhase: row.AwakeningLevel, SenseLevel: row.SenseLevel, CharacterBaseId: baseID,
			IsFavorite: row.Favorite,
		}})
	}
	return out, nil
}

func (s *LiveService) updateLiveDropLimits(tx *gorm.DB, accountID int64, sess liveSessionRow, md *protocol.MasterDatabase, now int64) []protocol.IDataObjectUnion {
	if sess.Mode != csLiveModeMultiLive || md == nil || md.MultiLiveScheduleMaster == nil {
		return nil
	}
	nowTime := time.UnixMilli(now)
	var schedID int64
	for _, sc := range md.MultiLiveScheduleMaster.All() {
		if !sc.StartDate.IsZero() && nowTime.Before(sc.StartDate) {
			continue
		}
		if !sc.EndDate.IsZero() && nowTime.After(sc.EndDate) {
			continue
		}
		schedID = sc.Id
		break
	}
	if schedID <= 0 {
		return nil
	}
	periodKey := fmt.Sprintf("schedule:%d", schedID)
	var existing struct {
		CurrentCount int32 `gorm:"column:current_count"`
		LimitCount   int32 `gorm:"column:limit_count"`
	}
	_ = tx.Raw(`SELECT current_count, limit_count FROM live_drop_limits WHERE user_id = ? AND drop_group_id = ? AND period_key = ?`, accountID, schedID, periodKey).Scan(&existing).Error
	limit := existing.LimitCount
	if limit <= 0 {
		limit = 20
	}
	if existing.CurrentCount >= limit {
		return nil
	}
	current := existing.CurrentCount + 1
	if err := tx.Exec(`
		INSERT INTO live_drop_limits (user_id, drop_group_id, period_key, current_count, limit_count, updated_at)
		VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT (user_id, drop_group_id, period_key) DO UPDATE SET
			current_count = live_drop_limits.current_count + 1, updated_at = EXCLUDED.updated_at
	`, accountID, schedID, periodKey, limit, now).Error; err != nil {
		return nil
	}
	return []protocol.IDataObjectUnion{{Value: &protocol.LiveDropLimit{
		MultiLiveScheduleMasterId: schedID, CurrentCount: current, CountLimit: limit,
	}}}
}

func (s *LiveService) retireLiveSessions(ctx context.Context, userID int64) (bool, error) {
	now := s.nowMs()
	accountID, err := s.resolveAccountID(ctx, s.c.DB, userID)
	if err != nil {
		return false, err
	}
	err = s.c.DB.WithContext(ctx).Exec(`
		UPDATE live_sessions SET state = ?, completed_at = COALESCE(completed_at, ?), retired_at = COALESCE(retired_at, ?), updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND state = ?
	`, liveSessionStateRetired, now, now, now, accountID, liveSessionStateStarted).Error
	if err != nil {
		return false, err
	}
	return true, nil
}

func ptrInt64(v int64) *int64 { return &v }
