package gameplay

import (
	"context"
	"net/http"
	"sort"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
)

/////////////////// TripleCast Rankings and High-Score Parties ///////////////////

type gameplayTripleCastRankingRow struct {
	AccountID          int64  `gorm:"column:account_id"`
	PublicUserID       int64  `gorm:"column:public_user_id"`
	TripleCastMasterID int64  `gorm:"column:triple_cast_master_id"`
	TripleCastGroupID  int64  `gorm:"column:triple_cast_group_id"`
	DisplayName        string `gorm:"column:display_name"`
	ClassType          int32  `gorm:"column:class_type"`
	BestScore          *int64 `gorm:"column:best_score"`
	EnrolledAt         int64  `gorm:"column:enrolled_at"`
	UpdatedAt          int64  `gorm:"column:updated_at"`
}

type gameplayTripleCastRankingMember struct {
	gameplayTripleCastRankingRow
	GroupRank *int32
}

type gameplayTripleCastBorders struct {
	UpScore   *int64
	UpRank    *int32
	KeepScore *int64
	KeepRank  *int32
}

func gameplayRankTripleCastRows(
	rows []gameplayTripleCastRankingRow,
	group bool,
) []gameplayTripleCastRankingMember {
	scored := make([]gameplayTripleCastRankingRow, 0, len(rows))
	for _, row := range rows {
		if row.BestScore != nil {
			scored = append(scored, row)
		}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return *scored[i].BestScore > *scored[j].BestScore
	})
	ranks := make(map[int64]int32, len(scored))
	previousScore := int64(0)
	rank := int32(0)
	for index, row := range scored {
		if index == 0 || *row.BestScore != previousScore {
			rank = int32(index + 1)
			previousScore = *row.BestScore
		}
		ranks[row.AccountID] = rank
	}
	ordered := append([]gameplayTripleCastRankingRow(nil), rows...)
	if group {
		sort.SliceStable(ordered, func(i, j int) bool {
			left, right := ordered[i], ordered[j]
			leftRank, leftRanked := ranks[left.AccountID]
			rightRank, rightRanked := ranks[right.AccountID]
			if leftRanked != rightRanked {
				return leftRanked
			}
			if leftRanked && leftRank != rightRank {
				return leftRank < rightRank
			}
			if left.EnrolledAt != right.EnrolledAt {
				return left.EnrolledAt < right.EnrolledAt
			}
			return left.PublicUserID < right.PublicUserID
		})
	} else {
		sort.SliceStable(ordered, func(i, j int) bool {
			left, right := ordered[i], ordered[j]
			leftRank, rightRank := ranks[left.AccountID], ranks[right.AccountID]
			if leftRank != rightRank {
				return leftRank < rightRank
			}
			if left.UpdatedAt != right.UpdatedAt {
				return left.UpdatedAt < right.UpdatedAt
			}
			return left.AccountID < right.AccountID
		})
	}
	out := make([]gameplayTripleCastRankingMember, 0, len(ordered))
	for _, row := range ordered {
		member := gameplayTripleCastRankingMember{gameplayTripleCastRankingRow: row}
		if value, ok := ranks[row.AccountID]; ok && value > 0 {
			copyValue := value
			member.GroupRank = &copyValue
		}
		out = append(out, member)
	}
	return out
}

func gameplayTripleCastCutoffScore(scores []int64, rank int32) int64 {
	if len(scores) == 0 || rank <= 0 {
		return 0
	}
	index := int(rank)
	if index > len(scores) {
		index = len(scores)
	}
	return scores[index-1]
}

