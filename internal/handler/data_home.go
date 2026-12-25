package handler

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
	"github.com/vmihailenco/msgpack/v5"
)

// RegisterDataHomeRoutes registers routes from DataController and HomeController.
func RegisterDataHomeRoutes(r *gin.Engine, svc *service.Container) {
	dataSvc := service.NewUserDataService(svc)
	requireAuth := auth.RequireSession(svc.DB)

	data := r.Group("/api/data")
	{
		getMaster := func(c *gin.Context) {
			WriteOK(c, dataSvc.BuildMasterDataManifest(), nil, nil, nil)
		}
		getUser := func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			objs, err := dataSvc.BuildUserDataSnapshot(c.Request.Context(), p.AccountID)
			if err != nil {
				WriteOKCompressed(c, []any{}, nil, nil, nil, true, false)
				return
			}
			WriteOKCompressed(c, objs, nil, nil, nil, true, false)
		}

		data.GET("/master", getMaster)
		data.POST("/master", getMaster)
		data.GET("/user", requireAuth, getUser)
		data.POST("/user", requireAuth, getUser)
	}

	home := r.Group("/api/Home")
	{
		getNotifications := func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			res, err := dataSvc.GetNotifications(c.Request.Context(), p.AccountID)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOKCompressed(c, res, nil, nil, nil, true, false)
		}

		getAnon := func(inTitle bool) gin.HandlerFunc {
			return func(c *gin.Context) {
				res, err := dataSvc.GetAnonymousNotifications(c.Request.Context(), inTitle)
				if err != nil {
					c.Status(http.StatusInternalServerError)
					return
				}
				WriteOKCompressed(c, res, nil, nil, nil, true, false)
			}
		}

		getContent := func(c *gin.Context) {
			id := readNotificationID(c)
			res, err := dataSvc.GetNotificationContent(c.Request.Context(), id)
			if err != nil || res == nil {
				_ = apiwire.Result{
					StatusCode: http.StatusNotFound,
					Payload:    &protocol.NotificationContentResult{},
				}.Write(c)
				return
			}
			WriteOK(c, res, nil, nil, nil)
		}

		updateReadTime := func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[protocol.ReadNotificationPayload](c)
			if err != nil || payload.ReadAt.IsZero() {
				WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid read notification payload")
				return
			}
			updated, err := dataSvc.UpdateNotificationReadTime(c.Request.Context(), p.AccountID, payload)
			if err != nil {
				var de *service.DomainError
				if errors.As(err, &de) {
					WriteFault(c, de.StatusCode, int32(de.StatusCode), de.Reason)
					return
				}
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{updated}, nil, nil)
		}

		multiLiveRestriction := func(c *gin.Context) {
			WriteOK(c, []any{false}, nil, nil, nil)
		}

		home.POST("/GetNotificationsAsync", requireAuth, getNotifications)
		home.GET("/GetNotifications", requireAuth, getNotifications)
		home.POST("/GetNotifications", requireAuth, getNotifications)

		home.GET("/GetNotificationsAnonymous", getAnon(false))
		home.POST("/GetNotificationsAnonymous", getAnon(false))
		home.GET("/GetNotificationsAnonymousAsync", getAnon(false))
		home.POST("/GetNotificationsAnonymousAsync", getAnon(false))
		home.GET("/GetNotificationsInTitleAsync", getAnon(true))
		home.POST("/GetNotificationsInTitleAsync", getAnon(true))

		for _, path := range []string{
			"/GetNotificationContent",
			"/GetNotificationContentAsync",
			"/GetNotificationContentAnonymous",
			"/GetNotificationContentAnonymousAsync",
			"/GetNotificationsAsync/:id",
			"/GetNotificationsAnonymousAsync/:id",
			"/GetNotificationsInTitleAsync/:id",
			"/GetNotificationContent/:id",
			"/GetNotificationContentAsync/:id",
			"/GetNotificationContentAnonymous/:id",
			"/GetNotificationContentAnonymousAsync/:id",
		} {
			home.GET(path, getContent)
			home.POST(path, getContent)
		}

		home.POST("/UpdateNotificationReadTime", requireAuth, updateReadTime)
		home.POST("/UpdateNotificationReadTimeAsync", requireAuth, updateReadTime)

		home.GET("/GetMultiLiveRestrictionNotification", multiLiveRestriction)
		home.POST("/GetMultiLiveRestrictionNotification", multiLiveRestriction)
		home.GET("/GetMultiLiveRestrictionNotificationAsync", multiLiveRestriction)
		home.POST("/GetMultiLiveRestrictionNotificationAsync", multiLiveRestriction)

		home.POST("/CheckReceiveLoginBonus", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			results, updates, err := dataSvc.CheckReceiveLoginBonus(c.Request.Context(), p.AccountID)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOKCompressed(c, results, updates, nil, nil, true, true)
		})

		home.POST("/CheckEexternalPayment", requireAuth, func(c *gin.Context) {
			WriteOK(c, &protocol.EexternalPaymentResult{
				ReceivedJewelShopItemMasterIds: []int64{},
			}, nil, nil, nil)
		})
	}
}

func readNotificationID(c *gin.Context) int64 {
	for _, key := range []string{"mNotificationId", "notificationId", "id"} {
		if raw := c.Query(key); raw != "" {
			if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
				return v
			}
		}
	}
	if c.Request != nil && c.Request.Body != nil && c.Request.ContentLength != 0 {
		body, err := io.ReadAll(c.Request.Body)
		if err == nil && len(body) > 0 {
			var scalar int64
			if msgpack.Unmarshal(body, &scalar) == nil && scalar > 0 {
				return scalar
			}
			var arr []int64
			if msgpack.Unmarshal(body, &arr) == nil && len(arr) > 0 && arr[0] > 0 {
				return arr[0]
			}
		}
	}
	if raw := c.Param("id"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			return v
		}
	}
	return 0
}
