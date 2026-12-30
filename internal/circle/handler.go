package circle

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

// Handler serves circle HTTP endpoints.
type Handler struct {
	service *Service
	hooks   Hooks
}

// RegisterRoutes mounts all Circle endpoints on r.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	handler := &Handler{service: NewService(d, hooks), hooks: hooks}
	group := r.Group("/api/Circles", auth.RequireSession(d.DB))
	handler.registerCircleRoutes(group)
	handler.registerMemberRoutes(group)
	handler.registerSearchSupportRoutes(group)
}

// registerCircleRoutes registers circle routes.
func (h *Handler) registerCircleRoutes(group *gin.RouterGroup) {
	group.GET("", h.listCircles)
	group.POST("", h.getCircle)
	group.POST("/Join", h.joinCircle)
	group.GET("/MemberInfo", h.getCircleMemberInfo)
	group.POST("/JoinPreRequest", h.joinPreRequest)
	group.POST("/ReceiveTheaterStamina", h.receiveTheaterStamina)
	group.POST("/MyCircleInfo", h.getMyCircleInfo)
	group.POST("/EditCircleBanner", h.editCircleBanner)
	group.POST("/Create", h.createCircle)
	group.POST("/Condition", h.searchCirclesByCondition)
	group.GET("/Invited", h.listInvited)
	getAndPost(group, "/GetSupportAndTheaterLevelInformation", h.getSupportAndTheaterLevelInformation)
}

/////////////////// Handler Helpers ///////////////////

// getAndPost registers the same handler for both GET and POST.
func getAndPost(group *gin.RouterGroup, path string, handler gin.HandlerFunc) {
	group.GET(path, handler)
	group.POST(path, handler)
}

// mustPrincipal extracts principal.
func mustPrincipal(c *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.GetPrincipal(c)
	if !ok {
		c.AbortWithStatus(http.StatusUnauthorized)
		return auth.Principal{}, false
	}
	return principal, true
}

// parseRouteQueryID parses route query id.
func parseRouteQueryID(c *gin.Context, routeName string, queryNames ...string) (int64, bool) {
	value, err := strconv.ParseInt(c.Param(routeName), 10, 64)
	if err != nil || value <= 0 {
		return 0, false
	}
	for _, queryName := range queryNames {
		raw := strings.TrimSpace(c.Query(queryName))
		if raw == "" {
			continue
		}
		queryValue, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || queryValue != value {
			return 0, false
		}
	}
	return value, true
}

// parseQueryBool parses query bool.
func parseQueryBool(c *gin.Context, names ...string) (value bool, present bool, valid bool) {
	for _, name := range names {
		raw := strings.TrimSpace(c.Query(name))
		if raw == "" {
			continue
		}
		value, err := strconv.ParseBool(raw)
		return value, true, err == nil
	}
	return false, false, true
}

// parseCompany parses company.
func parseCompany(raw string) (protocol.Companies, bool) {
	raw = strings.TrimSpace(raw)
	if numeric, err := strconv.ParseInt(raw, 10, 32); err == nil {
		company := protocol.Companies(numeric)
		return company, company >= protocol.Companies_Sirius && company <= protocol.Companies_Denki
	}
	switch strings.ToLower(raw) {
	case "sirius":
		return protocol.Companies_Sirius, true
	case "eden":
		return protocol.Companies_Eden, true
	case "gingaza":
		return protocol.Companies_Gingaza, true
	case "denki":
		return protocol.Companies_Denki, true
	default:
		return protocol.Companies_None, false
	}
}

// firstNonEmptyHeader returns the first non empty header.
func firstNonEmptyHeader(c *gin.Context, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(c.GetHeader(name)); value != "" {
			return value
		}
	}
	return ""
}

// writeBooleanFailure writes boolean failure.
func writeBooleanFailure(c *gin.Context, status int) {
	httpwire.WriteOKWithStatus(c, status, &protocol.BooleanResult{IsSuccess: false})
}

// writeSocialError writes social error.
func writeSocialError(c *gin.Context, err error) {
	var domainError *DomainStateError
	if errors.As(err, &domainError) {
		writeBooleanFailure(c, domainError.StatusCode)
		return
	}
	writeBooleanFailure(c, http.StatusInternalServerError)
}

// wrapUserUpdate wraps user update.
func wrapUserUpdate(user *protocol.User) []protocol.IDataObjectUnion {
	if user == nil {
		return []protocol.IDataObjectUnion{}
	}
	return []protocol.IDataObjectUnion{{Key: 0, Value: user}}
}

// writeCircleResultWithUserUpdate writes circle result with user update.
func (h *Handler) writeCircleResultWithUserUpdate(
	c *gin.Context,
	accountID int64,
	result *protocol.CircleResult,
) {
	updates := []protocol.IDataObjectUnion{}
	if result != nil && (result.ResultStatus == protocol.CircleResultStatus_ResignationSuccess ||
		result.ResultStatus == protocol.CircleResultStatus_ReleaseSuccess ||
		result.ResultStatus == protocol.CircleResultStatus_ApproveSuccess) {
		if h.hooks.GetCurrentUser == nil {
			writeBooleanFailure(c, http.StatusInternalServerError)
			return
		}
		user, err := h.hooks.GetCurrentUser(c.Request.Context(), accountID)
		if err != nil {
			writeBooleanFailure(c, http.StatusInternalServerError)
			return
		}
		updates = wrapUserUpdate(user)
	}
	httpwire.WriteOK(c, result, updates, []any{}, []any{})
}

/////////////////// Core Circle Routes ///////////////////

