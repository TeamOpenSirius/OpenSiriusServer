package handler

import (
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterAuditionsLeaguesRoutes registers all routes from AuditionsController.cs (3)
// and LeaguesController.cs (6).
func RegisterAuditionsLeaguesRoutes(r *gin.Engine, svc *service.Container) {
	gm := service.NewGameplayModesService(svc)

	// AuditionsController: /api/Auditions/:auditionId
	aud := r.Group("/api/Auditions/:auditionId", auth.RequireSession(svc.DB))

	// GET /api/Auditions/:auditionId
	aud.GET("", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		auditionID, ok := parseRouteQueryID(c, "auditionId", "auditionId")
		if !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, service.EmptyAuditionClearedInfo())
			return
		}
		result, err := gm.GetAuditionInformation(c.Request.Context(), auditionID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), service.EmptyAuditionClearedInfo())
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})

	// GET /api/Auditions/:auditionId/HighScoreParty
	aud.GET("/HighScoreParty", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		auditionID, ok := parseRouteQueryID(c, "auditionId", "auditionId")
		if !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, service.EmptyAuditionParty())
			return
		}
		result, err := gm.GetAuditionHighScoreParty(c.Request.Context(), p.AccountID, auditionID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), service.EmptyAuditionParty())
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})

	// POST /api/Auditions/:auditionId/CopyTo/:uPartyId
	aud.POST("/CopyTo/:uPartyId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		auditionID, ok := parseRouteQueryID(c, "auditionId", "auditionId")
		if !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		partyID, ok := parseRouteQueryID(c, "uPartyId", "uPartyId")
		if !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		result, err := gm.CopyAuditionHighScoreParty(
			c.Request.Context(), p.AccountID, auditionID, partyID,
		)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOKCompressed(c, result.Result, result.Updates, []any{}, []any{}, false, true)
	})

	// LeaguesController: /api/Leagues
	lg := r.Group("/api/Leagues", auth.RequireSession(svc.DB))

	// GET /api/Leagues
	lg.GET("", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, updates, err := gm.ReceiveLeagueRewards(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), service.EmptyLeagueReceiveResults())
			return
		}
		WriteOK(c, result, updates, []any{}, []any{})
	})

	// GET|POST /api/Leagues/TopMenuInformation, GET /api/Leagues/GetTopMenuInformation
	topMenuHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := gm.GetLeagueTopMenuInformation(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), nil)
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	}
	lg.GET("/TopMenuInformation", topMenuHandler)
	lg.GET("/GetTopMenuInformation", topMenuHandler)
	lg.POST("/TopMenuInformation", topMenuHandler)

	// POST /api/Leagues/GlobalRanking/:leagueMasterId
	lg.POST("/GlobalRanking/:leagueMasterId", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		leagueMasterID, ok := parseRouteQueryID(c, "leagueMasterId", "leagueMasterId")
		if !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.LeaguePartyAndRankingResult{})
			return
		}
		result, err := gm.GetLeagueGlobalRanking(c.Request.Context(), leagueMasterID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), []*protocol.LeaguePartyAndRankingResult{})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})

	// POST /api/Leagues/GroupRanking/:leagueMasterId/:leagueGroupId
	lg.POST("/GroupRanking/:leagueMasterId/:leagueGroupId", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		leagueMasterID, err1 := strconv.ParseInt(c.Param("leagueMasterId"), 10, 64)
		leagueGroupID, err2 := strconv.ParseInt(c.Param("leagueGroupId"), 10, 64)
		if err1 != nil || err2 != nil || leagueMasterID <= 0 || leagueGroupID <= 0 {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.LeaguePartyAndRankingResult{})
			return
		}
		result, err := gm.GetLeagueGroupRanking(
			c.Request.Context(), leagueMasterID, leagueGroupID,
		)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), []*protocol.LeaguePartyAndRankingResult{})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
}
