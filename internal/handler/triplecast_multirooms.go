package handler

import (
	"errors"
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
	ls := service.NewLiveService(svc)

	// TripleCastController: /api/TripleCast
	tc := r.Group("/api/TripleCast", auth.RequireSession(svc.DB))

	// POST /api/TripleCast/GlobalRanking/:tripleCastMasterId
	tc.POST("/GlobalRanking/:tripleCastMasterId", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		if _, ok := parseRouteQueryID(c, "tripleCastMasterId", "tripleCastMasterId"); !ok {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.TripleCastPartyAndRankingResult{})
			return
		}
		WriteOK(c, []*protocol.TripleCastPartyAndRankingResult{}, []any{}, []any{}, []any{})
	})

	// POST /api/TripleCast/GroupRanking/:tripleCastMasterId
	tc.POST("/GroupRanking/:tripleCastMasterId", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		routeID, err := strconv.ParseInt(c.Param("tripleCastMasterId"), 10, 64)
		queryID, qerr := strconv.ParseInt(c.Query("tripleCastMasterId"), 10, 64)
		if err != nil || qerr != nil || routeID <= 0 || queryID <= 0 || routeID != queryID {
			WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.TripleCastPartyAndRankingResult{})
			return
		}
		WriteOK(c, []*protocol.TripleCastPartyAndRankingResult{}, []any{}, []any{}, []any{})
	})

	// GET /api/TripleCast
	tc.GET("", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		WriteOK(c, service.EmptyLeagueReceiveResults(), []any{}, []any{}, []any{})
	})

	// POST /api/TripleCast/TopMenuInformation and /TopMenuInformationAsync
	tcTopMenuHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		WriteOK(c, ls.GetLeagueTopMenuInformation(c.Request.Context(), p.PublicUserID), []any{}, []any{}, []any{})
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
		rooms, err := ls.ListMultiRooms(c.Request.Context(), p.PublicUserID)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		WriteOK(c, rooms, []any{}, []any{}, []any{})
	}
	mr.GET("", getRoomsHandler)
	mr.POST("", getRoomsHandler)

	// POST /api/MultiRooms/Create
	mr.POST("/Create", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.CreateMultiRoomPayload](c)
		if err != nil {
			WriteOKCompressedWithStatus(c, http.StatusBadRequest, &protocol.MultiRoomCreateResult{})
			return
		}
		res, err := ls.CreateMultiRoom(c.Request.Context(), p.PublicUserID, req)
		if err != nil {
			WriteOKCompressedWithStatus(c, http.StatusConflict, &protocol.MultiRoomCreateResult{})
			return
		}
		WriteOKCompressed(c, res, []any{}, []any{}, []any{}, true, false)
	})

	// GET|POST /api/MultiRooms/Detail
	detailHandler := func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		roomID := c.Query("hashedMultiRoomId")
		detail, err := ls.GetMultiRoomDetail(c.Request.Context(), roomID)
		if err != nil {
			if errors.Is(err, service.ErrLiveInvalidArgument) {
				WriteOKCompressedWithStatus(c, http.StatusBadRequest, service.EmptyMultiRoomDetail())
				return
			}
			WriteOKCompressedWithStatus(c, http.StatusNotFound, service.EmptyMultiRoomDetail())
			return
		}
		WriteOKCompressed(c, detail, []any{}, []any{}, []any{}, true, false)
	}
	mr.GET("/Detail", detailHandler)
	mr.POST("/Detail", detailHandler)

	// POST /api/MultiRooms/Join
	mr.POST("/Join", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		req, err := apiwire.ReadRequest[protocol.JoinMultiRoomPayload](c)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		okJoin, err := ls.JoinMultiRoom(c.Request.Context(), req.HashedRoomId)
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: okJoin}, []any{}, []any{}, []any{})
	})

	// GET|POST /api/MultiRooms/Release
	releaseHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		okRel, err := ls.ReleaseMultiRoom(c.Request.Context(), p.PublicUserID, c.Query("hashedMultiRoomId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: okRel}, []any{}, []any{}, []any{})
	}
	mr.GET("/Release", releaseHandler)
	mr.POST("/Release", releaseHandler)

	// GET|POST /api/MultiRooms/Resignation
	resignHandler := func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		okRes, err := ls.ResignMultiRoom(c.Request.Context(), c.Query("hashedMultiRoomId"))
		if err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: okRes}, []any{}, []any{}, []any{})
	}
	mr.GET("/Resignation", resignHandler)
	mr.POST("/Resignation", resignHandler)

	// POST /api/MultiRooms/Send/Invite
	mr.POST("/Send/Invite", func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		if _, err := apiwire.ReadRequest[protocol.InviteMultiRoomPayload](c); err != nil {
			WriteOKWithStatus(c, http.StatusBadRequest, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	// GET|POST /api/MultiRooms/Joined
	joinedHandler := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		rooms, err := ls.ListMultiRooms(c.Request.Context(), p.PublicUserID)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		WriteOK(c, rooms, []any{}, []any{}, []any{})
	}
	mr.GET("/Joined", joinedHandler)
	mr.POST("/Joined", joinedHandler)

	// GET|POST /api/MultiRooms/Invited
	invitedHandler := func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		WriteOK(c, []*protocol.MultiRoomInvitedResult{}, []any{}, []any{}, []any{})
	}
	mr.GET("/Invited", invitedHandler)
	mr.POST("/Invited", invitedHandler)

	// GET /api/MultiRoom/GetSearchMultiRooms, GET|POST /api/MultiRooms/Search
	searchHandler := func(c *gin.Context) {
		if _, ok := MustPrincipal(c); !ok {
			return
		}
		rooms, err := ls.SearchMultiRooms(c.Request.Context(), c.Query("HashedRoomId"))
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		WriteOK(c, rooms, []any{}, []any{}, []any{})
	}
	r.GET("/api/MultiRoom/GetSearchMultiRooms", auth.RequireSession(svc.DB), searchHandler)
	mr.GET("/Search", searchHandler)
	mr.POST("/Search", searchHandler)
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
