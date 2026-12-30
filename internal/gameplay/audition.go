package gameplay

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Audition Information, Snapshots, and Party Queries ///////////////////

// AuditionPartySettlement describes a single audition party clear to settle.
type AuditionPartySettlement struct {
	AccountID         int64
	AuditionMasterID  int64
	MusicMasterID     int64
	Score             int64
	Difficulty        protocol.MusicDifficulties
	RateGrade         protocol.AchievementRateGrades
	PartySnapshotJSON string
	CompletedAtMs     int64
}

// AuditionSettlementResult summarizes an audition settlement outcome.
type AuditionSettlementResult struct {
	BeforePhase       uint8
	AfterPhase        uint8
	Rewards           []*protocol.ReceivedThing
	ClearedStageCount int32
	Updates           []protocol.IDataObjectUnion
}

// AuditionCopyResult bundles the boolean result and mutated party updates of a copy.
type AuditionCopyResult struct {
	Result  *protocol.BooleanResult
	Updates []protocol.IDataObjectUnion
}

type gameplayAuditionPhase struct {
	ID               int64
	AuditionMasterID int64
	Phase            int32
	ClearScore       int64
	RewardPackageID  int64
}

func gameplayAuditionPhases(md *protocol.MasterDatabase, auditionMasterID int64) ([]gameplayAuditionPhase, error) {
	if md == nil || md.AuditionMaster == nil {
		return nil, gameplayError(http.StatusBadRequest, "audition_master_not_found")
	}
	if auditionMasterID <= 0 {
		return nil, gameplayError(http.StatusBadRequest, "audition_master_not_found")
	}
	if _, ok := md.AuditionMaster.Find(auditionMasterID); !ok {
		return nil, gameplayError(http.StatusBadRequest, "audition_master_not_found")
	}
	if md.AuditionPhaseMaster == nil {
		return nil, gameplayError(http.StatusInternalServerError, "audition_phase_master_not_found")
	}
	phases := make([]gameplayAuditionPhase, 0)
	for _, row := range md.AuditionPhaseMaster.All() {
		if row.AuditionasterId != auditionMasterID || row.Phase == 0 || int32(row.Phase) > 255 {
			continue
		}
		phases = append(phases, gameplayAuditionPhase{
			ID:               row.Id,
			AuditionMasterID: row.AuditionasterId,
			Phase:            int32(row.Phase),
			ClearScore:       row.ClearScore,
			RewardPackageID:  row.AuditionRewardPackageMasterId,
		})
	}
	sort.Slice(phases, func(i, j int) bool {
		if phases[i].Phase != phases[j].Phase {
			return phases[i].Phase < phases[j].Phase
		}
		return phases[i].ID < phases[j].ID
	})
	if len(phases) == 0 {
		return nil, gameplayError(http.StatusInternalServerError, "audition_phase_master_not_found")
	}
	return phases, nil
}

type gameplayStatusSnapshot struct {
	Concentration int32 `json:"Concentration"`
	Expression    int32 `json:"Expression"`
	Vocal         int32 `json:"Vocal"`
	TotalStatus   int32 `json:"TotalStatus,omitempty"`
}

type gameplayAuditionSlotSnapshot struct {
	Position                        int32                   `json:"Position"`
	CharacterID                     int64                   `json:"CharacterId"`
	CharacterMasterID               int64                   `json:"CharacterMasterId"`
	CharacterLevel                  int32                   `json:"CharacterLevel"`
	CharacterTalentStage            int32                   `json:"CharacterTalentStage"`
	CharacterAwakeningPhase         int32                   `json:"CharacterAwakeningPhase"`
	PosterID                        *int64                  `json:"PosterId"`
	PosterMasterID                  *int64                  `json:"PosterMasterId"`
	PosterLevel                     *int32                  `json:"PosterLevel"`
	PosterBreakthroughPhase         *int32                  `json:"PosterBreakthroughPhase"`
	AccessoryID                     *int64                  `json:"AccessoryId"`
	AccessoryMasterID               *int64                  `json:"AccessoryMasterId"`
	AccessoryLevel                  *int32                  `json:"AccessoryLevel"`
	StarRank                        int32                   `json:"StarRank"`
	CurrentStatus                   *gameplayStatusSnapshot `json:"CurrentStatus"`
	CharacterDisplayAwakeningStatus bool                    `json:"CharacterDisplayAwakeningStatus"`
}

