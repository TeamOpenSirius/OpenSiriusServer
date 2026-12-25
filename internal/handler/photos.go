package handler

import (
	"fmt"
	"net/http"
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

	// ---- PhotoController (api/Photo) ----
	ph := r.Group("/api/Photo", reqAuth)
	ph.POST("/WatchTheaterStory", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ph.POST("/AlbumSimpleArranging", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.AlbumArrangingPayload](c)
		if err != nil || payload.Page <= 0 || payload.Items == nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ph.POST("/SetAlbumPublishing", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.SetAlbumPublishingPayload](c)
		if err != nil || payload.PublishPageNumber <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	watchMV := func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	}
	ph.POST("/WatchMusicVideo", watchMV)
	ph.POST("/WatchMusicVideoAsync", watchMV)
	ph.POST("/AlbumDetailArranging", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.AlbumArrangingPayload](c)
		if err != nil || payload.Page <= 0 || payload.Items == nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ph.POST("/AlbumReset/:isAllReset", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ph.POST("/Preset/Change/:presetOrder", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ph.POST("/Preset/SetName/:presetOrder", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ph.POST("/IncreaseAcquirablePhotoLimit", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	getAlbumMainPage := func(c *gin.Context) {
		WriteOK(c, &protocol.AlbumPageSearchResult{
			IsSuccess:       false,
			AlbumPageResult: &protocol.AlbumPageResult{Items: []byte{}},
		}, []any{}, []any{}, []any{})
	}
	ph.GET("/GetAlbumMainPage", getAlbumMainPage)
	ph.POST("/GetAlbumMainPage", getAlbumMainPage)
	ph.POST("/SetCharacterBaseTags", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.SetPhotoTagPayload](c)
		if err != nil || payload.PhotoId <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ph.POST("/ChangePhotoAbility", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.ChangePhotoAbilityPayload](c)
		if err != nil || payload.PhotoId <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	ph.POST("/AbilityVarietyUp", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.AbilityVarietyUpPayload](c)
		if err != nil || payload.PhotoId <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	// ---- PhotosController (api/Photos) + PhotoController's /api/Photos/GeneratePhoto ----
	phs := r.Group("/api/Photos", reqAuth)
	phs.POST("/GeneratePhoto", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.GeneratePhotoPayload](c)
		if err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		res, err := svc.CreatePhoto(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	phs.POST("/Sell", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		ids, err := apiwire.ReadRequest[[]int64](c)
		if err != nil || len(ids) == 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid photo ids")
			return
		}
		deleted, err := svc.DeletePhotos(c.Request.Context(), p.AccountID, ids)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		deletes := make([]any, 0, len(deleted))
		for _, id := range deleted {
			deletes = append(deletes, &protocol.DeletedDataObject{TypeName: "Photo", Id: id})
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, deletes, []any{})
	})
	phs.POST("/PhotoLevelUp", func(c *gin.Context) {
		payload, err := apiwire.ReadRequest[protocol.LevelUpPhotoPayload](c)
		if err != nil || payload.PhotoId <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		WriteOK(c, &protocol.LevelUpPhotoResult{
			PhotoId:    payload.PhotoId,
			AfterLevel: payload.AfterLevel,
		}, []any{}, []any{}, []any{})
	})
	phs.POST("/GeneratePhotos", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		payload, err := apiwire.ReadRequest[protocol.GeneratePhotosPayload](c)
		if err != nil || len(payload.Payloads) == 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		results := make([]*protocol.GeneratePhotoResult, 0, len(payload.Payloads))
		for _, item := range payload.Payloads {
			if item == nil {
				continue
			}
			res, err := svc.CreatePhoto(c.Request.Context(), p.AccountID, *item)
			if err != nil {
				WriteFault(c, http.StatusInternalServerError, 500, err.Error())
				return
			}
			results = append(results, res)
		}
		WriteOK(c, results, []any{}, []any{}, []any{})
	})
	phs.POST("/RegeneratePhoto", func(c *gin.Context) {
		p, ok := MustPrincipal(c)
		if !ok {
			return
		}
		uPhotoID, err := strconv.ParseInt(c.Query("uPhotoId"), 10, 64)
		if err != nil || uPhotoID <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid uPhotoId")
			return
		}
		payload, err := apiwire.ReadRequest[protocol.GeneratePhotoPayload](c)
		if err != nil {
			WriteFault(c, http.StatusBadRequest, 400, "invalid payload")
			return
		}
		res, err := svc.CreatePhoto(c.Request.Context(), p.AccountID, payload)
		if err != nil {
			WriteFault(c, http.StatusInternalServerError, 500, err.Error())
			return
		}
		WriteOK(c, res, []any{}, []any{}, []any{})
	})
	phs.POST("/FinishGeneratePhoto", func(c *gin.Context) {
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})
	phs.POST("/:photoId/SwitchLock", func(c *gin.Context) {
		pid, err := strconv.ParseInt(c.Param("photoId"), 10, 64)
		if err != nil || pid <= 0 {
			WriteFault(c, http.StatusBadRequest, 400, "invalid photoId")
			return
		}
		WriteOK(c, &protocol.BooleanResult{IsSuccess: true}, []any{}, []any{}, []any{})
	})

	// ---- PhotoContentController (unauthenticated static image routes) ----
	servePhoto := func(c *gin.Context, fileName string, thumbnail bool) {
		diskPath, ok := svc.ResolvePhotoFilePath(fileName, thumbnail)
		if !ok {
			c.Status(http.StatusNotFound)
			return
		}
		c.Header("Cache-Control", "public,max-age=31536000,immutable")
		c.Header("X-Content-Type-Options", "nosniff")
		c.File(diskPath)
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
		fileName := fmt.Sprintf("photos/%d/%d/image.jpg", aid, pid)
		servePhoto(c, fileName, strings.EqualFold(c.Query("variant"), "thumbnail"))
	}
	r.GET("/photos/:accountId/:photoId/image.jpg", compat)
	r.HEAD("/photos/:accountId/:photoId/image.jpg", compat)
}
