package gacha

import (
	"math"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Probability Distribution ///////////////////

func gachaBaseRarityProbability(
	master *protocol.GachaMaster,
	cardType protocol.GachaCardTypes,
	rarity int,
) float64 {
	doubled := gachaIsHighestRarityRateDoubled(master)
	switch cardType {
	case protocol.GachaCardTypes_Character:
		if doubled {
			switch rarity {
			case 2:
				return 70
			case 3:
				return 20
			case 4:
				return 10
			}
		}
		switch rarity {
		case 2:
			return 75
		case 3:
			return 20
		case 4:
			return 5
		}
	case protocol.GachaCardTypes_Poster:
		if doubled {
			switch rarity {
			case 2:
				return 76
			case 3:
				return 16
			case 4:
				return 8
			}
		}
		switch rarity {
		case 2:
			return 80
		case 3:
			return 16
		case 4:
			return 4
		}
	}
	return 0
}

func gachaPickupProbability(cardType protocol.GachaCardTypes) float64 {
	switch cardType {
	case protocol.GachaCardTypes_Character:
		return 1.5
	case protocol.GachaCardTypes_Poster:
		return 1.2
	default:
		return 0
	}
}

// gachaCreateProbabilityDistribution builds normalized per-thing probabilities.
func gachaCreateProbabilityDistribution(
	catalog *gachaCatalog,
	guaranteed bool,
) ([]gachaCandidateProbability, error) {
	candidates := catalog.Candidates
	if guaranteed {
		candidates = gachaResolveFixedCandidates(catalog, candidates)
		if catalog.Master.GachaType == protocol.GachaTypes_Rare4Fixed ||
			catalog.Master.GachaType == protocol.GachaTypes_NotPossessedRare4Fixed {
			rare4 := make([]gachaCandidate, 0)
			for _, candidate := range candidates {
				if candidate.Rarity == 4 {
					rare4 = append(rare4, candidate)
				}
			}
			if len(rare4) > 0 {
				candidates = rare4
			}
		}
	}
	if len(candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_probability", StatusCode: 400}
	}
	if catalog.Master.CardType != protocol.GachaCardTypes_Character &&
		catalog.Master.CardType != protocol.GachaCardTypes_Poster {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_card_type", StatusCode: 400}
	}
	groups := make(map[int][]gachaCandidate)
	rarityProbability := make(map[int]float64)
	for _, candidate := range candidates {
		groups[candidate.Rarity] = append(groups[candidate.Rarity], candidate)
		rarityProbability[candidate.Rarity] = gachaBaseRarityProbability(
			catalog.Master,
			catalog.Master.CardType,
			candidate.Rarity,
		)
	}
	if guaranteed && len(rarityProbability) > 0 {
		sum := 0.0
		minimumRarity := math.MaxInt
		for rarity, probability := range rarityProbability {
			sum += probability
			if rarity < minimumRarity {
				minimumRarity = rarity
			}
		}
		if missing := math.Max(0, 100-sum); missing > 0 {
			rarityProbability[minimumRarity] += missing
		}
	}
	rawWeights := make(map[int64]float64, len(candidates))
	byThingID := make(map[int64]gachaCandidate, len(candidates))
	for rarity, group := range groups {
		probability := rarityProbability[rarity]
		pickupCandidates := make([]gachaCandidate, 0)
		ordinaryCandidates := make([]gachaCandidate, 0)
		for _, candidate := range group {
			byThingID[candidate.GachaThingID] = candidate
			if gachaIsPickup(catalog, candidate) {
				pickupCandidates = append(pickupCandidates, candidate)
			} else {
				ordinaryCandidates = append(ordinaryCandidates, candidate)
			}
		}
		pickupProbability := 0.0
		if rarity == 4 && len(pickupCandidates) > 0 {
			pickupProbability = math.Min(
				probability,
				gachaPickupProbability(catalog.Master.CardType),
			)
		}
		ordinaryProbability := probability - pickupProbability
		if len(pickupCandidates) > 0 {
			weight := pickupProbability / float64(len(pickupCandidates))
			if len(ordinaryCandidates) == 0 {
				weight = probability / float64(len(pickupCandidates))
			}
			for _, candidate := range pickupCandidates {
				rawWeights[candidate.GachaThingID] = weight
			}
		}
		if len(ordinaryCandidates) > 0 {
			weight := ordinaryProbability / float64(len(ordinaryCandidates))
			for _, candidate := range ordinaryCandidates {
				rawWeights[candidate.GachaThingID] = weight
			}
		}
	}
	totalWeight := 0.0
	for _, weight := range rawWeights {
		totalWeight += weight
	}
	if totalWeight <= 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_probability", StatusCode: 400}
	}
	out := make([]gachaCandidateProbability, 0, len(rawWeights))
	for id, weight := range rawWeights {
		out = append(out, gachaCandidateProbability{
			Candidate:   byThingID[id],
			Probability: weight * 100 / totalWeight,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Candidate.GachaThingID < out[j].Candidate.GachaThingID
	})
	return out, nil
}

func gachaDrawCandidateFromDistribution(
	distribution []gachaCandidateProbability,
) gachaCandidate {
	roll := randomUnitFloat() * 100
	cumulative := 0.0
	for _, entry := range distribution {
		cumulative += entry.Probability
		if roll < cumulative {
			return entry.Candidate
		}
	}
	return distribution[len(distribution)-1].Candidate
}

// gachaDrawCandidates selects the complete result set for one gacha draw.
func gachaDrawCandidates(
	catalog *gachaCatalog,
	detail *protocol.GachaDetailMaster,
	currentRollCount int64,
) ([]gachaDrawCandidate, error) {
	prizeCount := int(detail.PrizeCount)
	if prizeCount <= 0 || len(catalog.Candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_lineup", StatusCode: 400}
	}
	if catalog.PickupSelection != nil {
		selectedCount := len(catalog.SelectedThings)
		minimum := int(catalog.PickupSelection.MinSelectCount)
		maximum := int(catalog.PickupSelection.MaxSelectCount)
		if minimum <= 0 || maximum < minimum || selectedCount < minimum || selectedCount > maximum {
			return nil, &GachaRejectedError{Reason: "pickup_selection_required", StatusCode: 400}
		}
		for selectedID := range catalog.SelectedThings {
			found := false
			for _, candidate := range catalog.Candidates {
				if candidate.GachaThingID == selectedID {
					found = true
					break
				}
			}
			if !found {
				return nil, &GachaRejectedError{Reason: "pickup_selection_required", StatusCode: 400}
			}
		}
	}
	fixedCount := int(detail.FixedPrizeCount)
	if fixedCount == 0 && prizeCount == 1 && gachaForcesSingleGuarantee(catalog.Master) {
		fixedCount = 1
	}
	if fixedCount < 0 {
		fixedCount = 0
	}
	if fixedCount > prizeCount {
		fixedCount = prizeCount
	}
	normal, err := gachaCreateProbabilityDistribution(catalog, false)
	if err != nil {
		return nil, err
	}
	fixed, err := gachaCreateProbabilityDistribution(catalog, true)
	if err != nil {
		return nil, err
	}
	drawn := make([]gachaDrawCandidate, 0, prizeCount)
	for index := 0; index < prizeCount; index++ {
		isGuaranteed := index >= prizeCount-fixedCount
		distribution := normal
		if isGuaranteed {
			distribution = fixed
		}
		candidate := gachaDrawCandidateFromDistribution(distribution)
		if gachaIsPickup(catalog, candidate) && candidate.PickupOrder == nil {
			zero := int32(0)
			candidate.PickupOrder = &zero
		}
		drawn = append(drawn, gachaDrawCandidate{
			Candidate:    candidate,
			IsGuaranteed: isGuaranteed,
		})
	}
	cycleRollCount := currentRollCount % gachaPickupGuaranteeRollCount
	if cycleRollCount+int64(prizeCount) >= gachaPickupGuaranteeRollCount {
		pickupCandidates := gachaResolvePickupGuaranteeCandidates(catalog)
		if len(pickupCandidates) > 0 {
			candidate := pickupCandidates[randomIndex(len(pickupCandidates))]
			if candidate.PickupOrder == nil {
				zero := int32(0)
				candidate.PickupOrder = &zero
			}
			drawn[len(drawn)-1] = gachaDrawCandidate{
				Candidate:    candidate,
				IsGuaranteed: true,
			}
		}
	}
	return drawn, nil
}

/////////////////// Lineup Probability Views ///////////////////

func gachaResolvePickupGuaranteeCandidates(catalog *gachaCatalog) []gachaCandidate {
	pickupCandidates := make([]gachaCandidate, 0)
	if len(catalog.SelectedThings) > 0 {
		for _, candidate := range catalog.Candidates {
			if _, selected := catalog.SelectedThings[candidate.GachaThingID]; selected {
				pickupCandidates = append(pickupCandidates, candidate)
			}
		}
	} else {
		for _, candidate := range catalog.Candidates {
			if candidate.PickupOrder != nil {
				pickupCandidates = append(pickupCandidates, candidate)
			}
		}
	}
	if catalog.Master.GachaType == protocol.GachaTypes_Pickup &&
		catalog.Master.CardType == protocol.GachaCardTypes_Character {
		fesCandidates := make([]gachaCandidate, 0)
		for _, candidate := range catalog.Candidates {
			if candidate.Type == protocol.ThingTypes_Character && candidate.IsFes {
				fesCandidates = append(fesCandidates, candidate)
			}
		}
		if len(fesCandidates) > 0 {
			filtered := make([]gachaCandidate, 0)
			for _, candidate := range pickupCandidates {
				if candidate.IsFes {
					filtered = append(filtered, candidate)
				}
			}
			if len(filtered) == 0 {
				filtered = fesCandidates
			}
			pickupCandidates = filtered
		}
	}
	if len(pickupCandidates) == 0 {
		return nil
	}
	maxRarity := 0
	for _, candidate := range pickupCandidates {
		if candidate.Rarity > maxRarity {
			maxRarity = candidate.Rarity
		}
	}
	out := make([]gachaCandidate, 0, len(pickupCandidates))
	for _, candidate := range pickupCandidates {
		if candidate.Rarity == maxRarity {
			out = append(out, candidate)
		}
	}
	return out
}

func filterGachaDistributionByType(
	distribution []gachaCandidateProbability,
	thingType protocol.ThingTypes,
) []gachaCandidateProbability {
	out := make([]gachaCandidateProbability, 0, len(distribution))
	for _, entry := range distribution {
		if entry.Candidate.Type == thingType {
			out = append(out, entry)
		}
	}
	return out
}

func gachaCharacterRarityProbabilities(
	distribution []gachaCandidateProbability,
) []*protocol.CharacterRarityProbability {
	grouped := make(map[protocol.CharacterRarities]float64)
	for _, entry := range distribution {
		grouped[protocol.CharacterRarities(entry.Candidate.Rarity)] += entry.Probability
	}
	rarities := make([]protocol.CharacterRarities, 0, len(grouped))
	for rarity := range grouped {
		rarities = append(rarities, rarity)
	}
	sort.Slice(rarities, func(i, j int) bool { return rarities[i] < rarities[j] })
	out := make([]*protocol.CharacterRarityProbability, 0, len(rarities))
	for _, rarity := range rarities {
		out = append(out, &protocol.CharacterRarityProbability{
			Rarity:      rarity,
			Probability: grouped[rarity] / 100,
		})
	}
	return out
}

func gachaPosterRarityProbabilities(
	distribution []gachaCandidateProbability,
) []*protocol.PosterRarityProbability {
	grouped := make(map[protocol.PossessionRarities]float64)
	for _, entry := range distribution {
		grouped[protocol.PossessionRarities(entry.Candidate.Rarity-1)] += entry.Probability
	}
	rarities := make([]protocol.PossessionRarities, 0, len(grouped))
	for rarity := range grouped {
		rarities = append(rarities, rarity)
	}
	sort.Slice(rarities, func(i, j int) bool { return rarities[i] < rarities[j] })
	out := make([]*protocol.PosterRarityProbability, 0, len(rarities))
	for _, rarity := range rarities {
		out = append(out, &protocol.PosterRarityProbability{
			Rarity:      rarity,
			Probability: grouped[rarity] / 100,
		})
	}
	return out
}

func gachaLineupItemProbabilities(
	distribution []gachaCandidateProbability,
) []*protocol.GachaLineupItemProbability {
	items := make([]*protocol.GachaLineupItemProbability, 0, len(distribution))
	for _, entry := range distribution {
		items = append(items, &protocol.GachaLineupItemProbability{
			Id:          entry.Candidate.GachaThingID,
			Probability: entry.Probability / 100,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Id < items[j].Id })
	return items
}
