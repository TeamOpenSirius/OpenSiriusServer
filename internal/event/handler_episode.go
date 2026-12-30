package event

import (
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/gin-gonic/gin"
)

/////////////////// Episodes and Comics Routes ///////////////////

func (h *handler) registerEpisodeRoutes(r *gin.Engine) {
	reqAuth := auth.RequireSession(h.svc.d.DB)
	ems := h.svc

	writeAPIPayload := func(c *gin.Context, status int, payload any) {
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

	ep := r.Group("/api/Episodes/:routeEpisodeMasterId", reqAuth)
	getDetails := func(c *gin.Context) {
		id, valid := validEpisodeIDs(c)
		if !valid {
			writeAPIPayload(c, http.StatusBadRequest, nil)
			return
		}
		res, err := ems.GetEpisodeDetails(c.Request.Context(), id)
		if err != nil {
			writeAPIPayload(c, EventMissionStatusCode(err), nil)
			return
		}
		httpwire.WriteOK(c, res, []any{}, []any{}, []any{})
	}
	ep.GET("/GetDetails", getDetails)
	ep.POST("/GetDetails", getDetails)

	ep.POST("/Read", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := validEpisodeIDs(c)
		if !valid {
			writeAPIPayload(c, http.StatusBadRequest, []any{})
			return
		}
		res, err := ems.ReadEpisode(c.Request.Context(), p.AccountID, id, false)
		if err != nil {
			writeAPIPayload(c, EventMissionStatusCode(err), []any{})
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, []any{}, res.Effects)
	})

	ep.POST("/ReadAll", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := validEpisodeIDs(c)
		if !valid {
			writeAPIPayload(c, http.StatusBadRequest, []any{})
			return
		}
		res, err := ems.ReadEpisode(c.Request.Context(), p.AccountID, id, true)
		if err != nil {
			writeAPIPayload(c, EventMissionStatusCode(err), []any{})
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, []any{}, res.Effects)
	})

	cm := r.Group("/api/Comics", reqAuth)
	cm.POST("/Read/:episodeId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("episodeId"), 10, 64)
		if err != nil || id <= 0 {
			writeAPIPayload(c, http.StatusBadRequest, []any{})
			return
		}
		if q, ok := c.GetQuery("mComicEpisodeId"); ok {
			qid, qerr := strconv.ParseInt(q, 10, 64)
			if qerr != nil || qid <= 0 || qid != id {
				writeAPIPayload(c, http.StatusBadRequest, []any{})
				return
			}
		}
		res, err := ems.ReadComic(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeAPIPayload(c, EventMissionStatusCode(err), []any{})
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, []any{}, []any{})
	})
}
