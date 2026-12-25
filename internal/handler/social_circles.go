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

// RegisterSocialCirclesRoutes registers Circles, Friends, FriendInvitation, ReceivedRequest, and SendingRequest endpoints.
func RegisterSocialCirclesRoutes(r *gin.Engine, svc *service.Container) {
	reqAuth := auth.RequireSession(svc.DB)

	getAndPost := func(grp *gin.RouterGroup, path string, h gin.HandlerFunc) {
		grp.GET(path, h)
		grp.POST(path, h)
	}
	emptySearch := func() *protocol.CircleSearchResult {
		return &protocol.CircleSearchResult{
			Parameters:   []*protocol.CircleMemberParameters{},
			ResultStatus: protocol.CircleResultStatus_SearchSuccess,
		}
	}
	emptyRanking := func() *protocol.CircleEventRanking {
		return &protocol.CircleEventRanking{
			CircleRawRankings: []*protocol.CircleRawRanking{},
			CircleProfiles:    []*protocol.CircleProfile{},
		}
	}

	// ---- CirclesController (api/Circles) ----
	ci := r.Group("/api/Circles", reqAuth)
	ci.GET("", func(c *gin.Context) {
		res, err := svc.ListCircles(c.Request.Context(), 30)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.POST("", func(c *gin.Context) {
		res, err := svc.GetCircleByID(c.Request.Context(), c.Query("circleId"))
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.POST("/Join", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, err := svc.JoinCircle(c.Request.Context(), p.AccountID, c.Query("circleId"))
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.GET("/MemberInfo", func(c *gin.Context) {
		res, err := svc.GetCircleMemberInfo(c.Request.Context(), c.Query("circleId"))
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.POST("/JoinPreRequest", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_PreRequestSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/ReceiveTheaterStamina", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ci.POST("/MyCircleInfo", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, err := svc.GetMyCircleInfo(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.POST("/EditCircleBanner", func(c *gin.Context) {
		if _, err := apiwire.ReadRequest[protocol.BannerPayload](c); err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ci.POST("/Create", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
		if err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		res, err := svc.CreateCircle(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.POST("/Condition", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
		if err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		res, err := svc.SearchCircles(c.Request.Context(), payload.Name)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.GET("/Invited", func(c *gin.Context) {
		WriteOK(c, []*protocol.CircleInformationResult{}, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/GetSupportAndTheaterLevelInformation", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		info, _ := svc.GetMyCircleInfo(c.Request.Context(), p.AccountID)
		sup := svc.EmptySupportCompanyInformation()
		if info != nil && info.SupportCompanyInformation != nil {
			sup = info.SupportCompanyInformation
		}
		WriteOKCompressed(c, sup, []any{}, []any{}, []any{}, true, false)
	})
	ci.POST("/SendInvite", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleInviteResult{ResultStatus: protocol.CircleResultStatus_InviteSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/ApproveInvite/:inviteId", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_ApproveSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/CancelInvite/:inviteId", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_CancelSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/RejectInvite/:inviteId", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RejectSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/JoinRequest", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RequestSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/ApproveRequest/:requestId", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_ApproveSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/RejectRequest/:requestId", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_RejectSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/Expulsion", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_ExpulsionSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/Resignation", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, err := svc.LeaveCircle(c.Request.Context(), p.AccountID, protocol.CircleResultStatus_ResignationSuccess)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.POST("/Release", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, err := svc.LeaveCircle(c.Request.Context(), p.AccountID, protocol.CircleResultStatus_ReleaseSuccess)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.POST("/AuthorityChange", func(c *gin.Context) {
		if _, err := apiwire.ReadRequest[protocol.CircleAuthorityChangePayload](c); err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.CircleAuthorityResult{ResultStatus: protocol.CircleAuthorityResultStatus_ChangeSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/Edit", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.CirclePayload](c)
		if err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		res, err := svc.EditCircle(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	ci.POST("/SetIsPublishRanking/:isPublishRanking", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_EditSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/SetSupportCompany/:company", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleResult{ResultStatus: protocol.CircleResultStatus_EditSuccess}, []any{}, []any{}, []any{})
	})
	ci.POST("/SetVisibleActivityLog", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ci.POST("/SetVisibleActivityLog/:routeIsPublicActivityLog", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ci.POST("/DonateSupportCompany", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		if _, err := apiwire.ReadRequest[protocol.DonateSupportLevelLimitPayload](c); err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		myInfo, _ := svc.GetMyCircleInfo(c.Request.Context(), p.AccountID)
		WriteOK(c, &protocol.DonateSupportCompanyResult{
			MyCircleInformation: myInfo,
			ResultStatus:        protocol.CircleDonateSupportCompanyResult_Success,
		}, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Search", func(c *gin.Context) {
		res, err := svc.SearchCircles(c.Request.Context(), c.Query("circleName"))
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Search/Friend", func(c *gin.Context) {
		WriteOK(c, emptySearch(), []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Search/Inviting", func(c *gin.Context) {
		WriteOK(c, emptySearch(), []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Search/Request", func(c *gin.Context) {
		WriteOK(c, emptySearch(), []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/RecommendUsers", func(c *gin.Context) {
		WriteOK(c, emptySearch(), []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/SearchUser", func(c *gin.Context) {
		WriteOK(c, &protocol.CircleSearchIdResult{ResultStatus: protocol.CircleResultStatus_DataNotFound}, []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Ranking/Daily", func(c *gin.Context) {
		WriteOK(c, emptyRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Ranking/Weekly", func(c *gin.Context) {
		WriteOK(c, emptyRanking(), []any{}, []any{}, []any{})
	})
	getAndPost(ci, "/Ranking/Monthly", func(c *gin.Context) {
		WriteOK(c, emptyRanking(), []any{}, []any{}, []any{})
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
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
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
		list, err := svc.ListFriends(c.Request.Context(), p.AccountID, service.FriendshipStatusBlocked)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, &protocol.BlockListResult{Results: list}, []any{}, []any{}, []any{})
	})
	fr.POST("/SetFavorite", func(c *gin.Context) {
		if _, err := apiwire.ReadRequest[protocol.FriendFavoritePayload](c); err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	fr.POST("/Search", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, err := svc.SearchFriend(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	fr.POST("/RemoveFriend", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		tid, err := strconv.ParseInt(c.Query("targetUserId"), 10, 64)
		if err != nil || tid <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid targetUserId")
			return
		}
		_ = svc.DeleteFriendship(c.Request.Context(), p.AccountID, tid)
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	fr.POST("/BlockUser", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		if err := svc.SetBlockedUser(c.Request.Context(), p.AccountID, c.Query("targetUserId")); err != nil {
			WriteFault(c, http.StatusBadRequest, 400, err.Error())
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	fr.POST("/RemoveBlockUser", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		tid, err := strconv.ParseInt(c.Query("targetUserId"), 10, 64)
		if err != nil || tid <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid targetUserId")
			return
		}
		_ = svc.DeleteFriendship(c.Request.Context(), p.AccountID, tid)
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{
			&protocol.UserBlock{Id: tid, BlockUserId: strconv.FormatInt(tid, 10)},
		}, []any{})
	})
	fr.POST("/CancelRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		tid, err := strconv.ParseInt(c.Query("targetUserId"), 10, 64)
		if err != nil || tid <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid targetUserId")
			return
		}
		_ = svc.DeleteFriendship(c.Request.Context(), p.AccountID, tid)
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	fr.POST("/SendRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, err := svc.SendFriendRequest(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	fr.POST("/DenyRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		fid, err := strconv.ParseInt(c.Query("fromUserId"), 10, 64)
		if err != nil || fid <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid fromUserId")
			return
		}
		_ = svc.DeleteFriendship(c.Request.Context(), p.AccountID, fid)
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	fr.POST("/AcceptRequest", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		res, err := svc.AcceptFriendRequest(c.Request.Context(), p.AccountID, c.Query("fromUserId"))
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})

	// ---- FriendInvitationController (api/FriendInvitation) ----
	fi := r.Group("/api/FriendInvitation", reqAuth)
	fi.POST("/Input", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	fi.POST("/Receive", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.FriendInvitationMissionPayload](c)
		if err != nil || payload.FriendInvitationMissionMasterIds == nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, []*protocol.ReceivedThing{}, []any{}, []any{}, []any{})
	})
	fi.GET("/Check", func(c *gin.Context) {
		WriteOK(c, &protocol.FriendInvitationUserInfoResult{
			ResultStatus: protocol.InvitationCodeResultStatuses_InvalidInvitationCode,
		}, []any{}, []any{}, []any{})
	})
	fi.POST("/Update", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	// ---- ReceivedRequestController (api/ReceivedRequest) ----
	r.POST("/api/ReceivedRequest", reqAuth, func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		list, err := svc.ListReceivedFriendRequests(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, &protocol.FriendListResult{
			Results:            list,
			CurrentFriendCount: int32(len(list)),
		}, []any{}, []any{}, []any{})
	})

	// ---- SendingRequestController (api/SendingRequest) ----
	r.GET("/api/SendingRequest", reqAuth, func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		list, err := svc.ListFriends(c.Request.Context(), p.AccountID, service.FriendshipStatusPending)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, &protocol.FriendListResult{
			Results:            list,
			CurrentFriendCount: int32(len(list)),
		}, []any{}, []any{}, []any{})
	})
}
