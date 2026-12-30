// Package live implements Lives vertical slices including start, finish, scoring, and rewards.

package live

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/vmihailenco/msgpack/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Start Validation and Public Entrypoints ///////////////////

// StartLive creates an active live_sessions row and consumes stamina according to C# LiveStartService.
func (s *Service) StartLive(ctx context.Context, userID int64, liveMasterID int64, partyID int64, mode int32, useStamina bool, staminaRatio int32, payload any) (*protocol.LiveUnit, *model.UserProfile, error) {
	if err := s.validateLiveStartRequest(ctx, userID, liveMasterID, partyID, mode, payload); err != nil {
		return nil, nil, err
	}
	unit, profile, err := s.startLiveSession(ctx, userID, liveMasterID, partyID, mode, useStamina, staminaRatio, payload)
	if err != nil {
		var staminaErr *InsufficientStaminaError
		if errors.As(err, &staminaErr) {
			u := s.LiveStartUser(ctx, userID)
			if u != nil {
				u.CurrentStamina = staminaErr.Current
			}
			staminaErr.UpdatedUser = u
		}
		return nil, nil, err
	}
	return unit, profile, nil
}

func (s *Service) validateLiveStartRequest(ctx context.Context, userID, liveMasterID, partyID int64, mode int32, payload any) error {
	if userID <= 0 || s.Deps == nil || s.Deps.DB == nil {
		return ErrLiveInvalidArgument
	}
	if mode != LiveModeNormal && mode != LiveModeBonus && mode != LiveModeConcert {
		return nil
	}
	liveSettingID := int64(0)
	switch p := payload.(type) {
	case *protocol.StartLivePayload:
		if p != nil {
			liveSettingID = p.LiveSettingMasterId
		}
	case protocol.StartLivePayload:
		liveSettingID = p.LiveSettingMasterId
	}
	if partyID <= 0 || liveMasterID <= 0 || liveSettingID <= 0 {
		return ErrLiveInvalidArgument
	}
	md := s.masterDB()
	live := findLiveMaster(md, liveMasterID)
	if live == nil || live.MusicMasterId <= 0 || findMusicMaster(md, live.MusicMasterId) == nil {
		return ErrLiveInvalidArgument
	}
	if live.Difficulty <= protocol.MusicDifficulties_None || md == nil || md.LiveSettingMaster == nil {
		return ErrLiveInvalidArgument
	}
	if _, ok := md.LiveSettingMaster.Find(liveSettingID); !ok {
		return ErrLiveInvalidArgument
	}
	accountID, err := s.resolveAccountID(ctx, s.Deps.DB, userID)
	if err != nil {
		return err
	}
	var partyRows []struct {
		ID int64 `gorm:"column:id"`
	}
	if err := s.Deps.DB.WithContext(ctx).Raw(`SELECT id FROM parties WHERE user_id = ? AND protocol_object_id = ? LIMIT 1`, accountID, partyID).Scan(&partyRows).Error; err != nil || len(partyRows) == 0 {
		return ErrLiveInvalidArgument
	}
	var slotCount, distinctPos int64
	if err := s.Deps.DB.WithContext(ctx).Raw(`SELECT COUNT(*), COUNT(DISTINCT position) FROM party_slots WHERE party_id = ?`, partyRows[0].ID).Row().Scan(&slotCount, &distinctPos); err != nil {
		return err
	}
	if slotCount != 5 || distinctPos != 5 {
		return ErrLiveInvalidArgument
	}
	var emptySlots int64
	if err := s.Deps.DB.WithContext(ctx).Raw(`SELECT COUNT(*) FROM party_slots ps
		 JOIN character_instances ci ON ci.id = ps.character_instance_id
		 WHERE ps.party_id = ? AND (ci.user_id <> ? OR ci.character_master_id <= 0 OR COALESCE(ci.character_base_master_id, 0) <= 0)`, partyRows[0].ID, accountID).Row().Scan(&emptySlots); err != nil {
		return err
	}
	if emptySlots > 0 {
		return ErrLiveInvalidArgument
	}
	return nil
}

// LiveStartUser builds the protocol User projection for the caller's current state.
func (s *Service) LiveStartUser(ctx context.Context, userID int64) *protocol.User {
	accountID, err := s.resolveAccountID(ctx, s.Deps.DB, userID)
	if err != nil {
		return nil
	}
	var prof model.UserProfile
	if err := s.Deps.DB.WithContext(ctx).Where("user_id = ?", accountID).First(&prof).Error; err != nil {
		return nil
	}
	var wallets []model.AssetWallet
	_ = s.Deps.DB.WithContext(ctx).Where("user_id = ?", accountID).Find(&wallets).Error
	return toProtocolUser(&prof, wallets)
}

// StartTripleCastLive creates a triple-cast live session with three ordered party LiveUnits.
func (s *Service) StartTripleCastLive(ctx context.Context, userID int64, liveMasterID int64, tripleCastMasterID int64) (*protocol.StartTripleCastLiveResult, error) {
	return s.startTripleCastSession(ctx, userID, liveMasterID, tripleCastMasterID)
}

/////////////////// Session Creation ///////////////////

