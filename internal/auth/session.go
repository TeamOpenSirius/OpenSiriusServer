package auth

import (
	"crypto/sha256"
	"net/http"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const contextKeyPrincipal = "sirius.auth.principal"

// Principal represents an authenticated player session resolved from a bearer/session token.
type Principal struct {
	AccountID    int64
	PublicUserID int64
	AccountUUID  string
	SessionID    string
}

// GetPrincipal retrieves the authenticated Principal stored by RequireSession middleware.
func GetPrincipal(c *gin.Context) (Principal, bool) {
	v, ok := c.Get(contextKeyPrincipal)
	if !ok {
		return Principal{}, false
	}
	p, ok := v.(Principal)
	return p, ok
}

// HashToken computes the SHA-256 digest stored in auth_sessions.access_token_hash.
func HashToken(rawToken string) []byte {
	sum := sha256.Sum256([]byte(rawToken))
	return sum[:]
}

// RequireSession validates the incoming session token against auth_sessions + auth_accounts
// and attaches Principal to the Gin context.
func RequireSession(gdb *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := apiwire.ExtractToken(c)
		if token == "" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		now := time.Now().UnixMilli()
		var sess model.AuthSession
		err := gdb.WithContext(c.Request.Context()).
			Where("access_token_hash = ? AND revoked_at IS NULL AND expires_at > ?", HashToken(token), now).
			First(&sess).Error
		if err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		var acc model.AuthAccount
		if err := gdb.WithContext(c.Request.Context()).First(&acc, sess.AccountID).Error; err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set(contextKeyPrincipal, Principal{
			AccountID:    acc.ID,
			PublicUserID: acc.PublicUserID,
			AccountUUID:  acc.AccountUUID,
			SessionID:    sess.ID,
		})
		c.Next()
	}
}
