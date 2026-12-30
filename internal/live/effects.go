package live

import (
	"math"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Live Effect Actor Context ///////////////////

// liveActorContext holds the character attributes needed to evaluate effect conditions and triggers.
type liveActorContext struct {
	ActorID                        int64
	CharacterMasterID              int64
	CharacterBaseMasterID          int64
	SecondaryCharacterBaseMasterID *int64
	CompanyMasterID                int64
	SecondaryCompanyMasterID       int64
	Attribute                      protocol.Attributes
	SecondaryAttribute             *protocol.Attributes
	SenseType                      protocol.SenseTypes
	Position                       int32
	AwakeningPhase                 int32
	TalentStage                    int32
	SenseLevel                     int32
}

func makeActorContext(md *protocol.MasterDatabase, actor *protocol.Actor, cm *protocol.CharacterMaster, senseType protocol.SenseTypes) liveActorContext {
	ctx := liveActorContext{
		ActorID:               actor.Id,
		CharacterMasterID:     actor.CharacterMasterId,
		CharacterBaseMasterID: actor.CharacterBaseMasterId,
		SenseType:             senseType,
		Position:              actor.Position,
		AwakeningPhase:        actor.AwakeningPhase,
		TalentStage:           actor.TalentStage,
		SenseLevel:            actor.SenseLevel,
	}
	if cm != nil {
		ctx.Attribute = cm.Attribute
		ctx.SecondaryAttribute = cm.SecondaryAttribute
		ctx.SecondaryCharacterBaseMasterID = cm.SecondaryCharacterBaseMasterId
	}
	if md != nil && md.CharacterBaseMaster != nil {
		if cb, ok := md.CharacterBaseMaster.Find(ctx.CharacterBaseMasterID); ok {
			ctx.CompanyMasterID = cb.CompanyMasterId
		}
		if ctx.SecondaryCharacterBaseMasterID != nil && *ctx.SecondaryCharacterBaseMasterID > 0 {
			if cb2, ok := md.CharacterBaseMaster.Find(*ctx.SecondaryCharacterBaseMasterID); ok {
				ctx.SecondaryCompanyMasterID = cb2.CompanyMasterId
			}
		}
	}
	return ctx
}

/////////////////// Core Effect Builder ///////////////////

func isSenseLightCountEffect(t protocol.EffectTypes) bool {
	return t >= 13 && t <= 18
}

func lightTypeOfEffect(t protocol.EffectTypes) (protocol.SenseLightTypes, bool) {
	switch t {
	case 14:
		return protocol.SenseLightTypes_Support, true
	case 15:
		return protocol.SenseLightTypes_Control, true
	case 16:
		return protocol.SenseLightTypes_Amplification, true
	case 17:
		return protocol.SenseLightTypes_Special, true
	case 18:
		return protocol.SenseLightTypes_Variable, true
	default:
		return 0, false
	}
}

func buildEffect(md *protocol.MasterDatabase, effectMasterID int64, level int32, owner liveActorContext, party []liveActorContext, order int32, keepWithoutTargets bool) *protocol.Effect {
	if md == nil || md.EffectMaster == nil || effectMasterID <= 0 {
		return nil
	}
	master, ok := md.EffectMaster.Find(effectMasterID)
	if !ok || master.Id <= 0 {
		return nil
	}
	lvl := liveMaxInt32(level, 1)
	var detailVal float64
	bestLvl := int32(-1)
	for _, d := range master.Details {
		if d != nil && d.Level <= lvl && d.Level >= bestLvl {
			bestLvl = d.Level
			detailVal = d.Value
		}
	}
	val := detailVal
	if (master.CalculationType == protocol.CalculationTypes_PercentageAddition || master.CalculationType == protocol.CalculationTypes_Multiplication) &&
		!isSenseLightCountEffect(master.Type) && master.Type != 41 {
		val = detailVal / 100.0
	}

	triggers := make([]*protocol.EffectTrigger, 0, len(master.Triggers))
	for _, tr := range master.Triggers {
		if tr == nil {
			continue
		}
		var tv int64
		if tr.Value != nil {
			tv = *tr.Value
		}
		triggers = append(triggers, &protocol.EffectTrigger{
			Type:  protocol.TriggerTypes(tr.Trigger),
			Value: tv,
		})
	}

	var targets []*protocol.EffectTargetValue
	if master.Range == protocol.EffectTargetRanges_None {
		if !matchesEffectTriggers(md, triggers, owner, party) {
			return nil
		}
		var targetActorID *int64
		if master.FireTimingType == protocol.FireTimingTypes_Passive && master.Type >= 13 && master.Type <= 18 {
			id := owner.ActorID
			targetActorID = &id
		}
		targets = []*protocol.EffectTargetValue{{TargetActorId: targetActorID, Value: val}}
	} else {
		var candidates []liveActorContext
		if master.Range == protocol.EffectTargetRanges_All {
			candidates = party
		} else {
			candidates = []liveActorContext{owner}
		}
		for _, cand := range candidates {
			if matchesEffectConditions(md, &master, cand, owner) && matchesEffectTriggers(md, triggers, cand, party) {
				id := cand.ActorID
				targets = append(targets, &protocol.EffectTargetValue{TargetActorId: &id, Value: val})
			}
		}
		if len(targets) == 0 && !keepWithoutTargets {
			return nil
		}
		if targets == nil {
			targets = []*protocol.EffectTargetValue{}
		}
	}

	dur := master.DurationSecond
	if dur < 0 {
		dur = 0
	}
	return &protocol.Effect{
		Order:       order,
		MasterId:    master.Id,
		EffectTypes: master.Type,
		Triggers:    triggers,
		Targets:     targets,
		Duration:    dur,
	}
}

func effectHasTiming(md *protocol.MasterDatabase, effectMasterID int64, timing protocol.FireTimingTypes) bool {
	if md == nil || md.EffectMaster == nil || effectMasterID <= 0 {
		return false
	}
	m, ok := md.EffectMaster.Find(effectMasterID)
	return ok && m.FireTimingType == timing
}

/////////////////// Conditions and Triggers ///////////////////

func matchesEffectConditions(md *protocol.MasterDatabase, master *protocol.EffectMaster, cand, owner liveActorContext) bool {
	for _, cond := range master.Conditions {
		if cond == nil {
			continue
		}
		var ok bool
		switch cond.Condition {
		case protocol.EffectConditions_CharacterBase:
			ok = matchesActorBase(cand, cond.Value)
		case protocol.EffectConditions_Company:
			ok = matchesActorCompany(cand, cond.Value)
		case protocol.EffectConditions_Attribute:
			ok = matchesActorAttribute(cand, cond.Value)
		case protocol.EffectConditions_SenseType:
			ok = cond.Value != nil && int64(cand.SenseType) == *cond.Value
		case protocol.EffectConditions_Character:
			ok = cond.Value != nil && *cond.Value == cand.CharacterMasterID
		case protocol.EffectConditions_EquippedPoster:
			ok = false
		case protocol.EffectConditions_NeighborPosition:
			if cond.Value == nil {
				ok = true
			} else {
				diff := cand.Position - owner.Position
				if diff < 0 {
					diff = -diff
				}
				ok = int64(diff) <= *cond.Value
			}
		case protocol.EffectConditions_CharacterBaseGroup:
			ok = actorInCharBaseGroup(md, cand, cond.Value)
		default:
			ok = true
		}
		if !ok {
			return false
		}
	}
	return true
}

func matchesEffectTriggers(md *protocol.MasterDatabase, triggers []*protocol.EffectTrigger, cand liveActorContext, party []liveActorContext) bool {
	if len(triggers) == 0 {
		return true
	}
	compCounts := map[int64]int{}
	attrCounts := map[protocol.Attributes]int{}
	for _, p := range party {
		if p.CompanyMasterID > 0 {
			compCounts[p.CompanyMasterID]++
		}
		if p.SecondaryCompanyMasterID > 0 && p.SecondaryCompanyMasterID != p.CompanyMasterID {
			compCounts[p.SecondaryCompanyMasterID]++
		}
		attrCounts[p.Attribute]++
		if p.SecondaryAttribute != nil && *p.SecondaryAttribute != p.Attribute {
			attrCounts[*p.SecondaryAttribute]++
		}
	}
	for _, tr := range triggers {
		if tr == nil {
			continue
		}
		v := tr.Value
		var ok bool
		switch tr.Type {
		case 1, 2: // OverLife, BelowLife (evaluated in client)
			ok = true
		case 3:
			ok = matchesActorBase(cand, &v)
		case 4:
			ok = matchesActorCompany(cand, &v)
		case 5:
			ok = matchesActorAttribute(cand, &v)
		case 6:
			ok = int64(cand.SenseType) == v
		case 7:
			ok = int64(len(compCounts)) == v
		case 8:
			ok = int64(len(attrCounts)) == v
		case 9:
			ok = actorInCharBaseGroup(md, cand, &v)
		case 10:
			ok = compCounts[v] == 5
		case 11:
			for _, c := range compCounts {
				if c == 5 {
					ok = true
					break
				}
			}
		case 12:
			for _, c := range attrCounts {
				if c == 5 {
					ok = true
					break
				}
			}
		default:
			ok = false
		}
		if !ok {
			return false
		}
	}
	return true
}

func matchesActorBase(c liveActorContext, v *int64) bool {
	if v == nil {
		return false
	}
	if c.CharacterBaseMasterID == *v {
		return true
	}
	return c.SecondaryCharacterBaseMasterID != nil && *c.SecondaryCharacterBaseMasterID == *v
}

func matchesActorCompany(c liveActorContext, v *int64) bool {
	if v == nil {
		return false
	}
	return c.CompanyMasterID == *v || (c.SecondaryCompanyMasterID > 0 && c.SecondaryCompanyMasterID == *v)
}

func matchesActorAttribute(c liveActorContext, v *int64) bool {
	if v == nil {
		return false
	}
	if int64(c.Attribute) == *v {
		return true
	}
	return c.SecondaryAttribute != nil && int64(*c.SecondaryAttribute) == *v
}

func actorInCharBaseGroup(md *protocol.MasterDatabase, c liveActorContext, groupID *int64) bool {
	if md == nil || md.EffectTriggerCharacterBaseGroupMaster == nil || groupID == nil || *groupID <= 0 {
		return false
	}
	grp, ok := md.EffectTriggerCharacterBaseGroupMaster.Find(*groupID)
	if !ok {
		return false
	}
	for _, id := range grp.CharacterBaseMasterIds {
		if id == c.CharacterBaseMasterID || (c.SecondaryCharacterBaseMasterID != nil && id == *c.SecondaryCharacterBaseMasterID) {
			return true
		}
	}
	return false
}

/////////////////// Branches, Sense, StarAct, Leader, Poster, Accessory ///////////////////

func resolveBranches(md *protocol.MasterDatabase, branches []*protocol.BranchMaster, level int32, owner liveActorContext, party []liveActorContext, sortEffects bool) []*protocol.EffectBranch {
	if len(branches) == 0 {
		return []*protocol.EffectBranch{}
	}
	ordered := append([]*protocol.BranchMaster(nil), branches...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Order < ordered[j].Order })
	out := make([]*protocol.EffectBranch, 0, len(ordered))
	for _, br := range ordered {
		if br == nil {
			continue
		}
		effOrders := append([]*protocol.EffectOrderMaster(nil), br.BranchEffects...)
		if sortEffects {
			sort.Slice(effOrders, func(i, j int) bool { return effOrders[i].Order < effOrders[j].Order })
		}
		effects := make([]*protocol.Effect, 0, len(effOrders))
		for _, eo := range effOrders {
			if eo == nil || eo.EffectMasterId <= 0 {
				continue
			}
			if e := buildEffect(md, eo.EffectMasterId, level, owner, party, eo.Order, true); e != nil {
				effects = append(effects, e)
			}
		}
		out = append(out, &protocol.EffectBranch{
			ConditionValue: br.Parameter1,
			JudgeTypes:     br.JudgeType1,
			SenseEffects:   effects,
		})
	}
	return out
}

