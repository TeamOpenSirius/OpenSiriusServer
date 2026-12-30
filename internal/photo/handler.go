// Package photo implements Photo, Photos, and PhotoContent vertical slices.
package photo

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/httpwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
)

type handler struct {
	svc *Service
}

// RegisterRoutes registers all Photo, Photos, and PhotoContent HTTP routes with
// mission reconciliation callbacks supplied by hooks.
func RegisterRoutes(r *gin.Engine, d *deps.Deps, hooks Hooks) {
	h := &handler{svc: NewService(d, hooks)}
	h.register(r)
}

// register mounts PhotoController, PhotosController, and PhotoContentController routes.
func (h *handler) register(r *gin.Engine) {
	reqAuth := auth.RequireSession(h.svc.Deps.DB)

	/////////////////// PhotoController (/api/Photo) ///////////////////

	ph := r.Group("/api/Photo", reqAuth)
	ph.POST("/WatchTheaterStory", h.watchTheaterStory)
	ph.POST("/AlbumSimpleArranging", h.arrangeSimple)
	ph.POST("/SetAlbumPublishing", h.setAlbumPublishing)
	ph.POST("/WatchMusicVideo", h.watchMusicVideo)
	ph.POST("/WatchMusicVideoAsync", h.watchMusicVideo)
	ph.POST("/AlbumDetailArranging", h.arrangeDetail)
	ph.POST("/AlbumReset/:isAllReset", h.albumReset)
	ph.POST("/Preset/Change/:presetOrder", h.changeAlbumPreset)
	ph.POST("/Preset/SetName/:presetOrder", h.setAlbumPresetName)
	ph.POST("/IncreaseAcquirablePhotoLimit", h.increaseAcquirablePhotoLimit)
	ph.GET("/GetAlbumMainPage", h.getAlbumMainPage)
	ph.POST("/GetAlbumMainPage", h.getAlbumMainPage)
	ph.POST("/SetCharacterBaseTags", h.setCharacterBaseTags)
	ph.POST("/ChangePhotoAbility", h.changePhotoAbility)
	ph.POST("/AbilityVarietyUp", h.abilityVarietyUp)

	/////////////////// PhotosController (/api/Photos) ///////////////////

	phs := r.Group("/api/Photos", reqAuth)
	phs.POST("/GeneratePhoto", h.generatePhoto)
	phs.POST("/Sell", h.sellPhotos)
	phs.POST("/PhotoLevelUp", h.levelUpPhoto)
	phs.POST("/GeneratePhotos", h.generatePhotos)
	phs.POST("/RegeneratePhoto", h.regeneratePhoto)
	phs.POST("/FinishGeneratePhoto", h.finishGeneratePhoto)
	phs.POST("/:photoId/SwitchLock", h.switchPhotoLock)

	/////////////////// PhotoContentController (static routes) ///////////////////

	r.GET("/photo/original/*fileName", h.servePhotoOriginal)
	r.HEAD("/photo/original/*fileName", h.servePhotoOriginal)
	r.GET("/photo/thumbnail/*fileName", h.servePhotoThumbnail)
	r.HEAD("/photo/thumbnail/*fileName", h.servePhotoThumbnail)
	r.GET("/photos/:accountId/:photoId/image.jpg", h.servePhotoCompat)
	r.HEAD("/photos/:accountId/:photoId/image.jpg", h.servePhotoCompat)
}

/////////////////// Response Helpers ///////////////////

// generatePhotoFailureResult is the positional MessagePack failure payload for GeneratePhoto.
type generatePhotoFailureResult struct {
	_msgpack            struct{} `msgpack:",as_array"`
	PhotoID             int64
	FileName            *string
	SasToken            *string
	Rarity              protocol.PhotoRarities
	SignMasterID        *int64
	PhotoEffectMasterID *int64
}

