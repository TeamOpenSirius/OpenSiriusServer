package gacha

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

type handler struct {
	service *Service
}

// RegisterRoutes registers all Gacha and Roulette HTTP endpoints.
func RegisterRoutes(r *gin.Engine, d *deps.Deps) {
	h := &handler{service: New(d)}
	reqAuth := auth.RequireSession(d.DB)

	g := r.Group("/api/Gachas", reqAuth)
	g.GET("", h.availableGachas)
	g.GET("/CharacterLineup/:operationId", h.characterLineup)
	g.POST("/CharacterLineup/:operationId", h.characterLineup)
	g.GET("/PosterLineup/:operationId", h.posterLineup)
	g.POST("/PosterLineup/:operationId", h.posterLineup)
	g.GET("/GetGachaHistories", h.histories)
	g.POST("/GetGachaHistories", h.histories)
	g.GET("/:gachaMasterId/SelectedThings", h.selectedThings)
	g.POST("/:gachaMasterId/SelectedThings", h.selectedThings)
	g.POST("/:gachaMasterId/SetSelectedThings", h.setSelectedThings)
	g.POST("/Roll/:routeGachaDetailMasterId", h.rollGacha)
	g.POST("/ReRoll", h.rerollGacha)
	g.POST("/GetReRollGachaResults", h.rerollResults)
	g.POST("/DecideReRollGacha", h.decideReroll)

	roulette := r.Group("/api/Roulettes", reqAuth)
	roulette.POST("/Roll", h.rollRoulette)
}

/////////////////// Gacha Routes ///////////////////

func (h *handler) availableGachas(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	result := h.service.GetAvailableGachas(c.Request.Context(), principal.AccountID)
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, false)
}

func (h *handler) characterLineup(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Query("gachaMasterId"), 10, 64)
	result, err := h.service.GetGachaCharacterLineup(
		c.Request.Context(),
		principal.AccountID,
		id,
	)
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
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, false)
}

func (h *handler) posterLineup(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Query("gachaMasterId"), 10, 64)
	result, err := h.service.GetGachaPosterLineup(
		c.Request.Context(),
		principal.AccountID,
		id,
	)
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
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, false)
}

func (h *handler) histories(c *gin.Context) {
	principal, ok := mustPrincipal(c)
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
	cardTypeValue, parseErr := strconv.Atoi(rawCardType)
	if parseErr != nil {
		httpwire.WriteValidationProblem(c, "cardType", rawCardType, "not valid")
		return
	}
	cardType := protocol.GachaCardTypes(cardTypeValue)
	if cardType != protocol.GachaCardTypes_Character &&
		cardType != protocol.GachaCardTypes_Poster {
		httpwire.WriteValidationProblem(c, "cardType", rawCardType, "invalid")
		return
	}
	result, err := h.service.GetGachaHistories(
		c.Request.Context(),
		principal.AccountID,
		cardType,
	)
	if err != nil {
		statusCode := http.StatusInternalServerError
		var rejected *GachaRejectedError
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
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, false)
}

func (h *handler) selectedThings(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("gachaMasterId"), 10, 64)
	if err != nil || id <= 0 {
		writeEmptySelectedThings(c, http.StatusBadRequest)
		return
	}
	if query := c.Query("gachaMasterId"); query != "" {
		queryID, err := strconv.ParseInt(query, 10, 64)
		if err != nil || queryID != id {
			writeEmptySelectedThings(c, http.StatusBadRequest)
			return
		}
	}
	result, err := h.service.GetGachaSelectedThings(
		c.Request.Context(),
		principal.AccountID,
		id,
	)
	if err != nil {
		statusCode := http.StatusInternalServerError
		var rejected *GachaRejectedError
		if errors.As(err, &rejected) {
			statusCode = http.StatusBadRequest
		}
		writeEmptySelectedThings(c, statusCode)
		return
	}
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, false)
}

