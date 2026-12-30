// Package live implements Lives vertical slices including start, finish, scoring, and rewards.

package live

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Achievement, Clear Lamp, and Live Rate ///////////////////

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
	return achievementCalculation{ThisTime: weighted * 100.0 / float64(total), IsAllPerfect: perfect+perfectStar == total, IsAllPerfectPlus: perfectStar == total, NoteCount: total}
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
	return achievementCalculation{ThisTime: rate, IsAllPerfect: isCleared && maxCombo >= noteCount, NoteCount: int(noteCount)}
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
	breakpoints := [][2]float64{{101, 6.05}, {100.95, 6}, {100.75, 4.5}, {100.5, 3}, {100.25, 2.25}, {100, 1.5}, {99, .75}, {98, 0}, {97.5, -1}}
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

/////////////////// Olivier Star Rating and Rank Progression ///////////////////

var olivierAchievementStarRows = []struct {
	threshold float64
	points    [10]int32
}{{100.90, [10]int32{59, 69, 79, 89, 99, 109, 118, 128, 138, 148}}, {100.85, [10]int32{58, 68, 78, 88, 98, 108, 116, 126, 136, 146}}, {100.80, [10]int32{57, 67, 77, 87, 97, 106, 114, 124, 134, 144}}, {100.75, [10]int32{56, 66, 76, 86, 96, 104, 112, 122, 132, 142}}, {100.70, [10]int32{55, 65, 75, 85, 94, 102, 110, 120, 130, 140}}, {100.60, [10]int32{54, 64, 74, 84, 92, 100, 108, 118, 128, 138}}, {100.50, [10]int32{53, 63, 73, 82, 90, 98, 106, 116, 126, 135}}, {100.40, [10]int32{52, 62, 72, 80, 88, 96, 104, 114, 124, 132}}, {100.30, [10]int32{51, 61, 70, 78, 86, 94, 102, 112, 121, 129}}, {100.20, [10]int32{50, 60, 68, 76, 84, 92, 100, 110, 118, 126}}, {100.10, [10]int32{49, 58, 66, 74, 82, 90, 98, 107, 115, 123}}, {100.00, [10]int32{48, 56, 64, 72, 80, 88, 96, 104, 112, 120}}}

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
	maxAch := int32(olivierLevel*10 + 50)
	if rate > 101 {
		rate = 101
	} else if rate < 0 {
		rate = 0
	}
	if rate >= 100.95 {
		return maxAch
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
	if point > maxAch {
		return maxAch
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
	result := rankProgression{RankBefore: rank, RankAfter: rank, RankPointBefore: rankPoint, RankPointAfter: rankPoint, RankPointAcquired: acquired}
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

/////////////////// Character Live Experience ///////////////////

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

func (s *Service) finishLivePhaseTwo(r *finishLiveRun) error {
	accountID := r.accountID
	achievement := r.achievement
	anotherBeforeLamp := r.anotherBeforeLamp
	beforeLamp := r.beforeLamp
	bestAchievement := r.bestAchievement
	bestLamp := r.bestLamp
	difficulty := r.difficulty
	effectiveCleared := r.effectiveCleared
	effectiveMaxCombo := r.effectiveMaxCombo
	isAutoPlay := r.isAutoPlay
	isLesson := r.isLesson
	isMultiRoom := r.isMultiRoom
	live := r.live
	liveMasterID := r.liveMasterID
	music := r.music
	musicMasterID := r.musicMasterID
	previousAchievementRate := r.previousAchievementRate
	profileChanged := r.profileChanged
	recordsPerformance := r.recordsPerformance
	result := r.result
	sess := r.sess
	spRateResult := r.spRateResult
	thisLamp := r.thisLamp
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
		r.anotherBeforeLamp = anotherBeforeLamp
		r.beforeLamp = beforeLamp
		r.bestAchievement = bestAchievement
		r.bestLamp = bestLamp
		r.difficulty = difficulty
		r.effectiveCleared = effectiveCleared
		r.effectiveMaxCombo = effectiveMaxCombo
		r.isAutoPlay = isAutoPlay
		r.isLesson = isLesson
		r.isMultiRoom = isMultiRoom
		r.live = live
		r.liveMasterID = liveMasterID
		r.music = music
		r.musicMasterID = musicMasterID
		r.previousAchievementRate = previousAchievementRate
		r.profileChanged = profileChanged
		r.recordsPerformance = recordsPerformance
		r.result = result
		r.sess = sess
		r.spRateResult = spRateResult
		r.thisLamp = thisLamp
		r.tx = tx
	}()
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
			result.RateResult = &protocol.RateResult{AchievementRateResult: &protocol.RateUpdateResult{BestEver: anState.AchievementRate, ThisTime: achievement.ThisTime}, LiveRateResult: &protocol.RateUpdateResult{}}
		}
		r.addUpdate(fmt.Sprintf("another:%d", *input.AnotherMasterID), protocol.IDataObjectUnion{Value: &protocol.AnotherNotation{Id: anProtoID, AnotherNotationMasterId: *input.AnotherMasterID, ClearLamp: mergedLamp, RateGrade: protocol.AchievementRateGrades(mergedGrade), AchievementRatePercentRecord: normalizeDecimalString(strconv.FormatFloat(mergedRate, 'f', -1, 64))}})
	}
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
			r.addUpdate(fmt.Sprintf("music:%d", musicMasterID), protocol.IDataObjectUnion{Value: &protocol.Music{Id: musicProtoID, MusicMasterId: musicMasterID, StellaReleased: newStella, VocalVersion: vocalVersion, OlivierReleaseStatus: protocol.OlivierReleaseStatuses(newOlivier), IsPossession: unlocked}})
		}
	}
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
			spRateResult = &protocol.SpRateUpdateResult{BestEver: prevPoint, ThisTime: 0, BestEverTotal: totalSpBefore, ThisTimeTotal: totalSpBefore}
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
			spRateResult = &protocol.SpRateUpdateResult{BestEver: prevPoint, ThisTime: bestPoint, BestEverTotal: totalSpBefore, ThisTimeTotal: totalSpAfter}
			if previous == nil || bestPoint > prevPoint || previous.AchievementStar != savedAch || previous.AccuracyStar != savedAcc || previous.LampStar != savedLamp {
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
				r.addUpdate(fmt.Sprintf("sp:%d", liveMasterID), protocol.IDataObjectUnion{Value: &protocol.SpRate{Id: spProtoID, LiveMasterId: liveMasterID, Point: bestPoint}})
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
		r.addUpdate("liveAchievementSummary", protocol.IDataObjectUnion{Value: &protocol.LiveAchievement{Id: sumProtoID, OlivierReleasedCount: releasedCount, OlivierClearedLevel: clearedLevel}})
	}
	return nil
}
