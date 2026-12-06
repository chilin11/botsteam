package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// No external model/provider: bundled Pi sends its real native multimodal request
// to a loopback-only fake upstream. Also exercises API CSRF and transaction binding.
func TestAttachmentsBundledPiLoopAndNextTurn(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	agent := filepath.Join(dir, "agent")
	for _, p := range []string{root, agent} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var messages []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages json.RawMessage `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		mu.Lock()
		messages = append(messages, string(body.Messages))
		n := len(messages)
		mu.Unlock()
		text := "Acknowledged.\nLOOP_STATUS: COMPLETE"
		if n == 1 {
			text = "Continue checking.\nLOOP_STATUS: CONTINUE"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "model": "attachment-model", "created": 1, "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		emit(map[string]any{"role": "assistant", "content": text}, nil)
		emit(map[string]any{}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "apiKey": "fixture", "baseUrl": upstream.URL + "/v1", "models": []any{map[string]any{"id": "attachment-model", "input": []string{"text", "image"}, "contextWindow": 32768, "maxTokens": 1024}}}}}
	raw, _ := json.Marshal(models)
	if err := os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false,"retry":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	p.Mode = core.ModeDirect
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	emp, err := db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.ProviderID = "offline"
	emp.ModelID = "attachment-model"
	emp.ThinkingLevel = "off"
	emp.AutoCompact = false
	if err = db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, SessionDir: filepath.Join(dir, "sessions"), MaxConcurrentRuns: 1, PrepareRun: func(context.Context, *core.Task, *core.Project, *core.Employee, string) (engine.RunSetup, error) {
		return engine.RunSetup{Env: map[string]string{"PI_OFFLINE": "1", "PI_TELEMETRY": "0"}}, nil
	}})
	defer eng.Close(context.Background())
	srv := NewServer(db, eng, nil, root)
	// Until the composition-root owner adds the registration, test the new module
	// explicitly. Avoid duplicate registration once that wiring lands.
	probe := httptest.NewRequest("POST", "http://localhost/api/attachments", nil)
	if _, pattern := srv.mux.Handler(probe); pattern != "POST /api/attachments" {
		srv.registerAttachmentRoutes()
	}
	request := func(method, url string, body []byte, csrf bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+url, bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.AddCookie(&http.Cookie{Name: "botsteam_session", Value: srv.security.session})
		if csrf {
			req.Header.Set("X-Botsteam-CSRF", srv.security.csrf)
		}
		if strings.HasPrefix(url, "/api/attachments") {
			req.Header.Set("Content-Type", "application/octet-stream")
		} else {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	upload := func(name string, data []byte) core.Attachment {
		t.Helper()
		w := request("POST", "/api/attachments?project_id="+p.ID+"&channel=direct&employee_id="+emp.ID+"&name="+name, data, true)
		if w.Code != 201 {
			t.Fatalf("upload %s: %d %s", name, w.Code, w.Body.String())
		}
		var a core.Attachment
		if json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatal("bad metadata")
		}
		return a
	}
	if w := request("POST", "/api/attachments?project_id="+p.ID+"&channel=direct&employee_id="+emp.ID+"&name=no.txt", []byte("no"), false); w.Code != 403 {
		t.Fatalf("missing CSRF: %d", w.Code)
	}
	var picture bytes.Buffer
	png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	img := upload("tiny.png", picture.Bytes())
	txt := upload("note.txt", []byte("ATTACHMENT_PRIVATE_COMPLETE_TEXT"))
	submit := func(title string, ids []string, loop *core.LoopConfig) *core.Task {
		t.Helper()
		body, _ := json.Marshal(engine.SubmitTaskRequest{ProjectID: p.ID, Channel: core.ChannelDirect, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: title, Description: "Read all supplied files", AttachmentIDs: ids, Loop: loop})
		w := request("POST", "/api/tasks", body, true)
		if w.Code != 201 {
			t.Fatalf("submit: %d %s", w.Code, w.Body.String())
		}
		var task core.Task
		if json.Unmarshal(w.Body.Bytes(), &task) != nil {
			t.Fatal("task json")
		}
		for ctx.Err() == nil {
			got, err := db.GetTask(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if store.Terminal(got.Status) {
				if got.Status != core.TaskCompleted {
					t.Fatalf("task failed: %+v", got)
				}
				return got
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal(ctx.Err())
		return nil
	}
	task := submit("Read image and text", []string{img.ID, txt.ID}, &core.LoopConfig{Criteria: "Read both files", MaxRounds: 2})
	if len(task.Attachments) != 2 {
		t.Fatalf("history lacks attachments: %+v", task.Attachments)
	}
	next := upload("next.txt", []byte("NEXT_TURN_ATTACHMENT"))
	// Any file type is accepted and saved into the project for the Bot's tools.
	opaque := bytes.Repeat([]byte{0x7f, 'E', 'L', 'F', 0, 0xff}, 3<<20/6)
	tool := upload("tool.bin", opaque)
	if tool.Kind != "file" {
		t.Fatalf("opaque upload kind %q", tool.Kind)
	}
	nextTask := submit("Next question", []string{next.ID, tool.ID}, nil)
	folder := core.AttachmentUploadDir + "/direct-" + emp.ID + "/"
	if saved, _ := os.ReadFile(filepath.Join(root, folder+"tool.bin")); !bytes.Equal(saved, opaque) {
		t.Fatal("opaque attachment was not saved into the project")
	}
	if saved, _ := os.ReadFile(filepath.Join(root, folder+"next.txt")); string(saved) != "NEXT_TURN_ATTACHMENT" {
		t.Fatal("text attachment was not saved into the project")
	}
	if len(nextTask.Attachments) != 2 || nextTask.Attachments[1].WorkspacePath != folder+"tool.bin" {
		t.Fatalf("workspace path not in history: %+v", nextTask.Attachments)
	}
	mu.Lock()
	captured := append([]string(nil), messages...)
	mu.Unlock()
	if len(captured) != 3 {
		t.Fatalf("expected two Loop calls and next turn, got %d", len(captured))
	}
	for i, msg := range captured[:2] {
		if strings.Count(msg, "data:image/png;base64,") != 1 || !strings.Contains(msg, "ATTACHMENT_PRIVATE_COMPLETE_TEXT") {
			t.Fatalf("round %d lost/duplicated native image or text", i)
		}
	}
	if !strings.Contains(captured[2], "NEXT_TURN_ATTACHMENT") || !strings.Contains(captured[2], folder+"tool.bin") || strings.Contains(captured[2], base64.StdEncoding.EncodeToString(opaque[:600])) {
		t.Fatal("next-turn attachments did not reach the model as text plus workspace paths")
	}
	for _, id := range []string{img.ID, txt.ID} {
		w := request("GET", "/api/attachments/"+id+"?project_id="+p.ID, nil, false)
		if w.Code != 200 {
			t.Fatalf("download: %d", w.Code)
		}
		if id == txt.ID && !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
			t.Fatal("text must not render inline")
		}
		w = request("DELETE", "/api/attachments/"+id+"?project_id="+p.ID+"&channel=direct&employee_id="+emp.ID, nil, true)
		if w.Code != 409 {
			t.Fatalf("sent delete: %d", w.Code)
		}
	}
	// Audit must contain neither original text nor the image's base64 payload.
	events, err := db.ListEvents(ctx, task.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	eventJSON, _ := json.Marshal(events)
	for _, secret := range []string{"ATTACHMENT_PRIVATE_COMPLETE_TEXT", base64.StdEncoding.EncodeToString(picture.Bytes())} {
		if bytes.Contains(eventJSON, []byte(secret)) {
			t.Fatal("attachment leaked into events")
		}
	}
	// Only POST /api/attachments is exempt from the global 2 MiB body cap: a
	// valid >2 MiB image uploads (and its unsent draft deletes), while other
	// APIs keep the 2 MiB cap and uploads keep the exact 100 MiB per-file cap.
	noise := image.NewRGBA(image.Rect(0, 0, 900, 900))
	seed := uint32(1)
	for i := range noise.Pix {
		seed = seed*1664525 + 1013904223
		noise.Pix[i] = byte(seed >> 24)
	}
	var big bytes.Buffer
	if err = png.Encode(&big, noise); err != nil || big.Len() <= 2<<20 || big.Len() > core.MaxAttachmentImageBytes {
		t.Fatalf("fixture size %d: %v", big.Len(), err)
	}
	draft := upload("big.png", big.Bytes())
	if w := request("DELETE", "/api/attachments/"+draft.ID+"?project_id="+p.ID+"&channel=direct&employee_id="+emp.ID, nil, true); w.Code != 204 {
		t.Fatalf("draft delete: %d %s", w.Code, w.Body.String())
	}
	if _, err = eng.SteerTask(ctx, task.ID, engine.SteerRequest{Message: "look", AttachmentIDs: []string{draft.ID}}); err == nil || !strings.Contains(err.Error(), "attachments cannot be steered") {
		t.Fatalf("steer attachments must be rejected explicitly: %v", err)
	}
	for _, other := range []*http.Request{httptest.NewRequest("POST", "/api/tasks", nil), httptest.NewRequest("GET", "/api/attachments", nil), httptest.NewRequest("POST", "/api/attachments/x", nil)} {
		if requestBodyLimit(other) != 2<<20 {
			t.Fatalf("%s %s lost the 2 MiB cap", other.Method, other.URL.Path)
		}
	}
	large := bytes.Repeat([]byte("x"), core.MaxAttachmentBytes+1)
	if w := request("POST", "/api/attachments?project_id="+p.ID+"&channel=direct&employee_id="+emp.ID+"&name=large.txt", large, true); w.Code != 413 {
		data, _ := io.ReadAll(w.Result().Body)
		t.Fatalf("oversized upload: %d %s", w.Code, data)
	}
}
