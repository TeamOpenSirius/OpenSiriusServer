package character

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

// Handler exposes HTTP handlers for character, character-base, and character-mission endpoints.
type Handler struct {
	svc *Service
}

// NewHandler constructs a character Handler with a domain service using the supplied hooks.
func NewHandler(d *deps.Deps, hooks Hooks) *Handler {
	return &Handler{svc: New(d, hooks)}
}

// RegisterRoutes mounts character, character-base, and character-mission routes on the Gin engine.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	h := NewHandler(d, hooks)
	authMW := auth.RequireSession(d.DB)

	chars := r.Group("/api/Characters", authMW)
	{
		chars.POST("/:characterId/Awaken", h.Awaken)
		chars.POST("/:characterId/SwitchCharacterDisplayAwakeningStatusAsync", h.SwitchDisplayAwakeningStatus)
		chars.POST("/BulkLevelUp", h.BulkLevelUp)
		chars.POST("/:characterId/ReleaseSideStory", h.ReleaseSideStory)
		chars.POST("/:characterId/AddExperience", h.AddExperience)
		chars.POST("/:characterId/EnhanceSenseLevel/:levelTo", h.EnhanceSenseLevel)
		chars.POST("/:characterId/BloomTalent/:stageTo", h.BloomTalent)
		chars.POST("/SetFavorite", h.SetFavorite)
		chars.POST("/SetPortalMCharacter", h.SetPortalCharacter)
		chars.POST("/Portal/SetCharacter", h.SetPortalCharacter)
		chars.POST("/:characterId/UpdateSelectionType", h.UpdateSelectionType)
		chars.POST("/LinkCharacter", h.LinkCharacter)
		chars.POST("/ReceiveLinkCharacterReward", h.ReceiveLinkCharacterReward)
	}

	bases := r.Group("/api/CharacterBases", authMW)
	{
		bases.POST("/:characterBaseMasterId/SetCostume/:costumeMasterId", h.SetCharacterBaseCostume)
	}

	missions := r.Group("/api/CharacterMissions", authMW)
	{
		missions.POST("/:mCharacterBaseId/receiveAllMission", h.ReceiveAllMission)
		missions.POST("/:mCharacterBaseId/receiveKeyMission", h.ReceiveKeyMission)
		missions.POST("/BulkReceiveAllMission", h.BulkReceiveAllMission)
		missions.POST("/checkInitializeMissions", h.CheckInitializeMissions)
		missions.GET("/checkInitializeMissions", h.CheckInitializeMissions)
	}
}

/////////////////// Character Progression Handlers ///////////////////

// Awaken handles POST /api/Characters/:characterId/Awaken.
func (h *Handler) Awaken(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	charID, ok := httpwire.ParseRouteInt64(c, "characterId")
	if !ok || !httpwire.MatchOptionalQueryInt64(c, "characterId", charID) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.AwakenCharacter(c.Request.Context(), p.AccountID, charID)
	h.writeBoolResult(c, res, err)
}

// SwitchDisplayAwakeningStatus handles awakening display status toggles.
func (h *Handler) SwitchDisplayAwakeningStatus(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	charID, ok := httpwire.ParseRouteInt64(c, "characterId")
	if !ok || !httpwire.MatchOptionalQueryInt64(c, "characterId", charID) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SwitchDisplayAwakeningStatus(c.Request.Context(), p.AccountID, charID)
	h.writeBoolResult(c, res, err)
}

