package account

import (
	"context"
	"errors"
	"net/http"
	"time"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Stamina Recovery ///////////////////

// RecoverStaminaByJewel mirrors PlayerStaminaRecoveryService.RecoverByJewelAsync.
func (s *Service) RecoverStaminaByJewel(ctx context.Context, accountID int64, times int32) (*protocol.User, *protocol.Currency, error) {
	if times <= 0 || times > MaxPlayerStaminaRecoveryTimes {
		return nil, nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_recovery_times"}
	}
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, nil, err
	}

	nowMs := s.NowMs()
	var updatedUser *protocol.User
	var updatedCurrency *protocol.Currency

	err := dbpkg.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
		var profile model.UserProfile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&profile, "user_id = ?", accountID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return &DomainError{StatusCode: http.StatusNotFound, Reason: "player_not_found"}
			}
			return err
		}
		if profile.StaminaRecoverTimesWithJewel < 0 {
			return &DomainError{StatusCode: http.StatusInternalServerError, Reason: "invalid_stamina_recovery_state"}
		}

		totalRecovery := int64(0)
		for index := int32(1); index <= times; index++ {
			totalRecovery += playerStaminaRecoveryAmount(profile.StaminaRecoverTimesWithJewel + index)
		}
		maxStamina := maxStaminaForRank(s.masterDB(), profile.PlayerRank)
		effectiveCurrent, effectiveMaxRestoredAt := resolvePiStamina(
			profile.CurrentStamina,
			maxStamina,
			profile.MaxStaminaRestoredAt,
			nowMs,
		)
		recoveredCurrent := int64(effectiveCurrent) + totalRecovery
		if recoveredCurrent > int64(playerStaminaRecoverySystemLimit) {
			return &DomainError{StatusCode: http.StatusConflict, Reason: "stamina_system_limit_exceeded"}
		}
		maxRestoredAt := effectiveMaxRestoredAt - totalRecovery*80*1000
		if recoveredCurrent >= int64(maxStamina) {
			maxRestoredAt = nowMs
		}

		var jewel model.AssetWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND currency_type = ? AND currency_master_id = 0", accountID, currencyTypeJewel).
			First(&jewel).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return &DomainError{StatusCode: http.StatusConflict, Reason: "insufficient_jewel"}
			}
			return err
		}
		required := int64(times) * playerStaminaRecoveryJewelCost
		if jewel.FreeAmount+jewel.PaidAmount < required {
			return &DomainError{StatusCode: http.StatusConflict, Reason: "insufficient_jewel"}
		}
		freeUsed := min(jewel.FreeAmount, required)
		paidUsed := required - freeUsed
		jewel.FreeAmount -= freeUsed
		jewel.PaidAmount -= paidUsed
		jewel.UpdatedAt = nowMs
		jewel.Revision++
		if err := tx.Model(&jewel).
			Select("free_amount", "paid_amount", "updated_at", "revision").
			Updates(&jewel).Error; err != nil {
			return err
		}

		profile.CurrentStamina = int32(recoveredCurrent)
		profile.MaxStaminaRestoredAt = maxRestoredAt
		profile.StaminaRecoverTimesWithJewel += times
		profile.UpdatedAt = nowMs
		profile.Revision++
		if err := tx.Model(&profile).
			Select("current_stamina", "max_stamina_restored_at", "stamina_recover_times_with_jewel", "updated_at", "revision").
			Updates(&profile).Error; err != nil {
			return err
		}

		var publicUserID int64
		if err := tx.Model(&model.AuthAccount{}).
			Where("id = ?", accountID).
			Select("public_user_id").
			Scan(&publicUserID).Error; err != nil {
			return err
		}
		var wallets []model.AssetWallet
		if err := tx.Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
			return err
		}
		updatedUser = protocolUserWithoutBalances(&profile, wallets, publicUserID)
		updatedCurrency = protocolCurrency(profile.ProtocolObjectID, wallets)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return updatedUser, updatedCurrency, nil
}

/////////////////// Home Display and BGM ///////////////////

