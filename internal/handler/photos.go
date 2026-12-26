package handler

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/gin-gonic/gin"
)

// RegisterPhotosRoutes registers Photo, Photos, and PhotoContent endpoints.
func RegisterPhotosRoutes(r *gin.Engine, svc *service.Container) {
	reqAuth := auth.RequireSession(svc.DB)
	photos := service.NewPhotoService(svc)

	writeResult := func(c *gin.Context, statusCode int, payload any, updates, deletes, effects any) {
		_ = apiwire.Result{
			StatusCode: statusCode,
			Payload:    payload,
			Updates:    updates,
			Deletes:    deletes,
			Effects:    effects,
		}.Write(c)
	}
	writeBoolFailure := func(c *gin.Context, statusCode int) {
		writeResult(c, statusCode, &protocol.BooleanResult{IsSuccess: false}, nil, nil, nil)
	}
	writeServiceFailure := func(c *gin.Context, err error, failurePayload any) {
		status := service.PhotoStatusCode(err, http.StatusInternalServerError)
		writeResult(c, status, failurePayload, nil, nil, nil)
	}
	queryInt32 := func(c *gin.Context, name string) (int32, bool) {
		raw := c.Query(name)
		if raw == "" {
			return 0, false
		}
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			return 0, false
		}
		return int32(v), true
	}
	queryInt64 := func(c *gin.Context, name string) (int64, bool) {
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
	routeMatchesQueryInt := func(c *gin.Context, param, query string) (int64, bool) {
		v, err := strconv.ParseInt(c.Param(param), 10, 64)
		if err != nil {
			return 0, false
		}
		if raw := c.Query(query); raw != "" {
			qv, qerr := strconv.ParseInt(raw, 10, 64)
			if qerr != nil || qv != v {
				return 0, false
			}
		}
		return v, true
	}
	parseBoolParam := func(raw string) (bool, bool) {
		if strings.EqualFold(raw, "true") {
			return true, true
		}
		if strings.EqualFold(raw, "false") {
			return false, true
		}
		return false, false
	}

	// ---- PhotoController (api/Photo) ----
	ph := r.Group("/api/Photo", reqAuth)

	ph.POST("/WatchTheaterStory", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		storyID, valid := queryInt64(c, "mTheaterStoryId")
		if !valid || storyID <= 0 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.WatchTheaterStory(c.Request.Context(), p.AccountID, storyID)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ph.POST("/AlbumSimpleArranging", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.AlbumArrangingPayload](c)
		if err != nil || payload.Page <= 0 || payload.Items == nil {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.ArrangeSimple(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ph.POST("/SetAlbumPublishing", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.SetAlbumPublishingPayload](c)
		if err != nil || payload.PublishPageNumber <= 0 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.SetAlbumPublishing(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	watchMV := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeBoolFailure(c, http.StatusUnauthorized)
			return
		}
		musicVideoID, valid := queryInt64(c, "mMusicVideoId")
		if !valid || musicVideoID <= 0 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.WatchMusicVideo(c.Request.Context(), p.AccountID, musicVideoID)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	}
	ph.POST("/WatchMusicVideo", watchMV)
	ph.POST("/WatchMusicVideoAsync", watchMV)

	ph.POST("/AlbumDetailArranging", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.AlbumArrangingPayload](c)
		if err != nil || payload.Page <= 0 || payload.Items == nil {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.ArrangeDetail(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ph.POST("/AlbumReset/:isAllReset", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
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
		result, err := photos.AlbumReset(c.Request.Context(), p.AccountID, isAllReset)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, result, nil, nil, nil)
	})

	ph.POST("/Preset/Change/:presetOrder", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeBoolFailure(c, http.StatusUnauthorized)
			return
		}
		orderVal, valid := routeMatchesQueryInt(c, "presetOrder", "presetOrder")
		if !valid || orderVal <= 0 || orderVal > 2147483647 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.ChangeAlbumPreset(c.Request.Context(), p.AccountID, int32(orderVal))
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ph.POST("/Preset/SetName/:presetOrder", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeBoolFailure(c, http.StatusUnauthorized)
			return
		}
		orderVal, valid := routeMatchesQueryInt(c, "presetOrder", "presetOrder")
		if !valid || orderVal <= 0 || orderVal > 2147483647 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		name, err := apiwire.ReadRequest[string](c)
		if err != nil {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.SetAlbumPresetName(c.Request.Context(), p.AccountID, int32(orderVal), name)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ph.POST("/IncreaseAcquirablePhotoLimit", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeBoolFailure(c, http.StatusUnauthorized)
			return
		}
		toPhase, valid := queryInt32(c, "toPhase")
		if !valid || toPhase <= 0 || toPhase > service.MaxPhotoLimitIncreaseTimes {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.IncreaseAcquirablePhotoLimit(c.Request.Context(), p.AccountID, toPhase)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, nil, nil)
	})

	getAlbumMainPage := func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeResult(c, http.StatusUnauthorized, service.AlbumMainPageNotFoundResult(), nil, nil, nil)
			return
		}
		result, err := photos.GetAlbumMainPage(c.Request.Context(), p.AccountID, c.Query("targetUserId"))
		if err != nil {
			status := service.PhotoStatusCode(err, http.StatusInternalServerError)
			writeResult(c, status, service.AlbumMainPageNotFoundResult(), nil, nil, nil)
			return
		}
		writeResult(c, http.StatusOK, result, nil, nil, nil)
	}
	ph.GET("/GetAlbumMainPage", getAlbumMainPage)
	ph.POST("/GetAlbumMainPage", getAlbumMainPage)

	ph.POST("/SetCharacterBaseTags", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.SetPhotoTagPayload](c)
		if err != nil || payload.PhotoId <= 0 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.SetCharacterBaseTags(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ph.POST("/ChangePhotoAbility", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.ChangePhotoAbilityPayload](c)
		if err != nil || payload.PhotoId <= 0 || payload.ItemMasterId <= 0 || payload.PhotoEffectTypeGroupMasterId <= 0 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.ChangePhotoAbility(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	ph.POST("/AbilityVarietyUp", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.AbilityVarietyUpPayload](c)
		if err != nil || payload.PhotoId <= 0 || payload.VarietyTo <= 0 || payload.ItemMasterId <= 0 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.AbilityVarietyUp(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	// ---- PhotosController (api/Photos) + PhotoController's /api/Photos/GeneratePhoto ----
	phs := r.Group("/api/Photos", reqAuth)
	phs.POST("/GeneratePhoto", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeResult(c, http.StatusUnauthorized, generatePhotoFailureResult{}, nil, nil, nil)
			return
		}
		payload, err := apiwire.ReadRequest[protocol.GeneratePhotoPayload](c)
		if err != nil {
			writeResult(c, http.StatusBadRequest, generatePhotoFailureResult{}, nil, nil, nil)
			return
		}
		res, err := photos.GeneratePhoto(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceFailure(c, err, generatePhotoFailureResult{})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	phs.POST("/Sell", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeBoolFailure(c, http.StatusUnauthorized)
			return
		}
		ids, err := apiwire.ReadRequest[[]int64](c)
		if err != nil || len(ids) == 0 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.SellPhotos(c.Request.Context(), p.AccountID, ids)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	phs.POST("/PhotoLevelUp", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeResult(c, http.StatusUnauthorized, (*protocol.LevelUpPhotoResult)(nil), nil, nil, nil)
			return
		}
		payload, err := apiwire.ReadRequest[protocol.LevelUpPhotoPayload](c)
		if err != nil || payload.PhotoId <= 0 {
			writeResult(c, http.StatusBadRequest, (*protocol.LevelUpPhotoResult)(nil), nil, nil, nil)
			return
		}
		res, err := photos.LevelUpPhoto(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			writeServiceFailure(c, err, (*protocol.LevelUpPhotoResult)(nil))
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	phs.POST("/GeneratePhotos", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeResult(c, http.StatusUnauthorized, []*protocol.GeneratePhotoResult{}, nil, nil, nil)
			return
		}
		payload, err := apiwire.ReadRequest[protocol.GeneratePhotosPayload](c)
		if err != nil || len(payload.Payloads) == 0 {
			writeResult(c, http.StatusBadRequest, []*protocol.GeneratePhotoResult{}, nil, nil, nil)
			return
		}
		items := make([]protocol.GeneratePhotoPayload, 0, len(payload.Payloads))
		for _, item := range payload.Payloads {
			if item == nil {
				writeResult(c, http.StatusBadRequest, []*protocol.GeneratePhotoResult{}, nil, nil, nil)
				return
			}
			items = append(items, *item)
		}
		res, err := photos.GeneratePhotos(c.Request.Context(), p.AccountID, items)
		if err != nil {
			writeServiceFailure(c, err, []*protocol.GeneratePhotoResult{})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	phs.POST("/RegeneratePhoto", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeResult(c, http.StatusUnauthorized, (*protocol.GeneratePhotoResult)(nil), nil, nil, nil)
			return
		}
		uPhotoID, valid := queryInt64(c, "uPhotoId")
		if !valid || uPhotoID <= 0 {
			writeResult(c, http.StatusBadRequest, (*protocol.GeneratePhotoResult)(nil), nil, nil, nil)
			return
		}
		payload, err := apiwire.ReadRequest[protocol.GeneratePhotoPayload](c)
		if err != nil {
			writeResult(c, http.StatusBadRequest, (*protocol.GeneratePhotoResult)(nil), nil, nil, nil)
			return
		}
		res, err := photos.RegeneratePhoto(c.Request.Context(), p.AccountID, uPhotoID, payload)
		if err != nil {
			writeServiceFailure(c, err, (*protocol.GeneratePhotoResult)(nil))
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	phs.POST("/FinishGeneratePhoto", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeBoolFailure(c, http.StatusUnauthorized)
			return
		}
		result, err := photos.FinishGeneratePhoto(c.Request.Context(), p.AccountID)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, result, nil, nil, nil)
	})

	phs.POST("/:photoId/SwitchLock", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			writeBoolFailure(c, http.StatusUnauthorized)
			return
		}
		pid, valid := routeMatchesQueryInt(c, "photoId", "photoId")
		if !valid || pid <= 0 {
			writeBoolFailure(c, http.StatusBadRequest)
			return
		}
		res, err := photos.SwitchPhotoLock(c.Request.Context(), p.AccountID, pid)
		if err != nil {
			writeServiceFailure(c, err, &protocol.BooleanResult{IsSuccess: false})
			return
		}
		writeResult(c, http.StatusOK, res.Payload, res.Updates, res.Deletes, res.Effects)
	})

	// ---- PhotoContentController (unauthenticated static image routes) ----
	servePhoto := func(c *gin.Context, fileName string, thumbnail bool) {
		file, ok := photos.ResolvePhotoFile(strings.TrimPrefix(fileName, "/"), thumbnail)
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
	r.GET("/photo/original/*fileName", func(c *gin.Context) {
		servePhoto(c, c.Param("fileName"), false)
	})
	r.HEAD("/photo/original/*fileName", func(c *gin.Context) {
		servePhoto(c, c.Param("fileName"), false)
	})
	r.GET("/photo/thumbnail/*fileName", func(c *gin.Context) {
		servePhoto(c, c.Param("fileName"), true)
	})
	r.HEAD("/photo/thumbnail/*fileName", func(c *gin.Context) {
		servePhoto(c, c.Param("fileName"), true)
	})
	compat := func(c *gin.Context) {
		aid, err1 := strconv.ParseInt(c.Param("accountId"), 10, 64)
		pid, err2 := strconv.ParseInt(c.Param("photoId"), 10, 64)
		if err1 != nil || err2 != nil || aid <= 0 || pid <= 0 {
			c.Status(http.StatusNotFound)
			return
		}
		fileName := "photos/" + strconv.FormatInt(aid, 10) + "/" + strconv.FormatInt(pid, 10) + "/image.jpg"
		servePhoto(c, fileName, strings.EqualFold(c.Query("variant"), "thumbnail"))
	}
	r.GET("/photos/:accountId/:photoId/image.jpg", compat)
	r.HEAD("/photos/:accountId/:photoId/image.jpg", compat)
}

type generatePhotoFailureResult struct {
	_msgpack            struct{} `msgpack:",as_array"`
	PhotoID             int64
	FileName            *string
	SasToken            *string
	Rarity              protocol.PhotoRarities
	SignMasterID        *int64
	PhotoEffectMasterID *int64
}
