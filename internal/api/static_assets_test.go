package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStaticAssetsCompressAndRevalidate(t *testing.T) {
	script := strings.Repeat("const value = 1;\n", 400)
	h := staticAssets(fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>x</title>")},
		"app.js":     {Data: []byte(script)},
		"logo.png":   {Data: []byte("\x89PNG\r\n\x1a\nxxxx")},
	})
	get := func(target string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		w.Header().Set("Cache-Control", "no-store") // serveSecure's default
		h.ServeHTTP(w, r)
		return w
	}

	zipped := get("/app.js", "Accept-Encoding", "gzip, br")
	if zipped.Code != 200 || zipped.Header().Get("Content-Encoding") != "gzip" || zipped.Body.Len() >= len(script)/2 ||
		zipped.Header().Get("Cache-Control") != "private, no-cache" || zipped.Header().Get("Vary") != "Accept-Encoding" ||
		!strings.HasPrefix(zipped.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("gzip response: %d %v (%d bytes)", zipped.Code, zipped.Header(), zipped.Body.Len())
	}
	reader, err := gzip.NewReader(zipped.Body)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := io.ReadAll(reader); err != nil || string(raw) != script {
		t.Fatalf("gzip body differs: %v", err)
	}
	for _, encoding := range []string{"", "br", "gzip;q=0", "gzip; q=0.0"} {
		if w := get("/app.js", "Accept-Encoding", encoding); w.Code != 200 || w.Header().Get("Content-Encoding") != "" || w.Body.String() != script {
			t.Fatalf("%q: plain response expected, got %d %v", encoding, w.Code, w.Header())
		}
	}
	if w := get("/app.js", "Accept-Encoding", "gzip", "Range", "bytes=0-4"); w.Code != 206 || w.Body.String() != script[:5] {
		t.Fatalf("range: %d %q", w.Code, w.Body.String())
	}
	etag := zipped.Header().Get("ETag")
	for _, encoding := range []string{"", "gzip"} {
		if w := get("/app.js", "Accept-Encoding", encoding, "If-None-Match", etag); w.Code != 304 || w.Body.Len() != 0 {
			t.Fatalf("unchanged file was sent again: %d", w.Code)
		}
	}
	if w := get("/app.js", "If-None-Match", `W/"older"`); w.Code != 200 {
		t.Fatalf("changed file: %d", w.Code)
	}

	if w := get("/"); w.Code != 200 || !strings.Contains(w.Body.String(), "<title>") || w.Header().Get("ETag") == "" {
		t.Fatalf("index: %d %v", w.Code, w.Header())
	}
	if w := get("/logo.png", "Accept-Encoding", "gzip"); w.Code != 200 || w.Header().Get("Content-Encoding") != "" || w.Header().Get("ETag") == "" {
		t.Fatalf("image: %d %v", w.Code, w.Header())
	}
	if w := get("/index.html"); w.Code != 301 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("index alias: %d %v", w.Code, w.Header())
	}
	if w := get("/missing.js"); w.Code != 404 || w.Header().Get("ETag") != "" || strings.Contains(w.Header().Get("Cache-Control"), "private") {
		t.Fatalf("missing: %d %v", w.Code, w.Header())
	}
}