func (h *handler) setSelectedThings(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("gachaMasterId"), 10, 64)
	if err != nil || id <= 0 {
		writeEmptySelectedThings(c, http.StatusBadRequest)
		return
	}
	if query := c.Query("gachaMasterId"); query != "" {
		queryID, err := strconv.ParseInt(query, 10, 64)
		if err != nil || queryID != id {
			writeEmptySelectedThings(c, http.StatusBadRequest)
			return
		}
	}
	payload, err := httpwire.BindMsgPackBody[protocol.SetSelectedThingsPayload](c)
	if err != nil || payload.GachaThingIds == nil {
		writeEmptySelectedThings(c, http.StatusBadRequest)
		return
	}
	result, err := h.service.SetGachaSelectedThings(
		c.Request.Context(),
		principal.AccountID,
		id,
		payload.GachaThingIds,
	)
	if err != nil {
		statusCode := http.StatusInternalServerError
		var rejected *GachaRejectedError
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
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, true)
}

func (h *handler) rollGacha(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	routeID, err := strconv.ParseInt(c.Param("routeGachaDetailMasterId"), 10, 64)
	queryID, queryErr := strconv.ParseInt(c.Query("gachaDetailMasterId"), 10, 64)
	if err != nil || queryErr != nil ||
		routeID <= 0 || queryID <= 0 || routeID != queryID {
		writeGachaRollFailure(c, http.StatusBadRequest)
		return
	}
	result, err := h.service.RollGacha(
		c.Request.Context(),
		principal.AccountID,
		routeID,
	)
	writeGachaRollResponse(c, result, err)
}

func (h *handler) rerollGacha(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Query("gachaDetailMasterId"), 10, 64)
	if err != nil || id <= 0 {
		writeGachaRollFailure(c, http.StatusBadRequest)
		return
	}
	result, err := h.service.RollGacha(c.Request.Context(), principal.AccountID, id)
	writeGachaRollResponse(c, result, err)
}

func writeGachaRollResponse(
	c *gin.Context,
	result *protocol.GachaRollResult,
	err error,
) {
	if err != nil {
		var rejected *GachaRejectedError
		if errors.As(err, &rejected) &&
			(rejected.Reason == "insufficient_jewel" ||
				rejected.Reason == "insufficient_paid_jewel") {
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
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, true)
}

func (h *handler) rerollResults(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Query("gachaDetailMasterId"), 10, 64)
	if err != nil || id <= 0 {
		writeGachaRollFailure(c, http.StatusBadRequest)
		return
	}
	result, err := h.service.GetReRollGachaResults(
		c.Request.Context(),
		principal.AccountID,
		id,
	)
	if err != nil {
		writeGachaRollFailure(c, gachaReadFailureStatus(err))
		return
	}
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, false)
}

func (h *handler) decideReroll(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Query("gachaDetailMasterId"), 10, 64)
	if err != nil || id <= 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	result, err := h.service.DecideReRollGacha(
		c.Request.Context(),
		principal.AccountID,
		id,
	)
	if err != nil {
		httpwire.WriteBooleanFailure(c, gachaReadFailureStatus(err))
		return
	}
	httpwire.WriteOK(
		c,
		&protocol.BooleanResult{IsSuccess: result},
		[]any{},
		[]any{},
		[]any{},
	)
}

/////////////////// Roulette Routes ///////////////////

func (h *handler) rollRoulette(c *gin.Context) {
	principal, ok := mustPrincipal(c)
	if !ok {
		return
	}
	masterID, err := strconv.ParseInt(c.Query("mRouletteId"), 10, 64)
	count, countErr := strconv.Atoi(c.Query("rollCount"))
	if err != nil || countErr != nil || masterID <= 0 || count <= 0 {
		writeRouletteFailure(c, http.StatusBadRequest)
		return
	}
	result, err := h.service.RollRoulette(
		c.Request.Context(),
		principal.AccountID,
		masterID,
		int32(count),
	)
	if err != nil {
		statusCode := http.StatusInternalServerError
		var rejected *DomainStateError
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
	httpwire.WriteOKCompressed(c, result, []any{}, []any{}, []any{}, true, true)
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

func gachaReadFailureStatus(err error) int {
	var rejected *GachaRejectedError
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
	httpwire.WriteOKCompressedWithStatus(
		c,
		statusCode,
		payload,
		updates,
		deletes,
		effects,
		compressPayload,
		compressUpdates,
	)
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
