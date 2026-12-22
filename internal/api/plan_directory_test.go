package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func TestPlanFirstReplacedDirectoryHTTP(t *testing.T) {
	pi, err := filepath.Abs("../../resources/pi-engine/pi")
	notificationMust(t, err)
	if _, err = os.Stat(pi); err != nil {
		t.Skip("bundled Pi not installed")
	}
	ext, err := filepath.Abs("../../resources/extensions/control-entry.ts")
	notificationMust(t, err)
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "plan.db"))
	notificationMust(t, err)
	defer db.Close()
	p, err := db.GetProject(ctx, "proj_botsteam")
	notificationMust(t, err)
	p.RootPath = filepath.Join(dir, "project")
	notificationMust(t, os.Mkdir(p.RootPath, 0700))
	notificationMust(t, db.UpsertProject(ctx, p))
	for _, id := range []string{p.LeaderEmployeeID, "bot_frontend"} {
		emp, err := db.GetEmployee(ctx, id)
		notificationMust(t, err)
		emp.ProviderID = "fixture"
		emp.ModelID = "offline"
		notificationMust(t, db.UpsertEmployee(ctx, emp))
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		args := `{"plan_id":"p","summary":"check","tasks":[{"key":"work","assigned_employee_id":"bot_frontend","title":"check","description":"check files","acceptance":"report","assessment":{"work_class":"standard","selection_reason":"UI owner"}}]}`
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `data: {"id":"fixture","object":"chat.completion.chunk","created":1,"model":"offline","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call1","type":"function","function":{"name":"delegate_tasks","arguments":%q}}]},"finish_reason":null}]}

data: {"id":"fixture","object":"chat.completion.chunk","created":1,"model":"offline","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`, args)
	}))
	defer model.Close()
	agent := t.TempDir()
	models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":"%s/v1","apiKey":"fixture","models":[{"id":"offline","contextWindow":128000,"maxTokens":2048}]}}}`, model.URL)
	notificationMust(t, os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600))
	broker := permissions.New(time.Second, nil)
	var bridge *httptest.Server
	eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, run string) (engine.RunSetup, error) {
		key, stop := broker.Register(ctx, permissions.Run{RunID: run, TaskID: task.ID, EmployeeID: emp.ID, ProjectID: p.ID, Root: p.RootPath, ReadOnly: task.ReadOnly})
		return engine.RunSetup{ExtensionPath: ext, Cleanup: stop, Env: map[string]string{"PI_OFFLINE": "1", "BOTSTEAM_BRIDGE_URL": bridge.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": key}}, nil
	}})
	s := NewServer(db, eng, nil)
	s.ConfigureServices(Services{Permissions: broker})
	bridge = httptest.NewServer(s)
	defer bridge.Close()
	defer eng.Close(context.Background())
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "propose", PlanFirst: true})
	notificationMust(t, err)
	var d store.Draft
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		ds, err := db.Drafts(ctx, task.ID)
		notificationMust(t, err)
		d = ds[0]
		if d.State == "awaiting_confirmation" {
			break
		}
		if d.State == "cancelled" || time.Now().After(deadline) {
			run, _ := db.GetLatestRunByTask(ctx, task.ID)
			t.Fatal(d.State, run.ErrorMessage)
		}
	}
	notificationMust(t, os.Rename(p.RootPath, p.RootPath+".moved"))
	notificationMust(t, os.Mkdir(p.RootPath, 0700))
	body := jsonString(store.PlanDecision{ID: d.ID, Revision: d.Revision, Action: "approve", Digest: d.Digest, RequestID: strings.Repeat("a", 32)})
	req := httptest.NewRequest("POST", "http://localhost/api/tasks/"+task.ID+"/plan/decision", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("Authorization", "Bearer "+s.LoginToken())
	req.Header.Set("X-Botsteam-CSRF", s.security.csrf)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	var failure struct{ Code string }
	notificationMust(t, json.Unmarshal(w.Body.Bytes(), &failure))
	children, err := db.ListSubtasks(ctx, task.ID)
	notificationMust(t, err)
	if w.Code != 409 || failure.Code != "plan_stale" || len(children) > 0 {
		t.Fatal(w.Code, w.Body.String(), children)
	}
}
