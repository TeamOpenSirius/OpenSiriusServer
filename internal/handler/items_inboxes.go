package handler

import (
	"net/http"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

func inboxReceiveFailure(c *gin.Context, statusCode int) {
	_ = apiwire.Result{
		StatusCode: statusCode,
		Payload:    &protocol.InboxReceiveResult{ReceivedThings: []*protocol.ReceivedThing{}, HasNotReceiveThings: true},
	}.Write(c)
}

func operationIDFromContext(c *gin.Context) string {
	for _, name := range []string{"X-Request-Id", "X-Correlation-Id", "X-Operation-Id", "X-Request-Sequence"} {
		if v := c.GetHeader(name); v != "" {
			return v
		}
	}
	return ""
}

// RegisterItemsInboxesRoutes mounts ItemsController, PossessionsController, and InboxesController.
func RegisterItemsInboxesRoutes(r *gin.Engine, svc *service.Container) {
	pi := service.NewPartyInboxService(svc)
	authMW := auth.RequireSession(svc.DB)

	items := r.Group("/api/Items", authMW)
	{
		items.POST("/UseBuffItem/:itemMasterId", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			itemID, iok := parseRouteID(c, "itemMasterId")
			if !iok || itemID <= 0 || !matchOptionalQueryID(c, "itemMasterId", itemID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.UseBuffItem(c.Request.Context(), p.AccountID, itemID)
			writePIBoolResult(c, res, err)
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
			res, err := pi.UseStaminaRecoveryItems(c.Request.Context(), p.AccountID, payload.Items, operationIDFromContext(c))
			writePIBoolResult(c, res, err)
		})

		items.POST("/ExchangeCharacterPiece", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				_ = apiwire.Result{
					StatusCode: http.StatusUnauthorized,
					Payload:    (*protocol.ReceivedThing)(nil),
				}.Write(c)
				return
			}
			itemMasterIDs, err := apiwire.ReadRequest[[]int64](c)
			if err != nil {
				_ = apiwire.Result{
					StatusCode: http.StatusBadRequest,
					Payload:    (*protocol.ReceivedThing)(nil),
				}.Write(c)
				return
			}
			res, err := pi.ExchangeCharacterPiece(c.Request.Context(), p.AccountID, itemMasterIDs, operationIDFromContext(c))
			if err != nil {
				_ = apiwire.Result{
					StatusCode: partyInboxStatus(err),
					Payload:    (*protocol.ReceivedThing)(nil),
				}.Write(c)
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, false)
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
			res, err := pi.SetCostumeFavorite(c.Request.Context(), p.AccountID, payload.CostumeMasterId, payload.CharacterBaseMasterId, payload.SetFavorite)
			writePIBoolResult(c, res, err)
		})

		poss.POST("/AddFavoriteStamp/:mStampId", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			stampID, sok := parseRouteID(c, "mStampId")
			if !sok || stampID <= 0 || !matchOptionalQueryID(c, "mStampId", stampID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.AddFavoriteStamp(c.Request.Context(), p.AccountID, stampID)
			writePIBoolResult(c, res, err)
		})

		poss.POST("/RemoveFavoriteStamp/:mStampId", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			stampID, sok := parseRouteID(c, "mStampId")
			if !sok || stampID <= 0 || !matchOptionalQueryID(c, "mStampId", stampID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.RemoveFavoriteStamp(c.Request.Context(), p.AccountID, stampID)
			writePIBoolResult(c, res, err)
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
			res, err := pi.SortFavoriteStamps(c.Request.Context(), p.AccountID, payload.StampMasterIds)
			writePIBoolResult(c, res, err)
		})
	}

	inboxes := r.Group("/api/Inboxes", authMW)
	{
		inboxes.POST("/CheckPackagesAsync", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			res, err := pi.CheckInboxPackages(c.Request.Context(), p.AccountID)
			if err != nil {
				_ = apiwire.Result{
					StatusCode: partyInboxStatus(err),
					Payload:    &protocol.BooleanResult{IsSuccess: false},
				}.Write(c)
				return
			}
			_ = apiwire.Result{StatusCode: http.StatusOK, Payload: res.Payload}.Write(c)
		})

		inboxes.POST("/BulkReceive", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.BulkReceivePayload](c)
			if err != nil || payload == nil || payload.InboxIds == nil {
				inboxReceiveFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.ReceiveInboxes(c.Request.Context(), p.AccountID, payload.InboxIds)
			if err != nil {
				inboxReceiveFailure(c, partyInboxStatus(err))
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
			if !iok || inboxID <= 0 || !matchOptionalQueryID(c, "inboxId", inboxID) {
				inboxReceiveFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.ReceiveInboxes(c.Request.Context(), p.AccountID, []int64{inboxID})
			if err != nil {
				inboxReceiveFailure(c, partyInboxStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, true, true)
		})
	}
}
