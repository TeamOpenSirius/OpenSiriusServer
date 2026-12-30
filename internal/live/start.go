// Package live implements Lives vertical slices including start, finish, scoring, and rewards.

package live

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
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
	rows := s.loadPartyCharacters(s.Deps.DB, accountID, partyID, isLesson)
	return s.buildActorUnitFromRows(rows, live, music, activeLiveID, isLesson)
}

func (s *Service) loadPartyCharacters(db *gorm.DB, accountID, partyID int64, isLesson bool) []characterInstanceRow {
	const baseCols = `ci.id, ci.user_id, ci.protocol_object_id, ci.character_master_id, ci.character_base_id,
		ci.character_base_master_id, ci.level, ci.experience, ci.sense_level, ci.bloom_level, ci.awakening_level,
		COALESCE(ci.favorite, false) AS favorite`
	var rows []characterInstanceRow
	if isLesson && partyID <= 0 {
		_ = db.Raw(`SELECT `+baseCols+` FROM character_instances ci WHERE ci.user_id = ? ORDER BY ci.id LIMIT 1`, accountID).Scan(&rows).Error
		return rows
	}
	if partyID > 0 {
		_ = db.Raw(`SELECT `+baseCols+` FROM party_slots ps JOIN parties p ON p.id = ps.party_id
			JOIN character_instances ci ON ci.id = ps.character_instance_id
			WHERE p.user_id = ? AND (p.protocol_object_id = ? OR p.id = ?) ORDER BY ps.position LIMIT 5`, accountID, partyID, partyID).Scan(&rows).Error
	}
	if len(rows) == 0 {
		limit := 5
		_ = limit
		_ = db.Raw(`SELECT `+baseCols+` FROM character_instances ci WHERE ci.user_id = ? ORDER BY ci.id LIMIT 5`, accountID).Scan(&rows).Error
	}
	return rows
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
			base := s.buildActorUnitFromRows(rows, live, music, activeLiveID, false)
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

func (s *Service) buildActorUnitFromRows(rows []characterInstanceRow, live *protocol.LiveMaster, music *protocol.MusicMaster, activeLiveID int64, isLesson bool) *protocol.LiveUnit {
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
	md := s.masterDB()
	var totalStatus int32
	var starActCond *protocol.StarActConditionMaster
	for i, ch := range rows {
		pos := int32(i + 1)
		baseID := int64(0)
		if ch.CharacterBaseMasterID != nil {
			baseID = *ch.CharacterBaseMasterID
		} else if ch.CharacterBaseID != nil {
			baseID = *ch.CharacterBaseID
		}
		var cm *protocol.CharacterMaster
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

		// Populate PossibleSenses from SenseMaster so the Unity LiveEngine can schedule senses.
		if cm != nil && md != nil && md.SenseMaster != nil {
			if sm, ok := md.SenseMaster.Find(cm.SenseMasterId); ok {
				lightType := protocol.SenseLightTypes_Support
				if sm.Type >= protocol.SenseTypes_Support && sm.Type <= protocol.SenseTypes_Special {
					lightType = protocol.SenseLightTypes(sm.Type)
				}
				lightCount := sm.LightCount
				if lightCount <= 0 {
					lightCount = 1
				}
				lights := make([]protocol.SenseLightTypes, lightCount)
				for k := range lights {
					lights[k] = lightType
				}
				scoreFactor := sm.AcquirableScorePercent + sm.ScoreUpPerLevel*(senseLvl-1)
				unit.PossibleSenses = append(unit.PossibleSenses, &protocol.Sense{
					Id:               actor.Id,
					ActorId:          actor.Id,
					CoolTime:         sm.CoolTime,
					SenseType:        sm.Type,
					AcquirableLights: lights,
					PreSenseEffect:   []*protocol.Effect{},
					SenseEffect: &protocol.SenseEffect{
						ScoreFactor:     scoreFactor,
						Principal:       sm.AcquirableGauge,
						BranchCondition: protocol.BranchConditionTypes(sm.BranchCondition1),
						EffectBranches:  []*protocol.EffectBranch{},
					},
					PosterEffect:       []*protocol.Effect{},
					AccessoryEffect:    []*protocol.Effect{},
					CombinationSenseId: []int64{},
					SenseMasterId:      sm.Id,
					OriginalActorId:    actor.Id,
				})
			}
		}

		// Populate leader StarAct and StarActSenseLightCount from Position 1.
		if pos == 1 {
			unit.StarAct.ActorId = actor.Id
			if cm != nil && md != nil && md.StarActMaster != nil {
				samID := cm.StarActMasterId
				if ch.AwakeningLevel > 0 && cm.AwakenStarActMasterId != nil && *cm.AwakenStarActMasterId > 0 {
					samID = *cm.AwakenStarActMasterId
				}
				if sam, ok := md.StarActMaster.Find(samID); ok {
					unit.StarAct.ScoreFactor = sam.AcquirableScorePercent + sam.ScoreUpPerLevel*liveMaxInt32(ch.BloomLevel, 0)
					unit.StarAct.BranchCondition = protocol.BranchConditionTypes(sam.BranchCondition1)
					if md.StarActConditionMaster != nil {
						if sac, ok := md.StarActConditionMaster.Find(sam.StarActConditionMasterId); ok {
							sacCopy := sac
							starActCond = &sacCopy
							totalLights := sac.FreeLight + sac.SupportLight + sac.ControlLight + sac.AmplificationLight + sac.SpecialLight
							if totalLights > 0 {
								unit.StarActSenseLightCount = totalLights
							}
						}
					}
				}
			}
		}
	}
	unit.TotalStatus = totalStatus
	populateLiveUnitTimeEvents(unit, music, starActCond)
	return unit
}

var normalLiveDefaultSensePositions = [8]int32{1, 2, 3, 4, 5, 3, 2, 1}

// populateLiveUnitTimeEvents builds the exact Sense and StarAct TimingEvent map
// matching the 8-slot default Sense axis (positions 1,2,3,4,5,3,2,1 at musicTime/9 intervals).
func populateLiveUnitTimeEvents(unit *protocol.LiveUnit, music *protocol.MusicMaster, cond *protocol.StarActConditionMaster) {
	if unit == nil || len(unit.PossibleSenses) == 0 {
		return
	}
	duration := int32(120)
	if music != nil && music.MusicTimeSecond > 0 {
		duration = music.MusicTimeSecond
	}
	interval := duration / int32(len(normalLiveDefaultSensePositions)+1)
	if interval <= 0 {
		return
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
	grantLights := func(lights []protocol.SenseLightTypes) ([]protocol.SenseLightTypes, bool) {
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

	sensesByActor := map[int64][]*protocol.Sense{}
	for _, se := range unit.PossibleSenses {
		sensesByActor[se.OriginalActorId] = append(sensesByActor[se.OriginalActorId], se)
	}
	lastFired := map[[2]int64]int32{}

	for idx, pos := range normalLiveDefaultSensePositions {
		timingSec := interval * int32(idx+1)
		actor := unit.Actors[pos]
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

		granted, isStarAct := grantLights(se.AcquirableLights)
		lastFired[[2]int64{actor.Id, int64(pickedIdx)}] = timingSec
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
	ID                    int64  `gorm:"column:id"`
	UserID                int64  `gorm:"column:user_id"`
	ProtocolObjectID      int64  `gorm:"column:protocol_object_id"`
	CharacterMasterID     int64  `gorm:"column:character_master_id"`
	CharacterBaseID       *int64 `gorm:"column:character_base_id"`
	CharacterBaseMasterID *int64 `gorm:"column:character_base_master_id"`
	Level                 int32  `gorm:"column:level"`
	Experience            int64  `gorm:"column:experience"`
	SenseLevel            int32  `gorm:"column:sense_level"`
	BloomLevel            int32  `gorm:"column:bloom_level"`
	AwakeningLevel        int32  `gorm:"column:awakening_level"`
	Favorite              bool   `gorm:"column:favorite"`
}
