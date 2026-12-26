package handler

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterGachaShopRoutes registers Gachas, Shops, FlashSale, and Roulettes endpoints.
func RegisterGachaShopRoutes(r *gin.Engine, svc *service.Container) {
	reqAuth := auth.RequireSession(svc.DB)

	// ---- GachasController (api/Gachas) ----
	g := r.Group("/api/Gachas", reqAuth)
	g.GET("", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res := svc.GetAvailableGachas(c.Request.Context(), p.AccountID)
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	})

	charLineup := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, _ := strconv.ParseInt(c.Query("gachaMasterId"), 10, 64)
		res, err := svc.GetGachaCharacterLineup(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeGachaShopResult(
				c,
				gachaReadFailureStatus(err),
				emptyCharacterLineupResult(),
				[]any{},
				[]any{},
				[]any{},
				true,
				false,
			)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	}
	g.GET("/CharacterLineup/:operationId", charLineup)
	g.POST("/CharacterLineup/:operationId", charLineup)

	posterLineup := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, _ := strconv.ParseInt(c.Query("gachaMasterId"), 10, 64)
		res, err := svc.GetGachaPosterLineup(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeGachaShopResult(
				c,
				gachaReadFailureStatus(err),
				emptyPosterLineupResult(),
				[]any{},
				[]any{},
				[]any{},
				true,
				false,
			)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	}
	g.GET("/PosterLineup/:operationId", posterLineup)
	g.POST("/PosterLineup/:operationId", posterLineup)

	histories := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		rawCardType, hasCardType := c.GetQuery("cardType")
		if !hasCardType || rawCardType == "" {
			writeGachaShopResult(
				c,
				http.StatusBadRequest,
				[]*protocol.GachaHistoryResult{},
				[]any{},
				[]any{},
				[]any{},
				true,
				false,
			)
			return
		}
		ctVal, parseErr := strconv.Atoi(rawCardType)
		if parseErr != nil {
			writeGachaValidationProblem(c, "cardType", rawCardType, "not valid")
			return
		}
		cardType := protocol.GachaCardTypes(ctVal)
		if cardType != protocol.GachaCardTypes_Character && cardType != protocol.GachaCardTypes_Poster {
			writeGachaValidationProblem(c, "cardType", rawCardType, "invalid")
			return
		}
		res, err := svc.GetGachaHistories(c.Request.Context(), p.AccountID, cardType)
		if err != nil {
			statusCode := http.StatusInternalServerError
			var rejected *service.GachaRejectedError
			if errors.As(err, &rejected) {
				statusCode = http.StatusBadRequest
			}
			writeGachaShopResult(
				c,
				statusCode,
				[]*protocol.GachaHistoryResult{},
				[]any{},
				[]any{},
				[]any{},
				true,
				false,
			)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	}
	g.GET("/GetGachaHistories", histories)
	g.POST("/GetGachaHistories", histories)

	getSelected := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("gachaMasterId"), 10, 64)
		if err != nil || id <= 0 {
			writeEmptySelectedThings(c, http.StatusBadRequest)
			return
		}
		if q := c.Query("gachaMasterId"); q != "" {
			if qid, err := strconv.ParseInt(q, 10, 64); err != nil || qid != id {
				writeEmptySelectedThings(c, http.StatusBadRequest)
				return
			}
		}
		res, err := svc.GetGachaSelectedThings(c.Request.Context(), p.AccountID, id)
		if err != nil {
			statusCode := http.StatusInternalServerError
			var rejected *service.GachaRejectedError
			if errors.As(err, &rejected) {
				statusCode = http.StatusBadRequest
			}
			writeEmptySelectedThings(c, statusCode)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	}
	g.GET("/:gachaMasterId/SelectedThings", getSelected)
	g.POST("/:gachaMasterId/SelectedThings", getSelected)

	g.POST("/:gachaMasterId/SetSelectedThings", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("gachaMasterId"), 10, 64)
		if err != nil || id <= 0 {
			writeEmptySelectedThings(c, http.StatusBadRequest)
			return
		}
		if q := c.Query("gachaMasterId"); q != "" {
			if qid, err := strconv.ParseInt(q, 10, 64); err != nil || qid != id {
				writeEmptySelectedThings(c, http.StatusBadRequest)
				return
			}
		}
		payload, err := apiwire.ReadRequest[protocol.SetSelectedThingsPayload](c)
		if err != nil || payload.GachaThingIds == nil {
			writeEmptySelectedThings(c, http.StatusBadRequest)
			return
		}
		res, err := svc.SetGachaSelectedThings(c.Request.Context(), p.AccountID, id, payload.GachaThingIds)
		if err != nil {
			statusCode := http.StatusInternalServerError
			var rejected *service.GachaRejectedError
			if errors.As(err, &rejected) {
				switch rejected.Reason {
				case "gacha_master_not_found",
					"pickup_selection_config_not_found",
					"pickup_selection_config_invalid":
					statusCode = http.StatusInternalServerError
				default:
					statusCode = http.StatusBadRequest
				}
			}
			writeEmptySelectedThings(c, statusCode)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, true)
	})

	g.POST("/Roll/:routeGachaDetailMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		rid, err := strconv.ParseInt(c.Param("routeGachaDetailMasterId"), 10, 64)
		qid, qerr := strconv.ParseInt(c.Query("gachaDetailMasterId"), 10, 64)
		if err != nil || qerr != nil || rid <= 0 || qid <= 0 || rid != qid {
			writeGachaRollFailure(c, http.StatusBadRequest)
			return
		}
		res, err := svc.RollGacha(c.Request.Context(), p.AccountID, rid)
		if err != nil {
			var rejected *service.GachaRejectedError
			if errors.As(err, &rejected) &&
				(rejected.Reason == "insufficient_jewel" || rejected.Reason == "insufficient_paid_jewel") {
				_ = apiwire.Result{
					StatusCode: http.StatusOK,
					Faults: []*protocol.Fault{{
						ErrorCode:  "NotEnoughThing",
						Message:    "",
						StackTrace: "",
					}},
					Payload:         emptyGachaRollResult(),
					Updates:         []any{},
					Deletes:         []any{},
					Effects:         []any{},
					CompressPayload: true,
				}.Write(c)
				return
			}
			writeGachaRollFailure(c, gachaReadFailureStatus(err))
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, true)
	})

	g.POST("/ReRoll", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Query("gachaDetailMasterId"), 10, 64)
		if err != nil || id <= 0 {
			writeGachaRollFailure(c, http.StatusBadRequest)
			return
		}
		res, err := svc.RollGacha(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeGachaRollFailure(c, gachaReadFailureStatus(err))
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, true)
	})

	g.POST("/GetReRollGachaResults", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Query("gachaDetailMasterId"), 10, 64)
		if err != nil || id <= 0 {
			writeGachaRollFailure(c, http.StatusBadRequest)
			return
		}
		res, err := svc.GetReRollGachaResults(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeGachaRollFailure(c, gachaReadFailureStatus(err))
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	})

	g.POST("/DecideReRollGacha", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Query("gachaDetailMasterId"), 10, 64)
		if err != nil || id <= 0 {
			writeBooleanFailure(c, http.StatusBadRequest)
			return
		}
		okRes, err := svc.DecideReRollGacha(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeBooleanFailure(c, gachaReadFailureStatus(err))
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: okRes}, []any{}, []any{}, []any{})
	})

	// ---- ShopsController (api/Shops) ----
	s := r.Group("/api/Shops", reqAuth)
	s.POST("/ExchangeMusicScore/:mLiveId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("mLiveId"), 10, 64)
		if err != nil || id <= 0 {
			writeBooleanFailure(c, http.StatusBadRequest)
			return
		}
		if q := c.Query("mLiveId"); q != "" {
			qid, qerr := strconv.ParseInt(q, 10, 64)
			if qerr != nil || qid != id {
				writeBooleanFailure(c, http.StatusBadRequest)
				return
			}
		}
		updates, status, err := svc.ExchangeMusicScore(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeBooleanFailure(c, status)
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, updates, []any{}, []any{})
	})

	s.POST("/ExchangeShopThings", func(c *gin.Context) {
		if _, err := apiwire.ReadRequest[[]protocol.ExchangeShopThingPayload](c); err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})

	s.POST("/ExchangeShopThing/:mExchangeShopThingId/:quantity", func(c *gin.Context) {
		tid, err1 := strconv.ParseInt(c.Param("mExchangeShopThingId"), 10, 64)
		qty, err2 := strconv.Atoi(c.Param("quantity"))
		if err1 != nil || err2 != nil || tid <= 0 || qty <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid parameters")
			return
		}
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})

	s.POST("/ExchangePermanentMarketThing/:permanentMarketThingMasterId", func(c *gin.Context) {
		mid, err := strconv.ParseInt(c.Param("permanentMarketThingMasterId"), 10, 64)
		if err != nil || mid <= 0 {
			writeGachaShopResult(c, http.StatusBadRequest, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{}, false, false)
			return
		}
		if q := c.Query("permanentMarketThingMasterId"); q != "" {
			qid, qerr := strconv.ParseInt(q, 10, 64)
			if qerr != nil || qid <= 0 || qid != mid {
				writeGachaShopResult(c, http.StatusBadRequest, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{}, false, false)
				return
			}
		}
		qty, qerr := strconv.Atoi(c.Query("quantity"))
		if qerr != nil || qty <= 0 {
			writeGachaShopResult(c, http.StatusBadRequest, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{}, false, false)
			return
		}
		_ = qty
		writeGachaShopResult(c, http.StatusBadRequest, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{}, false, false)
	})

	s.POST("/ExchangeMarketThings", func(c *gin.Context) {
		if _, err := apiwire.ReadRequest[[]int32](c); err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})

	s.POST("/ExchangeMarketThing/:routeFrameNumber", func(c *gin.Context) {
		fn, err := strconv.Atoi(c.Param("routeFrameNumber"))
		if err != nil || fn <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid frame number")
			return
		}
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})

	s.POST("/RefreshMarketWithJewel", func(c *gin.Context) {
		WriteOK(c, svc.EmptyMarketResult(), []any{}, []any{}, []any{})
	})

	s.POST("/GetOrRefreshMarket", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, updates, err := svc.GetOrRefreshMarket(c.Request.Context(), p.AccountID)
		if err != nil {
			writeGachaShopResult(
				c,
				http.StatusInternalServerError,
				svc.EmptyMarketResult(),
				[]any{},
				[]any{},
				[]any{},
				false,
				false,
			)
			return
		}
		WriteOK(c, res, updates, []any{}, []any{})
	})

	s.POST("/ViewPage", func(c *gin.Context) {
		WriteOK(c, svc.EmptyShopView(), []any{}, []any{}, []any{})
	})

	s.POST("/UpdateLastViewedAt", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.UpdateLastViewedAtPayload](c)
		if err != nil {
			writeBooleanFailure(c, http.StatusBadRequest)
			return
		}
		updates, err := svc.UpdateShopLastViewedAt(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			statusCode := http.StatusInternalServerError
			var rejected *service.ShopRejectedError
			if errors.As(err, &rejected) {
				statusCode = http.StatusBadRequest
			}
			writeBooleanFailure(c, statusCode)
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, updates, []any{}, []any{})
	})

	s.POST("/Purchase", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.PurchaseItemPayload](c)
		if err != nil || payload.MJewelShopItemId <= 0 {
			writeGachaShopResult(c, http.StatusBadRequest, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{}, false, false)
			return
		}
		received, updates, err := svc.PurchaseShopItemWithUpdates(c.Request.Context(), p.AccountID, payload.MJewelShopItemId)
		if err != nil {
			status := http.StatusBadRequest
			var rejected *service.ShopRejectedError
			if errors.As(err, &rejected) {
				if rejected.Reason == "shop_item_not_found" {
					status = http.StatusNotFound
				}
			} else {
				status = http.StatusInternalServerError
			}
			writeGachaShopResult(c, status, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{}, false, false)
			return
		}
		WriteOK(c, received, updates, []any{}, []any{})
	})

	s.POST("/ExchangeMusic/:routeMusicMasterId", func(c *gin.Context) {
		rid, err := strconv.ParseInt(c.Param("routeMusicMasterId"), 10, 64)
		qid, qerr := strconv.ParseInt(c.Query("mMusicId"), 10, 64)
		if err != nil || qerr != nil || rid <= 0 || qid <= 0 || rid != qid {
			WriteFault(c, http.StatusBadRequest, 400, "invalid mMusicId")
			return
		}
		WriteOK(c, &protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})

	// ---- FlashSaleController (api/FlashSale) ----
	fs := r.Group("/api/FlashSale", reqAuth)
	fs.POST("/ReadFlashSaleStage", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.FlashSaleReadStagePayload](c)
		if err != nil {
			writeBooleanFailure(c, http.StatusBadRequest)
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
		updates, err := svc.MarkFlashSaleStagesRead(c.Request.Context(), p.AccountID, payload.ReadFlashSaleStageIds)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, updates, []any{}, []any{})
	})

	// ---- RoulettesController (api/Roulettes) ----
	ro := r.Group("/api/Roulettes", reqAuth)
	ro.POST("/Roll", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		mid, err := strconv.ParseInt(c.Query("mRouletteId"), 10, 64)
		cnt, cerr := strconv.Atoi(c.Query("rollCount"))
		if err != nil || cerr != nil || mid <= 0 || cnt <= 0 {
			writeRouletteFailure(c, http.StatusBadRequest)
			return
		}
		res, err := svc.RollRoulette(c.Request.Context(), p.AccountID, mid, int32(cnt))
		if err != nil {
			statusCode := http.StatusInternalServerError
			var rejected *service.DomainStateError
			if errors.As(err, &rejected) {
				switch rejected.Reason {
				case "roulette_master_not_found":
					statusCode = http.StatusNotFound
				case "insufficient_ticket":
					statusCode = http.StatusConflict
				case "roulette_prizes_missing", "roulette_ticket_cost_missing":
					statusCode = http.StatusUnprocessableEntity
				default:
					statusCode = http.StatusBadRequest
				}
			}
			writeRouletteFailure(c, statusCode)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, true)
	})
}

