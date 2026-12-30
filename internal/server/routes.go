package server

import (
	"context"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/account"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/character"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/circle"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/event"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/friend"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/gacha"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/gameplay"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/live"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/party"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/photo"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/poster"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/shop"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/userdata"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

/////////////////// Vertical Domain Route Wiring ///////////////////

// registerCoreRoutes wires all 13 vertical domain packages onto the shared Gin
// router using thin callback hooks so domains remain acyclic and decoupled.
func registerCoreRoutes(r *gin.Engine, d *deps.Deps) {
	// Shared domain service handles needed for cross-domain callback hooks.
	gachaSvc := gacha.New(d)
	liveSvc := live.NewService(d)
	eventSvc := event.NewService(d, event.Hooks{
		ReadActivePhotoAssignments: photo.ReadActiveAssignments,
	})

	// Account <-> UserData lazy initialization & user projection hooks.
	var ensureInitialized func(ctx context.Context, accountID int64) error
	accountSvc := account.NewService(d, account.Hooks{
		EnsureInitialized: func(ctx context.Context, accountID int64) error {
			if ensureInitialized == nil {
				return nil
			}
			return ensureInitialized(ctx, accountID)
		},
		ReconcileMissionProgress: eventSvc.ReconcileMissionProgress,
	})
	userdataSvc := userdata.NewService(d, userdata.Hooks{
		GetCurrentUser:            accountSvc.GetCurrentUser,
		ReconcileMissionProgress:  eventSvc.ReconcileMissionProgress,
		ReconcileBeginnerMissions: eventSvc.ReconcileBeginnerMissions,
	})
	ensureInitialized = userdataSvc.EnsureInitialized

	/////////////////// Core Account, UserData & Home ///////////////////

	account.RegisterRoutes(r, d, account.Hooks{
		EnsureInitialized:        userdataSvc.EnsureInitialized,
		ReconcileMissionProgress: eventSvc.ReconcileMissionProgress,
	})
	userdata.RegisterRoutes(r, d, userdata.Hooks{
		GetCurrentUser:            accountSvc.GetCurrentUser,
		ReconcileMissionProgress:  eventSvc.ReconcileMissionProgress,
		ReconcileBeginnerMissions: eventSvc.ReconcileBeginnerMissions,
	})

	/////////////////// Roster, Inventory & Parties ///////////////////

	character.RegisterRoutes(r, d, character.Hooks{
		EnsureInitialized:        userdataSvc.EnsureInitialized,
		ReconcileMissionProgress: eventSvc.ReconcileMissionProgress,
	})
	poster.RegisterRoutes(r, d, poster.Hooks{
		ReconcileMissionProgress: eventSvc.ReconcileMissionProgress,
	})
	party.RegisterRoutes(r, d, party.Hooks{
		EnsureInitialized: userdataSvc.EnsureInitialized,
		ReconcileStampMissions: func(
			ctx context.Context,
			tx *gorm.DB,
			accountID int64,
			nowMs int64,
		) ([]protocol.IDataObjectUnion, []any, error) {
			updates, effects, err := eventSvc.ReconcileStampMissions(ctx, tx, accountID, nowMs)
			if err != nil {
				return nil, nil, err
			}
			outEffects := make([]any, len(effects))
			for i, eff := range effects {
				outEffects[i] = eff
			}
			return updates, outEffects, nil
		},
	})

	/////////////////// Live & Competitive Gameplay Modes ///////////////////

	live.RegisterRoutes(r, d)
	gameplay.RegisterRoutes(r, d, gameplay.Hooks{
		GrantLiveRewards: func(
			tx *gorm.DB,
			accountID int64,
			grants []gameplay.LiveRewardGrant,
			md *protocol.MasterDatabase,
			now int64,
		) ([]protocol.IDataObjectUnion, bool, error) {
			adapted := make([]live.LiveRewardGrant, len(grants))
			for i, g := range grants {
				adapted[i] = live.LiveRewardGrant{
					Type:     g.Type,
					MasterID: g.MasterID,
					Quantity: g.Quantity,
				}
			}
			return liveSvc.GrantLiveRewards(tx, accountID, adapted, md, now)
		},
	})

	/////////////////// Economy, Events, Social & Photos ///////////////////

	gacha.RegisterRoutes(r, d)
	shop.RegisterRoutes(r, d)
	event.RegisterRoutes(r, d, event.Hooks{
		ReadActivePhotoAssignments: photo.ReadActiveAssignments,
	})
	circle.RegisterRoutes(r, d, circle.Hooks{
		GetCurrentUser:         accountSvc.GetCurrentUser,
		UpsertMissionProgress:  eventSvc.UpsertMissionProgress,
		CollectTouchedMissions: eventSvc.CollectTouchedMissions,
	})
	friend.RegisterRoutes(r, d, friend.Hooks{
		GrantThing: gachaSvc.GrantThing,
	})
	photo.RegisterRoutes(r, d, photo.Hooks{
		ReconcileMissionProgress: eventSvc.ReconcileMissionProgress,
	})
}
