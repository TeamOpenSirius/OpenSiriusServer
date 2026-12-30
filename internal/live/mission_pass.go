package live

import (
	"context"
	"sort"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Mission Pass Point Granting ///////////////////

// grantMissionPassPointAsync grants Mission Pass points to the user's active Mission Pass
// state and grants the corresponding Mission Pass point item, mirroring C# GrantMissionPassPointAsync.
func (s *Service) grantMissionPassPointAsync(ctx context.Context, tx *gorm.DB, accountID int64, acquiredPoint int32, now int64) ([]protocol.IDataObjectUnion, error) {
	master := findActiveMissionPassMaster(s.masterDB(), now)
	if master == nil || master.Id <= 0 || master.ItemMasterId <= 0 || acquiredPoint <= 0 {
		return nil, nil
	}
	res := tx.WithContext(ctx).Exec(`
		UPDATE mission_pass_states
		SET points = points + ?, updated_at = ?, revision = revision + 1
		WHERE user_id = ? AND mission_pass_master_id = ?
	`, acquiredPoint, now, accountID, master.Id)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	updates, _, err := s.grantLiveRewards(tx, accountID, []liveRewardGrant{{
		Type:     protocol.ThingTypes_Item,
		MasterID: master.ItemMasterId,
		Quantity: acquiredPoint,
	}}, s.masterDB(), now)
	return updates, err
}

/////////////////// Mission Pass Master Lookup ///////////////////

func findActiveMissionPassMaster(md *protocol.MasterDatabase, now int64) *protocol.MissionPassMaster {
	if md == nil || md.MissionPassMaster == nil {
		return nil
	}
	gameNow := time.UnixMilli(now).UTC()
	var candidates []protocol.MissionPassMaster
	for _, row := range md.MissionPassMaster.All() {
		if row.Id > 0 && row.ItemMasterId > 0 && !row.StartDate.After(gameNow) && gameNow.Before(row.EndDate) {
			candidates = append(candidates, row)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].StartDate.After(candidates[j].StartDate)
	})
	return &candidates[0]
}