func matchesJudge(judge *protocol.BranchJudgeTypes, param *int64, actual int64) bool {
	if judge == nil || param == nil {
		return true
	}
	switch *judge {
	case protocol.BranchJudgeTypes_Equal:
		return actual == *param
	case protocol.BranchJudgeTypes_MoreThan:
		return actual >= *param
	case protocol.BranchJudgeTypes_LessThan:
		return actual <= *param
	default:
		return true
	}
}

func selectBranchesWhenUnitPhase(md *protocol.MasterDatabase, branches []*protocol.EffectBranch, cond protocol.BranchConditionType, condVal *int64, party []liveActorContext) []*protocol.EffectBranch {
	if len(branches) == 0 {
		return []*protocol.EffectBranch{}
	}
	var actual int64
	evaluated := true
	switch cond {
	case protocol.BranchConditionType_None:
		return []*protocol.EffectBranch{branches[0]}
	case protocol.BranchConditionType_CompanyMemberCount:
		for _, p := range party {
			if matchesActorCompany(p, condVal) {
				actual++
			}
		}
	case protocol.BranchConditionType_CompanyCount:
		set := map[int64]bool{}
		for _, p := range party {
			if p.CompanyMasterID > 0 {
				set[p.CompanyMasterID] = true
			}
			if p.SecondaryCompanyMasterID > 0 {
				set[p.SecondaryCompanyMasterID] = true
			}
		}
		actual = int64(len(set))
	case protocol.BranchConditionType_AttributeMemberCount:
		for _, p := range party {
			if matchesActorAttribute(p, condVal) {
				actual++
			}
		}
	case protocol.BranchConditionType_AttributeCount:
		set := map[protocol.Attributes]bool{}
		for _, p := range party {
			set[p.Attribute] = true
			if p.SecondaryAttribute != nil {
				set[*p.SecondaryAttribute] = true
			}
		}
		actual = int64(len(set))
	case protocol.BranchConditionType_CharacterBaseGroup:
		for _, p := range party {
			if actorInCharBaseGroup(md, p, condVal) {
				actual++
			}
		}
	default:
		evaluated = false
	}
	if !evaluated {
		return branches
	}
	for _, br := range branches {
		if matchesJudge(br.JudgeTypes, br.ConditionValue, actual) {
			return []*protocol.EffectBranch{br}
		}
	}
	return []*protocol.EffectBranch{}
}