func writeBoolFailure(c *gin.Context, statusCode int) {
	httpwire.WriteOKWithStatus(c, statusCode, &protocol.BooleanResult{IsSuccess: false})
}

func writeServiceFailure(c *gin.Context, err error, failurePayload any) {
	if err != nil {
		_ = c.Error(err)
	}
	httpwire.WriteOKWithStatus(c, PhotoStatusCode(err, http.StatusInternalServerError), failurePayload)
}

func writePhotoResponse(c *gin.Context, res *PhotoResponse[*protocol.BooleanResult], err error) {
	if err != nil {
		writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

func queryInt64Raw(c *gin.Context, name string) (int64, bool) {
	raw := c.Query(name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func routeQueryInt(c *gin.Context, param, query string) (int64, bool) {
	return httpwire.MatchRouteAndOptionalQueryInt64(c, param, query)
}

func parseBoolParam(raw string) (bool, bool) {
	if strings.EqualFold(raw, "true") {
		return true, true
	}
	if strings.EqualFold(raw, "false") {
		return false, true
	}
	return false, false
}

/////////////////// PhotoController Handlers ///////////////////

func (h *handler) watchTheaterStory(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	storyID, valid := queryInt64Raw(c, "mTheaterStoryId")
	if !valid {
		storyID, valid = queryInt64Raw(c, "theaterStoryMasterId")
	}
	if !valid || storyID <= 0 {
		_ = c.Error(fmt.Errorf("invalid mTheaterStoryId query=%q", c.Request.URL.RawQuery))
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.WatchTheaterStory(c.Request.Context(), p.AccountID, storyID)
	writePhotoResponse(c, res, err)
}

func (h *handler) arrangeSimple(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.AlbumArrangingPayload](c)
	if err != nil || payload.Page <= 0 || payload.Items == nil {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.ArrangeSimple(c.Request.Context(), p.AccountID, payload)
	writePhotoResponse(c, res, err)
}

func (h *handler) arrangeDetail(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.AlbumArrangingPayload](c)
	if err != nil || payload.Page <= 0 || payload.Items == nil {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.ArrangeDetail(c.Request.Context(), p.AccountID, payload)
	writePhotoResponse(c, res, err)
}

func (h *handler) setAlbumPublishing(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.SetAlbumPublishingPayload](c)
	if err != nil || payload.PublishPageNumber <= 0 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetAlbumPublishing(c.Request.Context(), p.AccountID, payload)
	writePhotoResponse(c, res, err)
}

func (h *handler) watchMusicVideo(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		writeBoolFailure(c, http.StatusUnauthorized)
		return
	}
	musicVideoID, valid := queryInt64Raw(c, "mMusicVideoId")
	if !valid || musicVideoID <= 0 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.WatchMusicVideo(c.Request.Context(), p.AccountID, musicVideoID)
	writePhotoResponse(c, res, err)
}

func (h *handler) albumReset(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		writeBoolFailure(c, http.StatusUnauthorized)
		return
	}
	isAllReset, valid := parseBoolParam(c.Param("isAllReset"))
	if !valid {
		c.Status(http.StatusNotFound)
		return
	}
	if raw := c.Query("isAllReset"); raw != "" {
		qVal, qOK := parseBoolParam(raw)
		if !qOK || qVal != isAllReset {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
	}
	result, err := h.svc.AlbumReset(c.Request.Context(), p.AccountID, isAllReset)
	if err != nil {
		writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOK(c, result, nil, nil, nil)
}

func (h *handler) changeAlbumPreset(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		writeBoolFailure(c, http.StatusUnauthorized)
		return
	}
	orderVal, valid := routeQueryInt(c, "presetOrder", "presetOrder")
	if !valid || orderVal <= 0 || orderVal > 2147483647 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.ChangeAlbumPreset(c.Request.Context(), p.AccountID, int32(orderVal))
	writePhotoResponse(c, res, err)
}

func (h *handler) setAlbumPresetName(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		writeBoolFailure(c, http.StatusUnauthorized)
		return
	}
	orderVal, valid := routeQueryInt(c, "presetOrder", "presetOrder")
	if !valid || orderVal <= 0 || orderVal > 2147483647 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	name, err := httpwire.BindMsgPackBody[string](c)
	if err != nil {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetAlbumPresetName(c.Request.Context(), p.AccountID, int32(orderVal), name)
	writePhotoResponse(c, res, err)
}

func (h *handler) increaseAcquirablePhotoLimit(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		writeBoolFailure(c, http.StatusUnauthorized)
		return
	}
	toPhase, valid := httpwire.ParseQueryInt32(c, "toPhase")
	if !valid || toPhase <= 0 || toPhase > MaxPhotoLimitIncreaseTimes {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.IncreaseAcquirablePhotoLimit(c.Request.Context(), p.AccountID, toPhase)
	if err != nil {
		writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, nil, nil)
}

func (h *handler) getAlbumMainPage(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusUnauthorized, AlbumMainPageNotFoundResult())
		return
	}
	result, err := h.svc.GetAlbumMainPage(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
	if err != nil {
		httpwire.WriteOKWithStatus(c, PhotoStatusCode(err, http.StatusInternalServerError), AlbumMainPageNotFoundResult())
		return
	}
	httpwire.WriteOK(c, result, nil, nil, nil)
}

func (h *handler) setCharacterBaseTags(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.SetPhotoTagPayload](c)
	if err != nil || payload.PhotoId <= 0 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SetCharacterBaseTags(c.Request.Context(), p.AccountID, payload)
	writePhotoResponse(c, res, err)
}

func (h *handler) changePhotoAbility(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.ChangePhotoAbilityPayload](c)
	if err != nil || payload.PhotoId <= 0 || payload.ItemMasterId <= 0 || payload.PhotoEffectTypeGroupMasterId <= 0 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.ChangePhotoAbility(c.Request.Context(), p.AccountID, payload)
	writePhotoResponse(c, res, err)
}

