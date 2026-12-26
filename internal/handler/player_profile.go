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

// RegisterPlayerProfileRoutes registers routes from PlayerController and ProfilesController.
func RegisterPlayerProfileRoutes(r *gin.Engine, svc *service.Container) {
	dataSvc := service.NewUserDataService(svc)
	accountSvc := service.NewAccountService(svc)
	requireAuth := auth.RequireSession(svc.DB)

	player := r.Group("/api/Player", requireAuth)
	{
		player.POST("/RecoverStaminaByJewel", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			times, err := strconv.Atoi(c.Query("times"))
			if err != nil || times <= 0 || times > service.MaxStaminaRecoverTimesPerRequest {
				WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid times")
				return
			}
			updatedUser, updatedCurrency, err := dataSvc.RecoverStaminaByJewel(c.Request.Context(), p.AccountID, int32(times))
			if err != nil {
				var de *service.DomainError
				if errors.As(err, &de) {
					WriteFault(c, de.StatusCode, int32(de.StatusCode), de.Reason)
					return
				}
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{updatedUser, updatedCurrency}, nil, nil)
		})

		player.POST("/UpdateHomeDisplayPreference", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[protocol.UpdateHomeDisplayPreferencePayload](c)
			if err != nil || !accountSvc.ValidateHomeDisplayPreference(payload) {
				writePlayerApiFailure(c, http.StatusBadRequest)
				return
			}
			updated, err := dataSvc.UpdateHomeDisplayPreference(c.Request.Context(), p.AccountID, payload)
			if err != nil {
				writePlayerApiFailure(c, http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []protocol.IDataObjectUnion{{Value: updated}}, nil, nil)
		})

		player.POST("/SetHomeBGM", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			bgmID, err1 := strconv.ParseInt(c.Query("mHomeBGMId"), 10, 64)
			selRaw, err2 := strconv.ParseInt(c.Query("selectionType"), 10, 32)
			detailID, err3 := strconv.ParseInt(c.Query("mHomeBGMDetailId"), 10, 64)
			selType := protocol.HomeBGMSelectionTypes(selRaw)
			if err1 != nil || err2 != nil || (c.Query("mHomeBGMDetailId") != "" && err3 != nil) ||
				bgmID <= 0 || detailID < 0 ||
				(selType != protocol.HomeBGMSelectionTypes_UserSelect && selType != protocol.HomeBGMSelectionTypes_Random) {
				WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid home bgm parameters")
				return
			}
			updated, err := dataSvc.SetHomeBGM(c.Request.Context(), p.AccountID, bgmID, selType, detailID)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{updated}, nil, nil)
		})

		player.POST("/UpdateTutorial", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[protocol.UpdateTutorialPayload](c)
			if err != nil || !accountSvc.IsAllowedTutorialStatus(payload.TutorialStatus) {
				writePlayerApiFailure(c, http.StatusBadRequest)
				return
			}
			updated, err := dataSvc.UpdateTutorial(c.Request.Context(), p.AccountID, payload.TutorialStatus)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOKCompressed(c, &protocol.BooleanResult{IsSuccess: true}, []protocol.IDataObjectUnion{{Value: updated}}, nil, nil, false, true)
		})

		updateTime := func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			updated, err := dataSvc.UpdateSplashLastDisplayTime(c.Request.Context(), p.AccountID, svc.Clock.NowUTC())
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOKCompressed(c, &protocol.BooleanResult{IsSuccess: true}, []any{updated}, nil, nil, false, true)
		}
		player.POST("/UpdateSplashLastDisplayTime", updateTime)
		player.POST("/UpdateHomeLastTransitionTime", updateTime)

		player.POST("/UpdateGameHintRead", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[protocol.UpdateGameHintPayload](c)
			if err != nil || len(payload.Categories) == 0 {
				WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
				return
			}
			hints, err := dataSvc.MarkGameHintsRead(c.Request.Context(), p.AccountID, payload.Categories)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			updates := make([]any, 0, len(hints))
			for _, h := range hints {
				updates = append(updates, h)
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, updates, nil, nil)
		})

		player.POST("/ReleasePlayerRankCap", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			updates, err := dataSvc.ReleasePlayerRankCap(c.Request.Context(), p.AccountID)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, updates, nil, nil)
		})

		player.POST("/UpdateCapedPlayerRankAnnounce", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			updated, err := dataSvc.UpdateCapedPlayerRankAnnounce(c.Request.Context(), p.AccountID)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{updated}, nil, nil)
		})
	}

	profiles := r.Group("/api/Profiles", requireAuth)
	{
		profiles.POST("/Edit", func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[protocol.EditUserProfilePayload](c)
			if err != nil || !accountSvc.ValidateEditProfile(payload) {
				writePlayerApiFailure(c, http.StatusBadRequest)
				return
			}
			updated, err := dataSvc.EditProfile(c.Request.Context(), p.AccountID, payload)
			if err != nil {
				var de *service.DomainError
				if errors.As(err, &de) {
					writePlayerApiFailure(c, de.StatusCode)
					return
				}
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []protocol.IDataObjectUnion{{Value: updated}}, nil, nil)
		})
	}
}

func writePlayerApiFailure(c *gin.Context, statusCode int) {
	_ = apiwire.Result{
		StatusCode: statusCode,
		Payload:    &protocol.BooleanResult{IsSuccess: false},
		Updates:    []any{},
		Deletes:    []any{},
		Effects:    []any{},
	}.Write(c)
}