func gameplayCalculateTripleCastBorders(
	md *protocol.MasterDatabase,
	master *protocol.TripleCastMaster,
	classType protocol.LeagueClassTypes,
	scores []int64,
) gameplayTripleCastBorders {
	if master == nil || master.LeagueClassGroupMasterId <= 0 || md == nil || md.LeagueClassGroupMaster == nil {
		return gameplayTripleCastBorders{}
	}
	league := &protocol.LeagueMaster{LeagueClassGroupMasterId: master.LeagueClassGroupMasterId}
	class, err := gameplayLeagueClassDefinition(md, league, classType)
	if err != nil {
		return gameplayTripleCastBorders{}
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i] > scores[j] })
	var borders gameplayTripleCastBorders
	if class.UpUserAmount == nil {
		rank := int32(len(scores))
		score := gameplayTripleCastCutoffScore(scores, rank)
		borders.UpRank = &rank
		borders.UpScore = &score
	} else if *class.UpUserAmount > 0 {
		rank := *class.UpUserAmount
		score := gameplayTripleCastCutoffScore(scores, rank)
		borders.UpRank = &rank
		borders.UpScore = &score
	}
	if class.KeepUserAmount == nil {
		return borders
	}
	if *class.KeepUserAmount <= 0 {
		borders.KeepRank = borders.UpRank
		borders.KeepScore = borders.UpScore
		return borders
	}
	base := int32(len(scores))
	if class.UpUserAmount != nil {
		base = max(int32(0), *class.UpUserAmount)
	}
	rank := base + *class.KeepUserAmount
	score := gameplayTripleCastCutoffScore(scores, rank)
	borders.KeepRank = &rank
	borders.KeepScore = &score
	return borders
}

