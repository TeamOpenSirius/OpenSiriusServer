package handler

import (
	"net/http"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterItemsInboxesRoutes mounts ItemsController, PossessionsController, and InboxesController.
func RegisterItemsInboxesRoutes(r *gin.Engine, svc *service.Container) {
	inv := service.NewInventoryService(svc)
	authMW := auth.RequireSession(svc.DB)

	items := r.Group("/api/Items", authMW)
	{
		items.POST("/UseBuffItem/:itemMasterId", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			itemID, iok := parseRouteID(c, "itemMasterId")
			if !iok || !matchOptionalQueryID(c, "itemMasterId", itemID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.UseBuffItem(c.Request.Context(), p.AccountID, itemID)
			writeInventoryBoolResult(c, res, err)
		})

		items.POST("/UseStaminaRecoveryItems", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.UseStaminaRecoveryItemsPayload](c)
			if err != nil || payload == nil || payload.Items == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.UseStaminaRecoveryItems(c.Request.Context(), p.AccountID, payload.Items)
			writeInventoryBoolResult(c, res, err)
		})

		items.POST("/ExchangeCharacterPiece", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			itemMasterIDs, err := apiwire.ReadRequest[[]int64](c)
			if err != nil {
				WriteFault(c, http.StatusBadRequest, 400, "invalid request")
				return
			}
			res, err := inv.ExchangeCharacterPiece(c.Request.Context(), p.AccountID, itemMasterIDs)
			if err != nil {
				WriteFault(c, inventoryStatus(err), int32(inventoryStatus(err)), err.Error())
				return
			}
			WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
		})
	}

	poss := r.Group("/api/Possessions", authMW)
	{
		poss.POST("/SetFavorite", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.CostumeFavoritePayload](c)
			if err != nil || payload == nil || payload.CostumeMasterId <= 0 || payload.CharacterBaseMasterId <= 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SetCostumeFavorite(c.Request.Context(), p.AccountID, payload.CostumeMasterId, payload.CharacterBaseMasterId, payload.SetFavorite)
			writeInventoryBoolResult(c, res, err)
		})

		poss.POST("/AddFavoriteStamp/:mStampId", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			stampID, sok := parseRouteID(c, "mStampId")
			if !sok || !matchOptionalQueryID(c, "mStampId", stampID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.UpdateFavoriteStamp(c.Request.Context(), p.AccountID, stampID, true)
			writeInventoryBoolResult(c, res, err)
		})

		poss.POST("/RemoveFavoriteStamp/:mStampId", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			stampID, sok := parseRouteID(c, "mStampId")
			if !sok || !matchOptionalQueryID(c, "mStampId", stampID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.UpdateFavoriteStamp(c.Request.Context(), p.AccountID, stampID, false)
			writeInventoryBoolResult(c, res, err)
		})

		poss.POST("/SortFavoriteStamps", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.FavoriteStampOrderPayload](c)
			if err != nil || payload == nil || payload.StampMasterIds == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SortFavoriteStamps(c.Request.Context(), p.AccountID, payload.StampMasterIds)
			writeInventoryBoolResult(c, res, err)
		})
	}

	inboxes := r.Group("/api/Inboxes", authMW)
	{
		inboxes.POST("/CheckPackagesAsync", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			res, err := inv.CheckInboxPackages(c.Request.Context(), p.AccountID)
			writeInventoryBoolResult(c, res, err)
		})

		inboxes.POST("/BulkReceive", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.BulkReceivePayload](c)
			if err != nil || payload == nil || payload.InboxIds == nil {
				_ = apiwire.Result{
					StatusCode: http.StatusBadRequest,
					Payload:    &protocol.InboxReceiveResult{ReceivedThings: []*protocol.ReceivedThing{}, HasNotReceiveThings: true},
				}.Write(c)
				return
			}
			res, err := inv.ReceiveInboxes(c.Request.Context(), p.AccountID, payload.InboxIds)
			if err != nil {
				_ = apiwire.Result{
					StatusCode: inventoryStatus(err),
					Payload:    &protocol.InboxReceiveResult{ReceivedThings: []*protocol.ReceivedThing{}, HasNotReceiveThings: true},
				}.Write(c)
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, true, true)
		})

		inboxes.POST("/:inboxId/Receive", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			inboxID, iok := parseRouteID(c, "inboxId")
			if !iok || !matchOptionalQueryID(c, "inboxId", inboxID) {
				_ = apiwire.Result{
					StatusCode: http.StatusBadRequest,
					Payload:    &protocol.InboxReceiveResult{ReceivedThings: []*protocol.ReceivedThing{}, HasNotReceiveThings: true},
				}.Write(c)
				return
			}
			res, err := inv.ReceiveInboxes(c.Request.Context(), p.AccountID, []int64{inboxID})
			if err != nil {
				_ = apiwire.Result{
					StatusCode: inventoryStatus(err),
					Payload:    &protocol.InboxReceiveResult{ReceivedThings: []*protocol.ReceivedThing{}, HasNotReceiveThings: true},
				}.Write(c)
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, true, true)
		})
	}
}
