package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"gorm.io/gorm"
)

const (
	defaultPartyCount          = 12
	defaultPartySlotCount      = 5
	defaultAlbumPresetCount    = 5
	defaultInitialCoin         = int64(300000)
	defaultInitialFreeJewel    = int64(3000)
	newUserInitialStamina      = int32(200)
	defaultPlayerRankLimit     = int32(50)
	defaultIntroduction        = "よろしくお願いします。"
	defaultPartyNameFormat     = "グループ%d"
	defaultAlbumPresetNameFmt  = "アルバム%d"
	defaultInvitationCodeChars = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var defaultInitialMissionMasterIDs = []int64{
	7, 13, 19, 25, 31, 37, 120, 220, 320, 420, 1000, 1100, 1200, 1900, 4500,
}

var defaultInitialMissionProgress = map[int64]int64{
	7: 1, 13: 1, 19: 1, 25: 1, 31: 1, 37: 1,
	120: 6, 220: 5, 320: 5, 420: 5,
	1000: 1, 1100: 1, 1200: 21, 1900: 1, 4500: 0,
}

type newUserInitializationPlan struct {
	masterLoaded               bool
	characters                 []initialCharacterPlan
	costumes                   []int64
	musicMasterIDs             []int64
	home                       initialHomeDisplayPlan
	homeBGMMasterID            int64
	homeSkinMasterID           int64
	nameBaseColorMasterID      int64
	iconFrameMasterID          int64
	missions                   []initialMissionPlan
	characterMissions          []initialCharacterMissionPlan
	missionPassMasterID        int64
	gradualMissionGroupID      int64
	timeLimitedControlMasterID int64
	timeLimitedControlExpires  int64
}

type initialCharacterPlan struct {
	characterMasterID  int64
	characterBaseID    int64
	costumeMasterID    int64
	supportsSenseTasks bool
}

type initialHomeDisplayPlan struct {
	homeCharacterBaseMasterID       int64
	homeCostumeMasterID             int64
	memberCharacterBaseMasterID     int64
	memberCostumeMasterID           int64
	storyCharacterBaseMasterID      int64
	storyCostumeMasterID            int64
	shopCharacterBaseMasterID       int64
	shopCostumeMasterID             int64
	loginBonusCharacterBaseMasterID int64
	loginBonusCostumeMasterID       int64
	illustCharacterMasterID         int64
}

type initialMissionPlan struct {
	missionMasterID      int64
	currentStageMasterID int64
	target               int64
	progress             int64
}

type initialCharacterMissionPlan struct {
	characterMissionMasterID int64
	stageMasterID            int64
	exclusionNoSense         bool
	initialProgress          int64
}

// EnsureInitialized fills the default rows required by a complete /api/data/user
// snapshot. It is safe to call repeatedly and never replaces existing progress.
func (s *UserDataService) EnsureInitialized(ctx context.Context, accountID int64) error {
	if accountID <= 0 {
		return fmt.Errorf("invalid account id %d", accountID)
	}
	if s == nil || s.c == nil || s.c.DB == nil {
		return fmt.Errorf("user data service is not initialized")
	}

	var account struct {
		ID           int64  `gorm:"column:id"`
		PublicUserID int64  `gorm:"column:public_user_id"`
		AccountUUID  string `gorm:"column:account_uuid"`
	}
	if err := s.c.DB.WithContext(ctx).Raw(
		`SELECT id, public_user_id, account_uuid::text AS account_uuid FROM auth_accounts WHERE id = ?`,
		accountID,
	).Scan(&account).Error; err != nil {
		return err
	}
	if account.ID == 0 {
		return gorm.ErrRecordNotFound
	}

	now := time.Now().UTC()
	if s.c.Clock != nil {
		now = s.c.Clock.NowUTC()
	}
	var masterDB *protocol.MasterDatabase
	if s.c.MasterData != nil {
		masterDB = s.c.MasterData.Current()
	}
	plan := buildNewUserInitializationPlan(masterDB, now)

	return s.c.WithTx(ctx, func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Exec(`SELECT pg_advisory_xact_lock(?)`, accountID).Error; err != nil {
			return fmt.Errorf("lock new-user initialization: %w", err)
		}

		var characterCount, musicCount int64
		if err := tx.WithContext(ctx).Table("character_instances").
			Where("user_id = ?", accountID).Count(&characterCount).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Table("music_states").
			Where("user_id = ?", accountID).Count(&musicCount).Error; err != nil {
			return err
		}
		isFreshAccount := characterCount == 0 && musicCount == 0
		nowMs := now.UnixMilli()

		if err := ensureInitialCharacters(ctx, tx, accountID, nowMs, plan); err != nil {
			return err
		}
		if err := ensureInitialMusicStates(ctx, tx, accountID, nowMs, plan); err != nil {
			return err
		}
		if err := ensureInitialParties(ctx, tx, accountID, nowMs); err != nil {
			return err
		}
		if err := ensureInitialCoreState(ctx, tx, accountID, account.PublicUserID, account.AccountUUID, nowMs, isFreshAccount, plan); err != nil {
			return err
		}
		if err := ensureInitialAlbumPresets(ctx, tx, accountID, nowMs); err != nil {
			return err
		}
		if err := ensureInitialCharacterLessons(ctx, tx, accountID, nowMs); err != nil {
			return err
		}
		if err := ensureInitialMissionState(ctx, tx, accountID, nowMs, plan); err != nil {
			return err
		}
		return nil
	})
}

