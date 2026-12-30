package party

import (
	"net/http"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/xerr"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// Route Registration and Response Helpers ///////////////////

// RegisterRoutes mounts all party, lesson, item, possession, and inbox routes.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	h := &handler{service: New(d, hooks)}
	h.registerPartyLessonRoutes(r)
	h.registerItemInboxRoutes(r)
}

// handler owns the party HTTP endpoints.
type handler struct {
	service *Service
}

// partyInboxStatus extracts a domain HTTP status or defaults to 500.
func partyInboxStatus(err error) int {
	return xerr.StatusCodeOf(err, http.StatusInternalServerError)
}

// writeBoolResult writes a compressed BooleanResult envelope or failure.
func writeBoolResult(
	c *gin.Context,
	res *PartyInboxResult[*protocol.BooleanResult],
	err error,
) {
	if err != nil {
		httpwire.WriteBooleanFailure(c, partyInboxStatus(err))
		return
	}
	if res == nil {
		httpwire.WriteBooleanFailure(c, http.StatusInternalServerError)
		return
	}
	httpwire.WriteOKCompressed(
		c,
		res.Payload,
		res.Updates,
		res.Deletes,
		res.Effects,
		false,
		res.CompressUpdates,
	)
}

// registerPartyLessonRoutes mounts PartiesController and LessonsController.
func (h *handler) registerPartyLessonRoutes(r *gin.Engine) {
	authMiddleware := auth.RequireSession(h.service.DB)

	parties := r.Group("/api/Parties", authMiddleware)
	{
		parties.POST("/:uPartyId/ChangeName", h.changePartyName)
		parties.POST("/:uPartyId/EditParty", h.editParty)
		parties.POST("/:uPartyId/EditPartyWithRecommended", h.editPartyWithRecommended)
		parties.POST("/:uPartyId/CopyTo/:destOrder", h.copyParty)
		parties.POST("/:uPartyId/EditPosition", h.editPartyPosition)
		parties.POST("/:uPartyId/SetLeader/:leaderPosition", h.setPartyLeader)
		parties.POST("/:uPartyId/SetMultiParty", h.setMultiParty)
		parties.POST("/EditTripleCastPartySlotPosition", h.editTripleCastPartySlotPosition)
		parties.POST("/SetTripleCastPartyLeaderPosition", h.setTripleCastPartyLeaderPosition)
		parties.POST("/EditTripleCastBasic", h.editTripleCastBasic)
		parties.POST("/EditTripleCastParty", h.editTripleCastParty)
		parties.POST("/ChangeTripleCastPartyName", h.changeTripleCastPartyName)
	}

	lessons := r.Group("/api/Lessons", authMiddleware)
	{
		lessons.POST("/Finish", h.finishLesson)
		lessons.POST("/:characterBaseMasterId/CreateParty", h.createLessonParty)
		lessons.POST("/:characterBaseMasterId/SetParty", h.setLessonParty)
		lessons.POST("/:characterBaseMasterId/SetPartyLeader/:leaderPosition", h.setLessonPartyLeader)
	}
}

// validPartyRouteQuery validates a positive route ID and required query match.
func validPartyRouteQuery(c *gin.Context) (int64, bool) {
	routeID, routeOK := httpwire.ParseRouteInt64(c, "uPartyId")
	queryID, queryOK := httpwire.ParseQueryInt64(c, "uPartyId")
	if !routeOK || !queryOK || routeID <= 0 || queryID <= 0 || routeID != queryID {
		return 0, false
	}
	return queryID, true
}

/////////////////// Party Handlers ///////////////////

// changePartyName handles normal party rename requests.
func (h *handler) changePartyName(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	partyID, ok := validPartyRouteQuery(c)
	if !ok {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.ChangeNamePayload](c)
	if err != nil || payload == nil || strings.TrimSpace(payload.Name) == "" {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.ChangePartyName(
		c.Request.Context(),
		principal.AccountID,
		partyID,
		payload.Name,
	)
	writeBoolResult(c, res, err)
}

// editParty handles manual normal party edits.
func (h *handler) editParty(c *gin.Context) {
	h.handleEditParty(c, false)
}

// editPartyWithRecommended handles recommended normal party edits.
func (h *handler) editPartyWithRecommended(c *gin.Context) {
	h.handleEditParty(c, true)
}

// handleEditParty validates and dispatches a normal party edit.
func (h *handler) handleEditParty(c *gin.Context, recommended bool) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	partyID, ok := validPartyRouteQuery(c)
	if !ok {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.EditPartyPayload](c)
	if err != nil || payload == nil || payload.PartySlots == nil ||
		(recommended && len(payload.PartySlots) != 5) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.EditParty(
		c.Request.Context(),
		principal.AccountID,
		partyID,
		payload,
		recommended,
	)
	writeBoolResult(c, res, err)
}