func resolveSensePreEffects(md *protocol.MasterDatabase, sm *protocol.SenseMaster, level int32, owner liveActorContext, party []liveActorContext) []*protocol.Effect {
	if sm == nil || len(sm.PreEffects) == 0 {
		return []*protocol.Effect{}
	}
	ordered := append([]*protocol.EffectOrderMaster(nil), sm.PreEffects...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Order < ordered[j].Order })
	out := make([]*protocol.Effect, 0, len(ordered))
	for _, eo := range ordered {
		if eo == nil || eo.EffectMasterId <= 0 {
			continue
		}
		if e := buildEffect(md, eo.EffectMasterId, level, owner, party, eo.Order, true); e != nil {
			out = append(out, e)
		}
	}
	return out
}

func resolveSenseBranches(md *protocol.MasterDatabase, sm *protocol.SenseMaster, level int32, owner liveActorContext, party []liveActorContext) []*protocol.EffectBranch {
	if sm == nil {
		return []*protocol.EffectBranch{}
	}
	all := resolveBranches(md, sm.Branches, level, owner, party, true)
	return selectBranchesWhenUnitPhase(md, all, sm.BranchCondition1, sm.ConditionValue1, party)
}

func resolveStarActBranches(md *protocol.MasterDatabase, sam *protocol.StarActMaster, level int32, owner liveActorContext, party []liveActorContext) []*protocol.EffectBranch {
	if sam == nil {
		return []*protocol.EffectBranch{}
	}
	all := resolveBranches(md, sam.Branches, level, owner, party, false)
	return selectBranchesWhenUnitPhase(md, all, sam.BranchCondition1, sam.ConditionValue1, party)
}

