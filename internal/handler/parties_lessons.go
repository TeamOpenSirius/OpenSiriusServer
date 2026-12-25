package handler

import (
	"net/http"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterPartiesLessonsRoutes mounts PartiesController and LessonsController.
func RegisterPartiesLessonsRoutes(r *gin.Engine, svc *service.Container) {
	inv := service.NewInventoryService(svc)
	authMW := auth.RequireSession(svc.DB)

	parties := r.Group("/api/Parties", authMW)
	{
		parties.POST("/:uPartyId/ChangeName", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.ChangeNamePayload](c)
			if err != nil || payload == nil || strings.TrimSpace(payload.Name) == "" {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.ChangePartyName(c.Request.Context(), p.AccountID, queryID, payload.Name)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})

		parties.POST("/:uPartyId/EditParty", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.EditPartyPayload](c)
			if err != nil || payload == nil || payload.PartySlots == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.EditParty(c.Request.Context(), p.AccountID, queryID, payload)
			writeInventoryBoolResult(c, res, err)
		})

		parties.POST("/:uPartyId/EditPartyWithRecommended", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.EditPartyPayload](c)
			if err != nil || payload == nil || len(payload.PartySlots) != 5 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.EditParty(c.Request.Context(), p.AccountID, queryID, payload)
			writeInventoryBoolResult(c, res, err)
		})

		parties.POST("/:srcOrder/CopyTo/:destOrder", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			src, sok := parseRouteInt32AllowZero(c, "srcOrder")
			dst, dok := parseRouteInt32AllowZero(c, "destOrder")
			qSrc, qsok := parseRequiredQueryInt32(c, "srcOrder")
			qDst, qdok := parseRequiredQueryInt32(c, "destOrder")
			if !sok || !dok || !qsok || !qdok || src != qSrc || dst != qDst {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.CopyParty(c.Request.Context(), p.AccountID, src, dst)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})

		parties.POST("/:uPartyId/EditPosition", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.EditPositionPayload](c)
			if err != nil || payload == nil || payload.Slots == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.EditPartyPosition(c.Request.Context(), p.AccountID, queryID, payload.Slots)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})

		parties.POST("/:uPartyId/SetLeader/:leaderPosition", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			routePos, pok := parseRouteInt32AllowZero(c, "leaderPosition")
			queryPos, qpok := parseRequiredQueryInt32(c, "leaderPosition")
			if !ok || !qok || !pok || !qpok || routeID != queryID || routePos != queryPos {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SetPartyLeader(c.Request.Context(), p.AccountID, queryID, queryPos)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})

		parties.POST("/:uPartyId/SetMultiParty", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SetMultiParty(c.Request.Context(), p.AccountID, queryID)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})

		parties.POST("/EditTripleCastPartySlotPosition", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			order, ook := parseRequiredQueryInt32(c, "partyOrder")
			if !ook || order < 0 || order >= 12 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.EditPositionPayload](c)
			if err != nil || payload == nil || payload.Slots == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SaveTripleCastMeta(c.Request.Context(), p.AccountID, order, "positions", payload.Slots)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})

		parties.POST("/SetTripleCastPartyLeaderPosition", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			order, ook := parseRequiredQueryInt32(c, "partyOrder")
			leaderPos, lok := parseRequiredQueryInt32(c, "leaderPosition")
			if !ook || !lok || order < 0 || order >= 12 || leaderPos < 1 || leaderPos > 5 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SaveTripleCastMeta(c.Request.Context(), p.AccountID, order, "leader_position", leaderPos)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})

		parties.POST("/EditTripleCastBasic", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			order, ook := parseRequiredQueryInt32(c, "partyOrder")
			groupOrder, gok := parseRequiredQueryInt32(c, "tripleCastGroupOrder")
			if !ook || !gok || order < 0 || order >= 12 ||
				protocol.TripleCastGroupOrder(groupOrder) < protocol.TripleCastGroupOrder_First ||
				protocol.TripleCastGroupOrder(groupOrder) > protocol.TripleCastGroupOrder_Third {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SaveTripleCastMeta(c.Request.Context(), p.AccountID, order, "group_order", groupOrder)
			writeInventoryBoolResult(c, res, err)
		})

		parties.POST("/EditTripleCastParty", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			order, ook := parseRequiredQueryInt32(c, "partyOrder")
			if !ook || order < 0 || order >= 12 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.EditPartyPayload](c)
			if err != nil || payload == nil || len(payload.PartySlots) != 5 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SaveTripleCastMeta(c.Request.Context(), p.AccountID, order, "slots", payload.PartySlots)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})

		parties.POST("/ChangeTripleCastPartyName", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			order, ook := parseRequiredQueryInt32(c, "partyOrder")
			newName := c.Query("newName")
			if !ook || order < 0 || order >= 12 || strings.TrimSpace(newName) == "" {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SaveTripleCastMeta(c.Request.Context(), p.AccountID, order, "name", newName)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, true)
		})
	}

	lessons := r.Group("/api/Lessons", authMW)
	{
		lessons.POST("/Finish", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.FinishLessonPayload](c)
			if err != nil || payload == nil {
				WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
				return
			}
			res, err := inv.FinishLesson(c.Request.Context(), p.AccountID, payload)
			if err != nil {
				WriteFault(c, inventoryStatus(err), int32(inventoryStatus(err)), err.Error())
				return
			}
			WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
		})

		lessons.POST("/:characterBaseMasterId/CreateParty", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "characterBaseMasterId")
			queryID, qok := parseRequiredQueryID(c, "characterBaseMasterId")
			if !ok || !qok || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SaveLessonParty(c.Request.Context(), p.AccountID, queryID, "created", true)
			writeInventoryBoolResult(c, res, err)
		})

		lessons.POST("/:characterBaseMasterId/SetParty", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, ok := parseRouteID(c, "characterBaseMasterId")
			if !ok || !matchOptionalQueryID(c, "characterBaseMasterId", baseID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.SetLessonPartyPayload](c)
			if err != nil || payload == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SaveLessonParty(c.Request.Context(), p.AccountID, baseID, "slots", payload.Slots)
			writeInventoryBoolResult(c, res, err)
		})

		lessons.POST("/:characterBaseMasterId/SetPartyLeader/:leaderPosition", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, ok := parseRouteID(c, "characterBaseMasterId")
			leaderPos, lok := parseRouteInt32(c, "leaderPosition")
			if !ok || !lok ||
				!matchOptionalQueryID(c, "characterBaseMasterId", baseID) ||
				!matchOptionalQueryInt32(c, "leaderPosition", leaderPos) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := inv.SaveLessonParty(c.Request.Context(), p.AccountID, baseID, "leader_position", leaderPos)
			writeInventoryBoolResult(c, res, err)
		})
	}
}
