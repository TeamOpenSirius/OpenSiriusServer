package event

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
)

/////////////////// Episode Scene Asset Index ///////////////////

// emEpisodeSceneAssetIndex mirrors the JSON document produced for the
// localized episode scene bundle (see Sirius.Server EpisodeAssetUtils).
type emEpisodeSceneAssetIndex struct {
	Version int                                 `json:"Version"`
	Assets  map[string]emEpisodeSceneAssetEntry `json:"Assets"`
}

// emEpisodeSceneAssetEntry describes one localized episode scene asset.
type emEpisodeSceneAssetEntry struct {
	EpisodeMasterID int64  `json:"EpisodeMasterId"`
	RelativePath    string `json:"RelativePath"`
	FileName        string `json:"FileName"`
	FileSize        int64  `json:"FileSize"`
}

// emEpisodeSceneIndexCache caches the parsed scene index per configured path.
// It lives at package scope so every event Service shares the parsed asset map
// regardless of how often the service is constructed.
var emEpisodeSceneIndexCache = struct {
	mu    sync.Mutex
	paths map[string]map[int64]string
}{paths: make(map[string]map[int64]string)}

func (s *Service) episodeSceneAssetSource(episodeMasterID int64) string {
	if s == nil || s.d == nil || episodeMasterID <= 0 {
		return ""
	}
	indexPath := strings.TrimSpace(s.d.Config.Episodes.IndexPath)
	if indexPath == "" {
		return ""
	}
	emEpisodeSceneIndexCache.mu.Lock()
	assets, ok := emEpisodeSceneIndexCache.paths[indexPath]
	if !ok {
		assets = loadEMEpisodeSceneIndex(indexPath)
		emEpisodeSceneIndexCache.paths[indexPath] = assets
	}
	emEpisodeSceneIndexCache.mu.Unlock()
	return assets[episodeMasterID]
}

func loadEMEpisodeSceneIndex(indexPath string) map[int64]string {
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return map[int64]string{}
	}
	var document emEpisodeSceneAssetIndex
	if err := json.Unmarshal(data, &document); err != nil {
		return map[int64]string{}
	}
	if document.Version != 2 {
		return map[int64]string{}
	}
	assets := make(map[int64]string, len(document.Assets))
	for key, entry := range document.Assets {
		episodeID, err := strconv.ParseInt(key, 10, 64)
		if err != nil || episodeID <= 0 || entry.EpisodeMasterID != episodeID {
			continue
		}
		if strings.TrimSpace(entry.RelativePath) == "" ||
			strings.TrimSpace(entry.FileName) == "" ||
			entry.FileSize <= 0 {
			continue
		}
		normalized := strings.ReplaceAll(entry.RelativePath, "\\", "/")
		normalized = strings.TrimLeft(normalized, "/")
		if normalized == "" || strings.Contains(normalized, "..") {
			continue
		}
		assets[episodeID] = normalized
	}
	return assets
}
