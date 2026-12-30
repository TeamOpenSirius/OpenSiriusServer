package gacha

import (
	"context"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Catalog Lookup ///////////////////

func findGachaDetail(
	md *protocol.MasterDatabase,
	detailID int64,
) (*protocol.GachaMaster, *protocol.GachaDetailMaster, bool) {
	if md == nil || md.GachaMaster == nil {
		return nil, nil, false
	}
	for _, master := range md.GachaMaster.All() {
		for _, detail := range master.GachaDetails {
			if detail != nil && detail.Id == detailID {
				copy := master
				return &copy, detail, true
			}
		}
	}
	return nil, nil, false
}

// gachaRequirePickupSelection validates and resolves one pickup-selection configuration.
func gachaRequirePickupSelection(
	md *protocol.MasterDatabase,
	gachaMasterID int64,
) (*protocol.GachaMaster, *protocol.PickupSelectionGachaMaster, error) {
	if gachaMasterID <= 0 {
		return nil, nil, &GachaRejectedError{Reason: "invalid_gacha_master", StatusCode: 400}
	}
	if md == nil || md.GachaMaster == nil {
		return nil, nil, &GachaRejectedError{Reason: "gacha_master_not_found", StatusCode: 400}
	}
	master, ok := md.GachaMaster.Find(gachaMasterID)
	if !ok || master.Id <= 0 {
		return nil, nil, &GachaRejectedError{Reason: "gacha_master_not_found", StatusCode: 400}
	}
	if master.GachaType != protocol.GachaTypes_PickupSelection {
		return nil, nil, &GachaRejectedError{Reason: "gacha_not_pickup_selection", StatusCode: 400}
	}
	configs := make([]*protocol.PickupSelectionGachaMaster, 0)
	if md.PickupSelectionGachaMaster != nil {
		for _, config := range md.PickupSelectionGachaMaster.All() {
			if config.GachaMasterId == gachaMasterID {
				copy := config
				configs = append(configs, &copy)
			}
		}
	}
	if len(configs) != 1 {
		return nil, nil, &GachaRejectedError{Reason: "pickup_selection_config_not_found", StatusCode: 400}
	}
	return &master, configs[0], nil
}

// requireGachaCatalog builds the effective gacha lineup, exclusions, and pickup selections.
func (s *Service) requireGachaCatalog(
	ctx context.Context,
	userID, gachaMasterID int64,
) (*gachaCatalog, error) {
	if userID <= 0 || gachaMasterID <= 0 {
		return nil, &GachaRejectedError{Reason: "invalid_gacha_master", StatusCode: 400}
	}
	md := s.MasterData.Current()
	if md == nil || md.GachaMaster == nil {
		return nil, &GachaRejectedError{Reason: "gacha_master_not_found", StatusCode: 400}
	}
	master, ok := md.GachaMaster.Find(gachaMasterID)
	if !ok || master.Id <= 0 {
		return nil, &GachaRejectedError{Reason: "gacha_master_not_found", StatusCode: 400}
	}
	nowMs := s.nowUTC().UnixMilli()
	available, err := s.gachaMasterAvailable(ctx, userID, md, &master, nowMs)
	if err != nil {
		return nil, err
	}
	if !available {
		return nil, &GachaRejectedError{Reason: "gacha_not_available", StatusCode: 400}
	}
	candidates := make([]gachaCandidate, 0, len(master.Things))
	for _, thing := range master.Things {
		if thing == nil || thing.Id <= 0 || thing.ThingId <= 0 {
			continue
		}
		candidate, ok := gachaCandidateFromThing(md, thing)
		if ok {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 0 {
		return nil, &GachaRejectedError{Reason: "empty_gacha_lineup", StatusCode: 400}
	}
	normalFlags := gachaNormalEmissionFlags(&master, md)
	fixedFlags := gachaFixedEmissionFlags(md, &master, normalFlags)
	excluded, err := s.loadExcludedFixedThingMasterIDs(ctx, userID, &master)
	if err != nil {
		return nil, err
	}
	var pickupSelection *protocol.PickupSelectionGachaMaster
	selected := make(map[int64]struct{})
	if master.GachaType == protocol.GachaTypes_PickupSelection {
		_, config, err := gachaRequirePickupSelection(md, master.Id)
		if err != nil {
			return nil, err
		}
		pickupSelection = config
		raw, err := s.gachaStateJSON(ctx, userID, master.Id)
		if err != nil {
			return nil, err
		}
		for _, id := range gachaSelectedThingIDs(raw) {
			selected[id] = struct{}{}
		}
	}
	return &gachaCatalog{
		Master:          &master,
		Candidates:      candidates,
		FixedFlags:      fixedFlags,
		ExcludedFixed:   excluded,
		PickupSelection: pickupSelection,
		SelectedThings:  selected,
	}, nil
}

/////////////////// Candidate Construction ///////////////////

// gachaCandidateFromThing resolves rarity and pickup metadata for a master-backed thing.
func gachaCandidateFromThing(md *protocol.MasterDatabase, thing *protocol.GachaThing) (gachaCandidate, bool) {
	var rarity int
	var isFes bool
	switch thing.ThingType {
	case protocol.ThingTypes_Character:
		if md.CharacterMaster == nil {
			return gachaCandidate{}, false
		}
		master, ok := md.CharacterMaster.Find(thing.ThingId)
		if !ok {
			return gachaCandidate{}, false
		}
		switch master.Rarity {
		case protocol.CharacterRarities_Rare2:
			rarity = 2
		case protocol.CharacterRarities_Rare3:
			rarity = 3
		case protocol.CharacterRarities_Rare4:
			rarity = 4
		}
		isFes = strings.Contains(strings.ToLower(master.UnlockText), "ユメフェス")
	case protocol.ThingTypes_Poster:
		if md.PosterMaster == nil {
			return gachaCandidate{}, false
		}
		master, ok := md.PosterMaster.Find(thing.ThingId)
		if !ok {
			return gachaCandidate{}, false
		}
		switch master.Rarity {
		case protocol.PossessionRarities_R:
			rarity = 2
		case protocol.PossessionRarities_SR:
			rarity = 3
		case protocol.PossessionRarities_SSR:
			rarity = 4
		}
	default:
		return gachaCandidate{}, false
	}
	if rarity == 0 {
		return gachaCandidate{}, false
	}
	quantity := thing.ThingQuantity
	if quantity <= 0 {
		quantity = 1
	}
	var pickup *int32
	if thing.PickupOrder != nil {
		value := *thing.PickupOrder
		pickup = &value
	}
	return gachaCandidate{
		GachaThingID:  thing.Id,
		ThingMasterID: thing.ThingId,
		Type:          thing.ThingType,
		Quantity:      quantity,
		Rarity:        rarity,
		PickupOrder:   pickup,
		IsFes:         isFes,
	}, true
}

func (s *Service) loadExcludedFixedThingMasterIDs(
	ctx context.Context,
	userID int64,
	master *protocol.GachaMaster,
) (map[int64]struct{}, error) {
	out := make(map[int64]struct{})
	if master.GachaType != protocol.GachaTypes_NotPossessedRare4Fixed {
		return out, nil
	}
	var ids []int64
	var err error
	switch master.CardType {
	case protocol.GachaCardTypes_Character:
		err = s.DB.WithContext(ctx).Table("character_instances").
			Where("user_id = ?", userID).
			Distinct("character_master_id").
			Pluck("character_master_id", &ids).Error
	case protocol.GachaCardTypes_Poster:
		err = s.DB.WithContext(ctx).Table("poster_instances").
			Where("user_id = ?", userID).
			Distinct("poster_master_id").
			Pluck("poster_master_id", &ids).Error
	default:
		return nil, &GachaRejectedError{Reason: "invalid_gacha_card_type", StatusCode: 400}
	}
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out, nil
}

/////////////////// Emission Rules ///////////////////

func gachaNormalEmissionFlags(
	master *protocol.GachaMaster,
	md *protocol.MasterDatabase,
) protocol.GachaEmissionFlags {
	var flags protocol.GachaEmissionFlags
	for _, thing := range master.Things {
		if thing == nil || thing.ThingId <= 0 {
			continue
		}
		candidate, ok := gachaCandidateFromThing(md, thing)
		if !ok {
			continue
		}
		switch candidate.Rarity {
		case 2:
			flags |= protocol.GachaEmissionFlags_Rare2
		case 3:
			flags |= protocol.GachaEmissionFlags_Rare3
		case 4:
			flags |= protocol.GachaEmissionFlags_Rare4
		}
	}
	return flags
}

// gachaFixedEmissionFlags derives the rarities eligible for guaranteed slots.
func gachaFixedEmissionFlags(
	md *protocol.MasterDatabase,
	master *protocol.GachaMaster,
	normal protocol.GachaEmissionFlags,
) protocol.GachaEmissionFlags {
	includesRare2 := normal&protocol.GachaEmissionFlags_Rare2 != 0
	hasFixedDetail := false
	for _, detail := range master.GachaDetails {
		if detail != nil && detail.FixedPrizeCount > 0 {
			hasFixedDetail = true
			break
		}
	}
	if gachaIsHighestRarityFixed(master) || gachaIsStepFiveMaster(md, master.Id) {
		return normal & protocol.GachaEmissionFlags_Rare4
	}
	if includesRare2 && hasFixedDetail {
		return normal & (protocol.GachaEmissionFlags_Rare3 | protocol.GachaEmissionFlags_Rare4)
	}
	return normal
}

func gachaIsHighestRarityFixed(master *protocol.GachaMaster) bool {
	return master.GachaType == protocol.GachaTypes_Rare4Fixed ||
		master.GachaType == protocol.GachaTypes_NotPossessedRare4Fixed ||
		master.GachaType == protocol.GachaTypes_ReRoll
}

func gachaIsHighestRarityRateDoubled(master *protocol.GachaMaster) bool {
	return master.GachaType == protocol.GachaTypes_SpecialTicket &&
		strings.Contains(master.Name, "確率2倍")
}

func gachaForcesSingleGuarantee(master *protocol.GachaMaster) bool {
	return gachaIsHighestRarityFixed(master)
}

func gachaIsStepFiveMaster(md *protocol.MasterDatabase, gachaMasterID int64) bool {
	if md == nil || md.StepupGachaGroupMaster == nil {
		return false
	}
	for _, group := range md.StepupGachaGroupMaster.All() {
		for _, entry := range group.StepupGachas {
			if entry != nil && entry.Step == 5 && entry.GachaMasterId == gachaMasterID {
				return true
			}
		}
	}
	return false
}

func gachaIncludesRarity(flags protocol.GachaEmissionFlags, rarity int) bool {
	switch rarity {
	case 2:
		return flags&protocol.GachaEmissionFlags_Rare2 != 0
	case 3:
		return flags&protocol.GachaEmissionFlags_Rare3 != 0
	case 4:
		return flags&protocol.GachaEmissionFlags_Rare4 != 0
	default:
		return false
	}
}

func gachaIsPickup(catalog *gachaCatalog, candidate gachaCandidate) bool {
	if candidate.PickupOrder != nil {
		return true
	}
	_, ok := catalog.SelectedThings[candidate.GachaThingID]
	return ok
}

func gachaResolveFixedCandidates(
	catalog *gachaCatalog,
	candidates []gachaCandidate,
) []gachaCandidate {
	fixed := make([]gachaCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if !gachaIncludesRarity(catalog.FixedFlags, candidate.Rarity) {
			continue
		}
		if _, excluded := catalog.ExcludedFixed[candidate.ThingMasterID]; excluded {
			continue
		}
		if catalog.PickupSelection != nil && catalog.PickupSelection.FixedPrizePickupOnly {
			if _, selected := catalog.SelectedThings[candidate.GachaThingID]; !selected {
				continue
			}
		}
		fixed = append(fixed, candidate)
	}
	if len(fixed) == 0 && len(catalog.ExcludedFixed) > 0 {
		for _, candidate := range candidates {
			if gachaIncludesRarity(catalog.FixedFlags, candidate.Rarity) {
				fixed = append(fixed, candidate)
			}
		}
	}
	if len(fixed) == 0 {
		return append([]gachaCandidate(nil), candidates...)
	}
	return fixed
}
