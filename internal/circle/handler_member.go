package circle

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

// registerMemberRoutes registers member routes.
func (h *Handler) registerMemberRoutes(group *gin.RouterGroup) {
	group.POST("/SendInvite", h.sendCircleInvite)
	group.POST("/ApproveInvite/:inviteId", h.approveCircleInvite)
	group.POST("/CancelInvite/:inviteId", h.cancelCircleInvite)
	group.POST("/RejectInvite/:inviteId", h.rejectCircleInvite)
	group.POST("/JoinRequest", h.sendCircleJoinRequest)
	group.POST("/ApproveRequest/:requestId", h.approveCircleJoinRequest)
	group.POST("/RejectRequest/:requestId", h.rejectCircleJoinRequest)
	group.POST("/Expulsion", h.expelCircleMember)
	group.POST("/Resignation", h.resignCircle)
	group.POST("/Release", h.releaseCircle)
	group.POST("/AuthorityChange", h.changeCircleAuthority)
	group.POST("/Edit", h.editCircle)
	group.POST("/SetIsPublishRanking/:isPublishRanking", h.setCirclePublishRanking)
	group.POST("/SetSupportCompany/:company", h.setCircleSupportCompany)
	group.POST("/SetVisibleActivityLog", h.setVisibleActivityLog)
	group.POST("/SetVisibleActivityLog/:routeIsPublicActivityLog", h.setVisibleActivityLog)
}

/////////////////// Circle Invitation and Request Routes ///////////////////

// sendCircleInvite handles sending circle invite.
func (h *Handler) sendCircleInvite(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SendCircleInvite(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CircleInviteResult{
			ResultStatus: protocol.CircleResultStatus_Error,
		})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// approveCircleInvite handles approving circle invite.
func (h *Handler) approveCircleInvite(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	inviteID, valid := parseRouteQueryID(c, "inviteId", "inviteId")
	if !valid {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
		return
	}
	result, err := h.service.ApproveCircleInvite(c.Request.Context(), p.AccountID, inviteID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

// cancelCircleInvite handles cancelling circle invite.
func (h *Handler) cancelCircleInvite(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	inviteID, valid := parseRouteQueryID(c, "inviteId", "inviteId")
	if !valid {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
		return
	}
	result, err := h.service.CancelCircleInvite(c.Request.Context(), p.AccountID, inviteID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

// rejectCircleInvite rejectCircleInvite implements the reject circle invite helper.
func (h *Handler) rejectCircleInvite(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	inviteID, valid := parseRouteQueryID(c, "inviteId", "inviteId")
	if !valid {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
		return
	}
	result, err := h.service.RejectCircleInvite(c.Request.Context(), p.AccountID, inviteID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

// sendCircleJoinRequest handles sending circle join request.
func (h *Handler) sendCircleJoinRequest(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SendCircleJoinRequest(c.Request.Context(), p.AccountID, c.Query("circleId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

// approveCircleJoinRequest handles approving circle join request.
func (h *Handler) approveCircleJoinRequest(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	requestID, valid := parseRouteQueryID(c, "requestId", "requestId")
	if !valid {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
		return
	}
	result, err := h.service.ApproveCircleJoinRequest(c.Request.Context(), p.AccountID, requestID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

// rejectCircleJoinRequest rejectCircleJoinRequest implements the reject circle join request helper.
func (h *Handler) rejectCircleJoinRequest(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	requestID, valid := parseRouteQueryID(c, "requestId", "requestId", "requstId")
	if !valid {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
		return
	}
	result, err := h.service.RejectCircleJoinRequest(c.Request.Context(), p.AccountID, requestID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

/////////////////// Circle Membership and Edit Routes ///////////////////

// expelCircleMember expelCircleMember implements the expel circle member helper.
func (h *Handler) expelCircleMember(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.ExpelCircleMember(
		c.Request.Context(), p.AccountID, c.Query("circleId"), c.Query("expulsionUserId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

// resignCircle resignCircle implements the resign circle helper.
func (h *Handler) resignCircle(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.ResignCircle(c.Request.Context(), p.AccountID, c.Query("circleId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

// releaseCircle releaseCircle implements the release circle helper.
func (h *Handler) releaseCircle(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.ReleaseCircle(c.Request.Context(), p.AccountID, c.Query("circleId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	h.writeCircleResultWithUserUpdate(c, p.AccountID, result)
}

// changeCircleAuthority changes circle authority.
func (h *Handler) changeCircleAuthority(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.CircleAuthorityChangePayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleAuthorityResult{ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound})
		return
	}
	result, err := h.service.ChangeCircleAuthority(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleAuthorityResult{ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// editCircle handles editing circle.
func (h *Handler) editCircle(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_InvalidParameter})
		return
	}
	result, err := h.service.EditCircle(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// setCirclePublishRanking handles setting circle publish ranking.
func (h *Handler) setCirclePublishRanking(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	routeValue, err := strconv.ParseBool(c.Param("isPublishRanking"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
		return
	}
	value := routeValue
	if queryValue, present, valid := parseQueryBool(c, "IsPublishRanking", "isPublishRanking"); present {
		if !valid {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
		value = queryValue
	}
	result, err := h.service.SetCirclePublishRanking(c.Request.Context(), p.AccountID, value)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// setCircleSupportCompany handles setting circle support company.
func (h *Handler) setCircleSupportCompany(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	company, valid := parseCompany(c.Param("company"))
	if !valid {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
		return
	}
	if rawQuery := strings.TrimSpace(c.Query("company")); rawQuery != "" {
		queryCompany, err := strconv.ParseInt(rawQuery, 10, 32)
		if err != nil || protocol.Companies(queryCompany) != company ||
			company < protocol.Companies_Sirius || company > protocol.Companies_Denki {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
	}
	result, err := h.service.SetCircleSupportCompany(c.Request.Context(), p.AccountID, company)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// setVisibleActivityLog handles setting visible activity log.
func (h *Handler) setVisibleActivityLog(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	var (
		value   bool
		present bool
	)
	if raw := strings.TrimSpace(c.Param("routeIsPublicActivityLog")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeBooleanFailure(c, http.StatusBadRequest)
			return
		}
		value, present = parsed, true
	} else {
		parsed, found, valid := parseQueryBool(c, "isPublicActivityLog")
		if !valid {
			writeBooleanFailure(c, http.StatusBadRequest)
			return
		}
		value, present = parsed, found
	}
	if !present {
		writeBooleanFailure(c, http.StatusBadRequest)
		return
	}
	result, err := h.service.SetCircleVisibleActivityLog(c.Request.Context(), p.AccountID, value)
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}
