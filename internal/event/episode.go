package event

import (
	"context"
	"errors"
	"sort"
	"time"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Episode Source Resolution ///////////////////

const (
	emEpisodeKindStandard = iota
	emEpisodeKindSpot
	emEpisodeKindStoryEvent
	emEpisodeKindSpecial
	emEpisodeKindCharacter
)

type emEpisodeSource struct {
	EpisodeMasterID       int64
	Kind                  int
	StoryMasterID         int64
	StoryType             protocol.StoryTypes
	StoryDisplayStart     time.Time
	StoryDisplayEnd       time.Time
	Title                 string
	Order                 int32
	RewardPackageID       int64
	DisplayStart          *time.Time
	DisplayEnd            *time.Time
	PreEpisodeMasterID    *int64
	CharacterMasterID     int64
	CharacterEpisodeOrder protocol.CharacterEpisodeOrder
}

type emEpisodeReward struct {
	grant     emRewardGrant
	allRead   bool
	onlyEvent bool
}

func (s *Service) findEpisodeSource(episodeMasterID int64) (*emEpisodeSource, error) {
	md := s.d.MasterData.Current()
	if md == nil || episodeMasterID <= 0 {
		return nil, emError(404, "episode_not_found", ErrEventMissionNotFound)
	}
	if md.EpisodeMaster != nil {
		if ep, ok := md.EpisodeMaster.Find(episodeMasterID); ok && ep.Id > 0 {
			src := &emEpisodeSource{
				EpisodeMasterID:    episodeMasterID,
				Kind:               emEpisodeKindStandard,
				StoryMasterID:      ep.StoryMasterId,
				StoryType:          protocol.StoryTypes_None,
				Title:              ep.Title,
				Order:              ep.Order,
				RewardPackageID:    ep.EpisodeRewardPackageMasterId,
				DisplayStart:       ep.DisplayStartDate,
				DisplayEnd:         ep.DisplayEndDate,
				PreEpisodeMasterID: ep.PreEpisodeMasterId,
			}
			if src.RewardPackageID <= 0 {
				src.RewardPackageID = s.resolveRewardPackageID(episodeMasterID)
			}
			s.resolveStoryInfo(src, ep.StoryMasterId)
			return src, nil
		}
	}
	if md.SpotConversationMaster != nil {
		for _, sp := range md.SpotConversationMaster.All() {
			if sp.EpisodeMasterId == episodeMasterID {
				return &emEpisodeSource{
					EpisodeMasterID: episodeMasterID,
					Kind:            emEpisodeKindSpot,
					StoryType:       protocol.StoryTypes_Character,
					Title:           sp.Title,
					Order:           1,
					RewardPackageID: s.resolveRewardPackageID(episodeMasterID),
				}, nil
			}
		}
	}
	if md.StoryEventEpisodeMaster != nil {
		if ev, ok := md.StoryEventEpisodeMaster.Find(episodeMasterID); ok && ev.Id > 0 {
			src := &emEpisodeSource{
				EpisodeMasterID:    episodeMasterID,
				Kind:               emEpisodeKindStoryEvent,
				StoryMasterID:      ev.StoryMasterId,
				StoryType:          protocol.StoryTypes_Event,
				Title:              ev.Title,
				Order:              ev.Order,
				RewardPackageID:    ev.EpisodeRewardPackageMasterId,
				PreEpisodeMasterID: ev.RequiredReadEpisodeMasterId,
			}
			if src.RewardPackageID <= 0 {
				src.RewardPackageID = s.resolveRewardPackageID(episodeMasterID)
			}
			s.resolveStoryInfo(src, ev.StoryMasterId)
			return src, nil
		}
	}
	if md.SpecialEpisodeMaster != nil {
		if sp, ok := md.SpecialEpisodeMaster.Find(episodeMasterID); ok && sp.Id > 0 {
			src := &emEpisodeSource{
				EpisodeMasterID:    episodeMasterID,
				Kind:               emEpisodeKindSpecial,
				StoryMasterID:      sp.StoryMasterId,
				StoryType:          protocol.StoryTypes_Special,
				Title:              sp.Title,
				Order:              1,
				PreEpisodeMasterID: sp.RequiredReadEpisodeMasterId,
				RewardPackageID:    s.resolveRewardPackageID(episodeMasterID),
			}
			s.resolveStoryInfo(src, sp.StoryMasterId)
			return src, nil
		}
	}
	if md.CharacterEpisodeMaster != nil {
		for _, ce := range md.CharacterEpisodeMaster.All() {
			if ce.EpisodeMasterId == episodeMasterID && ce.EpisodeMasterId > 0 {
				return &emEpisodeSource{
					EpisodeMasterID:       episodeMasterID,
					Kind:                  emEpisodeKindCharacter,
					StoryType:             protocol.StoryTypes_Character,
					Order:                 int32(ce.EpisodeOrder),
					CharacterMasterID:     ce.CharacterMasterId,
					CharacterEpisodeOrder: ce.EpisodeOrder,
					RewardPackageID:       s.resolveRewardPackageID(episodeMasterID),
				}, nil
			}
		}
	}
	return nil, emError(404, "episode_not_found", ErrEventMissionNotFound)
}

func (s *Service) resolveRewardPackageID(episodeMasterID int64) int64 {
	md := s.d.MasterData.Current()
	if md.EpisodeRewardPackageMaster != nil {
		if p, ok := md.EpisodeRewardPackageMaster.Find(episodeMasterID); ok && p.Id > 0 {
			return episodeMasterID
		}
	}
	return 0
}

func (s *Service) resolveStoryInfo(src *emEpisodeSource, storyMasterID int64) {
	if storyMasterID <= 0 {
		return
	}
	md := s.d.MasterData.Current()
	if md.StoryMaster == nil {
		return
	}
	if st, ok := md.StoryMaster.Find(storyMasterID); ok && st.Id > 0 {
		src.StoryType = st.Type
		src.StoryDisplayStart = st.DisplayStartAt
		src.StoryDisplayEnd = st.DisplayEndAt
	}
}

func (s *Service) episodePackageRewards(packageID int64) []emEpisodeReward {
	md := s.d.MasterData.Current()
	if packageID <= 0 || md == nil || md.EpisodeRewardPackageMaster == nil {
		return nil
	}
	p, ok := md.EpisodeRewardPackageMaster.Find(packageID)
	if !ok {
		return nil
	}
	out := make([]emEpisodeReward, 0, len(p.Rewards))
	for _, rw := range p.Rewards {
		if rw == nil || rw.ThingQuantity <= 0 {
			continue
		}
		out = append(out, emEpisodeReward{
			grant:     emRewardGrant{Type: rw.ThingType, MasterID: rw.ThingId, Quantity: rw.ThingQuantity},
			allRead:   rw.IsChapterAllReadReward,
			onlyEvent: rw.IsOnlyStoryEventTerm,
		})
	}
	return out
}

func (s *Service) checkEpisodeAccess(src *emEpisodeSource, now time.Time) error {
	if src.DisplayStart != nil && now.Before(*src.DisplayStart) {
		return emError(403, "episode_not_displayed_yet", ErrEventMissionDenied)
	}
	if src.DisplayEnd != nil && now.After(*src.DisplayEnd) {
		return emError(403, "episode_display_ended", ErrEventMissionDenied)
	}
	if !src.StoryDisplayStart.IsZero() && now.Before(src.StoryDisplayStart) {
		return emError(403, "story_not_displayed_yet", ErrEventMissionDenied)
	}
	if !src.StoryDisplayEnd.IsZero() && now.After(src.StoryDisplayEnd) {
		return emError(403, "story_display_ended", ErrEventMissionDenied)
	}
	return nil
}

/////////////////// Episode Details and State ///////////////////

// GetEpisodeDetails builds EpisodeResult for a known episode master id.
func (s *Service) GetEpisodeDetails(ctx context.Context, episodeMasterID int64) (*protocol.EpisodeResult, error) {
	_ = ctx
	if episodeMasterID <= 0 {
		return nil, emError(400, "invalid_episode_master_id", ErrEventMissionInvalid)
	}
	src, err := s.findEpisodeSource(episodeMasterID)
	if err != nil {
		return nil, err
	}
	return &protocol.EpisodeResult{
		EpisodeTitle:             src.Title,
		StoryType:                src.StoryType,
		EpisodeOrder:             src.Order,
		EpisodeDetailAssetSource: s.episodeSceneAssetSource(episodeMasterID),
	}, nil
}

func (s *Service) completeEpisodeRow(ctx context.Context, db *gorm.DB, userID, episodeMasterID int64, nowMs int64) (*emEpisodeStateRow, bool, error) {
	var row emEpisodeStateRow
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("user_id, episode_master_id, status, has_read_all, first_read_at, completed_at, reward_claimed_at").
		Where("user_id = ? AND episode_master_id = ?", userID, episodeMasterID).First(&row).Error
	if err == nil {
		if row.Status >= 2 {
			return &row, false, nil
		}
		if row.FirstReadAt == nil {
			row.FirstReadAt = &nowMs
		}
		if row.CompletedAt == nil {
			row.CompletedAt = &nowMs
		}
		if err := db.WithContext(ctx).Exec(
			`UPDATE story_episode_states SET status = 2, first_read_at = ?, completed_at = ?, updated_at = ?, revision = revision + 1
			 WHERE user_id = ? AND episode_master_id = ?`,
			row.FirstReadAt, row.CompletedAt, nowMs, userID, episodeMasterID,
		).Error; err != nil {
			return nil, false, err
		}
		row.Status = 2
		return &row, true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	row = emEpisodeStateRow{
		UserID:          userID,
		EpisodeMasterID: episodeMasterID,
		Status:          2,
		FirstReadAt:     &nowMs,
		CompletedAt:     &nowMs,
	}
	if err := db.WithContext(ctx).Exec(
		`INSERT INTO story_episode_states (user_id, episode_master_id, status, last_section, has_read_all, first_read_at, completed_at, updated_at, revision)
		 VALUES (?, ?, 2, 0, false, ?, ?, ?, 1)`,
		userID, episodeMasterID, nowMs, nowMs, nowMs,
	).Error; err != nil {
		return nil, false, err
	}
	return &row, true, nil
}

func (s *Service) markEpisodeRewardClaimed(ctx context.Context, db *gorm.DB, userID, episodeMasterID int64, nowMs int64) error {
	return db.WithContext(ctx).Exec(
		`UPDATE story_episode_states SET reward_claimed_at = COALESCE(reward_claimed_at, ?), updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND episode_master_id = ?`,
		nowMs, nowMs, userID, episodeMasterID,
	).Error
}

func (s *Service) markCharacterEpisodeRead(ctx context.Context, db *gorm.DB, userID int64, src *emEpisodeSource, nowMs int64) (*protocol.Character, error) {
	if src.Kind != emEpisodeKindCharacter {
		return nil, nil
	}
	order := int32(src.CharacterEpisodeOrder)
	var row struct {
		ID                int64  `gorm:"column:id"`
		ProtocolObjectID  int64  `gorm:"column:protocol_object_id"`
		CharacterMasterID int64  `gorm:"column:character_master_id"`
		Level             int32  `gorm:"column:level"`
		Experience        int64  `gorm:"column:experience"`
		BloomLevel        int32  `gorm:"column:bloom_level"`
		AwakeningLevel    int32  `gorm:"column:awakening_level"`
		TalentStage       int32  `gorm:"column:talent_stage"`
		SenseLevel        int32  `gorm:"column:sense_level"`
		ReleasedOrder     int32  `gorm:"column:released_episode_order"`
		ReadOrder         int32  `gorm:"column:read_episode_order"`
		DisplayAwaken     bool   `gorm:"column:display_awakening_status"`
		SecondaryCharBase *int64 `gorm:"column:secondary_character_base_id"`
		SecondarySense    int32  `gorm:"column:secondary_sense_level"`
		SelectionType     int32  `gorm:"column:selection_type"`
		Favorite          bool   `gorm:"column:favorite"`
	}
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Raw(
		`SELECT id, protocol_object_id, character_master_id, level, experience, bloom_level, awakening_level, talent_stage,
		        sense_level, released_episode_order, read_episode_order, display_awakening_status,
		        secondary_character_base_id, secondary_sense_level, selection_type, favorite
		 FROM character_instances WHERE user_id = ? AND character_master_id = ? LIMIT 1`,
		userID, src.CharacterMasterID,
	).Scan(&row).Error
	if err != nil || row.ID == 0 {
		return nil, emError(404, "character_episode_character_not_found", ErrEventMissionNotFound)
	}
	if row.ReleasedOrder < order {
		return nil, emError(403, "character_episode_not_released", ErrEventMissionDenied)
	}
	newRead := row.ReadOrder
	if order > newRead {
		newRead = order
	}
	if err := db.WithContext(ctx).Exec(
		`UPDATE character_instances SET read_episode_order = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
		newRead, nowMs, row.ID,
	).Error; err != nil {
		return nil, err
	}
	talent := row.TalentStage
	if row.BloomLevel > talent {
		talent = row.BloomLevel
	}
	return &protocol.Character{
		Id:                       objIDOrID(row.ProtocolObjectID, row.ID),
		CharacterMasterId:        row.CharacterMasterID,
		Level:                    row.Level,
		CurrentExperience:        int32(row.Experience),
		TalentStage:              talent,
		AwakeningPhase:           row.AwakeningLevel,
		SenseLevel:               row.SenseLevel,
		ReadEpisodeOrder:         protocol.CharacterEpisodeOrder(newRead),
		ReleasedEpisodeOrder:     protocol.CharacterEpisodeOrder(row.ReleasedOrder),
		DisplayAwakeningStatus:   row.DisplayAwaken,
		SecondaryCharacterBaseId: row.SecondaryCharBase,
		SecondarySenseLevel:      row.SecondarySense,
		SelectionType:            protocol.CharacterSelectionTypes(row.SelectionType),
		IsFavorite:               row.Favorite,
	}, nil
}

/////////////////// Episode Read and Rewards ///////////////////

// ReadEpisode marks an episode read, granting first-read rewards and story read-all rewards (for ReadAll).
func (s *Service) ReadEpisode(ctx context.Context, userID, episodeMasterID int64, readAll bool) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	src, err := s.findEpisodeSource(episodeMasterID)
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	nowMs := now.UnixMilli()
	if err := s.checkEpisodeAccess(src, now); err != nil {
		return nil, err
	}
	inEventTerm := (src.StoryDisplayStart.IsZero() || !now.Before(src.StoryDisplayStart)) &&
		(src.StoryDisplayEnd.IsZero() || !now.After(src.StoryDisplayEnd))

	normalGrants := make([]emRewardGrant, 0)
	for _, rw := range s.episodePackageRewards(src.RewardPackageID) {
		if rw.allRead || (rw.onlyEvent && !inEventTerm) {
			continue
		}
		normalGrants = append(normalGrants, rw.grant)
	}

	storyEpisodeIDs := []int64{episodeMasterID}
	var allReadGrants []emRewardGrant
	if readAll && (src.Kind == emEpisodeKindStandard || src.Kind == emEpisodeKindStoryEvent) && src.StoryMasterID > 0 {
		type epEntry struct {
			id    int64
			order int32
			pkgID int64
		}
		entries := make([]epEntry, 0)
		seen := make(map[int64]bool)
		md := s.d.MasterData.Current()
		if md.EpisodeMaster != nil {
			for _, e := range md.EpisodeMaster.All() {
				if e.StoryMasterId == src.StoryMasterID && e.Id > 0 && !seen[e.Id] {
					seen[e.Id] = true
					entries = append(entries, epEntry{id: e.Id, order: e.Order, pkgID: e.EpisodeRewardPackageMasterId})
				}
			}
		}
		if md.StoryEventEpisodeMaster != nil {
			for _, e := range md.StoryEventEpisodeMaster.All() {
				if e.StoryMasterId == src.StoryMasterID && e.Id > 0 && !seen[e.Id] {
					seen[e.Id] = true
					entries = append(entries, epEntry{id: e.Id, order: e.Order, pkgID: e.EpisodeRewardPackageMasterId})
				}
			}
		}
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].order != entries[j].order {
				return entries[i].order < entries[j].order
			}
			return entries[i].id < entries[j].id
		})
		storyEpisodeIDs = storyEpisodeIDs[:0]
		seenPkg := make(map[int64]bool)
		for _, e := range entries {
			storyEpisodeIDs = append(storyEpisodeIDs, e.id)
			if e.pkgID > 0 && !seenPkg[e.pkgID] {
				seenPkg[e.pkgID] = true
				for _, rw := range s.episodePackageRewards(e.pkgID) {
					if rw.allRead && (!rw.onlyEvent || inEventTerm) {
						allReadGrants = append(allReadGrants, rw.grant)
					}
				}
			}
		}
	}

	err = dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		_, firstCompleted, err := s.completeEpisodeRow(ctx, tx, userID, episodeMasterID, nowMs)
		if err != nil {
			return err
		}
		charUpdate, err := s.markCharacterEpisodeRead(ctx, tx, userID, src, nowMs)
		if err != nil {
			return err
		}
		acc := newEMGrantAccumulator()
		if firstCompleted {
			if err := s.grantRewards(ctx, tx, userID, normalGrants, acc); err != nil {
				return err
			}
			if len(normalGrants) > 0 {
				if err := s.markEpisodeRewardClaimed(ctx, tx, userID, episodeMasterID, nowMs); err != nil {
					return err
				}
			}
		}
		if readAll {
			wasReadAll, err := s.applyEpisodeReadAllFlag(ctx, tx, userID, episodeMasterID, nowMs)
			if err != nil {
				return err
			}
			var readAllCount int64
			if len(storyEpisodeIDs) > 0 {
				if err := tx.Raw(
					`SELECT count(*) FROM story_episode_states WHERE user_id = ? AND episode_master_id IN ? AND has_read_all = true`,
					userID, storyEpisodeIDs,
				).Scan(&readAllCount).Error; err != nil {
					return err
				}
			}
			if !wasReadAll && readAllCount == int64(len(storyEpisodeIDs)) && len(allReadGrants) > 0 {
				if err := s.grantRewards(ctx, tx, userID, allReadGrants, acc); err != nil {
					return err
				}
				if err := tx.Exec(
					`UPDATE story_episode_states SET read_all_reward_claimed_at = COALESCE(read_all_reward_claimed_at, ?), updated_at = ?, revision = revision + 1
					 WHERE user_id = ? AND episode_master_id = ?`,
					nowMs, nowMs, userID, episodeMasterID,
				).Error; err != nil {
					return err
				}
			}
		}
		s.currencyUpdates(ctx, tx, userID, acc)
		res.Payload = acc.receivedThings()
		hasReadAll := readAll
		if !hasReadAll {
			_ = tx.Raw(`SELECT has_read_all FROM story_episode_states WHERE user_id = ? AND episode_master_id = ?`, userID, episodeMasterID).Scan(&hasReadAll).Error
		}
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.Episode{
			EpisodeMasterId: episodeMasterID,
			HasReadAll:      hasReadAll,
		}})
		if charUpdate != nil {
			res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: charUpdate})
		}
		res.Updates = append(res.Updates, acc.updates...)
		if firstCompleted {
			progressMap := make(map[int64]int64)
			if src.StoryType == protocol.StoryTypes_Main {
				progressMap[1] = 1
			}
			if src.Kind == emEpisodeKindSpot {
				progressMap[23] = 1
				progressMap[2900] = 1
			}
			if len(progressMap) > 0 {
				mUpdates, mEffects, err := s.incrementMissionProgress(ctx, tx, userID, progressMap, nowMs)
				if err != nil {
					return err
				}
				res.Updates = append(res.Updates, mUpdates...)
				res.Effects = append(res.Effects, mEffects...)
			}
			if src.StoryType == protocol.StoryTypes_Main {
				md := s.d.MasterData.Current()
				additionalProgress := make(map[int64]int64)
				if missionOne, ok := s.findMissionMaster(1); ok &&
					missionOne.MissionCategory == protocol.MissionCategories_Beginner &&
					emMissionIsActive(*missionOne, now) {
					var completedInDay, completedBeginner int64
					if err := tx.Raw(
						`SELECT COUNT(*) FROM mission_progress
						 WHERE user_id = ? AND mission_master_id BETWEEN 1 AND 5 AND period_key = 'permanent'
						   AND (status >= 2 OR claimed_at IS NOT NULL)`,
						userID,
					).Scan(&completedInDay).Error; err != nil {
						return err
					}
					if err := tx.Raw(
						`SELECT COUNT(DISTINCT mission_master_id) FROM mission_progress
						 WHERE user_id = ? AND mission_master_id BETWEEN 1 AND 41 AND period_key = 'permanent'
						   AND (status >= 2 OR claimed_at IS NOT NULL)`,
						userID,
					).Scan(&completedBeginner).Error; err != nil {
						return err
					}
					additionalProgress[6] = completedInDay
					additionalProgress[42] = completedBeginner
				}

				if md != nil && md.StoryMaster != nil {
					if story, ok := md.StoryMaster.Find(src.StoryMasterID); ok &&
						story.CompanyMasterId != nil && story.ChapterOrder == 1 {
						theaterMissionID := int64(0)
						switch *story.CompanyMasterId {
						case 1:
							theaterMissionID = 110
						case 2:
							theaterMissionID = 210
						case 3:
							theaterMissionID = 310
						case 4:
							theaterMissionID = 410
						}
						if theaterMissionID > 0 {
							episodeIDs := make([]int64, 0)
							if md.EpisodeMaster != nil {
								for _, episode := range md.EpisodeMaster.All() {
									if episode.Id > 0 && episode.StoryMasterId == src.StoryMasterID {
										episodeIDs = append(episodeIDs, episode.Id)
									}
								}
							}
							var completedEpisodes int64
							if len(episodeIDs) > 0 {
								if err := tx.Raw(
									`SELECT COUNT(*) FROM story_episode_states
									 WHERE user_id = ? AND episode_master_id IN ? AND status >= 2`,
									userID, episodeIDs,
								).Scan(&completedEpisodes).Error; err != nil {
									return err
								}
							}
							additionalProgress[theaterMissionID] = completedEpisodes
						}
					}
				}

				if len(additionalProgress) > 0 {
					aUpdates, aEffects, err := s.ReconcileMissionProgress(
						ctx, tx, userID, additionalProgress, nowMs,
					)
					if err != nil {
						return err
					}
					res.Updates = append(res.Updates, aUpdates...)
					res.Effects = append(res.Effects, aEffects...)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) applyEpisodeReadAllFlag(ctx context.Context, db *gorm.DB, userID, episodeMasterID int64, nowMs int64) (bool, error) {
	var row emEpisodeStateRow
	err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("user_id, episode_master_id, status, has_read_all").
		Where("user_id = ? AND episode_master_id = ?", userID, episodeMasterID).First(&row).Error
	if err != nil {
		return false, err
	}
	if row.HasReadAll {
		return true, nil
	}
	if err := db.WithContext(ctx).Exec(
		`UPDATE story_episode_states SET has_read_all = true, read_all_at = COALESCE(read_all_at, ?), updated_at = ?, revision = revision + 1
		 WHERE user_id = ? AND episode_master_id = ?`,
		nowMs, nowMs, userID, episodeMasterID,
	).Error; err != nil {
		return false, err
	}
	return false, nil
}

func (s *Service) incrementMissionProgress(ctx context.Context, db *gorm.DB, userID int64, increments map[int64]int64, nowMs int64) ([]protocol.IDataObjectUnion, []protocol.INotificationObjectUnion, error) {
	rows, err := s.loadMissionRows(ctx, db, userID, false)
	if err != nil {
		return nil, nil, err
	}
	cur := make(map[int64]int64, len(increments))
	now := s.nowTime()
	for _, r := range rows {
		m, ok := s.findMissionMaster(r.MissionMasterID)
		if !ok {
			continue
		}
		if _, needed := increments[r.MissionMasterID]; needed && r.PeriodKey == emMissionPeriodKey(*m, now) {
			cur[r.MissionMasterID] = r.Progress
		}
	}
	for id, inc := range increments {
		cur[id] += inc
	}
	return s.ReconcileMissionProgress(ctx, db, userID, cur, nowMs)
}
