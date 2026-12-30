package live

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
)

/////////////////// League, TripleCast, and Audition Live Settlement ///////////////////

// settleCompetitionLive settles League, TripleCast, or Audition live sessions, updating
// rankings/clear states and populating FinishLiveResult plus protocol DataObject updates.
func (s *Service) settleCompetitionLive(r *finishLiveRun) error {
	switch r.sess.Mode {
	case csLiveModeLeague:
		return s.settleLeagueLive(r)
	case csLiveModeTripleCast:
		return s.settleTripleCastLive(r)
	case csLiveModeAudition:
		return s.settleAuditionLive(r)
	default:
		if r.isAudition {
			return s.settleAuditionLive(r)
		}
		return nil
	}
}

func (s *Service) settleLeagueLive(r *finishLiveRun) error {
	var startPayload protocol.StartLivePayload
	if len(r.sess.StartPayload) > 0 {
		_ = msgpack.Unmarshal(r.sess.StartPayload, &startPayload)
	}
	leagueMasterID := int64(0)
	if startPayload.LeagueMasterId != nil && *startPayload.LeagueMasterId > 0 {
		leagueMasterID = *startPayload.LeagueMasterId
	}
	if leagueMasterID <= 0 {
		// Fall back to user's latest enrolled league_states row matching this music/live.
		_ = r.tx.Raw(`SELECT league_master_id FROM league_states WHERE user_id = ? ORDER BY enrolled_at DESC LIMIT 1`, r.accountID).Row().Scan(&leagueMasterID)
	}
	if leagueMasterID <= 0 {
		return nil
	}

	var ls struct {
		LeagueMasterID int64  `gorm:"column:league_master_id"`
		ClassType      int32  `gorm:"column:class_type"`
		GroupID        int64  `gorm:"column:group_id"`
		GroupNumber    int32  `gorm:"column:group_number"`
		BestScore      *int64 `gorm:"column:best_score"`
		ParticipatedAt *int64 `gorm:"column:participated_at"`
	}
	if err := r.tx.Raw(`
		SELECT league_master_id, class_type, group_id, group_number, best_score, participated_at
		FROM league_states
		WHERE user_id = ? AND league_master_id = ?
		FOR UPDATE`, r.accountID, leagueMasterID).Scan(&ls).Error; err != nil || ls.LeagueMasterID == 0 {
		return nil
	}

	var beforeRankPtr *int32
	if ls.BestScore != nil {
		var higher int64
		partAt := r.now
		if ls.ParticipatedAt != nil {
			partAt = *ls.ParticipatedAt
		}
		_ = r.tx.Raw(`
			SELECT COUNT(*) FROM league_states
			WHERE league_master_id = ? AND group_id = ? AND best_score IS NOT NULL
			  AND (best_score > ? OR (best_score = ? AND COALESCE(participated_at, ?) < ?) OR (best_score = ? AND COALESCE(participated_at, ?) = ? AND user_id < ?))`,
			leagueMasterID, ls.GroupID, *ls.BestScore, *ls.BestScore, partAt, partAt, *ls.BestScore, partAt, partAt, r.accountID,
		).Row().Scan(&higher)
		rank := int32(higher + 1)
		beforeRankPtr = &rank
	}

	score := r.effectiveScore
	isNewBest := ls.BestScore == nil || score > *ls.BestScore
	afterBest := score
	if ls.BestScore != nil && *ls.BestScore > afterBest {
		afterBest = *ls.BestScore
	}
	afterPartAt := r.now
	if ls.ParticipatedAt != nil {
		afterPartAt = *ls.ParticipatedAt
	}

	if err := r.tx.Exec(`
		UPDATE league_states
		SET score = ?, play_count = play_count + 1, best_score = ?,
		    participated_at = COALESCE(participated_at, ?),
		    updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND league_master_id = ?`,
		score, afterBest, r.now, r.now, r.accountID, leagueMasterID,
	).Error; err != nil {
		return err
	}

	var higherAfter int64
	_ = r.tx.Raw(`
		SELECT COUNT(*) FROM league_states
		WHERE league_master_id = ? AND group_id = ? AND best_score IS NOT NULL
		  AND (best_score > ? OR (best_score = ? AND COALESCE(participated_at, ?) < ?) OR (best_score = ? AND COALESCE(participated_at, ?) = ? AND user_id < ?))`,
		leagueMasterID, ls.GroupID, afterBest, afterBest, afterPartAt, afterPartAt, afterBest, afterPartAt, afterPartAt, r.accountID,
	).Row().Scan(&higherAfter)
	afterRank := int32(higherAfter + 1)

	_ = r.tx.Exec(`UPDATE league_states SET rank = ? WHERE user_id = ? AND league_master_id = ?`, afterRank, r.accountID, leagueMasterID).Error

	var scores []int64
	_ = r.tx.Raw(`
		SELECT best_score FROM league_states
		WHERE league_master_id = ? AND group_id = ? AND best_score IS NOT NULL
		ORDER BY best_score DESC`, leagueMasterID, ls.GroupID).Scan(&scores).Error

	var upBorder, keepBorder *int64
	isInCounting := false
	if r.md != nil && r.md.LeagueMaster != nil {
		if lm, ok := r.md.LeagueMaster.Find(leagueMasterID); ok {
			nowT := time.UnixMilli(r.now).UTC()
			if !lm.CountingStartAt.IsZero() && !lm.DisplayEndAt.IsZero() {
				isInCounting = !nowT.Before(lm.CountingStartAt) && nowT.Before(lm.DisplayEndAt)
			}
			upBorder, keepBorder = computeCompetitionBorders(r.md, lm.LeagueClassGroupMasterId, ls.ClassType, scores)
		}
	}

	r.isHighScore = isNewBest
	r.result.LeagueResult = &protocol.LeagueResult{
		BeforeGroupRanking:    beforeRankPtr,
		AfterGroupRanking:     afterRank,
		LowestUpBorderScore:   upBorder,
		LowestKeepBorderScore: keepBorder,
		EnrolledGroupNumber:   ls.GroupNumber,
		IsInCounting:          isInCounting,
	}
	bestCopy := afterBest
	r.addUpdate("leagueGroupMember", protocol.IDataObjectUnion{
		Value: &protocol.LeagueGroupMember{
			LeagueGroupId:  ls.GroupID,
			LeagueMasterId: leagueMasterID,
			BestScore:      &bestCopy,
		},
	})
	return nil
}

