package account

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

/////////////////// Player and Profile Route Registration ///////////////////

// registerPlayerProfileRoutes registers PlayerController and ProfilesController routes.
func (h *Handler) registerPlayerProfileRoutes(r *gin.Engine) {
	requireAuth := auth.RequireSession(h.svc.DB)

	player := r.Group("/api/Player", requireAuth)
	{
		player.POST("/RecoverStaminaByJewel", h.recoverStaminaByJewel)
		player.POST("/UpdateHomeDisplayPreference", h.updateHomeDisplayPreference)
		player.POST("/SetHomeBGM", h.setHomeBGM)
		player.POST("/UpdateTutorial", h.updateTutorial)
		player.POST("/UpdateSplashLastDisplayTime", h.updateHomeTransitionTime)
		player.POST("/UpdateHomeLastTransitionTime", h.updateHomeTransitionTime)
		player.POST("/UpdateGameHintRead", h.updateGameHintRead)
		player.POST("/ReleasePlayerRankCap", h.releasePlayerRankCap)
		player.POST("/UpdateCapedPlayerRankAnnounce", h.updateCapedPlayerRankAnnounce)
	}

	profiles := r.Group("/api/Profiles", requireAuth)
	{
		profiles.POST("/Edit", h.editProfile)
	}
}

/////////////////// Player Stamina and Home Preference Handlers ///////////////////

// recoverStaminaByJewel handles POST /api/Player/RecoverStaminaByJewel.
func (h *Handler) recoverStaminaByJewel(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	times, err := strconv.Atoi(c.Query("times"))
	if err != nil || times <= 0 || times > int(MaxPlayerStaminaRecoveryTimes) {
		writePlayerAPIFailure(c, http.StatusBadRequest)
		return
	}
	updatedUser, updatedCurrency, err := h.svc.RecoverStaminaByJewel(c.Request.Context(), p.AccountID, int32(times))
	if err != nil {
		if isDomainError(err) {
			writePlayerAPIFailure(c, domainErrorStatus(err, http.StatusInternalServerError))
			return
		}
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []protocol.IDataObjectUnion{
		{Key: 0, Value: updatedUser},
		{Key: 128, Value: updatedCurrency},
	}, nil, nil)
}

// updateHomeDisplayPreference handles POST /api/Player/UpdateHomeDisplayPreference.
func (h *Handler) updateHomeDisplayPreference(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.UpdateHomeDisplayPreferencePayload](c)
	if err != nil || !h.svc.ValidateHomeDisplayPreference(payload) {
		writePlayerAPIFailure(c, http.StatusBadRequest)
		return
	}
	updated, err := h.svc.UpdateHomeDisplayPreference(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		writePlayerAPIFailure(c, http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true},
		[]protocol.IDataObjectUnion{{Key: 3, Value: updated}}, nil, nil)
}

// setHomeBGM handles POST /api/Player/SetHomeBGM.
func (h *Handler) setHomeBGM(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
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
		writePlayerAPIFailure(c, http.StatusBadRequest)
		return
	}
	updated, err := h.svc.SetHomeBGM(c.Request.Context(), p.AccountID, bgmID, selType, detailID)
	if err != nil {
		if isDomainError(err) {
			writePlayerAPIFailure(c, domainErrorStatus(err, http.StatusInternalServerError))
			return
		}
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true},
		[]protocol.IDataObjectUnion{{Key: 161, Value: updated}}, nil, nil)
}

/////////////////// Tutorial, Transition, and Hint Handlers ///////////////////

// updateTutorial handles POST /api/Player/UpdateTutorial.
func (h *Handler) updateTutorial(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.UpdateTutorialPayload](c)
	if err != nil || !h.svc.IsAllowedTutorialStatus(payload.TutorialStatus) {
		writePlayerAPIFailure(c, http.StatusBadRequest)
		return
	}
	updated, err := h.svc.UpdateTutorial(c.Request.Context(), p.AccountID, payload.TutorialStatus)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	clearPlayerUserBalances(updated)
	httpwire.WriteOKCompressed(c, &protocol.BooleanResult{IsSuccess: true},
		[]protocol.IDataObjectUnion{{Key: 0, Value: updated}}, nil, nil, false, true)
}