func (s *Service) startLiveSession(ctx context.Context, userID int64, liveMasterID int64, partyID int64, mode int32, useStamina bool, staminaRatio int32, payload any) (*protocol.LiveUnit, *model.UserProfile, error) {
	if userID <= 0 || liveMasterID < 0 || s.Deps == nil || s.Deps.DB == nil {
		return nil, nil, ErrLiveInvalidArgument
	}
	now := s.nowMs()
	md := s.masterDB()
	live := findLiveMaster(md, liveMasterID)
	musicMasterID := int64(0)
	difficulty := int32(0)
	if live != nil {
		musicMasterID = live.MusicMasterId
		difficulty = int32(live.Difficulty)
	}
	music := findMusicMaster(md, musicMasterID)
	csMode := toCSharpLiveMode(mode)
	liveSettingID := int64(0)
	isAutoPlay := false
	isStoryChallenge := false
	useStaminaInput := useStamina
	staminaRatioInput := staminaRatio
	var startPayloadBytes []byte
	if payload != nil {
		if rawJSON, err := json.Marshal(payload); err == nil {
			meta := parseStartPayloadMeta(rawJSON)
			liveSettingID = meta.SettingID
			isAutoPlay = meta.AutoPlay
			isStoryChallenge = meta.StoryChallenge
			if meta.UseStamina {
				useStaminaInput = true
			}
			if meta.StaminaRatio > 0 {
				staminaRatioInput = meta.StaminaRatio
			}
			if m := decodeJSONMap(rawJSON); m != nil {
				if id := jsonInt64Ptr(m, "LeagueMasterId", "leagueMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeLeague
				} else if id := jsonInt64Ptr(m, "ConcertStageMasterId", "concertStageMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeConcert
				} else if id := jsonInt64Ptr(m, "BonusLiveStageMasterId", "bonusLiveStageMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeBonus
				} else if id := jsonInt64Ptr(m, "GhostLiveMasterId", "ghostLiveMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeGhost
				} else if id := jsonInt64Ptr(m, "TrialPartyEventStageMasterId", "trialPartyEventStageMasterId"); id != nil && *id > 0 {
					csMode = csLiveModeTrialParty
				} else if meta.AuditionID != nil && *meta.AuditionID > 0 {
					csMode = csLiveModeAudition
				}
			}
		}
		startPayloadBytes, _ = msgpack.Marshal(payload)
	}
	if len(startPayloadBytes) == 0 {
		startPayloadBytes = []byte("{}")
	}
	if liveSettingID <= 0 {
		if setting := findLiveSettingMaster(md, 0, live, csMode); setting != nil {
			liveSettingID = setting.Id
		}
	}
	staminaCost := int32(0)
	baseStamina := int32(0)
	if music != nil && !music.IsLongVersion {
		baseStamina = music.StaminaConsumption
	}
	if baseStamina <= 0 && staminaRatioInput > 0 {
		baseStamina = staminaRatioInput
	}
	if baseStamina > 0 {
		switch {
		case music != nil && music.IsLongVersion:
			staminaCost = 0
		case csMode == csLiveModeNormal && !isStoryChallenge:
			ratio := int32(1)
			if useStaminaInput && staminaRatioInput > 0 {
				ratio = staminaRatioInput
			}
			staminaCost = baseStamina * ratio
		case useStaminaInput:
			ratio := staminaRatioInput
			if ratio <= 0 {
				ratio = 1
			}
			if ratio > 100 {
				ratio = 100
			}
			staminaCost = baseStamina * ratio
		}
	}
	if staminaCost < 0 {
		return nil, nil, ErrLiveInvalidArgument
	}
	var updatedProfile *model.UserProfile
	var unit *protocol.LiveUnit
	err := s.withTx(ctx, func(tx *gorm.DB) error {
		accountID, err := s.resolveAccountID(ctx, tx, userID)
		if err != nil {
			return err
		}
		var profile model.UserProfile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", accountID).First(&profile).Error; err != nil {
			return err
		}
		maxStamina := maxStaminaForRank(md, profile.PlayerRank)
		recCurrent, recAt := recoverProfileStaminaFields(profile.CurrentStamina, maxStamina, profile.MaxStaminaRestoredAt, now)
		profile.CurrentStamina = recCurrent
		profile.MaxStaminaRestoredAt = recAt
		staminaBefore := profile.CurrentStamina
		if staminaCost > 0 {
			if profile.CurrentStamina < staminaCost {
				return &InsufficientStaminaError{Required: staminaCost, Current: profile.CurrentStamina}
			}
			profile.CurrentStamina -= staminaCost
			profile.MaxStaminaRestoredAt = now
			profile.UpdatedAt = now
			profile.Revision++
			if err := tx.Model(&model.UserProfile{}).Where("user_id = ?", accountID).Updates(map[string]any{"current_stamina": profile.CurrentStamina, "max_stamina_restored_at": now, "updated_at": now, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
				return err
			}
			updatedProfile = &profile
		}
		var activeRows []liveSessionRow
		if err := tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? AND state = ? AND expires_at > ? ORDER BY started_at DESC LIMIT 1`, accountID, liveSessionStateStarted, now).Scan(&activeRows).Error; err == nil && len(activeRows) > 0 {
			active := activeRows[0]
			if string(active.StartPayload) == string(startPayloadBytes) && active.ActiveLiveID != nil {
				unit = s.buildLiveUnit(accountID, partyID, live, music, *active.ActiveLiveID, mode == LiveModeLesson || csMode == csLiveModeLesson)
				return nil
			}
		}
		if err := tx.Exec(`UPDATE live_sessions SET state = ?, completed_at = COALESCE(completed_at, ?), retired_at = COALESCE(retired_at, ?), updated_at = ?, revision = revision + 1 WHERE user_id = ? AND state = ? AND expires_at > ?`, liveSessionStateRetired, now, now, now, accountID, liveSessionStateStarted, now).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE live_sessions SET state = ?, completed_at = COALESCE(completed_at, ?), updated_at = ?, revision = revision + 1 WHERE user_id = ? AND state = ? AND expires_at <= ?`, liveSessionStateExpired, now, now, accountID, liveSessionStateStarted, now).Error; err != nil {
			return err
		}
		activeLiveID := s.allocateProtocolID(tx)
		unit = s.buildLiveUnit(accountID, partyID, live, music, activeLiveID, mode == LiveModeLesson || csMode == csLiveModeLesson)
		var partyPtr *int64
		if partyID > 0 {
			var internalPartyID int64
			if err := tx.Raw(`SELECT id FROM parties WHERE user_id = ? AND (protocol_object_id = ? OR id = ?) LIMIT 1`, accountID, partyID, partyID).Scan(&internalPartyID).Error; err == nil && internalPartyID > 0 {
				partyPtr = &internalPartyID
			}
		}
		snapshotJSON := "{}"
		if unit != nil && len(unit.Actors) > 0 {
			if b, err := json.Marshal(unit.Actors); err == nil {
				snapshotJSON = string(b)
			}
		}
		return tx.Exec(`
			INSERT INTO live_sessions (
				id, user_id, live_master_id, difficulty, party_id, party_snapshot_json, stamina_cost, state,
				nonce, started_at, expires_at, music_master_id, live_setting_master_id, start_payload, stamina_before,
				stamina_settled, mode, is_auto_play, active_live_id, updated_at, revision
			) VALUES (?, ?, ?, ?, ?, ?::jsonb, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		`, newOpaqueID("live_"), accountID, liveMasterID, difficulty, partyPtr, snapshotJSON, staminaCost, liveSessionStateStarted, newOpaqueID("nonce_"), now, now+liveSessionLifetimeMs, musicMasterID, liveSettingID, startPayloadBytes, staminaBefore, true, csMode, isAutoPlay, activeLiveID, now).Error
	})
	if err != nil {
		return nil, nil, err
	}
	return unit, updatedProfile, nil
}

