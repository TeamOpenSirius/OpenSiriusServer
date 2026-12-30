package gameplay

import (
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// TripleCast Routes ///////////////////

func (h *Handler) registerTripleCastRoutes(r *gin.Engine) {
	tc := r.Group("/api/TripleCast", auth.RequireSession(h.d.DB))
	tc.POST("/GlobalRanking/:tripleCastMasterId", h.getTripleCastGlobalRanking)
	tc.POST("/GroupRanking/:tripleCastMasterId", h.getTripleCastGroupRanking)
	tc.GET("", h.getTripleCastRoot)
	tc.POST("/TopMenuInformation", h.getTripleCastTopMenuInformation)
	tc.POST("/TopMenuInformationAsync", h.getTripleCastTopMenuInformation)
}

// getTripleCastGlobalRanking handles POST /api/TripleCast/GlobalRanking/:tripleCastMasterId.
func (h *Handler) getTripleCastGlobalRanking(c *gin.Context) {
	if _, ok := httpwire.MustPrincipal(c); !ok {
		return
	}
	routeID, ok := parseMatchingRouteQueryInt64(c, "tripleCastMasterId")
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.TripleCastPartyAndRankingResult{})
		return
	}
	result, err := h.gm.GetTripleCastGlobalRanking(c.Request.Context(), routeID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), []*protocol.TripleCastPartyAndRankingResult{})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// getTripleCastGroupRanking handles POST /api/TripleCast/GroupRanking/:tripleCastMasterId.
func (h *Handler) getTripleCastGroupRanking(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	routeID, ok := parseMatchingRouteQueryInt64(c, "tripleCastMasterId")
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.TripleCastPartyAndRankingResult{})
		return
	}
	result, err := h.gm.GetTripleCastGroupRanking(c.Request.Context(), p.AccountID, routeID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), []*protocol.TripleCastPartyAndRankingResult{})
		return
	}
	httpwire.WriteOK(c, result, []any{}, []any{}, []any{})
}

// getTripleCastRoot handles GET /api/TripleCast.
func (h *Handler) getTripleCastRoot(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, updates, err := h.gm.GetTripleCastRoot(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), emptyLeagueReceiveResults())
		return
	}
	httpwire.WriteOK(c, result, updates, []any{}, []any{})
}

// getTripleCastTopMenuInformation handles POST /api/TripleCast/TopMenuInformation and /TopMenuInformationAsync.
func (h *Handler) getTripleCastTopMenuInformation(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	result, updates, err := h.gm.GetTripleCastTopMenuInformation(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), nil)
		return
	}
	httpwire.WriteOK(c, result, updates, []any{}, []any{})
}

// parseMatchingRouteQueryInt64 parses positive route and query IDs and requires them to match.
func parseMatchingRouteQueryInt64(c *gin.Context, name string) (int64, bool) {
	routeID, ok := httpwire.ParseRouteInt64(c, name)
	if !ok {
		return 0, false
	}
	queryID, ok := httpwire.ParseQueryInt64(c, name)
	if !ok || routeID != queryID {
		return 0, false
	}
	return routeID, true
}

/////////////////// MultiRoom Routes ///////////////////

func (h *Handler) registerMultiRoomRoutes(r *gin.Engine) {
	mr := r.Group("/api/MultiRooms", auth.RequireSession(h.d.DB))
	mr.GET("", h.listMultiRooms)
	mr.POST("", h.listMultiRooms)
	mr.POST("/Create", h.createMultiRoom)
	mr.GET("/Detail", h.getMultiRoomDetail)
	mr.POST("/Detail", h.getMultiRoomDetail)
	mr.POST("/Join", h.joinMultiRoom)
	mr.GET("/Release", h.releaseMultiRoom)
	mr.POST("/Release", h.releaseMultiRoom)
	mr.GET("/Resignation", h.resignMultiRoom)
	mr.POST("/Resignation", h.resignMultiRoom)
	mr.POST("/Send/Invite", h.inviteMultiRoom)
	mr.GET("/Joined", h.getJoinedMultiRooms)
	mr.POST("/Joined", h.getJoinedMultiRooms)
	mr.GET("/Invited", h.getInvitedMultiRooms)
	mr.POST("/Invited", h.getInvitedMultiRooms)
	mr.GET("/Search", h.searchMultiRooms)
	mr.POST("/Search", h.searchMultiRooms)
	r.GET("/api/MultiRoom/GetSearchMultiRooms", auth.RequireSession(h.d.DB), h.searchMultiRooms)
}

// listMultiRooms handles GET|POST /api/MultiRooms.
func (h *Handler) listMultiRooms(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	outcome, err := h.gm.ListMultiRooms(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), []*protocol.MultiRoomInformationResult{})
		return
	}
	httpwire.WriteOK(c, outcome.Rooms, multiRoomBasicUpdates(outcome.ClearedBasic), []any{}, []any{})
}

// createMultiRoom handles POST /api/MultiRooms/Create.
func (h *Handler) createMultiRoom(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	request, err := httpwire.BindMsgPackBody[protocol.CreateMultiRoomPayload](c)
	if err != nil {
		httpwire.WriteOKCompressedWithStatus(
			c, http.StatusBadRequest, &protocol.MultiRoomCreateResult{}, []any{}, []any{}, []any{}, true, false,
		)
		return
	}
	outcome, err := h.gm.CreateMultiRoom(
		c.Request.Context(), p.AccountID, request, c.GetHeader("X-Request-Id"),
	)
	if err != nil {
		httpwire.WriteOKCompressedWithStatus(
			c, GameplayErrorStatus(err), &protocol.MultiRoomCreateResult{}, []any{}, []any{}, []any{}, true, false,
		)
		return
	}
	httpwire.WriteOKCompressed(
		c, outcome.Result, multiRoomBasicUpdates(outcome.Basic), []any{}, []any{}, true, false,
	)
}

