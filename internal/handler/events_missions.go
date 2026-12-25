package handler

import (
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterEventsMissionsRoutes registers Events, NoneStoryEvents, and Missions endpoints.
func RegisterEventsMissionsRoutes(r *gin.Engine, svc *service.Container) {
	reqAuth := auth.RequireSession(svc.DB)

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
	getAndPost := func(grp *gin.RouterGroup, path string, h gin.HandlerFunc) {
		grp.GET(path, h)
		grp.POST(path, h)
	}

	// ---- EventsController (api/Events) ----
	ev := r.Group("/api/Events", reqAuth)

	ev.POST("/ReadTips/:routeStoryEventMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeStoryEventMasterId", "mStoryEventId")
		if !valid {
			WriteFault(c, http.StatusBadRequest, 400, "invalid story event id")
			return
		}
		_ = svc.MarkEventTipsRead(c.Request.Context(), p.AccountID, "story_event_tips", id)
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	ev.POST("/GetStoryEventMyRanking/:routeStoryEventMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		if _, valid := routeQueryValid(c, "routeStoryEventMasterId", "mStoryEventId"); !valid {
			WriteFault(c, http.StatusBadRequest, 400, "invalid story event id")
			return
		}
		WriteOK(c, &protocol.RawRanking{UserId: strconv.FormatInt(p.PublicUserID, 10)}, []any{}, []any{}, []any{})
	})

	ev.POST("/GetStoryEventFriendRanking", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventCircleRanking", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventBorderRanking/:mStoryEventId", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventNearRanking/:mStoryEventId", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetStoryEventTopRanking/:mStoryEventId", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetEventTopRanking", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.POST("/GetEventNearRanking", func(c *gin.Context) {
		WriteOK(c, emptyRawRanking(), []any{}, []any{}, []any{})
	})
	ev.GET("/GetEventCampMyRanking/:routeEventMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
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
		WriteOK(c, &protocol.CharacterPointEventInformationResult{}, []any{}, []any{}, []any{})
	})
	ev.POST("/CharacterPoint/ReadTips/:routeId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, _ := strconv.ParseInt(c.Param("routeId"), 10, 64)
		_ = svc.MarkEventTipsRead(c.Request.Context(), p.AccountID, "char_point_event_tips", id)
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ev.POST("/CharacterPoint/SetCharacter/:routeEventId/:routeCharacterBaseId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		eid := c.Param("routeEventId")
		cid, _ := strconv.ParseInt(c.Param("routeCharacterBaseId"), 10, 64)
		_ = svc.SaveEventState(c.Request.Context(), p.AccountID, "char_point_event_char", eid, cid, map[string]any{"character_base_master_id": cid})
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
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
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
	ev.POST("/CircleEvent/ResetMissionCount/:routeId", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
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
		WriteOK(c, &protocol.RawRanking{UserId: strconv.FormatInt(p.PublicUserID, 10)}, []any{}, []any{}, []any{})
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
		WriteOK(c, &protocol.ConcoursInfomationResult{
			Details: []*protocol.ConcoursDetailInformationResult{},
		}, []any{}, []any{}, []any{})
	})
	getAndPost(ev, "/TournamentQualifying/Information/:routeId", func(c *gin.Context) {
		WriteOK(c, &protocol.TournamentQualifyingInformationResult{}, []any{}, []any{}, []any{})
	})

	// Tips & stateful event actions
	ev.POST("/ReadSpecialEventTips", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ev.POST("/BoxGacha/Reset/:routeId", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ev.POST("/BoxGacha/Roll/:routeId", func(c *gin.Context) {
		WriteOK(c, &protocol.EventBoxGachaRollResult{
			ReceivedThings:                      []*protocol.ReceivedThing{},
			DrawnEventBoxGachaBoxThingMasterIds: []int64{},
		}, []any{}, []any{}, []any{})
	})
	ev.POST("/Camp/Select", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		eid := c.Query("eventMasterId")
		camp, _ := strconv.Atoi(c.Query("campType"))
		_ = svc.SaveEventState(c.Request.Context(), p.AccountID, "event_camp", eid, 0, map[string]any{"camp_type": camp})
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ev.POST("/DugongRun/:routeCourseId/Clear/:routeClearType", func(c *gin.Context) {
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
	ev.POST("/GrowStoryEventHighScoreBuffSetting/:routeStoryEventId/:routeBuffSettingId/:routeLevelTo", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ev.POST("/ReceiveStoryEventCircleMissionAllRewards/:routeId", func(c *gin.Context) {
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
	ev.POST("/ReceiveStoryEventCircleMissionReward/:routeStoryEventId/:routeRewardId", func(c *gin.Context) {
		WriteOK(c, &protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
	ev.POST("/ReceiveTotalPointEventReward", func(c *gin.Context) {
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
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
		_ = svc.SaveEventState(c.Request.Context(), p.AccountID, "trial_party_event", strconv.FormatInt(payload.TrialPartyEventStageMasterId, 10), payload.TrialPartyEventStageMasterId, payload)
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	// ---- NoneStoryEventsController (api/NoneStoryEvents) ----
	nse := r.Group("/api/NoneStoryEvents", reqAuth)
	nse.POST("/ReadTips/:routeEventMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeEventMasterId", "mEventId")
		if !valid {
			WriteFault(c, http.StatusBadRequest, 400, "invalid event id")
			return
		}
		_ = svc.MarkEventTipsRead(c.Request.Context(), p.AccountID, "none_story_event_tips", id)
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	// ---- MissionsController (api/Missions) ----
	m := r.Group("/api/Missions", reqAuth)
	m.POST("/MissionPassReceiveRewards/:routeMissionPassId", func(c *gin.Context) {
		WriteOK(c, &protocol.MissionPassRewardsResult{
			MissionPassRewards: []*protocol.ReceivedThing{},
			RewardResult:       protocol.MissionPassRewardStatus_ReceiveSuccess,
		}, []any{}, []any{}, []any{})
	})
	m.POST("/PickupActor/receiveRewards/:routeMissionMasterId/:routeDetailMasterId", func(c *gin.Context) {
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
	m.POST("/PickupActor/bulkReceiveRewards/:routeMissionMasterId", func(c *gin.Context) {
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
	m.POST("/ExchangeMissionPoint", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	m.POST("/:routeMissionId/receiveCurrentRewards", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeMissionId", "missionId")
		if !valid {
			WriteFault(c, http.StatusBadRequest, 400, "invalid missionId")
			return
		}
		rewards, err := svc.ReceiveMissionRewards(c.Request.Context(), p.AccountID, []int64{id})
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, rewards, []any{}, []any{}, []any{})
	})
	m.POST("/receiveRewards", func(c *gin.Context) {
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
}
