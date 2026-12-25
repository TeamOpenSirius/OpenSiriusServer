package handler

import (
	"net/http"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/auth"
	"github.com/gin-gonic/gin"
)

// WriteOK writes a standard 5-segment MessagePack response with no compression.
func WriteOK(c *gin.Context, payload any, updates, deletes, effects any) {
	_ = apiwire.Result{
		StatusCode: http.StatusOK,
		Payload:    payload,
		Updates:    updates,
		Deletes:    deletes,
		Effects:    effects,
	}.Write(c)
}

// WriteOKCompressed writes a 5-segment MessagePack response with Lz4BlockArray compression on payload/updates.
func WriteOKCompressed(c *gin.Context, payload any, updates, deletes, effects any, compressPayload, compressUpdates bool) {
	_ = apiwire.Result{
		StatusCode:      http.StatusOK,
		Payload:         payload,
		Updates:         updates,
		Deletes:         deletes,
		Effects:         effects,
		CompressPayload: compressPayload,
		CompressUpdates: compressUpdates,
	}.Write(c)
}

// WriteFault writes a 5-segment MessagePack fault response.
func WriteFault(c *gin.Context, statusCode int, faultCode int32, message string) {
	_ = apiwire.Result{
		StatusCode: statusCode,
		Faults:     []any{[]any{faultCode, message}},
		Payload:    nil,
	}.Write(c)
}

// MustPrincipal extracts the authenticated Principal or writes 401 and returns false.
func MustPrincipal(c *gin.Context) (auth.Principal, bool) {
	p, ok := auth.GetPrincipal(c)
	if !ok {
		c.AbortWithStatus(http.StatusUnauthorized)
		return auth.Principal{}, false
	}
	return p, true
}
