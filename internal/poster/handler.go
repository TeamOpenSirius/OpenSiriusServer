package poster

import (
	"errors"
	"net/http"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// Route Registration and Handler Type ///////////////////

// Handler exposes HTTP handlers for poster and accessory endpoints.
type Handler struct {
	svc *Service
}

// NewHandler constructs a poster Handler with a domain service using the supplied hooks.
func NewHandler(d *deps.Deps, hooks Hooks) *Handler {
	return &Handler{svc: New(d, hooks)}
}

// RegisterRoutes mounts /api/Posters/* and /api/Accessories/* routes on the Gin engine.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	h := NewHandler(d, hooks)
	authMW := auth.RequireSession(d.DB)

	posters := r.Group("/api/Posters", authMW)
	{
		posters.POST("/:uPosterId/Breakthrough/:phaseTo", h.BreakthroughPoster)
		posters.POST("/:uPosterId/UpdateReleasedPosterStory/:posterEpisodeType", h.UpdateReleasedPosterStory)
		posters.POST("/SetFavorite", h.SetPosterFavorite)
		posters.POST("/ChangePosterAlternativeImage", h.ChangePosterAlternativeImage)
		posters.POST("/:uPosterId/LevelUp/:levelTo", h.LevelUpPoster)
	}

	accessories := r.Group("/api/Accessories", authMW)
	{
		accessories.POST("/Sell", h.SellAccessories)
		accessories.POST("/:uAccessoryId/LevelUp/:levelTo", h.LevelUpAccessory)
		accessories.POST("/SetAccessoryAutoSell", h.SetAccessoryAutoSell)
		accessories.POST("/:uAccessoryId/SwitchLock", h.SwitchAccessoryLock)
		accessories.POST("/SetFavorite", h.SetAccessoryFavorite)
		accessories.POST("/IncreaseAcquirableAccessoryLimit", h.IncreaseAcquirableAccessoryLimit)
	}
}

/////////////////// Poster Progression Handlers ///////////////////

// BreakthroughPoster handles POST /api/Posters/:uPosterId/Breakthrough/:phaseTo.
func (h *Handler) BreakthroughPoster(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	posterID, pok := httpwire.ParseRouteInt64(c, "uPosterId")
	phaseTo, phok := httpwire.ParseRouteInt32(c, "phaseTo")
	if !pok || !phok ||
		!httpwire.MatchOptionalQueryInt64(c, "uPosterId", posterID) ||
		!httpwire.MatchOptionalQueryInt32(c, "phaseTo", phaseTo) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.BreakthroughPoster(c.Request.Context(), p.AccountID, posterID, phaseTo)
	h.writeBoolResult(c, res, err)
}

// UpdateReleasedPosterStory handles poster/accessory requests.:uPosterId/UpdateReleasedPosterStory/:posterEpisodeType.
func (h *Handler) UpdateReleasedPosterStory(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	posterID, pok := httpwire.ParseRouteInt64(c, "uPosterId")
	epType, eok := httpwire.ParseRouteInt32AllowZero(c, "posterEpisodeType")
	if eok && (epType < int32(protocol.PosterEpisodeTypes_Information) ||
		epType > int32(protocol.PosterEpisodeTypes_Denki)) {
		httpwire.WriteValidationProblem(
			c, "posterEpisodeType", c.Param("posterEpisodeType"), "invalid",
		)
		return
	}
	if !pok || !eok ||
		!httpwire.MatchOptionalQueryInt64(c, "uPosterId", posterID) ||
		!httpwire.MatchOptionalQueryInt32(c, "posterEpisodeType", epType) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.UpdateReleasedPosterStory(c.Request.Context(), p.AccountID, posterID, protocol.PosterEpisodeTypes(epType))
	h.writeBoolResult(c, res, err)
}

// SetPosterFavorite handles poster/accessory requests.SetFavorite.
func (h *Handler) SetPosterFavorite(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[*protocol.PosterFavoritePayload](c)
	if err != nil || payload == nil || payload.PosterId <= 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetPosterFavorite(c.Request.Context(), p.AccountID, payload.PosterId, payload.SetFavorite)
	h.writeBoolResult(c, res, err)
}

// ChangePosterAlternativeImage handles poster/accessory requests.ChangePosterAlternativeImage.
func (h *Handler) ChangePosterAlternativeImage(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[*protocol.ChangePosterAlternativeImagePayload](c)
	if err != nil || payload == nil || payload.PosterId <= 0 || payload.Pattern < 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.ChangePosterAlternativeImage(c.Request.Context(), p.AccountID, payload.PosterId, payload.Pattern)
	h.writeBoolResult(c, res, err)
}