type gameplayAuditionPartySnapshot struct {
	LeaderPosition int32                           `json:"LeaderPosition"`
	Slots          []*gameplayAuditionSlotSnapshot `json:"Slots"`
}

type gameplayAuditionPartyInput struct {
	LeaderPosition  int32                              `json:"LeaderPosition"`
	Slots           []*gameplayAuditionSlotInput       `json:"Slots"`
	OpeningStatuses map[string]*gameplayStatusSnapshot `json:"OpeningStatuses"`
}

type gameplayAuditionSlotInput struct {
	Position                        int32                   `json:"Position"`
	CharacterID                     int64                   `json:"CharacterId"`
	CharacterMasterID               int64                   `json:"CharacterMasterId"`
	CharacterLevel                  int32                   `json:"CharacterLevel"`
	Level                           int32                   `json:"Level"`
	CharacterTalentStage            int32                   `json:"CharacterTalentStage"`
	TalentStage                     int32                   `json:"TalentStage"`
	CharacterAwakeningPhase         int32                   `json:"CharacterAwakeningPhase"`
	AwakeningPhase                  int32                   `json:"AwakeningPhase"`
	PosterID                        *int64                  `json:"PosterId"`
	PosterMasterID                  *int64                  `json:"PosterMasterId"`
	PosterLevel                     *int32                  `json:"PosterLevel"`
	PosterBreakthroughPhase         *int32                  `json:"PosterBreakthroughPhase"`
	AccessoryID                     *int64                  `json:"AccessoryId"`
	AccessoryMasterID               *int64                  `json:"AccessoryMasterId"`
	AccessoryLevel                  *int32                  `json:"AccessoryLevel"`
	StarRank                        int32                   `json:"StarRank"`
	CurrentStatus                   *gameplayStatusSnapshot `json:"CurrentStatus"`
	CharacterDisplayAwakeningStatus bool                    `json:"CharacterDisplayAwakeningStatus"`
}

type gameplayAuditionSnapshotRow struct {
	ID               int64  `gorm:"column:id"`
	AuditionMasterID int64  `gorm:"column:audition_master_id"`
	ClearedPhase     int32  `gorm:"column:cleared_phase"`
	Score            int64  `gorm:"column:score"`
	Difficulty       int32  `gorm:"column:difficulty"`
	RateGrade        int32  `gorm:"column:rate_grade"`
	SnapshotJSON     string `gorm:"column:snapshot_json"`
	UpdatedAt        int64  `gorm:"column:updated_at"`
	UserName         string `gorm:"column:user_name"`
	PlayerRank       int32  `gorm:"column:player_rank"`
}

func gameplayValidAuditionSnapshot(snapshot *gameplayAuditionPartySnapshot) bool {
	if snapshot == nil || snapshot.LeaderPosition < 1 || snapshot.LeaderPosition > 5 || len(snapshot.Slots) != 5 {
		return false
	}
	positions := make(map[int32]bool, 5)
	for _, slot := range snapshot.Slots {
		if slot == nil || slot.Position < 1 || slot.Position > 5 ||
			slot.CharacterID <= 0 || slot.CharacterMasterID <= 0 || slot.CharacterLevel <= 0 ||
			slot.CurrentStatus == nil {
			return false
		}
		positions[slot.Position] = true
	}
	return len(positions) == 5
}

