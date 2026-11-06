//go:build linux || darwin

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
)

type previewServiceReply struct {
	Remote  bool `json:"remote"`
	Service struct {
		Running  bool   `json:"running"`
		Port     int    `json:"port"`
		Output   string `json:"output"`
		ExitCode *int   `json:"exit_code"`
		Stopped  bool   `json:"stopped"`
		Cleanup  string `json:"cleanup"`
	} `json:"service"`
	Error string `json:"error"`
}

func TestLocalPreviewServiceOutlivesRequestsAndStopsExplicitly(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	t.Cleanup(func() { api.StopPreviewServices(context.Background()) })
	root, _ := filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(root, "index.html"), []byte("<h1>service ok</h1>"), 0o600)
	p, _ := db.GetProject(context.Background(), "proj_botsteam")
	p.RootPath = root
	db.UpsertProject(context.Background(), p)
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	call := func(method, body string) previewServiceReply {
		t.Helper()
		var reader *bytes.Reader
		path := "/api/preview-services?project_id=proj_botsteam"
		if body != "" {
			reader = bytes.NewReader([]byte(body))
			path = "/api/preview-services"
		}
		var req *http.Request
		if reader != nil {
			req = request(method, path, reader)
		} else {
			req = request(method, path, nil)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		var out previewServiceReply
		json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != 200 && out.Error == "" {
			out.Error = w.Body.String()
		}
		return out
	}
	start := `{"project_id":"proj_botsteam","action":"start","port":` + strconv.Itoa(port) + `,"command":"echo BOTSTEAM_LEAK=${BOTSTEAM_PI_PATH:-none}; exec python3 -m http.server $PORT --bind 127.0.0.1"}`
	if out := call("POST", start); out.Error != "" || !out.Service.Running || out.Service.Port != port || out.Remote {
		t.Fatalf("start = %+v", out)
	}
	if out := call("POST", start); !strings.Contains(out.Error, "already running") {
		t.Fatalf("second start must be rejected: %+v", out)
	}
	// The dev server is reachable after the start request has returned.
	var body []byte
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/index.html")
		if err == nil {
			body, _ = readAll(resp)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("service never listened: %v %+v", err, call("GET", ""))
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(string(body), "service ok") {
		t.Fatalf("served %q", body)
	}
	status := call("GET", "")
	if !status.Service.Running || !strings.Contains(status.Service.Output, "BOTSTEAM_LEAK=none") {
		t.Fatalf("status = %+v", status)
	}
	stopped := call("POST", `{"project_id":"proj_botsteam","action":"stop"}`)
	if stopped.Error != "" || stopped.Service.Running || !stopped.Service.Stopped || stopped.Service.Cleanup != "confirmed" {
		t.Fatalf("stop = %+v", stopped)
	}
	if _, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/"); err == nil {
		t.Fatal("stopped service still answers")
	}
	for _, bad := range []string{`{"project_id":"proj_botsteam","action":"start","command":""}`, `{"project_id":"proj_botsteam","action":"restart","command":"true"}`, `{"project_id":"missing","action":"start","command":"true"}`} {
		if out := call("POST", bad); out.Error == "" {
			t.Fatalf("invalid request accepted: %s", bad)
		}
	}
}

func readAll(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	var b bytes.Buffer
	_, err := b.ReadFrom(resp.Body)
	return b.Bytes(), err
}
