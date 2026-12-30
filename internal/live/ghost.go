package live

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Ghost Live Matching Types and Errors ///////////////////

const ghostMatchOperation = "ghost-live.match"

// GhostLiveMatchingError carries the C# GhostLiveMatchingRejectedException reason and HTTP status.
type GhostLiveMatchingError struct {
	Reason     string
	StatusCode int
}

// Error returns the rejection reason.
func (e *GhostLiveMatchingError) Error() string { return e.Reason }

func ghostRejected(reason string, statusCode int) error {
	return &GhostLiveMatchingError{Reason: reason, StatusCode: statusCode}
}

type ghostResolvedMaster struct {
	ID            int64
	MusicMasterID int64
}

type ghostCandidateRow struct {
	PartyID                int64  `gorm:"column:party_id"`
	GhostAccountID         int64  `gorm:"column:ghost_account_id"`
	LeaderPosition         int32  `gorm:"column:leader_position"`
	PublicUserID           int64  `gorm:"column:public_user_id"`
	UserName               string `gorm:"column:display_name"`
	MainUCharacterID       int64  `gorm:"column:main_u_character_id"`
	TrophyMasterID1        *int64 `gorm:"column:trophy_master_id_1"`
	TrophyMasterID2        *int64 `gorm:"column:trophy_master_id_2"`
	TrophyMasterID3        *int64 `gorm:"column:trophy_master_id_3"`
	IconFrameMasterID      *int64 `gorm:"column:icon_frame_master_id"`
	NameColorMasterID      *int64 `gorm:"column:name_color_master_id"`
	NameplateMasterID      *int64 `gorm:"column:nameplate_master_id"`
	GhostScore             int64  `gorm:"column:ghost_score"`
	MainCharacterMasterID  int64  `gorm:"-"`
	MainCharacterLevel     int32  `gorm:"-"`
	MainCharacterAwakening bool   `gorm:"-"`
}

type ghostSlotRow struct {
	Position                 int32  `gorm:"column:position"`
	CharacterMasterID        int64  `gorm:"column:character_master_id"`
	CharacterLevel           int32  `gorm:"column:character_level"`
	CharacterTalentStage     int32  `gorm:"column:character_talent_stage"`
	CharacterAwakeningPhase  int32  `gorm:"column:character_awakening_phase"`
	CharacterDisplayAwakened bool   `gorm:"column:character_display_awakening_status"`
	PosterMasterID           *int64 `gorm:"column:poster_master_id"`
	PosterLevel              int32  `gorm:"column:poster_level"`
	PosterBreakthroughPhase  int32  `gorm:"column:poster_breakthrough_phase"`
	AccessoryID              *int64 `gorm:"column:accessory_id"`
	AccessoryMasterID        *int64 `gorm:"column:accessory_master_id"`
	AccessoryLevel           int32  `gorm:"column:accessory_level"`
}

type ghostMatchSnapshot struct {
	GhostLiveMasterID int64                       `json:"GhostLiveMasterId"`
	MusicMasterID     int64                       `json:"MusicMasterId"`
	GhostAccountID    int64                       `json:"GhostAccountId"`
	IsMirrorOpponent  bool                        `json:"IsMirrorOpponent"`
	GhostScore        int64                       `json:"GhostScore"`
	CreatedAt         int64                       `json:"CreatedAt"`
	ExpiresAt         int64                       `json:"ExpiresAt"`
	GhostUserProfile  *protocol.UserProfileDetail `json:"GhostUserProfile"`
	GhostLiveInfo     *protocol.GhostLiveInfo     `json:"GhostLiveInfo"`
}

func (s ghostMatchSnapshot) toResult() *protocol.MatchingGhostLiveResult {
	return &protocol.MatchingGhostLiveResult{
		GhostLiveMasterId: s.GhostLiveMasterID,
		GhostUserProfile:  s.GhostUserProfile,
		GhostLiveInfo:     s.GhostLiveInfo,
	}
}

/////////////////// Available Ghost Master Resolution ///////////////////