// updateHomeTransitionTime handles splash and home transition timestamp updates.
func (h *Handler) updateHomeTransitionTime(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	updated, err := h.svc.UpdateHomeTransitionTime(c.Request.Context(), p.AccountID, h.svc.Now())
	if err != nil {
		if isDomainError(err) {
			writePlayerAPIFailure(c, domainErrorStatus(err, http.StatusInternalServerError))
			return
		}
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOKCompressed(c, &protocol.BooleanResult{IsSuccess: true},
		[]protocol.IDataObjectUnion{{Key: 0, Value: updated}}, nil, nil, false, true)
}

// updateGameHintRead handles POST /api/Player/UpdateGameHintRead.
func (h *Handler) updateGameHintRead(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.UpdateGameHintPayload](c)
	if err != nil || len(payload.Categories) == 0 {
		writePlayerAPIFailure(c, http.StatusBadRequest)
		return
	}
	hints, err := h.svc.MarkGameHintsRead(c.Request.Context(), p.AccountID, payload.Categories)
	if err != nil {
		if isDomainError(err) {
			writePlayerAPIFailure(c, domainErrorStatus(err, http.StatusInternalServerError))
			return
		}
		c.Status(http.StatusInternalServerError)
		return
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(hints))
	for _, hint := range hints {
		updates = append(updates, protocol.IDataObjectUnion{Key: 66, Value: hint})
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, updates, nil, nil)
}

/////////////////// Rank Cap and Profile Edit Handlers ///////////////////

// releasePlayerRankCap handles POST /api/Player/ReleasePlayerRankCap.
func (h *Handler) releasePlayerRankCap(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	updates, err := h.svc.ReleasePlayerRankCap(c.Request.Context(), p.AccountID)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, wrapPlayerUserUpdates(updates), nil, nil)
}

// updateCapedPlayerRankAnnounce handles POST /api/Player/UpdateCapedPlayerRankAnnounce.
func (h *Handler) updateCapedPlayerRankAnnounce(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	updated, err := h.svc.UpdateCapedPlayerRankAnnounce(c.Request.Context(), p.AccountID)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	clearPlayerUserBalances(updated)
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true},
		[]protocol.IDataObjectUnion{{Key: 0, Value: updated}}, nil, nil)
}

// editProfile handles POST /api/Profiles/Edit.
func (h *Handler) editProfile(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := apiwire.ReadRequest[protocol.EditUserProfilePayload](c)
	if err != nil || !h.svc.ValidateEditProfile(payload) {
		writePlayerAPIFailure(c, http.StatusBadRequest)
		return
	}
	updated, missionUpdates, effects, err := h.svc.EditProfile(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		if isDomainError(err) {
			writePlayerAPIFailure(c, domainErrorStatus(err, http.StatusInternalServerError))
			return
		}
		c.Status(http.StatusInternalServerError)
		return
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(missionUpdates)+1)
	updates = append(updates, protocol.IDataObjectUnion{Key: 1, Value: updated})
	updates = append(updates, missionUpdates...)
	httpwire.WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, updates, nil, effects)
}

/////////////////// Player Handler Helpers ///////////////////

// isDomainError reports whether err carries an account DomainError.
func isDomainError(err error) bool {
	var de *DomainError
	return errors.As(err, &de)
}

// clearPlayerUserBalances zeros deprecated balance fields on a protocol User.
func clearPlayerUserBalances(user *protocol.User) {
	if user == nil {
		return
	}
	user.PaidJewel = 0
	user.FreeJewel = 0
	user.Coin = 0
}

// wrapPlayerUserUpdates wraps each updated User with the account data-object tag.
func wrapPlayerUserUpdates(updates []any) []protocol.IDataObjectUnion {
	out := make([]protocol.IDataObjectUnion, 0, len(updates))
	for _, update := range updates {
		if user, ok := update.(*protocol.User); ok {
			clearPlayerUserBalances(user)
		}
		out = append(out, protocol.IDataObjectUnion{Key: 0, Value: update})
	}
	return out
}

// writePlayerAPIFailure writes a BooleanResult failure using the standard 5-segment envelope.
func writePlayerAPIFailure(c *gin.Context, statusCode int) {
	httpwire.WriteOKWithStatus(c, statusCode, &protocol.BooleanResult{IsSuccess: false})
}
