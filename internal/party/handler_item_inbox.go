package party

import (
	"net/http"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// Item, Possession, and Inbox Routes ///////////////////

// registerItemInboxRoutes mounts ItemsController, PossessionsController, and InboxesController.
func (h *handler) registerItemInboxRoutes(r *gin.Engine) {
	authMiddleware := auth.RequireSession(h.service.DB)

	items := r.Group("/api/Items", authMiddleware)
	{
		items.POST("/UseBuffItem/:itemMasterId", h.useBuffItem)
		items.POST("/UseStaminaRecoveryItems", h.useStaminaRecoveryItems)
		items.POST("/ExchangeCharacterPiece", h.exchangeCharacterPiece)
	}

	possessions := r.Group("/api/Possessions", authMiddleware)
	{
		possessions.POST("/SetFavorite", h.setCostumeFavorite)
		possessions.POST("/AddFavoriteStamp/:mStampId", h.addFavoriteStamp)
		possessions.POST("/RemoveFavoriteStamp/:mStampId", h.removeFavoriteStamp)
		possessions.POST("/SortFavoriteStamps", h.sortFavoriteStamps)
	}

	inboxes := r.Group("/api/Inboxes", authMiddleware)
	{
		inboxes.POST("/CheckPackagesAsync", h.checkInboxPackages)
		inboxes.POST("/BulkReceive", h.bulkReceive)
		inboxes.POST("/:inboxId/Receive", h.receiveInbox)
	}
}

// operationIDFromContext extracts the first supported operation ID header.
func operationIDFromContext(c *gin.Context) string {
	for _, name := range []string{
		"X-Request-Id",
		"X-Correlation-Id",
		"X-Operation-Id",
		"X-Request-Sequence",
	} {
		if value := c.GetHeader(name); value != "" {
			return value
		}
	}
	return ""
}

// inboxReceiveFailure writes the original empty InboxReceiveResult failure.
func inboxReceiveFailure(c *gin.Context, statusCode int) {
	httpwire.WriteOKWithStatus(c, statusCode, &protocol.InboxReceiveResult{
		ReceivedThings:      []*protocol.ReceivedThing{},
		HasNotReceiveThings: true,
	})
}

/////////////////// Item Handlers ///////////////////

// useBuffItem handles buff item activation.
func (h *handler) useBuffItem(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	itemID, itemOK := httpwire.ParseRouteInt64(c, "itemMasterId")
	if !itemOK || itemID <= 0 ||
		!httpwire.MatchOptionalQueryInt64(c, "itemMasterId", itemID) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.UseBuffItem(
		c.Request.Context(),
		principal.AccountID,
		itemID,
	)
	writeBoolResult(c, res, err)
}

// useStaminaRecoveryItems handles stamina recovery item consumption.
func (h *handler) useStaminaRecoveryItems(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.UseStaminaRecoveryItemsPayload](c)
	if err != nil || payload == nil || payload.Items == nil {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.UseStaminaRecoveryItems(
		c.Request.Context(),
		principal.AccountID,
		payload.Items,
		operationIDFromContext(c),
	)
	writeBoolResult(c, res, err)
}

// exchangeCharacterPiece handles character piece exchange requests.
func (h *handler) exchangeCharacterPiece(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		httpwire.WriteOKWithStatus(
			c,
			http.StatusUnauthorized,
			(*protocol.ReceivedThing)(nil),
		)
		return
	}
	itemMasterIDs, err := httpwire.BindMsgPackBody[[]int64](c)
	if err != nil {
		httpwire.WriteOKWithStatus(
			c,
			http.StatusBadRequest,
			(*protocol.ReceivedThing)(nil),
		)
		return
	}
	res, err := h.service.ExchangeCharacterPiece(
		c.Request.Context(),
		principal.AccountID,
		itemMasterIDs,
		operationIDFromContext(c),
	)
	if err != nil {
		httpwire.WriteOKWithStatus(
			c,
			partyInboxStatus(err),
			(*protocol.ReceivedThing)(nil),
		)
		return
	}
	httpwire.WriteOKCompressed(
		c,
		res.Payload,
		res.Updates,
		res.Deletes,
		res.Effects,
		false,
		false,
	)
}

