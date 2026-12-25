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
	ls := service.NewLiveService(svc)

	// AuditionsController: /api/Auditions/:auditionId
	aud := r.Group("/api/Auditions/:auditionId", auth.RequireSession(svc.DB))

	// GET /api/Auditions/:auditionId
	aud.GET("", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		if _, ok := parseRouteQueryID(c, "auditionId", "auditionId"); !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, service.EmptyAuditionClearedInfo())
			return
		}
		WriteOK(c, service.EmptyAuditionClearedInfo(), []any{}, []any{}, []any{})
	})

	// GET /api/Auditions/:auditionId/HighScoreParty
	aud.GET("/HighScoreParty", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		if _, ok := parseRouteQueryID(c, "auditionId", "auditionId"); !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, service.EmptyAuditionParty())
			return
		}
		WriteOK(c, service.EmptyAuditionParty(), []any{}, []any{}, []any{})
	})

	// POST /api/Auditions/:auditionId/CopyTo/:uPartyId
	aud.POST("/CopyTo/:uPartyId", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		if _, ok := parseRouteQueryID(c, "auditionId", "auditionId"); !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		if _, ok := parseRouteQueryID(c, "uPartyId", "uPartyId"); !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOKCompressed(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{}, false, true)
	})

	// LeaguesController: /api/Leagues
	lg := r.Group("/api/Leagues", auth.RequireSession(svc.DB))

	// GET /api/Leagues
	lg.GET("", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		WriteOK(c, service.EmptyLeagueReceiveResults(), []any{}, []any{}, []any{})
	})

	// GET|POST /api/Leagues/TopMenuInformation, GET /api/Leagues/GetTopMenuInformation
	topMenuHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		WriteOK(c, ls.GetLeagueTopMenuInformation(c.Request.Context(), p.PublicUserID), []any{}, []any{}, []any{})
	}
	lg.GET("/TopMenuInformation", topMenuHandler)
	lg.GET("/GetTopMenuInformation", topMenuHandler)
	lg.POST("/TopMenuInformation", topMenuHandler)

	// POST /api/Leagues/GlobalRanking/:leagueMasterId
	lg.POST("/GlobalRanking/:leagueMasterId", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		if _, ok := parseRouteQueryID(c, "leagueMasterId", "leagueMasterId"); !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.LeaguePartyAndRankingResult{})
			return
		}
		WriteOK(c, []*protocol.LeaguePartyAndRankingResult{}, []any{}, []any{}, []any{})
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
		WriteOK(c, []*protocol.LeaguePartyAndRankingResult{}, []any{}, []any{}, []any{})
	})
}
