package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"botsteam/internal/core"
)

// A continued member session is only cheaper than a fresh one while the
// provider still serves its history from cache; after that the whole history
// is re-sent at the uncached price. The usable window is learned per
// provider/model from real observations: the first model call of a run that
// continued a session reports cacheRead, and Go knows how long that session
// had been idle. Root chats always continue (their continuity is a product
// rule) and are the main source of samples.
const (
	cacheWindowDefault = 5 * time.Minute
	cacheWindowMax     = time.Hour
	cacheSampleTTL     = 7 * 24 * time.Hour
	cacheSamplesPerKey = 32
	cacheWarmTokens    = 1024 // cacheRead at least this large proves a warm prefix
	cacheColdTokens    = 4096 // an uncached prompt this large should have been cacheable
	cacheWindowsFile   = "cache-windows.json"
)

type cacheSample struct {
	At    time.Time `json:"at"`
	GapMS int64     `json:"gap_ms"`
	Warm  bool      `json:"warm"`
}

type cacheProbe struct {
	key      string
	lastUsed time.Time
	sentAt   time.Time
}

type cacheWindows struct {
	mu      sync.Mutex
	path    string
	loaded  bool
	samples map[string][]cacheSample
	probes  map[string]cacheProbe // runID -> continued session waiting for its first call
}

func newCacheWindows(sessionDir string) *cacheWindows {
	c := &cacheWindows{samples: map[string][]cacheSample{}, probes: map[string]cacheProbe{}}
	if sessionDir != "" {
		c.path = filepath.Join(sessionDir, cacheWindowsFile)
	}
	return c
}

func cacheModelKey(emp *core.Employee) string {
	if emp == nil {
		return ""
	}
	return emp.ProviderID + "\x00" + emp.ModelID
}

func (c *cacheWindows) loadLocked() {
	if c.loaded || c.path == "" {
		return
	}
	c.loaded = true
	raw, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var stored map[string][]cacheSample
	if json.Unmarshal(raw, &stored) == nil && stored != nil {
		c.samples = stored
	}
}

func (c *cacheWindows) saveLocked() {
	if c.path == "" {
		return
	}
	raw, err := json.Marshal(c.samples)
	if err != nil || os.MkdirAll(filepath.Dir(c.path), 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), ".cache-windows-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(raw); err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err == nil {
		_ = os.Rename(tmp.Name(), c.path)
	}
}

// window is how long after its last use a session is still expected to be
// served from cache. 0 means this model showed no cross-turn caching at all.
func (c *cacheWindows) window(key string, now time.Time) time.Duration {
	if c == nil {
		return cacheWindowDefault
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	return windowFrom(c.samples[key], now)
}

func windowFrom(samples []cacheSample, now time.Time) time.Duration {
	recent := make([]cacheSample, 0, len(samples))
	for _, s := range samples {
		if now.Sub(s.At) <= cacheSampleTTL && !s.At.After(now) {
			recent = append(recent, s)
		}
	}
	if len(recent) == 0 {
		return cacheWindowDefault
	}
	// A warm gap counts unless a LATER cold sample at an equal or shorter gap
	// shows the provider stopped caching that long (routing/TTL changed).
	var warm time.Duration
	for _, s := range recent {
		gap := time.Duration(s.GapMS) * time.Millisecond
		if !s.Warm || gap <= warm {
			continue
		}
		refuted := false
		for _, o := range recent {
			if !o.Warm && o.At.After(s.At) && o.GapMS <= s.GapMS {
				refuted = true
				break
			}
		}
		if !refuted {
			warm = gap
		}
	}
	if warm == 0 {
		for _, o := range recent {
			if !o.Warm && time.Duration(o.GapMS)*time.Millisecond <= cacheWindowDefault {
				return 0 // even short gaps were uncached: continuing only re-sends history
			}
		}
		return cacheWindowDefault
	}
	if warm < cacheWindowDefault {
		warm = cacheWindowDefault
	}
	if warm > cacheWindowMax {
		warm = cacheWindowMax
	}
	return warm
}

// expect registers a run that continued a session last used at lastUsed.
func (c *cacheWindows) expect(runID, key string, lastUsed time.Time) {
	if c == nil || runID == "" || key == "" || lastUsed.IsZero() {
		return
	}
	c.mu.Lock()
	c.probes[runID] = cacheProbe{key: key, lastUsed: lastUsed}
	c.mu.Unlock()
}

func (c *cacheWindows) sent(runID string, at time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if probe, ok := c.probes[runID]; ok && probe.sentAt.IsZero() {
		probe.sentAt = at
		c.probes[runID] = probe
	}
}

func (c *cacheWindows) forget(runID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.probes, runID)
	c.mu.Unlock()
}

type cacheObservation struct {
	Call       int    `json:"call"`
	Settled    bool   `json:"settled"`
	StopReason string `json:"stop_reason"`
	Tools      string `json:"tools_sha256"`
	System     string `json:"system_sha256"`
	Tokens     struct {
		Input      int64  `json:"input"`
		CacheRead  *int64 `json:"cacheRead"`
		CacheWrite int64  `json:"cacheWrite"`
	} `json:"tokens"`
}

func parseCacheObservation(payload string) cacheObservation {
	var o cacheObservation
	if json.Unmarshal([]byte(payload), &o) != nil {
		return cacheObservation{}
	}
	return o
}

func (o cacheObservation) sample() (warm, known bool) {
	t := o.Tokens
	if !o.Settled || o.StopReason == "error" || o.StopReason == "aborted" || t.CacheRead == nil || t.Input < 0 || t.CacheWrite < 0 {
		return false, false
	}
	if *t.CacheRead >= cacheWarmTokens {
		return true, true
	}
	return false, *t.CacheRead == 0 && t.Input+t.CacheWrite >= cacheColdTokens
}

// The observation arrives at message end, not when the request was sent.
func (c *cacheWindows) observe(runID string, o cacheObservation, now time.Time) {
	if c == nil || o.Call != 1 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	probe, ok := c.probes[runID]
	if !ok {
		return
	}
	delete(c.probes, runID)
	gap := probe.sentAt.Sub(probe.lastUsed)
	warm, known := o.sample()
	if !known || probe.sentAt.IsZero() || probe.lastUsed.IsZero() || gap <= 0 {
		return
	}
	c.loadLocked()
	list := append(c.samples[probe.key], cacheSample{At: now.UTC(), GapMS: gap.Milliseconds(), Warm: warm})
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
	if len(list) > cacheSamplesPerKey {
		list = list[len(list)-cacheSamplesPerKey:]
	}
	c.samples[probe.key] = list
	c.saveLocked()
}