// GetTripleCastTopMenuInformation loads TripleCast top menu information for a user.
func (s *GameplayModesService) GetTripleCastTopMenuInformation(
	ctx context.Context,
	accountID int64,
) (*protocol.LeagueTopMenuInformationResult, []protocol.IDataObjectUnion, error) {
	state, err := s.ensureTripleCastEnrollment(ctx, accountID)
	if err != nil {
		return nil, nil, err
	}
	var rows []gameplayTripleCastRankingRow
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, a.public_user_id, m.triple_cast_master_id,
		       m.triple_cast_group_id, p.display_name,
		       COALESCE(b.current_class_type, ?) AS class_type, m.best_score,
		       m.enrolled_at, m.updated_at
		FROM triple_cast_group_members m
		JOIN auth_accounts a ON a.id = m.user_id
		JOIN user_profiles p ON p.user_id = m.user_id
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
		  AND COALESCE(b.current_class_type, ?) = ?
	`, int32(protocol.LeagueClassTypes_Rookie), state.Schedule.MasterID, state.InternalGroupID,
		int32(protocol.LeagueClassTypes_Rookie), int32(state.Basic.CurrentClassType)).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	members := gameplayRankTripleCastRows(rows, true)
	groupRanking := int32(0)
	scores := make([]int64, 0)
	for _, member := range members {
		if member.AccountID == accountID && member.GroupRank != nil {
			groupRanking = *member.GroupRank
		}
		if member.BestScore != nil {
			scores = append(scores, *member.BestScore)
		}
	}
	var master *protocol.TripleCastMaster
	if md := s.masterDB(); md != nil && md.TripleCastMaster != nil {
		if value, ok := md.TripleCastMaster.Find(state.Schedule.MasterID); ok {
			master = &value
		}
	}
	borders := gameplayCalculateTripleCastBorders(
		s.masterDB(), master, state.Basic.CurrentClassType, scores,
	)
	groupLowest := int32(len(rows))
	groupNumber := state.GroupNumber
	result := &protocol.LeagueTopMenuInformationResult{
		DisplayStartAt:         state.Schedule.DisplayStartAt.UTC(),
		CountingStartAt:        state.Schedule.CountingStartAt.UTC(),
		DisplayEndAt:           state.Schedule.DisplayEndAt.UTC(),
		MusicMasterId:          state.Schedule.MusicMasterID,
		LeagueGroupRanking:     groupRanking,
		UpClassBorderScore:     borders.UpScore,
		UpClassBorderRanking:   borders.UpRank,
		KeepClassBorderScore:   borders.KeepScore,
		KeepClassBorderRanking: borders.KeepRank,
		GroupLowestRank:        &groupLowest,
		IsParticipated:         state.GroupMember.BestScore != nil,
		EnrolledGroupNumber:    &groupNumber,
	}
	return result, gameplayTripleCastEnrollmentUpdates(state, state.PartyStateCreated), nil
}

type gameplayTripleCastHighScoreParty struct {
	ID             int64 `gorm:"column:id"`
	ProtocolID     int64 `gorm:"column:protocol_object_id"`
	GroupOrder     int32 `gorm:"column:group_order"`
	HighScore      int64 `gorm:"column:high_score"`
	ActingAbility  int64 `gorm:"column:acting_ability"`
	LeaderPosition int32 `gorm:"column:leader_position"`
	Difficulty     int32 `gorm:"column:difficulty"`
}

type gameplayTripleCastHighScoreSlot struct {
	HighScorePartyID                int64  `gorm:"column:high_score_party_id"`
	Position                        int32  `gorm:"column:position"`
	CharacterMasterID               int64  `gorm:"column:character_master_id"`
	CharacterLevel                  int32  `gorm:"column:character_level"`
	PosterMasterID                  *int64 `gorm:"column:poster_master_id"`
	PosterLevel                     *int32 `gorm:"column:poster_level"`
	PosterBreakthroughPhase         *int32 `gorm:"column:poster_breakthrough_phase"`
	AccessoryMasterID               *int64 `gorm:"column:accessory_master_id"`
	AccessoryLevel                  *int32 `gorm:"column:accessory_level"`
	CurrentStatusMessagePack        []byte `gorm:"column:current_status_msgpack"`
	CharacterTalentStage            int32  `gorm:"column:character_talent_stage"`
	CharacterAwakeningPhase         int32  `gorm:"column:character_awakening_phase"`
	CharacterDisplayAwakeningStatus bool   `gorm:"column:character_display_awakening_status"`
}

func (s *GameplayModesService) mapTripleCastSnapshotSlot(
	slot gameplayTripleCastHighScoreSlot,
) *protocol.LeaguePartySlotResult {
	md := s.masterDB()
	attribute := protocol.Attributes_Cute
	rarity := protocol.CharacterRarities_Rare1
	if md != nil && md.CharacterMaster != nil {
		if character, ok := md.CharacterMaster.Find(slot.CharacterMasterID); ok {
			attribute = character.Attribute
			rarity = character.Rarity
		}
	}
	var posterRarity *protocol.PossessionRarities
	if slot.PosterMasterID != nil && *slot.PosterMasterID > 0 && md != nil && md.PosterMaster != nil {
		if poster, ok := md.PosterMaster.Find(*slot.PosterMasterID); ok {
			value := poster.Rarity
			posterRarity = &value
		}
	}
	var accessoryRarity *protocol.PossessionRarities
	if slot.AccessoryMasterID != nil && *slot.AccessoryMasterID > 0 && md != nil && md.AccessoryMaster != nil {
		if accessory, ok := md.AccessoryMaster.Find(*slot.AccessoryMasterID); ok {
			value := accessory.Rarity
			accessoryRarity = &value
		}
	}
	var status protocol.Status
	if len(slot.CurrentStatusMessagePack) > 0 {
		_ = msgpack.Unmarshal(slot.CurrentStatusMessagePack, &status)
	}
	return &protocol.LeaguePartySlotResult{
		SlotPosition:            slot.Position,
		Position:                slot.Position,
		CharacterMasterId:       slot.CharacterMasterID,
		Attribute:               attribute,
		CharacterRarity:         rarity,
		CharacterLevel:          slot.CharacterLevel,
		PosterMasterId:          slot.PosterMasterID,
		PosterRarity:            posterRarity,
		PosterLevel:             slot.PosterLevel,
		PosterBreakthroughPhase: slot.PosterBreakthroughPhase,
		AccessoryMasterId:       slot.AccessoryMasterID,
		AccessoryRarity:         accessoryRarity,
		AccessoryLevel:          slot.AccessoryLevel,
		CurrentStatus: &protocol.SharedStatus{
			Vocal: status.Vocal, Expression: status.Expression, Concentration: status.Concentration,
		},
		CharacterTalentStage:            slot.CharacterTalentStage,
		CharacterAwakeningPhase:         slot.CharacterAwakeningPhase,
		CharacterDisplayAwakeningStatus: slot.CharacterDisplayAwakeningStatus,
	}
}

func (s *GameplayModesService) tripleCastSnapshotParties(
	ctx context.Context,
	accountID, masterID int64,
) ([]*protocol.TripleCastPartyResult, protocol.MusicDifficulties, bool) {
	var parties []gameplayTripleCastHighScoreParty
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, group_order, high_score, acting_ability,
		       leader_position, difficulty
		FROM triple_cast_high_score_parties
		WHERE user_id = ? AND triple_cast_master_id = ?
		ORDER BY group_order
	`, accountID, masterID).Scan(&parties).Error; err != nil || len(parties) != 3 {
		return nil, protocol.MusicDifficulties_None, false
	}
	for index, party := range parties {
		if party.GroupOrder != int32(index) {
			return nil, protocol.MusicDifficulties_None, false
		}
	}
	var slots []gameplayTripleCastHighScoreSlot
	partyIDs := make([]int64, 0, len(parties))
	for _, party := range parties {
		partyIDs = append(partyIDs, party.ID)
	}
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT high_score_party_id, position, character_master_id, character_level,
		       poster_master_id, poster_level, poster_breakthrough_phase,
		       accessory_master_id, accessory_level, current_status_msgpack,
		       character_talent_stage, character_awakening_phase,
		       character_display_awakening_status
		FROM triple_cast_high_score_party_slots
		WHERE high_score_party_id IN ? ORDER BY high_score_party_id, position
	`, partyIDs).Scan(&slots).Error; err != nil {
		return nil, protocol.MusicDifficulties_None, false
	}
	byParty := make(map[int64][]gameplayTripleCastHighScoreSlot, len(parties))
	for _, slot := range slots {
		byParty[slot.HighScorePartyID] = append(byParty[slot.HighScorePartyID], slot)
	}
	difficulty := protocol.MusicDifficulties(parties[0].Difficulty)
	if difficulty < protocol.MusicDifficulties_None || difficulty > protocol.MusicDifficulties_Olivier {
		difficulty = protocol.MusicDifficulties_None
	}
	out := make([]*protocol.TripleCastPartyResult, 0, 3)
	for _, party := range parties {
		partySlots := byParty[party.ID]
		if len(partySlots) != 5 {
			return nil, protocol.MusicDifficulties_None, false
		}
		mapped := make([]*protocol.LeaguePartySlotResult, 0, 5)
		for index, slot := range partySlots {
			if slot.Position != int32(index+1) {
				return nil, protocol.MusicDifficulties_None, false
			}
			mapped = append(mapped, s.mapTripleCastSnapshotSlot(slot))
		}
		out = append(out, &protocol.TripleCastPartyResult{
			Order: party.GroupOrder, Score: party.HighScore, Slots: mapped,
		})
	}
	return out, difficulty, true
}

func (s *GameplayModesService) tripleCastLegacyParties(
	ctx context.Context,
	accountID int64,
	master *protocol.TripleCastMaster,
	bestScore int64,
) ([]*protocol.TripleCastPartyResult, bool) {
	var selection struct {
		PartyOrder1 *int32 `gorm:"column:party_order_1"`
		PartyOrder2 *int32 `gorm:"column:party_order_2"`
		PartyOrder3 *int32 `gorm:"column:party_order_3"`
	}
	result := s.d.DB.WithContext(ctx).Raw(`
		SELECT party_order_1, party_order_2, party_order_3
		FROM triple_cast_user_basics WHERE user_id = ?
	`, accountID).Scan(&selection)
	if result.Error != nil || result.RowsAffected == 0 ||
		selection.PartyOrder1 == nil || selection.PartyOrder2 == nil || selection.PartyOrder3 == nil {
		return nil, false
	}
	orders := []int32{*selection.PartyOrder1, *selection.PartyOrder2, *selection.PartyOrder3}
	seen := make(map[int32]bool, 3)
	for _, order := range orders {
		if order < 0 || order > 11 || seen[order] {
			return nil, false
		}
		seen[order] = true
	}
	md := s.masterDB()
	out := make([]*protocol.TripleCastPartyResult, 0, 3)
	for groupOrder, sourceOrder := range orders {
		var party struct {
			ID             int64 `gorm:"column:id"`
			LeaderPosition int32 `gorm:"column:leader_position"`
		}
		partyResult := s.d.DB.WithContext(ctx).Raw(`
			SELECT id, leader_position FROM triple_cast_parties
			WHERE user_id = ? AND party_order = ?
		`, accountID, sourceOrder).Scan(&party)
		if partyResult.Error != nil || partyResult.RowsAffected == 0 {
			return nil, false
		}
		var rows []struct {
			Position                int32  `gorm:"column:position"`
			CharacterMasterID       int64  `gorm:"column:character_master_id"`
			CharacterLevel          int32  `gorm:"column:character_level"`
			CharacterTalentStage    int32  `gorm:"column:character_talent_stage"`
			CharacterAwakeningPhase int32  `gorm:"column:character_awakening_phase"`
			DisplayAwakeningStatus  bool   `gorm:"column:display_awakening_status"`
			PosterMasterID          *int64 `gorm:"column:poster_master_id"`
			PosterLevel             *int32 `gorm:"column:poster_level"`
			AccessoryMasterID       *int64 `gorm:"column:accessory_master_id"`
			AccessoryLevel          *int32 `gorm:"column:accessory_level"`
		}
		if err := s.d.DB.WithContext(ctx).Raw(`
			SELECT ts.position, c.character_master_id, c.level AS character_level,
			       c.talent_stage AS character_talent_stage,
			       c.awakening_level AS character_awakening_phase,
			       c.display_awakening_status,
			       pi.poster_master_id, pi.level AS poster_level,
			       ai.accessory_master_id, ai.level AS accessory_level
			FROM triple_cast_party_slots ts
			JOIN character_instances c
			  ON c.id = ts.character_instance_id AND c.user_id = ?
			LEFT JOIN poster_instances pi
			  ON pi.id = ts.poster_instance_id AND pi.user_id = ?
			LEFT JOIN accessory_instances ai
			  ON ai.id = ts.accessory_instance_id AND ai.user_id = ?
			WHERE ts.party_id = ?
			ORDER BY ts.position
		`, accountID, accountID, accountID, party.ID).Scan(&rows).Error; err != nil || len(rows) != 5 {
			return nil, false
		}
		slots := make([]*protocol.LeaguePartySlotResult, 0, 5)
		for index, row := range rows {
			if row.Position != int32(index+1) {
				return nil, false
			}
			attribute := protocol.Attributes_Cute
			rarity := protocol.CharacterRarities_Rare1
			var posterRarity *protocol.PossessionRarities
			if row.PosterMasterID != nil && *row.PosterMasterID > 0 && md != nil && md.PosterMaster != nil {
				if poster, ok := md.PosterMaster.Find(*row.PosterMasterID); ok &&
					gameplayValidPossessionRarity(poster.Rarity) {
					value := poster.Rarity
					posterRarity = &value
				}
			}
			var accessoryRarity *protocol.PossessionRarities
			if row.AccessoryMasterID != nil && *row.AccessoryMasterID > 0 &&
				md != nil && md.AccessoryMaster != nil {
				if accessory, ok := md.AccessoryMaster.Find(*row.AccessoryMasterID); ok &&
					gameplayValidPossessionRarity(accessory.Rarity) {
					value := accessory.Rarity
					accessoryRarity = &value
				}
			}
			value := int32(1000 + max(int32(1), row.CharacterLevel)*10)
			var posterBreakthrough *int32
			if row.PosterLevel != nil {
				zero := int32(0)
				posterBreakthrough = &zero
			}
			slots = append(slots, &protocol.LeaguePartySlotResult{
				SlotPosition:                    row.Position,
				Position:                        row.Position,
				CharacterMasterId:               row.CharacterMasterID,
				Attribute:                       attribute,
				CharacterRarity:                 rarity,
				CharacterLevel:                  row.CharacterLevel,
				PosterMasterId:                  row.PosterMasterID,
				PosterRarity:                    posterRarity,
				PosterLevel:                     row.PosterLevel,
				PosterBreakthroughPhase:         posterBreakthrough,
				AccessoryMasterId:               row.AccessoryMasterID,
				AccessoryRarity:                 accessoryRarity,
				AccessoryLevel:                  row.AccessoryLevel,
				CurrentStatus:                   &protocol.SharedStatus{Vocal: value, Expression: value, Concentration: value},
				CharacterTalentStage:            row.CharacterTalentStage,
				CharacterAwakeningPhase:         row.CharacterAwakeningPhase,
				CharacterDisplayAwakeningStatus: row.DisplayAwakeningStatus,
			})
		}
		score := int64(0)
		if groupOrder == 0 {
			score = bestScore
		}
		out = append(out, &protocol.TripleCastPartyResult{
			Order: int32(groupOrder), Score: score, Slots: slots,
		})
	}
	_ = master
	return out, true
}

func (s *GameplayModesService) buildTripleCastRankingResults(
	ctx context.Context,
	members []gameplayTripleCastRankingMember,
	master *protocol.TripleCastMaster,
	allowLegacyFallback bool,
) []*protocol.TripleCastPartyAndRankingResult {
	out := make([]*protocol.TripleCastPartyAndRankingResult, 0, len(members))
	for _, member := range members {
		parties := []*protocol.TripleCastPartyResult{}
		difficulty := protocol.MusicDifficulties_None
		if member.BestScore != nil {
			if mapped, mappedDifficulty, ok := s.tripleCastSnapshotParties(
				ctx, member.AccountID, member.TripleCastMasterID,
			); ok {
				parties = mapped
				difficulty = mappedDifficulty
			} else if allowLegacyFallback {
				if legacy, ok := s.tripleCastLegacyParties(
					ctx, member.AccountID, master, *member.BestScore,
				); ok {
					parties = legacy
					if master != nil {
						difficulty = master.MaxDifficulty
					}
				}
			}
		}
		bestScore := int64(0)
		if member.BestScore != nil {
			bestScore = *member.BestScore
		}
		out = append(out, &protocol.TripleCastPartyAndRankingResult{
			Rank:               member.GroupRank,
			UserId:             strconv.FormatInt(member.PublicUserID, 10),
			BestScore:          bestScore,
			TripleCastMasterId: member.TripleCastMasterID,
			ClassType:          protocol.LeagueClassTypes(member.ClassType),
			Difficulty:         difficulty,
			UserName:           member.DisplayName,
			Parties:            parties,
		})
	}
	return out
}

// GetTripleCastGroupRanking loads TripleCast group rankings for the user's group.
func (s *GameplayModesService) GetTripleCastGroupRanking(
	ctx context.Context,
	accountID, masterID int64,
) ([]*protocol.TripleCastPartyAndRankingResult, error) {
	if _, err := gameplayFindTripleCastMaster(s.masterDB(), masterID); err != nil {
		return nil, err
	}
	var membership struct {
		GroupID   int64 `gorm:"column:triple_cast_group_id"`
		ClassType int32 `gorm:"column:class_type"`
	}
	result := s.d.DB.WithContext(ctx).Raw(`
		SELECT m.triple_cast_group_id, COALESCE(b.current_class_type, ?) AS class_type
		FROM triple_cast_group_members m
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.user_id = ? AND m.triple_cast_master_id = ?
	`, int32(protocol.LeagueClassTypes_Rookie), accountID, masterID).Scan(&membership)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		schedule := s.findTripleCastSchedule(masterID)
		if schedule != nil && (schedule.Phase == gameplayTripleCastPlayable ||
			schedule.Phase == gameplayTripleCastCounting) {
			enrolled, err := s.ensureTripleCastEnrollment(ctx, accountID)
			if err != nil {
				return nil, err
			}
			if enrolled.Schedule.MasterID == masterID {
				membership.GroupID = enrolled.InternalGroupID
				membership.ClassType = int32(enrolled.Basic.CurrentClassType)
				result.RowsAffected = 1
			}
		}
	}
	if result.RowsAffected == 0 {
		return nil, gameplayError(http.StatusNotFound, "triple_cast_membership_not_found")
	}
	var rows []gameplayTripleCastRankingRow
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, a.public_user_id, m.triple_cast_master_id,
		       m.triple_cast_group_id, p.display_name,
		       COALESCE(b.current_class_type, ?) AS class_type, m.best_score,
		       m.enrolled_at, m.updated_at
		FROM triple_cast_group_members m
		JOIN auth_accounts a ON a.id = m.user_id
		JOIN user_profiles p ON p.user_id = m.user_id
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.triple_cast_group_id = ?
		  AND COALESCE(b.current_class_type, ?) = ?
	`, int32(protocol.LeagueClassTypes_Rookie), masterID, membership.GroupID,
		int32(protocol.LeagueClassTypes_Rookie), membership.ClassType).Scan(&rows).Error; err != nil {
		return nil, err
	}
	master, _ := gameplayFindTripleCastMaster(s.masterDB(), masterID)
	return s.buildTripleCastRankingResults(
		ctx, gameplayRankTripleCastRows(rows, true), master, true,
	), nil
}

