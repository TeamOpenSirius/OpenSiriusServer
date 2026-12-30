package shop

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

type handler struct {
	service *Service
}

// RegisterRoutes registers all Shop and FlashSale HTTP endpoints.
func RegisterRoutes(r *gin.Engine, d *deps.Deps) {
	h := &handler{service: New(d)}
	reqAuth := auth.RequireSession(d.DB)

	shop := r.Group("/api/Shops", reqAuth)
	shop.POST("/ExchangeMusicScore/:mLiveId", h.exchangeMusicScore)
	shop.POST("/ExchangeShopThings", h.exchangeShopThings)
	shop.POST("/ExchangeShopThing/:mExchangeShopThingId/:quantity", h.exchangeShopThing)
	shop.POST(
		"/ExchangePermanentMarketThing/:permanentMarketThingMasterId",
		h.exchangePermanentMarketThing,
	)
	shop.POST("/ExchangeMarketThings", h.exchangeMarketThings)
	shop.POST("/ExchangeMarketThing/:routeFrameNumber", h.exchangeMarketThing)
	shop.POST("/RefreshMarketWithJewel", h.refreshMarketWithJewel)
	shop.POST("/GetOrRefreshMarket", h.getOrRefreshMarket)
	shop.POST("/ViewPage", h.viewPage)
	shop.POST("/UpdateLastViewedAt", h.updateLastViewedAt)
	shop.POST("/Purchase", h.purchase)
	shop.POST("/ExchangeMusic/:routeMusicMasterId", h.exchangeMusic)

	flashSale := r.Group("/api/FlashSale", reqAuth)
	flashSale.POST("/ReadFlashSaleStage", h.readFlashSaleStage)
}

/////////////////// Exchange Routes ///////////////////

func (h *handler) exchangeMusicScore(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("mLiveId"), 10, 64)
	if err != nil || id <= 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	if query := c.Query("mLiveId"); query != "" {
		queryID, queryErr := strconv.ParseInt(query, 10, 64)
		if queryErr != nil || queryID != id {
			httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
			return
		}
	}
	updates, status, err := h.service.ExchangeMusicScore(
		c.Request.Context(),
		principal.AccountID,
		id,
	)
	if err != nil {
		httpwire.WriteBooleanFailure(c, status)
		return
	}
	httpwire.WriteOK(
		c,
		&protocol.BooleanResult{IsSuccess: true},
		updates,
		[]any{},
		[]any{},
	)
}

func (h *handler) exchangeShopThings(c *gin.Context) {
	if _, err := httpwire.BindMsgPackBody[[]protocol.ExchangeShopThingPayload](c); err != nil {
		httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
		return
	}
	httpwire.WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
}

func (h *handler) exchangeShopThing(c *gin.Context) {
	thingID, idErr := strconv.ParseInt(c.Param("mExchangeShopThingId"), 10, 64)
	quantity, quantityErr := strconv.Atoi(c.Param("quantity"))
	if idErr != nil || quantityErr != nil || thingID <= 0 || quantity <= 0 {
		httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid parameters")
		return
	}
	httpwire.WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
}

func (h *handler) exchangePermanentMarketThing(c *gin.Context) {
	masterID, err := strconv.ParseInt(
		c.Param("permanentMarketThingMasterId"),
		10,
		64,
	)
	if err != nil || masterID <= 0 {
		writeResult(
			c,
			http.StatusBadRequest,
			[]*protocol.ReceivedThing{},
			[]any{},
			[]any{},
			[]any{},
		)
		return
	}
	if query := c.Query("permanentMarketThingMasterId"); query != "" {
		queryID, queryErr := strconv.ParseInt(query, 10, 64)
		if queryErr != nil || queryID <= 0 || queryID != masterID {
			writeResult(
				c,
				http.StatusBadRequest,
				[]*protocol.ReceivedThing{},
				[]any{},
				[]any{},
				[]any{},
			)
			return
		}
	}
	quantity, quantityErr := strconv.Atoi(c.Query("quantity"))
	if quantityErr != nil || quantity <= 0 {
		writeResult(
			c,
			http.StatusBadRequest,
			[]*protocol.ReceivedThing{},
			[]any{},
			[]any{},
			[]any{},
		)
		return
	}
	_ = quantity
	writeResult(
		c,
		http.StatusBadRequest,
		[]*protocol.ReceivedThing{},
		[]any{},
		[]any{},
		[]any{},
	)
}

func (h *handler) exchangeMarketThings(c *gin.Context) {
	if _, err := httpwire.BindMsgPackBody[[]int32](c); err != nil {
		httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
		return
	}
	httpwire.WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
}

func (h *handler) exchangeMarketThing(c *gin.Context) {
	frameNumber, err := strconv.Atoi(c.Param("routeFrameNumber"))
	if err != nil || frameNumber <= 0 {
		httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid frame number")
		return
	}
	httpwire.WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
}

