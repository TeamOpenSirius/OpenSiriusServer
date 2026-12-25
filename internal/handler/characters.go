package handler

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterCharactersRoutes mounts CharactersController, CharacterBasesController, and CharacterMissionsController.
func RegisterCharactersRoutes(r *gin.Engine, svc *service.Container) {
	cp := service.NewCharacterPosterService(svc)
	authMW := auth.RequireSession(svc.DB)

	chars := r.Group("/api/Characters", authMW)
	{
		chars.POST("/:characterId/Awaken", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			charID, ok := parseRouteID(c, "characterId")
			if !ok || !matchOptionalQueryID(c, "characterId", charID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.AwakenCharacter(c.Request.Context(), p.AccountID, charID)
			writeInventoryBoolResult(c, res, err)
		})

		chars.POST("/:characterId/SwitchCharacterDisplayAwakeningStatusAsync", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			charID, ok := parseRouteID(c, "characterId")
			if !ok || !matchOptionalQueryID(c, "characterId", charID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SwitchDisplayAwakeningStatus(c.Request.Context(), p.AccountID, charID)
			writeInventoryBoolResult(c, res, err)
		})

		chars.POST("/BulkLevelUp", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payloads, err := apiwire.ReadRequest[[]*protocol.BulkLevelUpPayload](c)
			if err != nil || payloads == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.BulkLevelUpCharacters(c.Request.Context(), p.AccountID, payloads)
			writeInventoryBoolResult(c, res, err)
		})

		chars.POST("/:characterId/ReleaseSideStory", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "characterId")
			queryID, qok := parseRequiredQueryID(c, "characterMasterId")
			order, ook := parseRequiredQueryInt32(c, "order")
			if !ok || !qok || !ook || routeID != queryID ||
				(protocol.CharacterEpisodeOrder(order) != protocol.CharacterEpisodeOrder_First &&
					protocol.CharacterEpisodeOrder(order) != protocol.CharacterEpisodeOrder_Second) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.ReleaseSideStory(c.Request.Context(), p.AccountID, queryID, protocol.CharacterEpisodeOrder(order))
			writeInventoryBoolResult(c, res, err)
		})

		chars.POST("/:characterId/AddExperience", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "characterId")
			queryID, qok := parseRequiredQueryID(c, "characterId")
			if !ok || !qok || routeID != queryID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			payloads, err := apiwire.ReadRequest[[]*protocol.UseExperienceItemsPayload](c)
			if err != nil || len(payloads) == 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.AddCharacterExperience(c.Request.Context(), p.AccountID, queryID, payloads)
			writeInventoryBoolResult(c, res, err)
		})

		chars.POST("/:characterId/EnhanceSenseLevel/:levelTo", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "characterId")
			queryID, qok := parseRequiredQueryID(c, "characterId")
			routeLvl, lok := parseRouteInt32(c, "levelTo")
			queryLvl, qlok := parseRequiredQueryInt32(c, "levelTo")
			priority, pok := parseRequiredQueryInt32(c, "priority")
			if !ok || !qok || !lok || !qlok || !pok || routeID != queryID || routeLvl != queryLvl ||
				(protocol.SenseFirePriority(priority) != protocol.SenseFirePriority_Primary &&
					protocol.SenseFirePriority(priority) != protocol.SenseFirePriority_Secondary) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.EnhanceSenseLevel(c.Request.Context(), p.AccountID, queryID, queryLvl, protocol.SenseFirePriority(priority))
			writeInventoryBoolResult(c, res, err)
		})

		chars.POST("/:characterId/BloomTalent/:stageTo", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, ok := parseRouteID(c, "characterId")
			queryID, qok := parseRequiredQueryID(c, "characterId")
			routeStage, sok := parseRouteInt32(c, "stageTo")
			queryStage, qsok := parseRequiredQueryInt32(c, "stageTo")
			if !ok || !qok || !sok || !qsok || routeID != queryID || routeStage != queryStage {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.BloomTalent(c.Request.Context(), p.AccountID, queryID, queryStage)
			writeInventoryBoolResult(c, res, err)
		})

		chars.POST("/SetFavorite", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.CharacterFavoritePayload](c)
			if err != nil || payload == nil || payload.CharacterId <= 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SetCharacterFavorite(c.Request.Context(), p.AccountID, payload.CharacterId, payload.SetFavorite)
			writeInventoryBoolResult(c, res, err)
		})

		portalHandler := func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.ActorPortalCharacterPayload](c)
			if err != nil || payload == nil || payload.CharacterBaseId <= 0 || payload.CharacterId <= 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SetPortalCharacter(c.Request.Context(), p.AccountID, payload.CharacterBaseId, payload.CharacterId, payload.IsAwakening)
			writeInventoryBoolResult(c, res, err)
		}
		chars.POST("/SetPortalMCharacter", portalHandler)
		chars.POST("/Portal/SetCharacter", portalHandler)

		chars.POST("/:characterId/UpdateSelectionType", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			charID, ok := parseRouteID(c, "characterId")
			if !ok || !matchOptionalQueryID(c, "characterId", charID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			selType, sok := parseRequiredQueryInt32(c, "selectionType")
			if !sok {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.UpdateCharacterSelectionType(c.Request.Context(), p.AccountID, charID, protocol.CharacterSelectionTypes(selType))
			writeInventoryBoolResult(c, res, err)
		})

		chars.POST("/LinkCharacter", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, bok := parseRequiredQueryID(c, "mCharacterBaseId")
			linkedID, lok := parseRequiredQueryID(c, "linkedMCharacterBaseId")
			if !bok || !lok || baseID == linkedID {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.LinkCharacter(c.Request.Context(), p.AccountID, baseID, linkedID)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
		})

		chars.POST("/ReceiveLinkCharacterReward", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, bok := parseRequiredQueryID(c, "mCharacterBaseId")
			if !bok {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.ReceiveLinkCharacterReward(c.Request.Context(), p.AccountID, baseID)
			if err != nil {
				writeBoolFailure(c, inventoryStatus(err))
				return
			}
			WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
		})
	}

	bases := r.Group("/api/CharacterBases", authMW)
	{
		bases.POST("/:characterBaseMasterId/SetCostume/:costumeMasterId", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, bok := parseRouteID(c, "characterBaseMasterId")
			costumeID, cok := parseRouteID(c, "costumeMasterId")
			if !bok || !cok ||
				!matchOptionalQueryID(c, "characterBaseMasterId", baseID) ||
				!matchOptionalQueryID(c, "costumeMasterId", costumeID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SetCharacterBaseCostume(c.Request.Context(), p.AccountID, baseID, costumeID)
			writeInventoryBoolResult(c, res, err)
		})
	}

	missions := r.Group("/api/CharacterMissions", authMW)
	{
		missions.POST("/:mCharacterBaseId/receiveAllMission", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, bok := parseRouteID(c, "mCharacterBaseId")
			if !bok || !matchOptionalQueryID(c, "mCharacterBaseId", baseID) {
				WriteFault(c, http.StatusBadRequest, 400, "invalid request")
				return
			}
			res, err := cp.ReceiveCharacterMission(c.Request.Context(), p.AccountID, baseID, false)
			if err != nil {
				WriteFault(c, inventoryStatus(err), int32(inventoryStatus(err)), err.Error())
				return
			}
			WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
		})

		missions.POST("/:mCharacterBaseId/receiveKeyMission", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			baseID, bok := parseRouteID(c, "mCharacterBaseId")
			if !bok || !matchOptionalQueryID(c, "mCharacterBaseId", baseID) {
				WriteFault(c, http.StatusBadRequest, 400, "invalid request")
				return
			}
			res, err := cp.ReceiveCharacterMission(c.Request.Context(), p.AccountID, baseID, true)
			if err != nil {
				WriteFault(c, inventoryStatus(err), int32(inventoryStatus(err)), err.Error())
				return
			}
			WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
		})

		missions.POST("/BulkReceiveAllMission", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			res, err := cp.BulkReceiveCharacterMissions(c.Request.Context(), p.AccountID)
			if err != nil {
				WriteFault(c, inventoryStatus(err), int32(inventoryStatus(err)), err.Error())
				return
			}
			WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
		})

		initMissionsHandler := func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			res, err := cp.CheckInitializeMissions(c.Request.Context(), p.AccountID)
			writeInventoryBoolResult(c, res, err)
		}
		missions.POST("/checkInitializeMissions", initMissionsHandler)
		missions.GET("/checkInitializeMissions", initMissionsHandler)
	}
}

