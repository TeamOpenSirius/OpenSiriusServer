package event

import (
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// Missions Routes ///////////////////

func (h *handler) registerMissionRoutes(r *gin.Engine) {
	reqAuth := auth.RequireSession(h.svc.d.DB)
	ems := h.svc
	m := r.Group("/api/Missions", reqAuth)

	m.POST("/MissionPassReceiveRewards/:routeMissionPassId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		id, valid := routeQueryValid(c, "routeMissionPassId", "missionPassId")
		if !valid {
			httpwire.WriteOK(c, &protocol.MissionPassRewardsResult{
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
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/PickupActor/receiveRewards/:routeMissionMasterId/:routeDetailMasterId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		mid, valid1 := routeQueryValid(c, "routeMissionMasterId", "mPickupCharacterMissionMasterId")
		did, valid2 := routeQueryValid(c, "routeDetailMasterId", "mPickupCharacterMissionDetailMasterId")
		if !valid1 || !valid2 {
			httpwire.WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ReceivePickupCharacterMissionRewards(c.Request.Context(), p.AccountID, mid, &did)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/PickupActor/bulkReceiveRewards/:routeMissionMasterId", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		mid, valid := routeQueryValid(c, "routeMissionMasterId", "mPickupCharacterMissionMasterId")
		if !valid || c.Query("mPickupCharacterMissionMasterId") == "" {
			httpwire.WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ReceivePickupCharacterMissionRewards(c.Request.Context(), p.AccountID, mid, nil)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/ExchangeMissionPoint", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
		if !ok {
			return
		}
		unit, err := strconv.ParseInt(c.Query("unit"), 10, 32)
		if err != nil || unit <= 0 {
			httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: false}, []any{}, []any{}, []any{})
			return
		}
		res, err := ems.ExchangeMissionPoint(c.Request.Context(), p.AccountID, int32(unit))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/:routeMissionId/receiveCurrentRewards", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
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
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
	})
	m.POST("/receiveRewards", func(c *gin.Context) {
		p, ok := httpwire.MustPrincipal(c)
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
		httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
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