// ValidateHomeDisplayPreference mirrors HomeDisplayPreferenceService input validation.
func (s *Service) ValidateHomeDisplayPreference(p protocol.UpdateHomeDisplayPreferencePayload) bool {
	if p.HomeCharacterDisplayType != protocol.HomeCharacterDisplayTypes_CharacterModel &&
		p.HomeCharacterDisplayType != protocol.HomeCharacterDisplayTypes_Illust {
		return false
	}
	positive := func(v *int64) bool {
		return v == nil || *v > 0
	}
	if !positive(p.HomeCharacterBaseMasterId) ||
		!positive(p.MemberCharacterBaseMasterId) ||
		!positive(p.StoryCharacterBaseMasterId) ||
		!positive(p.ShopCharacterBaseMasterId) ||
		!positive(p.LoginBonusCharacterBaseMasterId) ||
		!positive(p.HomeCostumeMasterId) ||
		!positive(p.MemberCostumeMasterId) ||
		!positive(p.StoryCostumeMasterId) ||
		!positive(p.ShopCostumeMasterId) ||
		!positive(p.LoginBonusSpineCostumeMasterId) {
		return false
	}
	if p.IllustCharacterMasterId < 0 ||
		(p.HomeCharacterDisplayType == protocol.HomeCharacterDisplayTypes_Illust && p.IllustCharacterMasterId <= 0) {
		return false
	}
	return true
}

// UpdateHomeDisplayPreference updates user_home_display_preferences and returns the updated object.
func (s *Service) UpdateHomeDisplayPreference(ctx context.Context, accountID int64, p protocol.UpdateHomeDisplayPreferencePayload) (*protocol.HomeDisplayPreference, error) {
	nowMs := s.NowMs()
	valOrZero := func(v *int64) int64 {
		if v == nil {
			return 0
		}
		return *v
	}
	res := s.DB.WithContext(ctx).Exec(
		`INSERT INTO user_home_display_preferences (
			user_id, protocol_object_id, character_base_master_id, costume_master_id,
			member_character_base_master_id, story_character_base_master_id, shop_character_base_master_id,
			member_costume_master_id, story_costume_master_id, shop_costume_master_id,
			illust_character_master_id, display_awakening_status, home_character_display_type,
			login_bonus_character_base_master_id, login_bonus_costume_master_id, updated_at, revision
		) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id) DO UPDATE SET
			character_base_master_id = EXCLUDED.character_base_master_id,
			costume_master_id = EXCLUDED.costume_master_id,
			member_character_base_master_id = EXCLUDED.member_character_base_master_id,
			story_character_base_master_id = EXCLUDED.story_character_base_master_id,
			shop_character_base_master_id = EXCLUDED.shop_character_base_master_id,
			member_costume_master_id = EXCLUDED.member_costume_master_id,
			story_costume_master_id = EXCLUDED.story_costume_master_id,
			shop_costume_master_id = EXCLUDED.shop_costume_master_id,
			illust_character_master_id = EXCLUDED.illust_character_master_id,
			display_awakening_status = EXCLUDED.display_awakening_status,
			home_character_display_type = EXCLUDED.home_character_display_type,
			login_bonus_character_base_master_id = EXCLUDED.login_bonus_character_base_master_id,
			login_bonus_costume_master_id = EXCLUDED.login_bonus_costume_master_id,
			updated_at = EXCLUDED.updated_at,
			revision = user_home_display_preferences.revision + 1`,
		accountID,
		valOrZero(p.HomeCharacterBaseMasterId),
		valOrZero(p.HomeCostumeMasterId),
		valOrZero(p.MemberCharacterBaseMasterId),
		valOrZero(p.StoryCharacterBaseMasterId),
		valOrZero(p.ShopCharacterBaseMasterId),
		valOrZero(p.MemberCostumeMasterId),
		valOrZero(p.StoryCostumeMasterId),
		valOrZero(p.ShopCostumeMasterId),
		p.IllustCharacterMasterId,
		p.DisplayAwakeningStatus,
		int32(p.HomeCharacterDisplayType),
		valOrZero(p.LoginBonusCharacterBaseMasterId),
		valOrZero(p.LoginBonusSpineCostumeMasterId),
		nowMs,
	)
	if res.Error != nil {
		return nil, res.Error
	}
	pref, _, err := s.loadHomeDisplayAndBGM(ctx, accountID)
	return pref, err
}