func resolveAvailableGhostMasters(md *protocol.MasterDatabase, now time.Time) ([]ghostResolvedMaster, error) {
	if md == nil || md.GhostLiveMaster == nil {
		return nil, ghostRejected("ghost_live_master_not_available", http.StatusConflict)
	}
	type activeMaster struct {
		row   protocol.GhostLiveMaster
		start time.Time
	}
	active := make([]activeMaster, 0)
	for _, m := range md.GhostLiveMaster.All() {
		if m.Id <= 0 || m.MusicMasterId <= 0 {
			continue
		}
		if !m.StartDate.IsZero() && now.Before(m.StartDate) {
			continue
		}
		if !m.EndDate.IsZero() && !now.Before(m.EndDate) {
			continue
		}
		active = append(active, activeMaster{row: m, start: m.StartDate})
	}
	sort.Slice(active, func(i, j int) bool {
		if !active[i].start.Equal(active[j].start) {
			return active[i].start.After(active[j].start)
		}
		return active[i].row.Id < active[j].row.Id
	})
	if len(active) == 0 {
		return nil, ghostRejected("ghost_live_master_not_available", http.StatusConflict)
	}
	out := make([]ghostResolvedMaster, 0, len(active))
	for _, a := range active {
		m := a.row
		if findMusicMaster(md, m.MusicMasterId) == nil || m.SenseNotationMasterId <= 0 ||
			md.SenseNotationMaster == nil {
			return nil, ghostRejected("ghost_live_master_corrupt", http.StatusInternalServerError)
		}
		if _, ok := md.SenseNotationMaster.Find(m.SenseNotationMasterId); !ok {
			return nil, ghostRejected("ghost_live_master_corrupt", http.StatusInternalServerError)
		}
		out = append(out, ghostResolvedMaster{ID: m.Id, MusicMasterID: m.MusicMasterId})
	}
	return out, nil
}

func masterHasGhostMatch(masters []ghostResolvedMaster, masterID, musicID int64) bool {
	for _, m := range masters {
		if m.ID == masterID && m.MusicMasterID == musicID {
			return true
		}
	}
	return false
}

func randomIndex(n int) int {
	if n <= 1 {
		return 0
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	var v uint64
	for _, x := range b {
		v = (v << 8) | uint64(x)
	}
	return int(v % uint64(n))
}

/////////////////// Ghost Party Slot and Profile Projection ///////////////////

func (s *Service) buildGhostSlots(md *protocol.MasterDatabase, rows []ghostSlotRow) ([]*protocol.PartySlotDetail, error) {
	if len(rows) != 5 {
		return nil, ghostRejected("ghost_live_party_invalid", http.StatusInternalServerError)
	}
	seen := make(map[int32]bool, 5)
	for _, r := range rows {
		if r.Position < 1 || r.Position > 5 || seen[r.Position] || r.CharacterMasterID <= 0 || r.CharacterLevel <= 0 {
			return nil, ghostRejected("ghost_live_party_invalid", http.StatusInternalServerError)
		}
		seen[r.Position] = true
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Position < rows[j].Position })
	slots := make([]*protocol.PartySlotDetail, 0, len(rows))
	for _, r := range rows {
		if md == nil || md.CharacterMaster == nil || md.CharacterLevelMaster == nil {
			return nil, ghostRejected("ghost_live_party_master_missing", http.StatusInternalServerError)
		}
		cm, ok := md.CharacterMaster.Find(r.CharacterMasterID)
		if !ok {
			return nil, ghostRejected("ghost_live_party_master_missing", http.StatusInternalServerError)
		}
		statusLevel := int32(0)
		for _, lv := range md.CharacterLevelMaster.All() {
			if lv.Level == r.CharacterLevel && lv.CharacterStatusLevel > 0 {
				statusLevel = lv.CharacterStatusLevel
				break
			}
		}
		if statusLevel <= 0 {
			return nil, ghostRejected("ghost_live_party_master_missing", http.StatusInternalServerError)
		}
		if r.PosterMasterID != nil && *r.PosterMasterID > 0 {
			if md.PosterMaster == nil {
				return nil, ghostRejected("ghost_live_party_master_missing", http.StatusInternalServerError)
			}
			if _, ok := md.PosterMaster.Find(*r.PosterMasterID); !ok {
				return nil, ghostRejected("ghost_live_party_master_missing", http.StatusInternalServerError)
			}
		}
		if r.AccessoryMasterID != nil && *r.AccessoryMasterID > 0 {
			if md.AccessoryMaster == nil {
				return nil, ghostRejected("ghost_live_party_master_missing", http.StatusInternalServerError)
			}
			if _, ok := md.AccessoryMaster.Find(*r.AccessoryMasterID); !ok {
				return nil, ghostRejected("ghost_live_party_master_missing", http.StatusInternalServerError)
			}
		}
		slot := &protocol.PartySlotDetail{
			Position:                        r.Position,
			CharacterMasterId:               r.CharacterMasterID,
			CharacterLevel:                  r.CharacterLevel,
			CharacterTalentStage:            r.CharacterTalentStage,
			CharacterAwakeningPhase:         r.CharacterAwakeningPhase,
			CharacterDisplayAwakeningStatus: r.CharacterDisplayAwakened,
			PosterMasterId:                  r.PosterMasterID,
			AccessoryMasterId:               r.AccessoryMasterID,
			UAccessoryId:                    r.AccessoryID,
		}
		if r.PosterMasterID != nil && *r.PosterMasterID > 0 {
			lv, bp := r.PosterLevel, r.PosterBreakthroughPhase
			slot.PosterLevel, slot.PosterBreakthroughPhase = &lv, &bp
		}
		if r.AccessoryMasterID != nil && *r.AccessoryMasterID > 0 {
			lv := r.AccessoryLevel
			slot.AccessoryLevel = &lv
		}
		if cm.MinLevelStatus != nil {
			slot.CurrentStatusVocal = int32(int64(cm.MinLevelStatus.Vocal) * int64(statusLevel) / 100)
			slot.CurrentStatusExpression = int32(int64(cm.MinLevelStatus.Expression) * int64(statusLevel) / 100)
			slot.CurrentStatusConcentration = int32(int64(cm.MinLevelStatus.Concentration) * int64(statusLevel) / 100)
		}
		slots = append(slots, slot)
	}
	return slots, nil
}

