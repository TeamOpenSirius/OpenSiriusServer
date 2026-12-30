package circle

import (
	"context"
	"sort"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Friend Projection Support ///////////////////

// isAccountOnline reports whether account online.
func (c *Service) isAccountOnline(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	nowMs int64,
) (bool, error) {
	cutoff := nowMs - 11*60*1000
	var count int64
	err := db.WithContext(ctx).Table("auth_sessions").
		Where("account_id = ? AND revoked_at IS NULL AND expires_at > ? AND COALESCE(last_used_at, issued_at) >= ?", userID, nowMs, cutoff).
		Count(&count).Error
	return count > 0, err
}

// loadMainCharacter loads main character.
func (c *Service) loadMainCharacter(
	ctx context.Context,
	db *gorm.DB,
	userID int64,
	protocolObjectID int64,
) (characterMasterID int64, displayAwakening bool, err error) {
	if protocolObjectID <= 0 {
		return 0, false, nil
	}
	var row struct {
		CharacterMasterID int64 `gorm:"column:character_master_id"`
		DisplayAwakening  bool  `gorm:"column:display_awakening_status"`
	}
	err = db.WithContext(ctx).Raw(`
		SELECT character_master_id, display_awakening_status
		FROM character_instances
		WHERE user_id = ? AND protocol_object_id = ?
		LIMIT 1
	`, userID, protocolObjectID).Scan(&row).Error
	if err != nil {
		return 0, false, err
	}
	return row.CharacterMasterID, row.DisplayAwakening, nil
}

// buildFriendResultForViewer builds friend result for viewer.
func (c *Service) buildFriendResultForViewer(
	ctx context.Context,
	db *gorm.DB,
	viewerID int64,
	targetUserID int64,
) (*protocol.FriendResult, error) {
	var profile struct {
		AccountID                 int64   `gorm:"column:account_id"`
		PublicUserID              int64   `gorm:"column:public_user_id"`
		PlayerRank                int32   `gorm:"column:player_rank"`
		TrophyMasterID            *int64  `gorm:"column:trophy_master_id"`
		TrophyMasterID2           *int64  `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3           *int64  `gorm:"column:trophy_master_id_3"`
		Introduction              string  `gorm:"column:introduction"`
		LastLoginAt               int64   `gorm:"column:last_login_at"`
		DisplayName               string  `gorm:"column:display_name"`
		PlayerRateExact           float64 `gorm:"column:player_rate_exact"`
		IsPublicPlayerRate        bool    `gorm:"column:is_public_player_rate"`
		IsPublicAlbumMainPage     bool    `gorm:"column:is_public_album_main_page"`
		MainCharacterProtocolID   int64   `gorm:"column:main_u_character_id"`
		FavoriteCharacterMasterID *int64  `gorm:"column:favorite_character_master_id"`
		IconFrameMasterID         *int64  `gorm:"column:icon_frame_master_id"`
		LeagueClass               int32   `gorm:"column:league_class"`
	}
	err := db.WithContext(ctx).Raw(`
		SELECT a.id AS account_id, a.public_user_id,
		       p.player_rank, p.trophy_master_id, p.trophy_master_id_2, p.trophy_master_id_3,
		       p.comment AS introduction, COALESCE(a.last_login_at, a.created_at) AS last_login_at,
		       p.display_name, p.player_rate_exact, p.is_public_player_rate,
		       p.is_public_album_main_page, p.main_u_character_id,
		       p.favorite_character_master_id, p.icon_frame_master_id,
		       COALESCE(l.current_class_type, 0) AS league_class
		FROM auth_accounts a
		JOIN user_profiles p ON p.user_id = a.id
		LEFT JOIN league_user_basics l ON l.user_id = a.id
		WHERE a.id = ?
	`, targetUserID).Scan(&profile).Error
	if err != nil {
		return nil, err
	}
	if profile.AccountID == 0 {
		return nil, nil
	}

	var characters []struct {
		CharacterMasterID     int64  `gorm:"column:character_master_id"`
		CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
		StarRank              int32  `gorm:"column:star_rank"`
		ProtocolObjectID      int64  `gorm:"column:protocol_object_id"`
		DisplayAwakening      bool   `gorm:"column:display_awakening_status"`
	}
	err = db.WithContext(ctx).Raw(`
		SELECT character_master_id, character_base_master_id, star_rank,
		       protocol_object_id, display_awakening_status
		FROM character_instances
		WHERE user_id = ?
		ORDER BY id
	`, targetUserID).Scan(&characters).Error
	if err != nil {
		return nil, err
	}

	rankByBase := map[int64]int32{}
	var mainCharacterMasterID int64
	var displayAwakening bool
	var minimumMasterID int64
	for _, character := range characters {
		if character.CharacterBaseMasterID != nil && *character.CharacterBaseMasterID > 0 {
			baseID := *character.CharacterBaseMasterID
			if character.StarRank > rankByBase[baseID] {
				rankByBase[baseID] = character.StarRank
			}
		}
		if minimumMasterID == 0 || character.CharacterMasterID < minimumMasterID {
			minimumMasterID = character.CharacterMasterID
		}
		if character.ProtocolObjectID == profile.MainCharacterProtocolID {
			mainCharacterMasterID = character.CharacterMasterID
			displayAwakening = character.DisplayAwakening
		}
	}
	if mainCharacterMasterID == 0 && profile.FavoriteCharacterMasterID != nil {
		mainCharacterMasterID = *profile.FavoriteCharacterMasterID
	}
	if mainCharacterMasterID == 0 {
		mainCharacterMasterID = minimumMasterID
	}
	characterRanks := make([]*protocol.CharacterRank, 0, len(rankByBase))
	baseIDs := make([]int64, 0, len(rankByBase))
	for baseID := range rankByBase {
		baseIDs = append(baseIDs, baseID)
	}
	sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
	for _, baseID := range baseIDs {
		characterRanks = append(characterRanks, &protocol.CharacterRank{
			MCharacterBaseId: baseID,
			Rank:             rankByBase[baseID],
		})
	}

	nowMs := c.NowMs()
	online, err := c.isAccountOnline(ctx, db, targetUserID, nowMs)
	if err != nil {
		return nil, err
	}
	lastLogin := profile.LastLoginAt
	if online {
		lastLogin = nowMs
	} else if cutoff := nowMs - 11*60*1000; lastLogin > cutoff {
		lastLogin = cutoff
	}

	var favoriteCount int64
	if viewerID > 0 {
		err = db.WithContext(ctx).Model(&socialFriendFavoriteRecord{}).
			Where("user_id = ? AND friend_user_id = ?", viewerID, targetUserID).
			Count(&favoriteCount).Error
		if err != nil {
			return nil, err
		}
	}
	var playerRate *float64
	if profile.IsPublicPlayerRate {
		value := profile.PlayerRateExact
		playerRate = &value
	}
	iconFrameID := int64(190001)
	if profile.IconFrameMasterID != nil {
		iconFrameID = *profile.IconFrameMasterID
	}
	return &protocol.FriendResult{
		UserId:                 strconv.FormatInt(profile.PublicUserID, 10),
		PlayerRank:             profile.PlayerRank,
		TrophyMasterId1:        valueOrInt64(profile.TrophyMasterID, 0),
		TrophyMasterId2:        valueOrInt64(profile.TrophyMasterID2, 0),
		TrophyMasterId3:        valueOrInt64(profile.TrophyMasterID3, 0),
		Introduction:           profile.Introduction,
		LastLoggedInAt:         core.JSTWireTimeFromMs(lastLogin),
		Name:                   profile.DisplayName,
		PlayerRate:             playerRate,
		IsPublicPlayerRate:     profile.IsPublicPlayerRate,
		LeagueClass:            protocol.LeagueClassTypes(profile.LeagueClass),
		CharacterRanks:         characterRanks,
		IsPublicAlbumMainPage:  profile.IsPublicAlbumMainPage,
		MainCharacterMasterId:  mainCharacterMasterID,
		DisplayAwakeningStatus: displayAwakening,
		IconFrameMasterId:      iconFrameID,
		IsFavorite:             favoriteCount > 0,
	}, nil
}