/////////////////// Possession Handlers ///////////////////

// setCostumeFavorite handles costume favorite updates.
func (h *handler) setCostumeFavorite(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.CostumeFavoritePayload](c)
	if err != nil || payload == nil ||
		payload.CostumeMasterId <= 0 || payload.CharacterBaseMasterId <= 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.SetCostumeFavorite(
		c.Request.Context(),
		principal.AccountID,
		payload.CostumeMasterId,
		payload.CharacterBaseMasterId,
		payload.SetFavorite,
	)
	writeBoolResult(c, res, err)
}

// addFavoriteStamp handles adding a favorite stamp.
func (h *handler) addFavoriteStamp(c *gin.Context) {
	h.handleFavoriteStamp(c, true)
}

// removeFavoriteStamp handles removing a favorite stamp.
func (h *handler) removeFavoriteStamp(c *gin.Context) {
	h.handleFavoriteStamp(c, false)
}

// handleFavoriteStamp validates and dispatches a favorite stamp mutation.
func (h *handler) handleFavoriteStamp(c *gin.Context, add bool) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	stampID, stampOK := httpwire.ParseRouteInt64(c, "mStampId")
	if !stampOK || stampID <= 0 ||
		!httpwire.MatchOptionalQueryInt64(c, "mStampId", stampID) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	var res *PartyInboxResult[*protocol.BooleanResult]
	var err error
	if add {
		res, err = h.service.AddFavoriteStamp(
			c.Request.Context(),
			principal.AccountID,
			stampID,
		)
	} else {
		res, err = h.service.RemoveFavoriteStamp(
			c.Request.Context(),
			principal.AccountID,
			stampID,
		)
	}
	writeBoolResult(c, res, err)
}

// sortFavoriteStamps handles favorite stamp reordering.
func (h *handler) sortFavoriteStamps(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.FavoriteStampOrderPayload](c)
	if err != nil || payload == nil || payload.StampMasterIds == nil {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.SortFavoriteStamps(
		c.Request.Context(),
		principal.AccountID,
		payload.StampMasterIds,
	)
	writeBoolResult(c, res, err)
}

/////////////////// Inbox Handlers ///////////////////

// checkInboxPackages handles inbox package validation.
func (h *handler) checkInboxPackages(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	res, err := h.service.CheckInboxPackages(
		c.Request.Context(),
		principal.AccountID,
	)
	if err != nil {
		httpwire.WriteBooleanFailure(c, partyInboxStatus(err))
		return
	}
	httpwire.WriteOKWithStatus(c, http.StatusOK, res.Payload)
}

// bulkReceive handles receiving multiple inbox messages.
func (h *handler) bulkReceive(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.BulkReceivePayload](c)
	if err != nil || payload == nil || payload.InboxIds == nil {
		inboxReceiveFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.ReceiveInboxes(
		c.Request.Context(),
		principal.AccountID,
		payload.InboxIds,
	)
	if err != nil {
		inboxReceiveFailure(c, partyInboxStatus(err))
		return
	}
	httpwire.WriteOKCompressed(
		c,
		res.Payload,
		res.Updates,
		res.Deletes,
		res.Effects,
		true,
		true,
	)
}

// receiveInbox handles receiving one inbox message.
func (h *handler) receiveInbox(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	inboxID, inboxOK := httpwire.ParseRouteInt64(c, "inboxId")
	if !inboxOK || inboxID <= 0 ||
		!httpwire.MatchOptionalQueryInt64(c, "inboxId", inboxID) {
		inboxReceiveFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.ReceiveInboxes(
		c.Request.Context(),
		principal.AccountID,
		[]int64{inboxID},
	)
	if err != nil {
		inboxReceiveFailure(c, partyInboxStatus(err))
		return
	}
	httpwire.WriteOKCompressed(
		c,
		res.Payload,
		res.Updates,
		res.Deletes,
		res.Effects,
		true,
		true,
	)
}