// copyParty handles copying a normal party to another order.
func (h *handler) copyParty(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	source, sourceOK := httpwire.ParseRouteInt32AllowZero(c, "uPartyId")
	destination, destinationOK := httpwire.ParseRouteInt32AllowZero(c, "destOrder")
	querySource, querySourceOK := httpwire.ParseQueryInt32(c, "srcOrder")
	queryDestination, queryDestinationOK := httpwire.ParseQueryInt32(c, "destOrder")
	if !sourceOK || !destinationOK || !querySourceOK || !queryDestinationOK ||
		source != querySource || destination != queryDestination {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.CopyParty(
		c.Request.Context(),
		principal.AccountID,
		source,
		destination,
	)
	writeBoolResult(c, res, err)
}

// editPartyPosition handles normal party slot reordering.
func (h *handler) editPartyPosition(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	partyID, ok := validPartyRouteQuery(c)
	if !ok {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.EditPositionPayload](c)
	if err != nil || payload == nil || payload.Slots == nil {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.EditPartyPosition(
		c.Request.Context(),
		principal.AccountID,
		partyID,
		payload.Slots,
	)
	writeBoolResult(c, res, err)
}

// setPartyLeader handles normal party leader changes.
func (h *handler) setPartyLeader(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	partyID, queryOK := httpwire.ParseQueryInt64(c, "uPartyId")
	routeID, routeOK := httpwire.ParseRouteInt64(c, "uPartyId")
	routePosition, routePositionOK := httpwire.ParseRouteInt32AllowZero(c, "leaderPosition")
	queryPosition, queryPositionOK := httpwire.ParseQueryInt32(c, "leaderPosition")
	if !routeOK || !queryOK || !routePositionOK || !queryPositionOK ||
		routeID <= 0 || routeID != partyID || routePosition != queryPosition {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.SetPartyLeader(
		c.Request.Context(),
		principal.AccountID,
		partyID,
		queryPosition,
	)
	writeBoolResult(c, res, err)
}

// setMultiParty handles setting the selected normal party preference.
func (h *handler) setMultiParty(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	partyID, ok := validPartyRouteQuery(c)
	if !ok {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.SetMultiParty(
		c.Request.Context(),
		principal.AccountID,
		partyID,
	)
	writeBoolResult(c, res, err)
}

/////////////////// TripleCast Handlers ///////////////////

// editTripleCastPartySlotPosition handles TripleCast slot reordering.
func (h *handler) editTripleCastPartySlotPosition(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	order, orderOK := httpwire.ParseQueryInt32(c, "partyOrder")
	if !orderOK || order < 0 || order >= 12 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.EditPositionPayload](c)
	if err != nil || payload == nil || payload.Slots == nil {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.TripleCastEditSlotPosition(
		c.Request.Context(),
		principal.AccountID,
		order,
		payload.Slots,
	)
	writeBoolResult(c, res, err)
}

// setTripleCastPartyLeaderPosition handles TripleCast leader changes.
func (h *handler) setTripleCastPartyLeaderPosition(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	order, orderOK := httpwire.ParseQueryInt32(c, "partyOrder")
	leaderPosition, leaderOK := httpwire.ParseQueryInt32(c, "leaderPosition")
	if !orderOK || !leaderOK || order < 0 || order >= 12 ||
		leaderPosition < 1 || leaderPosition > 5 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.TripleCastSetLeaderPosition(
		c.Request.Context(),
		principal.AccountID,
		order,
		leaderPosition,
	)
	writeBoolResult(c, res, err)
}

// editTripleCastBasic handles TripleCast group assignment.
func (h *handler) editTripleCastBasic(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	order, orderOK := httpwire.ParseQueryInt32(c, "partyOrder")
	groupOrder, groupOK := httpwire.ParseQueryInt32(c, "tripleCastGroupOrder")
	if !orderOK || !groupOK || order < 0 || order >= 12 ||
		protocol.TripleCastGroupOrder(groupOrder) < protocol.TripleCastGroupOrder_First ||
		protocol.TripleCastGroupOrder(groupOrder) > protocol.TripleCastGroupOrder_Third {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.TripleCastEditBasic(
		c.Request.Context(),
		principal.AccountID,
		order,
		protocol.TripleCastGroupOrder(groupOrder),
	)
	writeBoolResult(c, res, err)
}

// editTripleCastParty handles full TripleCast party edits.
func (h *handler) editTripleCastParty(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	order, orderOK := httpwire.ParseQueryInt32(c, "partyOrder")
	if !orderOK || order < 0 || order >= 12 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.EditPartyPayload](c)
	if err != nil || payload == nil || len(payload.PartySlots) != 5 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.TripleCastEditParty(
		c.Request.Context(),
		principal.AccountID,
		order,
		payload,
	)
	writeBoolResult(c, res, err)
}

// changeTripleCastPartyName handles TripleCast rename requests.
func (h *handler) changeTripleCastPartyName(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	order, orderOK := httpwire.ParseQueryInt32(c, "partyOrder")
	name := c.Query("newName")
	if !orderOK || order < 0 || order >= 12 || strings.TrimSpace(name) == "" {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.TripleCastChangeName(
		c.Request.Context(),
		principal.AccountID,
		order,
		name,
	)
	writeBoolResult(c, res, err)
}

/////////////////// Lesson Handlers ///////////////////

// finishLesson handles lesson settlement.
func (h *handler) finishLesson(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.FinishLessonPayload](c)
	if err != nil || payload == nil {
		httpwire.WriteStatusProblem(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.FinishLesson(
		c.Request.Context(),
		principal.AccountID,
		payload,
	)
	if err != nil {
		httpwire.WriteStatusProblem(c, partyInboxStatus(err))
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

// createLessonParty handles lesson party creation.
func (h *handler) createLessonParty(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	routeID, routeOK := httpwire.ParseRouteInt64(c, "characterBaseMasterId")
	queryID, queryOK := httpwire.ParseQueryInt64(c, "characterBaseMasterId")
	if !routeOK || !queryOK || routeID <= 0 || queryID <= 0 || routeID != queryID {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.CreateLessonParty(
		c.Request.Context(),
		principal.AccountID,
		queryID,
	)
	writeBoolResult(c, res, err)
}

// setLessonParty handles lesson party slot updates.
func (h *handler) setLessonParty(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	baseID, baseOK := httpwire.ParseRouteInt64(c, "characterBaseMasterId")
	if !baseOK || baseID <= 0 ||
		!httpwire.MatchOptionalQueryInt64(c, "characterBaseMasterId", baseID) {
		httpwire.WritePlainBooleanFailure(c, http.StatusBadRequest)
		return
	}
	payload, err := httpwire.BindMsgPackBody[*protocol.SetLessonPartyPayload](c)
	if err != nil || payload == nil {
		httpwire.WritePlainBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.SetLessonParty(
		c.Request.Context(),
		principal.AccountID,
		baseID,
		payload,
	)
	if err != nil {
		httpwire.WritePlainBooleanFailure(c, partyInboxStatus(err))
		return
	}
	if res == nil {
		httpwire.WritePlainBooleanFailure(c, http.StatusInternalServerError)
		return
	}
	httpwire.WriteOKCompressed(
		c,
		res.Payload,
		res.Updates,
		res.Deletes,
		res.Effects,
		false,
		res.CompressUpdates,
	)
}

// setLessonPartyLeader handles lesson party leader updates.
func (h *handler) setLessonPartyLeader(c *gin.Context) {
	principal, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	baseID, baseOK := httpwire.ParseRouteInt64(c, "characterBaseMasterId")
	leaderPosition, leaderOK := httpwire.ParseRouteInt32(c, "leaderPosition")
	if !baseOK || !leaderOK || baseID <= 0 || leaderPosition <= 0 ||
		!httpwire.MatchOptionalQueryInt64(c, "characterBaseMasterId", baseID) ||
		!httpwire.MatchOptionalQueryInt32(c, "leaderPosition", leaderPosition) {
		httpwire.WritePlainBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.service.SetLessonPartyLeader(
		c.Request.Context(),
		principal.AccountID,
		baseID,
		leaderPosition,
	)
	if err != nil {
		httpwire.WritePlainBooleanFailure(c, partyInboxStatus(err))
		return
	}
	if res == nil {
		httpwire.WritePlainBooleanFailure(c, http.StatusInternalServerError)
		return
	}
	httpwire.WriteOKCompressed(
		c,
		res.Payload,
		res.Updates,
		res.Deletes,
		res.Effects,
		false,
		res.CompressUpdates,
	)
}
