package event

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Beginner Mission Reconciliation ///////////////////

type emBeginnerUpsertFunc func(ctx context.Context, db *gorm.DB, userID, masterID, value int64, setAtLeast, replaceValue bool) error

// ReconcileBeginnerMissions reconciles all active beginner mission metrics and
// aggregate missions using the canonical mission engine.
func (s *Service) ReconcileBeginnerMissions(ctx context.Context, db *gorm.DB, userID, nowMs int64) error {
	if s == nil || s.d == nil || s.d.MasterData == nil || s.d.MasterData.Current() == nil {
		return nil
	}
	md := s.d.MasterData.Current()
	upsert := func(
		ctx context.Context,
		db *gorm.DB,
		userID, masterID, value int64,
		setAtLeast, replaceValue bool,
	) error {
		return s.emUpsertMissionProgress(ctx, db, userID, masterID, value, setAtLeast, replaceValue, nowMs)
	}
	return s.emReconcileBeginnerMissions(ctx, db, userID, md, nowMs, upsert)
}

// emReconcileBeginnerMissions mirrors C# ReconcileBeginnerAsync(BeginnerMissionArea.All).
func (s *Service) emReconcileBeginnerMissions(ctx context.Context, db *gorm.DB, userID int64, md *protocol.MasterDatabase, nowMs int64, upsert emBeginnerUpsertFunc) error {
	masters := make(map[int64]bool, 42)
	if md.MissionMaster != nil {
		now := time.UnixMilli(nowMs)
		for _, m := range md.MissionMaster.All() {
			if m.MissionCategory == protocol.MissionCategories_Beginner && m.Id >= 1 && m.Id <= 42 && emMissionIsActive(m, now) {
				masters[m.Id] = true
			}
		}
	}
	if len(masters) == 0 {
		return nil
	}

	metrics := make(map[int64]int64)
	exact := map[int64]bool{8: true, 14: true, 15: true, 16: true, 20: true, 26: true, 4: true, 40: true}
	queryInt64 := func(dst *int64, query string, args ...any) error {
		return db.WithContext(ctx).Raw(query, args...).Scan(dst).Error
	}

	var prof struct {
		PlayerRank      int64    `gorm:"column:player_rank"`
		Nameplate       *int64   `gorm:"column:nameplate_master_id"`
		Trophy1         *int64   `gorm:"column:trophy_master_id"`
		Trophy2         *int64   `gorm:"column:trophy_master_id_2"`
		Trophy3         *int64   `gorm:"column:trophy_master_id_3"`
		Comment         string   `gorm:"column:comment"`
		PlayerRateExact *float64 `gorm:"column:player_rate_exact"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT player_rank, nameplate_master_id, trophy_master_id, trophy_master_id_2, trophy_master_id_3,
		        COALESCE(comment, '') AS comment, player_rate_exact
		 FROM user_profiles WHERE user_id = ?`,
		userID,
	).Scan(&prof).Error; err != nil {
		return err
	}
	for _, id := range []int64{7, 13, 19, 25, 31, 37} {
		metrics[id] = prof.PlayerRank
	}
	positive := func(p *int64) bool { return p != nil && *p > 0 }
	if positive(prof.Nameplate) || positive(prof.Trophy1) || positive(prof.Trophy2) || positive(prof.Trophy3) {
		metrics[27] = 1
	}
	if strings.TrimSpace(prof.Comment) != "" {
		metrics[28] = 1
	}
	if prof.PlayerRateExact != nil && *prof.PlayerRateExact > 0 {
		metrics[29] = int64(math.Floor(*prof.PlayerRateExact))
	}

	var charCount int64
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND level >= 10`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[8] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND (sense_level >= 2 OR secondary_sense_level >= 2)`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[14] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND awakening_level >= 1`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[33] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND talent_stage >= 1`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[34] = 1
	}

	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM poster_instances WHERE user_id = ? AND level >= 2`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[15] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM poster_instances WHERE user_id = ? AND released_episode > 0`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[16] = 1
	}

	var photoCount int64
	if err := queryInt64(&photoCount, `SELECT COUNT(*) FROM photos WHERE user_id = ?`, userID); err != nil {
		return err
	}
	metrics[10] = photoCount
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM photos WHERE user_id = ? AND level >= 2`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[26] = 1
	}

	assigned, err := s.readActivePhotoAssignments(ctx, db, userID)
	if err == nil && len(assigned) > 0 {
		pIDs := make([]int64, 0, len(assigned))
		for pid := range assigned {
			pIDs = append(pIDs, pid)
		}
		var owned int64
		if err := queryInt64(&owned, `SELECT COUNT(*) FROM photos WHERE user_id = ? AND id IN ?`, userID, pIDs); err != nil {
			return err
		}
		if owned > 0 {
			metrics[11] = 1
		}
	}

	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM favorite_stamps WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[21] = 1
	}
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM circle_members WHERE user_id = ? AND is_active = true`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[38] = 1
	}

	var auditionCount int64
	if err := queryInt64(&auditionCount, `SELECT COUNT(*) FROM audition_clear_states WHERE user_id = ? AND (phase > 0 OR skip_clear_phase > 0)`, userID); err != nil {
		return err
	}
	metrics[4] = auditionCount
	metrics[40] = auditionCount

	// Stories: main story completed episodes and distinct spot conversation episodes.
	var readIDs []int64
	if err := db.WithContext(ctx).Raw(`SELECT DISTINCT episode_master_id FROM story_episode_states WHERE user_id = ? AND status >= 2`, userID).Scan(&readIDs).Error; err != nil {
		return err
	}
	readSet := make(map[int64]bool, len(readIDs))
	for _, id := range readIDs {
		readSet[id] = true
	}
	if md.EpisodeMaster != nil && md.StoryMaster != nil {
		for _, eid := range readIDs {
			ep, ok := md.EpisodeMaster.Find(eid)
			if !ok {
				continue
			}
			st, ok := md.StoryMaster.Find(ep.StoryMasterId)
			if ok && st.Type == protocol.StoryTypes_Main {
				metrics[1]++
			}
		}
	}
	if md.SpotConversationMaster != nil {
		seenSpot := make(map[int64]bool)
		for _, sp := range md.SpotConversationMaster.All() {
			if sp.EpisodeMasterId > 0 && !seenSpot[sp.EpisodeMasterId] {
				seenSpot[sp.EpisodeMasterId] = true
				if readSet[sp.EpisodeMasterId] {
					metrics[23]++
				}
			}
		}
	}

	// Lives.
	var liveRows []struct {
		LiveMasterID int64 `gorm:"column:live_master_id"`
		Difficulty   int32 `gorm:"column:difficulty"`
		ClearCount   int64 `gorm:"column:clear_count"`
		FullCombo    bool  `gorm:"column:full_combo"`
		AllPerfect   bool  `gorm:"column:all_perfect"`
		ClearLamp    int32 `gorm:"column:clear_lamp"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT live_master_id, difficulty, COALESCE(clear_count, 0) AS clear_count,
		        COALESCE(full_combo, false) AS full_combo, COALESCE(all_perfect, false) AS all_perfect,
		        COALESCE(clear_lamp, 0) AS clear_lamp
		 FROM live_stage_states WHERE user_id = ?`,
		userID,
	).Scan(&liveRows).Error; err != nil {
		return err
	}
	musicIDs := make(map[int64]bool)
	for _, lr := range liveRows {
		metrics[3] += lr.ClearCount
		if lr.ClearCount > 0 && md.LiveMaster != nil {
			if lm, ok := md.LiveMaster.Find(lr.LiveMasterID); ok && lm.MusicMasterId > 0 {
				musicIDs[lm.MusicMasterId] = true
			}
		}
		if lr.Difficulty == int32(protocol.MusicDifficulties_Extra) && lr.ClearCount > 0 {
			metrics[35]++
		}
		if lr.FullCombo || lr.AllPerfect || lr.ClearLamp >= 2 {
			metrics[41] = 1
		}
	}
	metrics[20] = int64(len(musicIDs))

	var sess struct {
		Lessons int64 `gorm:"column:lessons"`
		Leagues int64 `gorm:"column:leagues"`
		Stamina int64 `gorm:"column:stamina"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT COUNT(*) FILTER (WHERE mode = 8 AND state = 2) AS lessons,
		        COUNT(*) FILTER (WHERE mode = 3 AND state = 2) AS leagues,
		        COALESCE(SUM(stamina_cost), 0) AS stamina
		 FROM live_sessions WHERE user_id = ? AND completed_at IS NOT NULL`,
		userID,
	).Scan(&sess).Error; err != nil {
		return err
	}
	metrics[2] = sess.Lessons
	metrics[32] = sess.Leagues
	metrics[5] = sess.Stamina
	metrics[39] = sess.Stamina
	if err := queryInt64(&charCount, `SELECT COUNT(*) FROM live_results WHERE user_id = ? AND star_act_score > 0`, userID); err != nil {
		return err
	}
	if charCount > 0 {
		metrics[22] = 1
	}

	var storedRows []emMissionRow
	if err := db.WithContext(ctx).Raw(
		`SELECT mission_master_id, progress FROM mission_progress
		 WHERE user_id = ? AND period_key = 'permanent' AND mission_master_id >= 1 AND mission_master_id <= 42`,
		userID,
	).Scan(&storedRows).Error; err != nil {
		return err
	}
	storedProg := make(map[int64]int64, len(storedRows))
	for _, r := range storedRows {
		storedProg[r.MissionMasterID] = r.Progress
	}
	for id := range masters {
		if id%6 != 0 {
			if _, ok := metrics[id]; !ok {
				metrics[id] = storedProg[id]
			}
		}
	}

	// C# iterates metrics.Values in Dictionary insertion order.
	// Order matches BeginnerMissionProgress.cs assignment sequence:
	// Profile (7,13,19,25,31,37,27,28,29), Characters (8,14,33,34), Posters (15,16),
	// Photos (10,26), Album (11), Stamps (21), Circle (38), Auditions (4,40),
	// Stories (1,23), Lives (3,20,35,41,2,32,39,5,22), then remaining TryAdd ids (9,17).
	metricOrder := []int64{
		7, 13, 19, 25, 31, 37, 27, 28, 29,
		8, 14, 33, 34,
		15, 16,
		10, 26,
		11, 21, 38,
		4, 40,
		1, 23,
		3, 20, 35, 41, 2, 32, 39, 5, 22,
		9, 17,
	}
	seenMetric := make(map[int64]bool, len(metricOrder))
	for _, id := range metricOrder {
		seenMetric[id] = true
	}
	extraMetricIDs := make([]int64, 0)
	for id := range metrics {
		if !seenMetric[id] {
			extraMetricIDs = append(extraMetricIDs, id)
		}
	}
	sort.Slice(extraMetricIDs, func(i, j int) bool { return extraMetricIDs[i] < extraMetricIDs[j] })
	metricIDs := append(metricOrder, extraMetricIDs...)
	for _, id := range metricIDs {
		if !masters[id] {
			continue
		}
		if err := upsert(ctx, db, userID, id, metrics[id], true, exact[id]); err != nil {
			return err
		}
	}

	// Aggregates: 6, 12, 18, 24, 30, 36, 42 computed from completed rows.
	// C# checks each mission's current stage goal and updates the completed set
	// after each aggregate update so 42 sees fresh 6/12/... states.
	completedSet := make(map[int64]bool)
	var completedRows []struct {
		MissionMasterID      int64  `gorm:"column:mission_master_id"`
		Progress             int64  `gorm:"column:progress"`
		Status               int32  `gorm:"column:status"`
		ClaimedAt            *int64 `gorm:"column:claimed_at"`
		CurrentStageMasterID int64  `gorm:"column:current_stage_master_id"`
	}
	if err := db.WithContext(ctx).Raw(
		`SELECT mission_master_id, progress, status, claimed_at, current_stage_master_id FROM mission_progress
		 WHERE user_id = ? AND period_key = 'permanent' AND mission_master_id >= 1 AND mission_master_id <= 42`,
		userID,
	).Scan(&completedRows).Error; err != nil {
		return err
	}
	for _, r := range completedRows {
		claimedOrCleared := r.ClaimedAt != nil
		if m, ok := s.findMissionMaster(r.MissionMasterID); ok {
			stages := emSortedStages(m)
			idx := emFindStageIndex(stages, r.CurrentStageMasterID)
			if idx >= 0 {
				claimedOrCleared = claimedOrCleared || (r.Status >= emStatusCleared && stages[idx].StageGoalValue > 0 && r.Progress >= stages[idx].StageGoalValue)
			}
		}
		if claimedOrCleared {
			completedSet[r.MissionMasterID] = true
		}
	}
	for _, id := range []int64{6, 12, 18, 24, 30, 36, 42} {
		if !masters[id] {
			continue
		}
		var count int64
		for cid := range completedSet {
			if id == 42 {
				if cid <= 41 {
					count++
				}
			} else if cid >= id-5 && cid < id {
				count++
			}
		}
		if err := upsert(ctx, db, userID, id, count, true, true); err != nil {
			return err
		}
		m, ok := s.findMissionMaster(id)
		if ok {
			stages := emSortedStages(m)
			cleared := count >= stages[0].StageGoalValue
			if !cleared {
				delete(completedSet, id)
			} else {
				completedSet[id] = true
			}
		}
	}
	return nil
}

