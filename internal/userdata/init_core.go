package userdata

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Initialization Plan Types and Constants ///////////////////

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

/////////////////// Ensure Initialized Entry Point ///////////////////

// EnsureInitialized fills default rows for a complete snapshot and is safe to repeat.
func (s *Service) EnsureInitialized(ctx context.Context, accountID int64) error {
	if accountID <= 0 {
		return fmt.Errorf("invalid account id %d", accountID)
	}
	if s == nil || s.d == nil || s.d.DB == nil {
		return fmt.Errorf("user data service is not initialized")
	}

	var account struct {
		ID           int64  `gorm:"column:id"`
		PublicUserID int64  `gorm:"column:public_user_id"`
		AccountUUID  string `gorm:"column:account_uuid"`
	}
	if err := s.d.DB.WithContext(ctx).Raw(
		`SELECT id, public_user_id, account_uuid::text AS account_uuid FROM auth_accounts WHERE id = ?`,
		accountID,
	).Scan(&account).Error; err != nil {
		return err
	}
	if account.ID == 0 {
		return gorm.ErrRecordNotFound
	}

	now := time.Now().UTC()
	if s.d.Clock != nil {
		now = s.d.Clock.NowUTC()
	}
	var masterDB *protocol.MasterDatabase
	if s.d.MasterData != nil {
		masterDB = s.d.MasterData.Current()
	}
	plan := buildNewUserInitializationPlan(masterDB, now)

	return db.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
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

/////////////////// New User Plan Construction ///////////////////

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

/////////////////// Master Window Helpers ///////////////////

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