func ghostBootstrapIDs(md *protocol.MasterDatabase) (iconFrame, nameBaseColor int64) {
	if md == nil {
		return 0, 0
	}
	if md.IconFrameMaster != nil {
		for _, r := range md.IconFrameMaster.All() {
			if r.IsDefault {
				iconFrame = r.Id
				break
			}
		}
		if iconFrame <= 0 {
			for _, r := range md.IconFrameMaster.All() {
				if r.Id > 0 {
					iconFrame = r.Id
					break
				}
			}
		}
	}
	if md.NameBaseColorMaster != nil {
		for _, r := range md.NameBaseColorMaster.All() {
			if r.IsDefault {
				nameBaseColor = r.Id
				break
			}
		}
		if nameBaseColor <= 0 {
			for _, r := range md.NameBaseColorMaster.All() {
				if r.Id > 0 {
					nameBaseColor = r.Id
					break
				}
			}
		}
	}
	return iconFrame, nameBaseColor
}

/////////////////// Ghost Live Match Orchestration ///////////////////

// MatchingGhostLive implements C# GhostLiveMatchingService.MatchAsync 1:1.
func (s *Service) MatchingGhostLive(ctx context.Context, userID int64) (*protocol.MatchingGhostLiveResult, error) {
	if userID <= 0 {
		return nil, ghostRejected("invalid_account_id", http.StatusBadRequest)
	}
	accountID, err := s.resolveAccountID(ctx, s.Deps.DB, userID)
	if err != nil || accountID <= 0 {
		return nil, ghostRejected("invalid_account_id", http.StatusBadRequest)
	}
	nowTime := time.UnixMilli(s.nowMs()).UTC()
	now := nowTime.UnixMilli()
	md := s.masterDB()
	masters, err := resolveAvailableGhostMasters(md, nowTime)
	if err != nil {
		return nil, err
	}
	reqKey := fmt.Sprintf("account:%d", accountID)
	var out *ghostMatchSnapshot
	err = s.Deps.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var replayBlob []byte
		_ = tx.Raw(`SELECT response_blob FROM sys_idempotency_keys WHERE operation_type = ? AND request_key = ? AND user_id = ? AND status = 1 AND expires_at > ? LIMIT 1`, ghostMatchOperation, reqKey, accountID, now).Scan(&replayBlob).Error
		if len(replayBlob) > 0 {
			var replay ghostMatchSnapshot
			if json.Unmarshal(replayBlob, &replay) == nil && masterHasGhostMatch(masters, replay.GhostLiveMasterID, replay.MusicMasterID) {
				out = &replay
				return nil
			}
		}
		var activeJSON string
		_ = tx.Raw(`SELECT COALESCE(party_snapshot_json::text, '') FROM live_sessions WHERE user_id = ? AND mode = ? AND state = ? AND expires_at > ? ORDER BY started_at DESC, id DESC LIMIT 1`, accountID, csLiveModeGhost, liveSessionStateStarted, now).Scan(&activeJSON).Error
		if activeJSON != "" && activeJSON != "{}" {
			var wrapper struct {
				GhostLiveMatch *ghostMatchSnapshot `json:"GhostLiveMatch"`
			}
			if err := json.Unmarshal([]byte(activeJSON), &wrapper); err != nil {
				return ghostRejected("ghost_live_session_corrupt", http.StatusInternalServerError)
			}
			if m := wrapper.GhostLiveMatch; m != nil {
				if masterHasGhostMatch(masters, m.GhostLiveMasterID, m.MusicMasterID) {
					out = m
					return nil
				}
			}
			return ghostRejected("ghost_live_already_started", http.StatusConflict)
		}
		gm := masters[randomIndex(len(masters))]
		snap, err := s.buildGhostSnapshot(ctx, tx, md, accountID, gm, now)
		if err != nil {
			return err
		}
		blob, err := json.Marshal(snap)
		if err != nil {
			return ghostRejected("ghost_live_match_corrupt", http.StatusInternalServerError)
		}
		if err := tx.Exec(`DELETE FROM sys_idempotency_keys WHERE operation_type = ? AND request_key = ?`, ghostMatchOperation, reqKey).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO sys_idempotency_keys (user_id, operation_type, request_key, status, response_blob, created_at, expires_at) VALUES (?, ?, ?, 1, ?, ?, ?)`, accountID, ghostMatchOperation, reqKey, blob, now, snap.ExpiresAt).Error; err != nil {
			return err
		}
		out = snap
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out.toResult(), nil
}

func (s *Service) buildGhostSnapshot(ctx context.Context, tx *gorm.DB, md *protocol.MasterDatabase, accountID int64, gm ghostResolvedMaster, now int64) (*ghostMatchSnapshot, error) {
	var candidates []ghostCandidateRow
	if err := tx.Raw(`
		SELECT p.id AS party_id, p.user_id AS ghost_account_id, p.leader_position,
		       a.public_user_id, pr.display_name, pr.main_u_character_id,
		       pr.trophy_master_id AS trophy_master_id_1, pr.trophy_master_id_2, pr.trophy_master_id_3,
		       pr.icon_frame_master_id, pr.name_color_master_id, pr.nameplate_master_id,
		       COALESCE((
		           SELECT g.score FROM ghost_live_records g
		           WHERE g.user_id = p.user_id AND g.ghost_live_master_id = ? AND g.party_id = p.id LIMIT 1
		       ), 0) AS ghost_score
		FROM parties p
		JOIN auth_accounts a ON a.id = p.user_id
		JOIN user_profiles pr ON pr.user_id = p.user_id
		WHERE a.status = 0
		  AND (SELECT COUNT(*) FROM party_slots ps WHERE ps.party_id = p.id AND ps.position BETWEEN 1 AND 5 AND ps.character_instance_id IS NOT NULL) = 5
		  AND ((SELECT COUNT(*) FROM ghost_live_records g WHERE g.user_id = p.user_id AND g.ghost_live_master_id = ? AND g.party_id = p.id) > 0
		       OR p.slot_index = (SELECT MIN(p2.slot_index) FROM parties p2 WHERE p2.user_id = p.user_id))
	`, gm.ID, gm.ID).Scan(&candidates).Error; err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, ghostRejected("ghost_live_opponent_not_available", http.StatusConflict)
	}
	nonMirror := make([]ghostCandidateRow, 0, len(candidates))
	for _, c := range candidates {
		if c.GhostAccountID != accountID {
			nonMirror = append(nonMirror, c)
		}
	}
	if len(nonMirror) == 0 {
		nonMirror = candidates
	}
	sel := nonMirror[randomIndex(len(nonMirror))]
	var leader struct {
		ID                     int64 `gorm:"column:id"`
		CharacterMasterID      int64 `gorm:"column:character_master_id"`
		Level                  int32 `gorm:"column:level"`
		DisplayAwakeningStatus bool  `gorm:"column:display_awakening_status"`
	}
	if err := tx.Raw(`SELECT c.id, c.character_master_id, c.level, c.display_awakening_status FROM party_slots ps JOIN character_instances c ON c.id = ps.character_instance_id WHERE ps.party_id = ? AND ps.position = ? LIMIT 1`, sel.PartyID, sel.LeaderPosition).Scan(&leader).Error; err != nil || leader.ID == 0 {
		return nil, ghostRejected("ghost_live_party_invalid", http.StatusInternalServerError)
	}
	sel.MainCharacterMasterID, sel.MainCharacterLevel, sel.MainCharacterAwakening = leader.CharacterMasterID, leader.Level, leader.DisplayAwakeningStatus
	if sel.MainUCharacterID > 0 {
		var mc struct {
			ID                     int64 `gorm:"column:id"`
			CharacterMasterID      int64 `gorm:"column:character_master_id"`
			Level                  int32 `gorm:"column:level"`
			DisplayAwakeningStatus bool  `gorm:"column:display_awakening_status"`
		}
		_ = tx.Raw(`SELECT id, character_master_id, level, display_awakening_status FROM character_instances WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`, sel.GhostAccountID, sel.MainUCharacterID).Scan(&mc).Error
		if mc.ID > 0 {
			sel.MainCharacterMasterID, sel.MainCharacterLevel, sel.MainCharacterAwakening = mc.CharacterMasterID, mc.Level, mc.DisplayAwakeningStatus
		}
	}
	var slotRows []ghostSlotRow
	if err := tx.Raw(`
		SELECT ps.position, c.character_master_id, c.level AS character_level,
		       c.talent_stage AS character_talent_stage, c.awakening_level AS character_awakening_phase,
		       c.display_awakening_status AS character_display_awakening_status,
		       pi.poster_master_id, COALESCE(pi.level, 0) AS poster_level, COALESCE(pi.breakthrough_phase, 0) AS poster_breakthrough_phase,
		       ai.id AS accessory_id, ai.accessory_master_id, COALESCE(ai.level, 0) AS accessory_level
		FROM party_slots ps
		JOIN character_instances c ON c.id = ps.character_instance_id
		LEFT JOIN poster_instances pi ON pi.id = ps.poster_instance_id
		LEFT JOIN accessory_instances ai ON ai.id = ps.accessory_instance_id
		WHERE ps.party_id = ? AND c.user_id = ?
		ORDER BY ps.position
	`, sel.PartyID, sel.GhostAccountID).Scan(&slotRows).Error; err != nil {
		return nil, err
	}
	slots, err := s.buildGhostSlots(md, slotRows)
	if err != nil {
		return nil, err
	}
	if sel.LeaderPosition < 1 || sel.LeaderPosition > 5 {
		return nil, ghostRejected("ghost_live_party_invalid", http.StatusInternalServerError)
	}
	leaderFound := false
	for _, sl := range slots {
		if sl.Position == sel.LeaderPosition {
			leaderFound = true
		}
	}
	if !leaderFound {
		return nil, ghostRejected("ghost_live_party_invalid", http.StatusInternalServerError)
	}
	iconFrame, nameBaseColor := ghostBootstrapIDs(md)
	iconVal := int64(0)
	if sel.IconFrameMasterID != nil {
		iconVal = *sel.IconFrameMasterID
	}
	if iconVal == 0 {
		iconVal = iconFrame
	}
	nameColor := int64(0)
	if sel.NameColorMasterID != nil {
		nameColor = *sel.NameColorMasterID
	}
	return &ghostMatchSnapshot{
		GhostLiveMasterID: gm.ID,
		MusicMasterID:     gm.MusicMasterID,
		GhostAccountID:    sel.GhostAccountID,
		IsMirrorOpponent:  sel.GhostAccountID == accountID,
		GhostScore:        sel.GhostScore,
		CreatedAt:         now,
		ExpiresAt:         now + liveSessionLifetimeMs,
		GhostUserProfile: &protocol.UserProfileDetail{
			UserId:                          strconv.FormatInt(sel.PublicUserID, 10),
			UserName:                        sel.UserName,
			TrophyMasterId1:                 sel.TrophyMasterID1,
			TrophyMasterId2:                 sel.TrophyMasterID2,
			TrophyMasterId3:                 sel.TrophyMasterID3,
			MainMCharacterId:                sel.MainCharacterMasterID,
			MainCharacterLevel:              sel.MainCharacterLevel,
			CharacterDisplayAwakeningStatus: sel.MainCharacterAwakening,
			IconFrameMasterId:               iconVal,
			NameColorMasterId:               nameColor,
			NameBaseColorMasterId:           nameBaseColor,
			NameplateMasterId:               sel.NameplateMasterID,
		},
		GhostLiveInfo: &protocol.GhostLiveInfo{LeaderPosition: sel.LeaderPosition, PartySlot: slots},
	}, nil
}