func resolveLeaderEffects(md *protocol.MasterDatabase, leader *protocol.CharacterMaster, party []liveActorContext, timing protocol.FireTimingTypes) []*protocol.Effect {
	if md == nil || leader == nil || leader.LeaderSenseMasterId == nil || *leader.LeaderSenseMasterId <= 0 || md.LeaderSenseMaster == nil {
		return nil
	}
	lsm, ok := md.LeaderSenseMaster.Find(*leader.LeaderSenseMasterId)
	if !ok {
		return nil
	}
	var out []*protocol.Effect
	for idx, detail := range lsm.Details {
		if detail == nil || detail.EffectMasterId <= 0 || !effectHasTiming(md, detail.EffectMasterId, timing) {
			continue
		}
		for _, member := range party {
			if !matchesLeaderCategory(md, detail, member) {
				continue
			}
			if e := buildEffect(md, detail.EffectMasterId, 1, member, party, int32(idx), false); e != nil {
				out = append(out, e)
			}
		}
	}
	return out
}

func matchesLeaderCategory(md *protocol.MasterDatabase, detail *protocol.LeaderSenseDetailMaster, member liveActorContext) bool {
	if len(detail.Conditions) == 0 {
		return true
	}
	if md == nil || md.CharacterMaster == nil {
		return false
	}
	cm, ok := md.CharacterMaster.Find(member.CharacterMasterID)
	if !ok {
		return false
	}
	cats := map[int64]bool{}
	for _, cat := range cm.Categories {
		if cat != nil && (!cat.IsAwaken || member.AwakeningPhase > 0) {
			cats[cat.CategoryMasterId] = true
		}
	}
	for _, cond := range detail.Conditions {
		if cond == nil {
			continue
		}
		allMatch := true
		for _, cid := range []*int64{cond.CategoryMasterId1, cond.CategoryMasterId2, cond.CategoryMasterId3, cond.CategoryMasterId4, cond.CategoryMasterId5} {
			if cid != nil && *cid > 0 && !cats[*cid] {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
}

func resolveBloomEffects(md *protocol.MasterDatabase, cm *protocol.CharacterMaster, talentStage int32, owner liveActorContext, party []liveActorContext, timing protocol.FireTimingTypes) []*protocol.Effect {
	if md == nil || cm == nil || cm.BloomBonusGroupMasterId <= 0 || md.CharacterBloomBonusGroupMaster == nil {
		return nil
	}
	grp, ok := md.CharacterBloomBonusGroupMaster.Find(cm.BloomBonusGroupMasterId)
	if !ok {
		return nil
	}
	var out []*protocol.Effect
	for _, b := range grp.BloomBonuses {
		if b == nil || b.EffectMasterId <= 0 || b.Phase > liveMaxInt32(talentStage, 0) || !effectHasTiming(md, b.EffectMasterId, timing) {
			continue
		}
		if e := buildEffect(md, b.EffectMasterId, 1, owner, party, b.Phase, false); e != nil {
			out = append(out, e)
		}
	}
	return out
}

func resolvePosterEffects(md *protocol.MasterDatabase, posterMasterID int64, posterLevel, breakthrough int32, isLeader bool, owner liveActorContext, party []liveActorContext) (senseEffects, startEffects, passiveEffects []*protocol.Effect) {
	if md == nil || posterMasterID <= 0 || md.PosterAbilityMaster == nil {
		return nil, nil, nil
	}
	lvl := liveMaxInt32(posterLevel, 1)
	effLvl := lvl + liveMaxInt32(breakthrough, 0)
	var abilities []protocol.PosterAbilityMaster
	for _, a := range md.PosterAbilityMaster.All() {
		if a.PosterMasterId != posterMasterID || a.ReleaseLevelAt > lvl {
			continue
		}
		if a.Type == protocol.PosterEffectTypes_Leader && !isLeader {
			continue
		}
		abilities = append(abilities, a)
	}
	sort.Slice(abilities, func(i, j int) bool { return abilities[i].ReleaseLevelAt < abilities[j].ReleaseLevelAt })
	for _, a := range abilities {
		branches := append([]*protocol.BranchMaster(nil), a.Branches...)
		sort.Slice(branches, func(i, j int) bool { return branches[i].Order < branches[j].Order })
		for _, br := range branches {
			if br == nil {
				continue
			}
			// Evaluate unit-phase poster branch condition when applicable.
			if a.BranchConditionType1 != protocol.BranchConditionType_None {
				matched := selectBranchesWhenUnitPhase(md, []*protocol.EffectBranch{{ConditionValue: br.Parameter1, JudgeTypes: br.JudgeType1}}, a.BranchConditionType1, a.ConditionValue1, party)
				if len(matched) == 0 {
					continue
				}
			}
			effOrders := append([]*protocol.EffectOrderMaster(nil), br.BranchEffects...)
			sort.Slice(effOrders, func(i, j int) bool { return effOrders[i].Order < effOrders[j].Order })
			for _, eo := range effOrders {
				if eo == nil || eo.EffectMasterId <= 0 {
					continue
				}
				e := buildEffect(md, eo.EffectMasterId, effLvl, owner, party, eo.Order, false)
				if e == nil {
					continue
				}
				switch {
				case effectHasTiming(md, e.MasterId, protocol.FireTimingTypes_Sense):
					senseEffects = append(senseEffects, e)
				case effectHasTiming(md, e.MasterId, protocol.FireTimingTypes_StartLive):
					startEffects = append(startEffects, e)
				case effectHasTiming(md, e.MasterId, protocol.FireTimingTypes_Passive):
					passiveEffects = append(passiveEffects, e)
				}
			}
		}
	}
	return senseEffects, startEffects, passiveEffects
}

func resolveAccessoryEffects(md *protocol.MasterDatabase, accMasterID int64, level int32, instanceID int64, selectedEffectIDs []int64, owner liveActorContext, party []liveActorContext) (senseEffects, startEffects, passiveEffects []*protocol.Effect) {
	if md == nil || accMasterID <= 0 || md.AccessoryMaster == nil || md.AccessoryEffectMaster == nil {
		return nil, nil, nil
	}
	am, ok := md.AccessoryMaster.Find(accMasterID)
	if !ok {
		return nil, nil, nil
	}
	seen := map[int64]bool{}
	var ids []int64
	addID := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, id := range am.FixedAccessoryEffects {
		addID(id)
	}
	if len(selectedEffectIDs) > 0 {
		for _, id := range selectedEffectIDs {
			addID(id)
		}
	} else if md.RandomEffectGroupMaster != nil {
		for i, gid := range am.RandomEffectGroups {
			if gid <= 0 {
				continue
			}
			grp, ok := md.RandomEffectGroupMaster.Find(gid)
			if !ok || len(grp.AccessoryEffects) == 0 {
				continue
			}
			pick := grp.AccessoryEffects[uint64(instanceID+int64(i))%uint64(len(grp.AccessoryEffects))]
			addID(pick)
		}
	}
	for idx, aid := range ids {
		aem, ok := md.AccessoryEffectMaster.Find(aid)
		if !ok || aem.EffectMasterId <= 0 {
			continue
		}
		e := buildEffect(md, aem.EffectMasterId, level, owner, party, int32(idx), false)
		if e == nil {
			continue
		}
		switch {
		case effectHasTiming(md, e.MasterId, protocol.FireTimingTypes_Sense):
			senseEffects = append(senseEffects, e)
		case effectHasTiming(md, e.MasterId, protocol.FireTimingTypes_StartLive):
			startEffects = append(startEffects, e)
		case effectHasTiming(md, e.MasterId, protocol.FireTimingTypes_Passive):
			passiveEffects = append(passiveEffects, e)
		}
	}
	return senseEffects, startEffects, passiveEffects
}

func sumPassiveEffect(effects []*protocol.Effect, effType protocol.EffectTypes, actorID *int64) float64 {
	var total float64
	for _, e := range effects {
		if e == nil || e.EffectTypes != effType {
			continue
		}
		for _, t := range e.Targets {
			if t == nil {
				continue
			}
			if actorID != nil && (t.TargetActorId == nil || *t.TargetActorId != *actorID) {
				continue
			}
			total += t.Value
		}
	}
	return total
}

func openingPrincipal(baseGauge int32, bonusPercent float64) int32 {
	if baseGauge <= 0 {
		return 0
	}
	return int32(math.Round(float64(baseGauge) * (1.0 + bonusPercent)))
}
