package event

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
	"github.com/vmihailenco/msgpack/v5"
)

/////////////////// Handler and Route Registration ///////////////////

type handler struct {
	svc *Service
}

// RegisterRoutes registers Events, NoneStoryEvents, Missions, Episodes, and
// Comics HTTP routes using the supplied dependencies and cross-domain hooks.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	h := &handler{svc: NewService(d, hooks)}
	h.registerEventRoutes(r)
	h.registerMissionRoutes(r)
	h.registerEpisodeRoutes(r)
}

/////////////////// Shared Handler Helpers ///////////////////

func emptyRawRanking() *protocol.RawRankingResult {
	return &protocol.RawRankingResult{
		RawRanking:   []*protocol.RawRanking{},
		UserProfiles: []*protocol.SharedUserProfile{},
	}
}

func emptyHighScoreRanking() *protocol.RawHighScoreRankingResult {
	return &protocol.RawHighScoreRankingResult{
		RawRanking:       []*protocol.RawRankingWithLongPoint{},
		HighScoreParties: []*protocol.HighScoreParty{},
		HighScoreBuffs:   []*protocol.HighScoreBuff{},
		UserProfiles:     []*protocol.SharedUserProfile{},
	}
}

func emptyTotalPointRanking() *protocol.TotalPointEventRankingResult {
	return &protocol.TotalPointEventRankingResult{
		RawRanking:   []*protocol.RawRankingWithLongPoint{},
		UserProfiles: []*protocol.SharedUserProfile{},
	}
}

func emptyCircleEventRanking() *protocol.CircleEventRanking {
	return &protocol.CircleEventRanking{
		CircleRawRankings: []*protocol.CircleRawRanking{},
		CircleProfiles:    []*protocol.CircleProfile{},
	}
}

func emptyCharPointRanking() *protocol.CharacterPointEventRankingResult {
	return &protocol.CharacterPointEventRankingResult{
		RawRanking:   []*protocol.RawRankingWithLongPoint{},
		UserProfiles: []*protocol.SharedUserProfile{},
	}
}

func routeQueryValid(c *gin.Context, paramName, queryName string) (int64, bool) {
	rid, err := strconv.ParseInt(c.Param(paramName), 10, 64)
	if err != nil || rid <= 0 {
		return 0, false
	}
	if q := c.Query(queryName); q != "" {
		if qid, err := strconv.ParseInt(q, 10, 64); err != nil || qid != rid {
			return 0, false
		}
	}
	return rid, true
}

func routeRequiredQueryValid(c *gin.Context, paramName, queryName string) (int64, bool) {
	rid, err := strconv.ParseInt(c.Param(paramName), 10, 64)
	if err != nil || rid <= 0 {
		return 0, false
	}
	raw, ok := c.GetQuery(queryName)
	if !ok {
		return 0, false
	}
	qid, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || qid != rid {
		return 0, false
	}
	return rid, true
}

func writeServiceError(c *gin.Context, err error) {
	status := EventMissionStatusCode(err)
	httpwire.WriteFault(c, status, int32(status), err.Error())
}

func writeCSError(c *gin.Context, status int, payload any) {
	_ = apiwire.Result{StatusCode: status, Payload: payload}.Write(c)
}

func getAndPost(grp *gin.RouterGroup, path string, h gin.HandlerFunc) {
	grp.GET(path, h)
	grp.POST(path, h)
}

func parseClearType(raw string) (int32, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failed":
		return 0, true
	case "clear":
		return 1, true
	case "nomisstake":
		return 2, true
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || v < 0 || v > 2 {
		return 0, false
	}
	return int32(v), true
}

/////////////////// Events and NoneStoryEvents Routes ///////////////////

