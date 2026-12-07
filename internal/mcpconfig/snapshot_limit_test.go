package mcpconfig

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSnapshotRunServerLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	stdio := func(id string, enabled bool) Server {
		return Server{ID: id, Type: "stdio", Enabled: enabled, Command: "/bin/echo"}
	}
	project := Config{Revision: 3, GlobalEnabled: map[string]bool{"a02": false, "a03": true}}
	for i := 19; i >= 0; i-- {
		project.Servers = append(project.Servers, stdio(fmt.Sprintf("p%02d", i), true))
	}
	project.Servers = append(project.Servers, stdio("a00", false), stdio("a01", true))
	global := Config{}
	for i := 19; i >= 0; i-- {
		global.Servers = append(global.Servers, stdio(fmt.Sprintf("a%02d", i), i != 3))
	}
	global.Servers = append(global.Servers, Server{ID: "zz", Type: "http", Enabled: true, URL: "https://example.test/mcp",
		Query: map[string]string{"api_key": "skipped-secret"}, AllowedTools: []string{"skipped_tool"}})
	global.Servers = append(global.Servers, Server{ID: "zy", Type: "stdio", Enabled: true, Command: "/bin/echo", Args: []string{"${workspaceFolder}"}})
	if err := writePrivate(path, map[string]Config{"P": project, GlobalKey: global}); err != nil {
		t.Fatal(err)
	}
	m, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, ids, err := m.Snapshot("P", "", "", 0) // skipped workspace placeholder must not be expanded
	if err != nil || len(ids) != MaxRunServers {
		t.Fatalf("snapshot: %v %v", ids, err)
	}
	var payload struct {
		Servers   map[string]json.RawMessage `json:"mcpServers"`
		Selection RunSelection               `json:"botsteamSelection"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || len(payload.Servers) != MaxRunServers {
		t.Fatalf("payload: %s, err %v", raw, err)
	}
	wantIDs := []string{"a01"}
	for i := 0; i < 20; i++ {
		wantIDs = append(wantIDs, fmt.Sprintf("p%02d", i))
	}
	for i := 3; i <= 13; i++ {
		wantIDs = append(wantIDs, fmt.Sprintf("a%02d", i))
	}
	wantSkipped := []SkippedServer{}
	for _, id := range []string{"a14", "a15", "a16", "a17", "a18", "a19", "zy", "zz"} {
		wantSkipped = append(wantSkipped, SkippedServer{ID: id, Reason: RunServerLimit})
		if _, ok := payload.Servers[id]; ok {
			t.Fatalf("skipped server %s was dialable", id)
		}
	}
	want := RunSelection{SelectedIDs: wantIDs, Skipped: wantSkipped}
	if !reflect.DeepEqual(payload.Selection, want) || strings.Contains(string(raw), "skipped-secret") || strings.Contains(string(raw), "skipped_tool") || strings.Contains(string(raw), "botsteamOAuthStore") {
		t.Fatalf("snapshot selection %+v, want %+v", payload.Selection, want)
	}
	_, _, status, err := m.ProjectStatus("P")
	if err != nil || !reflect.DeepEqual(status, want) {
		t.Fatalf("status %+v, want %+v: %v", status, want, err)
	}
	probe, _, err := m.Snapshot("P", "", "p19", project.Revision)
	var probeSelection struct {
		Selection    RunSelection `json:"botsteamSelection"`
		RunSelection RunSelection `json:"botsteamRunSelection"`
	}
	if err != nil || json.Unmarshal(probe, &probeSelection) != nil || !reflect.DeepEqual(probeSelection.Selection.SelectedIDs, []string{"p19"}) || !reflect.DeepEqual(probeSelection.RunSelection, want) {
		t.Fatalf("one-server probe did not report the separate Run selection: %s %v", probe, err)
	}
	if _, err := m.Save("P", project.Revision, project.Servers); err == nil || !strings.Contains(err.Error(), "at most 16") {
		t.Fatalf("save limit changed: %v", err)
	}
}