// SetHomeBGM mirrors HomeBgmService.SetAsync.
func (s *Service) SetHomeBGM(
	ctx context.Context,
	accountID, bgmMasterID int64,
	selectionType protocol.HomeBGMSelectionTypes,
	detailMasterID int64,
) (*protocol.HomeBGM, error) {
	if accountID <= 0 || bgmMasterID <= 0 || detailMasterID < 0 ||
		(selectionType != protocol.HomeBGMSelectionTypes_UserSelect &&
			selectionType != protocol.HomeBGMSelectionTypes_Random) {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_request"}
	}
	normalizedDetailID := detailMasterID
	if selectionType == protocol.HomeBGMSelectionTypes_Random {
		normalizedDetailID = 0
	}
	md := s.masterDB()
	if md == nil || md.HomeBGMMaster == nil {
		return nil, &DomainError{StatusCode: http.StatusInternalServerError, Reason: "master_data_unavailable"}
	}
	if _, ok := md.HomeBGMMaster.Find(bgmMasterID); !ok {
		return nil, &DomainError{StatusCode: http.StatusNotFound, Reason: "home_bgm_master_not_found"}
	}
	if normalizedDetailID > 0 {
		if md.HomeBGMDetailMaster == nil {
			return nil, &DomainError{StatusCode: http.StatusNotFound, Reason: "home_bgm_detail_master_not_found"}
		}
		detail, ok := md.HomeBGMDetailMaster.Find(normalizedDetailID)
		if !ok {
			return nil, &DomainError{StatusCode: http.StatusNotFound, Reason: "home_bgm_detail_master_not_found"}
		}
		if detail.HomeBGMMasterId != bgmMasterID {
			return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "home_bgm_detail_mismatch"}
		}
	}
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}

	nowMs := s.NowMs()
	detail := nullablePositive(normalizedDetailID)
	res := s.DB.WithContext(ctx).Exec(
		`UPDATE user_home_display_preferences
		 SET bgm_master_id = ?, bgm_selection_type = ?, bgm_detail_master_id = ?,
		     updated_at = ?, revision = revision + 1
		 WHERE user_id = ?`,
		bgmMasterID, int32(selectionType), detail, nowMs, accountID,
	)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, &DomainError{StatusCode: http.StatusInternalServerError, Reason: "home_preference_not_found"}
	}
	return &protocol.HomeBGM{
		HomeBGMMasterId:       bgmMasterID,
		SelectionType:         selectionType,
		HomeBGMDetailMasterId: detail,
	}, nil
}

// loadHomeDisplayAndBGM loads the home display preference and BGM projection.
func (s *Service) loadHomeDisplayAndBGM(ctx context.Context, accountID int64) (*protocol.HomeDisplayPreference, *protocol.HomeBGM, error) {
	var row struct {
		ProtocolObjectID                int64  `gorm:"column:protocol_object_id"`
		CharacterBaseMasterID           int64  `gorm:"column:character_base_master_id"`
		CostumeMasterID                 int64  `gorm:"column:costume_master_id"`
		MemberCharacterBaseMasterID     int64  `gorm:"column:member_character_base_master_id"`
		StoryCharacterBaseMasterID      int64  `gorm:"column:story_character_base_master_id"`
		ShopCharacterBaseMasterID       int64  `gorm:"column:shop_character_base_master_id"`
		MemberCostumeMasterID           int64  `gorm:"column:member_costume_master_id"`
		StoryCostumeMasterID            int64  `gorm:"column:story_costume_master_id"`
		ShopCostumeMasterID             int64  `gorm:"column:shop_costume_master_id"`
		IllustCharacterMasterID         int64  `gorm:"column:illust_character_master_id"`
		DisplayAwakeningStatus          bool   `gorm:"column:display_awakening_status"`
		HomeCharacterDisplayType        int32  `gorm:"column:home_character_display_type"`
		LoginBonusCharacterBaseMasterID int64  `gorm:"column:login_bonus_character_base_master_id"`
		LoginBonusCostumeMasterID       int64  `gorm:"column:login_bonus_costume_master_id"`
		BGMMasterID                     *int64 `gorm:"column:bgm_master_id"`
		BGMSelectionType                int32  `gorm:"column:bgm_selection_type"`
		BGMDetailMasterID               *int64 `gorm:"column:bgm_detail_master_id"`
	}
	err := s.DB.WithContext(ctx).Raw(
		`SELECT protocol_object_id, character_base_master_id, costume_master_id,
		        member_character_base_master_id, story_character_base_master_id, shop_character_base_master_id,
		        member_costume_master_id, story_costume_master_id, shop_costume_master_id,
		        illust_character_master_id, display_awakening_status, home_character_display_type,
		        login_bonus_character_base_master_id, login_bonus_costume_master_id,
		        bgm_master_id, bgm_selection_type, bgm_detail_master_id
		 FROM user_home_display_preferences WHERE user_id = ?`,
		accountID,
	).Scan(&row).Error
	if err != nil || row.ProtocolObjectID == 0 {
		return nil, nil, err
	}
	ptrIfPos := func(v int64) *int64 {
		if v <= 0 {
			return nil
		}
		x := v
		return &x
	}
	pref := &protocol.HomeDisplayPreference{
		Id:                              row.ProtocolObjectID,
		HomeCharacterBaseMasterId:       ptrIfPos(row.CharacterBaseMasterID),
		MemberCharacterBaseMasterId:     ptrIfPos(row.MemberCharacterBaseMasterID),
		StoryCharacterBaseMasterId:      ptrIfPos(row.StoryCharacterBaseMasterID),
		ShopCharacterBaseMasterId:       ptrIfPos(row.ShopCharacterBaseMasterID),
		HomeCostumeMasterId:             ptrIfPos(row.CostumeMasterID),
		MemberCostumeMasterId:           ptrIfPos(row.MemberCostumeMasterID),
		StoryCostumeMasterId:            ptrIfPos(row.StoryCostumeMasterID),
		ShopCostumeMasterId:             ptrIfPos(row.ShopCostumeMasterID),
		IllustCharacterMasterId:         row.IllustCharacterMasterID,
		DisplayAwakeningStatus:          row.DisplayAwakeningStatus,
		HomeCharacterDisplayType:        protocol.HomeCharacterDisplayTypes(row.HomeCharacterDisplayType),
		LoginBonusCharacterBaseMasterId: ptrIfPos(row.LoginBonusCharacterBaseMasterID),
		LoginBonusCostumeMasterId:       ptrIfPos(row.LoginBonusCostumeMasterID),
	}
	var bgm *protocol.HomeBGM
	if row.BGMMasterID != nil {
		sel := protocol.HomeBGMSelectionTypes(row.BGMSelectionType)
		if sel != protocol.HomeBGMSelectionTypes_Random {
			sel = protocol.HomeBGMSelectionTypes_UserSelect
		}
		bgm = &protocol.HomeBGM{
			HomeBGMMasterId:       *row.BGMMasterID,
			SelectionType:         sel,
			HomeBGMDetailMasterId: row.BGMDetailMasterID,
		}
	}
	return pref, bgm, nil
}

