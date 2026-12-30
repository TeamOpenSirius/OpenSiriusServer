package gameplay

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// TripleCast Schedule and Enrollment ///////////////////

type gameplayTripleCastPhase int

const (
	gameplayTripleCastUpcoming gameplayTripleCastPhase = iota
	gameplayTripleCastPlayable
	gameplayTripleCastCounting
	gameplayTripleCastClosed
)

type gameplayTripleCastSchedule struct {
	MasterID                 int64
	SeasonMasterID           *int64
	DisplayStartAt           time.Time
	CountingStartAt          time.Time
	DisplayEndAt             time.Time
	MusicMasterID            int64
	LeagueClassGroupMasterID *int64
	Phase                    gameplayTripleCastPhase
	Selection                string
}

type gameplayTripleCastEnrollment struct {
	Schedule           *gameplayTripleCastSchedule
	Basic              *protocol.TripleCastBasic
	GroupMember        *protocol.TripleCastGroupMember
	InternalGroupID    int64
	GroupNumber        int32
	Parties            []*protocol.TripleCastParty
	PartySlots         []*protocol.TripleCastPartySlot
	BasicCreated       bool
	BasicChanged       bool
	GroupMemberCreated bool
	PartyStateCreated  bool
}

func gameplayTripleCastCaptureFallback() *gameplayTripleCastSchedule {
	seasonID := int64(2)
	return &gameplayTripleCastSchedule{
		MasterID:        3029,
		SeasonMasterID:  &seasonID,
		DisplayStartAt:  time.Date(2026, 5, 15, 5, 0, 0, 0, time.UTC),
		CountingStartAt: time.Date(2026, 5, 28, 0, 0, 0, 0, time.UTC),
		DisplayEndAt:    time.Date(2026, 6, 1, 5, 0, 0, 0, time.UTC),
		MusicMasterID:   10030,
		Phase:           gameplayTripleCastClosed,
		Selection:       "capture_fallback",
	}
}

func gameplayTripleCastScheduleFromMaster(
	value protocol.TripleCastMaster,
	now time.Time,
) *gameplayTripleCastSchedule {
	if value.Id <= 0 || value.MusicMasterId <= 0 || value.DisplayStartAt.IsZero() ||
		value.CountingStartAt.IsZero() || value.DisplayEndAt.IsZero() {
		return nil
	}
	displayStart := gameplayMasterJstInstant(value.DisplayStartAt)
	countingStart := gameplayMasterJstInstant(value.CountingStartAt)
	displayEnd := gameplayMasterJstInstant(value.DisplayEndAt)
	if !displayStart.Before(countingStart) || countingStart.After(displayEnd) {
		return nil
	}
	phase := gameplayTripleCastClosed
	selection := "past"
	switch {
	case now.Before(displayStart):
		phase = gameplayTripleCastUpcoming
		selection = "upcoming"
	case now.Before(countingStart):
		phase = gameplayTripleCastPlayable
		selection = "playable"
	case now.Before(displayEnd):
		phase = gameplayTripleCastCounting
		selection = "counting"
	}
	seasonID := value.TripleCastSeasonMasterId
	classGroupID := value.LeagueClassGroupMasterId
	return &gameplayTripleCastSchedule{
		MasterID:                 value.Id,
		SeasonMasterID:           &seasonID,
		DisplayStartAt:           displayStart,
		CountingStartAt:          countingStart,
		DisplayEndAt:             displayEnd,
		MusicMasterID:            value.MusicMasterId,
		LeagueClassGroupMasterID: &classGroupID,
		Phase:                    phase,
		Selection:                selection,
	}
}

func (s *GameplayModesService) gameplayTripleCastSchedules() []*gameplayTripleCastSchedule {
	md := s.masterDB()
	if md == nil || md.TripleCastMaster == nil {
		return []*gameplayTripleCastSchedule{}
	}
	now := s.nowTime()
	out := make([]*gameplayTripleCastSchedule, 0)
	for _, value := range md.TripleCastMaster.All() {
		if schedule := gameplayTripleCastScheduleFromMaster(value, now); schedule != nil {
			out = append(out, schedule)
		}
	}
	return out
}

