package friend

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

// Handler serves friend, friend-request, and invitation HTTP endpoints.
type Handler struct {
	service *Service
}

// RegisterRoutes mounts Friends, FriendInvitation, ReceivedRequest, and SendingRequest endpoints.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	handler := &Handler{service: NewService(d, hooks)}
	reqAuth := auth.RequireSession(d.DB)
	handler.registerFriendRoutes(r.Group("/api/Friends", reqAuth))
	handler.registerInvitationRoutes(r.Group("/api/FriendInvitation", reqAuth))
	r.POST("/api/ReceivedRequest", reqAuth, handler.getReceivedFriendRequests)
	r.GET("/api/SendingRequest", reqAuth, handler.getSendingFriendRequests)
}

// registerFriendRoutes registers friend routes.
func (h *Handler) registerFriendRoutes(group *gin.RouterGroup) {
	group.GET("", h.listFriends)
	group.GET("/BlockUsers", h.listBlockedFriends)
	group.POST("/SetFavorite", h.setFriendFavorite)
	group.POST("/Search", h.searchFriend)
	group.POST("/RemoveFriend", h.removeFriend)
	group.POST("/BlockUser", h.blockFriend)
	group.POST("/RemoveBlockUser", h.unblockFriend)
	group.POST("/CancelRequest", h.cancelFriendRequest)
	group.POST("/SendRequest", h.sendFriendRequest)
	group.POST("/DenyRequest", h.denyFriendRequest)
	group.POST("/AcceptRequest", h.acceptFriendRequest)
}

// registerInvitationRoutes registers invitation routes.
func (h *Handler) registerInvitationRoutes(group *gin.RouterGroup) {
	group.POST("/Input", h.inputFriendInvitation)
	group.POST("/Receive", h.receiveFriendInvitationRewards)
	group.GET("/Check", h.checkFriendInvitation)
	group.POST("/Update", h.updateFriendInvitations)
}

/////////////////// Handler Helpers ///////////////////

// mustPrincipal extracts principal.
func mustPrincipal(c *gin.Context) (auth.Principal, bool) {
	principal, ok := auth.GetPrincipal(c)
	if !ok {
		c.AbortWithStatus(http.StatusUnauthorized)
		return auth.Principal{}, false
	}
	return principal, true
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

// statusForDomainError maps for domain error.
func statusForDomainError(err error) int {
	var domainError *DomainStateError
	if errors.As(err, &domainError) {
		return domainError.StatusCode
	}
	return http.StatusInternalServerError
}

// wrapUserBlockDelete wraps user block delete.
func wrapUserBlockDelete(targetID int64) []protocol.IDataObjectUnion {
	return []protocol.IDataObjectUnion{{
		Key: 188,
		Value: &protocol.UserBlock{
			Id:          targetID,
			BlockUserId: strconv.FormatInt(targetID, 10),
		},
	}}
}

/////////////////// Friend Routes ///////////////////

// listFriends handles listing friends.
func (h *Handler) listFriends(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	list, err := h.service.ListFriends(c.Request.Context(), p.AccountID, FriendshipStatusAccepted)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.FriendListResult{
			Results:            []*protocol.FriendResult{},
			CurrentFriendCount: 0,
		})
		return
	}
	httpwire.WriteOKCompressed(c, &protocol.FriendListResult{
		Results:            list,
		CurrentFriendCount: int32(len(list)),
	}, []any{}, []any{}, []any{}, true, false)
}

// listBlockedFriends handles listing blocked friends.
func (h *Handler) listBlockedFriends(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	list, err := h.service.ListBlockedFriends(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.BlockListResult{Results: []*protocol.FriendResult{}})
		return
	}
	httpwire.WriteOK(c, &protocol.BlockListResult{Results: list}, []any{}, []any{}, []any{})
	httpwire.WriteOK(c, &protocol.BlockListResult{Results: list}, []any{}, []any{}, []any{})
}

// setFriendFavorite handles setting friend favorite.
func (h *Handler) setFriendFavorite(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.FriendFavoritePayload](c)
	if err != nil {
		writeBooleanFailure(c, http.StatusBadRequest)
		return
	}
	success, err := h.service.SetFriendFavorite(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
}

