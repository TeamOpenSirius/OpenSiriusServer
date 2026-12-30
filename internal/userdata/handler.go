package userdata

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
	"github.com/vmihailenco/msgpack/v5"
)

/////////////////// Route Registration and Handler Type ///////////////////

// Handler exposes HTTP handlers for master data, user data, and Home endpoints.
type Handler struct {
	svc *Service
}

// NewHandler constructs a userdata Handler with a Service using the supplied hooks.
func NewHandler(d *deps.Deps, hooks Hooks) *Handler {
	return &Handler{svc: NewService(d, hooks)}
}

// RegisterRoutes mounts /api/data/master, /api/data/user, and /api/Home/* routes on r.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	h := NewHandler(d, hooks)
	requireAuth := auth.RequireSession(d.DB)

	data := r.Group("/api/data")
	{
		data.GET("/master", h.GetMaster)
		data.POST("/master", h.GetMaster)
		data.GET("/user", requireAuth, h.GetUser)
		data.POST("/user", requireAuth, h.GetUser)
	}

	r.GET("/master-data/production/*filepath", h.ServeMasterDataFile)
	r.HEAD("/master-data/production/*filepath", h.ServeMasterDataFile)

	home := r.Group("/api/Home")
	{
		home.POST("/GetNotificationsAsync", requireAuth, h.GetNotifications)
		home.GET("/GetNotifications", requireAuth, h.GetNotifications)
		home.POST("/GetNotifications", requireAuth, h.GetNotifications)

		home.GET("/GetNotificationsAnonymous", h.GetAnonymousNotifications(false))
		home.POST("/GetNotificationsAnonymous", h.GetAnonymousNotifications(false))
		home.GET("/GetNotificationsAnonymousAsync", h.GetAnonymousNotifications(false))
		home.POST("/GetNotificationsAnonymousAsync", h.GetAnonymousNotifications(false))
		home.GET("/GetNotificationsInTitleAsync", h.GetAnonymousNotifications(true))
		home.POST("/GetNotificationsInTitleAsync", h.GetAnonymousNotifications(true))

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
			home.GET(path, h.GetNotificationContent)
			home.POST(path, h.GetNotificationContent)
		}

		home.POST("/UpdateNotificationReadTime", requireAuth, h.UpdateNotificationReadTime)
		home.POST("/UpdateNotificationReadTimeAsync", requireAuth, h.UpdateNotificationReadTime)

		home.GET("/GetMultiLiveRestrictionNotification", h.GetMultiLiveRestrictionNotification)
		home.POST("/GetMultiLiveRestrictionNotification", h.GetMultiLiveRestrictionNotification)
		home.GET("/GetMultiLiveRestrictionNotificationAsync", h.GetMultiLiveRestrictionNotification)
		home.POST("/GetMultiLiveRestrictionNotificationAsync", h.GetMultiLiveRestrictionNotification)

		home.POST("/CheckReceiveLoginBonus", requireAuth, h.CheckReceiveLoginBonus)
		home.POST("/CheckEexternalPayment", requireAuth, h.CheckEexternalPayment)
	}
}

/////////////////// Data Handlers ///////////////////

// GetMaster handles GET and POST /api/data/master.
func (h *Handler) GetMaster(c *gin.Context) {
	httpwire.WriteOK(c, h.svc.BuildMasterDataManifest(), nil, nil, nil)
}