func gameplayMapAuditionParty(row gameplayAuditionSnapshotRow) *protocol.AuditionClearParty {
	var snapshot gameplayAuditionPartySnapshot
	if err := json.Unmarshal([]byte(row.SnapshotJSON), &snapshot); err != nil || !gameplayValidAuditionSnapshot(&snapshot) {
		return nil
	}
	sort.Slice(snapshot.Slots, func(i, j int) bool {
		return snapshot.Slots[i].Position < snapshot.Slots[j].Position
	})
	difficulty := protocol.MusicDifficulties_None
	if row.Difficulty >= int32(protocol.MusicDifficulties_None) && row.Difficulty <= int32(protocol.MusicDifficulties_Olivier) {
		difficulty = protocol.MusicDifficulties(row.Difficulty)
	}
	rateGrade := protocol.AchievementRateGrades_None
	if row.RateGrade >= int32(protocol.AchievementRateGrades_None) && row.RateGrade <= int32(protocol.AchievementRateGrades_SSS) {
		rateGrade = protocol.AchievementRateGrades(row.RateGrade)
	}
	slots := make([]*protocol.AuditionClearPartySlot, 0, len(snapshot.Slots))
	for _, slot := range snapshot.Slots {
		slots = append(slots, &protocol.AuditionClearPartySlot{
			Position:                slot.Position,
			CharacterMasterId:       slot.CharacterMasterID,
			CharacterLevel:          slot.CharacterLevel,
			CharacterTalentStage:    slot.CharacterTalentStage,
			CharacterAwakeningPhase: slot.CharacterAwakeningPhase,
			PosterMasterId:          slot.PosterMasterID,
			PosterLevel:             slot.PosterLevel,
			PosterBreakthroughPhase: slot.PosterBreakthroughPhase,
			AccessoryMasterId:       slot.AccessoryMasterID,
			AccessoryLevel:          slot.AccessoryLevel,
			StarRank:                slot.StarRank,
			TalentStage:             slot.CharacterTalentStage,
			AwakeningPhase:          int64(slot.CharacterAwakeningPhase),
			CurrentStatus: &protocol.SharedStatus{
				Concentration: slot.CurrentStatus.Concentration,
				Expression:    slot.CurrentStatus.Expression,
				Vocal:         slot.CurrentStatus.Vocal,
			},
			CharacterDisplayAwakeningStatus: slot.CharacterDisplayAwakeningStatus,
		})
	}
	return &protocol.AuditionClearParty{
		Id:             row.ID,
		Score:          row.Score,
		Difficulty:     difficulty,
		Slots:          slots,
		UserName:       row.UserName,
		RateGrade:      rateGrade,
		PlayerRank:     strconv.Itoa(int(row.PlayerRank)),
		LeaderPosition: snapshot.LeaderPosition,
	}
}

