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

// RegisterAccountLoginRoutes registers routes from AccountController and LoginController.
func RegisterAccountLoginRoutes(r *gin.Engine, svc *service.Container) {
	acctSvc := service.NewAccountService(svc)
	requireAuth := auth.RequireSession(svc.DB)

	acct := r.Group("/api/Account")
	{
		acct.POST("/Register", func(c *gin.Context) {
			payload, err := apiwire.ReadRequest[protocol.RegisterPayload](c)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
			token, err := acctSvc.Register(c.Request.Context(), payload, apiwire.ExtractClientInfo(c))
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.AccountRegistResult{
				Token:     token,
				ErrorType: protocol.AccountRegisterErrorTypes_None,
			}, nil, nil, nil)
		})

		acct.POST("/Authenticate", func(c *gin.Context) {
			payload, err := apiwire.ReadRequest[protocol.AuthenticatePayload](c)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
			token, banLevel, err := acctSvc.Authenticate(c.Request.Context(), payload, apiwire.ExtractClientInfo(c))
			if err != nil {
				if errors.Is(err, service.ErrAccountBanned) {
					c.Status(http.StatusUnauthorized)
					return
				}
				c.Status(http.StatusInternalServerError)
				return
			}
			if token == "" {
				c.Status(http.StatusUnauthorized)
				return
			}
			WriteOK(c, &protocol.AuthenticateResult{
				Token:       token,
				BanLevel:    banLevel,
				WarnedUntil: nil,
			}, nil, nil, nil)
		})

		acct.POST("/GetConfirmationCode", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			res, err := acctSvc.GetOrCreateConfirmationCode(c.Request.Context(), p.AccountID)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOKCompressed(c, res, nil, nil, nil, true, false)
		})

		getCurrentUser := func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			user, err := acctSvc.GetCurrentUser(c.Request.Context(), p.AccountID)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.UserResult{User: user}, nil, nil, nil)
		}
		acct.GET("/GetCurrentUserData", requireAuth, getCurrentUser)
		acct.POST("/GetCurrentUserData", requireAuth, getCurrentUser)

		acct.POST("/UpdateBirthDate", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[protocol.RegisterBirthDayPayload](c)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
			pref, err := acctSvc.UpdateBirthDate(c.Request.Context(), p.AccountID, payload.BirthDate)
			if err != nil {
				if errors.Is(err, service.ErrInvalidBirthDate) {
					WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, err.Error())
					return
				}
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{pref}, nil, nil)
		})

		acct.POST("/ConnectAccount", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[protocol.AccountConnectPayload](c)
			if err != nil {
				WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
				return
			}
			success, err := acctSvc.ConnectAccount(c.Request.Context(), p.AccountID, payload.Provider, payload.Token)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, nil, nil, nil)
		})

		acct.POST("/Delete", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			if err := acctSvc.DeleteAccount(c.Request.Context(), p.AccountID); err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, nil, nil, nil)
		})

		acct.POST("/DisconnectAccount/:provider", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			providerVal, err := strconv.ParseInt(c.Param("provider"), 10, 32)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
			success, err := acctSvc.DisconnectAccount(c.Request.Context(), p.AccountID, protocol.AuthenticationProviders(providerVal))
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, nil, nil, nil)
		})

		acct.GET("/GetPrecedenceTransitionToken", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			WriteOK(c, &protocol.TransitionTokenResult{
				Token: acctSvc.CreateTransitionToken(p.AccountID, "precedence"),
			}, nil, nil, nil)
		})

		acct.GET("/GetRoootTransitionToken", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			WriteOK(c, &protocol.TransitionTokenResult{
				Token: acctSvc.CreateTransitionToken(p.AccountID, "rooot"),
			}, nil, nil, nil)
		})

		acct.POST("/TakeOverWithAccountConnect", func(c *gin.Context) {
			payload, err := apiwire.ReadRequest[protocol.AccountConnectPayload](c)
			if err != nil {
				WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
				return
			}
			res, err := acctSvc.TakeOverWithAccountConnect(c.Request.Context(), payload.Provider, payload.Token)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, res, nil, nil, nil)
		})

		acct.POST("/GetTakeOverAccount", func(c *gin.Context) {
			payload, err := apiwire.ReadRequest[protocol.TakeOverAccountPayload](c)
			if err != nil {
				WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
				return
			}
			res, err := acctSvc.GetTakeOverAccount(c.Request.Context(), payload.LinkageCode, payload.Password)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, res, nil, nil, nil)
		})

		acct.POST("/RegisterTakeOverPassword", requireAuth, func(c *gin.Context) {
			p, ok := MustPrincipal(c)
			if !ok {
				return
			}
			payload, err := apiwire.ReadRequest[protocol.RegisterTakeOverPasswordPayload](c)
			if err != nil {
				WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
				return
			}
			res, err := acctSvc.RegisterTakeOverPassword(c.Request.Context(), p.AccountID, payload.Password)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			WriteOK(c, res, nil, nil, nil)
		})
	}

	r.POST("/api/Login", func(c *gin.Context) {
		if c.Request.ContentLength > 0 {
			if _, err := apiwire.ReadRequest[protocol.LoginPayload](c); err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
		}
		res, err := acctSvc.Login(c.Request.Context(), apiwire.ExtractToken(c))
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		if res == nil {
			c.Status(http.StatusUnauthorized)
			return
		}
		WriteOK(c, res, nil, nil, nil)
	})
}
