package apiwire

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	mastergory "github.com/TeamOpenSirius/MasterGory"
	"github.com/gin-gonic/gin"
	"github.com/vmihailenco/msgpack/v5"
)

// ClientInfo holds normalized client metadata extracted from HTTP headers/query parameters.
type ClientInfo struct {
	DeviceID      string
	Platform      string
	ClientVersion string
	GameVersion   string
	AssetVersion  string
	RemoteIP      string
	UserAgent     string
}

// ExtractClientInfo extracts client metadata matching SiriusServer's YmstRequestInfo.From.
func ExtractClientInfo(c *gin.Context) ClientInfo {
	platform := firstHeaderOrQuery(c, "X-Platform", "Platform", "platform")
	if platform == "" {
		platform = "local"
	}
	return ClientInfo{
		DeviceID: firstHeaderOrQuery(c, "X-Device-Id", "X-DeviceId", "Device-Id", "device_id"),
		Platform: platform,
		ClientVersion: firstHeaderOrQuery(c,
			"X-Client-Version", "Client-Version", "client_version",
			"X-Application-Version", "Application-Version", "application_version",
			"X-App-Version", "App-Version", "app_version",
			"applicationVersion", "clientVersion"),
		GameVersion:  firstHeaderOrQuery(c, "X-Game-Version", "Game-Version", "game_version", "gameVersion"),
		AssetVersion: firstHeaderOrQuery(c, "X-Asset-Version", "Asset-Version", "asset_version", "assetVersion"),
		RemoteIP:     c.ClientIP(),
		UserAgent:    c.GetHeader("User-Agent"),
	}
}

// ExtractToken extracts the session/bearer token from standard or custom auth headers.
func ExtractToken(c *gin.Context) string {
	if auth := strings.TrimSpace(c.GetHeader("Authorization")); auth != "" {
		if len(auth) >= 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
		return auth
	}
	return firstHeaderOrQuery(c, "X-Authorization", "X-Session-Token", "X-Auth-Token", "X-Access-Token")
}

// ReadRequest decodes a JSON, plain MessagePack, or LZ4-compressed MessagePack request body into T.
func ReadRequest[T any](c *gin.Context) (T, error) {
	var zero T
	if c.Request == nil || c.Request.Body == nil || c.Request.ContentLength == 0 {
		return zero, nil
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return zero, fmt.Errorf("read request body: %w", err)
	}
	if len(body) == 0 {
		return zero, nil
	}

	if strings.Contains(strings.ToLower(c.GetHeader("Content-Type")), "json") {
		var out T
		if err := json.Unmarshal(body, &out); err != nil {
			return zero, fmt.Errorf("decode json request: %w", err)
		}
		return out, nil
	}

	raw, err := mastergory.DecompressLz4Ext(body)
	if err != nil {
		return zero, fmt.Errorf("decompress lz4 request: %w", err)
	}
	var out T
	if err := msgpack.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("decode msgpack request: %w", err)
	}
	return out, nil
}

func firstHeaderOrQuery(c *gin.Context, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(c.GetHeader(name)); v != "" {
			return v
		}
		if v := strings.TrimSpace(c.Query(name)); v != "" {
			return v
		}
	}
	return ""
}