// Shared unexported helpers for inventory handler files in package handler.

func parseRouteID(c *gin.Context, name string) (int64, bool) {
	v, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func parseRouteInt32(c *gin.Context, name string) (int32, bool) {
	v, err := strconv.ParseInt(c.Param(name), 10, 32)
	if err != nil || v <= 0 {
		return 0, false
	}
	return int32(v), true
}

func parseRouteInt32AllowZero(c *gin.Context, name string) (int32, bool) {
	v, err := strconv.ParseInt(c.Param(name), 10, 32)
	if err != nil {
		return 0, false
	}
	return int32(v), true
}

func parseRequiredQueryID(c *gin.Context, name string) (int64, bool) {
	raw := c.Query(name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func matchOptionalQueryID(c *gin.Context, name string, expected int64) bool {
	raw := c.Query(name)
	if raw == "" {
		return true
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	return err == nil && v == expected
}

func parseRequiredQueryInt32(c *gin.Context, name string) (int32, bool) {
	raw := c.Query(name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return 0, false
	}
	return int32(v), true
}

func matchOptionalQueryInt32(c *gin.Context, name string, expected int32) bool {
	raw := c.Query(name)
	if raw == "" {
		return true
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	return err == nil && int32(v) == expected
}

func inventoryStatus(err error) int {
	var statusErr interface{ HTTPStatus() int }
	if errors.As(err, &statusErr) && statusErr.HTTPStatus() > 0 {
		return statusErr.HTTPStatus()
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

func writeBoolFailure(c *gin.Context, statusCode int) {
	_ = apiwire.Result{
		StatusCode: statusCode,
		Payload:    &protocol.BooleanResult{IsSuccess: false},
	}.Write(c)
}

func writeInventoryBoolResult(c *gin.Context, res *service.InventoryResult[*protocol.BooleanResult], err error) {
	if err != nil {
		writeBoolFailure(c, inventoryStatus(err))
		return
	}
	WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}