// LevelUpPoster handles poster/accessory requests.:uPosterId/LevelUp/:levelTo.
func (h *Handler) LevelUpPoster(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	routeID, pok := httpwire.ParseRouteInt64(c, "uPosterId")
	queryID, qok := httpwire.ParseQueryInt64(c, "uPosterId")
	routeLvl, lok := httpwire.ParseRouteInt32(c, "levelTo")
	queryLvl, qlok := httpwire.ParseQueryInt32(c, "levelTo")
	if !pok || !qok || !lok || !qlok || routeID != queryID || routeLvl != queryLvl {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.LevelUpPoster(c.Request.Context(), p.AccountID, queryID, queryLvl)
	h.writeBoolResult(c, res, err)
}

/////////////////// Accessory Progression Handlers ///////////////////

// SellAccessories handles poster/accessory requests.Sell.
func (h *Handler) SellAccessories(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[*protocol.SellAccessoryPayload](c)
	if err != nil || payload == nil || payload.UAccessoryIds == nil {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SellAccessories(c.Request.Context(), p.AccountID, payload.UAccessoryIds)
	if err != nil && statusFromError(err) == http.StatusNotFound {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	h.writeBoolResult(c, res, err)
}

// LevelUpAccessory handles poster/accessory requests.:uAccessoryId/LevelUp/:levelTo.
func (h *Handler) LevelUpAccessory(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	accID, aok := httpwire.ParseRouteInt64(c, "uAccessoryId")
	levelTo, lok := httpwire.ParseRouteInt32(c, "levelTo")
	if !aok || !lok ||
		!httpwire.MatchOptionalQueryInt64(c, "uAccessoryId", accID) ||
		!httpwire.MatchOptionalQueryInt32(c, "levelTo", levelTo) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.LevelUpAccessory(c.Request.Context(), p.AccountID, accID, levelTo)
	h.writeBoolResult(c, res, err)
}

// SetAccessoryAutoSell handles poster/accessory requests.SetAccessoryAutoSell.
func (h *Handler) SetAccessoryAutoSell(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	flag, fok := httpwire.ParseQueryInt32(c, "rarityFlag")
	if !fok || flag < 0 || (flag&^knownRarityMask) != 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetAccessoryAutoSell(c.Request.Context(), p.AccountID, protocol.PossessionRarityFlag(flag))
	h.writeBoolResult(c, res, err)
}

// SwitchAccessoryLock handles poster/accessory requests.:uAccessoryId/SwitchLock.
func (h *Handler) SwitchAccessoryLock(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	accID, aok := httpwire.ParseRouteInt64(c, "uAccessoryId")
	if !aok || !httpwire.MatchOptionalQueryInt64(c, "accessoryId", accID) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SwitchAccessoryLock(c.Request.Context(), p.AccountID, accID)
	h.writeBoolResult(c, res, err)
}

// SetAccessoryFavorite handles poster/accessory requests.SetFavorite.
func (h *Handler) SetAccessoryFavorite(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[*protocol.AccessoryFavoritePayload](c)
	if err != nil || payload == nil || payload.AccessoryId <= 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetAccessoryFavorite(c.Request.Context(), p.AccountID, payload.AccessoryId, payload.SetFavorite)
	h.writeBoolResult(c, res, err)
}

// IncreaseAcquirableAccessoryLimit handles poster/accessory requests.IncreaseAcquirableAccessoryLimit.
func (h *Handler) IncreaseAcquirableAccessoryLimit(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	toPhase, tok := httpwire.ParseQueryInt32(c, "toPhase")
	if !tok || toPhase <= 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.IncreaseAcquirableAccessoryLimit(c.Request.Context(), p.AccountID, toPhase)
	h.writeBoolResult(c, res, err)
}

/////////////////// Response and Status Helpers ///////////////////

const knownRarityMask = int32(protocol.PossessionRarityFlag_R | protocol.PossessionRarityFlag_SR | protocol.PossessionRarityFlag_SSR)

func statusFromError(err error) int {
	var statusErr interface{ HTTPStatus() int }
	if errors.As(err, &statusErr) && statusErr.HTTPStatus() > 0 {
		return statusErr.HTTPStatus()
	}
	switch {
	case errors.Is(err, errInventoryInvalid):
		return http.StatusBadRequest
	case errors.Is(err, errInventoryNotFound):
		return http.StatusNotFound
	case errors.Is(err, errInventoryConflict):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func (h *Handler) writeBoolResult(c *gin.Context, res *Result[*protocol.BooleanResult], err error) {
	if err != nil {
		httpwire.WriteBooleanFailure(c, statusFromError(err))
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}