func (h *handler) exchangeMusic(c *gin.Context) {
	routeID, routeErr := strconv.ParseInt(c.Param("routeMusicMasterId"), 10, 64)
	queryID, queryErr := strconv.ParseInt(c.Query("mMusicId"), 10, 64)
	if routeErr != nil || queryErr != nil ||
		routeID <= 0 || queryID <= 0 || routeID != queryID {
		httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid mMusicId")
		return
	}
	httpwire.WriteOK(c, &protocol.ReceivedThing{}, []any{}, []any{}, []any{})
}

/////////////////// Market And View Routes ///////////////////

func (h *handler) refreshMarketWithJewel(c *gin.Context) {
	httpwire.WriteOK(
		c,
		h.service.EmptyMarketResult(),
		[]any{},
		[]any{},
		[]any{},
	)
}

func (h *handler) getOrRefreshMarket(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	result, updates, err := h.service.GetOrRefreshMarket(
		c.Request.Context(),
		principal.AccountID,
	)
	if err != nil {
		writeResult(
			c,
			http.StatusInternalServerError,
			h.service.EmptyMarketResult(),
			[]any{},
			[]any{},
			[]any{},
		)
		return
	}
	httpwire.WriteOK(c, result, updates, []any{}, []any{})
}

func (h *handler) viewPage(c *gin.Context) {
	httpwire.WriteOK(
		c,
		h.service.EmptyShopView(),
		[]any{},
		[]any{},
		[]any{},
	)
}

func (h *handler) updateLastViewedAt(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.UpdateLastViewedAtPayload](c)
	if err != nil {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	updates, err := h.service.UpdateShopLastViewedAt(
		c.Request.Context(),
		principal.AccountID,
		payload,
	)
	if err != nil {
		statusCode := http.StatusInternalServerError
		var rejected *ShopRejectedError
		if errors.As(err, &rejected) {
			statusCode = http.StatusBadRequest
		}
		httpwire.WriteBooleanFailure(c, statusCode)
		return
	}
	httpwire.WriteOK(
		c,
		&protocol.BooleanResult{IsSuccess: true},
		updates,
		[]any{},
		[]any{},
	)
}

/////////////////// Purchase Route ///////////////////

func (h *handler) purchase(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.PurchaseItemPayload](c)
	if err != nil || payload.MJewelShopItemId <= 0 {
		writeResult(
			c,
			http.StatusBadRequest,
			[]*protocol.ReceivedThing{},
			[]any{},
			[]any{},
			[]any{},
		)
		return
	}
	received, updates, err := h.service.PurchaseShopItemWithUpdates(
		c.Request.Context(),
		principal.AccountID,
		payload.MJewelShopItemId,
	)
	if err != nil {
		status := http.StatusBadRequest
		var rejected *ShopRejectedError
		if errors.As(err, &rejected) {
			if rejected.Reason == "shop_item_not_found" {
				status = http.StatusNotFound
			}
		} else {
			status = http.StatusInternalServerError
		}
		writeResult(
			c,
			status,
			[]*protocol.ReceivedThing{},
			[]any{},
			[]any{},
			[]any{},
		)
		return
	}
	httpwire.WriteOK(c, received, updates, []any{}, []any{})
}

/////////////////// FlashSale Route ///////////////////

func (h *handler) readFlashSaleStage(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.FlashSaleReadStagePayload](c)
	if err != nil {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	if payload.ReadFlashSaleStageIds == nil {
		c.String(
			http.StatusInternalServerError,
			"System.ArgumentNullException: Value cannot be null. (Parameter 'source')\n"+
				"   at System.Linq.ThrowHelper.ThrowArgumentNullException(ExceptionArgument argument)\n"+
				"   at System.Linq.Enumerable.Where[TSource](IEnumerable`1 source, Func`2 predicate)\n"+
				"   at Sirius.Server.FlashSale.FlashSaleService.MarkStagesReadAsync(Int64 accountId, IReadOnlyList`1 flashSaleStageMasterIds, CancellationToken cancellationToken)\n",
		)
		return
	}
	updates, err := h.service.MarkFlashSaleStagesRead(
		c.Request.Context(),
		principal.AccountID,
		payload.ReadFlashSaleStageIds,
	)
	if err != nil {
		httpwire.WriteFault(c, http.StatusInternalServerError, 500, err.Error())
		return
	}
	httpwire.WriteOK(
		c,
		&protocol.BooleanResult{IsSuccess: true},
		updates,
		[]any{},
		[]any{},
	)
}

/////////////////// Response Helpers ///////////////////

func mustPrincipal(c *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.GetPrincipal(c)
	if !ok {
		c.AbortWithStatus(http.StatusUnauthorized)
		return auth.Principal{}, false
	}
	return principal, true
}

func writeResult(
	c *gin.Context,
	statusCode int,
	payload, updates, deletes, effects any,
) {
	httpwire.WriteOKCompressedWithStatus(
		c,
		statusCode,
		payload,
		updates,
		deletes,
		effects,
		false,
		false,
	)
}
