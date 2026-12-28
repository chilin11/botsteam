package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// Pre-encoded pages have already been measured, including the trailing newline.
type encodedJSON []byte

func jsonEncodings(headers []string) (gzipQ, identityQ float64) {
	q := map[string]float64{}
	for _, header := range headers {
		for _, item := range strings.Split(header, ",") {
			parts := strings.Split(item, ";")
			name := strings.ToLower(strings.TrimSpace(parts[0]))
			weight := 1.0
			for _, param := range parts[1:] {
				key, value, ok := strings.Cut(param, "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
					weight = 0
					break
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil || !(v >= 0 && v <= 1) {
					weight = 0
					break
				}
				weight = v
			}
			if old, ok := q[name]; !ok || weight < old {
				q[name] = weight
			}
		}
	}
	gzipQ, explicit := q["gzip"]
	if !explicit {
		gzipQ = q["*"]
	}
	identityQ, explicit = q["identity"]
	if !explicit {
		if star, ok := q["*"]; !ok || star != 0 {
			identityQ = 1
		}
	}
	return
}

func writeNegotiatedJSON(w http.ResponseWriter, r *http.Request, status int, data any) {
	raw, ok := data.(encodedJSON)
	if !ok {
		var b bytes.Buffer
		if err := json.NewEncoder(&b).Encode(data); err != nil {
			writeError(w, 500, "could not encode response")
			return
		}
		raw = b.Bytes()
	}
	allowed := false
	switch r.URL.Path {
	case "/api/mobile/sync", "/api/mobile/thinking", "/api/tasks", "/api/projects", "/api/conversations", "/api/conversations/recent":
		allowed = true
	}
	h := w.Header()
	if allowed && r.Method == http.MethodGet && status == http.StatusOK && r.Header.Get("Range") == "" {
		h.Set("Cache-Control", "no-store")
		vary := false
		for _, line := range h.Values("Vary") {
			for _, name := range strings.Split(line, ",") {
				if strings.EqualFold(strings.TrimSpace(name), "Accept-Encoding") || strings.TrimSpace(name) == "*" {
					vary = true
				}
			}
		}
		if !vary {
			h.Add("Vary", "Accept-Encoding")
		}
		gz, id := jsonEncodings(r.Header.Values("Accept-Encoding"))
		if gz > 0 && gz >= id && len(raw) >= 2048 {
			var out bytes.Buffer
			z, _ := gzip.NewWriterLevel(&out, gzip.BestSpeed)
			_, _ = z.Write(raw)
			if z.Close() == nil && out.Len() < len(raw) {
				raw = out.Bytes()
				h.Set("Content-Encoding", "gzip")
			}
		}
		if id == 0 && h.Get("Content-Encoding") == "" {
			mobileError(w, 406, "encoding_not_acceptable")
			return
		}
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