func (s *Service) settleTripleCastLive(r *finishLiveRun) error {
	var startPayload protocol.StartTripleCastLivePayload
	if len(r.sess.StartPayload) > 0 {
		_ = msgpack.Unmarshal(r.sess.StartPayload, &startPayload)
	}
	tcMasterID := startPayload.MTripleCastId
	if tcMasterID <= 0 {
		_ = r.tx.Raw(`SELECT triple_cast_master_id FROM triple_cast_group_members WHERE user_id = ? ORDER BY enrolled_at DESC LIMIT 1`, r.accountID).Row().Scan(&tcMasterID)
	}
	if tcMasterID <= 0 {
		return nil
	}

	totalScore := r.effectiveScore
	if len(r.input.TripleCastPartyScores) == 3 {
		var sum int64
		for _, ps := range r.input.TripleCastPartyScores {
			if ps != nil && ps.Score > 0 {
				sum += ps.Score
			}
		}
		if sum > 0 {
			totalScore = sum
			r.effectiveScore = sum
		}
	}

	var member struct {
		TripleCastMasterID int64  `gorm:"column:triple_cast_master_id"`
		TripleCastGroupID  int64  `gorm:"column:triple_cast_group_id"`
		ProtocolGroupID    int64  `gorm:"column:protocol_group_id"`
		GroupNumber        int32  `gorm:"column:group_number"`
		BestScore          *int64 `gorm:"column:best_score"`
	}
	if err := r.tx.Raw(`
		SELECT triple_cast_master_id, triple_cast_group_id, protocol_group_id, group_number, best_score
		FROM triple_cast_group_members
		WHERE user_id = ? AND triple_cast_master_id = ?
		FOR UPDATE`, r.accountID, tcMasterID).Scan(&member).Error; err != nil || member.TripleCastMasterID == 0 {
		return nil
	}

	var classType int32 = 1
	_ = r.tx.Raw(`SELECT COALESCE(current_class_type, 1) FROM triple_cast_user_basics WHERE user_id = ?`, r.accountID).Row().Scan(&classType)

	var beforeRankPtr *int32
	if member.BestScore != nil {
		var higher int64
		_ = r.tx.Raw(`
			SELECT COUNT(*) FROM triple_cast_group_members m
			LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
			WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
			  AND COALESCE(b.current_class_type, 1) = ? AND m.best_score IS NOT NULL
			  AND (m.best_score > ? OR (m.best_score = ? AND m.user_id < ?))`,
			tcMasterID, member.TripleCastGroupID, classType, *member.BestScore, *member.BestScore, r.accountID,
		).Row().Scan(&higher)
		rank := int32(higher + 1)
		beforeRankPtr = &rank
	}

	isNewBest := member.BestScore == nil || totalScore > *member.BestScore
	afterBest := totalScore
	if member.BestScore != nil && *member.BestScore > afterBest {
		afterBest = *member.BestScore
	}

	if isNewBest {
		if err := r.tx.Exec(`
			UPDATE triple_cast_group_members
			SET best_score = ?, updated_at = ?, revision = revision + 1
			WHERE user_id = ? AND triple_cast_master_id = ?`,
			afterBest, r.now, r.accountID, tcMasterID,
		).Error; err != nil {
			return err
		}
	}

	var higherAfter int64
	_ = r.tx.Raw(`
		SELECT COUNT(*) FROM triple_cast_group_members m
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
		  AND COALESCE(b.current_class_type, 1) = ? AND m.best_score IS NOT NULL
		  AND (m.best_score > ? OR (m.best_score = ? AND m.user_id < ?))`,
		tcMasterID, member.TripleCastGroupID, classType, afterBest, afterBest, r.accountID,
	).Row().Scan(&higherAfter)
	afterRank := int32(higherAfter + 1)

	var scores []int64
	_ = r.tx.Raw(`
		SELECT m.best_score FROM triple_cast_group_members m
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
		  AND COALESCE(b.current_class_type, 1) = ? AND m.best_score IS NOT NULL
		ORDER BY m.best_score DESC`, tcMasterID, member.TripleCastGroupID, classType).Scan(&scores).Error

	var upBorder, keepBorder *int64
	isInCounting := false
	if r.md != nil && r.md.TripleCastMaster != nil {
		if tcm, ok := r.md.TripleCastMaster.Find(tcMasterID); ok {
			nowT := time.UnixMilli(r.now).UTC()
			if !tcm.CountingStartAt.IsZero() && !tcm.DisplayEndAt.IsZero() {
				isInCounting = !nowT.Before(tcm.CountingStartAt) && nowT.Before(tcm.DisplayEndAt)
			}
			upBorder, keepBorder = computeCompetitionBorders(r.md, tcm.LeagueClassGroupMasterId, classType, scores)
		}
	}

	protoGroupID := member.ProtocolGroupID
	if protoGroupID <= 0 {
		protoGroupID = member.TripleCastGroupID
	}
	r.isHighScore = isNewBest
	r.result.LeagueResult = &protocol.LeagueResult{
		BeforeGroupRanking:    beforeRankPtr,
		AfterGroupRanking:     afterRank,
		LowestUpBorderScore:   upBorder,
		LowestKeepBorderScore: keepBorder,
		EnrolledGroupNumber:   member.GroupNumber,
		IsInCounting:          isInCounting,
	}
	bestCopy := afterBest
	r.addUpdate("tripleCastGroupMember", protocol.IDataObjectUnion{
		Value: &protocol.TripleCastGroupMember{
			TripleCastGroupId:  protoGroupID,
			TripleCastMasterId: tcMasterID,
			BestScore:          &bestCopy,
		},
	})
	return nil
}

