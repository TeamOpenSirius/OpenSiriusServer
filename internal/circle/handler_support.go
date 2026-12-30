package circle

import (
	"net/http"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

// registerSearchSupportRoutes registers search support routes.
func (h *Handler) registerSearchSupportRoutes(group *gin.RouterGroup) {
	group.POST("/DonateSupportCompany", h.donateSupportCompany)
	getAndPost(group, "/Search", h.searchCircles)
	getAndPost(group, "/Search/Friend", h.searchCircleFriends)
	getAndPost(group, "/Search/Inviting", h.searchCircleInviting)
	getAndPost(group, "/Search/Request", h.searchCircleRequests)
	getAndPost(group, "/RecommendUsers", h.recommendCircleUsers)
	getAndPost(group, "/SearchUser", h.searchCircleUser)
	getAndPost(group, "/Ranking/Daily", h.rankingDaily)
	getAndPost(group, "/Ranking/Weekly", h.rankingWeekly)
	getAndPost(group, "/Ranking/Monthly", h.rankingMonthly)
}

// emptySearch emptySearch implements the empty search helper.
func emptySearch(status protocol.CircleResultStatus) *protocol.CircleSearchResult {
	return &protocol.CircleSearchResult{
		Parameters:   []*protocol.CircleMemberParameters{},
		ResultStatus: status,
		CircleBanner: nil,
	}
}

// emptyRanking emptyRanking implements the empty ranking helper.
func emptyRanking() *protocol.RawRankingResult {
	return &protocol.RawRankingResult{
		RawRanking:   []*protocol.RawRanking{},
		UserProfiles: []*protocol.SharedUserProfile{},
	}
}

/////////////////// Support Donation Route ///////////////////

// donateSupportCompany donateSupportCompany implements the donate support company helper.
func (h *Handler) donateSupportCompany(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.DonateSupportLevelLimitPayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.DonateSupportCompanyResult{
			MyCircleInformation: h.service.EmptyMyCircleInfo(protocol.CircleResultStatus_RequestIllegal),
			ResultStatus:        protocol.CircleDonateSupportCompanyResult_Error,
		})
		return
	}
	settlement, err := h.service.DonateCircleSupportCompany(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.DonateSupportCompanyResult{
			MyCircleInformation: h.service.EmptyMyCircleInfo(protocol.CircleResultStatus_Error),
			ResultStatus:        protocol.CircleDonateSupportCompanyResult_Error,
		})
		return
	}
	httpwire.WriteOK(c, settlement.Result, settlement.UpdatedObjects, []any{}, []any{})
}

/////////////////// Circle Search Routes ///////////////////

// searchCircles handles searching circles.
func (h *Handler) searchCircles(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SearchCirclesForUser(c.Request.Context(), p.AccountID, c.Query("circleName"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, []*protocol.CircleInformationResult{})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// searchCircleFriends handles searching circle friends.
func (h *Handler) searchCircleFriends(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SearchCircleFriends(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			emptySearch(protocol.CircleResultStatus_Error))
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// searchCircleInviting handles searching circle inviting.
func (h *Handler) searchCircleInviting(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SearchCircleInviting(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			emptySearch(protocol.CircleResultStatus_Error))
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// searchCircleRequests handles searching circle requests.
func (h *Handler) searchCircleRequests(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SearchCircleRequests(c.Request.Context(), p.AccountID, c.Query("circleId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			emptySearch(protocol.CircleResultStatus_Error))
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// recommendCircleUsers recommendCircleUsers implements the recommend circle users helper.
func (h *Handler) recommendCircleUsers(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.RecommendCircleUsers(c.Request.Context(), p.AccountID, c.Query("circleId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			emptySearch(protocol.CircleResultStatus_Error))
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// searchCircleUser handles searching circle user.
func (h *Handler) searchCircleUser(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SearchCircleUser(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CircleSearchIdResult{
			Parameters:   nil,
			ResultStatus: protocol.CircleResultStatus_Error,
		})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

/////////////////// Circle Ranking Routes ///////////////////

// rankingDaily rankingDaily implements the ranking daily helper.
func (h *Handler) rankingDaily(c *gin.Context) {
	h.writeCircleRanking(c, CircleRankingDaily)
}

// rankingWeekly rankingWeekly implements the ranking weekly helper.
func (h *Handler) rankingWeekly(c *gin.Context) {
	h.writeCircleRanking(c, CircleRankingWeekly)
}

// rankingMonthly rankingMonthly implements the ranking monthly helper.
func (h *Handler) rankingMonthly(c *gin.Context) {
	h.writeCircleRanking(c, CircleRankingMonthly)
}

// writeCircleRanking writes circle ranking.
func (h *Handler) writeCircleRanking(c *gin.Context, period circleRankingPeriod) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.GetCircleRanking(c.Request.Context(), p.AccountID, period)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, emptyRanking())
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}