func gachaReadFailureStatus(err error) int {
	var rejected *service.GachaRejectedError
	if errors.As(err, &rejected) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func emptyGachaRollResult() *protocol.GachaRollResult {
	return &protocol.GachaRollResult{
		MGachaMasterId:            0,
		ReceivedThings:            []*protocol.GachaThingResult{},
		ReceivedBonusThings:       []*protocol.ReceivedThing{},
		ReceivedDetailBonusThings: []*protocol.ReceivedThing{},
		ReceivedRollBonusThings:   []*protocol.ReceivedThing{},
	}
}

func emptyCharacterLineupResult() *protocol.CharacterLineupResult {
	return &protocol.CharacterLineupResult{
		NormalProbabilities: []*protocol.CharacterRarityProbability{},
		FixedProbabilities:  []*protocol.CharacterRarityProbability{},
		NormalLineupItems:   []*protocol.GachaLineupItemProbability{},
		FixedLineupItems:    []*protocol.GachaLineupItemProbability{},
	}
}

func emptyPosterLineupResult() *protocol.PosterLineupResult {
	return &protocol.PosterLineupResult{
		NormalProbabilities: []*protocol.PosterRarityProbability{},
		FixedProbabilities:  []*protocol.PosterRarityProbability{},
		NormalLineupItems:   []*protocol.GachaLineupItemProbability{},
		FixedLineupItems:    []*protocol.GachaLineupItemProbability{},
	}
}

func writeGachaRollFailure(c *gin.Context, statusCode int) {
	writeGachaShopResult(
		c,
		statusCode,
		emptyGachaRollResult(),
		[]any{},
		[]any{},
		[]any{},
		true,
		false,
	)
}

func writeRouletteFailure(c *gin.Context, statusCode int) {
	writeGachaShopResult(
		c,
		statusCode,
		&protocol.RouletteRollResult{RollResults: []*protocol.RollResult{}},
		[]any{},
		[]any{},
		[]any{},
		false,
		false,
	)
}

func writeGachaShopResult(
	c *gin.Context,
	statusCode int,
	payload, updates, deletes, effects any,
	compressPayload, compressUpdates bool,
) {
	_ = apiwire.Result{
		StatusCode:      statusCode,
		Payload:         payload,
		Updates:         updates,
		Deletes:         deletes,
		Effects:         effects,
		CompressPayload: compressPayload,
		CompressUpdates: compressUpdates,
	}.Write(c)
}

func writeEmptySelectedThings(c *gin.Context, statusCode int) {
	writeGachaShopResult(
		c,
		statusCode,
		&protocol.GachaSelectedThingsResult{SelectedGachaThingIds: []int64{}},
		[]any{},
		[]any{},
		[]any{},
		true,
		false,
	)
}

func writeBooleanFailure(c *gin.Context, statusCode int) {
	writeGachaShopResult(
		c,
		statusCode,
		&protocol.BooleanResult{IsSuccess: false},
		[]any{},
		[]any{},
		[]any{},
		false,
		false,
	)
}

type gachaValidationProblem struct {
	Type    string              `json:"type"`
	Title   string              `json:"title"`
	Status  int                 `json:"status"`
	Errors  map[string][]string `json:"errors"`
	TraceID string              `json:"traceId"`
}

func writeGachaValidationProblem(c *gin.Context, field, attemptedValue, reason string) {
	traceID := newW3CTraceID()
	body, err := json.Marshal(gachaValidationProblem{
		Type:   "https://tools.ietf.org/html/rfc9110#section-15.5.1",
		Title:  "One or more validation errors occurred.",
		Status: http.StatusBadRequest,
		Errors: map[string][]string{
			field: {fmt.Sprintf("The value '%s' is %s.", attemptedValue, reason)},
		},
		TraceID: traceID,
	})
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	c.Data(http.StatusBadRequest, "application/problem+json; charset=utf-8", body)
}

func newW3CTraceID() string {
	var traceID [16]byte
	var spanID [8]byte
	if _, err := rand.Read(traceID[:]); err != nil {
		return "00-00000000000000000000000000000000-0000000000000000-00"
	}
	if _, err := rand.Read(spanID[:]); err != nil {
		return "00-00000000000000000000000000000000-0000000000000000-00"
	}
	return fmt.Sprintf("00-%x-%x-00", traceID[:], spanID[:])
}
