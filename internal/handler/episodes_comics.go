package handler

import (
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterEpisodesComicsRoutes registers Episodes and Comics endpoints.
func RegisterEpisodesComicsRoutes(r *gin.Engine, svc *service.Container) {
	reqAuth := auth.RequireSession(svc.DB)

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
			WriteFault(c, http.StatusBadRequest, 400, "invalid episodeMasterId")
			return
		}
		res, err := svc.GetEpisodeDetails(c.Request.Context(), id)
		if err != nil {
			WriteFault(c, http.StatusBadRequest, 400, err.Error())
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
			WriteFault(c, http.StatusBadRequest, 400, "invalid episodeMasterId")
			return
		}
		if err := svc.MarkEpisodeRead(c.Request.Context(), p.AccountID, id); err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})

	ep.POST("/ReadAll", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := validEpisodeIDs(c)
		if !valid {
			WriteFault(c, http.StatusBadRequest, 400, "invalid episodeMasterId")
			return
		}
		if err := svc.MarkEpisodeRead(c.Request.Context(), p.AccountID, id); err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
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
			WriteFault(c, http.StatusBadRequest, 400, "invalid episodeId")
			return
		}
		if q := c.Query("mComicEpisodeId"); q != "" {
			if qid, err := strconv.ParseInt(q, 10, 64); err != nil || qid != id {
				WriteFault(c, http.StatusBadRequest, 400, "mismatched mComicEpisodeId")
				return
			}
		}
		if err := svc.MarkComicRead(c.Request.Context(), p.AccountID, id); err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
}
