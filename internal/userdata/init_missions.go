package userdata

import (
	"context"
	"crypto/sha256"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Initial Mission Plan Builders ///////////////////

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

/////////////////// Initial Core Profile and State ///////////////////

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

/////////////////// Initial Mission Persistence ///////////////////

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

/////////////////// Initialization Utilities ///////////////////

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