// GetTripleCastGlobalRanking loads global TripleCast rankings.
func (s *GameplayModesService) GetTripleCastGlobalRanking(
	ctx context.Context,
	masterID int64,
) ([]*protocol.TripleCastPartyAndRankingResult, error) {
	master, err := gameplayFindTripleCastMaster(s.masterDB(), masterID)
	if err != nil {
		return nil, err
	}
	var rows []gameplayTripleCastRankingRow
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT m.user_id AS account_id, a.public_user_id, m.triple_cast_master_id,
		       m.triple_cast_group_id, p.display_name,
		       COALESCE(b.current_class_type, ?) AS class_type, m.best_score,
		       m.enrolled_at, m.updated_at
		FROM triple_cast_group_members m
		JOIN auth_accounts a ON a.id = m.user_id
		JOIN user_profiles p ON p.user_id = m.user_id
		LEFT JOIN triple_cast_user_basics b ON b.user_id = m.user_id
		WHERE m.triple_cast_master_id = ? AND m.best_score IS NOT NULL
	`, int32(protocol.LeagueClassTypes_Rookie), masterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return s.buildTripleCastRankingResults(
		ctx, gameplayRankTripleCastRows(rows, false), master, false,
	), nil
}

func gameplayFindTripleCastMaster(
	md *protocol.MasterDatabase,
	masterID int64,
) (*protocol.TripleCastMaster, error) {
	if md == nil || md.TripleCastMaster == nil || masterID <= 0 {
		return nil, gameplayError(http.StatusNotFound, "triple_cast_master_not_found")
	}
	value, ok := md.TripleCastMaster.Find(masterID)
	if !ok {
		return nil, gameplayError(http.StatusNotFound, "triple_cast_master_not_found")
	}
	return &value, nil
}
