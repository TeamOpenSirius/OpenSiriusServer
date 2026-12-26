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

// RegisterTripleCastMultiRoomsRoutes registers all routes from TripleCastController.cs (5)
// and MultiRoomsController.cs (18).
func RegisterTripleCastMultiRoomsRoutes(r *gin.Engine, svc *service.Container) {
	gm := service.NewGameplayModesService(svc)

	// TripleCastController: /api/TripleCast
	tc := r.Group("/api/TripleCast", auth.RequireSession(svc.DB))

	// POST /api/TripleCast/GlobalRanking/:tripleCastMasterId
	tc.POST("/GlobalRanking/:tripleCastMasterId", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		routeID, routeErr := strconv.ParseInt(c.Param("tripleCastMasterId"), 10, 64)
		queryID, queryErr := strconv.ParseInt(c.Query("tripleCastMasterId"), 10, 64)
		if routeErr != nil || queryErr != nil || routeID <= 0 || queryID <= 0 || routeID != queryID {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.TripleCastPartyAndRankingResult{})
			return
		}
		result, err := gm.GetTripleCastGlobalRanking(c.Request.Context(), routeID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), []*protocol.TripleCastPartyAndRankingResult{})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})

	// POST /api/TripleCast/GroupRanking/:tripleCastMasterId
	tc.POST("/GroupRanking/:tripleCastMasterId", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		routeID, routeErr := strconv.ParseInt(c.Param("tripleCastMasterId"), 10, 64)
		queryID, queryErr := strconv.ParseInt(c.Query("tripleCastMasterId"), 10, 64)
		if routeErr != nil || queryErr != nil || routeID <= 0 || queryID <= 0 || routeID != queryID {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.TripleCastPartyAndRankingResult{})
			return
		}
		result, err := gm.GetTripleCastGroupRanking(c.Request.Context(), p.AccountID, routeID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), []*protocol.TripleCastPartyAndRankingResult{})
			return
		}
		WriteOK(c, result, []any{}, []any{}, []any{})
	})

	// GET /api/TripleCast
	tc.GET("", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, updates, err := gm.GetTripleCastRoot(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), service.EmptyLeagueReceiveResults())
			return
		}
		WriteOK(c, result, updates, []any{}, []any{})
	})

	// POST /api/TripleCast/TopMenuInformation and /TopMenuInformationAsync
	tcTopMenuHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		result, updates, err := gm.GetTripleCastTopMenuInformation(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), nil)
			return
		}
		WriteOK(c, result, updates, []any{}, []any{})
	}
	tc.POST("/TopMenuInformation", tcTopMenuHandler)
	tc.POST("/TopMenuInformationAsync", tcTopMenuHandler)

	// MultiRoomsController: /api/MultiRooms
	mr := r.Group("/api/MultiRooms", auth.RequireSession(svc.DB))

	// GET|POST /api/MultiRooms
	getRoomsHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		outcome, err := gm.ListMultiRooms(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), []*protocol.MultiRoomInformationResult{})
			return
		}
		WriteOK(c, outcome.Rooms, multiRoomBasicUpdates(outcome.ClearedBasic), []any{}, []any{})
	}
	mr.GET("", getRoomsHandler)
	mr.POST("", getRoomsHandler)

	// POST /api/MultiRooms/Create
	mr.POST("/Create", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		request, err := apiwire.ReadRequest[protocol.CreateMultiRoomPayload](c)
		if err != nil {
			WriteOKCompressedWithStatus(c, http.StatusBadRequest, &protocol.MultiRoomCreateResult{})
			return
		}
		outcome, err := gm.CreateMultiRoom(
			c.Request.Context(), p.AccountID, request, c.GetHeader("X-Request-Id"),
		)
		if err != nil {
			WriteOKCompressedWithStatus(
				c, service.GameplayErrorStatus(err), &protocol.MultiRoomCreateResult{},
			)
			return
		}
		WriteOKCompressed(
			c, outcome.Result, multiRoomBasicUpdates(outcome.Basic), []any{}, []any{}, true, false,
		)
	})

	// GET|POST /api/MultiRooms/Detail
	detailHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		detail, err := gm.GetMultiRoomDetail(
			c.Request.Context(), p.AccountID, c.Query("hashedMultiRoomId"),
		)
		if err != nil {
			WriteOKCompressedWithStatus(
				c, service.GameplayErrorStatus(err), emptyMultiRoomDetailPayload(),
			)
			return
		}
		if detail == nil {
			WriteOKCompressedWithStatus(
				c, http.StatusNotFound, emptyMultiRoomDetailPayload(),
			)
			return
		}
		WriteOKCompressed(c, detail, []any{}, []any{}, []any{}, true, false)
	}
	mr.GET("/Detail", detailHandler)
	mr.POST("/Detail", detailHandler)

	// POST /api/MultiRooms/Join
	mr.POST("/Join", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		request, err := apiwire.ReadRequest[protocol.JoinMultiRoomPayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		outcome, err := gm.JoinMultiRoom(c.Request.Context(), p.AccountID, request)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(
			c, &protocol.BooleanResult{IsSuccess: outcome.IsSuccess()},
			multiRoomBasicUpdates(outcome.Basic), []any{}, []any{},
		)
	})

	// GET|POST /api/MultiRooms/Release
	releaseHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		outcome, err := gm.ReleaseMultiRoom(
			c.Request.Context(), p.AccountID, c.Query("hashedMultiRoomId"),
		)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(
			c, &protocol.BooleanResult{IsSuccess: outcome.IsSuccess()},
			multiRoomBasicUpdates(outcome.ClearedBasic), []any{}, []any{},
		)
	}
	mr.GET("/Release", releaseHandler)
	mr.POST("/Release", releaseHandler)

	// GET|POST /api/MultiRooms/Resignation
	resignHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		outcome, err := gm.ResignMultiRoom(
			c.Request.Context(), p.AccountID, c.Query("hashedMultiRoomId"),
		)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(
			c, &protocol.BooleanResult{IsSuccess: outcome.IsSuccess()},
			[]any{}, []any{}, []any{},
		)
	}
	mr.GET("/Resignation", resignHandler)
	mr.POST("/Resignation", resignHandler)

	// POST /api/MultiRooms/Send/Invite
	mr.POST("/Send/Invite", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		request, err := apiwire.ReadRequest[protocol.InviteMultiRoomPayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		outcome, err := gm.InviteMultiRoom(
			c.Request.Context(), p.AccountID, request.HashedUserIds,
		)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(
			c, &protocol.BooleanResult{IsSuccess: outcome.IsSuccess()},
			[]any{}, []any{}, []any{},
		)
	})

	// GET|POST /api/MultiRooms/Joined
	joinedHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		rooms, err := gm.GetJoinedMultiRooms(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), []*protocol.MultiRoomJoinnedResult{})
			return
		}
		WriteOK(c, rooms, []any{}, []any{}, []any{})
	}
	mr.GET("/Joined", joinedHandler)
	mr.POST("/Joined", joinedHandler)

	// GET|POST /api/MultiRooms/Invited
	invitedHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		rooms, err := gm.GetInvitedMultiRooms(c.Request.Context(), p.AccountID)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), []*protocol.MultiRoomInvitedResult{})
			return
		}
		WriteOK(c, rooms, []any{}, []any{}, []any{})
	}
	mr.GET("/Invited", invitedHandler)
	mr.POST("/Invited", invitedHandler)

	// GET /api/MultiRoom/GetSearchMultiRooms, GET|POST /api/MultiRooms/Search
	searchHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		var liveMasterID *int64
		if raw := c.Query("LiveMasterId"); raw != "" {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.MultiRoomInformationResult{})
				return
			}
			liveMasterID = &value
		}
		rooms, err := gm.SearchMultiRooms(
			c.Request.Context(), p.AccountID, c.Query("HashedRoomId"), liveMasterID,
		)
		if err != nil {
			WriteOKWithStatus(c, service.GameplayErrorStatus(err), []*protocol.MultiRoomInformationResult{})
			return
		}
		WriteOK(c, rooms, []any{}, []any{}, []any{})
	}
	r.GET("/api/MultiRoom/GetSearchMultiRooms", auth.RequireSession(svc.DB), searchHandler)
	mr.GET("/Search", searchHandler)
	mr.POST("/Search", searchHandler)
}

func multiRoomBasicUpdates(basic *protocol.MultiRoomBasic) []protocol.IDataObjectUnion {
	if basic == nil {
		return []protocol.IDataObjectUnion{}
	}
	return []protocol.IDataObjectUnion{{Value: basic}}
}

func WriteOKCompressedWithStatus(c *gin.Context, statusCode int, payload any) {
	_ = apiwire.Result{
		StatusCode:      statusCode,
		Payload:         payload,
		Updates:         []any{},
		Deletes:         []any{},
		Effects:         []any{},
		CompressPayload: true,
	}.Write(c)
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