func computeCompetitionBorders(md *protocol.MasterDatabase, classGroupID int64, classType int32, descScores []int64) (upBorder, keepBorder *int64) {
	if md == nil || md.LeagueClassGroupMaster == nil || len(descScores) == 0 {
		return nil, nil
	}
	grp, ok := md.LeagueClassGroupMaster.Find(classGroupID)
	if !ok {
		return nil, nil
	}
	for _, cm := range grp.Classes {
		if cm == nil || int32(cm.ClassType) != classType {
			continue
		}
		upCount := int32(0)
		if cm.UpUserAmount != nil && *cm.UpUserAmount > 0 {
			upCount = *cm.UpUserAmount
			if int(upCount) <= len(descScores) {
				v := descScores[upCount-1]
				upBorder = &v
			}
		}
		if cm.KeepUserAmount != nil && *cm.KeepUserAmount > 0 {
			keepRank := upCount + *cm.KeepUserAmount
			if int(keepRank) <= len(descScores) {
				v := descScores[keepRank-1]
				keepBorder = &v
			}
		}
		break
	}
	return upBorder, keepBorder
}

/////////////////// Audition (Tower) Live Settlement ///////////////////

func (s *Service) settleAuditionLive(r *finishLiveRun) error {
	var startPayload protocol.StartLivePayload
	if len(r.sess.StartPayload) > 0 {
		_ = msgpack.Unmarshal(r.sess.StartPayload, &startPayload)
	}
	auditionMasterID := int64(0)
	if startPayload.AuditionMasterId != nil && *startPayload.AuditionMasterId > 0 {
		auditionMasterID = *startPayload.AuditionMasterId
	} else if r.startMeta.AuditionID != nil && *r.startMeta.AuditionID > 0 {
		auditionMasterID = *r.startMeta.AuditionID
	}
	if auditionMasterID <= 0 || r.md == nil || r.md.AuditionPhaseMaster == nil {
		return nil
	}

	var phases []protocol.AuditionPhaseMaster
	for _, p := range r.md.AuditionPhaseMaster.All() {
		if p.AuditionasterId == auditionMasterID && p.Phase > 0 {
			phases = append(phases, p)
		}
	}
	if len(phases) == 0 {
		return nil
	}
	sort.Slice(phases, func(i, j int) bool {
		if phases[i].Phase != phases[j].Phase {
			return phases[i].Phase < phases[j].Phase
		}
		return phases[i].Id < phases[j].Id
	})

	var allStates []struct {
		AuditionMasterID int64 `gorm:"column:audition_master_id"`
		Phase            int32 `gorm:"column:phase"`
		SkipClearPhase   int32 `gorm:"column:skip_clear_phase"`
		BestScore        int64 `gorm:"column:best_score"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
	}
	if err := r.tx.Raw(`
		SELECT audition_master_id, phase, skip_clear_phase, best_score, protocol_object_id
		FROM audition_clear_states WHERE user_id = ?`, r.accountID).Scan(&allStates).Error; err != nil {
		return err
	}

	var (
		beforePhase      int32
		beforeSkipPhase  int32
		beforeBest       int64
		protoID          int64
		clearedPhase1Cnt int
		clearedPhase2Cnt int
	)
	for _, st := range allStates {
		if st.Phase >= 1 {
			clearedPhase1Cnt++
		}
		if st.Phase >= 2 {
			clearedPhase2Cnt++
		}
		if st.AuditionMasterID == auditionMasterID {
			if st.Phase > 0 {
				beforePhase = st.Phase
			}
			beforeSkipPhase = st.SkipClearPhase
			beforeBest = st.BestScore
			protoID = st.ProtocolObjectID
		}
	}

	maxAllowedPhase := int32(1)
	if clearedPhase2Cnt >= 30 {
		maxAllowedPhase = 3
	} else if clearedPhase1Cnt >= 20 {
		maxAllowedPhase = 2
	}

	achievedPhase := int32(0)
	maxPhase := int32(0)
	for _, p := range phases {
		ph := int32(p.Phase)
		if ph > maxPhase {
			maxPhase = ph
		}
		if ph <= maxAllowedPhase && r.effectiveScore >= p.ClearScore {
			if p.StarActCount == nil || r.input.StarActCount >= *p.StarActCount {
				if ph > achievedPhase {
					achievedPhase = ph
				}
			}
		}
	}
	afterPhase := beforePhase
	if achievedPhase > afterPhase {
		afterPhase = achievedPhase
	}
	afterBest := beforeBest
	if r.effectiveScore > afterBest {
		afterBest = r.effectiveScore
	}

	if protoID <= 0 {
		protoID = s.allocateProtocolID(r.tx)
	}
	status := int32(0)
	var clearedAt *int64
	if afterPhase >= maxPhase && maxPhase > 0 {
		status = 1
		t := r.now
		clearedAt = &t
	}
	if err := r.tx.Exec(`
		INSERT INTO audition_clear_states (
			user_id, audition_master_id, phase, skip_clear_phase, best_score, status, cleared_at, updated_at, protocol_object_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, audition_master_id) DO UPDATE SET
			phase = GREATEST(audition_clear_states.phase, EXCLUDED.phase),
			best_score = GREATEST(audition_clear_states.best_score, EXCLUDED.best_score),
			status = GREATEST(audition_clear_states.status, EXCLUDED.status),
			cleared_at = COALESCE(audition_clear_states.cleared_at, EXCLUDED.cleared_at),
			updated_at = EXCLUDED.updated_at,
			protocol_object_id = CASE WHEN audition_clear_states.protocol_object_id > 0 THEN audition_clear_states.protocol_object_id ELSE EXCLUDED.protocol_object_id END`,
		r.accountID, auditionMasterID, afterPhase, beforeSkipPhase, afterBest, status, clearedAt, r.now, protoID,
	).Error; err != nil {
		return err
	}

	// Grant phase-clear rewards for newly cleared phases.
	var rewardGrants []LiveRewardGrant
	var received []*protocol.ReceivedThing
	if afterPhase > beforePhase && r.md.AuditionRewardPackageMaster != nil {
		for _, p := range phases {
			ph := int32(p.Phase)
			if ph <= beforePhase || ph > afterPhase || p.AuditionRewardPackageMasterId <= 0 {
				continue
			}
			pkg, ok := r.md.AuditionRewardPackageMaster.Find(p.AuditionRewardPackageMasterId)
			if !ok {
				continue
			}
			for _, rt := range pkg.Rewards {
				if rt == nil || rt.ThingQuantity <= 0 {
					continue
				}
				rewardGrants = append(rewardGrants, LiveRewardGrant{
					Type:     rt.ThingType,
					MasterID: rt.ThingId,
					Quantity: rt.ThingQuantity,
				})
				thingID := rt.ThingId
				received = append(received, &protocol.ReceivedThing{
					Type:     rt.ThingType,
					Id:       &thingID,
					Quantity: rt.ThingQuantity,
				})
			}
		}
	}
	if len(rewardGrants) > 0 {
		grantUpdates, profChanged, err := s.GrantLiveRewards(r.tx, r.accountID, rewardGrants, r.md, r.now)
		if err != nil {
			return err
		}
		if profChanged {
			r.profileChanged = true
		}
		for i, u := range grantUpdates {
			r.addUpdate(fmt.Sprintf("auditionReward:%d", i), u)
		}
	}

	var partyID int64
	_ = r.tx.Raw(`SELECT COALESCE(MAX(protocol_object_id), 0) FROM audition_clear_party_snapshots WHERE user_id = ? AND audition_master_id = ?`, r.accountID, auditionMasterID).Row().Scan(&partyID)

	idCopy := auditionMasterID
	r.result.AuditionMasterId = &idCopy
	r.result.AuditionBeforePhase = uint8(beforePhase)
	r.result.AuditionAfterPhase = uint8(afterPhase)
	if received == nil {
		received = []*protocol.ReceivedThing{}
	}
	r.result.AuditionRewards = received
	r.addUpdate(fmt.Sprintf("auditionClear:%d", auditionMasterID), protocol.IDataObjectUnion{
		Value: &protocol.AuditionClear{
			Id:                   protoID,
			AuditionMasterId:     auditionMasterID,
			ClearPhase:           uint8(afterPhase),
			AuditionClearPartyId: partyID,
			UserId:               strconv.FormatInt(r.userID, 10),
			SkipClearPhase:       uint8(beforeSkipPhase),
		},
	})
	return nil
}