func (h *handler) abilityVarietyUp(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.AbilityVarietyUpPayload](c)
	if err != nil || payload.PhotoId <= 0 || payload.VarietyTo <= 0 || payload.ItemMasterId <= 0 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.AbilityVarietyUp(c.Request.Context(), p.AccountID, payload)
	writePhotoResponse(c, res, err)
}

/////////////////// PhotosController Handlers ///////////////////

func (h *handler) generatePhoto(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusUnauthorized, generatePhotoFailureResult{})
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.GeneratePhotoPayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, generatePhotoFailureResult{})
		return
	}
	res, err := h.svc.GeneratePhoto(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		writeServiceFailure(c, err, generatePhotoFailureResult{})
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

func (h *handler) sellPhotos(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		writeBoolFailure(c, http.StatusUnauthorized)
		return
	}
	ids, err := httpwire.BindMsgPackBody[[]int64](c)
	if err != nil || len(ids) == 0 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SellPhotos(c.Request.Context(), p.AccountID, ids)
	writePhotoResponse(c, res, err)
}

func (h *handler) levelUpPhoto(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusUnauthorized, (*protocol.LevelUpPhotoResult)(nil))
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.LevelUpPhotoPayload](c)
	if err != nil || payload.PhotoId <= 0 {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.LevelUpPhotoResult)(nil))
		return
	}
	res, err := h.svc.LevelUpPhoto(c.Request.Context(), p.AccountID, payload)
	if err != nil {
		writeServiceFailure(c, err, (*protocol.LevelUpPhotoResult)(nil))
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

func (h *handler) generatePhotos(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusUnauthorized, []*protocol.GeneratePhotoResult{})
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.GeneratePhotosPayload](c)
	if err != nil || len(payload.Payloads) == 0 {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.GeneratePhotoResult{})
		return
	}
	items := make([]protocol.GeneratePhotoPayload, 0, len(payload.Payloads))
	for _, item := range payload.Payloads {
		if item == nil {
			httpwire.WriteOKWithStatus(c, http.StatusBadRequest, []*protocol.GeneratePhotoResult{})
			return
		}
		items = append(items, *item)
	}
	res, err := h.svc.GeneratePhotos(c.Request.Context(), p.AccountID, items)
	if err != nil {
		writeServiceFailure(c, err, []*protocol.GeneratePhotoResult{})
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

func (h *handler) regeneratePhoto(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		httpwire.WriteOKWithStatus(c, http.StatusUnauthorized, (*protocol.GeneratePhotoResult)(nil))
		return
	}
	uPhotoID, valid := queryInt64Raw(c, "uPhotoId")
	if !valid || uPhotoID <= 0 {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.GeneratePhotoResult)(nil))
		return
	}
	payload, err := httpwire.BindMsgPackBody[protocol.GeneratePhotoPayload](c)
	if err != nil {
		httpwire.WriteOKWithStatus(c, http.StatusBadRequest, (*protocol.GeneratePhotoResult)(nil))
		return
	}
	res, err := h.svc.RegeneratePhoto(c.Request.Context(), p.AccountID, uPhotoID, payload)
	if err != nil {
		writeServiceFailure(c, err, (*protocol.GeneratePhotoResult)(nil))
		return
	}
	httpwire.WriteOK(c, res.Payload, res.Updates, res.Deletes, res.Effects)
}

