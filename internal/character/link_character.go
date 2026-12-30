package character

import (
	"context"
	"errors"
	"sort"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Character Base Linking ///////////////////

// LinkCharacter executes the LinkCharacter flow.
func (s *Service) LinkCharacter(
	ctx context.Context,
	accountID, baseMasterID, linkedBaseMasterID int64,
) (*Result[[]*protocol.ReceivedThing], error) {
	return s.linkCharacter(ctx, accountID, baseMasterID, linkedBaseMasterID, false)
}

// ReceiveLinkCharacterReward executes the ReceiveLinkCharacterReward flow.
func (s *Service) ReceiveLinkCharacterReward(
	ctx context.Context,
	accountID, baseMasterID int64,
) (*Result[[]*protocol.ReceivedThing], error) {
	return s.linkCharacter(ctx, accountID, baseMasterID, 0, true)
}

func (s *Service) linkCharacter(
	ctx context.Context,
	accountID, baseMasterID, linkedBaseMasterID int64,
	receiveOnly bool,
) (*Result[[]*protocol.ReceivedThing], error) {
	md, err := s.masterData()
	if err != nil {
		return nil, err
	}
	if md.CharacterBaseMaster == nil {
		return nil, reject(404, "character_base_master_not_found")
	}
	baseMaster, ok := md.CharacterBaseMaster.Find(baseMasterID)
	if !ok {
		return nil, reject(404, "character_base_master_not_found")
	}
	if !receiveOnly {
		if _, ok := md.CharacterBaseMaster.Find(linkedBaseMasterID); !ok {
			return nil, reject(404, "linked_character_base_master_not_found")
		}
	}
	nowMs := s.nowMs()
	var out Result[[]*protocol.ReceivedThing]
	err = s.d.WithTx(ctx, func(tx *gorm.DB) error {
		ownsBase := func(baseID int64) (bool, error) {
			var count int64
			if err := tx.WithContext(ctx).Raw(
				`SELECT COUNT(*) FROM character_instances WHERE user_id = ? AND character_base_master_id = ?`,
				accountID, baseID,
			).Scan(&count).Error; err != nil {
				return false, err
			}
			return count > 0, nil
		}
		if !receiveOnly {
			owned, err := ownsBase(baseMasterID)
			if err != nil {
				return err
			}
			if !owned {
				return reject(409, "character_not_owned")
			}
			ownedLinked, err := ownsBase(linkedBaseMasterID)
			if err != nil {
				return err
			}
			if !ownedLinked {
				return reject(409, "linked_character_not_owned")
			}
		}
		var link struct {
			LinkedBaseID *int64 `gorm:"column:linked_character_base_master_id"`
			CompanyID    int64  `gorm:"column:company_master_id"`
			ClaimedRank  int32  `gorm:"column:reward_received_max_rank"`
			Revision     int64  `gorm:"column:revision"`
		}
		err := tx.WithContext(ctx).Table("character_links").
			Select("linked_character_base_master_id, company_master_id, reward_received_max_rank, revision").
			Where("user_id = ? AND character_base_master_id = ?", accountID, baseMasterID).
			Take(&link).Error
		exists := !errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && exists {
			return err
		}
		if receiveOnly && !exists {
			missions, err := s.ReconcileMissions(ctx, tx, accountID, []int64{baseMasterID}, nowMs)
			if err != nil {
				return err
			}
			out = Result[[]*protocol.ReceivedThing]{
				Payload: []*protocol.ReceivedThing{},
				Updates: missions,
			}
			return nil
		}
		claimed := link.ClaimedRank
		if !receiveOnly {
			if !exists {
				if err := tx.WithContext(ctx).Exec(`
					INSERT INTO character_links (
						user_id, character_base_master_id, linked_character_base_master_id,
						company_master_id, reward_received_max_rank, updated_at, revision
					) VALUES (?, ?, ?, ?, 0, ?, 1)
				`, accountID, baseMasterID, linkedBaseMasterID, baseMaster.CompanyMasterId, nowMs).Error; err != nil {
					return err
				}
				link.CompanyID = baseMaster.CompanyMasterId
				link.Revision = 1
				link.LinkedBaseID = &linkedBaseMasterID
			} else {
				if err := tx.WithContext(ctx).Table("character_links").
					Where("user_id = ? AND character_base_master_id = ?", accountID, baseMasterID).
					Updates(map[string]any{
						"linked_character_base_master_id": linkedBaseMasterID,
						"company_master_id":               baseMaster.CompanyMasterId,
						"updated_at":                      nowMs,
						"revision":                        gorm.Expr("revision + 1"),
					}).Error; err != nil {
					return err
				}
				link.CompanyID = baseMaster.CompanyMasterId
				link.LinkedBaseID = &linkedBaseMasterID
				link.Revision++
			}
		}
		if link.LinkedBaseID == nil || *link.LinkedBaseID <= 0 {
			missions, err := s.ReconcileMissions(ctx, tx, accountID, []int64{baseMasterID}, nowMs)
			if err != nil {
				return err
			}
			out = Result[[]*protocol.ReceivedThing]{
				Payload: []*protocol.ReceivedThing{},
				Updates: missions,
			}
			return nil
		}
		var linkedRank int32
		if err := tx.WithContext(ctx).Raw(
			`SELECT COALESCE(MAX(star_rank), 0) FROM character_instances
			 WHERE user_id = ? AND character_base_master_id = ?`,
			accountID, *link.LinkedBaseID,
		).Scan(&linkedRank).Error; err != nil {
			return err
		}
		received := []*protocol.ReceivedThing{}
		grantUpdates := []protocol.IDataObjectUnion{}
		if linkedRank > claimed {
			grants, err := rankRewardGrants(md, baseMasterID, claimed, linkedRank)
			if err != nil {
				return err
			}
			grantUpdates, received, err = s.GrantThings(ctx, tx, accountID, md, grants, nowMs)
			if err != nil {
				return err
			}
			received = aggregateReceivedThings(received)
			if err := tx.WithContext(ctx).Table("character_links").
				Where("user_id = ? AND character_base_master_id = ?", accountID, baseMasterID).
				Updates(map[string]any{
					"reward_received_max_rank": linkedRank,
					"updated_at":               nowMs,
					"revision":                 gorm.Expr("revision + 1"),
				}).Error; err != nil {
				return err
			}
			link.ClaimedRank = linkedRank
		} else if receiveOnly {
			missions, err := s.ReconcileMissions(ctx, tx, accountID, []int64{baseMasterID}, nowMs)
			if err != nil {
				return err
			}
			out = Result[[]*protocol.ReceivedThing]{
				Payload: []*protocol.ReceivedThing{},
				Updates: append([]protocol.IDataObjectUnion{{
					Value: &protocol.LinkCharacter{
						Id:                          baseMasterID,
						CharacterBaseMasterId:       baseMasterID,
						CompanyMasterId:             link.CompanyID,
						LinkedCharacterBaseMasterId: link.LinkedBaseID,
						RewardReceivedMaxRank:       link.ClaimedRank,
					},
				}}, missions...),
			}
			return nil
		}
		missions, err := s.ReconcileMissions(ctx, tx, accountID, []int64{baseMasterID}, nowMs)
		if err != nil {
			return err
		}
		updates := []protocol.IDataObjectUnion{{
			Value: &protocol.LinkCharacter{
				Id:                          baseMasterID,
				CharacterBaseMasterId:       baseMasterID,
				CompanyMasterId:             link.CompanyID,
				LinkedCharacterBaseMasterId: link.LinkedBaseID,
				RewardReceivedMaxRank:       link.ClaimedRank,
			},
		}}
		updates = append(updates, grantUpdates...)
		updates = append(updates, missions...)
		out = Result[[]*protocol.ReceivedThing]{
			Payload: received,
			Updates: updates,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func rankRewardGrants(
	md *protocol.MasterDatabase,
	baseMasterID int64,
	claimedMaxRank, linkedRank int32,
) ([]ThingGrant, error) {
	if linkedRank <= claimedMaxRank {
		return []ThingGrant{}, nil
	}
	if md == nil || md.StarRankRewardMaster == nil || md.CharacterStarRankRewardGroupMaster == nil {
		return nil, reject(500, "star_rank_reward_master_missing")
	}
	reached := make([]*protocol.StarRankRewardMaster, 0)
	for _, row := range md.StarRankRewardMaster.All() {
		if row.CharacterBaseMasterId == baseMasterID &&
			row.Rank > claimedMaxRank && row.Rank <= linkedRank &&
			row.CharacterStarRankRewardGroupMasterId > 0 {
			rowCopy := row
			reached = append(reached, &rowCopy)
		}
	}
	sort.SliceStable(reached, func(i, j int) bool { return reached[i].Rank < reached[j].Rank })
	grants := make([]ThingGrant, 0)
	for _, rewardMaster := range reached {
		group, ok := md.CharacterStarRankRewardGroupMaster.Find(
			rewardMaster.CharacterStarRankRewardGroupMasterId,
		)
		if !ok {
			return nil, reject(500, "star_rank_reward_group_missing")
		}
		for _, reward := range group.Rewards {
			if reward == nil || reward.ThingQuantity <= 0 {
				return nil, reject(500, "star_rank_reward_invalid")
			}
			grants = append(grants, ThingGrant{
				Type:     reward.ThingType,
				MasterID: reward.ThingId,
				Quantity: int64(reward.ThingQuantity),
			})
		}
	}
	return grants, nil
}
