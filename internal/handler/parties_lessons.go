package handler

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
	"github.com/vmihailenco/msgpack/v5"
)

func partyInboxStatus(err error) int {
	var rej *service.PartyInboxRejectedError
	if errors.As(err, &rej) && rej.StatusCode > 0 {
		return rej.StatusCode
	}
	switch {
	case errors.Is(err, service.ErrInventoryInvalid):
		return http.StatusBadRequest
	case errors.Is(err, service.ErrInventoryNotFound):
		return http.StatusNotFound
	case errors.Is(err, service.ErrInventoryConflict):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func writePIBoolResult(c *gin.Context, res *service.PartyInboxResult[*protocol.BooleanResult], err error) {
	if err != nil {
		writeBoolFailure(c, partyInboxStatus(err))
		return
	}
	if res == nil {
		writeBoolFailure(c, http.StatusInternalServerError)
		return
	}
	WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, res.CompressUpdates)
}

func writeLessonPlainFailure(c *gin.Context, statusCode int) {
	body, err := msgpack.Marshal(&protocol.BooleanResult{IsSuccess: false})
	if err != nil {
		c.Status(statusCode)
		return
	}
	c.Data(statusCode, apiwire.ContentType, body)
}

func writeLessonStatusProblem(c *gin.Context, statusCode int) {
	title := "Bad Request"
	rfcSection := "15.5.1"
	if statusCode == http.StatusInternalServerError {
		title = "Internal Server Error"
		rfcSection = "15.6.1"
	} else if statusCode == http.StatusNotFound {
		title = "Not Found"
		rfcSection = "15.5.5"
	}
	var traceID [16]byte
	var spanID [8]byte
	traceStr := "00-00000000000000000000000000000000-0000000000000000-00"
	if _, err1 := rand.Read(traceID[:]); err1 == nil {
		if _, err2 := rand.Read(spanID[:]); err2 == nil {
			traceStr = "00-" + fmtHex(traceID[:]) + "-" + fmtHex(spanID[:]) + "-00"
		}
	}
	body, err := json.Marshal(map[string]any{
		"type":    "https://tools.ietf.org/html/rfc9110#section-" + rfcSection,
		"title":   title,
		"status":  statusCode,
		"traceId": traceStr,
	})
	if err != nil {
		c.Status(statusCode)
		return
	}
	c.Data(statusCode, "application/problem+json; charset=utf-8", body)
}

func fmtHex(b []byte) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = hexDigits[v>>4]
		out[i*2+1] = hexDigits[v&0x0f]
	}
	return string(out)
}