func (h *handler) finishGeneratePhoto(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		writeBoolFailure(c, http.StatusUnauthorized)
		return
	}
	result, err := h.svc.FinishGeneratePhoto(c.Request.Context(), p.AccountID)
	if err != nil {
		writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
		return
	}
	httpwire.WriteOK(c, result, nil, nil, nil)
}

func (h *handler) switchPhotoLock(c *gin.Context) {
	p, ok := httpwire.MustPrincipal(c)
	if !ok {
		writeBoolFailure(c, http.StatusUnauthorized)
		return
	}
	pid, valid := routeQueryInt(c, "photoId", "photoId")
	if !valid || pid <= 0 {
		writeBoolFailure(c, http.StatusBadRequest)
		return
	}
	res, err := h.svc.SwitchPhotoLock(c.Request.Context(), p.AccountID, pid)
	writePhotoResponse(c, res, err)
}

/////////////////// PhotoContent Handlers ///////////////////

func (h *handler) servePhotoFile(c *gin.Context, fileName string, thumbnail bool) {
	file, ok := h.svc.ResolvePhotoFile(strings.TrimPrefix(fileName, "/"), thumbnail)
	if !ok {
		c.Status(http.StatusNotFound)
		return
	}
	f, err := os.Open(file.Path)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	defer f.Close()
	c.Header("Cache-Control", "public,max-age=31536000,immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", file.ContentType)
	c.Header("ETag", file.ETag)
	http.ServeContent(c.Writer, c.Request, filepath.Base(file.Path), file.LastModified, f)
}

func (h *handler) servePhotoOriginal(c *gin.Context) {
	h.servePhotoFile(c, c.Param("fileName"), false)
}

func (h *handler) servePhotoThumbnail(c *gin.Context) {
	h.servePhotoFile(c, c.Param("fileName"), true)
}

func (h *handler) servePhotoCompat(c *gin.Context) {
	aid, err1 := strconv.ParseInt(c.Param("accountId"), 10, 64)
	pid, err2 := strconv.ParseInt(c.Param("photoId"), 10, 64)
	if err1 != nil || err2 != nil || aid <= 0 || pid <= 0 {
		c.Status(http.StatusNotFound)
		return
	}
	fileName := "photos/" + strconv.FormatInt(aid, 10) + "/" + strconv.FormatInt(pid, 10) + "/image.jpg"
	h.servePhotoFile(c, fileName, strings.EqualFold(c.Query("variant"), "thumbnail"))
}