/////////////////// Beginner Mission Unlock Filtering ///////////////////

// emUnlockedBeginnerMissionIDs mirrors C# GetUnlockedBeginnerMissionIdsAsync.
// Returns nil when no active gradual group is applicable (no unlock filter).
func (s *Service) emUnlockedBeginnerMissionIDs(ctx context.Context, db *gorm.DB, userID int64, md *protocol.MasterDatabase, now time.Time) (map[int64]bool, error) {
	if md == nil || md.GradualMissionGroupMaster == nil {
		return nil, nil
	}
	groups := md.GradualMissionGroupMaster.All()
	var active *protocol.GradualMissionGroupMaster
	for i := range groups {
		g := &groups[i]
		if g.Id <= 0 || !emMissionIsActive(protocol.MissionMaster{StartDate: g.StartDate, EndDate: g.EndDate}, now) {
			continue
		}
		if active == nil || g.StartDate.After(active.StartDate) || (g.StartDate.Equal(active.StartDate) && g.Id > active.Id) {
			active = g
		}
	}
	if active == nil {
		return nil, nil
	}
	var startAt *int64
	if err := db.WithContext(ctx).Raw(
		`SELECT start_at FROM gradual_mission_groups WHERE user_id = ? AND group_master_id = ?`,
		userID, active.Id,
	).Scan(&startAt).Error; err != nil {
		return nil, err
	}
	if startAt == nil || *startAt <= 0 {
		return map[int64]bool{}, nil
	}
	unlockDay := emUnlockedBeginnerDay(*startAt, now)
	out := make(map[int64]bool)
	for _, gm := range active.Missions {
		if gm == nil || gm.Days <= 0 {
			continue
		}
		for _, mid := range gm.MissionMasterIds {
			if mid <= 0 || out[mid] {
				continue
			}
			if gm.Days <= unlockDay {
				out[mid] = true
			}
		}
	}
	return out, nil
}

func emUnlockedBeginnerDay(startAt int64, now time.Time) int64 {
	startJST := time.UnixMilli(startAt).In(jstOffset)
	firstJST := time.Date(startJST.Year(), startJST.Month(), startJST.Day(), 5, 0, 0, 0, jstOffset)
	nowJST := now.In(jstOffset)
	if nowJST.Before(firstJST) {
		return 0
	}
	return int64(nowJST.Sub(firstJST).Hours()/24) + 1
}
