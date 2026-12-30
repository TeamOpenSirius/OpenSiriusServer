package account

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// Handler and Route Registration ///////////////////

// Handler exposes HTTP handlers for account, login, player, profile, and environment endpoints.
type Handler struct {
	svc *Service
}

// NewHandler constructs an account Handler using the supplied dependencies and hooks.
func NewHandler(d *deps.Deps, hooks Hooks) *Handler {
	return &Handler{svc: NewService(d, hooks)}
}

// RegisterRoutes mounts Account, Login, Player, Profiles, Environment, Maintenance,
// and Payments routes on r.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	handler := NewHandler(d, hooks)
	handler.registerAccountLoginRoutes(r)
	handler.registerPlayerProfileRoutes(r)
	handler.registerEnvMaintenanceRoutes(r)
}

// registerAccountLoginRoutes registers AccountController and LoginController routes.
func (h *Handler) registerAccountLoginRoutes(r *gin.Engine) {
	requireAuth := auth.RequireSession(h.svc.DB)

	acct := r.Group("/api/Account")
	{
		acct.POST("/Register", h.registerAccount)
		acct.POST("/Authenticate", h.authenticateAccount)
		acct.POST("/GetConfirmationCode", requireAuth, h.getConfirmationCode)
		acct.GET("/GetCurrentUserData", requireAuth, h.getCurrentUserData)
		acct.POST("/GetCurrentUserData", requireAuth, h.getCurrentUserData)
		acct.POST("/UpdateBirthDate", requireAuth, h.updateBirthDate)
		acct.POST("/ConnectAccount", requireAuth, h.connectAccount)
		acct.POST("/Delete", requireAuth, h.deleteAccount)
		acct.POST("/DisconnectAccount/:provider", requireAuth, h.disconnectAccount)
		acct.GET("/GetPrecedenceTransitionToken", requireAuth, h.getPrecedenceTransitionToken)
		acct.GET("/GetRoootTransitionToken", requireAuth, h.getRoootTransitionToken)
		acct.POST("/TakeOverWithAccountConnect", h.takeOverWithAccountConnect)
		acct.POST("/GetTakeOverAccount", h.getTakeOverAccount)
		acct.POST("/RegisterTakeOverPassword", requireAuth, h.registerTakeOverPassword)
	}

	r.POST("/api/Login", h.login)
}

/////////////////// Registration and Authentication Handlers ///////////////////

// registerAccount handles POST /api/Account/Register.
func (h *Handler) registerAccount(c *gin.Context) {
	if !h.svc.Config.Game.IsRegistrationEnabled() {
		httpwire.WriteFault(c, http.StatusForbidden, http.StatusForbidden, "registration disabled")
		return
	}
	payload, err := apiwire.ReadRequest[protocol.RegisterPayload](c)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	token, err := h.svc.Register(c.Request.Context(), payload, apiwire.ExtractClientInfo(c))
	if err != nil {
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.AccountRegistResult{
		Token:     token,
		ErrorType: protocol.AccountRegisterErrorTypes_None,
	}, nil, nil, nil)
}

// authenticateAccount handles POST /api/Account/Authenticate.
func (h *Handler) authenticateAccount(c *gin.Context) {
	payload, err := apiwire.ReadRequest[protocol.AuthenticatePayload](c)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	token, banLevel, err := h.svc.Authenticate(c.Request.Context(), payload, apiwire.ExtractClientInfo(c))
	if err != nil {
		if errors.Is(err, ErrAccountBanned) {
			c.Status(http.StatusUnauthorized)
			return
		}
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}
	if token == "" {
		c.Status(http.StatusUnauthorized)
		return
	}
	httpwire.WriteOK(c, &protocol.AuthenticateResult{
		Token:       token,
		BanLevel:    banLevel,
		WarnedUntil: nil,
	}, nil, nil, nil)
}

// login handles POST /api/Login.
func (h *Handler) login(c *gin.Context) {
	if c.Request.ContentLength > 0 {
		if _, err := apiwire.ReadRequest[protocol.LoginPayload](c); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
	}
	res, err := h.svc.Login(c.Request.Context(), apiwire.ExtractToken(c))
	if err != nil {
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}
	if res == nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	httpwire.WriteOK(c, res, nil, nil, nil)
}

