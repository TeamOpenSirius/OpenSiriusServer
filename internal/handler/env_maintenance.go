package handler

import (
	"net/http"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterEnvMaintenanceRoutes registers routes from EnvironmentController, MaintenanceController, and PaymentsController.
func RegisterEnvMaintenanceRoutes(r *gin.Engine, svc *service.Container) {
	env := r.Group("/api/Environment")
	{
		getEnv := func(c *gin.Context) {
			apiBase := "http://" + c.Request.Host
			if c.Request.TLS != nil {
				apiBase = "https://" + c.Request.Host
			}
			result := &protocol.EnvironmentResult{
				ApplicationVersion:     "2.30.1",
				AssetVersion:           "1.96.0",
				ApiEndpoint:            apiBase,
				MaintenanceApiEndpoint: apiBase + "/api/Maintenance",
				NewsApiEndpoint:        apiBase + "/api/Home",
				IsMaintenance:          false,
				MasterDataUrl:          apiBase + "/master-data/production",
				StaticContentUrl:       apiBase,
				AssetUrl:               apiBase,
				IsAppReview:            false,
				PhotoContentUrl:        apiBase,
				MultiRealTimeServerUrl: apiBase,
				ExternalPaymentUrl:     apiBase,
			}
			if strings.EqualFold(c.Query("format"), "json") {
				c.JSON(http.StatusOK, result)
				return
			}
			WriteOK(c, result, nil, nil, nil)
		}

		ping := func(c *gin.Context) {
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, nil, nil, nil)
		}

		env.GET("", getEnv)
		env.POST("", getEnv)
		env.GET("/Ping", ping)
		env.POST("/Ping", ping)
	}

	maint := r.Group("/api/Maintenance")
	{
		getMaint := func(c *gin.Context) {
			res := gin.H{
				"IsMaintenance":     false,
				"Title":             "",
				"Message":           "",
				"StartAt":           nil,
				"EndAt":             nil,
				"RetryAfterSeconds": 0,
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

	// PaymentsController: external payment receipt verification is unsupported in OSS.
	payments := r.Group("/api/payments/process")
	{
		reject := func(provider string) gin.HandlerFunc {
			return func(c *gin.Context) {
				if svc.Logger != nil {
					svc.Logger.Sugar().Debugf("External payment receipt rejected provider=%s reason=unsupported", provider)
				}
				c.Status(http.StatusBadRequest)
			}
		}
		payments.POST("/appstore", reject("appstore"))
		payments.POST("/googleplay", reject("googleplay"))
	}
}
