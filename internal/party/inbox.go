package party

import (
	"context"
	"errors"
	"fmt"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

/////////////////// Inbox Queries ///////////////////

// withinWindow reports whether an inbox row is claimable by time and claim state.
func (r *piInboxRow) withinWindow(now int64) bool {
	return r.ClaimedAt == nil && r.DeletedAt == nil &&
		r.StartsAt <= now && (r.ExpiresAt == nil || *r.ExpiresAt >= now)
}

// inboxRowClaimable reports whether an inbox attachment can be granted.
func (s *Service) inboxRowClaimable(row *piInboxRow, now int64) bool {
	if !row.withinWindow(now) || row.AttachmentID == nil {
		return false
	}
	return s.supportsThing(thingGrantSpec{
		Type:     protocol.ThingTypes(row.ResourceType),
		MasterID: row.ResourceMasterID,
		Quantity: row.Quantity,
	})
}

// CheckInboxPackages validates inbox packages and returns success.
func (s *Service) CheckInboxPackages(
	ctx context.Context,
	accountID int64,
) (*PartyInboxResult[*protocol.BooleanResult], error) {
	if accountID <= 0 {
		return nil, reject("invalid_account", 401)
	}
	now := s.NowMs()
	rows, err := s.queryInboxRows(ctx, s.DB, accountID, nil, now, false)
	if err != nil {
		return nil, err
	}
	for index := range rows {
		_ = s.inboxRowClaimable(&rows[index], now)
	}
	return &PartyInboxResult[*protocol.BooleanResult]{
		Payload: &protocol.BooleanResult{IsSuccess: true},
	}, nil
}

// queryInboxRows loads inbox recipient, message, and attachment rows.
func (s *Service) queryInboxRows(
	ctx context.Context,
	database *gorm.DB,
	accountID int64,
	protocolIDs []int64,
	now int64,
	onlyUnclaimed bool,
) ([]piInboxRow, error) {
	query := `
		SELECT r.protocol_object_id AS inbox_id, m.id AS message_id, a.id AS attachment_id,
		       COALESCE(a.resource_type, 0) AS resource_type,
		       COALESCE(a.resource_master_id, 0) AS resource_master_id,
		       COALESCE(a.quantity, 0) AS quantity,
		       m.title, m.body, r.delivered_at, r.claimed_at, r.deleted_at, m.starts_at, m.expires_at
		FROM mail_recipients r
		JOIN mail_messages m ON m.id = r.message_id
		LEFT JOIN mail_attachments a ON a.message_id = m.id
		WHERE r.user_id = ?`
	args := []any{accountID}
	if len(protocolIDs) > 0 {
		query += ` AND r.protocol_object_id IN ?`
		args = append(args, protocolIDs)
	}
	if onlyUnclaimed {
		query += ` AND r.claimed_at IS NULL AND r.deleted_at IS NULL AND m.starts_at <= ? AND (m.expires_at IS NULL OR m.expires_at >= ?)`
		args = append(args, now, now)
	}
	query += ` ORDER BY r.delivered_at, m.id, a.id`
	var rows []piInboxRow
	err := database.WithContext(ctx).Raw(query, args...).Scan(&rows).Error
	return rows, err
}

/////////////////// Poster Reward Helpers ///////////////////

// posterThingGrant describes an item reward unlocked by poster phase.
type posterThingGrant struct {
	Type     protocol.ThingTypes
	MasterID int64
	Quantity int64
}

// posterPhaseItemGrants returns item rewards unlocked by a poster phase.
func posterPhaseItemGrants(
	master *protocol.PosterMaster,
	previousPhase, phaseTo int32,
) []posterThingGrant {
	if master == nil {
		return nil
	}
	order := make([]int64, 0)
	totals := make(map[int64]int64)
	for _, costume := range master.Costumes {
		if costume == nil || costume.Phase <= previousPhase || costume.Phase > phaseTo ||
			costume.ItemMasterId == nil || *costume.ItemMasterId <= 0 || costume.Quantity <= 0 {
			continue
		}
		itemID := *costume.ItemMasterId
		if _, ok := totals[itemID]; !ok {
			order = append(order, itemID)
		}
		totals[itemID] += int64(costume.Quantity)
	}
	out := make([]posterThingGrant, 0, len(order))
	for _, itemID := range order {
		out = append(out, posterThingGrant{
			Type: protocol.ThingTypes_Item, MasterID: itemID, Quantity: totals[itemID],
		})
	}
	return out
}

// supportsPosterItemGrant reports whether a poster reward item is grantable.
func supportsPosterItemGrant(
	md *protocol.MasterDatabase,
	masterID, quantity int64,
) bool {
	if md == nil || md.ItemMaster == nil || masterID <= 0 || quantity <= 0 {
		return false
	}
	_, ok := md.ItemMaster.Find(masterID)
	return ok
}

// unlockPosterCostumes unlocks poster costumes through the requested phase.
func (s *Service) unlockPosterCostumes(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	master *protocol.PosterMaster,
	phase int32,
	nowMs int64,
) (*int64, error) {
	if master == nil {
		return nil, nil
	}
	seen := make(map[int64]struct{})
	var first *int64
	for _, costume := range master.Costumes {
		if costume == nil || costume.Phase > phase ||
			costume.CostumeMasterId == nil || *costume.CostumeMasterId <= 0 {
			continue
		}
		costumeMasterID := *costume.CostumeMasterId
		if _, ok := seen[costumeMasterID]; ok {
			continue
		}
		seen[costumeMasterID] = struct{}{}
		if first == nil {
			value := costumeMasterID
			first = &value
		}
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO costume_instances (
				user_id, costume_master_id, acquired_at, updated_at, revision
			) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT (user_id, costume_master_id) DO NOTHING
		`, userID, costumeMasterID, nowMs, nowMs).Error; err != nil {
			return nil, err
		}
	}
	return first, nil
}

// grantPosterCopy grants a poster copy or duplicate conversion.
func (s *Service) grantPosterCopy(
	ctx context.Context,
	tx *gorm.DB,
	userID int64,
	md *protocol.MasterDatabase,
	masterID, nowMs int64,
) (*protocol.ReceivedThing, []*protocol.ReceivedThing, bool, *int64, error) {
	if md == nil || md.PosterMaster == nil {
		return nil, nil, false, nil, fmt.Errorf("poster master table missing")
	}
	master, ok := md.PosterMaster.Find(masterID)
	if !ok {
		return nil, nil, false, nil, fmt.Errorf("poster master missing master_id=%d", masterID)
	}
	var poster gachaShopPosterInstanceRecord
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND poster_master_id = ?", userID, masterID).
		Order("id").First(&poster).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := tx.WithContext(ctx).Exec(`
			INSERT INTO poster_instances (
				user_id, poster_master_id, level, experience,
				acquired_at, updated_at, revision
			) VALUES (?, ?, 1, 0, ?, ?, 1)
		`, userID, masterID, nowMs, nowMs).Error; err != nil {
			return nil, nil, false, nil, err
		}
		costumeMasterID, err := s.unlockPosterCostumes(ctx, tx, userID, &master, 0, nowMs)
		if err != nil {
			return nil, nil, false, nil, err
		}
		return receivedThing(protocol.ThingTypes_Poster, masterID, 1),
			[]*protocol.ReceivedThing{}, true, costumeMasterID, nil
	}
	if err != nil {
		return nil, nil, false, nil, err
	}
	maxPhase := int32(4)
	if master.PosterBreakthroughMaxPhase != nil {
		maxPhase = *master.PosterBreakthroughMaxPhase
	}
	if poster.BreakthroughPhase < maxPhase {
		previousPhase := poster.BreakthroughPhase
		afterPhase := previousPhase + 1
		if err := tx.WithContext(ctx).Model(&gachaShopPosterInstanceRecord{}).
			Where("id = ?", poster.ID).
			Updates(map[string]any{
				"breakthrough_phase": afterPhase,
				"updated_at":         nowMs,
				"revision":           gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return nil, nil, false, nil, err
		}
		additional := make([]*protocol.ReceivedThing, 0)
		for _, reward := range posterPhaseItemGrants(&master, previousPhase, afterPhase) {
			if !supportsPosterItemGrant(md, reward.MasterID, reward.Quantity) {
				return nil, nil, false, nil, fmt.Errorf(
					"unsupported reward type=%d master_id=%d quantity=%d",
					reward.Type, reward.MasterID, reward.Quantity)
			}
			if err := s.addItemStack(ctx, tx, userID, itemTypeThing, reward.MasterID, reward.Quantity, nowMs); err != nil {
				return nil, nil, false, nil, err
			}
			additional = append(additional, receivedThingWithOriginal(
				protocol.ThingTypes_Item, reward.MasterID, reward.Quantity,
				protocol.ThingTypes_Poster, masterID))
		}
		costumeMasterID, err := s.unlockPosterCostumes(ctx, tx, userID, &master, afterPhase, nowMs)
		if err != nil {
			return nil, nil, false, nil, err
		}
		received := receivedThing(protocol.ThingTypes_Poster, masterID, 1)
		received.AfterPhase = &afterPhase
		return received, additional, false, costumeMasterID, nil
	}
	var itemID, amount int64
	switch master.Rarity {
	case protocol.PossessionRarities_R:
		itemID, amount = 130063, 5
	case protocol.PossessionRarities_SR:
		itemID, amount = 130064, 5
	case protocol.PossessionRarities_SSR:
		itemID, amount = 130064, 50
	}
	if itemID <= 0 {
		return nil, nil, false, nil, fmt.Errorf("poster duplicate conversion missing poster_master_id=%d", masterID)
	}
	if !supportsPosterItemGrant(md, itemID, amount) {
		return nil, nil, false, nil, fmt.Errorf(
			"unsupported reward type=%d master_id=%d quantity=%d",
			protocol.ThingTypes_Item, itemID, amount)
	}
	if err := s.addItemStack(ctx, tx, userID, itemTypeThing, itemID, amount, nowMs); err != nil {
		return nil, nil, false, nil, err
	}
	return receivedThingWithOriginal(
			protocol.ThingTypes_Item, itemID, amount, protocol.ThingTypes_Poster, masterID),
		[]*protocol.ReceivedThing{}, false, nil, nil
}
