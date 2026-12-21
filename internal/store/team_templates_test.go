package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func templateFixture(names ...string) *TeamTemplate {
	t := &TeamTemplate{Format: "botsteam.team", Version: 1}
	for _, name := range names {
		t.Roles = append(t.Roles, TeamTemplateRole{Name: name, Role: "backend", TaskLevel: "mid", Avatar: "🤖", Instructions: "Read before editing.\nKeep tests.", ToolCapabilities: []string{"files", "review"}})
	}
	return t
}
func TestTeamTemplateStrictDecode(t *testing.T) {
	good, _ := json.Marshal(templateFixture("Template A"))
	if _, err := DecodeTeamTemplate(good); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"provider_id", "model_id", "key", "history", "memory", "skills", "permissions", "id", "Name"} {
		raw := strings.Replace(string(good), `"name":`, `"`+field+`":"forbidden","name":`, 1)
		if _, err := DecodeTeamTemplate([]byte(raw)); err == nil {
			t.Fatalf("accepted extra field %s", field)
		}
	}
	bad := []string{"null", "[]", string(good) + "{}", strings.Repeat(" ", TeamTemplateMaxBytes+1), strings.Replace(string(good), `"version":1`, `"version":2`, 1), strings.Replace(string(good), `"version":1`, `"version":"1"`, 1), strings.Replace(string(good), `"version":1`, `"version":1,"version":1`, 1), strings.Replace(string(good), `"name":"Template A"`, `"name":null`, 1), strings.Replace(string(good), `"role":"backend"`, `"role":"leader"`, 1), strings.Replace(string(good), `"tool_capabilities":["files","review"]`, `"tool_capabilities":null`, 1), strings.Replace(string(good), `"tool_capabilities":["files","review"]`, `"tool_capabilities":["shell","shell"]`, 1), strings.Replace(string(good), `"tool_capabilities":["files","review"]`, `"tool_capabilities":["permissions"]`, 1)}
	for _, raw := range bad {
		if _, err := DecodeTeamTemplate([]byte(raw)); err == nil {
			t.Fatalf("accepted invalid JSON %.120s", raw)
		}
	}
	for _, mutate := range []func(*TeamTemplate){
		func(v *TeamTemplate) { v.Roles = nil },
		func(v *TeamTemplate) { v.Roles = append(v.Roles, v.Roles[0]) },
		func(v *TeamTemplate) { v.Roles[0].Name = " leading" },
		func(v *TeamTemplate) { v.Roles[0].Name = "line\nname" },
		func(v *TeamTemplate) { v.Roles[0].Name = strings.Repeat("中", 43) },
		func(v *TeamTemplate) { v.Roles[0].Instructions = strings.Repeat("x", 32769) },
		func(v *TeamTemplate) { v.Roles[0].Avatar = strings.Repeat("x", 257) },
		func(v *TeamTemplate) { v.Roles[0].TaskLevel = "root" },
		func(v *TeamTemplate) { v.Roles[0].Role = "Leader" },
	} {
		value := templateFixture("New")
		mutate(value)
		raw, _ := json.Marshal(value)
		if _, err := DecodeTeamTemplate(raw); err == nil {
			t.Fatalf("accepted invalid template %.120s", raw)
		}
	}
	boundary := templateFixture(strings.Repeat("n", 128))
	boundary.Roles[0].Instructions = strings.Repeat("i", 32768)
	boundary.Roles[0].ToolCapabilities = []string{}
	raw, _ := json.Marshal(boundary)
	if _, err := DecodeTeamTemplate(raw); err != nil {
		t.Fatal(err)
	}
	many := templateFixture()
	for i := 0; i < 33; i++ {
		many.Roles = append(many.Roles, templateFixture(string(rune('A' + i))).Roles[0])
	}
	if err := ValidateTeamTemplate(many); err == nil {
		t.Fatal("accepted 33 roles")
	}
	many.Roles = many.Roles[:32]
	if err := ValidateTeamTemplate(many); err != nil {
		t.Fatal(err)
	}
}
func TestTeamTemplateAtomicImport(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "templates.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	before, err := s.ListEmployees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	leader, err := s.GetEmployee(ctx, "bot_leader")
	if err != nil || leader == nil {
		t.Fatalf("leader: %v", err)
	}
	leader.ProviderID = "local-provider"
	leader.ModelID = "local-model"
	leader.ThinkingLevel = "high"
	leader.AutoCompact = false
	leader.CompactThreshold = 81
	leader.DispatchFocus = "Only coordinate database migrations."
	if err := s.UpsertEmployee(ctx, leader); err != nil {
		t.Fatal(err)
	}
	template := templateFixture("Template One", "Template Two")
	template.Roles[1].ToolCapabilities = []string{}
	defaults, err := s.PreviewTeamTemplate(ctx, template, nil)
	if err != nil || defaults.ModelID != "local-model" {
		t.Fatalf("preview: %+v %v", defaults, err)
	}
	after, _ := s.ListEmployees(ctx)
	if len(after) != len(before) {
		t.Fatal("preview wrote rows")
	}
	// Read Leader defaults at commit, not from the earlier preview.
	leader.ModelID = "latest-model"
	if err := s.UpsertEmployee(ctx, leader); err != nil {
		t.Fatal(err)
	}
	created, err := s.ImportTeamTemplate(ctx, template, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 2 {
		t.Fatal("missing creations")
	}
	for _, e := range created {
		saved, err := s.GetEmployee(ctx, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if saved.DispatchFocus != "" {
			t.Fatalf("import inherited another member's dispatch focus: %q", saved.DispatchFocus)
		}
		if saved.Role == "leader" || saved.ID == "bot_leader" || saved.ProviderID != leader.ProviderID || saved.ModelID != leader.ModelID || saved.ThinkingLevel != leader.ThinkingLevel || saved.AutoCompact != leader.AutoCompact || saved.CompactThreshold != leader.CompactThreshold {
			t.Fatalf("wrong defaults: %+v", saved)
		}
	}
	if created[1].ToolCapabilities == nil || len(created[1].ToolCapabilities) != 0 {
		t.Fatal("empty capabilities lost")
	}
	created[0].DispatchFocus = "Keep this edited routing rule."
	if err := s.UpsertEmployee(ctx, &created[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportTeamTemplate(ctx, templateFixture("Fresh Name", "template one"), nil); !errors.Is(err, ErrTeamTemplateConflict) {
		t.Fatalf("conflict: %v", err)
	}
	if saved, err := s.GetEmployee(ctx, created[0].ID); err != nil || saved == nil || saved.DispatchFocus != created[0].DispatchFocus {
		t.Fatalf("conflicting import changed existing dispatch focus: %+v, %v", saved, err)
	}
	after, _ = s.ListEmployees(ctx)
	if len(after) != len(before)+2 {
		t.Fatal("conflict partially imported")
	}
	// Force the second INSERT to fail, proving rollback after a successful first INSERT.
	if _, err := s.db.Exec(`CREATE TRIGGER reject_template BEFORE INSERT ON employees WHEN NEW.name = 'Forced Failure' BEGIN SELECT RAISE(ABORT, 'forced'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportTeamTemplate(ctx, templateFixture("Rollback First", "Forced Failure"), nil); err == nil {
		t.Fatal("expected insertion error")
	}
	after, _ = s.ListEmployees(ctx)
	if len(after) != len(before)+2 {
		t.Fatal("failed transaction left partial Bots")
	}
	current, _ := s.GetEmployee(ctx, "bot_leader")
	if current.ModelID != leader.ModelID || current.Name != leader.Name || current.DispatchFocus != leader.DispatchFocus {
		t.Fatal("Leader modified")
	}
}
func TestTeamTemplateConcurrentConflict(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "concurrent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.ImportTeamTemplate(context.Background(), templateFixture("Concurrent A", "Concurrent B"), nil)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		if err == nil {
			successes++
		} else if errors.Is(err, ErrTeamTemplateConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d", successes, conflicts)
	}
}

func TestExplorerTemplate(t *testing.T) {
	tmpl, err := DecodeTeamTemplate([]byte(ExplorerTemplate))
	if err != nil {
		t.Fatal(err)
	}
	r := tmpl.Roles[0]
	if len(tmpl.Roles) != 1 || r.Role != "explorer" || strings.Join(r.ToolCapabilities, ",") != "files" || !strings.Contains(r.Instructions, "read_only=true") {
		t.Fatal(r)
	}
}
