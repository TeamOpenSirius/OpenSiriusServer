// Package live implements Lives vertical slices including start, finish, scoring, and rewards.
package live

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

type handler struct {
	svc *Service
}

// RegisterRoutes registers all 26 LivesController HTTP routes on r.
func RegisterRoutes(r *gin.Engine, d *deps.Deps) {
	h := &handler{svc: NewService(d)}
	h.register(r)
}

func (h *handler) register(r *gin.Engine) {
	h.registerMultiAndSpecialRoutes(r)
	h.registerStandardStartRoutes(r)
	h.registerTimingAndMusicRoutes(r)
	h.registerFinishAndRetireRoutes(r)
}

/////////////////// Multi, Ghost, and Special Start Routes ///////////////////

func (h *handler) registerMultiAndSpecialRoutes(r *gin.Engine) {
	ls := h.svc
	g := r.Group("/api/Lives", auth.RequireSession(h.svc.Deps.DB))

	g.POST("/StartMultiRoomLive", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.StartMultiRoomLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		partyID := int64(0)
		if req.PartyId != nil {
			partyID = *req.PartyId
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, partyID, LiveModeMultiRoom, false, 0, req)
		if err != nil {
			httpwire.WriteFault(c, http.StatusConflict, 1, err.Error())
			return
		}
		httpwire.WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	courseRankingHandler := func(c *gin.Context) {
		if _, ok := httpwire.MustPrincipal(c); !ok {
			return
		}
		routeID, ok := httpwire.MatchRouteAndOptionalQueryInt64(c, "mMusicCourseId", "mMusicCourseId")
		if !ok {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.CourseRankingResult{})
			return
		}
		res, err := ls.GetCourseRanking(c.Request.Context(), routeID)
		if err != nil {
			httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, []*protocol.CourseRankingResult{})
			return
		}
		httpwire.WriteOK(c, res, []any{}, []any{}, []any{})
	}
	g.POST("/GetCourseNearRanking/:mMusicCourseId", courseRankingHandler)
	g.POST("/GetCourseTopRanking/:mMusicCourseId", courseRankingHandler)
	g.POST("/GetCourseFriendRanking/:mMusicCourseId", courseRankingHandler)
	g.POST("/GetCourseCircleRanking/:mMusicCourseId", courseRankingHandler)

	g.GET("/GetMultiLiveInformation/:multiLiveId", func(c *gin.Context) {
		if _, ok := httpwire.MustPrincipal(c); !ok {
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
		httpwire.WriteOK(c, info, []any{}, []any{}, []any{})
	})

	g.POST("/UpdateClearLamps/:multiLiveId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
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
		httpwire.WriteOK(c, res, []any{}, []any{}, []any{})
	})

	g.POST("/StartMultiLive", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.StartMultiLivePayload](c)
		if err != nil || req.LiveMasterId <= 0 || req.MultiLiveId <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		partyID := int64(0)
		if req.PartyId != nil {
			partyID = *req.PartyId
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, partyID, LiveModeMultiLive, req.UseStamina, req.StaminaConsumptionRatio, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		httpwire.WriteOKCompressed(c, unit, []any{}, []any{}, []any{}, true, false)
	})

	g.POST("/MatchingGhostLive", func(c *gin.Context) {
		p, ok := auth.GetPrincipal(c)
		if !ok || p.AccountID <= 0 {
			c.Status(http.StatusUnauthorized)
			return
		}
		res, err := ls.MatchingGhostLive(c.Request.Context(), p.PublicUserID)
		if err != nil {
			var rejected *GhostLiveMatchingError
			if errors.As(err, &rejected) {
				c.Status(rejected.StatusCode)
				return
			}
			c.Status(http.StatusInternalServerError)
			return
		}
		httpwire.WriteOK(c, res, []any{}, []any{}, []any{})
	})

	g.POST("/StartGhostLive", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.StartLivePayload](c)
		if err != nil || req.GhostLiveMasterId == nil || *req.GhostLiveMasterId <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, req.PartyId, LiveModeGhost, req.UseStamina, req.StaminaConsumptionRatio, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		httpwire.WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	g.POST("/Music/EditBookmark", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.EditBookmarkPayload](c)
		if err != nil || req.MusicMasterId <= 0 {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		success, err := ls.EditBookmark(c.Request.Context(), p.PublicUserID, req.MusicMasterId, int32(req.BookmarkFlag))
		if err != nil {
			if errors.Is(err, ErrLiveInvalidArgument) {
				httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
				return
			}
			httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})

	g.POST("/StartTripleCastLive", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.StartTripleCastLivePayload](c)
		if err != nil || req.MLiveId <= 0 || req.MTripleCastId <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		res, err := ls.StartTripleCastLive(c.Request.Context(), p.PublicUserID, req.MLiveId, req.MTripleCastId)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		httpwire.WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	})

	g.POST("/StartTrialPartyEventStage", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.StartLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, req.PartyId, LiveModeTrialParty, false, 0, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		httpwire.WriteOKCompressed(c, unit, []any{}, []any{}, []any{}, true, true)
	})

}

