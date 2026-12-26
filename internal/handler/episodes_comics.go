package handler

import (
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/gin-gonic/gin"
)

// RegisterEpisodesComicsRoutes registers Episodes and Comics endpoints.
func RegisterEpisodesComicsRoutes(r *gin.Engine, svc *service.Container) {
	reqAuth := auth.RequireSession(svc.DB)
	ems := service.NewEventsMissionsService(svc)

	writeApiPayload := func(c *gin.Context, status int, payload any) {
		_ = apiwire.Result{
			StatusCode: status,
			Faults:     []any{},
			Payload:    payload,
			Updates:    []any{},
			Deletes:    []any{},
			Effects:    []any{},
		}.Write(c)
	}

	validEpisodeIDs := func(c *gin.Context) (int64, bool) {
		rid, err := strconv.ParseInt(c.Param("routeEpisodeMasterId"), 10, 64)
		qid, qerr := strconv.ParseInt(c.Query("episodeMasterId"), 10, 64)
		if err != nil || qerr != nil || rid <= 0 || qid <= 0 || rid != qid {
			return 0, false
		}
		return rid, true
	}

	// ---- EpisodesController (api/Episodes/{routeEpisodeMasterId}) ----
	ep := r.Group("/api/Episodes/:routeEpisodeMasterId", reqAuth)
	getDetails := func(c *gin.Context) {
		id, valid := validEpisodeIDs(c)
		if !valid {
			writeApiPayload(c, http.StatusBadRequest, nil)
			return
		}
		res, err := ems.GetEpisodeDetails(c.Request.Context(), id)
		if err != nil {
			writeApiPayload(c, service.EventMissionStatusCode(err), nil)
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	}
	ep.GET("/GetDetails", getDetails)
	ep.POST("/GetDetails", getDetails)

	ep.POST("/Read", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := validEpisodeIDs(c)
		if !valid {
			writeApiPayload(c, http.StatusBadRequest, []any{})
			return
		}
		res, err := ems.ReadEpisode(c.Request.Context(), p.AccountID, id, false)
		if err != nil {
			writeApiPayload(c, service.EventMissionStatusCode(err), []any{})
			return
		}
		WriteOK(c, res.Payload, res.Updates, []any{}, res.Effects)
	})

	ep.POST("/ReadAll", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := validEpisodeIDs(c)
		if !valid {
			writeApiPayload(c, http.StatusBadRequest, []any{})
			return
		}
		res, err := ems.ReadEpisode(c.Request.Context(), p.AccountID, id, true)
		if err != nil {
			writeApiPayload(c, service.EventMissionStatusCode(err), []any{})
			return
		}
		WriteOK(c, res.Payload, res.Updates, []any{}, res.Effects)
	})

	// ---- ComicsController (api/Comics) ----
	cm := r.Group("/api/Comics", reqAuth)
	cm.POST("/Read/:episodeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("episodeId"), 10, 64)
		if err != nil || id <= 0 {
			writeApiPayload(c, http.StatusBadRequest, []any{})
			return
		}
		if q, ok := c.GetQuery("mComicEpisodeId"); ok {
			qid, qerr := strconv.ParseInt(q, 10, 64)
			if qerr != nil || qid <= 0 || qid != id {
				writeApiPayload(c, http.StatusBadRequest, []any{})
				return
			}
		}
		res, err := ems.ReadComic(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeApiPayload(c, service.EventMissionStatusCode(err), []any{})
			return
		}
		WriteOK(c, res.Payload, res.Updates, []any{}, []any{})
	})
}