/////////////////// Tutorial and Home Transitions ///////////////////

// IsAllowedTutorialStatus reports whether status matches a TutorialStatus value accepted by the server.
func (s *Service) IsAllowedTutorialStatus(status protocol.TutorialStatus) bool {
	switch status {
	case protocol.TutorialStatus_Start,
		protocol.TutorialStatus_TutorialDownLoad,
		protocol.TutorialStatus_MainScenario,
		protocol.TutorialStatus_TheaterMovie,
		protocol.TutorialStatus_Home,
		protocol.TutorialStatus_InGame,
		protocol.TutorialStatus_MiniTalk,
		protocol.TutorialStatus_Finish:
		return true
	default:
		return false
	}
}

// UpdateTutorial persists tutorial_status on user_profiles and returns the updated User.
func (s *Service) UpdateTutorial(ctx context.Context, accountID int64, status protocol.TutorialStatus) (*protocol.User, error) {
	nowMs := s.NowMs()
	res := s.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"tutorial_status": int32(status),
			"updated_at":      nowMs,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, &DomainError{StatusCode: http.StatusInternalServerError, Reason: "profile_not_found"}
	}
	return s.GetCurrentUser(ctx, accountID)
}

// UpdateHomeTransitionTime mirrors HomeTransitionService.UpdateLastTransitionTimeAsync.
func (s *Service) UpdateHomeTransitionTime(ctx context.Context, accountID int64, at time.Time) (*protocol.User, error) {
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}
	atMs := at.UTC().UnixMilli()
	var updatedUser *protocol.User
	err := dbpkg.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
		res := tx.Exec(
			`UPDATE user_profiles
			 SET splash_last_displayed_at = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ?`,
			atMs, atMs, accountID,
		)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return &DomainError{StatusCode: http.StatusInternalServerError, Reason: "profile_not_found"}
		}
		var profile model.UserProfile
		if err := tx.First(&profile, "user_id = ?", accountID).Error; err != nil {
			return err
		}
		var wallets []model.AssetWallet
		if err := tx.Where("user_id = ?", accountID).Find(&wallets).Error; err != nil {
			return err
		}
		var publicUserID int64
		if err := tx.Model(&model.AuthAccount{}).
			Where("id = ?", accountID).
			Select("public_user_id").
			Scan(&publicUserID).Error; err != nil {
			return err
		}
		updatedUser = protocolUserWithoutBalances(&profile, wallets, publicUserID)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updatedUser, nil
}

/////////////////// Game Hints ///////////////////