// getMultiRoomDetail handles GET|POST /api/MultiRooms/Detail.
func (h *Handler) getMultiRoomDetail(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	detail, err := h.gm.GetMultiRoomDetail(
		c.Request.Context(), p.AccountID, c.Query("hashedMultiRoomId"),
	)
	if err != nil {
		httpwire.WriteOKCompressedWithStatus(
			c, GameplayErrorStatus(err), emptyMultiRoomDetailPayload(), []any{}, []any{}, []any{}, true, false,
		)
		return
	}
	if detail == nil {
		httpwire.WriteOKCompressedWithStatus(
			c, http.StatusNotFound, emptyMultiRoomDetailPayload(), []any{}, []any{}, []any{}, true, false,
		)
		return
	}
	httpwire.WriteOKCompressed(c, detail, []any{}, []any{}, []any{}, true, false)
}

// joinMultiRoom handles POST /api/MultiRooms/Join.
func (h *Handler) joinMultiRoom(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	request, err := httpwire.BindMsgPackBody[protocol.JoinMultiRoomPayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
		return
	}
	outcome, err := h.gm.JoinMultiRoom(c.Request.Context(), p.AccountID, request)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOK(
		c, &protocol.BooleanResult{IsSuccess: outcome.IsSuccess()},
		multiRoomBasicUpdates(outcome.Basic), []any{}, []any{},
	)
}

// releaseMultiRoom handles GET|POST /api/MultiRooms/Release.
func (h *Handler) releaseMultiRoom(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	outcome, err := h.gm.ReleaseMultiRoom(
		c.Request.Context(), p.AccountID, c.Query("hashedMultiRoomId"),
	)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOK(
		c, &protocol.BooleanResult{IsSuccess: outcome.IsSuccess()},
		multiRoomBasicUpdates(outcome.ClearedBasic), []any{}, []any{},
	)
}

// resignMultiRoom handles GET|POST /api/MultiRooms/Resignation.
func (h *Handler) resignMultiRoom(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	outcome, err := h.gm.ResignMultiRoom(
		c.Request.Context(), p.AccountID, c.Query("hashedMultiRoomId"),
	)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOK(
		c, &protocol.BooleanResult{IsSuccess: outcome.IsSuccess()},
		[]any{}, []any{}, []any{},
	)
}

// inviteMultiRoom handles POST /api/MultiRooms/Send/Invite.
func (h *Handler) inviteMultiRoom(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	request, err := httpwire.BindMsgPackBody[protocol.InviteMultiRoomPayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
		return
	}
	outcome, err := h.gm.InviteMultiRoom(
		c.Request.Context(), p.AccountID, request.HashedUserIds,
	)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOK(
		c, &protocol.BooleanResult{IsSuccess: outcome.IsSuccess()},
		[]any{}, []any{}, []any{},
	)
}

// getJoinedMultiRooms handles GET|POST /api/MultiRooms/Joined.
func (h *Handler) getJoinedMultiRooms(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	rooms, err := h.gm.GetJoinedMultiRooms(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), []*protocol.MultiRoomJoinnedResult{})
		return
	}
	httpwire.WriteOK(c, rooms, []any{}, []any{}, []any{})
}

// getInvitedMultiRooms handles GET|POST /api/MultiRooms/Invited.
func (h *Handler) getInvitedMultiRooms(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	rooms, err := h.gm.GetInvitedMultiRooms(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), []*protocol.MultiRoomInvitedResult{})
		return
	}
	httpwire.WriteOK(c, rooms, []any{}, []any{}, []any{})
}

// searchMultiRooms handles GET /api/MultiRoom/GetSearchMultiRooms and GET|POST /api/MultiRooms/Search.
func (h *Handler) searchMultiRooms(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	var liveMasterID *int64
	if raw := c.Query("LiveMasterId"); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.MultiRoomInformationResult{})
			return
		}
		liveMasterID = &value
	}
	rooms, err := h.gm.SearchMultiRooms(
		c.Request.Context(), p.AccountID, c.Query("HashedRoomId"), liveMasterID,
	)
	if err != nil {
		httpwire.WriteOKWithStatus(c, GameplayErrorStatus(err), []*protocol.MultiRoomInformationResult{})
		return
	}
	httpwire.WriteOK(c, rooms, []any{}, []any{}, []any{})
}

/////////////////// MultiRoom Wire Helpers ///////////////////

func multiRoomBasicUpdates(basic *protocol.MultiRoomBasic) []protocol.IDataObjectUnion {
	if basic == nil {
		return []protocol.IDataObjectUnion{}
	}
	return []protocol.IDataObjectUnion{{Value: basic}}
}

type multiRoomDetailPayload struct {
	_msgpack                   struct{} `msgpack:",as_array"`
	MultiRoomInformationResult *protocol.MultiRoomInformationResult
	MultiRoomRankings          []*protocol.MultiRoomRanking
	IsFinished                 bool
	Password                   *string
}

func emptyMultiRoomDetailPayload() multiRoomDetailPayload {
	return multiRoomDetailPayload{
		MultiRoomInformationResult: &protocol.MultiRoomInformationResult{
			HashedMultiRoomId: "",
			RoomName:          "",
		},
		MultiRoomRankings: []*protocol.MultiRoomRanking{},
		IsFinished:        true,
		Password:          nil,
	}
}
