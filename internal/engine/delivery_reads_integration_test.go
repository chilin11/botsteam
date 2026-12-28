package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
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
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/readbatch"
	"botsteam/internal/store"
)

func TestBundledPiDependencyReadsCurrentRanges(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(err)
	must(os.Mkdir(filepath.Join(root, "src"), 0700))
	body := func(marker string) string {
		return strings.Repeat("// context\n", 73) + marker + "\n" + strings.Repeat("// later\n", 425) + "OUTSIDE_WINDOW\n"
	}
	write := func(path, text string) { t.Helper(); must(os.WriteFile(filepath.Join(root, path), []byte(text), 0600)) }
	write("src/cache.ts", body("OLD_ONLY"))
	write("src/wire.ts", strings.Repeat("// wire\n", 100))
	write("src/unlisted.ts", "UNLISTED_BODY\n")
	current := body("NEW_ONLY")
	confirmed := body("LEADER_CURRENT")
	var steps atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req capturedContextRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) == 0 {
			http.Error(w, "invalid request", 400)
			return
		}
		step := steps.Add(1)
		last := req.Messages[len(req.Messages)-1]
		var calls []any
		tool := func(name, args string) {
			calls = append(calls, map[string]any{"index": len(calls), "id": fmt.Sprintf("c%d_%d", step, len(calls)), "type": "function", "function": map[string]string{"name": name, "arguments": args}})
		}
		answer := "Done."
		switch step {
		case 1:
			tool("read", `{"path":"src/cache.ts","offset":50,"limit":50}`)
			tool("read_batch", `{"files":[{"path":"src/wire.ts","ranges":[[10,30]]},{"path":"src/unlisted.ts"}]}`)
		case 2:
			all, _ := json.Marshal(req.Messages)
			if !strings.Contains(string(all), "OLD_ONLY") || !strings.Contains(string(all), "UNLISTED_BODY") {
				t.Error("source did not read actual upstream files")
			}
			answer = "Use `src/cache.ts:74` and `src/wire.ts` for the fix."
		case 3:
			var parts []struct{ Text string }
			if json.Unmarshal(last.Content, &parts) != nil || len(parts) != 1 {
				t.Error("missing assignment")
				break
			}
			text := parts[0].Text
			_, data, found := strings.Cut(text, "Upstream deliveries (member reports, not independent verification):\n")
			var packet struct {
				Deliveries []struct {
					Hint json.RawMessage `json:"suggested_read_batch"`
				} `json:"dependency_deliveries"`
			}
			if !found || json.NewDecoder(strings.NewReader(data)).Decode(&packet) != nil || len(packet.Deliveries) != 1 || strings.Contains(text, "src/unlisted.ts") || strings.Contains(text, "OLD_ONLY") || !strings.Contains(string(req.Tools), `"name":"read_batch"`) {
				t.Error("missing, unauthorized or unsafe handoff")
				break
			}
			hint := string(packet.Deliveries[0].Hint)
			if hint != `{"files":[{"path":"src/cache.ts","ranges":[[62,86]]},{"path":"src/wire.ts","ranges":[[10,30]]}]}` {
				t.Errorf("unexpected hint: %q", hint)
				break
			}
			t.Logf("handoff read_batch arguments: %d bytes", len(hint))
			tool("read_batch", hint)
		case 4:
			var raw string
			var result readbatch.Response
			if last.Role != "tool" || json.Unmarshal(last.Content, &raw) != nil || json.Unmarshal([]byte(raw), &result) != nil || len(result.Items) != 2 || result.Truncated {
				t.Error("missing downstream read")
				break
			}
			first := result.Items[0]
			if first.Version != readbatch.Version([]byte(current)) || !strings.Contains(raw, "NEW_ONLY") || strings.Contains(raw, "OLD_ONLY") || strings.Contains(raw, "OUTSIDE_WINDOW") || len(first.Ranges) != 1 || first.Ranges[0].Start != 62 || first.Ranges[0].End != 86 || result.Items[1].Status != "ok" {
				t.Error("stale, incomplete or oversized downstream result")
			}
			t.Logf("downstream result: %d bytes, current version, 46 requested lines", len(raw))
			answer = "Also checked src/cache.ts:80 and src/wire.ts:15."
		case 5:
			var parts []struct{ Text string }
			if json.Unmarshal(last.Content, &parts) != nil || len(parts) != 1 {
				t.Error("missing leader input")
				break
			}
			text := parts[0].Text
			_, data, found := strings.Cut(text, "not permission grants):\n")
			var packet struct {
				Hint       json.RawMessage   `json:"suggested_read_batch"`
				Deliveries []json.RawMessage `json:"ready_child_deliveries"`
			}
			if !found || json.NewDecoder(strings.NewReader(data)).Decode(&packet) != nil || len(packet.Deliveries) != 2 || strings.Contains(text, "src/unlisted.ts") || strings.Contains(text, "NEW_ONLY") || !strings.Contains(string(req.Tools), `"name":"read_batch"`) {
				t.Error("missing or unsafe leader delivery")
				break
			}
			hint := string(packet.Hint)
			if hint != `{"files":[{"path":"src/cache.ts","ranges":[[62,86]]},{"path":"src/wire.ts","ranges":[[10,30]]}]}` {
				t.Errorf("leader received %q", hint)
				break
			}
			tool("read_batch", hint)
		case 6:
			var raw string
			var result readbatch.Response
			if last.Role != "tool" || json.Unmarshal(last.Content, &raw) != nil || json.Unmarshal([]byte(raw), &result) != nil || len(result.Items) != 2 || result.Truncated || result.Items[0].Version != readbatch.Version([]byte(confirmed)) || !strings.Contains(raw, "LEADER_CURRENT") || strings.Contains(raw, "OUTSIDE_WINDOW") {
				t.Error("leader did not receive current content and version")
			}
			t.Log("leader: two deliveries, one read_batch, 46 lines, verified post-delivery change")
		default:
			t.Errorf("unexpected model request %d", step)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, finish any) {
			chunk, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "model": "m", "created": 1, "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		if len(calls) > 0 {
			emit(map[string]any{"role": "assistant", "tool_calls": calls}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			emit(map[string]any{"role": "assistant", "content": answer}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	agent := t.TempDir()
	models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"offline","models":[{"id":"m","contextWindow":65536,"maxTokens":1024}]}}}`, model.URL+"/v1")
	must(os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600))
	for _, file := range []string{"control-entry.ts", "control.cjs"} {
		data, err := os.ReadFile(filepath.Join("../../resources/extensions", file))
		must(err)
		must(os.WriteFile(filepath.Join(agent, file), data, 0600))
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	defer db.Close()
	project, err := db.GetProject(ctx, "proj_botsteam")
	must(err)
	project.RootPath = root
	must(db.UpsertProject(ctx, project))
	for _, id := range []string{"bot_frontend", "bot_backend_senior", "bot_leader"} {
		emp, err := db.GetEmployee(ctx, id)
		must(err)
		emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.ToolCapabilities = "fixture", "m", "off", []string{"files"}
		if id == "bot_leader" {
			emp.ToolCapabilities = append(emp.ToolCapabilities, "planning")
		}
		must(db.UpsertEmployee(ctx, emp))
	}
	broker := permissions.New(time.Second, nil)
	var url string
	eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, PrepareRun: func(ctx context.Context, t *core.Task, p *core.Project, emp *core.Employee, run string) (engine.RunSetup, error) {
		token, release := broker.Register(ctx, permissions.Run{TaskID: t.ID, RunID: run, ProjectID: p.ID, Root: p.RootPath, EmployeeID: emp.ID, AutoApprove: true})
		return engine.RunSetup{ExtensionPath: filepath.Join(agent, "control-entry.ts"), Env: map[string]string{"BOTSTEAM_RUN_TOKEN": token, "BOTSTEAM_BRIDGE_URL": url, "PI_OFFLINE": "1", "BOTSTEAM_DEFER_TOOLS": "1"}, Cleanup: release}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: t.TempDir()})
	defer srv.Close()
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	url = bridge.URL + "/api/runtime"
	parent := &core.Task{ID: "parent", ProjectID: project.ID, AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "test"}
	must(db.CreateTask(ctx, parent))
	for i, id := range []string{"bot_frontend", "bot_backend_senior"} {
		member := &core.Task{ID: fmt.Sprintf("member%d", i), ProjectID: project.ID, ParentID: parent.ID, AssignedEmployeeID: id, Mode: core.ModeDirect, Title: "Inspect code"}
		if i == 1 {
			write("src/cache.ts", current)
			member.DependencyTaskIDs = []string{"member0"}
		}
		must(db.CreateTask(ctx, member))
		must(eng.ExecuteTask(ctx, member.ID))
	}
	if steps.Load() != 4 {
		t.Fatalf("expected two requests per member, got %d", steps.Load())
	}
	write("src/cache.ts", confirmed)
	must(eng.ExecuteTask(ctx, parent.ID))
	if steps.Load() != 6 {
		t.Fatalf("expected one leader check then convergence, got %d requests", steps.Load())
	}
}
