package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// staticAsset is one embedded frontend file, prepared on its first request.
type staticAsset struct {
	once sync.Once
	etag string
	gz   []byte // nil when compression does not help (images, fonts, tiny files)
}

// staticAssets serves the embedded frontend. The files never change while the
// process runs, so a browser may keep them and only ask whether they are still
// current: a reload then transfers nothing, and Chromium can reuse its compiled
// scripts. "private" keeps shared caches (tunnels, proxies) out; every request
// still passes the login checks in front of this handler. API responses keep
// the no-store default set by serveSecure.
func staticAssets(web fs.FS) http.Handler {
	files := http.FileServer(http.FS(web))
	assets := map[string]*staticAsset{}
	_ = fs.WalkDir(web, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			assets[name] = &staticAsset{}
		}
		return nil
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		} else if path.Base(name) == "index.html" {
			name = "" // FileServer redirects this spelling to its directory
		}
		asset := assets[name]
		if asset == nil {
			files.ServeHTTP(w, r)
			return
		}
		asset.once.Do(func() { asset.prepare(web, name) })
		if asset.etag == "" {
			files.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "private, no-cache")
		h.Set("ETag", asset.etag)
		if asset.gz == nil {
			files.ServeHTTP(w, r)
			return
		}
		h.Set("Vary", "Accept-Encoding")
		if r.Header.Get("Range") != "" || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			files.ServeHTTP(w, r)
			return
		}
		h.Set("Content-Encoding", "gzip")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(asset.gz))
	})
}

func (a *staticAsset) prepare(web fs.FS, name string) {
	raw, err := fs.ReadFile(web, name)
	if err != nil {
		return
	}
	sum := sha256.Sum256(raw)
	a.etag = `W/"` + hex.EncodeToString(sum[:12]) + `"` // weak: shared by both encodings
	switch path.Ext(name) {
	case ".html", ".js", ".css", ".svg", ".json":
	default:
		return
	}
	var out bytes.Buffer
	zip := gzip.NewWriter(&out)
	if _, err = zip.Write(raw); err == nil && zip.Close() == nil && out.Len() < len(raw)*9/10 {
		a.gz = bytes.Clone(out.Bytes())
	}
}

func acceptsGzip(header string) bool {
	for part := range strings.SplitSeq(header, ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			q := strings.ReplaceAll(strings.ToLower(params), " ", "")
			return q != "q=0" && q != "q=0.0" && q != "q=0.00" && q != "q=0.000"
		}
	}
	return false
}
