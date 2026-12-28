package api

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNegotiatedJSON(t *testing.T) {
	for _, tc := range []struct {
		encoding string
		size     int
		gzip     bool
		status   int
	}{
		{"", 3000, false, 200}, {"gzip", 2047, false, 200}, {"gZiP", 2048, true, 200}, {"gzip;q=0,*;q=1", 3000, false, 200}, {"gzip;q=0.3,identity;q=.8", 3000, false, 200}, {"gzip;Q=0.9,identity;q=0.2", 3000, true, 200}, {"*;q=0", 3000, false, 406}, {"br,identity;q=0", 3000, false, 406}, {"identity;q=0,gzip", 2047, false, 406}, {"gzip;q=0,identity;q=0", 2048, false, 406}, {"identity", 4096, false, 200}, {"*", 2048, true, 200},
	} {
		r := httptest.NewRequest("GET", "/api/mobile/sync", nil)
		for _, v := range strings.Split(tc.encoding, ",") {
			r.Header.Add("Accept-Encoding", v)
		}
		w := httptest.NewRecorder()
		w.Header().Set("Vary", "Origin")
		value := strings.Repeat("A", tc.size-3)
		writeNegotiatedJSON(w, r, 200, value)
		if w.Code != tc.status || (w.Header().Get("Content-Encoding") == "gzip") != tc.gzip || w.Header().Get("Cache-Control") != "no-store" || strings.Join(w.Header().Values("Vary"), ",") != "Origin,Accept-Encoding" {
			t.Fatal(tc, w.Code, w.Header())
		}
		if tc.status == 406 {
			if !strings.Contains(w.Body.String(), "encoding_not_acceptable") {
				t.Fatal(w.Body.String())
			}
			continue
		}
		body := w.Body.Bytes()
		if tc.gzip {
			z, err := gzip.NewReader(bytes.NewReader(body))
			notificationMust(t, err)
			body, err = io.ReadAll(z)
			notificationMust(t, err)
			notificationMust(t, z.Close())
		}
		if len(body) != tc.size || string(body) != "\""+value+"\"\n" {
			t.Fatal(tc)
		}
	}
	for _, tc := range []struct{ method, path, rangeHeader string }{{"POST", "/api/mobile/sync", ""}, {"GET", "/api/session", ""}, {"GET", "/api/mobile/events", ""}, {"GET", "/api/attachments/file", ""}, {"GET", "/api/tasks", "bytes=0-1"}} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		r.Header.Set("Range", tc.rangeHeader)
		w := httptest.NewRecorder()
		writeNegotiatedJSON(w, r, 200, strings.Repeat("A", 4096))
		if w.Header().Get("Content-Encoding") != "" {
			t.Fatal(tc)
		}
	}
}