// ServeMasterDataFile handles GET and HEAD /master-data/production/*filepath.
func (h *Handler) ServeMasterDataFile(c *gin.Context) {
	reqPath := strings.TrimPrefix(c.Param("filepath"), "/")
	if reqPath == "" || strings.Contains(reqPath, "..") || strings.ContainsRune(reqPath, '\\') {
		c.Status(http.StatusNotFound)
		return
	}

	mdCfg := h.svc.d.Config.MasterData
	var target string

	if serveDir := strings.TrimSpace(mdCfg.ServeDir); serveDir != "" {
		rel := strings.TrimPrefix(reqPath, "game-api-v1/")
		absRoot, err1 := filepath.Abs(serveDir)
		candidate, err2 := filepath.Abs(filepath.Join(serveDir, filepath.FromSlash(rel)))
		if err1 == nil && err2 == nil && strings.HasPrefix(candidate, absRoot+string(filepath.Separator)) {
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
				target = candidate
			}
		}
	}

	if target == "" {
		fp := strings.TrimSpace(mdCfg.FilePath)
		uri := strings.TrimPrefix(strings.TrimSpace(mdCfg.URI), "/")
		if fp != "" && (reqPath == uri || filepath.Base(reqPath) == filepath.Base(fp)) {
			if st, err := os.Stat(fp); err == nil && !st.IsDir() {
				target = fp
			}
		}
	}

	if target == "" {
		c.Status(http.StatusNotFound)
		return
	}

	base := filepath.Base(target)
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", "attachment; filename="+base+"; filename*=UTF-8''"+base)
	http.ServeFile(c.Writer, c.Request, target)
}

// GetUser handles GET and POST /api/data/user.
func (h *Handler) GetUser(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	objs, err := h.svc.BuildUserDataSnapshot(c.Request.Context(), p.AccountID)
	if err != nil {
		httpwire.WriteOKCompressed(c, []any{}, nil, nil, nil, true, false)
		return
	}
	httpwire.WriteOKCompressed(c, objs, nil, nil, nil, true, false)
}

/////////////////// Home Notification Handlers ///////////////////

// GetNotifications handles authenticated notification list requests.
func (h *Handler) GetNotifications(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	res, err := h.svc.GetNotifications(c.Request.Context(), p.AccountID)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOKCompressed(c, res, nil, nil, nil, true, false)
}

// GetAnonymousNotifications returns an anonymous notification handler closure.
func (h *Handler) GetAnonymousNotifications(inTitle bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		res, err := h.svc.GetAnonymousNotifications(c.Request.Context(), inTitle)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		httpwire.WriteOKCompressed(c, res, nil, nil, nil, true, false)
	}
}

// GetNotificationContent handles notification content detail requests.
func (h *Handler) GetNotificationContent(c *gin.Context) {
	id := readNotificationID(c)
	res, err := h.svc.GetNotificationContent(c.Request.Context(), id)
	if err != nil || res == nil {
		_ = apiwire.Result{
			StatusCode: http.StatusNotFound,
			Payload:    &protocol.NotificationContentResult{},
		}.Write(c)
		return
	}
	httpwire.WriteOK(c, res, nil, nil, nil)
}

// UpdateNotificationReadTime handles notification read-time updates.
func (h *Handler) UpdateNotificationReadTime(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.ReadNotificationPayload](c)
	if err != nil || payload.ReadAt.IsZero() {
		httpwire.WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid read notification payload")
		return
	}
	updated, err := h.svc.UpdateNotificationReadTime(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		var de *DomainError
		if errors.As(err, &de) {
			httpwire.WriteFault(c, de.StatusCode, int32(de.StatusCode), de.Reason)
			return
		}
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{updated}, nil, nil)
}

// GetMultiLiveRestrictionNotification returns the multi-live restriction flag list.
func (h *Handler) GetMultiLiveRestrictionNotification(c *gin.Context) {
	httpwire.WriteOK(c, []any{false}, nil, nil, nil)
}

// CheckReceiveLoginBonus handles POST /api/Home/CheckReceiveLoginBonus.
func (h *Handler) CheckReceiveLoginBonus(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	results, updates, err := h.svc.CheckReceiveLoginBonus(c.Request.Context(), p.AccountID)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOKCompressed(c, results, updates, nil, nil, true, true)
}

// CheckEexternalPayment handles POST /api/Home/CheckEexternalPayment.
func (h *Handler) CheckEexternalPayment(c *gin.Context) {
	httpwire.WriteOK(c, &protocol.EexternalPaymentResult{
		ReceivedJewelShopItemMasterIds: []int64{},
	}, nil, nil, nil)
}

/////////////////// Notification Payload Helpers ///////////////////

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
