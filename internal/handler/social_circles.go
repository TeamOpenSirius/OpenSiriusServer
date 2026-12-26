package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterSocialCirclesRoutes registers Circles, Friends, FriendInvitation, ReceivedRequest, and SendingRequest endpoints.
func RegisterSocialCirclesRoutes(r *gin.Engine, svc *service.Container) {
	reqAuth := auth.RequireSession(svc.DB)
	accountSvc := service.NewAccountService(svc)

	getAndPost := func(grp *gin.RouterGroup, path string, h gin.HandlerFunc) {
		grp.GET(path, h)
		grp.POST(path, h)
	}
	emptySearch := func(status protocol.CircleResultStatus) *protocol.CircleSearchResult {
		return &protocol.CircleSearchResult{
			Parameters:   []*protocol.CircleMemberParameters{},
			ResultStatus: status,
			CircleBanner: nil,
		}
	}
	emptyRanking := func() *protocol.RawRankingResult {
		return &protocol.RawRankingResult{
			RawRanking:   []*protocol.RawRanking{},
			UserProfiles: []*protocol.SharedUserProfile{},
		}
	}
	writeBooleanFailure := func(c *gin.Context, status int) {
		WriteOKWithStatus(c, status, &protocol.BooleanResult{IsSuccess: false})
	}
	wrapUserUpdate := func(user *protocol.User) []protocol.IDataObjectUnion {
		if user == nil {
			return []protocol.IDataObjectUnion{}
		}
		return []protocol.IDataObjectUnion{{Key: 0, Value: user}}
	}
	wrapUserBlockDelete := func(targetID int64) []protocol.IDataObjectUnion {
		return []protocol.IDataObjectUnion{{
			Key: 188,
			Value: &protocol.UserBlock{
				Id:          targetID,
				BlockUserId: strconv.FormatInt(targetID, 10),
			},
		}}
	}
	withCircleResultUserUpdate := func(result *protocol.CircleResult) bool {
		return result != nil && (result.ResultStatus == protocol.CircleResultStatus_ResignationSuccess ||
			result.ResultStatus == protocol.CircleResultStatus_ReleaseSuccess ||
			result.ResultStatus == protocol.CircleResultStatus_ApproveSuccess)
	}
	writeCircleResultWithUserUpdate := func(c *gin.Context, accountID int64, result *protocol.CircleResult) {
		updates := []protocol.IDataObjectUnion{}
		if withCircleResultUserUpdate(result) {
			user, err := accountSvc.GetCurrentUser(c.Request.Context(), accountID)
			if err != nil {
				writeBooleanFailure(c, http.StatusInternalServerError)
				return
			}
			updates = wrapUserUpdate(user)
		}
		WriteOK(c, result, updates, []any{}, []any{})
	}
	writeSocialError := func(c *gin.Context, err error) {
		var domainError *service.DomainStateError
		if errors.As(err, &domainError) {
			writeBooleanFailure(c, domainError.StatusCode)
			return
		}
		writeBooleanFailure(c, http.StatusInternalServerError)
	}
	parseRouteQueryID := func(c *gin.Context, routeName string, queryNames ...string) (int64, bool) {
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
	parseQueryBool := func(c *gin.Context, names ...string) (value bool, present bool, valid bool) {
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
	parseCompany := func(raw string) (protocol.Companies, bool) {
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

	// ---- CirclesController (api/Circles) ----
	ci := r.Group("/api/Circles", reqAuth)
	ci.GET("", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.ListCirclesForUser(c.Request.Context(), p.AccountID, 20)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, []*protocol.CircleInformationResult{})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		circleID := strings.TrimSpace(c.Query("circleId"))
		if circleID == "" {
			WriteOKWithStatus(c, http.StatusBadRequest,
				svc.EmptyCircleInfo(protocol.CircleResultStatus_RequestIllegal))
			return
		}
		result, err := svc.GetCircleByIDForUser(c.Request.Context(), p.AccountID, circleID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				svc.EmptyCircleInfo(protocol.CircleResultStatus_Error))
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/Join", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.JoinCircle(c.Request.Context(), p.AccountID, c.Query("circleId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		updates := []protocol.IDataObjectUnion{}
		if result.ResultStatus == protocol.CircleResultStatus_JoinSuccess {
			user, err := accountSvc.GetCurrentUser(c.Request.Context(), p.AccountID)
			if err != nil {
				WriteOKWithStatus(c, http.StatusInternalServerError,
					&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
				return
			}
			updates = wrapUserUpdate(user)
		}
		WriteOK(c, result, updates, []any{}, []any{})
	})
	ci.GET("/MemberInfo", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		circleID := strings.TrimSpace(c.Query("circleId"))
		if circleID == "" {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.CircleMemberInfoResult{
				Parameters:   []*protocol.CircleMemberInfoParameters{},
				ResultStatus: protocol.CircleResultStatus_RequestIllegal,
			})
			return
		}
		_ = p
		result, err := svc.GetCircleMemberInfo(c.Request.Context(), circleID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CircleMemberInfoResult{
				Parameters:   []*protocol.CircleMemberInfoParameters{},
				ResultStatus: protocol.CircleResultStatus_Error,
			})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/JoinPreRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.JoinPreRequest(c.Request.Context(), p.AccountID, c.Query("circleId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/ReceiveTheaterStamina", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, updates, err := svc.ReceiveCircleTheaterStamina(
			c.Request.Context(),
			p.AccountID,
			firstNonEmptyHeader(c, "X-Request-Id", "X-Correlation-Id", "X-Operation-Id", "X-Request-Sequence"),
		)
		if err != nil {
			writeBooleanFailure(c, http.StatusInternalServerError)
			return
		}
		WriteOK(c, result, updates, []any{}, []any{})
	})
	ci.POST("/MyCircleInfo", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.GetMyCircleInfo(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				svc.EmptyMyCircleInfo(protocol.CircleResultStatus_Error))
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/EditCircleBanner", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.BannerPayload](c)
		if err != nil {
			writeBooleanFailure(c, http.StatusBadRequest)
			return
		}
		result, err := svc.EditCircleBanner(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/Create", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.CreateCircleResult{
				ResultStatus:   protocol.CircleResultStatus_RequestIllegal,
				CircleHashedId: "",
			})
			return
		}
		result, missionUpdates, missionEffects, err := svc.CreateCircleWithRequestIDAndMissionState(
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
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CreateCircleResult{
				ResultStatus:   protocol.CircleResultStatus_Error,
				CircleHashedId: "",
			})
			return
		}
		updates := []protocol.IDataObjectUnion{}
		if result.ResultStatus == protocol.CircleResultStatus_CreateSuccess {
			user, err := accountSvc.GetCurrentUser(c.Request.Context(), p.AccountID)
			if err != nil {
				WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CreateCircleResult{
					ResultStatus:   protocol.CircleResultStatus_Error,
					CircleHashedId: "",
				})
				return
			}
			updates = wrapUserUpdate(user)
		}
		updates = append(updates, missionUpdates...)
		WriteOK(c, result, updates, []any{}, missionEffects)
	})
	ci.POST("/Condition", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.CircleInformationResult{})
			return
		}
		result, err := svc.SearchCirclesByCondition(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			var domainError *service.DomainStateError
			if errors.As(err, &domainError) && domainError.StatusCode == http.StatusBadRequest {
				WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.CircleInformationResult{})
				return
			}
			WriteOKWithStatus(c, http.StatusInternalServerError, []*protocol.CircleInformationResult{})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.GET("/Invited", func(c *gin.Context) {
		WriteOK(c, []*protocol.CircleInformationResult{}, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/GetSupportAndTheaterLevelInformation", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		info, err := svc.GetMyCircleInfo(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				svc.EmptySupportCompanyInformation())
			return
		}
		support := svc.EmptySupportCompanyInformation()
		if info != nil && info.SupportCompanyInformation != nil {
			support = info.SupportCompanyInformation
		}
		WriteOKCompressed(c, support, []any{}, []any{}, []any{}, true, false)
	})
	ci.POST("/SendInvite", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SendCircleInvite(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CircleInviteResult{
				ResultStatus: protocol.CircleResultStatus_Error,
			})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/ApproveInvite/:inviteId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		inviteID, valid := parseRouteQueryID(c, "inviteId", "inviteId")
		if !valid {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
		result, err := svc.ApproveCircleInvite(c.Request.Context(), p.AccountID, inviteID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/CancelInvite/:inviteId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		inviteID, valid := parseRouteQueryID(c, "inviteId", "inviteId")
		if !valid {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
		result, err := svc.CancelCircleInvite(c.Request.Context(), p.AccountID, inviteID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/RejectInvite/:inviteId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		inviteID, valid := parseRouteQueryID(c, "inviteId", "inviteId")
		if !valid {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
		result, err := svc.RejectCircleInvite(c.Request.Context(), p.AccountID, inviteID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/JoinRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SendCircleJoinRequest(c.Request.Context(), p.AccountID, c.Query("circleId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/ApproveRequest/:requestId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		requestID, valid := parseRouteQueryID(c, "requestId", "requestId")
		if !valid {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
		result, err := svc.ApproveCircleJoinRequest(c.Request.Context(), p.AccountID, requestID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/RejectRequest/:requestId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		requestID, valid := parseRouteQueryID(c, "requestId", "requestId", "requstId")
		if !valid {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
		result, err := svc.RejectCircleJoinRequest(c.Request.Context(), p.AccountID, requestID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/Expulsion", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.ExpelCircleMember(
			c.Request.Context(), p.AccountID, c.Query("circleId"), c.Query("expulsionUserId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/Resignation", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.ResignCircle(c.Request.Context(), p.AccountID, c.Query("circleId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/Release", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.ReleaseCircle(c.Request.Context(), p.AccountID, c.Query("circleId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		writeCircleResultWithUserUpdate(c, p.AccountID, result)
	})
	ci.POST("/AuthorityChange", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.CircleAuthorityChangePayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleAuthorityResult{ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound})
			return
		}
		result, err := svc.ChangeCircleAuthority(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleAuthorityResult{ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/Edit", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_InvalidParameter})
			return
		}
		result, err := svc.EditCircle(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/SetIsPublishRanking/:isPublishRanking", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		routeValue, err := strconv.ParseBool(c.Param("isPublishRanking"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
		value := routeValue
		if queryValue, present, valid := parseQueryBool(c, "IsPublishRanking", "isPublishRanking"); present {
			if !valid {
				WriteOKWithStatus(c, http.StatusBadRequest,
					&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
				return
			}
			value = queryValue
		}
		result, err := svc.SetCirclePublishRanking(c.Request.Context(), p.AccountID, value)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	ci.POST("/SetSupportCompany/:company", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		company, valid := parseCompany(c.Param("company"))
		if !valid {
			WriteOKWithStatus(c, http.StatusBadRequest,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
			return
		}
		if rawQuery := strings.TrimSpace(c.Query("company")); rawQuery != "" {
			queryCompany, err := strconv.ParseInt(rawQuery, 10, 32)
			if err != nil || protocol.Companies(queryCompany) != company ||
				company < protocol.Companies_Sirius || company > protocol.Companies_Denki {
				WriteOKWithStatus(c, http.StatusBadRequest,
					&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestIllegal})
				return
			}
		}
		result, err := svc.SetCircleSupportCompany(c.Request.Context(), p.AccountID, company)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_Error})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	setVisibleActivityLog := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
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
		result, err := svc.SetCircleVisibleActivityLog(c.Request.Context(), p.AccountID, value)
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	}
	ci.POST("/SetVisibleActivityLog", setVisibleActivityLog)
	ci.POST("/SetVisibleActivityLog/:routeIsPublicActivityLog", setVisibleActivityLog)
	ci.POST("/DonateSupportCompany", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.DonateSupportLevelLimitPayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.DonateSupportCompanyResult{
				MyCircleInformation: svc.EmptyMyCircleInfo(protocol.CircleResultStatus_RequestIllegal),
				ResultStatus:        protocol.CircleDonateSupportCompanyResult_Error,
			})
			return
		}
		settlement, err := svc.DonateCircleSupportCompany(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.DonateSupportCompanyResult{
				MyCircleInformation: svc.EmptyMyCircleInfo(protocol.CircleResultStatus_Error),
				ResultStatus:        protocol.CircleDonateSupportCompanyResult_Error,
			})
			return
		}
		WriteOK(c, settlement.Result, settlement.UpdatedObjects, []any{}, []any{})
	})
	getAndPost(ci, "/Search", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SearchCirclesForUser(c.Request.Context(), p.AccountID, c.Query("circleName"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, []*protocol.CircleInformationResult{})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Search/Friend", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SearchCircleFriends(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				emptySearch(protocol.CircleResultStatus_Error))
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Search/Inviting", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SearchCircleInviting(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				emptySearch(protocol.CircleResultStatus_Error))
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Search/Request", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SearchCircleRequests(c.Request.Context(), p.AccountID, c.Query("circleId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				emptySearch(protocol.CircleResultStatus_Error))
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/RecommendUsers", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.RecommendCircleUsers(c.Request.Context(), p.AccountID, c.Query("circleId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				emptySearch(protocol.CircleResultStatus_Error))
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/SearchUser", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SearchCircleUser(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.CircleSearchIdResult{
				Parameters:   nil,
				ResultStatus: protocol.CircleResultStatus_Error,
			})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Ranking/Daily", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.GetCircleRanking(c.Request.Context(), p.AccountID, service.CircleRankingDaily)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, emptyRanking())
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Ranking/Weekly", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.GetCircleRanking(c.Request.Context(), p.AccountID, service.CircleRankingWeekly)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, emptyRanking())
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Ranking/Monthly", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.GetCircleRanking(c.Request.Context(), p.AccountID, service.CircleRankingMonthly)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, emptyRanking())
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})

	// ---- FriendsController (api/Friends) ----
	fr := r.Group("/api/Friends", reqAuth)
	fr.GET("", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		list, err := svc.ListFriends(c.Request.Context(), p.AccountID, service.FriendshipStatusAccepted)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.FriendListResult{
				Results:            []*protocol.FriendResult{},
				CurrentFriendCount: 0,
			})
			return
		}
		WriteOKCompressed(c, &protocol.FriendListResult{
			Results:            list,
			CurrentFriendCount: int32(len(list)),
		}, []any{}, []any{}, []any{}, true, false)
	})
	fr.GET("/BlockUsers", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		list, err := svc.ListBlockedFriends(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.BlockListResult{Results: []*protocol.FriendResult{}})
			return
		}
		WriteOK(c, &protocol.BlockListResult{Results: list}, []any{}, []any{}, []any{})
	})
	fr.POST("/SetFavorite", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.FriendFavoritePayload](c)
		if err != nil {
			writeBooleanFailure(c, http.StatusBadRequest)
			return
		}
		success, err := svc.SetFriendFavorite(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})
	fr.POST("/Search", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SearchFriend(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			var domainError *service.DomainStateError
			status := http.StatusInternalServerError
			if errors.As(err, &domainError) {
				status = domainError.StatusCode
			}
			WriteOKWithStatus(c, status, &protocol.FriendSearchResult{
				ResultStatus: protocol.FriendSearchResultStatus_None,
			})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	fr.POST("/RemoveFriend", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		success, err := svc.RemoveFriend(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})
	fr.POST("/BlockUser", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		success, err := svc.BlockFriend(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})
	fr.POST("/RemoveBlockUser", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		targetUserID := strings.TrimSpace(c.Query("targetUserId"))
		success, err := svc.UnblockFriend(c.Request.Context(), p.AccountID, targetUserID)
		if err != nil {
			writeSocialError(c, err)
			return
		}
		deletes := []protocol.IDataObjectUnion{}
		if success {
			if targetID, parseErr := strconv.ParseInt(targetUserID, 10, 64); parseErr == nil && targetID > 0 {
				deletes = wrapUserBlockDelete(targetID)
			}
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, deletes, []any{})
	})
	fr.POST("/CancelRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		success, err := svc.CancelFriendRequest(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})
	fr.POST("/SendRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.SendFriendRequest(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			var domainError *service.DomainStateError
			status := http.StatusInternalServerError
			if errors.As(err, &domainError) {
				status = domainError.StatusCode
			}
			WriteOKWithStatus(c, status, &protocol.FriendRequestResult{
				ResultStatus: protocol.FriendRequestResultStatus_DataNotFound,
			})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	fr.POST("/DenyRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		success, err := svc.DenyFriendRequest(c.Request.Context(), p.AccountID, c.Query("fromUserId"))
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
	})
	fr.POST("/AcceptRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.AcceptFriendRequest(c.Request.Context(), p.AccountID, c.Query("fromUserId"))
		if err != nil {
			var domainError *service.DomainStateError
			status := http.StatusInternalServerError
			if errors.As(err, &domainError) {
				status = domainError.StatusCode
			}
			WriteOKWithStatus(c, status, &protocol.FriendAcceptResult{
				ResultStatus: protocol.FriendAcceptResultStatus_Canceled,
			})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})

	// ---- FriendInvitationController (api/FriendInvitation) ----
	fi := r.Group("/api/FriendInvitation", reqAuth)
	fi.POST("/Input", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.InputFriendInvitation(c.Request.Context(), p.AccountID, c.Query("invitationCode"))
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, result.Result, result.UpdatedObjects, []any{}, []any{})
	})
	fi.POST("/Receive", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.FriendInvitationMissionPayload](c)
		if err != nil || payload.FriendInvitationMissionMasterIds == nil {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.ReceivedThing{})
			return
		}
		rewards, updates, err := svc.ReceiveFriendInvitationRewards(
			c.Request.Context(), p.AccountID, payload.FriendInvitationMissionMasterIds)
		if err != nil {
			var domainError *service.DomainStateError
			status := http.StatusInternalServerError
			if errors.As(err, &domainError) {
				status = domainError.StatusCode
			}
			WriteOKWithStatus(c, status, []*protocol.ReceivedThing{})
			return
		}
		WriteOK(c, rewards, updates, []any{}, []any{})
	})
	fi.GET("/Check", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.CheckFriendInvitation(c.Request.Context(), p.AccountID, c.Query("invitationCode"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError,
				&protocol.FriendInvitationUserInfoResult{
					ResultStatus: protocol.InvitationCodeResultStatuses_InvalidInvitationCode,
				})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
	fi.POST("/Update", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.UpdateFriendInvitations(c.Request.Context(), p.AccountID)
		if err != nil {
			writeSocialError(c, err)
			return
		}
		WriteOK(c, result.Result, result.UpdatedObjects, []any{}, []any{})
	})

	// ---- ReceivedRequestController (api/ReceivedRequest) ----
	r.POST("/api/ReceivedRequest", reqAuth, func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.GetReceivedFriendRequests(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.FriendListResult{
				Results:            []*protocol.FriendResult{},
				CurrentFriendCount: 0,
			})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})

	// ---- SendingRequestController (api/SendingRequest) ----
	r.GET("/api/SendingRequest", reqAuth, func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, err := svc.GetSendingFriendRequests(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.FriendListResult{
				Results:            []*protocol.FriendResult{},
				CurrentFriendCount: 0,
			})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})
}

func firstNonEmptyHeader(c *gin.Context, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(c.GetHeader(name)); value != "" {
			return value
		}
	}
	return ""
}
