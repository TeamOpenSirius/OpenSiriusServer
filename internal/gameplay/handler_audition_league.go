package gameplay

import (
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// Handler and Route Registration ///////////////////

// Handler exposes Auditions, Leagues, TripleCast, and MultiRooms HTTP endpoints.
type Handler struct {
	d  *deps.Deps
	gm *GameplayModesService
}

// NewHandler constructs a gameplay Handler backed by d and external hooks.
func NewHandler(d *deps.Deps, hooks Hooks) *Handler {
	return &Handler{
		d:  d,
		gm: NewGameplayModesService(d, hooks),
	}
}

// RegisterRoutes registers all Auditions, Leagues, TripleCast, and MultiRooms routes onto r.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	h := NewHandler(d, hooks)
	h.registerAuditionRoutes(r)
	h.registerLeagueRoutes(r)
	h.registerTripleCastRoutes(r)
	h.registerMultiRoomRoutes(r)
}

/////////////////// Audition Routes ///////////////////

func (h *Handler) registerAuditionRoutes(r *gin.Engine) {
	aud := r.Group("/api/Auditions/:auditionId", auth.RequireSession(h.d.DB))
	aud.GET("", h.getAuditionInformation)
	aud.GET("/HighScoreParty", h.getAuditionHighScoreParty)
	aud.POST("/CopyTo/:uPartyId", h.copyAuditionHighScoreParty)
}

// getAuditionInformation handles GET /api/Auditions/:auditionId.
func (h *Handler) getAuditionInformation(c *gin.Context) {
	if _, ok := httpwire.MustPrincipal(c); !ok {
		return
	}
	auditionID, ok := httpwire.MatchRouteAndOptionalQueryInt64(c, "auditionId", "auditionId")
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, emptyAuditionClearedInfo())
		return
	}
	result, err := h.gm.GetAuditionInformation(c.Request.Context(), auditionID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), emptyAuditionClearedInfo())
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// getAuditionHighScoreParty handles GET /api/Auditions/:auditionId/HighScoreParty.
func (h *Handler) getAuditionHighScoreParty(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	auditionID, ok := httpwire.MatchRouteAndOptionalQueryInt64(c, "auditionId", "auditionId")
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, emptyAuditionParty())
		return
	}
	result, err := h.gm.GetAuditionHighScoreParty(c.Request.Context(), p.AccountID, auditionID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), emptyAuditionParty())
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// copyAuditionHighScoreParty handles POST /api/Auditions/:auditionId/CopyTo/:uPartyId.
func (h *Handler) copyAuditionHighScoreParty(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	auditionID, ok := httpwire.MatchRouteAndOptionalQueryInt64(c, "auditionId", "auditionId")
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
		return
	}
	partyID, ok := httpwire.MatchRouteAndOptionalQueryInt64(c, "uPartyId", "uPartyId")
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
		return
	}
	result, err := h.gm.CopyAuditionHighScoreParty(
		c.Request.Context(), p.AccountID, auditionID, partyID,
	)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOKCompressed(c, result.Result, result.Updates, []any{}, []any{}, false, true)
}

/////////////////// League Routes ///////////////////

func (h *Handler) registerLeagueRoutes(r *gin.Engine) {
	lg := r.Group("/api/Leagues", auth.RequireSession(h.d.DB))
	lg.GET("", h.receiveLeagueRewards)
	lg.GET("/TopMenuInformation", h.getLeagueTopMenuInformation)
	lg.GET("/GetTopMenuInformation", h.getLeagueTopMenuInformation)
	lg.POST("/TopMenuInformation", h.getLeagueTopMenuInformation)
	lg.POST("/GlobalRanking/:leagueMasterId", h.getLeagueGlobalRanking)
	lg.POST("/GroupRanking/:leagueMasterId/:leagueGroupId", h.getLeagueGroupRanking)
}

// receiveLeagueRewards handles GET /api/Leagues.
func (h *Handler) receiveLeagueRewards(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, updates, err := h.gm.ReceiveLeagueRewards(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), emptyLeagueReceiveResults())
		return
	}
	httpwire.WriteOK(c, result, updates, []any{}, []any{})
}

// getLeagueTopMenuInformation handles GET|POST /api/Leagues/TopMenuInformation and GET /api/Leagues/GetTopMenuInformation.
func (h *Handler) getLeagueTopMenuInformation(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.gm.GetLeagueTopMenuInformation(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), nil)
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// getLeagueGlobalRanking handles POST /api/Leagues/GlobalRanking/:leagueMasterId.
func (h *Handler) getLeagueGlobalRanking(c *gin.Context) {
	if _, ok := httpwire.MustPrincipal(c); !ok {
		return
	}
	leagueMasterID, ok := httpwire.MatchRouteAndOptionalQueryInt64(c, "leagueMasterId", "leagueMasterId")
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.LeaguePartyAndRankingResult{})
		return
	}
	result, err := h.gm.GetLeagueGlobalRanking(c.Request.Context(), leagueMasterID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), []*protocol.LeaguePartyAndRankingResult{})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// getLeagueGroupRanking handles POST /api/Leagues/GroupRanking/:leagueMasterId/:leagueGroupId.
func (h *Handler) getLeagueGroupRanking(c *gin.Context) {
	if _, ok := httpwire.MustPrincipal(c); !ok {
		return
	}
	leagueMasterID, err1 := strconv.ParseInt(c.Param("leagueMasterId"), 10, 64)
	leagueGroupID, err2 := strconv.ParseInt(c.Param("leagueGroupId"), 10, 64)
	if err1 != nil || err2 != nil || leagueMasterID <= 0 || leagueGroupID <= 0 {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.LeaguePartyAndRankingResult{})
		return
	}
	result, err := h.gm.GetLeagueGroupRanking(
		c.Request.Context(), leagueMasterID, leagueGroupID,
	)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), []*protocol.LeaguePartyAndRankingResult{})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}