func (h *handler) registerEventRoutes(r *gin.Engine) {
	reqAuth := auth.RequireSession(h.svc.d.DB)
	ems := h.svc
	nilPayload := msgpack.RawMessage{0xc0}

	ev := r.Group("/api/Events", reqAuth)

	ev.POST("/ReadTips/:routeStoryEventMasterId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeRequiredQueryValid(c, "routeStoryEventMasterId", "mStoryEventId")
		if !valid {
			writeCSError(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		res, err := ems.MarkEventTips(c.Request.Context(), p.AccountID, int32(protocol.EventTypes_StoryEvent), id)
		if err != nil {
			writeCSError(c, EventMissionStatusCode(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ev.POST("/GetStoryEventMyRanking/:routeStoryEventMasterId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeRequiredQueryValid(c, "routeStoryEventMasterId", "mStoryEventId")
		if !valid {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		rank, err := ems.MyStoryEventRanking(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeCSError(c, EventMissionStatusCode(err), nilPayload)
			return
		}
		if rank != nil && rank.UserId == "" {
			rank.UserId = strconv.FormatInt(p.PublicUserID, 10)
		}
		httpwire.WriteOK(c, rank, []any{}, []any{}, []any{})
	})

	ev.POST("/GetStoryEventFriendRanking", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mStoryEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		if err := ems.ValidateStoryEventRankingMaster(id); err != nil {
			writeCSError(c, EventMissionStatusCode(err), nilPayload)
			return
		}
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventCircleRanking", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mStoryEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		if err := ems.ValidateStoryEventRankingMaster(id); err != nil {
			writeCSError(c, EventMissionStatusCode(err), nilPayload)
			return
		}
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventBorderRanking/:mStoryEventId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventNearRanking/:mStoryEventId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventTopRanking/:mStoryEventId", func(c *gin.Context) {
		id, valid := routeQueryValid(c, "mStoryEventId", "mStoryEventId")
		if !valid {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		rank, err := ems.StoryEventTopRanking(c.Request.Context(), id)
		if err != nil {
			writeCSError(c, EventMissionStatusCode(err), nilPayload)
			return
		}
		httpwire.WriteOK(c, rank, []any{}, []any{}, []any{})
	})
	ev.POST("/GetEventTopRanking", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nil)
			return
		}
		rank, err := ems.TopEventRanking(c.Request.Context(), id, nil)
		if err != nil {
			writeCSError(c, EventMissionStatusCode(err), nil)
			return
		}
		httpwire.WriteOK(c, rank, []any{}, []any{}, []any{})
	})
	ev.POST("/GetEventNearRanking", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		if err := ems.ValidateEventRankingMaster(id); err != nil {
			writeCSError(c, EventMissionStatusCode(err), nilPayload)
			return
		}
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.GET("/GetEventCampMyRanking/:routeEventMasterId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeRequiredQueryValid(c, "routeEventMasterId", "eventMasterId")
		if !valid {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		if err := ems.ValidateEventCampRankingMaster(id); err != nil {
			writeCSError(c, EventMissionStatusCode(err), nilPayload)
			return
		}
		httpwire.WriteOK(c, &protocol.StoryEventCampInfo{
			RawRanking: &protocol.RawRanking{UserId: strconv.FormatInt(p.PublicUserID, 10)},
		}, []any{}, []any{}, []any{})
	})

	getAndPost(ev, "/CharacterPoint/GetCharacterBorderRanking/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyCharPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CharacterPoint/GetCharacterNearRanking/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyCharPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CharacterPoint/GetCharacterTopRanking/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyCharPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CharacterPoint/GetOverallTopRanking/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyCharPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CharacterPoint/GetInformation/:routeId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("routeId"), 10, 64)
		if err != nil || id <= 0 {
			httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid routeId")
			return
		}
		res, err := ems.GetCharacterPointEventInformation(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/CharacterPoint/ReadTips/:routeId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("routeId"), 10, 64)
		if err != nil || id <= 0 {
			httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid routeId")
			return
		}
		res, err := ems.MarkEventTips(c.Request.Context(), p.AccountID, int32(protocol.EventTypes_CharacterBasePoint), id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/CharacterPoint/SetCharacter/:routeEventId/:routeCharacterBaseId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		eid, err := strconv.ParseInt(c.Param("routeEventId"), 10, 64)
		cid, cerr := strconv.ParseInt(c.Param("routeCharacterBaseId"), 10, 64)
		if err != nil || cerr != nil || eid <= 0 || cid <= 0 {
			httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid route ids")
			return
		}
		res, err := ems.SetCharacterPointEventCharacter(c.Request.Context(), p.AccountID, eid, cid)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	// Circle Event (note typo "Raking" preserved from C# controller).
	getAndPost(ev, "/CircleEvent/Information/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, &protocol.CircleEventInformationResult{
			Progresses: []*protocol.CircleEventCircleMissionProgress{},
		}, []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CircleEvent/Raking/Border/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyCircleEventRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CircleEvent/Raking/Circle/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyCircleEventRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CircleEvent/Raking/Near/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyCircleEventRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/CircleEvent/ReceiveCirclePointReward/:routeId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "circleEventMasterId")
		if !valid {
			httpwire.WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ReceiveCircleEventCirclePointReward(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/CircleEvent/ResetMissionCount/:routeId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "circleEventMasterId")
		if !valid {
			httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ResetCircleEventMissionCount(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	getAndPost(ev, "/GetEventBorderRanking", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventCircleRanking", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventFriendRanking", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventMyRanking", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Query("mEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nil)
			return
		}
		rank, err := ems.MyEventRanking(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeCSError(c, EventMissionStatusCode(err), nil)
			return
		}
		if rank != nil && rank.UserId == "" {
			rank.UserId = strconv.FormatInt(p.PublicUserID, 10)
		}
		httpwire.WriteOK(c, rank, []any{}, []any{}, []any{})
	})

	getAndPost(ev, "/GetEventCampBorderRanking/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventCampNearRanking/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventCampTopRanking/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})

	getAndPost(ev, "/GetTotalPointEventCircleRanking", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyTotalPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetTotalPointEventFriendRanking", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyTotalPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetTotalPointEventNearRanking", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyTotalPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetTotalPointEventTopRanking", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyTotalPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetTotalPointEventInformation", func(c *gin.Context) {
		httpwire.WriteOK(c, &protocol.TotalPointEventInformationResult{}, []any{}, []any{}, []any{})
	})

	getAndPost(ev, "/GetStoryEventHighScoreTopRanking/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, emptyHighScoreRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetStoryEventCircleMissionProgresses/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, []*protocol.StoryEventCircleMission{}, []any{}, []any{}, []any{})
	})

	getAndPost(ev, "/Concours", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("concoursMasterId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nil)
			return
		}
		httpwire.WriteOK(c, &protocol.ConcoursInfomationResult{
			Details: []*protocol.ConcoursDetailInformationResult{},
		}, []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/TournamentQualifying/Information/:routeId", func(c *gin.Context) {
		httpwire.WriteOK(c, &protocol.TournamentQualifyingInformationResult{}, []any{}, []any{}, []any{})
	})

	ev.POST("/ReadSpecialEventTips", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mSpecialEventId"), 10, 64)
		if err != nil || id <= 0 {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ev.POST("/BoxGacha/Reset/:routeId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "eventBoxGachaMasterId")
		if !valid {
			httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ResetEventBoxGacha(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/BoxGacha/Roll/:routeId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "eventBoxGachaDetailMasterId")
		if !valid {
			httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid box gacha detail id")
			return
		}
		res, err := ems.RollEventBoxGacha(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/Camp/Select", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		eid, err := strconv.ParseInt(c.Query("eventMasterId"), 10, 64)
		camp, cerr := strconv.ParseInt(c.Query("campType"), 10, 32)
		if err != nil || cerr != nil || eid <= 0 {
			httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.SelectCamp(c.Request.Context(), p.AccountID, eid, int32(camp))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/DugongRun/:routeCourseId/Clear/:routeClearType", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		cid, valid := routeQueryValid(c, "routeCourseId", "dugongRunCourseMasterId")
		ct, cok := parseClearType(c.Param("routeClearType"))
		queryValid := true
		if raw, exists := c.GetQuery("clearType"); exists && raw != "" {
			queryClearType, err := strconv.ParseInt(raw, 10, 32)
			queryValid = err == nil && int32(queryClearType) == ct
		}
		if !valid || !cok || !queryValid {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.ReceivedThing{})
			return
		}
		res, err := ems.SaveDugongRunClearStatus(c.Request.Context(), p.AccountID, cid, ct)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/GrowStoryEventHighScoreBuffSetting/:routeStoryEventId/:routeBuffSettingId/:routeLevelTo", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		sid, err1 := strconv.ParseInt(c.Param("routeStoryEventId"), 10, 64)
		bid, err2 := strconv.ParseInt(c.Param("routeBuffSettingId"), 10, 64)
		lvl, err3 := strconv.ParseInt(c.Param("routeLevelTo"), 10, 32)
		if err1 != nil || err2 != nil || err3 != nil || sid <= 0 || bid <= 0 || lvl <= 0 {
			httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.GrowStoryEventHighScoreBuffSetting(c.Request.Context(), p.AccountID, sid, bid, int32(lvl))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/ReceiveStoryEventCircleMissionAllRewards/:routeId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "mStoryEventId")
		if !valid {
			httpwire.WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ReceiveStoryEventCircleMissionAllRewards(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/ReceiveStoryEventCircleMissionReward/:routeStoryEventId/:routeRewardId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		sid, valid1 := routeQueryValid(c, "routeStoryEventId", "mStoryEventId")
		rid, valid2 := routeQueryValid(c, "routeRewardId", "receiveMStoryEventCircleMissionRewardId")
		if !valid1 || !valid2 {
			httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid story event circle mission reward ids")
			return
		}
		res, err := ems.ReceiveStoryEventCircleMissionReward(c.Request.Context(), p.AccountID, sid, rid)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/ReceiveTotalPointEventReward", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Query("mTotalPointEventId"), 10, 64)
		if err != nil || id <= 0 {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.ReceivedThing{})
			return
		}
		res, err := ems.ReceiveTotalPointEventReward(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/TrialPartyEvent/EditParty", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := httpwire.BindMsgPackBody[protocol.EditTrialPartyEventStagePartyPayload](c)
		if err != nil {
			httpwire.WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		res, err := ems.EditTrialPartyEventParty(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	nse := r.Group("/api/NoneStoryEvents", reqAuth)
	nse.POST("/ReadTips/:routeEventMasterId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeRequiredQueryValid(c, "routeEventMasterId", "mEventId")
		if !valid {
			writeCSError(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		res, err := ems.MarkEventTips(c.Request.Context(), p.AccountID, 29, id)
		if err != nil {
			writeCSError(c, EventMissionStatusCode(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
}
