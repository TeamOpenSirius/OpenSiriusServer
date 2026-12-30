package gacha

import (
	"context"
	"math"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Available Gachas ///////////////////

// GetAvailableGachas returns currently available gacha banners from master data.
func (s *Service) GetAvailableGachas(ctx context.Context, userID int64) []*protocol.GachaInfoResult {
	md := s.MasterData.Current()
	if md == nil || md.GachaMaster == nil {
		return []*protocol.GachaInfoResult{}
	}
	now := s.nowUTC()
	nowMs := now.UnixMilli()
	periodKey := gachaDailyPeriodKey(now)
	activeMasters := make(map[int64]*protocol.GachaMaster)
	all := md.GachaMaster.All()
	for i := range all {
		master := &all[i]
		if master.Id > 0 && gachaMasterDateActive(master, now) {
			activeMasters[master.Id] = master
		}
	}

	groupedIDs, currentStepIDs := s.gachaCurrentStepMasters(ctx, userID, md, activeMasters)
	out := make([]*protocol.GachaInfoResult, 0, len(activeMasters))
	ids := make([]int64, 0, len(activeMasters))
	for id := range activeMasters {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		master := activeMasters[id]
		if groupedIDs[id] && !currentStepIDs[id] {
			continue
		}
		available, err := s.gachaMasterAvailable(ctx, userID, md, master, nowMs)
		if err != nil || !available {
			continue
		}
		rollLimits := make([]*protocol.GachaRollLimit, 0)
		for _, detail := range master.GachaDetails {
			if detail == nil || detail.Id <= 0 ||
				(detail.DailyRollLimit == nil || *detail.DailyRollLimit <= 0) &&
					(detail.OverallRollLimit == nil || *detail.OverallRollLimit <= 0) {
				continue
			}
			left := int32(math.MaxInt32)
			if detail.DailyRollLimit != nil && *detail.DailyRollLimit > 0 {
				daily, err := s.gachaDailyRollCount(ctx, userID, detail.Id, periodKey)
				if err == nil {
					left = minInt32(left, clampInt32(int64(*detail.DailyRollLimit)-daily))
				}
			}
			if detail.OverallRollLimit != nil && *detail.OverallRollLimit > 0 {
				overall, err := s.gachaOverallRollCount(ctx, userID, detail.Id)
				if err == nil {
					left = minInt32(left, clampInt32(int64(*detail.OverallRollLimit)-overall))
				}
			}
			rollLimits = append(rollLimits, &protocol.GachaRollLimit{
				GachaDetailMasterId: detail.Id,
				RollLeft:            left,
			})
		}
		sort.Slice(rollLimits, func(i, j int) bool {
			return rollLimits[i].GachaDetailMasterId < rollLimits[j].GachaDetailMasterId
		})
		normalFlags := gachaNormalEmissionFlags(master, md)
		fixedFlags := gachaFixedEmissionFlags(md, master, normalFlags)
		out = append(out, &protocol.GachaInfoResult{
			Id:                  master.Id,
			RollLimits:          rollLimits,
			NormalEmissionFlags: normalFlags,
			FixedEmissionFlags:  fixedFlags,
		})
	}
	return out
}

/////////////////// Character And Poster Lineups ///////////////////

// GetGachaCharacterLineup builds the real probability lineup for a gacha banner.
func (s *Service) GetGachaCharacterLineup(
	ctx context.Context,
	userID, gachaMasterID int64,
) (*protocol.CharacterLineupResult, error) {
	catalog, err := s.requireGachaCatalog(ctx, userID, gachaMasterID)
	if err != nil {
		return nil, err
	}
	hasCharacter := false
	for _, candidate := range catalog.Candidates {
		if candidate.Type == protocol.ThingTypes_Character {
			hasCharacter = true
			break
		}
	}
	if !hasCharacter {
		return nil, &GachaRejectedError{Reason: "character_lineup_missing", StatusCode: 400}
	}
	normal, err := gachaCreateProbabilityDistribution(catalog, false)
	if err != nil {
		return nil, err
	}
	fixed, err := gachaCreateProbabilityDistribution(catalog, true)
	if err != nil {
		return nil, err
	}
	normal = filterGachaDistributionByType(normal, protocol.ThingTypes_Character)
	fixed = filterGachaDistributionByType(fixed, protocol.ThingTypes_Character)
	return &protocol.CharacterLineupResult{
		NormalProbabilities: gachaCharacterRarityProbabilities(normal),
		FixedProbabilities:  gachaCharacterRarityProbabilities(fixed),
		NormalLineupItems:   gachaLineupItemProbabilities(normal),
		FixedLineupItems:    gachaLineupItemProbabilities(fixed),
	}, nil
}

// GetGachaPosterLineup builds the real probability lineup for a gacha banner.
func (s *Service) GetGachaPosterLineup(
	ctx context.Context,
	userID, gachaMasterID int64,
) (*protocol.PosterLineupResult, error) {
	catalog, err := s.requireGachaCatalog(ctx, userID, gachaMasterID)
	if err != nil {
		return nil, err
	}
	hasPoster := false
	for _, candidate := range catalog.Candidates {
		if candidate.Type == protocol.ThingTypes_Poster {
			hasPoster = true
			break
		}
	}
	if !hasPoster {
		return nil, &GachaRejectedError{Reason: "poster_lineup_missing", StatusCode: 400}
	}
	normal, err := gachaCreateProbabilityDistribution(catalog, false)
	if err != nil {
		return nil, err
	}
	fixed, err := gachaCreateProbabilityDistribution(catalog, true)
	if err != nil {
		return nil, err
	}
	normal = filterGachaDistributionByType(normal, protocol.ThingTypes_Poster)
	fixed = filterGachaDistributionByType(fixed, protocol.ThingTypes_Poster)
	return &protocol.PosterLineupResult{
		NormalProbabilities: gachaPosterRarityProbabilities(normal),
		FixedProbabilities:  gachaPosterRarityProbabilities(fixed),
		NormalLineupItems:   gachaLineupItemProbabilities(normal),
		FixedLineupItems:    gachaLineupItemProbabilities(fixed),
	}, nil
}