func buildNewUserInitializationPlan(md *protocol.MasterDatabase, now time.Time) newUserInitializationPlan {
	plan := newUserInitializationPlan{masterLoaded: md != nil}
	if md == nil {
		return plan
	}

	characterBases := map[int64]protocol.CharacterBaseMaster{}
	if md.CharacterBaseMaster != nil {
		for _, row := range md.CharacterBaseMaster.All() {
			if row.Id > 0 {
				characterBases[row.Id] = row
			}
		}
	}

	allCharacters := []protocol.CharacterMaster{}
	if md.CharacterMaster != nil {
		for _, row := range md.CharacterMaster.All() {
			if row.Id > 0 && row.CharacterBaseMasterId > 0 {
				allCharacters = append(allCharacters, row)
			}
		}
	}

	toInitialCharacter := func(row protocol.CharacterMaster) (initialCharacterPlan, bool) {
		base, ok := characterBases[row.CharacterBaseMasterId]
		if !ok || base.DefaultCostumeMasterId <= 0 {
			return initialCharacterPlan{}, false
		}
		return initialCharacterPlan{
			characterMasterID:  row.Id,
			characterBaseID:    base.Id,
			costumeMasterID:    base.DefaultCostumeMasterId,
			supportsSenseTasks: base.Id != 401,
		}, true
	}

	defaultCharacters := make([]initialCharacterPlan, 0)
	seenBases := map[int64]bool{}
	for _, row := range allCharacters {
		if !isInitialPossession(row.UnlockText) || seenBases[row.CharacterBaseMasterId] {
			continue
		}
		character, ok := toInitialCharacter(row)
		if !ok {
			continue
		}
		seenBases[row.CharacterBaseMasterId] = true
		defaultCharacters = append(defaultCharacters, character)
	}
	sort.Slice(defaultCharacters, func(i, j int) bool {
		return defaultCharacters[i].characterBaseID < defaultCharacters[j].characterBaseID
	})
	plan.characters = defaultCharacters

	costumeSet := map[int64]bool{}
	for _, character := range plan.characters {
		costumeSet[character.costumeMasterID] = true
	}
	for _, row := range allCharacters {
		if !isInitialPossession(row.UnlockText) {
			continue
		}
		if base, ok := characterBases[row.CharacterBaseMasterId]; ok && base.DefaultCostumeMasterId > 0 {
			costumeSet[base.DefaultCostumeMasterId] = true
		}
	}
	for costumeID := range costumeSet {
		if costumeID > 0 {
			plan.costumes = append(plan.costumes, costumeID)
		}
	}
	sort.Slice(plan.costumes, func(i, j int) bool { return plan.costumes[i] < plan.costumes[j] })

	selectCompanyCharacter := func(company int64) (initialCharacterPlan, bool) {
		for _, character := range plan.characters {
			if character.characterBaseID/100 == company {
				return character, true
			}
		}
		return initialCharacterPlan{}, false
	}
	if home, ok := selectCompanyCharacter(1); ok {
		plan.home.homeCharacterBaseMasterID = home.characterBaseID
		plan.home.homeCostumeMasterID = home.costumeMasterID
		plan.home.loginBonusCharacterBaseMasterID = home.characterBaseID
		plan.home.loginBonusCostumeMasterID = home.costumeMasterID
		if len(plan.characters) > 0 {
			plan.home.illustCharacterMasterID = plan.characters[0].characterMasterID
		}
	}
	if member, ok := selectCompanyCharacter(2); ok {
		plan.home.memberCharacterBaseMasterID = member.characterBaseID
		plan.home.memberCostumeMasterID = member.costumeMasterID
	}
	if story, ok := selectCompanyCharacter(3); ok {
		plan.home.storyCharacterBaseMasterID = story.characterBaseID
		plan.home.storyCostumeMasterID = story.costumeMasterID
	}
	if shop, ok := selectCompanyCharacter(4); ok {
		plan.home.shopCharacterBaseMasterID = shop.characterBaseID
		plan.home.shopCostumeMasterID = shop.costumeMasterID
	}
	if md.LoginBonusSpineCostumeMaster != nil {
		var bestID int64
		var costumeID int64
		for _, row := range md.LoginBonusSpineCostumeMaster.All() {
			if row.CharacterBaseMasterId != plan.home.loginBonusCharacterBaseMasterID ||
				row.CostumeMasterId <= 0 || row.Id <= 0 {
				continue
			}
			if bestID == 0 || row.Id < bestID {
				bestID = row.Id
				costumeID = row.CostumeMasterId
			}
		}
		if costumeID > 0 {
			plan.home.loginBonusCostumeMasterID = costumeID
		}
	}

	if md.HomeBGMMaster != nil {
		for _, row := range md.HomeBGMMaster.All() {
			if row.Id > 0 {
				plan.homeBGMMasterID = row.Id
				break
			}
		}
	}
	if md.HomeSkinMaster != nil {
		for _, row := range md.HomeSkinMaster.All() {
			if row.Id > 0 {
				plan.homeSkinMasterID = row.Id
				break
			}
		}
	}
	if md.NameBaseColorMaster != nil {
		rows := append([]protocol.NameBaseColorMaster(nil), md.NameBaseColorMaster.All()...)
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].IsDefault && !rows[j].IsDefault })
		for _, row := range rows {
			if row.Id > 0 {
				plan.nameBaseColorMasterID = row.Id
				break
			}
		}
	}
	if md.IconFrameMaster != nil {
		rows := append([]protocol.IconFrameMaster(nil), md.IconFrameMaster.All()...)
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].IsDefault && !rows[j].IsDefault })
		for _, row := range rows {
			if row.Id > 0 {
				plan.iconFrameMasterID = row.Id
				break
			}
		}
	}

	plan.missions = buildInitialMissions(md, now)
	plan.characterMissions = buildInitialCharacterMissions(md)

	if md.MissionPassMaster != nil {
		var latestStart time.Time
		for _, row := range md.MissionPassMaster.All() {
			if row.Id <= 0 || !masterWindowActive(row.StartDate, row.EndDate, now) {
				continue
			}
			if plan.missionPassMasterID == 0 || row.StartDate.After(latestStart) {
				plan.missionPassMasterID = row.Id
				latestStart = row.StartDate
			}
		}
	}
	if md.GradualMissionGroupMaster != nil {
		ids := make([]int64, 0)
		for _, row := range md.GradualMissionGroupMaster.All() {
			if row.Id > 0 && masterWindowActive(row.StartDate, row.EndDate, now) {
				ids = append(ids, row.Id)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if len(ids) > 0 {
			plan.gradualMissionGroupID = ids[0]
		}
	}
	if md.TimeLimitedControlMaster != nil {
		rows := append([]protocol.TimeLimitedControlMaster(nil), md.TimeLimitedControlMaster.All()...)
		sort.Slice(rows, func(i, j int) bool { return rows[i].Id < rows[j].Id })
		for _, row := range rows {
			if row.Id <= 0 {
				continue
			}
			expires := int64(9223372036854775807)
			if !row.EndDate.IsZero() {
				endAt := masterJSTInstant(row.EndDate)
				if !now.Before(endAt) {
					continue
				}
				expires = endAt.UnixMilli()
			}
			plan.timeLimitedControlMasterID = row.Id
			plan.timeLimitedControlExpires = expires
			break
		}
	}

	plan.musicMasterIDs = buildDefaultMusicMasterIDs(md, now)
	return plan
}

func buildInitialMissions(md *protocol.MasterDatabase, now time.Time) []initialMissionPlan {
	if md.MissionMaster == nil {
		return nil
	}
	configured := map[int64]bool{}
	for _, id := range defaultInitialMissionMasterIDs {
		configured[id] = true
	}
	out := make([]initialMissionPlan, 0, len(defaultInitialMissionMasterIDs))
	for _, master := range md.MissionMaster.All() {
		if master.Id <= 0 || !configured[master.Id] ||
			master.EventMasterId != nil || master.ComebackCampaignMasterId != nil ||
			!masterWindowActive(master.StartDate, master.EndDate, now) {
			continue
		}
		stageID, target := int64(0), int64(0)
		bestOrder := int32(0)
		for _, stage := range master.Stages {
			if stage == nil || stage.Id <= 0 {
				continue
			}
			if stageID == 0 || stage.MissionStageOrder < bestOrder {
				stageID = stage.Id
				target = stage.StageGoalValue
				bestOrder = stage.MissionStageOrder
			}
		}
		out = append(out, initialMissionPlan{
			missionMasterID:      master.Id,
			currentStageMasterID: stageID,
			target:               target,
			progress:             defaultInitialMissionProgress[master.Id],
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].missionMasterID < out[j].missionMasterID })
	return out
}

func buildInitialCharacterMissions(md *protocol.MasterDatabase) []initialCharacterMissionPlan {
	if md.CharacterMissionMaster == nil {
		return nil
	}
	configured := map[int64]bool{3: true, 5: true}
	seenStages := map[int64]bool{}
	out := make([]initialCharacterMissionPlan, 0)
	for _, master := range md.CharacterMissionMaster.All() {
		for _, stage := range master.Stages {
			if stage == nil || stage.Id <= 0 || stage.CharacterMissionMasterId <= 0 ||
				stage.StageOrder != 1 || seenStages[stage.Id] {
				continue
			}
			seenStages[stage.Id] = true
			initialProgress := int64(0)
			if configured[stage.CharacterMissionMasterId] {
				initialProgress = 1
			}
			out = append(out, initialCharacterMissionPlan{
				characterMissionMasterID: stage.CharacterMissionMasterId,
				stageMasterID:            stage.Id,
				exclusionNoSense:         stage.ExclusionNoSenseCharacter,
				initialProgress:          initialProgress,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].characterMissionMasterID == out[j].characterMissionMasterID {
			return out[i].stageMasterID < out[j].stageMasterID
		}
		return out[i].characterMissionMasterID < out[j].characterMissionMasterID
	})
	return out
}

func buildDefaultMusicMasterIDs(md *protocol.MasterDatabase, now time.Time) []int64 {
	if md.MusicMaster == nil || md.LiveMaster == nil {
		return nil
	}
	playable := map[int64]bool{}
	for _, live := range md.LiveMaster.All() {
		if live.Id > 0 && live.MusicMasterId > 0 {
			playable[live.MusicMasterId] = true
		}
	}
	seen := map[int64]bool{}
	out := make([]int64, 0)
	for _, music := range md.MusicMaster.All() {
		if music.Id <= 0 || music.Invisible || music.IsLongVersion ||
			music.UnlockConditionType != protocol.MusicUnlockConditionTypes_Default ||
			!playable[music.Id] || seen[music.Id] {
			continue
		}
		if music.ReleasedAt != nil && music.ReleasedAt.After(now) {
			continue
		}
		seen[music.Id] = true
		out = append(out, music.Id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func isInitialPossession(unlockText string) bool {
	lower := strings.ToLower(unlockText)
	return strings.TrimSpace(unlockText) != "" &&
		(strings.Contains(unlockText, "初期") ||
			strings.Contains(unlockText, "初始") ||
			strings.Contains(lower, "initial"))
}

func masterWindowActive(start, end time.Time, now time.Time) bool {
	if !start.IsZero() && now.Before(masterJSTInstant(start)) {
		return false
	}
	if !end.IsZero() && !now.Before(masterJSTInstant(end)) {
		return false
	}
	return true
}

func masterJSTInstant(value time.Time) time.Time {
	if value.IsZero() {
		return time.Time{}
	}
	return time.Date(
		value.Year(), value.Month(), value.Day(),
		value.Hour(), value.Minute(), value.Second(), value.Nanosecond(),
		core.JST,
	).UTC()
}

func ensureInitialCharacters(ctx context.Context, tx *gorm.DB, accountID, nowMs int64, plan newUserInitializationPlan) error {
	if !plan.masterLoaded || len(plan.characters) == 0 {
		return nil
	}

	costumeIDs := map[int64]int64{}
	var existingCostumes []struct {
		ID              int64 `gorm:"column:id"`
		CostumeMasterID int64 `gorm:"column:costume_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, costume_master_id FROM costume_instances WHERE user_id = ?`, accountID,
	).Scan(&existingCostumes).Error; err != nil {
		return err
	}
	for _, row := range existingCostumes {
		costumeIDs[row.CostumeMasterID] = row.ID
	}
	for _, costumeMasterID := range plan.costumes {
		if costumeMasterID <= 0 || costumeIDs[costumeMasterID] > 0 {
			continue
		}
		costumeID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO costume_instances (id, user_id, costume_master_id, acquired_at, updated_at, revision)
			 VALUES (?, ?, ?, ?, ?, 1)
			 ON CONFLICT (user_id, costume_master_id) DO NOTHING`,
			costumeID, accountID, costumeMasterID, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
		var actualID int64
		if err := tx.WithContext(ctx).Raw(
			`SELECT id FROM costume_instances WHERE user_id = ? AND costume_master_id = ?`,
			accountID, costumeMasterID,
		).Scan(&actualID).Error; err != nil {
			return err
		}
		if actualID > 0 {
			costumeIDs[costumeMasterID] = actualID
		}
	}

	var existingCharacters []struct {
		ID                    int64 `gorm:"column:id"`
		ProtocolObjectID      int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID     int64 `gorm:"column:character_master_id"`
		CharacterBaseID       int64 `gorm:"column:character_base_id"`
		CharacterBaseMasterID int64 `gorm:"column:character_base_master_id"`
		CostumeMasterID       int64 `gorm:"column:costume_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, protocol_object_id, character_master_id,
		        COALESCE(character_base_id, 0) AS character_base_id,
		        COALESCE(character_base_master_id, 0) AS character_base_master_id,
		        COALESCE(costume_master_id, 0) AS costume_master_id
		 FROM character_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&existingCharacters).Error; err != nil {
		return err
	}
	existingByMaster := map[int64]int64{}
	baseIDs := map[int64]int64{}
	for _, row := range existingCharacters {
		existingByMaster[row.CharacterMasterID] = row.ID
		if row.CharacterBaseMasterID > 0 && row.CharacterBaseID > 0 {
			if baseIDs[row.CharacterBaseMasterID] == 0 || row.CharacterBaseID < baseIDs[row.CharacterBaseMasterID] {
				baseIDs[row.CharacterBaseMasterID] = row.CharacterBaseID
			}
		}
	}

	for _, character := range plan.characters {
		baseProtocolID := baseIDs[character.characterBaseID]
		if baseProtocolID == 0 {
			var err error
			baseProtocolID, err = allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			baseIDs[character.characterBaseID] = baseProtocolID
		}
		costumeID := costumeIDs[character.costumeMasterID]
		if existingID := existingByMaster[character.characterMasterID]; existingID > 0 {
			if err := tx.WithContext(ctx).Exec(
				`UPDATE character_instances
				 SET character_base_id = CASE WHEN character_base_id IS NULL OR character_base_id = 0 THEN ? ELSE character_base_id END,
				     character_base_master_id = CASE WHEN character_base_master_id IS NULL OR character_base_master_id = 0 THEN ? ELSE character_base_master_id END,
				     costume_id = CASE WHEN costume_id IS NULL OR costume_id = 0 THEN ? ELSE costume_id END,
				     costume_master_id = CASE WHEN costume_master_id IS NULL OR costume_master_id = 0 THEN ? ELSE costume_master_id END,
				     updated_at = CASE WHEN character_base_id IS NULL OR character_base_id = 0 OR costume_id IS NULL OR costume_id = 0 THEN ? ELSE updated_at END
				 WHERE id = ?`,
				baseProtocolID, character.characterBaseID, costumeID, character.costumeMasterID, nowMs, existingID,
			).Error; err != nil {
				return err
			}
			continue
		}
		protocolID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO character_instances (
				user_id, protocol_object_id, character_master_id, character_base_id,
				character_base_master_id, costume_id, costume_master_id, level, experience,
				star_rank, total_star_point, sense_level, portal_character_id,
				selection_type, acquired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, 0, 0, 1, ?, 1, ?, ?, 1)
			ON CONFLICT (user_id, character_master_id) DO NOTHING`,
			accountID, protocolID, character.characterMasterID, baseProtocolID,
			character.characterBaseID, costumeID, character.costumeMasterID,
			character.characterMasterID, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureInitialMusicStates(ctx context.Context, tx *gorm.DB, accountID, nowMs int64, plan newUserInitializationPlan) error {
	if !plan.masterLoaded || len(plan.musicMasterIDs) == 0 {
		return nil
	}
	existing := map[int64]int64{}
	var rows []struct {
		MusicMasterID    int64 `gorm:"column:music_master_id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT music_master_id, protocol_object_id FROM music_states WHERE user_id = ?`, accountID,
	).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		existing[row.MusicMasterID] = row.ProtocolObjectID
	}
	for _, musicMasterID := range plan.musicMasterIDs {
		protocolID := existing[musicMasterID]
		if protocolID == 0 {
			var err error
			protocolID, err = allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO music_states (
				user_id, music_master_id, protocol_object_id, unlocked, bookmark,
				bookmark_flags, play_count, updated_at, stella_released,
				olivier_release_status, vocal_version, revision
			) VALUES (?, ?, ?, true, false, 0, 0, ?, false, 0, 1, 1)
			ON CONFLICT (user_id, music_master_id) DO UPDATE
			SET protocol_object_id = CASE WHEN music_states.protocol_object_id = 0 THEN EXCLUDED.protocol_object_id ELSE music_states.protocol_object_id END`,
			accountID, musicMasterID, protocolID, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureInitialParties(ctx context.Context, tx *gorm.DB, accountID, nowMs int64) error {
	var characterIDs []int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT id FROM character_instances WHERE user_id = ?
		 ORDER BY CASE WHEN protocol_object_id > 0 THEN protocol_object_id ELSE id END, id
		 LIMIT ?`,
		accountID, defaultPartySlotCount,
	).Scan(&characterIDs).Error; err != nil {
		return err
	}

	type partyRow struct {
		ID               int64  `gorm:"column:id"`
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		SlotIndex        int32  `gorm:"column:slot_index"`
		Name             string `gorm:"column:name"`
	}
	var partyRows []partyRow
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, protocol_object_id, slot_index, name FROM parties
		 WHERE user_id = ? AND party_type = 0 ORDER BY slot_index`,
		accountID,
	).Scan(&partyRows).Error; err != nil {
		return err
	}
	partiesByIndex := map[int32]partyRow{}
	for _, row := range partyRows {
		partiesByIndex[row.SlotIndex] = row
	}

	for partyIndex := int32(0); partyIndex < defaultPartyCount; partyIndex++ {
		party, ok := partiesByIndex[partyIndex]
		if !ok {
			protocolID, err := allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			party = partyRow{
				ProtocolObjectID: protocolID,
				SlotIndex:        partyIndex,
				Name:             fmt.Sprintf(defaultPartyNameFormat, partyIndex+1),
			}
			if err := tx.WithContext(ctx).Raw(
				`INSERT INTO parties (
					user_id, protocol_object_id, party_type, slot_index, name,
					leader_position, is_active, updated_at, revision
				) VALUES (?, ?, 0, ?, ?, 1, ?, ?, 1)
				RETURNING id`,
				accountID, protocolID, partyIndex, party.Name, partyIndex == 0, nowMs,
			).Scan(&party.ID).Error; err != nil {
				return err
			}
		} else if party.ProtocolObjectID == 0 {
			protocolID, err := allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(
				`UPDATE parties SET protocol_object_id = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
				protocolID, nowMs, party.ID,
			).Error; err != nil {
				return err
			}
		}

		for position := int32(1); position <= defaultPartySlotCount; position++ {
			var existing struct {
				Position         int32 `gorm:"column:position"`
				ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
			}
			err := tx.WithContext(ctx).Raw(
				`SELECT position, protocol_object_id FROM party_slots WHERE party_id = ? AND position = ?`,
				party.ID, position,
			).Scan(&existing).Error
			if err != nil {
				return err
			}
			protocolID := existing.ProtocolObjectID
			if protocolID == 0 {
				protocolID, err = allocateProtocolObjectID(ctx, tx)
				if err != nil {
					return err
				}
			}
			var characterID *int64
			if int(position-1) < len(characterIDs) {
				id := characterIDs[position-1]
				characterID = &id
			}
			if existing.Position == 0 {
				if err := tx.WithContext(ctx).Exec(
					`INSERT INTO party_slots (
						party_id, position, protocol_object_id, character_instance_id, revision
					) VALUES (?, ?, ?, ?, 1)
					ON CONFLICT (party_id, position) DO NOTHING`,
					party.ID, position, protocolID, characterID,
				).Error; err != nil {
					return err
				}
			} else if existing.ProtocolObjectID == 0 {
				if err := tx.WithContext(ctx).Exec(
					`UPDATE party_slots SET protocol_object_id = ?, revision = revision + 1
					 WHERE party_id = ? AND position = ?`,
					protocolID, party.ID, position,
				).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func ensureInitialCoreState(
	ctx context.Context,
	tx *gorm.DB,
	accountID, publicUserID int64,
	accountUUID string,
	nowMs int64,
	isFreshAccount bool,
	plan newUserInitializationPlan,
) error {
	var firstPartyProtocolID int64
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id FROM parties
		 WHERE user_id = ? AND party_type = 0 ORDER BY slot_index LIMIT 1`,
		accountID,
	).Scan(&firstPartyProtocolID).Error; err != nil {
		return err
	}

	var mainCharacter struct {
		ProtocolObjectID  int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID int64 `gorm:"column:character_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT protocol_object_id, character_master_id FROM character_instances
		 WHERE user_id = ? ORDER BY CASE WHEN protocol_object_id > 0 THEN protocol_object_id ELSE id END, id
		 LIMIT 1`,
		accountID,
	).Scan(&mainCharacter).Error; err != nil {
		return err
	}

	var profileName string
	if err := tx.WithContext(ctx).Raw(
		`SELECT display_name FROM user_profiles WHERE user_id = ?`, accountID,
	).Scan(&profileName).Error; err != nil {
		return err
	}
	if strings.TrimSpace(profileName) == "" {
		profileName = "Player"
	}
	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO user_profiles (
			user_id, protocol_object_id, display_name, player_rank, current_stamina,
			max_stamina_restored_at, player_rank_limit, game_start_at, hash_user_id,
			tutorial_status, comment, main_u_character_id, favorite_character_master_id,
			icon_master_id, icon_frame_master_id, name_color_master_id,
			name_base_color_master_id, created_at, updated_at, revision
		) VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id) DO NOTHING`,
		accountID, publicUserID, profileName, newUserInitialStamina, nowMs,
		defaultPlayerRankLimit, nowMs, strconv.FormatInt(publicUserID, 10),
		defaultIntroduction, mainCharacter.ProtocolObjectID, mainCharacter.CharacterMasterID,
		mainCharacter.CharacterMasterID, plan.iconFrameMasterID,
		plan.nameBaseColorMasterID, plan.nameBaseColorMasterID, nowMs, nowMs,
	).Error; err != nil {
		return err
	}
	if isFreshAccount {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE user_profiles SET
				protocol_object_id = ?,
				current_stamina = ?,
				player_rank_limit = ?,
				game_start_at = CASE WHEN game_start_at <= 0 THEN ? ELSE game_start_at END,
				hash_user_id = ?,
				tutorial_status = 0,
				comment = CASE WHEN comment = '' THEN ? ELSE comment END,
				main_u_character_id = CASE WHEN ? > 0 THEN ? ELSE main_u_character_id END,
				favorite_character_master_id = CASE WHEN ? > 0 THEN ? ELSE favorite_character_master_id END,
				icon_master_id = CASE WHEN ? > 0 THEN ? ELSE icon_master_id END,
				icon_frame_master_id = CASE WHEN ? > 0 THEN ? ELSE icon_frame_master_id END,
				name_color_master_id = CASE WHEN ? > 0 THEN ? ELSE name_color_master_id END,
				name_base_color_master_id = CASE WHEN ? > 0 THEN ? ELSE name_base_color_master_id END,
				updated_at = ?
			 WHERE user_id = ?`,
			publicUserID, newUserInitialStamina, defaultPlayerRankLimit, nowMs,
			strconv.FormatInt(publicUserID, 10), defaultIntroduction,
			mainCharacter.ProtocolObjectID, mainCharacter.ProtocolObjectID,
			mainCharacter.CharacterMasterID, mainCharacter.CharacterMasterID,
			mainCharacter.CharacterMasterID, mainCharacter.CharacterMasterID,
			plan.iconFrameMasterID, plan.iconFrameMasterID,
			plan.nameBaseColorMasterID, plan.nameBaseColorMasterID,
			plan.nameBaseColorMasterID, plan.nameBaseColorMasterID,
			nowMs, accountID,
		).Error; err != nil {
			return err
		}
	}

	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO user_preferences (user_id, protocol_object_id, multi_party_id, preference_json, updated_at, revision)
		 VALUES (?, ?, ?, '{}'::jsonb, ?, 1)
		 ON CONFLICT (user_id) DO UPDATE SET
			protocol_object_id = CASE WHEN user_preferences.protocol_object_id <= 0 THEN EXCLUDED.protocol_object_id ELSE user_preferences.protocol_object_id END,
			multi_party_id = CASE WHEN user_preferences.multi_party_id <= 0 THEN EXCLUDED.multi_party_id ELSE user_preferences.multi_party_id END,
			updated_at = CASE WHEN user_preferences.multi_party_id <= 0 THEN EXCLUDED.updated_at ELSE user_preferences.updated_at END`,
		accountID, publicUserID, firstPartyProtocolID, nowMs,
	).Error; err != nil {
		return err
	}

	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO user_home_display_preferences (
			user_id, protocol_object_id, character_base_master_id, costume_master_id,
			member_character_base_master_id, member_costume_master_id,
			story_character_base_master_id, story_costume_master_id,
			shop_character_base_master_id, shop_costume_master_id,
			illust_character_master_id, login_bonus_character_base_master_id,
			login_bonus_costume_master_id, home_skin_master_id, bgm_master_id,
			updated_at, revision
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id) DO NOTHING`,
		accountID, publicUserID,
		plan.home.homeCharacterBaseMasterID, plan.home.homeCostumeMasterID,
		plan.home.memberCharacterBaseMasterID, plan.home.memberCostumeMasterID,
		plan.home.storyCharacterBaseMasterID, plan.home.storyCostumeMasterID,
		plan.home.shopCharacterBaseMasterID, plan.home.shopCostumeMasterID,
		plan.home.illustCharacterMasterID,
		plan.home.loginBonusCharacterBaseMasterID, plan.home.loginBonusCostumeMasterID,
		nullablePositive(plan.homeSkinMasterID), nullablePositive(plan.homeBGMMasterID), nowMs,
	).Error; err != nil {
		return err
	}
	if isFreshAccount {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE user_home_display_preferences SET
				protocol_object_id = ?,
				character_base_master_id = ?,
				costume_master_id = ?,
				member_character_base_master_id = ?,
				member_costume_master_id = ?,
				story_character_base_master_id = ?,
				story_costume_master_id = ?,
				shop_character_base_master_id = ?,
				shop_costume_master_id = ?,
				illust_character_master_id = ?,
				login_bonus_character_base_master_id = ?,
				login_bonus_costume_master_id = ?,
				home_skin_master_id = CASE WHEN ? > 0 THEN ? ELSE home_skin_master_id END,
				bgm_master_id = CASE WHEN ? > 0 THEN ? ELSE bgm_master_id END,
				updated_at = ?
			 WHERE user_id = ?`,
			publicUserID,
			plan.home.homeCharacterBaseMasterID, plan.home.homeCostumeMasterID,
			plan.home.memberCharacterBaseMasterID, plan.home.memberCostumeMasterID,
			plan.home.storyCharacterBaseMasterID, plan.home.storyCostumeMasterID,
			plan.home.shopCharacterBaseMasterID, plan.home.shopCostumeMasterID,
			plan.home.illustCharacterMasterID,
			plan.home.loginBonusCharacterBaseMasterID, plan.home.loginBonusCostumeMasterID,
			plan.homeSkinMasterID, plan.homeSkinMasterID,
			plan.homeBGMMasterID, plan.homeBGMMasterID,
			nowMs, accountID,
		).Error; err != nil {
			return err
		}
	} else {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE user_home_display_preferences SET
				protocol_object_id = CASE WHEN protocol_object_id <= 0 THEN ? ELSE protocol_object_id END,
				character_base_master_id = CASE WHEN character_base_master_id = 0 THEN ? ELSE character_base_master_id END,
				costume_master_id = CASE WHEN costume_master_id = 0 THEN ? ELSE costume_master_id END,
				member_character_base_master_id = CASE WHEN member_character_base_master_id = 0 THEN ? ELSE member_character_base_master_id END,
				member_costume_master_id = CASE WHEN member_costume_master_id = 0 THEN ? ELSE member_costume_master_id END,
				story_character_base_master_id = CASE WHEN story_character_base_master_id = 0 THEN ? ELSE story_character_base_master_id END,
				story_costume_master_id = CASE WHEN story_costume_master_id = 0 THEN ? ELSE story_costume_master_id END,
				shop_character_base_master_id = CASE WHEN shop_character_base_master_id = 0 THEN ? ELSE shop_character_base_master_id END,
				shop_costume_master_id = CASE WHEN shop_costume_master_id = 0 THEN ? ELSE shop_costume_master_id END,
				illust_character_master_id = CASE WHEN illust_character_master_id = 0 THEN ? ELSE illust_character_master_id END,
				login_bonus_character_base_master_id = CASE WHEN login_bonus_character_base_master_id = 0 THEN ? ELSE login_bonus_character_base_master_id END,
				login_bonus_costume_master_id = CASE WHEN login_bonus_costume_master_id = 0 THEN ? ELSE login_bonus_costume_master_id END
			 WHERE user_id = ?`,
			publicUserID,
			plan.home.homeCharacterBaseMasterID, plan.home.homeCostumeMasterID,
			plan.home.memberCharacterBaseMasterID, plan.home.memberCostumeMasterID,
			plan.home.storyCharacterBaseMasterID, plan.home.storyCostumeMasterID,
			plan.home.shopCharacterBaseMasterID, plan.home.shopCostumeMasterID,
			plan.home.illustCharacterMasterID,
			plan.home.loginBonusCharacterBaseMasterID, plan.home.loginBonusCostumeMasterID,
			accountID,
		).Error; err != nil {
			return err
		}
	}

	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO asset_wallets (user_id, currency_type, currency_master_id, paid_amount, free_amount, updated_at, revision)
		 VALUES (?, 1, 0, 0, ?, ?, 1), (?, 2, 0, 0, ?, ?, 1)
		 ON CONFLICT (user_id, currency_type, currency_master_id) DO NOTHING`,
		accountID, defaultInitialFreeJewel, nowMs, accountID, defaultInitialCoin, nowMs,
	).Error; err != nil {
		return err
	}
	if isFreshAccount {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE asset_wallets SET free_amount = CASE WHEN currency_type = 1 THEN CAST(? AS bigint) ELSE CAST(? AS bigint) END,
				paid_amount = 0, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND currency_type IN (1, 2) AND currency_master_id = 0
			   AND paid_amount = 0 AND free_amount = 0`,
			defaultInitialFreeJewel, defaultInitialCoin, nowMs, accountID,
		).Error; err != nil {
			return err
		}
	}

	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO user_login_states (user_id, updated_at, revision)
		 VALUES (?, ?, 1) ON CONFLICT (user_id) DO NOTHING`,
		accountID, nowMs,
	).Error; err != nil {
		return err
	}
	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO user_notification_states (user_id, updated_at, revision)
		 VALUES (?, ?, 1) ON CONFLICT (user_id) DO NOTHING`,
		accountID, nowMs,
	).Error; err != nil {
		return err
	}
	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO user_restriction_states (user_id, updated_at, revision)
		 VALUES (?, ?, 1) ON CONFLICT (user_id) DO NOTHING`,
		accountID, nowMs,
	).Error; err != nil {
		return err
	}

	invitationCode := newUserInvitationCode(strings.ReplaceAll(accountUUID, "-", ""), 10)
	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO friend_invitation_states (user_id, invitation_code, state_json, updated_at, revision)
		 VALUES (?, ?, '{}'::jsonb, ?, 1) ON CONFLICT (user_id) DO NOTHING`,
		accountID, invitationCode, nowMs,
	).Error; err != nil {
		return err
	}

	if err := tx.WithContext(ctx).Exec(
		`INSERT INTO user_album_states (
			user_id, protocol_object_id, level, publish_page_number, current_preset_order,
			acquirable_photo_limit_phase, updated_at, revision
		) VALUES (?, ?, 1, 0, 1, 0, ?, 1)
		ON CONFLICT (user_id) DO NOTHING`,
		accountID, publicUserID, nowMs,
	).Error; err != nil {
		return err
	}
	if isFreshAccount {
		if err := tx.WithContext(ctx).Exec(
			`UPDATE user_album_states SET protocol_object_id = ?, updated_at = ? WHERE user_id = ?`,
			publicUserID, nowMs, accountID,
		).Error; err != nil {
			return err
		}
	}

	for _, bonusType := range []int32{1, 2} {
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO user_bonuses (
				user_id, bonus_type, bonus_master_id, value, created_at, updated_at, revision
			) VALUES (?, ?, 0, 0, ?, ?, 1)
			ON CONFLICT (user_id, bonus_type, bonus_master_id) DO NOTHING`,
			accountID, bonusType, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
	}

	periodKey := time.UnixMilli(nowMs).UTC().Format("2006-01-02")
	for _, limit := range []struct {
		limitType int32
		periodKey string
	}{
		{1, periodKey},
		{3, periodKey},
		{10, "lifetime"},
		{11, "lifetime"},
	} {
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO user_limits (
				user_id, limit_type, limit_master_id, period_key, current_value,
				maximum_value, updated_at, revision
			) VALUES (?, ?, 0, ?, 0, 0, ?, 1)
			ON CONFLICT (user_id, limit_type, limit_master_id, period_key) DO NOTHING`,
			accountID, limit.limitType, limit.periodKey, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureInitialAlbumPresets(ctx context.Context, tx *gorm.DB, accountID, nowMs int64) error {
	for index := 0; index < defaultAlbumPresetCount; index++ {
		var existing struct {
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT protocol_object_id FROM album_presets WHERE user_id = ? AND preset_index = ?`,
			accountID, index,
		).Scan(&existing).Error; err != nil {
			return err
		}
		protocolID := existing.ProtocolObjectID
		if protocolID == 0 {
			var err error
			protocolID, err = allocateProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
		}
		presetJSON := fmt.Sprintf(`{"name":"`+defaultAlbumPresetNameFmt+`","order":%d}`, index+1, index+1)
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO album_presets (
				user_id, preset_index, preset_json, protocol_object_id, updated_at, revision
			) VALUES (?, ?, ?::jsonb, ?, ?, 1)
			ON CONFLICT (user_id, preset_index) DO UPDATE
			SET protocol_object_id = CASE WHEN album_presets.protocol_object_id = 0 THEN EXCLUDED.protocol_object_id ELSE album_presets.protocol_object_id END`,
			accountID, index, presetJSON, protocolID, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureInitialCharacterLessons(ctx context.Context, tx *gorm.DB, accountID, nowMs int64) error {
	var characters []struct {
		ID                    int64 `gorm:"column:id"`
		CharacterBaseMasterID int64 `gorm:"column:character_base_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(
		`SELECT id, COALESCE(character_base_master_id, 0) AS character_base_master_id
		 FROM character_instances WHERE user_id = ? ORDER BY id`,
		accountID,
	).Scan(&characters).Error; err != nil {
		return err
	}
	representatives := map[int64]int64{}
	for _, character := range characters {
		if character.CharacterBaseMasterID > 0 && representatives[character.CharacterBaseMasterID] == 0 {
			representatives[character.CharacterBaseMasterID] = character.ID
		}
	}
	baseIDs := make([]int64, 0, len(representatives))
	for baseID := range representatives {
		baseIDs = append(baseIDs, baseID)
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
	for _, baseID := range baseIDs {
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO user_character_lessons (
				user_id, character_base_master_id, best_score, leader_position,
				reward_received_high_score, created_at, updated_at, revision
			) VALUES (?, ?, 0, 0, 0, ?, ?, 1)
			ON CONFLICT (user_id, character_base_master_id) DO NOTHING`,
			accountID, baseID, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
		for position := int32(1); position <= defaultPartySlotCount; position++ {
			var characterID *int64
			if position == 1 {
				id := representatives[baseID]
				characterID = &id
			}
			if err := tx.WithContext(ctx).Exec(
				`INSERT INTO user_character_lesson_slots (
					user_id, character_base_master_id, position, character_instance_id, updated_at
				) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (user_id, character_base_master_id, position) DO NOTHING`,
				accountID, baseID, position, characterID, nowMs,
			).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func ensureInitialMissionState(ctx context.Context, tx *gorm.DB, accountID, nowMs int64, plan newUserInitializationPlan) error {
	for _, mission := range plan.missions {
		protocolID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO mission_progress (
				user_id, mission_master_id, period_key, progress, target, status,
				unlocked_at, current_stage_master_id, protocol_object_id, updated_at, revision
			) VALUES (?, ?, 'permanent', ?, ?, 0, ?, ?, ?, ?, 1)
			ON CONFLICT (user_id, mission_master_id, period_key) DO UPDATE
			SET protocol_object_id = CASE WHEN mission_progress.protocol_object_id = 0 THEN EXCLUDED.protocol_object_id ELSE mission_progress.protocol_object_id END`,
			accountID, mission.missionMasterID, mission.progress, mission.target,
			nowMs, mission.currentStageMasterID, protocolID, nowMs,
		).Error; err != nil {
			return err
		}
	}

	if len(plan.characterMissions) > 0 {
		var characters []struct {
			ID                    int64 `gorm:"column:id"`
			CharacterBaseMasterID int64 `gorm:"column:character_base_master_id"`
		}
		if err := tx.WithContext(ctx).Raw(
			`SELECT id, COALESCE(character_base_master_id, 0) AS character_base_master_id
			 FROM character_instances WHERE user_id = ? ORDER BY id`,
			accountID,
		).Scan(&characters).Error; err != nil {
			return err
		}
		representatives := map[int64]int64{}
		for _, character := range characters {
			if character.CharacterBaseMasterID > 0 && representatives[character.CharacterBaseMasterID] == 0 {
				representatives[character.CharacterBaseMasterID] = character.ID
			}
		}
		baseIDs := make([]int64, 0, len(representatives))
		for baseID := range representatives {
			baseIDs = append(baseIDs, baseID)
		}
		sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
		for _, baseID := range baseIDs {
			for _, mission := range plan.characterMissions {
				progress := int64(0)
				if mission.initialProgress > 0 && (!mission.exclusionNoSense || baseID != 401) {
					progress = mission.initialProgress
				}
				protocolID, err := allocateProtocolObjectID(ctx, tx)
				if err != nil {
					return err
				}
				if err := tx.WithContext(ctx).Exec(
					`INSERT INTO character_missions (
						user_id, character_instance_id, mission_master_id, progress, status,
						current_stage_master_id, protocol_object_id, updated_at, revision
					) VALUES (?, ?, ?, ?, 0, ?, ?, ?, 1)
					ON CONFLICT (character_instance_id, mission_master_id) DO UPDATE
					SET protocol_object_id = CASE WHEN character_missions.protocol_object_id = 0 THEN EXCLUDED.protocol_object_id ELSE character_missions.protocol_object_id END`,
					accountID, representatives[baseID], mission.characterMissionMasterID,
					progress, mission.stageMasterID, protocolID, nowMs,
				).Error; err != nil {
					return err
				}
			}
		}
	}

	if plan.missionPassMasterID > 0 {
		protocolID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO mission_pass_states (
				user_id, mission_pass_master_id, points, premium_unlocked,
				free_claimed_json, premium_claimed_json, protocol_object_id, updated_at, revision
			) VALUES (?, ?, 0, false, '[]'::jsonb, '[]'::jsonb, ?, ?, 1)
			ON CONFLICT (user_id, mission_pass_master_id) DO UPDATE
			SET protocol_object_id = CASE WHEN mission_pass_states.protocol_object_id = 0 THEN EXCLUDED.protocol_object_id ELSE mission_pass_states.protocol_object_id END`,
			accountID, plan.missionPassMasterID, protocolID, nowMs,
		).Error; err != nil {
			return err
		}
	}
	if plan.gradualMissionGroupID > 0 {
		protocolID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO gradual_mission_groups (
				user_id, group_master_id, current_step, completed, protocol_object_id,
				start_at, updated_at, revision
			) VALUES (?, ?, 0, false, ?, ?, ?, 1)
			ON CONFLICT (user_id, group_master_id) DO UPDATE
			SET protocol_object_id = CASE WHEN gradual_mission_groups.protocol_object_id = 0 THEN EXCLUDED.protocol_object_id ELSE gradual_mission_groups.protocol_object_id END`,
			accountID, plan.gradualMissionGroupID, protocolID, nowMs, nowMs,
		).Error; err != nil {
			return err
		}
	}
	if plan.timeLimitedControlMasterID > 0 {
		protocolID, err := allocateProtocolObjectID(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO user_time_limited_controls (
				user_id, protocol_object_id, control_master_id, expired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, ?, 1)
			ON CONFLICT (user_id, control_master_id) DO NOTHING`,
			accountID, protocolID, plan.timeLimitedControlMasterID,
			plan.timeLimitedControlExpires, nowMs,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func allocateProtocolObjectID(ctx context.Context, tx *gorm.DB) (int64, error) {
	var id int64
	if err := tx.WithContext(ctx).Raw(`SELECT nextval('protocol_object_id_sequence')`).Scan(&id).Error; err != nil {
		return 0, err
	}
	return id, nil
}

func newUserInvitationCode(seed string, length int) string {
	if length <= 0 {
		return ""
	}
	digest := sha256.Sum256([]byte(seed))
	out := make([]byte, length)
	for index := range out {
		out[index] = defaultInvitationCodeChars[int(digest[index%len(digest)])%len(defaultInvitationCodeChars)]
	}
	return string(out)
}

func nullablePositive(value int64) *int64 {
	if value <= 0 {
		return nil
	}
	return &value
}
