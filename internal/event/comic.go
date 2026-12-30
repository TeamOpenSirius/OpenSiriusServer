package event

import (
	"context"

	dbpkg "github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Comic Reading and First-Read Rewards ///////////////////

// ReadComic marks a comic episode read in comic_states, granting 30 free jewels on first read.
func (s *Service) ReadComic(ctx context.Context, userID, comicEpisodeMasterID int64) (*EventMissionResult[[]*protocol.ReceivedThing], error) {
	res := newEMResult([]*protocol.ReceivedThing{})
	md := s.d.MasterData.Current()
	if md == nil || md.ComicMaster == nil {
		return nil, emError(404, "comic_episode_not_found", ErrEventMissionNotFound)
	}
	var target *protocol.ComicEpisodeMaster
	for _, group := range md.ComicMaster.All() {
		for _, ep := range group.Episodes {
			if ep != nil && ep.Id == comicEpisodeMasterID {
				target = ep
				break
			}
		}
		if target != nil {
			break
		}
	}
	if target == nil {
		return nil, emError(404, "comic_episode_not_found", ErrEventMissionNotFound)
	}
	now := s.nowTime()
	if !target.StartDate.IsZero() && now.Before(target.StartDate) {
		return nil, emError(403, "comic_episode_unavailable", ErrEventMissionDenied)
	}
	nowMs := now.UnixMilli()
	err := dbpkg.WithTx(ctx, s.d.DB, func(tx *gorm.DB) error {
		res.Updates = append(res.Updates, protocol.IDataObjectUnion{Value: &protocol.Comic{
			ComicEpisodeMasterId: comicEpisodeMasterID,
		}})
		var existing int64
		if err := tx.Raw(`SELECT count(*) FROM comic_states WHERE user_id = ? AND comic_episode_master_id = ?`, userID, comicEpisodeMasterID).Scan(&existing).Error; err != nil {
			return err
		}
		firstRead := existing == 0
		if firstRead {
			if err := tx.Exec(
				`INSERT INTO comic_states (user_id, comic_episode_master_id, unlocked_at, read_at, revision)
				 VALUES (?, ?, ?, ?, 1)
				 ON CONFLICT (user_id, comic_episode_master_id) DO UPDATE SET read_at = EXCLUDED.read_at`,
				userID, comicEpisodeMasterID, nowMs, nowMs,
			).Error; err != nil {
				return err
			}
			acc := newEMGrantAccumulator()
			if err := s.grantRewards(ctx, tx, userID, []emRewardGrant{{Type: protocol.ThingTypes_Jewel, MasterID: 0, Quantity: emFirstReadJewel}}, acc); err != nil {
				return err
			}
			s.currencyUpdates(ctx, tx, userID, acc)
			res.Payload = acc.receivedThings()
			res.Updates = append(res.Updates, acc.updates...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
