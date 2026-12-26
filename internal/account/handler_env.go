package account

import (
	"net/http"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// Environment, Maintenance, and Payments Routes ///////////////////

// registerEnvMaintenanceRoutes registers EnvironmentController, MaintenanceController,
// and PaymentsController routes.
func (h *Handler) registerEnvMaintenanceRoutes(r *gin.Engine) {
	h.registerEnvironmentRoutes(r)
	h.registerMaintenanceRoutes(r)
	h.registerPaymentsRoutes(r)
}

/////////////////// Environment Routes ///////////////////

// registerEnvironmentRoutes registers GET/POST environment and ping endpoints.
func (h *Handler) registerEnvironmentRoutes(r *gin.Engine) {
	env := r.Group("/api/Environment")
	{
		getEnv := func(c *gin.Context) {
			apiBase := "http://" + c.Request.Host
			if c.Request.TLS != nil {
				apiBase = "https://" + c.Request.Host
			}
			result := []any{
				"2.30.1",
				"1.96.0",
				apiBase,
				apiBase + "/api/Maintenance",
				nil,
				false,
				apiBase + "/master-data/production",
				apiBase,
				apiBase,
				false,
				apiBase,
				apiBase,
				apiBase,
			}
			if strings.EqualFold(c.Query("format"), "json") {
				c.JSON(http.StatusOK, gin.H{
					"applicationVersion":     "2.30.1",
					"assetVersion":           "1.96.0",
					"apiEndpoint":            apiBase,
					"maintenanceApiEndpoint": apiBase + "/api/Maintenance",
					"newsApiEndpoint":        nil,
					"isMaintenance":          false,
					"masterDataUrl":          apiBase + "/master-data/production",
					"staticContentUrl":       apiBase,
					"assetUrl":               apiBase,
					"isAppReview":            false,
					"photoContentUrl":        apiBase,
					"multiRealTimeServerUrl": apiBase,
					"externalPaymentUrl":     apiBase,
				})
				return
			}
			httpwire.WriteOK(c, result, nil, nil, nil)
		}

		ping := func(c *gin.Context) {
			httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, nil, nil, nil)
		}

		env.GET("", getEnv)
		env.POST("", getEnv)
		env.GET("/Ping", ping)
		env.POST("/Ping", ping)
	}
}

/////////////////// Maintenance Routes ///////////////////

// registerMaintenanceRoutes registers GET/POST maintenance status endpoints.
func (h *Handler) registerMaintenanceRoutes(r *gin.Engine) {
	maint := r.Group("/api/Maintenance")
	{
		getMaint := func(c *gin.Context) {
			res := gin.H{
				"isMaintenance":     false,
				"title":             "服务器维护中",
				"message":           "服务器正在维护，请稍后再试。",
				"startAt":           nil,
				"endAt":             nil,
				"retryAfterSeconds": 300,
			}
			wantsHTML := strings.EqualFold(c.Query("format"), "html") ||
				strings.Contains(strings.ToLower(c.GetHeader("Accept")), "text/html")
			if wantsHTML {
				c.Data(http.StatusOK, "text/html; charset=utf-8",
					[]byte("<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width\"><title></title></head><body><main><h1></h1><p></p></main></body></html>"))
				return
			}
			c.JSON(http.StatusOK, res)
		}

		maint.GET("", getMaint)
		maint.POST("", getMaint)
	}
}

/////////////////// Payments Routes ///////////////////

// registerPaymentsRoutes registers unsupported external payment receipt endpoints.
func (h *Handler) registerPaymentsRoutes(r *gin.Engine) {
	// PaymentsController: external payment receipt verification is unsupported in OSS.
	payments := r.Group("/api/payments/process")
	{
		reject := func(provider string) gin.HandlerFunc {
			return func(c *gin.Context) {
				if h.svc.Logger != nil {
					h.svc.Logger.Sugar().Debugf("External payment receipt rejected provider=%s reason=unsupported", provider)
				}
				c.Status(http.StatusBadRequest)
			}
		}
		payments.POST("/appstore", reject("appstore"))
		payments.POST("/googleplay", reject("googleplay"))
	}
}