// RegisterPartiesLessonsRoutes mounts PartiesController and LessonsController.
func RegisterPartiesLessonsRoutes(r *gin.Engine, svc *service.Container) {
	pi := service.NewPartyInboxService(svc)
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
			if !ok || !qok || routeID <= 0 || queryID <= 0 || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.ChangeNamePayload](c)
			if err != nil || payload == nil || strings.TrimSpace(payload.Name) == "" {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.ChangePartyName(c.Request.Context(), p.AccountID, queryID, payload.Name)
			writePIBoolResult(c, res, err)
		})

		parties.POST("/:uPartyId/EditParty", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID <= 0 || queryID <= 0 || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.EditPartyPayload](c)
			if err != nil || payload == nil || payload.PartySlots == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.EditParty(c.Request.Context(), p.AccountID, queryID, payload, false)
			writePIBoolResult(c, res, err)
		})

		parties.POST("/:uPartyId/EditPartyWithRecommended", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID <= 0 || queryID <= 0 || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.EditPartyPayload](c)
			if err != nil || payload == nil || len(payload.PartySlots) != 5 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.EditParty(c.Request.Context(), p.AccountID, queryID, payload, true)
			writePIBoolResult(c, res, err)
		})

		parties.POST("/:uPartyId/CopyTo/:destOrder", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			src, sok := parseRouteInt32AllowZero(c, "uPartyId")
			dst, dok := parseRouteInt32AllowZero(c, "destOrder")
			qSrc, qsok := parseRequiredQueryInt32(c, "srcOrder")
			qDst, qdok := parseRequiredQueryInt32(c, "destOrder")
			if !sok || !dok || !qsok || !qdok || src != qSrc || dst != qDst {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.CopyParty(c.Request.Context(), p.AccountID, src, dst)
			writePIBoolResult(c, res, err)
		})

		parties.POST("/:uPartyId/EditPosition", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID <= 0 || queryID <= 0 || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.EditPositionPayload](c)
			if err != nil || payload == nil || payload.Slots == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.EditPartyPosition(c.Request.Context(), p.AccountID, queryID, payload.Slots)
			writePIBoolResult(c, res, err)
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
			if !ok || !qok || !pok || !qpok || routeID <= 0 || routeID != queryID || routePos != queryPos {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.SetPartyLeader(c.Request.Context(), p.AccountID, queryID, queryPos)
			writePIBoolResult(c, res, err)
		})

		parties.POST("/:uPartyId/SetMultiParty", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "uPartyId")
			queryID, qok := parseRequiredQueryID(c, "uPartyId")
			if !ok || !qok || routeID <= 0 || queryID <= 0 || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.SetMultiParty(c.Request.Context(), p.AccountID, queryID)
			writePIBoolResult(c, res, err)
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
			res, err := pi.TripleCastEditSlotPosition(c.Request.Context(), p.AccountID, order, payload.Slots)
			writePIBoolResult(c, res, err)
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
			res, err := pi.TripleCastSetLeaderPosition(c.Request.Context(), p.AccountID, order, leaderPos)
			writePIBoolResult(c, res, err)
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
			res, err := pi.TripleCastEditBasic(c.Request.Context(), p.AccountID, order, protocol.TripleCastGroupOrder(groupOrder))
			writePIBoolResult(c, res, err)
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
			res, err := pi.TripleCastEditParty(c.Request.Context(), p.AccountID, order, payload)
			writePIBoolResult(c, res, err)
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
			res, err := pi.TripleCastChangeName(c.Request.Context(), p.AccountID, order, newName)
			writePIBoolResult(c, res, err)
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
				writeLessonStatusProblem(c, http.StatusBadRequest)
				return
			}
			res, err := pi.FinishLesson(c.Request.Context(), p.AccountID, payload)
			if err != nil {
				writeLessonStatusProblem(c, partyInboxStatus(err))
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
			if !ok || !qok || routeID <= 0 || queryID <= 0 || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.CreateLessonParty(c.Request.Context(), p.AccountID, queryID)
			writePIBoolResult(c, res, err)
		})

		lessons.POST("/:characterBaseMasterId/SetParty", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, ok := parseRouteID(c, "characterBaseMasterId")
			if !ok || baseID <= 0 || !matchOptionalQueryID(c, "characterBaseMasterId", baseID) {
				writeLessonPlainFailure(c, http.StatusBadRequest)
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.SetLessonPartyPayload](c)
			if err != nil || payload == nil {
				writeLessonPlainFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.SetLessonParty(c.Request.Context(), p.AccountID, baseID, payload)
			if err != nil {
				writeLessonPlainFailure(c, partyInboxStatus(err))
				return
			}
			if res == nil {
				writeLessonPlainFailure(c, http.StatusInternalServerError)
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, res.CompressUpdates)
		})

		lessons.POST("/:characterBaseMasterId/SetPartyLeader/:leaderPosition", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, ok := parseRouteID(c, "characterBaseMasterId")
			leaderPos, lok := parseRouteInt32(c, "leaderPosition")
			if !ok || !lok || baseID <= 0 || leaderPos <= 0 ||
				!matchOptionalQueryID(c, "characterBaseMasterId", baseID) ||
				!matchOptionalQueryInt32(c, "leaderPosition", leaderPos) {
				writeLessonPlainFailure(c, http.StatusBadRequest)
				return
			}
			res, err := pi.SetLessonPartyLeader(c.Request.Context(), p.AccountID, baseID, leaderPos)
			if err != nil {
				writeLessonPlainFailure(c, partyInboxStatus(err))
				return
			}
			if res == nil {
				writeLessonPlainFailure(c, http.StatusInternalServerError)
				return
			}
			WriteOKCompressed(c, res.Payload, res.Updates, res.Deletes, res.Effects, false, res.CompressUpdates)
		})
	}
}