// BulkLevelUp handles POST /api/Characters/BulkLevelUp.
func (h *Handler) BulkLevelUp(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payloads, err := apiwire.ReadRequest[[]*protocol.BulkLevelUpPayload](c)
	if err != nil || payloads == nil {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.BulkLevelUpCharacters(c.Request.Context(), p.AccountID, payloads)
	h.writeBoolResult(c, res, err)
}

// ReleaseSideStory handles side-story release requests.
func (h *Handler) ReleaseSideStory(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	routeID, ok := httpwire.ParseRouteInt64(c, "characterId")
	queryID, qok := httpwire.ParseQueryInt64(c, "characterMasterId")
	order, ook := httpwire.ParseQueryInt32(c, "order")
	if !ok || !qok || !ook || routeID != queryID ||
		(protocol.CharacterEpisodeOrder(order) != protocol.CharacterEpisodeOrder_First &&
			protocol.CharacterEpisodeOrder(order) != protocol.CharacterEpisodeOrder_Second) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.ReleaseSideStory(c.Request.Context(), p.AccountID, queryID, protocol.CharacterEpisodeOrder(order))
	h.writeBoolResult(c, res, err)
}

// AddExperience handles single-character experience item consumption.
func (h *Handler) AddExperience(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	routeID, ok := httpwire.ParseRouteInt64(c, "characterId")
	queryID, qok := httpwire.ParseQueryInt64(c, "characterId")
	if !ok || !qok || routeID != queryID {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	payloads, err := apiwire.ReadRequest[[]*protocol.UseExperienceItemsPayload](c)
	if err != nil || len(payloads) == 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.AddCharacterExperience(c.Request.Context(), p.AccountID, queryID, payloads)
	h.writeBoolResult(c, res, err)
}

// EnhanceSenseLevel handles sense level enhancement requests.
func (h *Handler) EnhanceSenseLevel(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	routeID, ok := httpwire.ParseRouteInt64(c, "characterId")
	queryID, qok := httpwire.ParseQueryInt64(c, "characterId")
	routeLvl, lok := httpwire.ParseRouteInt32(c, "levelTo")
	queryLvl, qlok := httpwire.ParseQueryInt32(c, "levelTo")
	priority, pok := httpwire.ParseQueryInt32(c, "priority")
	if !ok || !qok || !lok || !qlok || !pok || routeID != queryID || routeLvl != queryLvl ||
		(protocol.SenseFirePriority(priority) != protocol.SenseFirePriority_Primary &&
			protocol.SenseFirePriority(priority) != protocol.SenseFirePriority_Secondary) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.EnhanceSenseLevel(c.Request.Context(), p.AccountID, queryID, queryLvl, protocol.SenseFirePriority(priority))
	h.writeBoolResult(c, res, err)
}

// BloomTalent handles talent bloom stage advancement.
func (h *Handler) BloomTalent(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	routeID, ok := httpwire.ParseRouteInt64(c, "characterId")
	queryID, qok := httpwire.ParseQueryInt64(c, "characterId")
	routeStage, sok := httpwire.ParseRouteInt32(c, "stageTo")
	queryStage, qsok := httpwire.ParseQueryInt32(c, "stageTo")
	if !ok || !qok || !sok || !qsok || routeID != queryID || routeStage != queryStage {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.BloomTalent(c.Request.Context(), p.AccountID, queryID, queryStage)
	h.writeBoolResult(c, res, err)
}

// SetFavorite handles character favorite toggles.
func (h *Handler) SetFavorite(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[*protocol.CharacterFavoritePayload](c)
	if err != nil || payload == nil || payload.CharacterId <= 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetCharacterFavorite(c.Request.Context(), p.AccountID, payload.CharacterId, payload.SetFavorite)
	h.writeBoolResult(c, res, err)
}

/////////////////// Character Portal, Selection, and Link Handlers ///////////////////

// SetPortalCharacter handles portal character selection on both supported routes.
func (h *Handler) SetPortalCharacter(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[*protocol.ActorPortalCharacterPayload](c)
	if err != nil || payload == nil || payload.CharacterBaseId <= 0 || payload.CharacterId <= 0 {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetPortalCharacter(c.Request.Context(), p.AccountID, payload.CharacterBaseId, payload.CharacterId, payload.IsAwakening)
	h.writeBoolResult(c, res, err)
}

// UpdateSelectionType handles character selection type updates.
func (h *Handler) UpdateSelectionType(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	charID, ok := httpwire.ParseRouteInt64(c, "characterId")
	if !ok || !httpwire.MatchOptionalQueryInt64(c, "characterId", charID) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	selType, sok := httpwire.ParseQueryInt32(c, "selectionType")
	if !sok {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.UpdateCharacterSelectionType(c.Request.Context(), p.AccountID, charID, protocol.CharacterSelectionTypes(selType))
	h.writeBoolResult(c, res, err)
}

// LinkCharacter handles linking a secondary character base.
func (h *Handler) LinkCharacter(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	baseID, bok := httpwire.ParseQueryInt64(c, "mCharacterBaseId")
	linkedID, lok := httpwire.ParseQueryInt64(c, "linkedMCharacterBaseId")
	if !bok || !lok || baseID == linkedID {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.LinkCharacter(c.Request.Context(), p.AccountID, baseID, linkedID)
	if err != nil {
		httpwire.WriteBooleanFailure(c, statusFromError(err))
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

// ReceiveLinkCharacterReward handles claiming character link rewards.
func (h *Handler) ReceiveLinkCharacterReward(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	baseID, bok := httpwire.ParseQueryInt64(c, "mCharacterBaseId")
	if !bok {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.ReceiveLinkCharacterReward(c.Request.Context(), p.AccountID, baseID)
	if err != nil {
		httpwire.WriteBooleanFailure(c, statusFromError(err))
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

/////////////////// Character Base and Mission Handlers ///////////////////

// SetCharacterBaseCostume handles costume changes on a character base.
func (h *Handler) SetCharacterBaseCostume(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	baseID, bok := httpwire.ParseRouteInt64(c, "characterBaseMasterId")
	costumeID, cok := httpwire.ParseRouteInt64(c, "costumeMasterId")
	if !bok || !cok ||
		!httpwire.MatchOptionalQueryInt64(c, "characterBaseMasterId", baseID) ||
		!httpwire.MatchOptionalQueryInt64(c, "costumeMasterId", costumeID) {
		httpwire.WriteBooleanFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetCharacterBaseCostume(c.Request.Context(), p.AccountID, baseID, costumeID)
	h.writeBoolResult(c, res, err)
}

// ReceiveAllMission handles receiving all non-key missions for a character base.
func (h *Handler) ReceiveAllMission(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	baseID, bok := httpwire.ParseRouteInt64(c, "mCharacterBaseId")
	if !bok || !httpwire.MatchOptionalQueryInt64(c, "mCharacterBaseId", baseID) {
		httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid request")
		return
	}
	res, err := h.svc.ReceiveCharacterMission(c.Request.Context(), p.AccountID, baseID, false)
	if err != nil {
		httpwire.WriteFault(c, statusFromError(err), int32(statusFromError(err)), err.Error())
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

// ReceiveKeyMission handles receiving key missions for a character base.
func (h *Handler) ReceiveKeyMission(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	baseID, bok := httpwire.ParseRouteInt64(c, "mCharacterBaseId")
	if !bok || !httpwire.MatchOptionalQueryInt64(c, "mCharacterBaseId", baseID) {
		httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid request")
		return
	}
	res, err := h.svc.ReceiveCharacterMission(c.Request.Context(), p.AccountID, baseID, true)
	if err != nil {
		httpwire.WriteFault(c, statusFromError(err), int32(statusFromError(err)), err.Error())
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

// BulkReceiveAllMission handles bulk character mission reward receipt.
func (h *Handler) BulkReceiveAllMission(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	res, err := h.svc.BulkReceiveCharacterMissions(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteFault(c, statusFromError(err), int32(statusFromError(err)), err.Error())
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

// CheckInitializeMissions handles GET and POST mission initialization checks.
func (h *Handler) CheckInitializeMissions(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	res, err := h.svc.CheckInitializeMissions(c.Request.Context(), p.AccountID)
	h.writeBoolResult(c, res, err)
}

/////////////////// Response and Status Helpers ///////////////////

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