// GetAuditionInformation loads audition clear progress and phase information for the authenticated user.
func (s *GameplayModesService) GetAuditionInformation(
	ctx context.Context,
	auditionMasterID int64,
) (*protocol.AuditionClearedInformationResult, error) {
	md := s.masterDB()
	phases, err := gameplayAuditionPhases(md, auditionMasterID)
	if err != nil {
		return nil, err
	}
	phaseSet := make(map[int32]bool, len(phases))
	for _, phase := range phases {
		phaseSet[phase.Phase] = true
	}
	var rows []gameplayAuditionSnapshotRow
	if err := s.d.DB.WithContext(ctx).Raw(`
		SELECT s.id, s.audition_master_id, s.cleared_phase, s.score, s.difficulty,
		       s.rate_grade, s.party_snapshot_json::text AS snapshot_json, s.updated_at,
		       p.display_name AS user_name, p.player_rank
		FROM audition_clear_party_snapshots s
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.audition_master_id = ?
		ORDER BY s.cleared_phase, s.score DESC, s.updated_at, s.id
	`, auditionMasterID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	grouped := make(map[int32][]*protocol.AuditionClearParty)
	for _, row := range rows {
		if !phaseSet[row.ClearedPhase] || len(grouped[row.ClearedPhase]) >= 3 {
			continue
		}
		party := gameplayMapAuditionParty(row)
		if party == nil {
			continue
		}
		grouped[row.ClearedPhase] = append(grouped[row.ClearedPhase], party)
	}
	keys := make([]int32, 0, len(grouped))
	for phase := range grouped {
		keys = append(keys, phase)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := &protocol.AuditionClearedInformationResult{
		PartiesPhases: make([]*protocol.AuditionClearedInformationParties, 0, len(keys)),
	}
	for _, phase := range keys {
		out.PartiesPhases = append(out.PartiesPhases, &protocol.AuditionClearedInformationParties{
			Parties:      grouped[phase],
			ClearedPhase: uint8(phase),
		})
	}
	return out, nil
}

func (s *GameplayModesService) loadBestAuditionSnapshot(
	ctx context.Context,
	accountID, auditionMasterID int64,
) (*gameplayAuditionSnapshotRow, error) {
	var row gameplayAuditionSnapshotRow
	result := s.d.DB.WithContext(ctx).Raw(`
		SELECT s.id, s.audition_master_id, s.cleared_phase, s.score, s.difficulty,
		       s.rate_grade, s.party_snapshot_json::text AS snapshot_json, s.updated_at,
		       p.display_name AS user_name, p.player_rank
		FROM audition_clear_party_snapshots s
		JOIN user_profiles p ON p.user_id = s.user_id
		WHERE s.user_id = ? AND s.audition_master_id = ?
		ORDER BY s.score DESC, s.updated_at, s.id
		LIMIT 1
	`, accountID, auditionMasterID).Scan(&row)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 || row.ID == 0 {
		return nil, nil
	}
	return &row, nil
}

// GetAuditionHighScoreParty loads the user's recorded high-score party for an audition.
func (s *GameplayModesService) GetAuditionHighScoreParty(
	ctx context.Context,
	accountID, auditionMasterID int64,
) (*protocol.AuditionClearParty, error) {
	if accountID <= 0 {
		return nil, gameplayError(http.StatusUnauthorized, "unauthenticated")
	}
	if _, err := gameplayAuditionPhases(s.masterDB(), auditionMasterID); err != nil {
		return nil, err
	}
	row, err := s.loadBestAuditionSnapshot(ctx, accountID, auditionMasterID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return emptyAuditionParty(), nil
	}
	party := gameplayMapAuditionParty(*row)
	if party == nil {
		return nil, gameplayError(http.StatusInternalServerError, "audition_high_score_snapshot_invalid")
	}
	return party, nil
}

type gameplayTargetPartySlot struct {
	ID                      int64  `gorm:"column:id"`
	ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
	Position                int32  `gorm:"column:position"`
	CharacterInstanceID     *int64 `gorm:"column:character_instance_id"`
	CharacterProtocolID     int64  `gorm:"column:character_protocol_id"`
	PosterInstanceID        *int64 `gorm:"column:poster_instance_id"`
	AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
	BonusAbilityEnableFlags int64  `gorm:"column:bonus_ability_enable_flags"`
}

func gameplayTargetPartySlots(ctx context.Context, tx *gorm.DB, accountID, partyID int64) ([]gameplayTargetPartySlot, error) {
	var slots []gameplayTargetPartySlot
	err := tx.WithContext(ctx).Raw(`
		SELECT ps.id, ps.protocol_object_id, ps.position, ps.character_instance_id,
		       COALESCE(c.protocol_object_id, 0) AS character_protocol_id,
		       ps.poster_instance_id, ps.accessory_instance_id, ps.bonus_ability_enable_flags
		FROM party_slots ps
		LEFT JOIN character_instances c
		  ON c.id = ps.character_instance_id AND c.user_id = ?
		WHERE ps.party_id = ?
		ORDER BY ps.position
	`, accountID, partyID).Scan(&slots).Error
	return slots, err
}

func gameplayValidatePartySlots(slots []gameplayTargetPartySlot) bool {
	if len(slots) != 5 {
		return false
	}
	for index, slot := range slots {
		if slot.Position != int32(index+1) {
			return false
		}
	}
	return true
}

func (s *GameplayModesService) buildAuditionPartySnapshot(
	ctx context.Context,
	tx *gorm.DB,
	accountID int64,
	rawJSON string,
) (*gameplayAuditionPartySnapshot, error) {
	var input gameplayAuditionPartyInput
	if err := json.Unmarshal([]byte(rawJSON), &input); err != nil {
		return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
	}
	if input.LeaderPosition < 1 || input.LeaderPosition > 5 || len(input.Slots) != 5 {
		return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
	}
	positions := make(map[int32]bool, 5)
	for _, slot := range input.Slots {
		if slot == nil || slot.Position < 1 || slot.Position > 5 ||
			slot.CharacterID <= 0 || slot.CharacterMasterID <= 0 {
			return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
		}
		positions[slot.Position] = true
	}
	if len(positions) != 5 {
		return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
	}
	var characters []struct {
		ProtocolObjectID  int64 `gorm:"column:protocol_object_id"`
		CharacterMasterID int64 `gorm:"column:character_master_id"`
	}
	if err := tx.WithContext(ctx).Raw(`
		SELECT protocol_object_id, character_master_id
		FROM character_instances WHERE user_id = ?
	`, accountID).Scan(&characters).Error; err != nil {
		return nil, err
	}
	charactersByProtocol := make(map[int64]int64, len(characters))
	for _, character := range characters {
		charactersByProtocol[character.ProtocolObjectID] = character.CharacterMasterID
	}
	sort.Slice(input.Slots, func(i, j int) bool { return input.Slots[i].Position < input.Slots[j].Position })
	out := &gameplayAuditionPartySnapshot{
		LeaderPosition: input.LeaderPosition,
		Slots:          make([]*gameplayAuditionSlotSnapshot, 0, 5),
	}
	md := s.masterDB()
	for _, source := range input.Slots {
		masterID, ok := charactersByProtocol[source.CharacterID]
		if !ok || masterID != source.CharacterMasterID {
			return nil, gameplayError(http.StatusInternalServerError, "audition_party_snapshot_invalid")
		}
		level := source.CharacterLevel
		if level <= 0 {
			level = source.Level
		}
		talentStage := source.CharacterTalentStage
		if talentStage == 0 {
			talentStage = source.TalentStage
		}
		awakening := source.CharacterAwakeningPhase
		if awakening == 0 {
			awakening = source.AwakeningPhase
		}
		status := input.OpeningStatuses[strconv.Itoa(int(source.Position))]
		if status == nil {
			status = gameplayBuildAuditionStatus(md, source.CharacterMasterID, level)
		}
		var posterLevel, posterBreakthrough *int32
		if source.PosterMasterID != nil && *source.PosterMasterID > 0 {
			posterLevel = source.PosterLevel
			posterBreakthrough = source.PosterBreakthroughPhase
		}
		var accessoryLevel *int32
		if source.AccessoryMasterID != nil && *source.AccessoryMasterID > 0 {
			accessoryLevel = source.AccessoryLevel
		}
		out.Slots = append(out.Slots, &gameplayAuditionSlotSnapshot{
			Position:                        source.Position,
			CharacterID:                     source.CharacterID,
			CharacterMasterID:               source.CharacterMasterID,
			CharacterLevel:                  level,
			CharacterTalentStage:            talentStage,
			CharacterAwakeningPhase:         awakening,
			PosterID:                        source.PosterID,
			PosterMasterID:                  source.PosterMasterID,
			PosterLevel:                     posterLevel,
			PosterBreakthroughPhase:         posterBreakthrough,
			AccessoryID:                     source.AccessoryID,
			AccessoryMasterID:               source.AccessoryMasterID,
			AccessoryLevel:                  accessoryLevel,
			StarRank:                        source.StarRank,
			CurrentStatus:                   status,
			CharacterDisplayAwakeningStatus: source.CharacterDisplayAwakeningStatus,
		})
	}
	return out, nil
}

func gameplayBuildAuditionStatus(
	md *protocol.MasterDatabase,
	characterMasterID int64,
	level int32,
) *gameplayStatusSnapshot {
	status := &gameplayStatusSnapshot{}
	if md == nil || md.CharacterMaster == nil || md.CharacterLevelMaster == nil {
		return status
	}
	character, ok := md.CharacterMaster.Find(characterMasterID)
	if !ok || character.MinLevelStatus == nil {
		return status
	}
	var levelRow protocol.CharacterLevelMaster
	found := false
	for _, candidate := range md.CharacterLevelMaster.All() {
		if candidate.Level != max(int32(1), level) || candidate.CharacterStatusLevel <= 0 {
			continue
		}
		if !found || candidate.StartDate.After(levelRow.StartDate) {
			levelRow = candidate
			found = true
		}
	}
	if !found {
		return status
	}
	scale := func(value int32) int32 {
		return int32(int64(value) * int64(levelRow.CharacterStatusLevel) / 100)
	}
	status.Concentration = scale(character.MinLevelStatus.Concentration)
	status.Expression = scale(character.MinLevelStatus.Expression)
	status.Vocal = scale(character.MinLevelStatus.Vocal)
	status.TotalStatus = status.Concentration + status.Expression + status.Vocal
	return status
}

func (s *GameplayModesService) recordBestAuditionSnapshot(
	ctx context.Context,
	tx *gorm.DB,
	accountID, auditionMasterID int64,
	clearedPhase int32,
	score int64,
	difficulty protocol.MusicDifficulties,
	rateGrade protocol.AchievementRateGrades,
	partyJSON string,
	now int64,
) (int64, string, error) {
	snapshot, err := s.buildAuditionPartySnapshot(ctx, tx, accountID, partyJSON)
	if err != nil {
		return 0, "", err
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return 0, "", err
	}
	var existing struct {
		ID    int64 `gorm:"column:id"`
		Score int64 `gorm:"column:score"`
	}
	result := tx.WithContext(ctx).Raw(`
		SELECT id, score FROM audition_clear_party_snapshots
		WHERE user_id = ? AND audition_master_id = ? AND cleared_phase = ?
	`, accountID, auditionMasterID, clearedPhase).Scan(&existing)
	if result.Error != nil {
		return 0, "", result.Error
	}
	shouldWrite := result.RowsAffected == 0 || existing.ID == 0 || score > existing.Score
	if shouldWrite {
		if result.RowsAffected == 0 || existing.ID == 0 {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO audition_clear_party_snapshots
					(user_id, audition_master_id, cleared_phase, score, difficulty, rate_grade,
					 leader_position, party_snapshot_json, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?, ?)
			`, accountID, auditionMasterID, clearedPhase, score, int32(difficulty), int32(rateGrade),
				snapshot.LeaderPosition, string(encoded), now, now).Error; err != nil {
				return 0, "", err
			}
		} else if err := tx.WithContext(ctx).Exec(`
			UPDATE audition_clear_party_snapshots
			SET score = ?, difficulty = ?, rate_grade = ?, leader_position = ?,
			    party_snapshot_json = ?::jsonb, updated_at = ?
			WHERE id = ? AND user_id = ?
		`, score, int32(difficulty), int32(rateGrade), snapshot.LeaderPosition,
			string(encoded), now, existing.ID, accountID).Error; err != nil {
			return 0, "", err
		}
	}
	var bestID int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT id FROM audition_clear_party_snapshots
		WHERE user_id = ? AND audition_master_id = ?
		ORDER BY score DESC, updated_at, id
		LIMIT 1
	`, accountID, auditionMasterID).Scan(&bestID).Error; err != nil {
		return 0, "", err
	}
	var publicUserID int64
	if err := tx.WithContext(ctx).Raw(`
		SELECT public_user_id FROM auth_accounts WHERE id = ?
	`, accountID).Scan(&publicUserID).Error; err != nil {
		return 0, "", err
	}
	return bestID, strconv.FormatInt(publicUserID, 10), nil
}