func (s *GameplayModesService) selectTripleCastSchedule() *gameplayTripleCastSchedule {
	candidates := s.gameplayTripleCastSchedules()
	if len(candidates) == 0 {
		return gameplayTripleCastCaptureFallback()
	}
	now := s.nowTime()
	var current *gameplayTripleCastSchedule
	for _, candidate := range candidates {
		if now.Before(candidate.DisplayStartAt) || !now.Before(candidate.DisplayEndAt) {
			continue
		}
		if current == nil || candidate.DisplayStartAt.After(current.DisplayStartAt) ||
			(candidate.DisplayStartAt.Equal(current.DisplayStartAt) && candidate.MasterID > current.MasterID) {
			current = candidate
		}
	}
	if current != nil {
		return current
	}
	var upcoming *gameplayTripleCastSchedule
	for _, candidate := range candidates {
		if !candidate.DisplayStartAt.After(now) {
			continue
		}
		if upcoming == nil || candidate.DisplayStartAt.Before(upcoming.DisplayStartAt) ||
			(candidate.DisplayStartAt.Equal(upcoming.DisplayStartAt) && candidate.MasterID < upcoming.MasterID) {
			upcoming = candidate
		}
	}
	if upcoming != nil {
		return upcoming
	}
	var past *gameplayTripleCastSchedule
	for _, candidate := range candidates {
		if candidate.DisplayEndAt.After(now) {
			continue
		}
		if past == nil || candidate.DisplayEndAt.After(past.DisplayEndAt) ||
			(candidate.DisplayEndAt.Equal(past.DisplayEndAt) && candidate.MasterID > past.MasterID) {
			past = candidate
		}
	}
	if past != nil {
		return past
	}
	return gameplayTripleCastCaptureFallback()
}

func (s *GameplayModesService) findTripleCastSchedule(masterID int64) *gameplayTripleCastSchedule {
	if masterID <= 0 {
		return nil
	}
	md := s.masterDB()
	if md == nil || md.TripleCastMaster == nil {
		return nil
	}
	value, ok := md.TripleCastMaster.Find(masterID)
	if !ok {
		return nil
	}
	return gameplayTripleCastScheduleFromMaster(value, s.nowTime())
}