func (s *Service) buildLiveUnit(accountID, partyID int64, live *protocol.LiveMaster, music *protocol.MusicMaster, activeLiveID int64, isLesson bool) *protocol.LiveUnit {
	rows, leaderPos := s.loadPartySlotsWithEquipment(s.Deps.DB, accountID, partyID, isLesson)
	return s.buildActorUnitFromRows(rows, leaderPos, live, music, nil, activeLiveID, isLesson)
}

// BuildTimingEventsForParty computes the live Sense/StarAct timeline and CoolTimes for party preview screens.
func (s *Service) BuildTimingEventsForParty(ctx context.Context, userID int64, req protocol.CalculateTimeEventPayload) *protocol.LiveTimeEvent {
	accountID, err := s.resolveAccountID(ctx, s.Deps.DB, userID)
	if err != nil {
		return EmptyLiveTimeEvent()
	}
	md := s.masterDB()
	music := findMusicMaster(md, req.MusicMasterId)
	rows, leaderPos := s.loadPartySlotsWithEquipment(s.Deps.DB, accountID, req.PartyId, false)
	unit := s.buildActorUnitFromRows(rows, leaderPos, nil, music, req.SenseNotationMasterId, 0, false)
	if unit == nil {
		return EmptyLiveTimeEvent()
	}
	// Map TimingSeconds -> SenseTimingEvent in ascending second order.
	secs := make([]int32, 0, len(unit.TimeEvents))
	for sec := range unit.TimeEvents {
		secs = append(secs, sec)
	}
	for i := 0; i < len(secs); i++ {
		for j := i + 1; j < len(secs); j++ {
			if secs[j] < secs[i] {
				secs[i], secs[j] = secs[j], secs[i]
			}
		}
	}
	sensePos := map[int64]int32{}
	for _, se := range unit.PossibleSenses {
		for pos, act := range unit.Actors {
			if act != nil && act.Id == se.OriginalActorId {
				sensePos[se.Id] = pos
				break
			}
		}
	}
	timings := make([]*protocol.SenseTimingEvent, 0, len(secs))
	for _, sec := range secs {
		ev := unit.TimeEvents[sec]
		pos := int32(0)
		if ev != nil && len(ev.SenseIds) > 0 {
			pos = sensePos[ev.SenseIds[0]]
		}
		timings = append(timings, &protocol.SenseTimingEvent{
			TimingSeconds: sec,
			Position:      pos,
			Event:         ev,
		})
	}
	coolTimes := make([]*protocol.SenseCoolTime, 0, len(unit.Actors))
	for pos := int32(1); pos <= 5; pos++ {
		act := unit.Actors[pos]
		if act == nil {
			continue
		}
		ct := int32(0)
		for _, se := range unit.PossibleSenses {
			if se.OriginalActorId == act.Id {
				ct = se.CoolTime
				break
			}
		}
		coolTimes = append(coolTimes, &protocol.SenseCoolTime{Position: pos, CoolTime: ct})
	}
	return &protocol.LiveTimeEvent{Timings: timings, CoolTimes: coolTimes}
}

func (s *Service) loadPartyCharacters(db *gorm.DB, accountID, partyID int64, isLesson bool) []characterInstanceRow {
	rows, _ := s.loadPartySlotsWithEquipment(db, accountID, partyID, isLesson)
	return rows
}

func (s *Service) loadPartySlotsWithEquipment(db *gorm.DB, accountID, partyID int64, isLesson bool) ([]characterInstanceRow, int32) {
	const equipCols = `ci.id, ci.user_id, ci.protocol_object_id, ci.character_master_id, ci.character_base_id,
		ci.character_base_master_id, ci.level, ci.experience, ci.sense_level, ci.bloom_level, ci.awakening_level,
		COALESCE(ci.favorite, false) AS favorite,
		COALESCE(ps.position, 0) AS slot_position,
		COALESCE(p.leader_position, 1) AS leader_position,
		pi.poster_master_id AS poster_master_id,
		COALESCE(pi.level, 1) AS poster_level,
		COALESCE(pi.breakthrough_phase, 0) AS poster_breakthrough_phase,
		ai.id AS accessory_instance_id,
		ai.accessory_master_id AS accessory_master_id,
		COALESCE(ai.level, 1) AS accessory_level,
		ai.effect_ids_msgpack AS accessory_effect_ids`
	var rows []characterInstanceRow
	if isLesson && partyID <= 0 {
		_ = db.Raw(`SELECT ci.id, ci.user_id, ci.protocol_object_id, ci.character_master_id, ci.character_base_id,
			ci.character_base_master_id, ci.level, ci.experience, ci.sense_level, ci.bloom_level, ci.awakening_level,
			COALESCE(ci.favorite, false) AS favorite
			FROM character_instances ci WHERE ci.user_id = ? ORDER BY ci.id LIMIT 1`, accountID).Scan(&rows).Error
		return rows, 1
	}
	if partyID > 0 {
		_ = db.Raw(`SELECT `+equipCols+`
			FROM party_slots ps
			JOIN parties p ON p.id = ps.party_id
			JOIN character_instances ci ON ci.id = ps.character_instance_id
			LEFT JOIN poster_instances pi ON pi.id = ps.poster_instance_id AND pi.user_id = p.user_id
			LEFT JOIN accessory_instances ai ON ai.id = ps.accessory_instance_id AND ai.user_id = p.user_id
			WHERE p.user_id = ? AND (p.protocol_object_id = ? OR p.id = ?)
			ORDER BY ps.position LIMIT 5`, accountID, partyID, partyID).Scan(&rows).Error
	}
	if len(rows) == 0 {
		_ = db.Raw(`SELECT ci.id, ci.user_id, ci.protocol_object_id, ci.character_master_id, ci.character_base_id,
			ci.character_base_master_id, ci.level, ci.experience, ci.sense_level, ci.bloom_level, ci.awakening_level,
			COALESCE(ci.favorite, false) AS favorite
			FROM character_instances ci WHERE ci.user_id = ? ORDER BY ci.id LIMIT 5`, accountID).Scan(&rows).Error
		return rows, 1
	}
	leaderPos := int32(1)
	if rows[0].LeaderPosition > 0 && rows[0].LeaderPosition <= 5 {
		leaderPos = rows[0].LeaderPosition
	}
	return rows, leaderPos
}

