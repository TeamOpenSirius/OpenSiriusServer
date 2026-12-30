package poster

import (
	"context"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Poster Story Master Helpers ///////////////////

func posterEpisodeTypeDefined(episode protocol.PosterEpisodeTypes) bool {
	return episode >= protocol.PosterEpisodeTypes_Information &&
		episode <= protocol.PosterEpisodeTypes_Denki
}

func posterStoryUnlockLevel(
	rarity protocol.PossessionRarities,
	episode protocol.PosterEpisodeTypes,
) (int32, bool) {
	var levels []int32
	switch rarity {
	case protocol.PossessionRarities_R:
		levels = []int32{0, 1, 2, 3, 4, 6}
	case protocol.PossessionRarities_SR:
		levels = []int32{0, 1, 3, 4, 5, 7}
	case protocol.PossessionRarities_SSR:
		levels = []int32{0, 1, 4, 5, 6, 8, 0, 0, 0, 0}
	default:
		return 0, false
	}
	index := int(episode)
	if index < 0 || index >= len(levels) {
		return 0, false
	}
	return levels[index], true
}

func posterStories(
	md *protocol.MasterDatabase,
	posterMasterID int64,
) ([]protocol.PosterEpisodeTypes, error) {
	if md.PosterStoryMaster == nil {
		return nil, reject(400, "poster_story_master_invalid")
	}
	rows := make([]*protocol.PosterStoryMaster, 0)
	for _, row := range md.PosterStoryMaster.All() {
		if row.PosterMasterId != posterMasterID {
			continue
		}
		if row.Id <= 0 || !posterEpisodeTypeDefined(row.EpisodeType) {
			return nil, reject(400, "poster_story_master_invalid")
		}
		rowCopy := row
		rows = append(rows, &rowCopy)
	}
	if len(rows) == 0 {
		return nil, reject(400, "poster_story_master_invalid")
	}
	sort.SliceStable(rows, func(i, j int) bool {
		leftInformation := rows[i].EpisodeType == protocol.PosterEpisodeTypes_Information
		rightInformation := rows[j].EpisodeType == protocol.PosterEpisodeTypes_Information
		if leftInformation != rightInformation {
			return leftInformation
		}
		if rows[i].Order != rows[j].Order {
			return rows[i].Order < rows[j].Order
		}
		return rows[i].Id < rows[j].Id
	})
	out := make([]protocol.PosterEpisodeTypes, 0, len(rows))
	seen := map[protocol.PosterEpisodeTypes]struct{}{}
	for _, row := range rows {
		if _, ok := seen[row.EpisodeType]; ok {
			continue
		}
		seen[row.EpisodeType] = struct{}{}
		out = append(out, row.EpisodeType)
	}
	return out, nil
}

func episodeIndex(
	stories []protocol.PosterEpisodeTypes,
	episode protocol.PosterEpisodeTypes,
) int {
	for index, candidate := range stories {
		if candidate == episode {
			return index
		}
	}
	return -1
}

/////////////////// Poster Story and Display Preferences ///////////////////

// UpdateReleasedPosterStory executes the UpdateReleasedPosterStory domain flow.
func (s *Service) UpdateReleasedPosterStory(
	ctx context.Context,
	accountID, posterID int64,
	episodeType protocol.PosterEpisodeTypes,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 || !posterEpisodeTypeDefined(episodeType) {
		return nil, reject(400, "invalid_request")
	}
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if md.PosterMaster == nil {
			return reject(404, "poster_master_not_found")
		}
		posterMaster, ok := md.PosterMaster.Find(poster.PosterMasterID)
		if !ok {
			return reject(404, "poster_master_not_found")
		}
		if _, err := posterInitialLevelLimit(posterMaster.Rarity); err != nil {
			return err
		}
		stories, err := posterStories(md, poster.PosterMasterID)
		if err != nil {
			return err
		}
		targetIndex := episodeIndex(stories, episodeType)
		if targetIndex < 0 {
			return reject(404, "poster_story_not_found")
		}
		currentType := protocol.PosterEpisodeTypes(poster.ReleasedEpisode)
		currentIndex := episodeIndex(stories, currentType)
		if currentIndex < 0 && currentType != protocol.PosterEpisodeTypes_Information {
			return reject(400, "released_episode_invalid")
		}
		if targetIndex <= currentIndex {
			missions, err := s.chars.ReconcileMissions(ctx, tx, accountID, nil, nowMs)
			if err != nil {
				return err
			}
			updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
			updates = append(updates, missions...)
			out = Result[*protocol.BooleanResult]{
				Payload: &protocol.BooleanResult{IsSuccess: true},
				Updates: updates,
			}
			return nil
		}
		if targetIndex != currentIndex+1 {
			return reject(400, "poster_story_skip_not_allowed")
		}
		requiredLevel, ok := posterStoryUnlockLevel(posterMaster.Rarity, episodeType)
		if !ok {
			return reject(400, "story_unlock_level_not_configured")
		}
		if poster.Level < requiredLevel {
			return reject(400, "poster_level_too_low")
		}
		if err := tx.WithContext(ctx).Table("poster_instances").
			Where("id = ?", poster.ID).
			Updates(map[string]any{
				"released_episode": int32(episodeType),
				"updated_at":       nowMs,
				"revision":         gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		poster.ReleasedEpisode = int32(episodeType)
		poster.UpdatedAt = nowMs
		poster.Revision++
		missions, err := s.chars.ReconcileMissions(ctx, tx, accountID, nil, nowMs)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}}
		updates = append(updates, missions...)
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetPosterFavorite executes the SetPosterFavorite domain flow.
func (s *Service) SetPosterFavorite(
	ctx context.Context,
	accountID, posterID int64,
	setFavorite bool,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 {
		return nil, reject(400, "invalid_request")
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err := s.d.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if poster.Favorite != setFavorite {
			if err := tx.WithContext(ctx).Table("poster_instances").
				Where("id = ?", poster.ID).
				Updates(map[string]any{
					"favorite":   setFavorite,
					"updated_at": nowMs,
					"revision":   gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			poster.Favorite = setFavorite
			poster.UpdatedAt = nowMs
			poster.Revision++
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ChangePosterAlternativeImage executes the ChangePosterAlternativeImage domain flow.
func (s *Service) ChangePosterAlternativeImage(
	ctx context.Context,
	accountID, posterID int64,
	pattern int32,
) (*Result[*protocol.BooleanResult], error) {
	if accountID <= 0 || posterID <= 0 || pattern < 0 {
		return nil, reject(400, "invalid_request")
	}
	nowMs := s.nowMs()
	var out Result[*protocol.BooleanResult]
	err := s.d.WithTx(ctx, func(tx *gorm.DB) error {
		poster, err := s.findPosterByID(ctx, tx, accountID, posterID, true)
		if err != nil {
			return err
		}
		if poster.AlternativeImagePattern != pattern {
			if err := tx.WithContext(ctx).Table("poster_instances").
				Where("id = ?", poster.ID).
				Updates(map[string]any{
					"alternative_image_pattern": pattern,
					"updated_at":                nowMs,
					"revision":                  gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			poster.AlternativeImagePattern = pattern
			poster.UpdatedAt = nowMs
			poster.Revision++
		}
		out = Result[*protocol.BooleanResult]{
			Payload: &protocol.BooleanResult{IsSuccess: true},
			Updates: []protocol.IDataObjectUnion{{Value: s.projectPoster(poster)}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
