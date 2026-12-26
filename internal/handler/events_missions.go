package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
	"github.com/vmihailenco/msgpack/v5"
)

// RegisterEventsMissionsRoutes registers Events, NoneStoryEvents, and Missions endpoints.
func RegisterEventsMissionsRoutes(r *gin.Engine, svc *service.Container) {
	reqAuth := auth.RequireSession(svc.DB)
	ems := service.NewEventsMissionsService(svc)

	emptyRawRanking := func() *protocol.RawRankingResult {
		return &protocol.RawRankingResult{
			RawRanking:   []*protocol.RawRanking{},
			UserProfiles: []*protocol.SharedUserProfile{},
		}
	}
	emptyHighScoreRanking := func() *protocol.RawHighScoreRankingResult {
		return &protocol.RawHighScoreRankingResult{
			RawRanking:       []*protocol.RawRankingWithLongPoint{},
			HighScoreParties: []*protocol.HighScoreParty{},
			HighScoreBuffs:   []*protocol.HighScoreBuff{},
			UserProfiles:     []*protocol.SharedUserProfile{},
		}
	}
	emptyTotalPointRanking := func() *protocol.TotalPointEventRankingResult {
		return &protocol.TotalPointEventRankingResult{
			RawRanking:   []*protocol.RawRankingWithLongPoint{},
			UserProfiles: []*protocol.SharedUserProfile{},
		}
	}
	emptyCircleEventRanking := func() *protocol.CircleEventRanking {
		return &protocol.CircleEventRanking{
			CircleRawRankings: []*protocol.CircleRawRanking{},
			CircleProfiles:    []*protocol.CircleProfile{},
		}
	}
	emptyCharPointRanking := func() *protocol.CharacterPointEventRankingResult {
		return &protocol.CharacterPointEventRankingResult{
			RawRanking:   []*protocol.RawRankingWithLongPoint{},
			UserProfiles: []*protocol.SharedUserProfile{},
		}
	}
	routeQueryValid := func(c *gin.Context, paramName, queryName string) (int64, bool) {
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
	routeRequiredQueryValid := func(c *gin.Context, paramName, queryName string) (int64, bool) {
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
	writeServiceError := func(c *gin.Context, err error) {
		status := service.EventMissionStatusCode(err)
		WriteFault(c, status, int32(status), err.Error())
	}
	writeCSError := func(c *gin.Context, status int, payload any) {
		_ = apiwire.Result{StatusCode: status, Payload: payload}.Write(c)
	}
	nilPayload := msgpack.RawMessage{0xc0}
	getAndPost := func(grp *gin.RouterGroup, path string, h gin.HandlerFunc) {
		grp.GET(path, h)
		grp.POST(path, h)
	}
	parseClearType := func(raw string) (int32, bool) {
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

	// ---- EventsController (api/Events) ----
	ev := r.Group("/api/Events", reqAuth)

	ev.POST("/ReadTips/:routeStoryEventMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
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
			writeCSError(c, service.EventMissionStatusCode(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ev.POST("/GetStoryEventMyRanking/:routeStoryEventMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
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
			writeCSError(c, service.EventMissionStatusCode(err), nilPayload)
			return
		}
		if rank != nil && rank.UserId == "" {
			rank.UserId = strconv.FormatInt(p.PublicUserID, 10)
		}
		WriteOK(c, rank, []any{}, []any{}, []any{})
	})

	ev.POST("/GetStoryEventFriendRanking", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mStoryEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		if err := ems.ValidateStoryEventRankingMaster(id); err != nil {
			writeCSError(c, service.EventMissionStatusCode(err), nilPayload)
			return
		}
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventCircleRanking", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mStoryEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		if err := ems.ValidateStoryEventRankingMaster(id); err != nil {
			writeCSError(c, service.EventMissionStatusCode(err), nilPayload)
			return
		}
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventBorderRanking/:mStoryEventId", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventNearRanking/:mStoryEventId", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventTopRanking/:mStoryEventId", func(c *gin.Context) {
		id, valid := routeQueryValid(c, "mStoryEventId", "mStoryEventId")
		if !valid {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		rank, err := ems.StoryEventTopRanking(c.Request.Context(), id)
		if err != nil {
			writeCSError(c, service.EventMissionStatusCode(err), nilPayload)
			return
		}
		WriteOK(c, rank, []any{}, []any{}, []any{})
	})
	ev.POST("/GetEventTopRanking", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nil)
			return
		}
		rank, err := ems.TopEventRanking(c.Request.Context(), id, nil)
		if err != nil {
			writeCSError(c, service.EventMissionStatusCode(err), nil)
			return
		}
		WriteOK(c, rank, []any{}, []any{}, []any{})
	})
	ev.POST("/GetEventNearRanking", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mEventId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		if err := ems.ValidateEventRankingMaster(id); err != nil {
			writeCSError(c, service.EventMissionStatusCode(err), nilPayload)
			return
		}
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.GET("/GetEventCampMyRanking/:routeEventMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeRequiredQueryValid(c, "routeEventMasterId", "eventMasterId")
		if !valid {
			writeCSError(c, http.StatusBadRequest, nilPayload)
			return
		}
		if err := ems.ValidateEventCampRankingMaster(id); err != nil {
			writeCSError(c, service.EventMissionStatusCode(err), nilPayload)
			return
		}
		WriteOK(c, &protocol.StoryEventCampInfo{
			RawRanking: &protocol.RawRanking{UserId: strconv.FormatInt(p.PublicUserID, 10)},
		}, []any{}, []any{}, []any{})
	})

	// CharacterPoint Event
	getAndPost(ev, "/CharacterPoint/GetCharacterBorderRanking/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyCharPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CharacterPoint/GetCharacterNearRanking/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyCharPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CharacterPoint/GetCharacterTopRanking/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyCharPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CharacterPoint/GetOverallTopRanking/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyCharPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CharacterPoint/GetInformation/:routeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("routeId"), 10, 64)
		if err != nil || id <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid routeId")
			return
		}
		res, err := ems.GetCharacterPointEventInformation(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/CharacterPoint/ReadTips/:routeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("routeId"), 10, 64)
		if err != nil || id <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid routeId")
			return
		}
		res, err := ems.MarkEventTips(c.Request.Context(), p.AccountID, int32(protocol.EventTypes_CharacterBasePoint), id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/CharacterPoint/SetCharacter/:routeEventId/:routeCharacterBaseId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		eid, err := strconv.ParseInt(c.Param("routeEventId"), 10, 64)
		cid, cerr := strconv.ParseInt(c.Param("routeCharacterBaseId"), 10, 64)
		if err != nil || cerr != nil || eid <= 0 || cid <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid route ids")
			return
		}
		res, err := ems.SetCharacterPointEventCharacter(c.Request.Context(), p.AccountID, eid, cid)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	// Circle Event (note typo "Raking" preserved from C# controller)
	getAndPost(ev, "/CircleEvent/Information/:routeId", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleEventInformationResult{
			Progresses: []*protocol.CircleEventCircleMissionProgress{},
		}, []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CircleEvent/Raking/Border/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyCircleEventRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CircleEvent/Raking/Circle/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyCircleEventRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/CircleEvent/Raking/Near/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyCircleEventRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/CircleEvent/ReceiveCirclePointReward/:routeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "circleEventMasterId")
		if !valid {
			WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ReceiveCircleEventCirclePointReward(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/CircleEvent/ResetMissionCount/:routeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "circleEventMasterId")
		if !valid {
			WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ResetCircleEventMissionCount(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	// Generic Event ranking
	getAndPost(ev, "/GetEventBorderRanking", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventCircleRanking", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventFriendRanking", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventMyRanking", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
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
			writeCSError(c, service.EventMissionStatusCode(err), nil)
			return
		}
		if rank != nil && rank.UserId == "" {
			rank.UserId = strconv.FormatInt(p.PublicUserID, 10)
		}
		WriteOK(c, rank, []any{}, []any{}, []any{})
	})

	// Camp ranking
	getAndPost(ev, "/GetEventCampBorderRanking/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventCampNearRanking/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetEventCampTopRanking/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})

	// Total Point Event
	getAndPost(ev, "/GetTotalPointEventCircleRanking", func(c *gin.Context) {
		WriteOK(c, emptyTotalPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetTotalPointEventFriendRanking", func(c *gin.Context) {
		WriteOK(c, emptyTotalPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetTotalPointEventNearRanking", func(c *gin.Context) {
		WriteOK(c, emptyTotalPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetTotalPointEventTopRanking", func(c *gin.Context) {
		WriteOK(c, emptyTotalPointRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetTotalPointEventInformation", func(c *gin.Context) {
		WriteOK(c, &protocol.TotalPointEventInformationResult{}, []any{}, []any{}, []any{})
	})

	// Story Event (read-only)
	getAndPost(ev, "/GetStoryEventHighScoreTopRanking/:routeId", func(c *gin.Context) {
		WriteOK(c, emptyHighScoreRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/GetStoryEventCircleMissionProgresses/:routeId", func(c *gin.Context) {
		WriteOK(c, []*protocol.StoryEventCircleMission{}, []any{}, []any{}, []any{})
	})

	// Concours / Tournament
	getAndPost(ev, "/Concours", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("concoursMasterId"), 10, 64)
		if err != nil || id <= 0 {
			writeCSError(c, http.StatusBadRequest, nil)
			return
		}
		WriteOK(c, &protocol.ConcoursInfomationResult{
			Details: []*protocol.ConcoursDetailInformationResult{},
		}, []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/TournamentQualifying/Information/:routeId", func(c *gin.Context) {
		WriteOK(c, &protocol.TournamentQualifyingInformationResult{}, []any{}, []any{}, []any{})
	})

	// Tips & stateful event actions
	ev.POST("/ReadSpecialEventTips", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Query("mSpecialEventId"), 10, 64)
		if err != nil || id <= 0 {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ev.POST("/BoxGacha/Reset/:routeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "eventBoxGachaMasterId")
		if !valid {
			WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ResetEventBoxGacha(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/BoxGacha/Roll/:routeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "eventBoxGachaDetailMasterId")
		if !valid {
			WriteFault(c, http.StatusBadRequest, 400, "invalid box gacha detail id")
			return
		}
		res, err := ems.RollEventBoxGacha(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/Camp/Select", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		eid, err := strconv.ParseInt(c.Query("eventMasterId"), 10, 64)
		camp, cerr := strconv.ParseInt(c.Query("campType"), 10, 32)
		if err != nil || cerr != nil || eid <= 0 {
			WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.SelectCamp(c.Request.Context(), p.AccountID, eid, int32(camp))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/DugongRun/:routeCourseId/Clear/:routeClearType", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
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
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.ReceivedThing{})
			return
		}
		res, err := ems.SaveDugongRunClearStatus(c.Request.Context(), p.AccountID, cid, ct)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/GrowStoryEventHighScoreBuffSetting/:routeStoryEventId/:routeBuffSettingId/:routeLevelTo", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		sid, err1 := strconv.ParseInt(c.Param("routeStoryEventId"), 10, 64)
		bid, err2 := strconv.ParseInt(c.Param("routeBuffSettingId"), 10, 64)
		lvl, err3 := strconv.ParseInt(c.Param("routeLevelTo"), 10, 32)
		if err1 != nil || err2 != nil || err3 != nil || sid <= 0 || bid <= 0 || lvl <= 0 {
			WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.GrowStoryEventHighScoreBuffSetting(c.Request.Context(), p.AccountID, sid, bid, int32(lvl))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/ReceiveStoryEventCircleMissionAllRewards/:routeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeId", "mStoryEventId")
		if !valid {
			WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ReceiveStoryEventCircleMissionAllRewards(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/ReceiveStoryEventCircleMissionReward/:routeStoryEventId/:routeRewardId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		sid, valid1 := routeQueryValid(c, "routeStoryEventId", "mStoryEventId")
		rid, valid2 := routeQueryValid(c, "routeRewardId", "receiveMStoryEventCircleMissionRewardId")
		if !valid1 || !valid2 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid story event circle mission reward ids")
			return
		}
		res, err := ems.ReceiveStoryEventCircleMissionReward(c.Request.Context(), p.AccountID, sid, rid)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/ReceiveTotalPointEventReward", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Query("mTotalPointEventId"), 10, 64)
		if err != nil || id <= 0 {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.ReceivedThing{})
			return
		}
		res, err := ems.ReceiveTotalPointEventReward(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	ev.POST("/TrialPartyEvent/EditParty", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.EditTrialPartyEventStagePartyPayload](c)
		if err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		res, err := ems.EditTrialPartyEventParty(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	// ---- NoneStoryEventsController (api/NoneStoryEvents) ----
	nse := r.Group("/api/NoneStoryEvents", reqAuth)
	nse.POST("/ReadTips/:routeEventMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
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
			writeCSError(c, service.EventMissionStatusCode(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	// ---- MissionsController (api/Missions) ----
	m := r.Group("/api/Missions", reqAuth)
	m.POST("/MissionPassReceiveRewards/:routeMissionPassId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeMissionPassId", "missionPassId")
		if !valid {
			WriteOK(c, &protocol.MissionPassRewardsResult{
				MissionPassRewards: []*protocol.ReceivedThing{},
				RewardResult:       protocol.MissionPassRewardStatus_NotReceived,
			}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.MissionPassReceiveRewards(c.Request.Context(), p.AccountID, id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/PickupActor/receiveRewards/:routeMissionMasterId/:routeDetailMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		mid, valid1 := routeQueryValid(c, "routeMissionMasterId", "mPickupCharacterMissionMasterId")
		did, valid2 := routeQueryValid(c, "routeDetailMasterId", "mPickupCharacterMissionDetailMasterId")
		if !valid1 || !valid2 {
			WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ReceivePickupCharacterMissionRewards(c.Request.Context(), p.AccountID, mid, &did)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/PickupActor/bulkReceiveRewards/:routeMissionMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		mid, valid := routeQueryValid(c, "routeMissionMasterId", "mPickupCharacterMissionMasterId")
		if !valid || c.Query("mPickupCharacterMissionMasterId") == "" {
			WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ReceivePickupCharacterMissionRewards(c.Request.Context(), p.AccountID, mid, nil)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/ExchangeMissionPoint", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		unit, err := strconv.ParseInt(c.Query("unit"), 10, 32)
		if err != nil || unit <= 0 {
			WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ExchangeMissionPoint(c.Request.Context(), p.AccountID, int32(unit))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/:routeMissionId/receiveCurrentRewards", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("routeMissionId"), 10, 64)
		qid, qerr := strconv.ParseInt(c.Query("missionId"), 10, 64)
		if err != nil || qerr != nil || id <= 0 || id != qid {
			writeCSError(c, http.StatusBadRequest, []*protocol.ReceivedThing{})
			return
		}
		res, err := ems.ReceiveMissionRewards(c.Request.Context(), p.AccountID, &id, nil, nil)
		if err != nil {
			writeCSError(c, 500, []*protocol.ReceivedThing{})
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/receiveRewards", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		catRaw := c.Query("missionCategory")
		catVal, err := strconv.ParseInt(catRaw, 10, 32)
		if catRaw == "" || err != nil || !validMissionCategory(protocol.MissionCategories(catVal)) {
			writeCSError(c, http.StatusBadRequest, []*protocol.ReceivedThing{})
			return
		}
		cat := protocol.MissionCategories(catVal)
		res, err := ems.ReceiveMissionRewards(c.Request.Context(), p.AccountID, nil, &cat, nil)
		if err != nil {
			writeCSError(c, http.StatusInternalServerError, []*protocol.ReceivedThing{})
			return
		}
		WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
}

func validMissionCategory(cat protocol.MissionCategories) bool {
	switch cat {
	case protocol.MissionCategories_Beginner,
		protocol.MissionCategories_Normal,
		protocol.MissionCategories_Limit,
		protocol.MissionCategories_Daily,
		protocol.MissionCategories_Weekly,
		protocol.MissionCategories_SiriusDay,
		protocol.MissionCategories_TheaterSirius,
		protocol.MissionCategories_TheaterEden,
		protocol.MissionCategories_TheaterGingaza,
		protocol.MissionCategories_TheaterDenki:
		return true
	default:
		return false
	}
}