func (s *Service) startTripleCastSession(ctx context.Context, userID, liveMasterID, tripleCastMasterID int64) (*protocol.StartTripleCastLiveResult, error) {
	if userID <= 0 || liveMasterID <= 0 || tripleCastMasterID <= 0 || s.Deps == nil || s.Deps.DB == nil {
		return nil, ErrLiveInvalidArgument
	}
	md := s.masterDB()
	live := findLiveMaster(md, liveMasterID)
	if live == nil {
		return nil, ErrLiveInvalidArgument
	}
	var triple *protocol.TripleCastMaster
	if md != nil && md.TripleCastMaster != nil {
		if row, ok := md.TripleCastMaster.Find(tripleCastMasterID); ok {
			triple = &row
		}
	}
	if triple == nil {
		return nil, ErrLiveNotFound
	}
	if triple.MusicMasterId <= 0 || live.MusicMasterId != triple.MusicMasterId {
		return nil, ErrLiveInvalidArgument
	}
	if live.Difficulty <= protocol.MusicDifficulties_None || live.Difficulty > triple.MaxDifficulty {
		return nil, ErrLiveInvalidArgument
	}
	music := findMusicMaster(md, triple.MusicMasterId)
	now := s.nowMs()
	startPayloadBytes, _ := msgpack.Marshal(protocol.StartTripleCastLivePayload{MLiveId: liveMasterID, MTripleCastId: tripleCastMasterID})
	result := &protocol.StartTripleCastLiveResult{LiveUnits: make([]*protocol.LiveUnitWithOrder, 3)}
	err := s.withTx(ctx, func(tx *gorm.DB) error {
		accountID, err := s.resolveAccountID(ctx, tx, userID)
		if err != nil {
			return err
		}
		if err := tx.Exec(`SELECT 1 FROM auth_accounts WHERE id = ? FOR UPDATE`, accountID).Error; err != nil {
			return err
		}
		reqHash := sha256.Sum256(startPayloadBytes)
		var active liveSessionRow
		_ = tx.Raw(`SELECT `+liveSessionSelectColumns+` FROM live_sessions WHERE user_id = ? AND state = ? AND expires_at > ? ORDER BY started_at DESC LIMIT 1`, accountID, liveSessionStateStarted, now).Scan(&active).Error
		if active.ID != "" {
			if active.Mode == csLiveModeTripleCast && len(active.RequestHash) == 32 && string(active.RequestHash) == string(reqHash[:]) && len(active.ResponseBlob) > 0 {
				if err := msgpack.Unmarshal(active.ResponseBlob, result); err == nil {
					return nil
				}
			}
			return ErrLiveConflict
		}
		var basic struct {
			PartyOrder1 *int32 `gorm:"column:party_order_1"`
			PartyOrder2 *int32 `gorm:"column:party_order_2"`
			PartyOrder3 *int32 `gorm:"column:party_order_3"`
		}
		_ = tx.Raw(`SELECT party_order_1, party_order_2, party_order_3 FROM triple_cast_user_basics WHERE user_id = ?`, accountID).Scan(&basic).Error
		if basic.PartyOrder1 == nil || basic.PartyOrder2 == nil || basic.PartyOrder3 == nil || *basic.PartyOrder1 == *basic.PartyOrder2 || *basic.PartyOrder1 == *basic.PartyOrder3 || *basic.PartyOrder2 == *basic.PartyOrder3 {
			return ErrLiveConflict
		}
		partyOrders := [3]int32{*basic.PartyOrder1, *basic.PartyOrder2, *basic.PartyOrder3}
		activeLiveID := s.allocateProtocolID(tx)
		seenChars := map[int64]bool{}
		for order := 0; order < 3; order++ {
			var partyInternalID int64
			if err := tx.Raw(`SELECT id FROM triple_cast_parties WHERE user_id = ? AND party_order = ?`, accountID, partyOrders[order]).Scan(&partyInternalID).Error; err != nil || partyInternalID <= 0 {
				return ErrLiveNotFound
			}
			rows := s.loadTripleCastPartyCharacters(tx, accountID, partyInternalID)
			if len(rows) != 5 {
				return ErrLiveConflict
			}
			base := s.buildActorUnitFromRows(rows, 1, live, music, nil, activeLiveID, false)
			for _, ch := range rows {
				if seenChars[ch.ID] {
					return ErrLiveConflict
				}
				seenChars[ch.ID] = true
			}
			result.LiveUnits[order] = &protocol.LiveUnitWithOrder{Actors: base.Actors, TimeEvents: base.TimeEvents, PossibleSenses: base.PossibleSenses, StartEffects: base.StartEffects, StarAct: base.StarAct, TotalStatus: base.TotalStatus, StarActSenseLightCount: base.StarActSenseLightCount, MaxPrincipal: base.MaxPrincipal, IsFirstPlayOlivier: base.IsFirstPlayOlivier, BaseScorePercentage: base.BaseScorePercentage, BaseScoreDifficultyAutoCoefficient: base.BaseScoreDifficultyAutoCoefficient, UActiveLiveId: activeLiveID, Order: int32(order)}
		}
		_ = music
		resultBlob, _ := msgpack.Marshal(result)
		return tx.Exec(`
			INSERT INTO live_sessions (
				id, user_id, live_master_id, difficulty, party_id, party_snapshot_json, stamina_cost, state,
				nonce, started_at, expires_at, music_master_id, live_setting_master_id, start_payload, stamina_before,
				stamina_settled, mode, is_auto_play, active_live_id, request_hash, response_blob, updated_at, revision
			) VALUES (?, ?, ?, ?, NULL, '{}'::jsonb, 0, ?, ?, ?, ?, ?, 0, ?, 0, true, ?, false, ?, ?, ?, ?, 1)
		`, newOpaqueID("tc_"), accountID, liveMasterID, int32(live.Difficulty), liveSessionStateStarted, newOpaqueID("nonce_"), now, now+liveSessionLifetimeMs, live.MusicMasterId, startPayloadBytes, csLiveModeTripleCast, activeLiveID, reqHash[:], resultBlob, now).Error
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) loadTripleCastPartyCharacters(db *gorm.DB, accountID, partyID int64) []characterInstanceRow {
	var rows []characterInstanceRow
	_ = db.Raw(`SELECT ci.id, ci.user_id, ci.protocol_object_id, ci.character_master_id, ci.character_base_id,
		ci.character_base_master_id, ci.level, ci.experience, ci.sense_level, ci.bloom_level, ci.awakening_level,
		COALESCE(ci.favorite, false) AS favorite
		FROM triple_cast_party_slots ts JOIN character_instances ci ON ci.id = ts.character_instance_id
		WHERE ts.party_id = ? AND ci.user_id = ? ORDER BY ts.position LIMIT 5`, partyID, accountID).Scan(&rows).Error
	return rows
}

func (s *Service) buildActorUnitFromRows(rows []characterInstanceRow, leaderPosition int32, live *protocol.LiveMaster, music *protocol.MusicMaster, senseNotationMasterID *int64, activeLiveID int64, isLesson bool) *protocol.LiveUnit {
	unit := EmptyLiveUnit(activeLiveID)
	unit.BaseScorePercentage = 100
	unit.MaxPrincipal = 1000
	unit.StarActSenseLightCount = 5
	if live != nil {
		unit.BaseScoreDifficultyAutoCoefficient = liveDifficultyRate(live.Difficulty)
	}
	if isLesson {
		unit.BaseScoreDifficultyAutoCoefficient = 1.05
	}
	if leaderPosition <= 0 || leaderPosition > 5 {
		leaderPosition = 1
	}

	md := s.masterDB()
	type slotEntry struct {
		row            characterInstanceRow
		pos            int32
		actor          *protocol.Actor
		cm             *protocol.CharacterMaster
		sm             *protocol.SenseMaster
		ctx            liveActorContext
		posterSense    []*protocol.Effect
		posterStart    []*protocol.Effect
		posterPassive  []*protocol.Effect
		accSense       []*protocol.Effect
		accStart       []*protocol.Effect
		accPassive     []*protocol.Effect
		accSelectedIDs []int64
	}

	entries := make([]slotEntry, 0, len(rows))
	partyContexts := make([]liveActorContext, 0, len(rows))
	var totalStatus int32

	// Pass 1: Build Actors and ActorContexts for all party slots.
	for i, ch := range rows {
		pos := ch.SlotPosition
		if pos <= 0 || pos > 5 {
			pos = int32(i + 1)
		}
		baseID := int64(0)
		if ch.CharacterBaseMasterID != nil {
			baseID = *ch.CharacterBaseMasterID
		} else if ch.CharacterBaseID != nil {
			baseID = *ch.CharacterBaseID
		}
		var cm *protocol.CharacterMaster
		var sm *protocol.SenseMaster
		status := &protocol.Status{}
		if md != nil && md.CharacterMaster != nil {
			if found, ok := md.CharacterMaster.Find(ch.CharacterMasterID); ok {
				cm = &found
				if cm.MinLevelStatus != nil {
					scale := float64(liveMaxInt32(ch.Level, 1)) / 10.0
					status.Vocal = int32(float64(cm.MinLevelStatus.Vocal) * scale)
					status.Expression = int32(float64(cm.MinLevelStatus.Expression) * scale)
					status.Concentration = int32(float64(cm.MinLevelStatus.Concentration) * scale)
				}
				if md.SenseMaster != nil {
					if foundSM, ok := md.SenseMaster.Find(cm.SenseMasterId); ok {
						sm = &foundSM
					}
				}
			}
		}
		if status.Vocal == 0 && status.Expression == 0 && status.Concentration == 0 {
			base := 100 * liveMaxInt32(ch.Level, 1)
			status.Vocal, status.Expression, status.Concentration = base, base, base
		}
		status.TotalStatus = status.Vocal + status.Expression + status.Concentration
		totalStatus += status.TotalStatus
		id := ch.ProtocolObjectID
		if id <= 0 {
			id = ch.ID
		}
		senseLvl := liveMaxInt32(ch.SenseLevel, 1)
		actor := &protocol.Actor{
			Id:                    id,
			CharacterBaseMasterId: baseID,
			CharacterMasterId:     ch.CharacterMasterID,
			AwakeningPhase:        ch.AwakeningLevel,
			TalentStage:           ch.BloomLevel,
			Position:              pos,
			SenseLevel:            senseLvl,
			BaseStatus:            status,
			CurrentStatus:         status,
			SelectionType:         protocol.CharacterSelectionTypes_Primary,
		}
		unit.Actors[pos] = actor
		senseType := protocol.SenseTypes_Support
		if sm != nil {
			senseType = sm.Type
		}
		actCtx := makeActorContext(md, actor, cm, senseType)
		var accIDs []int64
		if len(ch.AccessoryEffectIDs) > 0 {
			_ = msgpack.Unmarshal(ch.AccessoryEffectIDs, &accIDs)
		}
		entries = append(entries, slotEntry{
			row:            ch,
			pos:            pos,
			actor:          actor,
			cm:             cm,
			sm:             sm,
			ctx:            actCtx,
			accSelectedIDs: accIDs,
		})
		partyContexts = append(partyContexts, actCtx)
	}
	unit.TotalStatus = totalStatus
	if len(entries) == 0 {
		return unit
	}

	// Locate leader entry.
	leaderIdx := 0
	for i := range entries {
		if entries[i].pos == leaderPosition {
			leaderIdx = i
			break
		}
	}
	leader := &entries[leaderIdx]

	// Pass 2: Resolve Passive & StartLive effects from Bloom, Posters, Accessories, and Leader Sense.
	var allPassives []*protocol.Effect
	var startEffects []*protocol.Effect
	var openingLights []protocol.SenseLightTypes

	appendStartOrOpening := func(effects []*protocol.Effect) {
		for _, e := range effects {
			if e == nil {
				continue
			}
			if lt, isLight := lightTypeOfEffect(e.EffectTypes); isLight && len(e.Targets) > 0 && e.Targets[0].TargetActorId != nil {
				cnt := int(e.Targets[0].Value)
				for k := 0; k < cnt; k++ {
					openingLights = append(openingLights, lt)
				}
				continue
			}
			startEffects = append(startEffects, e)
		}
	}

	for i := range entries {
		e := &entries[i]
		isLdr := e.pos == leader.pos
		allPassives = append(allPassives, resolveBloomEffects(md, e.cm, e.row.BloomLevel, e.ctx, partyContexts, protocol.FireTimingTypes_Passive)...)
		appendStartOrOpening(resolveBloomEffects(md, e.cm, e.row.BloomLevel, e.ctx, partyContexts, protocol.FireTimingTypes_StartLive))

		if e.row.PosterMasterID != nil && *e.row.PosterMasterID > 0 {
			ps, pst, pp := resolvePosterEffects(md, *e.row.PosterMasterID, e.row.PosterLevel, e.row.PosterBreakthroughPhase, isLdr, e.ctx, partyContexts)
			e.posterSense, e.posterStart, e.posterPassive = ps, pst, pp
			allPassives = append(allPassives, pp...)
			appendStartOrOpening(pst)
		}
		if e.row.AccessoryMasterID != nil && *e.row.AccessoryMasterID > 0 {
			var accInstID int64
			if e.row.AccessoryInstanceID != nil {
				accInstID = *e.row.AccessoryInstanceID
			}
			as, ast, ap := resolveAccessoryEffects(md, *e.row.AccessoryMasterID, e.row.AccessoryLevel, accInstID, e.accSelectedIDs, e.ctx, partyContexts)
			e.accSense, e.accStart, e.accPassive = as, ast, ap
			allPassives = append(allPassives, ap...)
			appendStartOrOpening(ast)
		}
	}
	if !isLesson {
		allPassives = append(allPassives, resolveLeaderEffects(md, leader.cm, partyContexts, protocol.FireTimingTypes_Passive)...)
		appendStartOrOpening(resolveLeaderEffects(md, leader.cm, partyContexts, protocol.FireTimingTypes_StartLive))
		unit.StartEffects = startEffects
		unit.MaxPrincipal = 1000 + int32(sumPassiveEffect(allPassives, 41, nil))
	} else {
		unit.StartEffects = []*protocol.Effect{}
		unit.MaxPrincipal = 0
	}

	// Pass 3: Build PossibleSenses with full PreSenseEffect, SenseEffect.EffectBranches, PosterEffect, AccessoryEffect.
	for i := range entries {
		e := &entries[i]
		if e.sm == nil {
			continue
		}
		aid := e.actor.Id
		selfLights := int32(sumPassiveEffect(allPassives, 13, &aid))
		ctReduce := int32(sumPassiveEffect(allPassives, 20, &aid))
		pBonus := sumPassiveEffect(allPassives, 40, &aid)

		var extraLights []protocol.SenseLightTypes
		for _, pe := range allPassives {
			if pe == nil {
				continue
			}
			if lt, ok := lightTypeOfEffect(pe.EffectTypes); ok {
				cnt := int(sumPassiveEffect([]*protocol.Effect{pe}, pe.EffectTypes, &aid))
				for k := 0; k < cnt; k++ {
					extraLights = append(extraLights, lt)
				}
			}
		}

		lightType := protocol.SenseLightTypes_Support
		if e.sm.Type >= protocol.SenseTypes_Support && e.sm.Type <= protocol.SenseTypes_Special {
			lightType = protocol.SenseLightTypes(e.sm.Type)
		}
		lightCount := e.sm.LightCount + selfLights
		if lightCount <= 0 {
			lightCount = 1
		}
		lights := make([]protocol.SenseLightTypes, 0, int(lightCount)+len(extraLights))
		for k := int32(0); k < lightCount; k++ {
			lights = append(lights, lightType)
		}
		lights = append(lights, extraLights...)

		senseLvl := liveMaxInt32(e.actor.SenseLevel, 1)
		coolTime := e.sm.CoolTime - ctReduce
		if coolTime < 1 {
			coolTime = 1
		}
		scoreFactor := e.sm.AcquirableScorePercent + e.sm.ScoreUpPerLevel*(senseLvl-1)

		preEffects := resolveSensePreEffects(md, e.sm, senseLvl, e.ctx, partyContexts)
		branches := resolveSenseBranches(md, e.sm, senseLvl, e.ctx, partyContexts)
		posterEff := e.posterSense
		if posterEff == nil {
			posterEff = []*protocol.Effect{}
		}
		accEff := e.accSense
		if accEff == nil {
			accEff = []*protocol.Effect{}
		}
		principal := openingPrincipal(e.sm.AcquirableGauge, pBonus)
		branchCond := protocol.BranchConditionTypes(e.sm.BranchCondition1)
		if isLesson {
			principal = 0
			branchCond = 0
			branches = []*protocol.EffectBranch{}
			preEffects = []*protocol.Effect{}
			posterEff = []*protocol.Effect{}
			accEff = []*protocol.Effect{}
		}

		unit.PossibleSenses = append(unit.PossibleSenses, &protocol.Sense{
			Id:               e.actor.Id * 100,
			ActorId:          e.actor.Id,
			CoolTime:         coolTime,
			SenseType:        e.sm.Type,
			AcquirableLights: lights,
			PreSenseEffect:   preEffects,
			SenseEffect: &protocol.SenseEffect{
				ScoreFactor:     scoreFactor,
				Principal:       principal,
				BranchCondition: branchCond,
				EffectBranches:  branches,
			},
			PosterEffect:       posterEff,
			AccessoryEffect:    accEff,
			CombinationSenseId: []int64{},
			SenseMasterId:      e.sm.Id,
			OriginalActorId:    e.actor.Id,
		})
	}

	// Pass 4: Resolve leader StarAct and StarActConditionMaster.
	var starActCond *protocol.StarActConditionMaster
	if !isLesson {
		unit.StarAct.ActorId = leader.actor.Id
		if leader.cm != nil && md != nil && md.StarActMaster != nil {
			samID := leader.cm.StarActMasterId
			if leader.row.AwakeningLevel > 0 && leader.cm.AwakenStarActMasterId != nil && *leader.cm.AwakenStarActMasterId > 0 {
				samID = *leader.cm.AwakenStarActMasterId
			}
			if sam, ok := md.StarActMaster.Find(samID); ok {
				unit.StarAct.ScoreFactor = sam.AcquirableScorePercent + sam.ScoreUpPerLevel*liveMaxInt32(leader.row.BloomLevel, 0)
				unit.StarAct.BranchCondition = protocol.BranchConditionTypes(sam.BranchCondition1)
				unit.StarAct.EffectBranches = resolveStarActBranches(md, &sam, liveMaxInt32(leader.row.BloomLevel+1, 1), leader.ctx, partyContexts)
				if md.StarActConditionMaster != nil {
					if sac, ok := md.StarActConditionMaster.Find(sam.StarActConditionMasterId); ok {
						sacCopy := sac
						// Apply passive light-requirement reductions (EffectTypes 42..45) for leader.
						ldrID := leader.actor.Id
						if sacCopy.SupportLight > 0 {
							sacCopy.SupportLight = liveMaxInt32(sacCopy.SupportLight-int32(sumPassiveEffect(allPassives, 42, &ldrID)), 1)
						}
						if sacCopy.ControlLight > 0 {
							sacCopy.ControlLight = liveMaxInt32(sacCopy.ControlLight-int32(sumPassiveEffect(allPassives, 43, &ldrID)), 1)
						}
						if sacCopy.AmplificationLight > 0 {
							sacCopy.AmplificationLight = liveMaxInt32(sacCopy.AmplificationLight-int32(sumPassiveEffect(allPassives, 44, &ldrID)), 1)
						}
						if sacCopy.SpecialLight > 0 {
							sacCopy.SpecialLight = liveMaxInt32(sacCopy.SpecialLight-int32(sumPassiveEffect(allPassives, 45, &ldrID)), 1)
						}
						starActCond = &sacCopy
						totalLights := sacCopy.FreeLight + sacCopy.SupportLight + sacCopy.ControlLight + sacCopy.AmplificationLight + sacCopy.SpecialLight
						if totalLights > 0 {
							unit.StarActSenseLightCount = totalLights
						}
					}
				}
			}
		}
	} else {
		unit.StarActSenseLightCount = 0
	}

	wrongLightConversions := map[int64]int32{}
	for _, pe := range allPassives {
		if pe == nil || pe.EffectTypes != 19 {
			continue
		}
		for _, t := range pe.Targets {
			if t != nil && t.TargetActorId != nil && int32(t.Value) > wrongLightConversions[*t.TargetActorId] {
				wrongLightConversions[*t.TargetActorId] = int32(t.Value)
			}
		}
	}

	populateLiveUnitTimeEvents(md, unit, music, senseNotationMasterID, starActCond, openingLights, wrongLightConversions)
	return unit
}

var normalLiveDefaultSensePositions = [8]int32{1, 2, 3, 4, 5, 3, 2, 1}

// populateLiveUnitTimeEvents builds the exact Sense and StarAct TimingEvent map
// matching the 8-slot default Sense axis or custom SenseNotationMaster schedule.
func populateLiveUnitTimeEvents(md *protocol.MasterDatabase, unit *protocol.LiveUnit, music *protocol.MusicMaster, senseNotationMasterID *int64, cond *protocol.StarActConditionMaster, openingLights []protocol.SenseLightTypes, wrongLightConversions map[int64]int32) {
	if unit == nil || len(unit.PossibleSenses) == 0 {
		return
	}
	type schedEntry struct {
		pos int32
		sec int32
	}
	var schedule []schedEntry
	if senseNotationMasterID != nil && *senseNotationMasterID > 0 && md != nil && md.SenseNotationMaster != nil {
		if notation, ok := md.SenseNotationMaster.Find(*senseNotationMasterID); ok {
			seenSec := map[int32]bool{}
			for _, d := range notation.Details {
				if d != nil && d.Position >= 1 && d.Position <= 5 && d.TimingSecond > 0 && !seenSec[d.TimingSecond] {
					seenSec[d.TimingSecond] = true
					schedule = append(schedule, schedEntry{pos: d.Position, sec: d.TimingSecond})
				}
			}
			for i := 0; i < len(schedule); i++ {
				for j := i + 1; j < len(schedule); j++ {
					if schedule[j].sec < schedule[i].sec {
						schedule[i], schedule[j] = schedule[j], schedule[i]
					}
				}
			}
		}
	}
	if len(schedule) == 0 {
		duration := int32(120)
		if music != nil && music.MusicTimeSecond > 0 {
			duration = music.MusicTimeSecond
		}
		interval := duration / int32(len(normalLiveDefaultSensePositions)+1)
		if interval <= 0 {
			return
		}
		for idx, pos := range normalLiveDefaultSensePositions {
			schedule = append(schedule, schedEntry{pos: pos, sec: interval * int32(idx+1)})
		}
	}

	required := map[protocol.SenseLightTypes]int32{}
	freeRequired := int32(0)
	if cond != nil {
		if cond.SupportLight > 0 {
			required[protocol.SenseLightTypes_Support] = cond.SupportLight
		}
		if cond.ControlLight > 0 {
			required[protocol.SenseLightTypes_Control] = cond.ControlLight
		}
		if cond.AmplificationLight > 0 {
			required[protocol.SenseLightTypes_Amplification] = cond.AmplificationLight
		}
		if cond.SpecialLight > 0 {
			required[protocol.SenseLightTypes_Special] = cond.SpecialLight
		}
		freeRequired = cond.FreeLight
	}
	requiredCount := freeRequired
	for _, c := range required {
		requiredCount += c
	}
	if requiredCount <= 0 {
		requiredCount = unit.StarActSenseLightCount
	}

	fixedCounts := map[protocol.SenseLightTypes]int32{}
	for k := range required {
		fixedCounts[k] = 0
	}
	currentLights := make([]protocol.SenseLightTypes, 0, 12)
	freeCount := int32(0)
	clearLights := func() {
		currentLights = currentLights[:0]
		for k := range fixedCounts {
			fixedCounts[k] = 0
		}
		freeCount = 0
	}
	grantLights := func(lights []protocol.SenseLightTypes, conversions int32) ([]protocol.SenseLightTypes, bool) {
		granted := make([]protocol.SenseLightTypes, 0, len(lights))
		if requiredCount <= 0 {
			return granted, false
		}
		for _, light := range lights {
			accepted := false
			var added protocol.SenseLightTypes
			if light == protocol.SenseLightTypes_Variable {
				accepted = true
				added = light
			} else if req, ok := required[light]; ok && fixedCounts[light] < req {
				fixedCounts[light]++
				accepted = true
				added = light
			} else if freeCount < freeRequired {
				freeCount++
				accepted = true
				added = light
			} else if conversions > 0 {
				conversions--
				accepted = true
				added = protocol.SenseLightTypes_Variable
			}
			if accepted {
				currentLights = append(currentLights, added)
				granted = append(granted, added)
			}
			if int32(len(currentLights)) >= requiredCount {
				clearLights()
				return granted, true
			}
		}
		return granted, false
	}

	if len(openingLights) > 0 {
		granted, isStarAct := grantLights(openingLights, 0)
		unit.TimeEvents[0] = &protocol.TimingEvent{
			TotalSenseLights: append([]protocol.SenseLightTypes(nil), currentLights...),
			GrantSenseLights: granted,
			IsStarAct:        isStarAct,
			LostLights:       false,
			AcquirableLights: append([]protocol.SenseLightTypes(nil), openingLights...),
			SenseIds:         []int64{},
			SenseVoiceIds:    []int64{},
			SenseMasterId:    0,
		}
	}

	sensesByActor := map[int64][]*protocol.Sense{}
	for _, se := range unit.PossibleSenses {
		sensesByActor[se.OriginalActorId] = append(sensesByActor[se.OriginalActorId], se)
	}
	lastFired := map[[2]int64]int32{}

	firstRecast := func(branches []*protocol.EffectBranch) *protocol.Effect {
		if len(branches) == 0 || branches[0] == nil {
			return nil
		}
		for _, e := range branches[0].SenseEffects {
			if e != nil && e.EffectTypes == 21 {
				return e
			}
		}
		return nil
	}
	applyRecast := func(eff *protocol.Effect) {
		if eff == nil {
			return
		}
		for _, t := range eff.Targets {
			if t == nil || t.TargetActorId == nil {
				continue
			}
			tid := *t.TargetActorId
			delta := int32(t.Value)
			for j := int64(0); ; j++ {
				prev, ok := lastFired[[2]int64{tid, j}]
				if !ok {
					break
				}
				lastFired[[2]int64{tid, j}] = prev - delta
			}
		}
	}
	starActRecast := firstRecast(unit.StarAct.EffectBranches)

	for _, slot := range schedule {
		timingSec := slot.sec
		actor := unit.Actors[slot.pos]
		if actor == nil {
			continue
		}
		actorSenses := sensesByActor[actor.Id]
		pickedIdx := -1
		for j, se := range actorSenses {
			prev, seen := lastFired[[2]int64{se.ActorId, int64(j)}]
			if !seen || se.CoolTime <= timingSec-prev {
				pickedIdx = j
				break
			}
		}
		if pickedIdx < 0 {
			clearLights()
			var acq []protocol.SenseLightTypes
			if len(actorSenses) > 0 {
				acq = append([]protocol.SenseLightTypes(nil), actorSenses[0].AcquirableLights...)
			} else {
				acq = []protocol.SenseLightTypes{}
			}
			unit.TimeEvents[timingSec] = &protocol.TimingEvent{
				TotalSenseLights: []protocol.SenseLightTypes{},
				GrantSenseLights: []protocol.SenseLightTypes{},
				IsStarAct:        false,
				LostLights:       true,
				AcquirableLights: acq,
				SenseIds:         []int64{},
				SenseVoiceIds:    []int64{},
				SenseMasterId:    0,
			}
			continue
		}

		se := actorSenses[pickedIdx]
		if se.SenseType == protocol.SenseTypes_None {
			unit.TimeEvents[timingSec] = &protocol.TimingEvent{
				TotalSenseLights: append([]protocol.SenseLightTypes(nil), currentLights...),
				GrantSenseLights: []protocol.SenseLightTypes{},
				IsStarAct:        false,
				LostLights:       false,
				AcquirableLights: []protocol.SenseLightTypes{},
				SenseIds:         []int64{},
				SenseVoiceIds:    []int64{},
				SenseMasterId:    0,
			}
			continue
		}

		granted, isStarAct := grantLights(se.AcquirableLights, wrongLightConversions[se.ActorId])
		if se.SenseEffect != nil {
			applyRecast(firstRecast(se.SenseEffect.EffectBranches))
		}
		lastFired[[2]int64{actor.Id, int64(pickedIdx)}] = timingSec
		if isStarAct {
			applyRecast(starActRecast)
		}
		senseIDs := append([]int64{se.Id}, se.CombinationSenseId...)
		unit.TimeEvents[timingSec] = &protocol.TimingEvent{
			TotalSenseLights: append([]protocol.SenseLightTypes(nil), currentLights...),
			GrantSenseLights: granted,
			IsStarAct:        isStarAct,
			LostLights:       false,
			AcquirableLights: append([]protocol.SenseLightTypes(nil), se.AcquirableLights...),
			SenseIds:         senseIDs,
			SenseVoiceIds:    []int64{},
			SenseMasterId:    0,
		}
	}
}

func decodeJSONMap(raw []byte) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

func jsonInt64Ptr(m map[string]any, keys ...string) *int64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				vv := int64(n)
				return &vv
			case int64:
				vv := n
				return &vv
			case string:
				if parsed, err := strconv.ParseInt(n, 10, 64); err == nil {
					return &parsed
				}
			}
		}
	}
	return nil
}

