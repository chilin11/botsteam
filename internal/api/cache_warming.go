package api

import (
	"botsteam/internal/piruntime"
	"errors"
	"net/http"
)

func (s *Server) handleCacheWarming(w http.ResponseWriter, r *http.Request) {
	var config piruntime.CacheWarmingSettings
	var err error
	if r.Method == http.MethodPost {
		var req piruntime.CacheWarmingSettings
		if decode(r, &req) != nil || !piruntime.ValidCacheWarming(req.Mode) || req.Revision == "" {
			writeError(w, 400, "explicit cache_warming (off, streaming, idle) and revision required")
			return
		}
		config, err = piruntime.SaveCacheWarming(s.agentDir(), req.Mode, req.Revision)
	} else {
		config, err = piruntime.ReadCacheWarming(s.agentDir())
	}
	if errors.Is(err, piruntime.ErrCacheWarmingConflict) {
		writeError(w, 409, err.Error())
	} else if err != nil {
		writeError(w, 500, "Pi cache warming settings unavailable")
	} else {
		writeJSON(w, 200, config)
	}
}