// listCircles handles listing circles.
func (h *Handler) listCircles(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.ListCirclesForUser(c.Request.Context(), p.AccountID, 20)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, []*protocol.CircleInformationResult{})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// getCircle handles fetching circle.
func (h *Handler) getCircle(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	circleID := strings.TrimSpace(c.Query("circleId"))
	if circleID == "" {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			h.service.EmptyCircleInfo(protocol.CircleResultStatus_RequestIllegal))
		return
	}
	result, err := h.service.GetCircleByIDForUser(c.Request.Context(), p.AccountID, circleID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			h.service.EmptyCircleInfo(protocol.CircleResultStatus_Error))
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// joinCircle handles joining circle.
func (h *Handler) joinCircle(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.JoinCircle(c.Request.Context(), p.AccountID, c.Query("circleId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	updates := []protocol.IDataObjectUnion{}
	if result.ResultStatus == protocol.CircleResultStatus_JoinSuccess {
		if h.hooks.GetCurrentUser == nil {
			httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		user, err := h.hooks.GetCurrentUser(c.Request.Context(), p.AccountID)
		if err != nil {
			httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		updates = wrapUserUpdate(user)
	}
	httpwire.WriteOK(c, result, updates, []any{}, []any{})
}

// getCircleMemberInfo handles fetching circle member info.
func (h *Handler) getCircleMemberInfo(c *gin.Context) {
	if _, ok := httpwire.MustPrincipal(c); !ok {
		return
	}
	circleID := strings.TrimSpace(c.Query("circleId"))
	if circleID == "" {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.CircleMemberInfoResult{
			Parameters:   []*protocol.CircleMemberInfoParameters{},
			ResultStatus: protocol.CircleResultStatus_RequestIllegal,
		})
		return
	}
	result, err := h.service.GetCircleMemberInfo(c.Request.Context(), circleID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CircleMemberInfoResult{
			Parameters:   []*protocol.CircleMemberInfoParameters{},
			ResultStatus: protocol.CircleResultStatus_Error,
		})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// joinPreRequest handles joining pre request.
func (h *Handler) joinPreRequest(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.JoinPreRequest(c.Request.Context(), p.AccountID, c.Query("circleId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// receiveTheaterStamina handles receiving theater stamina.
func (h *Handler) receiveTheaterStamina(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, updates, err := h.service.ReceiveCircleTheaterStamina(
		c.Request.Context(),
		p.AccountID,
		firstNonEmptyHeader(c, "X-Request-Id", "X-Correlation-Id", "X-Operation-Id", "X-Request-Sequence"),
	)
	if err != nil {
		writeBooleanFailure(c, http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, result, updates, []any{}, []any{})
}

// getMyCircleInfo handles fetching my circle info.
func (h *Handler) getMyCircleInfo(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.GetMyCircleInfo(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			h.service.EmptyMyCircleInfo(protocol.CircleResultStatus_Error))
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// editCircleBanner handles editing circle banner.
func (h *Handler) editCircleBanner(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.BannerPayload](c)
	if err != nil {
		writeBooleanFailure(c, http.StatusBadRequest)
		return
	}
	result, err := h.service.EditCircleBanner(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// createCircle handles creating circle.
func (h *Handler) createCircle(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.CreateCircleResult{
			ResultStatus:   protocol.CircleResultStatus_RequestIllegal,
			CircleHashedId: "",
		})
		return
	}
	result, missionUpdates, missionEffects, err := h.service.CreateCircleWithRequestIDAndMissionState(
		c.Request.Context(),
		p.AccountID,
		payload,
		firstNonEmptyHeader(
			c,
			"X-Request-Id",
			"X-Correlation-Id",
			"X-Operation-Id",
			"X-Request-Sequence",
		),
	)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CreateCircleResult{
			ResultStatus:   protocol.CircleResultStatus_Error,
			CircleHashedId: "",
		})
		return
	}
	updates := []protocol.IDataObjectUnion{}
	if result.ResultStatus == protocol.CircleResultStatus_CreateSuccess {
		if h.hooks.GetCurrentUser == nil {
			httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CreateCircleResult{
				ResultStatus:   protocol.CircleResultStatus_Error,
				CircleHashedId: "",
			})
			return
		}
		user, err := h.hooks.GetCurrentUser(c.Request.Context(), p.AccountID)
		if err != nil {
			httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CreateCircleResult{
				ResultStatus:   protocol.CircleResultStatus_Error,
				CircleHashedId: "",
			})
			return
		}
		updates = wrapUserUpdate(user)
	}
	updates = append(updates, missionUpdates...)
	httpwire.WriteOK(c, result, updates, []any{}, missionEffects)
}

// searchCirclesByCondition handles searching circles by condition.
func (h *Handler) searchCirclesByCondition(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.CircleInformationResult{})
		return
	}
	result, err := h.service.SearchCirclesByCondition(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		var domainError *DomainStateError
		if errors.As(err, &domainError) && domainError.StatusCode == http.StatusBadRequest {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.CircleInformationResult{})
			return
		}
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, []*protocol.CircleInformationResult{})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// listInvited handles listing invited.
func (h *Handler) listInvited(c *gin.Context) {
	httpwire.WriteOK(c, []*protocol.CircleInformationResult{}, []any{}, []any{}, []any{})
}

// getSupportAndTheaterLevelInformation handles fetching support and theater level information.
func (h *Handler) getSupportAndTheaterLevelInformation(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	info, err := h.service.GetMyCircleInfo(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			h.service.EmptySupportCompanyInformation())
		return
	}
	support := h.service.EmptySupportCompanyInformation()
	if info != nil && info.SupportCompanyInformation != nil {
		support = info.SupportCompanyInformation
	}
	httpwire.WriteOKCompressed(c, support, []any{}, []any{}, []any{}, true, false)
}