func (s *GameplayModesService) ensureTripleCastEnrollment(
	ctx context.Context,
	accountID int64,
) (*gameplayTripleCastEnrollment, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	schedule := s.selectTripleCastSchedule()
	now := s.nowMs()
	var state *gameplayTripleCastEnrollment
	err := s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var basic struct {
			ProtocolObjectID                   int64  `gorm:"column:protocol_object_id"`
			StarEnrollCount                    int32  `gorm:"column:star_enroll_count"`
			DaiStarEnrollCount                 int32  `gorm:"column:dai_star_enroll_count"`
			CurrentClassType                   int32  `gorm:"column:current_class_type"`
			BestClassType                      int32  `gorm:"column:best_class_type"`
			LastJoinedTripleCastSeasonMasterID *int64 `gorm:"column:last_joined_triple_cast_season_master_id"`
			PartyOrder1                        *int32 `gorm:"column:party_order_1"`
			PartyOrder2                        *int32 `gorm:"column:party_order_2"`
			PartyOrder3                        *int32 `gorm:"column:party_order_3"`
		}
		result := tx.WithContext(ctx).Raw(`
			SELECT protocol_object_id, star_enroll_count, dai_star_enroll_count,
			       current_class_type, best_class_type, last_joined_triple_cast_season_master_id,
			       party_order_1, party_order_2, party_order_3
			FROM triple_cast_user_basics WHERE user_id = ?
		`, accountID).Scan(&basic)
		if result.Error != nil {
			return result.Error
		}
		basicCreated := result.RowsAffected == 0
		basicChanged := false
		if basicCreated {
			protocolID, err := db.NextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_user_basics
					(user_id, protocol_object_id, star_enroll_count, dai_star_enroll_count,
					 current_class_type, best_class_type, last_joined_triple_cast_season_master_id,
					 party_order_1, party_order_2, party_order_3, created_at, updated_at, revision)
				VALUES (?, ?, 0, 0, ?, ?, ?, 0, 1, 2, ?, ?, 1)
			`, accountID, protocolID, int32(protocol.LeagueClassTypes_Rookie),
				int32(protocol.LeagueClassTypes_None), schedule.SeasonMasterID, now, now).Error; err != nil {
				return err
			}
			basic.ProtocolObjectID = protocolID
			basic.CurrentClassType = int32(protocol.LeagueClassTypes_Rookie)
			basic.BestClassType = int32(protocol.LeagueClassTypes_None)
			basic.LastJoinedTripleCastSeasonMasterID = schedule.SeasonMasterID
			zero, one, two := int32(0), int32(1), int32(2)
			basic.PartyOrder1, basic.PartyOrder2, basic.PartyOrder3 = &zero, &one, &two
		} else {
			if schedule.SeasonMasterID != nil &&
				(basic.LastJoinedTripleCastSeasonMasterID == nil ||
					*basic.LastJoinedTripleCastSeasonMasterID != *schedule.SeasonMasterID) {
				basic.LastJoinedTripleCastSeasonMasterID = schedule.SeasonMasterID
				basicChanged = true
			}
			if basic.PartyOrder1 == nil && basic.PartyOrder2 == nil && basic.PartyOrder3 == nil {
				zero, one, two := int32(0), int32(1), int32(2)
				basic.PartyOrder1, basic.PartyOrder2, basic.PartyOrder3 = &zero, &one, &two
				basicChanged = true
			}
			if basicChanged {
				if err := tx.WithContext(ctx).Exec(`
					UPDATE triple_cast_user_basics
					SET last_joined_triple_cast_season_master_id = ?,
					    party_order_1 = ?, party_order_2 = ?, party_order_3 = ?,
					    updated_at = ?, revision = revision + 1
					WHERE user_id = ?
				`, basic.LastJoinedTripleCastSeasonMasterID, basic.PartyOrder1, basic.PartyOrder2,
					basic.PartyOrder3, now, accountID).Error; err != nil {
					return err
				}
			}
		}

		var group struct {
			ID int64 `gorm:"column:id"`
		}
		groupResult := tx.WithContext(ctx).Raw(`
			SELECT id FROM triple_cast_groups
			WHERE triple_cast_master_id = ? AND group_number = 19
		`, schedule.MasterID).Scan(&group)
		if groupResult.Error != nil {
			return groupResult.Error
		}
		if groupResult.RowsAffected == 0 {
			groupID, err := db.NextProtocolObjectID(ctx, tx)
			if err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_groups
					(id, triple_cast_master_id, group_number, capacity, created_at, updated_at)
				VALUES (?, ?, 19, 100, ?, ?)
			`, groupID, schedule.MasterID, now, now).Error; err != nil {
				return err
			}
			group.ID = groupID
		}

		var member struct {
			TripleCastGroupID int64  `gorm:"column:triple_cast_group_id"`
			GroupNumber       int32  `gorm:"column:group_number"`
			ProtocolGroupID   int64  `gorm:"column:protocol_group_id"`
			BestScore         *int64 `gorm:"column:best_score"`
		}
		memberResult := tx.WithContext(ctx).Raw(`
			SELECT triple_cast_group_id, group_number, protocol_group_id, best_score
			FROM triple_cast_group_members
			WHERE user_id = ? AND triple_cast_master_id = ?
		`, accountID, schedule.MasterID).Scan(&member)
		if memberResult.Error != nil {
			return memberResult.Error
		}
		memberCreated := memberResult.RowsAffected == 0
		if memberCreated {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_group_members
					(user_id, triple_cast_master_id, triple_cast_group_id, group_number,
					 protocol_group_id, enrolled_at, updated_at, revision)
				VALUES (?, ?, ?, 19, 0, ?, ?, 1)
			`, accountID, schedule.MasterID, group.ID, now, now).Error; err != nil {
				return err
			}
			member.TripleCastGroupID = group.ID
			member.GroupNumber = 19
		}
		memberGroupID := member.TripleCastGroupID
		if member.ProtocolGroupID > 0 {
			memberGroupID = member.ProtocolGroupID
		}

		parties, slots, partyCreated, err := s.ensureTripleCastParties(ctx, tx, accountID, now)
		if err != nil {
			return err
		}
		state = &gameplayTripleCastEnrollment{
			Schedule: schedule,
			Basic: &protocol.TripleCastBasic{
				Id:                                 basic.ProtocolObjectID,
				StarEnrollCount:                    basic.StarEnrollCount,
				DaiStarEnrollCount:                 basic.DaiStarEnrollCount,
				CurrentClassType:                   protocol.LeagueClassTypes(basic.CurrentClassType),
				BestClassType:                      protocol.LeagueClassTypes(basic.BestClassType),
				LastJoinedTripleCastSeasonMasterId: basic.LastJoinedTripleCastSeasonMasterID,
				PartyOrder1:                        basic.PartyOrder1,
				PartyOrder2:                        basic.PartyOrder2,
				PartyOrder3:                        basic.PartyOrder3,
			},
			GroupMember: &protocol.TripleCastGroupMember{
				TripleCastGroupId:  memberGroupID,
				TripleCastMasterId: schedule.MasterID,
				BestScore:          member.BestScore,
			},
			InternalGroupID:    member.TripleCastGroupID,
			GroupNumber:        member.GroupNumber,
			Parties:            parties,
			PartySlots:         slots,
			BasicCreated:       basicCreated,
			BasicChanged:       basicChanged,
			GroupMemberCreated: memberCreated,
			PartyStateCreated:  partyCreated,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return state, nil
}

func (s *GameplayModesService) ensureTripleCastParties(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	now int64,
) ([]*protocol.TripleCastParty, []*protocol.TripleCastPartySlot, bool, error) {
	var characters []struct {
		ID               int64 `gorm:"column:id"`
		ProtocolObjectID int64 `gorm:"column:protocol_object_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id FROM character_instances
		WHERE user_id = ?
		ORDER BY character_master_id, protocol_object_id
	`, accountID).Scan(&characters).Error; err != nil {
		return nil, nil, false, err
	}
	if len(characters) == 0 {
		return nil, nil, false, gameplayError(http.StatusInternalServerError, "triple_cast_character_missing")
	}
	characterProtocolIDs := make(map[int64]int64, len(characters))
	for _, character := range characters {
		characterProtocolIDs[character.ID] = character.ProtocolObjectID
	}
	type partyRow struct {
		ID               int64  `gorm:"column:id"`
		ProtocolObjectID int64  `gorm:"column:protocol_object_id"`
		PartyOrder       int32  `gorm:"column:party_order"`
		Name             string `gorm:"column:name"`
		LeaderPosition   int32  `gorm:"column:leader_position"`
	}
	var existingParties []partyRow
	if err := tx.WithContext(ctx).Raw(`
		SELECT id, protocol_object_id, party_order, name, leader_position
		FROM triple_cast_parties WHERE user_id = ? ORDER BY party_order
	`, accountID).Scan(&existingParties).Error; err != nil {
		return nil, nil, false, err
	}
	partyByOrder := make(map[int32]*partyRow, len(existingParties))
	for _, party := range existingParties {
		copyParty := party
		partyByOrder[party.PartyOrder] = &copyParty
	}
	created := false
	for order := int32(0); order < 12; order++ {
		if partyByOrder[order] != nil {
			continue
		}
		protocolID, err := db.NextProtocolObjectID(ctx, tx)
		if err != nil {
			return nil, nil, false, err
		}
		name := fmt.Sprintf("グループ%d", order+1)
		var internalID int64
		if err := tx.WithContext(ctx).Raw(`
			INSERT INTO triple_cast_parties
				(user_id, protocol_object_id, party_order, name, leader_position, created_at, updated_at, revision)
			VALUES (?, ?, ?, ?, 1, ?, ?, 1)
			RETURNING id
		`, accountID, protocolID, order, name, now, now).Scan(&internalID).Error; err != nil {
			return nil, nil, false, err
		}
		partyByOrder[order] = &partyRow{internalID, protocolID, order, name, 1}
		created = true
	}
	partyIDs := make([]int64, 0, 12)
	for order := int32(0); order < 12; order++ {
		partyIDs = append(partyIDs, partyByOrder[order].ID)
	}
	var existingSlots []struct {
		PartyID                 int64  `gorm:"column:party_id"`
		ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
		Position                int32  `gorm:"column:position"`
		CharacterInstanceID     int64  `gorm:"column:character_instance_id"`
		PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
		AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
		BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT party_id, protocol_object_id, position, character_instance_id,
		       poster_instance_id, accessory_instance_id, bonus_ability_enable_flags
		FROM triple_cast_party_slots
		WHERE party_id IN ?
		ORDER BY party_id, position
	`, partyIDs).Scan(&existingSlots).Error; err != nil {
		return nil, nil, false, err
	}
	occupied := make(map[[2]int64]bool, len(existingSlots))
	for _, slot := range existingSlots {
		occupied[[2]int64{slot.PartyID, int64(slot.Position)}] = true
	}
	for order := int32(0); order < 12; order++ {
		partyID := partyByOrder[order].ID
		for position := int32(1); position <= 5; position++ {
			if occupied[[2]int64{partyID, int64(position)}] {
				continue
			}
			protocolID, err := db.NextProtocolObjectID(ctx, tx)
			if err != nil {
				return nil, nil, false, err
			}
			character := characters[(int(order)*5+int(position)-1)%len(characters)]
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO triple_cast_party_slots
					(party_id, protocol_object_id, position, character_instance_id,
					 bonus_ability_enable_flags, created_at, updated_at, revision)
				VALUES (?, ?, ?, ?, 0, ?, ?, 1)
			`, partyID, protocolID, position, character.ID, now, now).Error; err != nil {
				return nil, nil, false, err
			}
			created = true
		}
	}
	var allSlots []struct {
		PartyID                 int64  `gorm:"column:party_id"`
		ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
		Position                int32  `gorm:"column:position"`
		CharacterInstanceID     int64  `gorm:"column:character_instance_id"`
		PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
		AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
		BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT party_id, protocol_object_id, position, character_instance_id,
		       poster_instance_id, accessory_instance_id, bonus_ability_enable_flags
		FROM triple_cast_party_slots WHERE party_id IN ? ORDER BY party_id, position
	`, partyIDs).Scan(&allSlots).Error; err != nil {
		return nil, nil, false, err
	}
	partyOrderByID := make(map[int64]int32, len(partyByOrder))
	for order, party := range partyByOrder {
		partyOrderByID[party.ID] = order
	}
	sort.SliceStable(allSlots, func(i, j int) bool {
		leftOrder := partyOrderByID[allSlots[i].PartyID]
		rightOrder := partyOrderByID[allSlots[j].PartyID]
		if leftOrder != rightOrder {
			return leftOrder < rightOrder
		}
		return allSlots[i].Position < allSlots[j].Position
	})
	parties := make([]*protocol.TripleCastParty, 0, 12)
	for order := int32(0); order < 12; order++ {
		party := partyByOrder[order]
		parties = append(parties, &protocol.TripleCastParty{
			Id: party.ProtocolObjectID, Order: party.PartyOrder, Name: party.Name,
			LeaderPosition: party.LeaderPosition,
		})
	}
	slots := make([]*protocol.TripleCastPartySlot, 0, len(allSlots))
	for _, slot := range allSlots {
		var partyOrder int32
		var partyProtocolID int64
		for order := int32(0); order < 12; order++ {
			if partyByOrder[order].ID == slot.PartyID {
				partyOrder = order
				partyProtocolID = partyByOrder[order].ProtocolObjectID
				break
			}
		}
		_ = partyOrder
		slots = append(slots, &protocol.TripleCastPartySlot{
			Id: slot.ProtocolObjectID, PartyId: partyProtocolID, Position: slot.Position,
			CharacterId: characterProtocolIDs[slot.CharacterInstanceID],
			PosterId:    slot.PosterInstanceID, AccessoryId: slot.AccessoryInstanceID,
			BonusAbilityEnableFlags: protocol.BonusAbilityEnableFlags(slot.BonusAbilityEnableFlags),
		})
	}
	return parties, slots, created, nil
}

