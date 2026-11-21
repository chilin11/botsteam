package piruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// Only this nonsecret setting is exposed, never the rest of settings.json.
type CacheWarmingSettings struct {
	Mode     string `json:"cache_warming"`
	Revision string `json:"revision"`
}

var cacheWarmingMu sync.Mutex
var ErrCacheWarmingConflict = errors.New("Pi settings changed; reload before saving")

func ValidCacheWarming(mode string) bool {
	return mode == "off" || mode == "streaming" || mode == "idle"
}

func cacheWarmingMode(raw json.RawMessage) string {
	var mode string
	if json.Unmarshal(raw, &mode) != nil || !ValidCacheWarming(mode) {
		return "off" // Never inherit Pi's paid default when unset or unknown.
	}
	return mode
}

func cacheWarmingView(raw []byte, settings map[string]json.RawMessage) CacheWarmingSettings {
	sum := sha256.Sum256(raw)
	return CacheWarmingSettings{Mode: cacheWarmingMode(settings["cacheWarming"]), Revision: hex.EncodeToString(sum[:])}
}

func readCacheWarming(dir string) ([]byte, map[string]json.RawMessage, error) {
	if dir == "" {
		return nil, nil, errors.New("agent directory is required")
	}
	path := filepath.Join(dir, "settings.json")
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, nil, errors.New("Pi settings must be a regular file")
	}
	raw, err := readBounded(path, maxConfigBytes)
	if os.IsNotExist(err) {
		return nil, map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, nil, errors.New("read Pi settings failed")
	}
	settings, err := object(raw)
	if err != nil {
		return nil, nil, errors.New("invalid Pi settings object")
	}
	return raw, settings, nil
}

func ReadCacheWarming(dir string) (CacheWarmingSettings, error) {
	cacheWarmingMu.Lock()
	defer cacheWarmingMu.Unlock()
	raw, settings, err := readCacheWarming(dir)
	if err != nil {
		return CacheWarmingSettings{}, err
	}
	return cacheWarmingView(raw, settings), nil
}

// Save one native Pi key, preserving all unrelated settings. The whole-file
// digest fences stale UI writes, and atomic replacement freezes new Runs only.
func SaveCacheWarming(dir, mode, revision string) (CacheWarmingSettings, error) {
	if !ValidCacheWarming(mode) {
		return CacheWarmingSettings{}, errors.New("cache_warming must be off, streaming or idle")
	}
	cacheWarmingMu.Lock()
	defer cacheWarmingMu.Unlock()
	raw, settings, err := readCacheWarming(dir)
	if err != nil {
		return CacheWarmingSettings{}, err
	}
	if revision != cacheWarmingView(raw, settings).Revision {
		return CacheWarmingSettings{}, ErrCacheWarmingConflict
	}
	settings["cacheWarming"], _ = json.Marshal(mode)
	raw, err = json.Marshal(settings)
	if err != nil || len(raw) > maxConfigBytes {
		return CacheWarmingSettings{}, errors.New("Pi settings exceed size limit")
	}
	if err = os.MkdirAll(dir, 0700); err == nil {
		err = atomicPrivateWrite(filepath.Join(dir, "settings.json"), raw)
	}
	if err != nil {
		return CacheWarmingSettings{}, errors.New("save Pi settings failed")
	}
	return cacheWarmingView(raw, settings), nil
}
