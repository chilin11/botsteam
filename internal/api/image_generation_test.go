package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/imagegen"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
)

func TestImageGenerationSettingsAndRuntime(t *testing.T) {
	var pngData bytes.Buffer
	picture := image.NewRGBA(image.Rect(0, 0, 12, 8))
	picture.Set(1, 1, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&pngData, picture); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(pngData.Bytes())
	var calls atomic.Int32
	var edits atomic.Int32
	var fail atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-image-secret" {
			t.Error("image key was not resolved server-side")
		}
		if fail.Load() {
			w.WriteHeader(429)
			_, _ = w.Write([]byte("PRIVATE_UPSTREAM_RESPONSE fixture-image-secret"))
			return
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			var request map[string]any
			if json.NewDecoder(r.Body).Decode(&request) != nil || request["model"] != "image-fixture" || request["prompt"] == "" {
				t.Error("wrong image-generation JSON")
			}
		case "/v1/images/edits":
			edits.Add(1)
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
				return
			}
			defer r.MultipartForm.RemoveAll()
			file, _, err := r.FormFile("image")
			if err != nil {
				t.Error("reference image missing")
				return
			}
			file.Close()
			if r.FormValue("model") != "image-fixture" {
				t.Error("wrong edit model")
			}
		default:
			t.Errorf("unexpected image endpoint %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": encoded}}})
	}))
	defer upstream.Close()
	srv, db, request := setupTestServer(t)
	defer db.Close()
	data := t.TempDir()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{DataDir: data, Permissions: broker})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(method, path, strings.NewReader(body)))
		return w
	}
	config := `{"provider_id":"pictures","model_id":"image-fixture","protocol":"openai-images","revision":0}`
	if w := call("GET", "/api/image-generation", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"revision":0`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/image-generation", config); w.Code != 400 {
		t.Fatal("missing provider accepted", w.Code)
	}
	provider, _ := json.Marshal(map[string]any{"id": "pictures", "api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "fixture-image-secret", "models": []any{}})
	if w := call("POST", "/api/providers", string(provider)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/image-generation", config); w.Code != 200 || strings.Contains(w.Body.String(), "fixture-image-secret") {
		t.Fatal(w.Code, w.Body.String())
	}
	if calls.Load() != 0 {
		t.Fatal("saving configuration spent an image request")
	}
	if w := call("POST", "/api/image-generation", config); w.Code != 409 {
		t.Fatal("stale revision overwrote image configuration")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	project, _ := db.GetProject(ctx, "proj_botsteam")
	project.RootPath = root
	if err := db.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "image-fixture-task", ProjectID: project.ID, AssignedEmployeeID: "bot_frontend", Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: "Make an image"}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(ctx, &core.Run{ID: "image-fixture-run", TaskID: task.ID, EmployeeID: "bot_frontend", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	if err := broker.SetPolicy(permissions.Policy{ProjectID: project.ID, Root: root, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	token, done := broker.Register(ctx, permissions.Run{RunID: "image-fixture-run", TaskID: task.ID, ProjectID: project.ID, EmployeeID: "bot_frontend", Root: root})
	defer done()
	tool := func(args string) *httptest.ResponseRecorder {
		req := request("POST", "/api/runtime/tool", strings.NewReader(`{"name":"GenerateImages","call_id":"picture-call","args":`+args+`}`))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	w := tool(`{"prompt":"A red square","output_path":"assets/sample.png"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var generated struct {
		ID      string `json:"id"`
		URL     string `json:"url"`
		ImageID string `json:"image_id"`
		Base64  string `json:"image_base64"`
	}
	if json.Unmarshal(w.Body.Bytes(), &generated) != nil || generated.ID == "" || generated.Base64 != encoded {
		t.Fatal("missing real image", w.Body.String())
	}
	if got, err := os.ReadFile(filepath.Join(root, "assets/sample.png")); err != nil || !bytes.Equal(got, pngData.Bytes()) {
		t.Fatal("project output mismatch", err)
	}
	if w := call("GET", generated.URL+"?download=1", ""); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), pngData.Bytes()) || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("authenticated download failed", w.Code)
	}
	badReq := request("GET", generated.URL, nil)
	badReq.Header.Del("Authorization")
	bad := httptest.NewRecorder()
	srv.ServeHTTP(bad, badReq)
	if bad.Code != 401 {
		t.Fatal("image download allowed without login")
	}
	if w := tool(`{"prompt":"Keep the same composition, make it blue","reference_images":["` + generated.ImageID + `"]}`); w.Code != 200 || edits.Load() != 1 {
		t.Fatal("generated reference edit failed", w.Code, w.Body.String())
	}
	if w := tool(`{"prompt":"Do not overwrite","output_path":"assets/sample.png"}`); w.Code != 409 || calls.Load() != 2 {
		t.Fatal("existing output spent generation credits", w.Code, calls.Load())
	}
	if w := tool(`{"prompt":"Bad reference","reference_images":["../outside.png"]}`); w.Code != 400 || calls.Load() != 2 {
		t.Fatal("reference escaped project")
	}
	events, err := db.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.Type == "image_generated" {
			count++
			if strings.Contains(event.Payload, encoded) || strings.Contains(event.Payload, "fixture-image-secret") || strings.Contains(event.Payload, "red square") {
				t.Fatal("image body, prompt or credentials leaked into events")
			}
		}
	}
	if count != 2 {
		t.Fatalf("durable image events=%d", count)
	}
	w = call("POST", "/api/direct", `{"employee_id":"bot_frontend"}`)
	var chat core.Project
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &chat) != nil || !core.IsDirectorylessProject(&chat) {
		t.Fatal("no-directory fixture", w.Code, w.Body.String())
	}
	chatTask := &core.Task{ID: "image-chat-task", ProjectID: chat.ID, AssignedEmployeeID: "bot_frontend", Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: "Chat image"}
	if err := db.CreateTask(ctx, chatTask); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(ctx, &core.Run{ID: "image-chat-run", TaskID: chatTask.ID, EmployeeID: "bot_frontend", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	chatToken, chatDone := broker.Register(ctx, permissions.Run{RunID: "image-chat-run", TaskID: chatTask.ID, ProjectID: chat.ID, EmployeeID: "bot_frontend", ToolCapabilities: []string{}})
	defer chatDone()
	token = chatToken
	fail.Store(true)
	if w := tool(`{"prompt":"Provider failure"}`); w.Code != 502 || calls.Load() != 3 || strings.Contains(w.Body.String(), "PRIVATE_UPSTREAM") || strings.Contains(w.Body.String(), "fixture-image-secret") {
		t.Fatal("failure retried or leaked provider response", w.Code, w.Body.String(), calls.Load())
	}
	// Pure generation does not require a selected project directory or file tools.
	fail.Store(false)
	if w := tool(`{"prompt":"No working directory"}`); w.Code != 200 {
		t.Fatal("chat-only generation requires directory", w.Code, w.Body.String())
	}
}

func TestImageGenerationGeminiNativeAndNoRedirect(t *testing.T) {
	// The native request must use x-goog-api-key and inlineData, never query secrets.
	var imageData bytes.Buffer
	_ = png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 3, 2)))
	encoded := base64.StdEncoding.EncodeToString(imageData.Bytes())
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1beta/models/gemini-image-fixture:generateContent" || r.URL.RawQuery != "" || r.Header.Get("x-goog-api-key") != "gemini-fixture-key" {
			t.Error("wrong Gemini endpoint/auth")
		}
		var body struct {
			Contents []struct {
				Parts []map[string]json.RawMessage `json:"parts"`
			} `json:"contents"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Contents) != 1 || len(body.Contents[0].Parts) != 2 || body.Contents[0].Parts[1]["inlineData"] == nil {
			t.Error("Gemini reference missing")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]string{"mimeType": "image/png", "data": encoded}}}}}}})
	}))
	defer provider.Close()
	// Client-only fixture below does not need a server DB or a running Pi.
	p, err := imagegen.Resolve(piruntime.ProviderConfig{BaseURL: provider.URL, APIKey: "gemini-fixture-key"})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := imagegen.Inspect(imageData.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	config := imagegen.Config{ProviderID: "fixture", ModelID: "gemini-image-fixture", Protocol: imagegen.Gemini}
	got, err := imagegen.Generate(context.Background(), p, config, "Make it blue", []imagegen.Image{ref})
	if err != nil || !bytes.Equal(got.Data, imageData.Bytes()) {
		t.Fatal("native image result", err)
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, provider.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	p.BaseURL = redirect.URL
	if _, err = imagegen.Generate(context.Background(), p, config, "Do not forward the key", nil); err == nil {
		t.Fatal("redirect accepted")
	}
	if requests.Load() != 1 {
		t.Fatal("Gemini request retried", requests.Load())
	}
}