/////////////////// Standard, Lesson, and Course Start Routes ///////////////////

func (h *handler) registerStandardStartRoutes(r *gin.Engine) {
	ls := h.svc
	g := r.Group("/api/Lives", auth.RequireSession(h.svc.Deps.DB))

	g.POST("/StartLesson", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.StartLessonPayload](c)
		if err != nil || req.CharacterBaseMasterId <= 0 || req.LiveMasterId <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, 0, LiveModeLesson, false, 0, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		httpwire.WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	g.POST("/StartMusicCourseLive", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.StartLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, req.PartyId, LiveModeMusicCourse, req.UseStamina, req.StaminaConsumptionRatio, req)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		httpwire.WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	startLiveHandler := func(mode int32) gin.HandlerFunc {
		return func(c *gin.Context) {
			p, ok := httpwire.MustPrincipal(c)
			if !ok {
				return
			}
			req, err := httpwire.BindMsgPackBody[protocol.StartLivePayload](c)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
			unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.LiveMasterId, req.PartyId, mode, req.UseStamina, req.StaminaConsumptionRatio, req)
			if err != nil {
				var staminaErr *InsufficientStaminaError
				if errors.As(err, &staminaErr) {
					updatedUser := staminaErr.UpdatedUser
					if updatedUser == nil {
						updatedUser = ls.LiveStartUser(c.Request.Context(), p.PublicUserID)
					}
					updates := make([]protocol.IDataObjectUnion, 0, 1)
					if updatedUser != nil {
						updates = append(updates, protocol.IDataObjectUnion{Key: 0, Value: updatedUser})
					}
					_ = apiwire.Result{
						StatusCode: http.StatusOK,
						Faults: []*protocol.Fault{{
							ErrorCode:  "InsufficientStamina",
							Message:    fmt.Sprintf("Required stamina: %d; current stamina: %d.", staminaErr.Required, staminaErr.Current),
							StackTrace: "",
						}},
						Payload: EmptyLiveUnit(0),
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
			updates := make([]protocol.IDataObjectUnion, 0, 1)
			if updatedUser != nil {
				updates = append(updates, protocol.IDataObjectUnion{Key: 0, Value: updatedUser})
			}
			httpwire.WriteOK(c, unit, updates, []any{}, []any{})
		}
	}
	g.POST("/Start", startLiveHandler(LiveModeNormal))
	g.POST("/StartBonusLive", startLiveHandler(LiveModeBonus))
	g.POST("/StartConcert", startLiveHandler(LiveModeConcert))

}

/////////////////// Timing, Tips, and Random Music Routes ///////////////////

func (h *handler) registerTimingAndMusicRoutes(r *gin.Engine) {
	ls := h.svc
	g := r.Group("/api/Lives", auth.RequireSession(h.svc.Deps.DB))

	g.POST("/ReadConcertTips", func(c *gin.Context) {
		if _, ok := httpwire.MustPrincipal(c); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Query("mConcertId"), 10, 64)
		if err != nil || id <= 0 {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	g.POST("/CalculateTimingEvents", func(c *gin.Context) {
		p, ok := auth.GetPrincipal(c)
		if !ok || p.AccountID <= 0 {
			httpwire.WriteOKWithStatus(c, http.StatusUnauthorized, (*protocol.LiveTimeEvent)(nil))
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.CalculateTimeEventPayload](c)
		if err != nil {
			httpwire.WriteOKCompressedWithStatus(c, http.StatusBadRequest, (*protocol.LiveTimeEvent)(nil), []any{}, []any{}, []any{}, false, false)
			return
		}
		httpwire.WriteOKCompressed(c, ls.BuildTimingEventsForParty(c.Request.Context(), p.PublicUserID, req), []any{}, []any{}, []any{}, false, false)
	})

	g.POST("/CalculateLessonTimingEvents", func(c *gin.Context) {
		p, ok := auth.GetPrincipal(c)
		if !ok || p.AccountID <= 0 {
			httpwire.WriteOKWithStatus(c, http.StatusUnauthorized, (*protocol.LiveTimeEvent)(nil))
			return
		}
		if _, err := httpwire.BindMsgPackBody[protocol.CalculateLessonTimeEventPayload](c); err != nil {
			httpwire.WriteOKCompressedWithStatus(c, http.StatusBadRequest, (*protocol.LiveTimeEvent)(nil), []any{}, []any{}, []any{}, false, false)
			return
		}
		httpwire.WriteOKCompressed(c, CalculateLessonTimingEvents(), []any{}, []any{}, []any{}, false, false)
	})

	g.POST("/SelectMusicCourseRandomMusic", func(c *gin.Context) {
		if _, ok := httpwire.MustPrincipal(c); !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.SelectMusicCourseRandomMusicPayload](c)
		if err != nil || req.MusicCourseMasterId <= 0 {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.MusicCourseRandomSelectResult)(nil))
			return
		}
		res, err := ls.SelectMusicCourseRandomMusic(req.MusicCourseMasterId)
		if err != nil {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.MusicCourseRandomSelectResult)(nil))
			return
		}
		httpwire.WriteOK(c, res, []any{}, []any{}, []any{})
	})

}