// MarkGameHintsRead mirrors GameHintService.MarkReadAsync.
func (s *Service) MarkGameHintsRead(ctx context.Context, accountID int64, categories []protocol.PageCategories) ([]*protocol.GameHint, error) {
	if len(categories) == 0 {
		return nil, &DomainError{StatusCode: http.StatusBadRequest, Reason: "invalid_payload"}
	}
	if err := s.ensureInitialized(ctx, accountID); err != nil {
		return nil, err
	}

	ordered := make([]protocol.PageCategories, 0, len(categories))
	seen := make(map[protocol.PageCategories]bool, len(categories))
	for _, category := range categories {
		if !seen[category] {
			seen[category] = true
			ordered = append(ordered, category)
		}
	}
	masterIDs := make(map[protocol.PageCategories]int64)
	if md := s.masterDB(); md != nil && md.GameHintMaster != nil {
		for _, master := range md.GameHintMaster.All() {
			if master.Id > 0 {
				if _, exists := masterIDs[master.PageCategory]; !exists {
					masterIDs[master.PageCategory] = master.Id
				}
			}
		}
	}

	nowMs := s.NowMs()
	out := make([]*protocol.GameHint, 0, len(ordered))
	err := dbpkg.WithTx(ctx, s.DB, func(tx *gorm.DB) error {
		type gameHintRow struct {
			HintMasterID     int64 `gorm:"column:hint_master_id"`
			PageCategory     int32 `gorm:"column:page_category"`
			Viewed           bool  `gorm:"column:viewed"`
			ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
		}
		categoryValues := make([]int32, 0, len(ordered))
		for _, category := range ordered {
			categoryValues = append(categoryValues, int32(category))
		}
		var rows []gameHintRow
		if err := tx.Raw(
			`SELECT hint_master_id, page_category, viewed, protocol_object_id
			 FROM user_game_hints
			 WHERE user_id = ? AND page_category IN ?
			 ORDER BY protocol_object_id`,
			accountID, categoryValues,
		).Scan(&rows).Error; err != nil {
			return err
		}
		byCategory := make(map[int32]gameHintRow, len(rows))
		for _, row := range rows {
			if _, exists := byCategory[row.PageCategory]; !exists {
				byCategory[row.PageCategory] = row
			}
		}
		for _, category := range ordered {
			categoryValue := int32(category)
			row, exists := byCategory[categoryValue]
			if !exists {
				var protocolObjectID int64
				if err := tx.Raw("SELECT nextval('protocol_object_id_sequence')").Scan(&protocolObjectID).Error; err != nil {
					return err
				}
				hintMasterID, ok := masterIDs[category]
				if !ok {
					hintMasterID = -int64(categoryValue)
				}
				if err := tx.Exec(
					`INSERT INTO user_game_hints
					 (user_id, hint_master_id, page_category, viewed, protocol_object_id, updated_at, revision)
					 VALUES (?, ?, ?, true, ?, ?, 1)`,
					accountID, hintMasterID, categoryValue, protocolObjectID, nowMs,
				).Error; err != nil {
					return err
				}
				row.HintMasterID = hintMasterID
				row.PageCategory = categoryValue
				row.Viewed = true
				row.ProtocolObjectID = protocolObjectID
			} else if !row.Viewed {
				if err := tx.Exec(
					`UPDATE user_game_hints
					 SET viewed = true, updated_at = ?, revision = revision + 1
					 WHERE user_id = ? AND hint_master_id = ?`,
					nowMs, accountID, row.HintMasterID,
				).Error; err != nil {
					return err
				}
			}
			out = append(out, &protocol.GameHint{
				Id:             row.ProtocolObjectID,
				PageCategory:   category,
				HasAlreadyRead: true,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

/////////////////// Rank Cap State ///////////////////

// ReleasePlayerRankCap clears the rank cap flag on user_profiles.
func (s *Service) ReleasePlayerRankCap(ctx context.Context, accountID int64) ([]any, error) {
	nowMs := s.NowMs()
	if err := s.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"is_caped_player_rank":               false,
			"require_caped_player_rank_announce": false,
			"updated_at":                         nowMs,
		}).Error; err != nil {
		return nil, err
	}
	user, err := s.GetCurrentUser(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return []any{user}, nil
}

// UpdateCapedPlayerRankAnnounce clears require_caped_player_rank_announce on user_profiles.
func (s *Service) UpdateCapedPlayerRankAnnounce(ctx context.Context, accountID int64) (*protocol.User, error) {
	nowMs := s.NowMs()
	if err := s.DB.WithContext(ctx).Model(&model.UserProfile{}).
		Where("user_id = ?", accountID).
		Updates(map[string]any{
			"require_caped_player_rank_announce": false,
			"updated_at":                         nowMs,
		}).Error; err != nil {
		return nil, err
	}
	return s.GetCurrentUser(ctx, accountID)
}