// searchFriend handles searching friend.
func (h *Handler) searchFriend(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SearchFriend(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, statusForDomainError(err), &protocol.FriendSearchResult{
			ResultStatus: protocol.FriendSearchResultStatus_None,
		})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// removeFriend handles removing friend.
func (h *Handler) removeFriend(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	success, err := h.service.RemoveFriend(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
}

// blockFriend handles blocking friend.
func (h *Handler) blockFriend(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	success, err := h.service.BlockFriend(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
}

// unblockFriend handles unblocking friend.
func (h *Handler) unblockFriend(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	targetUserID := strings.TrimSpace(c.Query("targetUserId"))
	success, err := h.service.UnblockFriend(c.Request.Context(), p.AccountID, targetUserID)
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
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, deletes, []any{})
}

// cancelFriendRequest handles cancelling friend request.
func (h *Handler) cancelFriendRequest(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	success, err := h.service.CancelFriendRequest(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
}

// sendFriendRequest handles sending friend request.
func (h *Handler) sendFriendRequest(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.SendFriendRequest(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, statusForDomainError(err), &protocol.FriendRequestResult{
			ResultStatus: protocol.FriendRequestResultStatus_DataNotFound,
		})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// denyFriendRequest handles denying friend request.
func (h *Handler) denyFriendRequest(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	success, err := h.service.DenyFriendRequest(c.Request.Context(), p.AccountID, c.Query("fromUserId"))
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, []any{}, []any{}, []any{})
}

// acceptFriendRequest handles accepting friend request.
func (h *Handler) acceptFriendRequest(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.AcceptFriendRequest(c.Request.Context(), p.AccountID, c.Query("fromUserId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, statusForDomainError(err), &protocol.FriendAcceptResult{
			ResultStatus: protocol.FriendAcceptResultStatus_Canceled,
		})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

/////////////////// Invitation and Request List Routes ///////////////////

// inputFriendInvitation handles input for friend invitation.
func (h *Handler) inputFriendInvitation(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.InputFriendInvitation(c.Request.Context(), p.AccountID, c.Query("invitationCode"))
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, result.Result, result.UpdatedObjects, []any{}, []any{})
}

// receiveFriendInvitationRewards handles receiving friend invitation rewards.
func (h *Handler) receiveFriendInvitationRewards(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.FriendInvitationMissionPayload](c)
	if err != nil || payload.FriendInvitationMissionMasterIds == nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.ReceivedThing{})
		return
	}
	rewards, updates, err := h.service.ReceiveFriendInvitationRewards(
		c.Request.Context(), p.AccountID, payload.FriendInvitationMissionMasterIds)
	if err != nil {
		httpwire.WriteOKWithStatus(c, statusForDomainError(err), []*protocol.ReceivedThing{})
		return
	}
	httpwire.WriteOK(c, rewards, updates, []any{}, []any{})
}

// checkFriendInvitation handles checking friend invitation.
func (h *Handler) checkFriendInvitation(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.CheckFriendInvitation(c.Request.Context(), p.AccountID, c.Query("invitationCode"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError,
			&protocol.FriendInvitationUserInfoResult{
				ResultStatus: protocol.InvitationCodeResultStatuses_InvalidInvitationCode,
			})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// updateFriendInvitations handles updating friend invitations.
func (h *Handler) updateFriendInvitations(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.UpdateFriendInvitations(c.Request.Context(), p.AccountID)
	if err != nil {
		writeSocialError(c, err)
		return
	}
	httpwire.WriteOK(c, result.Result, result.UpdatedObjects, []any{}, []any{})
}

// getReceivedFriendRequests handles fetching received friend requests.
func (h *Handler) getReceivedFriendRequests(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.GetReceivedFriendRequests(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.FriendListResult{
			Results:            []*protocol.FriendResult{},
			CurrentFriendCount: 0,
		})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// getSendingFriendRequests handles fetching sending friend requests.
func (h *Handler) getSendingFriendRequests(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.GetSendingFriendRequests(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusInternalServerError, &protocol.FriendListResult{
			Results:            []*protocol.FriendResult{},
			CurrentFriendCount: 0,
		})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}