/////////////////// Tournament, Finish, and Retire Routes ///////////////////

func (h *handler) registerFinishAndRetireRoutes(r *gin.Engine) {
	ls := h.svc
	g := r.Group("/api/Lives", auth.RequireSession(h.svc.Deps.DB))

	g.POST("/StartTournament", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.StartTournamentPayload](c)
		if err != nil {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, EmptyLiveUnit(0))
			return
		}
		unit, _, err := ls.StartLive(c.Request.Context(), p.PublicUserID, req.TournamentDetailMasterId, req.PartyId, LiveModeTournament, false, req.StaminaConsumptionRatio, req)
		if err != nil {
			httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, EmptyLiveUnit(0))
			return
		}
		httpwire.WriteOK(c, unit, []any{}, []any{}, []any{})
	})

	g.POST("/FinishAndValidate", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.FinishLivePayload](c)
		if err != nil {
			_ = c.Error(err)
			c.Status(http.StatusBadRequest)
			return
		}
		res, updates, effects, err := ls.FinishLiveWithPayload(c.Request.Context(), p.PublicUserID, req)
		if err != nil {
			_ = c.Error(err)
			c.Status(http.StatusInternalServerError)
			return
		}
		httpwire.WriteOKCompressed(c, res, updates, []any{}, effects, true, false)
	})

	g.POST("/FinishAnotherNotationLive", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		req, err := httpwire.BindMsgPackBody[protocol.FinishAnotherNotationLivePayload](c)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		res, err := ls.FinishAnotherNotationLive(c.Request.Context(), p.PublicUserID, req.AnotherNotationMasterId)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		httpwire.WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	})

	g.POST("/Retire", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		success, err := ls.RetireLive(c.Request.Context(), p.PublicUserID)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})
}

// writeLiveUnhandledException writes the C#-style text fault for unhandled live errors.
func writeLiveUnhandledException(c *gin.Context, err error) {
	c.Header("X-FM", "")
	c.Data(http.StatusInternalServerError, "text/plain; charset=utf-8",
		[]byte(fmt.Sprintf("System.IO.InvalidDataException: %v", err)))
}