func gameplayTripleCastEnrollmentUpdates(
	state *gameplayTripleCastEnrollment,
	includePartyState bool,
) []protocol.IDataObjectUnion {
	updates := make([]protocol.IDataObjectUnion, 0, 74)
	if state.BasicCreated || state.BasicChanged {
		updates = append(updates, protocol.IDataObjectUnion{Value: state.Basic})
	}
	updates = append(updates, protocol.IDataObjectUnion{Value: state.GroupMember})
	if includePartyState {
		for _, party := range state.Parties {
			updates = append(updates, protocol.IDataObjectUnion{Value: party})
		}
		for _, slot := range state.PartySlots {
			updates = append(updates, protocol.IDataObjectUnion{Value: slot})
		}
	}
	return updates
}

// GetTripleCastRoot loads the TripleCast root state and pending rewards for a user.
func (s *GameplayModesService) GetTripleCastRoot(
	ctx context.Context,
	accountID int64,
) (*protocol.LeagueReceiveResults, []protocol.IDataObjectUnion, error) {
	state, err := s.ensureTripleCastEnrollment(ctx, accountID)
	if err != nil {
		return nil, nil, err
	}
	updates := gameplayTripleCastEnrollmentUpdates(state, true)
	now := s.nowMs()
	err = s.withSerializableTx(ctx, func(tx *gorm.DB) error {
		var histories []struct {
			TripleCastMasterID int64 `gorm:"column:triple_cast_master_id"`
			ClassType          int32 `gorm:"column:class_type"`
			HistoryCount       int32 `gorm:"column:history_count"`
			IsPlayed           bool  `gorm:"column:is_played"`
			ClassChangeType    int32 `gorm:"column:class_change_type"`
			GroupRank          int32 `gorm:"column:group_rank"`
			GlobalRank         int32 `gorm:"column:global_rank"`
			AllClassGlobalRank int32 `gorm:"column:all_class_global_rank"`
		}
		if err := tx.WithContext(ctx).Raw(`
			SELECT triple_cast_master_id, class_type, history_count, is_played,
			       class_change_type, group_rank, global_rank, all_class_global_rank
			FROM triple_cast_history_states
			WHERE user_id = ? AND NOT is_sended_reward
			ORDER BY triple_cast_master_id
		`, accountID).Scan(&histories).Error; err != nil {
			return err
		}
		for _, history := range histories {
			if err := tx.WithContext(ctx).Exec(`
				UPDATE triple_cast_history_states
				SET is_sended_reward = true, updated_at = ?, revision = revision + 1
				WHERE user_id = ? AND triple_cast_master_id = ?
			`, now, accountID, history.TripleCastMasterID).Error; err != nil {
				return err
			}
			updates = append(updates, protocol.IDataObjectUnion{Value: &protocol.TripleCastHistory{
				TripleCastMasterId: history.TripleCastMasterID,
				ClassType:          protocol.LeagueClassTypes(history.ClassType),
				HistoryCount:       history.HistoryCount,
				IsSendedReward:     true,
				IsPlayed:           history.IsPlayed,
				ClassChangeType:    protocol.LeagueClassChangeTypes(history.ClassChangeType),
				GroupRank:          history.GroupRank,
				GlobalRank:         history.GlobalRank,
				AllClassGlobalRank: history.AllClassGlobalRank,
			}})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return emptyLeagueReceiveResults(), updates, nil
}