/////////////////// Current User and Confirmation Code Handlers ///////////////////

// getConfirmationCode handles POST /api/Account/GetConfirmationCode.
func (h *Handler) getConfirmationCode(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	res, err := h.svc.GetOrCreateConfirmationCode(c.Request.Context(), p.AccountID)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOKCompressed(c, res, nil, nil, nil, true, false)
}

// getCurrentUserData handles GET and POST /api/Account/GetCurrentUserData.
func (h *Handler) getCurrentUserData(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	user, err := h.svc.GetCurrentUser(c.Request.Context(), p.AccountID)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.UserResult{User: user}, nil, nil, nil)
}

// updateBirthDate handles POST /api/Account/UpdateBirthDate.
func (h *Handler) updateBirthDate(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.RegisterBirthDayPayload](c)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	pref, err := h.svc.UpdateBirthDate(c.Request.Context(), p.AccountID, payload.BirthDate)
	if err != nil {
		if errors.Is(err, ErrInvalidBirthDate) {
			httpwire.WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, err.Error())
			return
		}
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{pref}, nil, nil)
}

/////////////////// Account Linking and Deletion Handlers ///////////////////

// connectAccount handles POST /api/Account/ConnectAccount.
func (h *Handler) connectAccount(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.AccountConnectPayload](c)
	if err != nil {
		httpwire.WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
		return
	}
	success, err := h.svc.ConnectAccount(c.Request.Context(), p.AccountID, payload.Provider, payload.Token)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, nil, nil, nil)
}

// deleteAccount handles POST /api/Account/Delete.
func (h *Handler) deleteAccount(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	if err := h.svc.DeleteAccount(c.Request.Context(), p.AccountID); err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, nil, nil, nil)
}

// disconnectAccount handles POST /api/Account/DisconnectAccount/:provider.
func (h *Handler) disconnectAccount(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	providerVal, err := strconv.ParseInt(c.Param("provider"), 10, 32)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	success, err := h.svc.DisconnectAccount(c.Request.Context(), p.AccountID, protocol.AuthenticationProviders(providerVal))
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: success}, nil, nil, nil)
}

/////////////////// Transition Token and Takeover Handlers ///////////////////

// getPrecedenceTransitionToken handles GET /api/Account/GetPrecedenceTransitionToken.
func (h *Handler) getPrecedenceTransitionToken(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	httpwire.WriteOK(c, &protocol.TransitionTokenResult{
		Token: h.svc.CreateTransitionToken(p.AccountID, "precedence"),
	}, nil, nil, nil)
}

// getRoootTransitionToken handles GET /api/Account/GetRoootTransitionToken.
func (h *Handler) getRoootTransitionToken(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	httpwire.WriteOK(c, &protocol.TransitionTokenResult{
		Token: h.svc.CreateTransitionToken(p.AccountID, "rooot"),
	}, nil, nil, nil)
}

// takeOverWithAccountConnect handles POST /api/Account/TakeOverWithAccountConnect.
func (h *Handler) takeOverWithAccountConnect(c *gin.Context) {
	payload, err := apiwire.ReadRequest[protocol.AccountConnectPayload](c)
	if err != nil {
		httpwire.WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
		return
	}
	res, err := h.svc.TakeOverWithAccountConnect(c.Request.Context(), payload.Provider, payload.Token)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, res, nil, nil, nil)
}

// getTakeOverAccount handles POST /api/Account/GetTakeOverAccount.
func (h *Handler) getTakeOverAccount(c *gin.Context) {
	payload, err := apiwire.ReadRequest[protocol.TakeOverAccountPayload](c)
	if err != nil {
		httpwire.WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
		return
	}
	res, err := h.svc.GetTakeOverAccount(c.Request.Context(), payload.LinkageCode, payload.Password)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, res, nil, nil, nil)
}

// registerTakeOverPassword handles POST /api/Account/RegisterTakeOverPassword.
func (h *Handler) registerTakeOverPassword(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.RegisterTakeOverPasswordPayload](c)
	if err != nil {
		httpwire.WriteFault(c, http.StatusBadRequest, http.StatusBadRequest, "invalid payload")
		return
	}
	res, err := h.svc.RegisterTakeOverPassword(c.Request.Context(), p.AccountID, payload.Password)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, res, nil, nil, nil)
}
