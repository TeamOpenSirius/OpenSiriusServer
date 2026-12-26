package handler

import (
	"net/http"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterPostersAccessoriesRoutes mounts PostersController and AccessoriesController.
func RegisterPostersAccessoriesRoutes(r *gin.Engine, svc *service.Container) {
	cp := service.NewCharacterPosterService(svc)
	authMW := auth.RequireSession(svc.DB)

	posters := r.Group("/api/Posters", authMW)
	{
		posters.POST("/:uPosterId/Breakthrough/:phaseTo", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			posterID, pok := parseRouteID(c, "uPosterId")
			phaseTo, phok := parseRouteInt32(c, "phaseTo")
			if !pok || !phok ||
				!matchOptionalQueryID(c, "uPosterId", posterID) ||
				!matchOptionalQueryInt32(c, "phaseTo", phaseTo) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.BreakthroughPoster(c.Request.Context(), p.AccountID, posterID, phaseTo)
			writeInventoryBoolResult(c, res, err)
		})

		posters.POST("/:uPosterId/UpdateReleasedPosterStory/:posterEpisodeType", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			posterID, pok := parseRouteID(c, "uPosterId")
			epType, eok := parseRouteInt32AllowZero(c, "posterEpisodeType")
			if eok && (epType < int32(protocol.PosterEpisodeTypes_Information) ||
				epType > int32(protocol.PosterEpisodeTypes_Denki)) {
				writeGachaValidationProblem(
					c, "posterEpisodeType", c.Param("posterEpisodeType"), "invalid",
				)
				return
			}
			if !pok || !eok ||
				!matchOptionalQueryID(c, "uPosterId", posterID) ||
				!matchOptionalQueryInt32(c, "posterEpisodeType", epType) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.UpdateReleasedPosterStory(c.Request.Context(), p.AccountID, posterID, protocol.PosterEpisodeTypes(epType))
			writeInventoryBoolResult(c, res, err)
		})

		posters.POST("/SetFavorite", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.PosterFavoritePayload](c)
			if err != nil || payload == nil || payload.PosterId <= 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SetPosterFavorite(c.Request.Context(), p.AccountID, payload.PosterId, payload.SetFavorite)
			writeInventoryBoolResult(c, res, err)
		})

		posters.POST("/ChangePosterAlternativeImage", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.ChangePosterAlternativeImagePayload](c)
			if err != nil || payload == nil || payload.PosterId <= 0 || payload.Pattern < 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.ChangePosterAlternativeImage(c.Request.Context(), p.AccountID, payload.PosterId, payload.Pattern)
			writeInventoryBoolResult(c, res, err)
		})

		posters.POST("/:uPosterId/LevelUp/:levelTo", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			routeID, pok := parseRouteID(c, "uPosterId")
			queryID, qok := parseRequiredQueryID(c, "uPosterId")
			routeLvl, lok := parseRouteInt32(c, "levelTo")
			queryLvl, qlok := parseRequiredQueryInt32(c, "levelTo")
			if !pok || !qok || !lok || !qlok || routeID != queryID || routeLvl != queryLvl {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.LevelUpPoster(c.Request.Context(), p.AccountID, queryID, queryLvl)
			writeInventoryBoolResult(c, res, err)
		})
	}

	knownRarityMask := int32(protocol.PossessionRarityFlag_R | protocol.PossessionRarityFlag_SR | protocol.PossessionRarityFlag_SSR)
	acc := r.Group("/api/Accessories", authMW)
	{
		acc.POST("/Sell", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.SellAccessoryPayload](c)
			if err != nil || payload == nil || payload.UAccessoryIds == nil {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SellAccessories(c.Request.Context(), p.AccountID, payload.UAccessoryIds)
			if err != nil && inventoryStatus(err) == http.StatusNotFound {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			writeInventoryBoolResult(c, res, err)
		})

		acc.POST("/:uAccessoryId/LevelUp/:levelTo", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			accID, aok := parseRouteID(c, "uAccessoryId")
			levelTo, lok := parseRouteInt32(c, "levelTo")
			if !aok || !lok ||
				!matchOptionalQueryID(c, "uAccessoryId", accID) ||
				!matchOptionalQueryInt32(c, "levelTo", levelTo) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.LevelUpAccessory(c.Request.Context(), p.AccountID, accID, levelTo)
			writeInventoryBoolResult(c, res, err)
		})

		acc.POST("/SetAccessoryAutoSell", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			flag, fok := parseRequiredQueryInt32(c, "rarityFlag")
			if !fok || flag < 0 || (flag&^knownRarityMask) != 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SetAccessoryAutoSell(c.Request.Context(), p.AccountID, protocol.PossessionRarityFlag(flag))
			writeInventoryBoolResult(c, res, err)
		})

		acc.POST("/:uAccessoryId/SwitchLock", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			accID, aok := parseRouteID(c, "uAccessoryId")
			if !aok || !matchOptionalQueryID(c, "accessoryId", accID) {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SwitchAccessoryLock(c.Request.Context(), p.AccountID, accID)
			writeInventoryBoolResult(c, res, err)
		})

		acc.POST("/SetFavorite", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[*protocol.AccessoryFavoritePayload](c)
			if err != nil || payload == nil || payload.AccessoryId <= 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.SetAccessoryFavorite(c.Request.Context(), p.AccountID, payload.AccessoryId, payload.SetFavorite)
			writeInventoryBoolResult(c, res, err)
		})

		acc.POST("/IncreaseAcquirableAccessoryLimit", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			toPhase, tok := parseRequiredQueryInt32(c, "toPhase")
			if !tok || toPhase <= 0 {
				writeBoolFailure(c, http.StatusBadRequest)
				return
			}
			res, err := cp.IncreaseAcquirableAccessoryLimit(c.Request.Context(), p.AccountID, toPhase)
			writeInventoryBoolResult(c, res, err)
		})
	}
}
