package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterLivesRoutes registers all 26 routes from LivesController.cs.
func RegisterLivesRoutes(r *gin.Engine, svc *service.Container) {
	ls := service.NewLiveService(svc)
	g := r.Group("/api/Lives", auth.RequireSession(svc.DB))

	// POST /api/Lives/StartMultiRoomLive
	g.POST("/StartMultiRoomLive", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.StartMultiRoomLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		partyID := int64(0)
		if req.PartyId != nil {
			partyID = *req.PartyId
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, partyID, service.LiveModeMultiRoom, false, 0, req)
		if err != nil {
			WriteFault(c, http.StatusConflict, 1, err.Error())
			return
		}
		WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	// Course ranking routes
	courseRankingHandler := func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		routeID, ok := parseRouteQueryID(c, "mMusicCourseId", "mMusicCourseId")
		if !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.CourseRankingResult{})
			return
		}
		res, err := ls.GetCourseRanking(c.Request.Context(), routeID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, []*protocol.CourseRankingResult{})
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	}
	g.POST("/GetCourseNearRanking/:mMusicCourseId", courseRankingHandler)
	g.POST("/GetCourseTopRanking/:mMusicCourseId", courseRankingHandler)
	g.POST("/GetCourseFriendRanking/:mMusicCourseId", courseRankingHandler)
	g.POST("/GetCourseCircleRanking/:mMusicCourseId", courseRankingHandler)

	// GET /api/Lives/GetMultiLiveInformation/:multiLiveId
	g.GET("/GetMultiLiveInformation/:multiLiveId", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("multiLiveId"), 10, 64)
		if err != nil || id <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		info, err := ls.GetMultiLiveInformation(c.Request.Context(), id)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		WriteOK(c, info, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/UpdateClearLamps/:multiLiveId
	g.POST("/UpdateClearLamps/:multiLiveId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("multiLiveId"), 10, 64)
		if err != nil || id <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		res, err := ls.UpdateClearLamp(c.Request.Context(), p.PublicUserID, id)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/StartMultiLive
	g.POST("/StartMultiLive", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.StartMultiLivePayload](c)
		if err != nil || req.LiveMasterId <= 0 || req.MultiLiveId <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		partyID := int64(0)
		if req.PartyId != nil {
			partyID = *req.PartyId
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, partyID, service.LiveModeMultiLive, req.UseStamina, req.StaminaConsumptionRatio, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		WriteOKCompressed(c, unit, []any{}, []any{}, []any{}, true, false)
	})

	// POST /api/Lives/MatchingGhostLive
	g.POST("/MatchingGhostLive", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, err := ls.MatchingGhostLive(c.Request.Context(), p.PublicUserID)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/StartGhostLive
	g.POST("/StartGhostLive", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.StartLivePayload](c)
		if err != nil || req.GhostLiveMasterId == nil || *req.GhostLiveMasterId <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, req.PartyId, service.LiveModeGhost, req.UseStamina, req.StaminaConsumptionRatio, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/Music/EditBookmark
	g.POST("/Music/EditBookmark", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.EditBookmarkPayload](c)
		if err != nil || req.MusicMasterId <= 0 {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		success, err := ls.EditBookmark(c.Request.Context(), p.PublicUserID, req.MusicMasterId, int32(req.BookmarkFlag))
		if err != nil {
			if errors.Is(err, service.ErrLiveInvalidArgument) {
				WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
				return
			}
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/StartTripleCastLive
	g.POST("/StartTripleCastLive", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.StartTripleCastLivePayload](c)
		if err != nil || req.MLiveId <= 0 || req.MTripleCastId <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		res, err := ls.StartTripleCastLive(c.Request.Context(), p.PublicUserID, req.MLiveId, req.MTripleCastId)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	})

	// POST /api/Lives/StartTrialPartyEventStage
	g.POST("/StartTrialPartyEventStage", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.StartLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, req.PartyId, service.LiveModeTrialParty, false, 0, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		WriteOKCompressed(c, unit, []any{}, []any{}, []any{}, true, true)
	})

	// POST /api/Lives/StartLesson
	g.POST("/StartLesson", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.StartLessonPayload](c)
		if err != nil || req.CharacterBaseMasterId <= 0 || req.LiveMasterId <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, 0, service.LiveModeLesson, false, 0, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/StartMusicCourseLive
	g.POST("/StartMusicCourseLive", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.StartLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, req.PartyId, service.LiveModeMusicCourse, req.UseStamina, req.StaminaConsumptionRatio, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/Start, /StartBonusLive, /StartConcert
	startLiveHandler := func(mode int32) gin.HandlerFunc {
		return func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			req, err := apiwire.ReadRequest[protocol.StartLivePayload](c)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
			unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, req.PartyId, mode, req.UseStamina, req.StaminaConsumptionRatio, req)
			if err != nil {
				var staminaErr *service.InsufficientStaminaError
				if errors.As(err, &staminaErr) {
					updatedUser := staminaErr.UpdatedUser
					if updatedUser == nil {
						updatedUser = ls.LiveStartUser(c.Request.Context(), p.PublicUserID)
					}
					updates := make([]any, 0, 1)
					if updatedUser != nil {
						updates = append(updates, updatedUser)
					}
					_ = apiwire.Result{
						StatusCode: http.StatusOK,
						Faults: []*protocol.Fault{{
							ErrorCode:  "InsufficientStamina",
							Message:    fmt.Sprintf("Required stamina: %d; current stamina: %d.", staminaErr.Required, staminaErr.Current),
							StackTrace: "",
						}},
						Payload: service.EmptyLiveUnit(0),
						Updates: updates,
						Deletes: []any{},
						Effects: []any{},
					}.Write(c)
					return
				}
				writeLiveUnhandledException(c, err)
				return
			}
			updatedUser := ls.LiveStartUser(c.Request.Context(), p.PublicUserID)
			updates := make([]any, 0, 1)
			if updatedUser != nil {
				updates = append(updates, updatedUser)
			}
			WriteOK(c, unit, updates, []any{}, []any{})
		}
	}
	g.POST("/Start", startLiveHandler(service.LiveModeNormal))
	g.POST("/StartBonusLive", startLiveHandler(service.LiveModeBonus))
	g.POST("/StartConcert", startLiveHandler(service.LiveModeConcert))

	// POST /api/Lives/ReadConcertTips
	g.POST("/ReadConcertTips", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Query("mConcertId"), 10, 64)
		if err != nil || id <= 0 {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/CalculateTimingEvents
	g.POST("/CalculateTimingEvents", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		if _, err := apiwire.ReadRequest[protocol.CalculateTimeEventPayload](c); err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.LiveTimeEvent)(nil))
			return
		}
		WriteOK(c, service.EmptyLiveTimeEvent(), []any{}, []any{}, []any{})
	})

	// POST /api/Lives/CalculateLessonTimingEvents
	g.POST("/CalculateLessonTimingEvents", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		if _, err := apiwire.ReadRequest[protocol.CalculateLessonTimeEventPayload](c); err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.LiveTimeEvent)(nil))
			return
		}
		WriteOK(c, service.EmptyLiveTimeEvent(), []any{}, []any{}, []any{})
	})

	// POST /api/Lives/SelectMusicCourseRandomMusic
	g.POST("/SelectMusicCourseRandomMusic", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.SelectMusicCourseRandomMusicPayload](c)
		if err != nil || req.MusicCourseMasterId <= 0 {
			WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.MusicCourseRandomSelectResult)(nil))
			return
		}
		res, err := ls.SelectMusicCourseRandomMusic(req.MusicCourseMasterId)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.MusicCourseRandomSelectResult)(nil))
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/StartTournament
	g.POST("/StartTournament", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.StartTournamentPayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, service.EmptyLiveUnit(0))
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.TournamentDetailMasterId, req.PartyId, service.LiveModeTournament, false, req.StaminaConsumptionRatio, req)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, service.EmptyLiveUnit(0))
			return
		}
		WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	// POST /api/Lives/FinishAndValidate
	g.POST("/FinishAndValidate", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.FinishLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		res, err := ls.FinishLive(c.Request.Context(), p.PublicUserID, req.Score, req.MaxCombo, req.IsCleared)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	})

	// POST /api/Lives/FinishAnotherNotationLive
	g.POST("/FinishAnotherNotationLive", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.FinishAnotherNotationLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		res, err := ls.FinishAnotherNotationLive(c.Request.Context(), p.PublicUserID, req.AnotherNotationMasterId)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	})

	// POST /api/Lives/Retire
	g.POST("/Retire", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		success, err := ls.RetireLive(c.Request.Context(), p.PublicUserID)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})
}

func parseRouteQueryID(c *gin.Context, paramName, queryName string) (int64, bool) {
	routeVal, err := strconv.ParseInt(c.Param(paramName), 10, 64)
	if err != nil || routeVal <= 0 {
		return 0, false
	}
	if q := c.Query(queryName); q != "" {
		qv, err := strconv.ParseInt(q, 10, 64)
		if err != nil || qv != routeVal {
			return 0, false
		}
	}
	return routeVal, true
}

func WriteOKWithStatus(c *gin.Context, statusCode int, payload any) {
	_ = apiwire.Result{
		StatusCode: statusCode,
		Payload:    payload,
		Updates:    []any{},
		Deletes:    []any{},
		Effects:    []any{},
	}.Write(c)
}

func writeLiveUnhandledException(c *gin.Context, err error) {
	c.Header("X-FM", "")
	c.Data(http.StatusInternalServerError, "text/plain; charset=utf-8",
		[]byte(fmt.Sprintf("System.IO.InvalidDataException: %v", err)))
}