func jsonBoolVal(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k].(bool); ok {
			return v
		}
	}
	return false
}

type characterInstanceRow struct {
	ID                      int64  `gorm:"column:id"`
	UserID                  int64  `gorm:"column:user_id"`
	ProtocolObjectID        int64  `gorm:"column:protocol_object_id"`
	CharacterMasterID       int64  `gorm:"column:character_master_id"`
	CharacterBaseID         *int64 `gorm:"column:character_base_id"`
	CharacterBaseMasterID   *int64 `gorm:"column:character_base_master_id"`
	Level                   int32  `gorm:"column:level"`
	Experience              int64  `gorm:"column:experience"`
	SenseLevel              int32  `gorm:"column:sense_level"`
	BloomLevel              int32  `gorm:"column:bloom_level"`
	AwakeningLevel          int32  `gorm:"column:awakening_level"`
	Favorite                bool   `gorm:"column:favorite"`
	SlotPosition            int32  `gorm:"column:slot_position"`
	LeaderPosition          int32  `gorm:"column:leader_position"`
	PosterMasterID          *int64 `gorm:"column:poster_master_id"`
	PosterLevel             int32  `gorm:"column:poster_level"`
	PosterBreakthroughPhase int32  `gorm:"column:poster_breakthrough_phase"`
	AccessoryInstanceID     *int64 `gorm:"column:accessory_instance_id"`
	AccessoryMasterID       *int64 `gorm:"column:accessory_master_id"`
	AccessoryLevel          int32  `gorm:"column:accessory_level"`
	AccessoryEffectIDs      []byte `gorm:"column:accessory_effect_ids"`
}
