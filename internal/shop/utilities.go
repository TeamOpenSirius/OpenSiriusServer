package shop

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"time"
)

func randomHex(byteCount int) string {
	raw := make([]byte, byteCount)
	if _, err := rand.Read(raw); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(raw)
}
