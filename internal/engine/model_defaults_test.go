package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestEmployeeDefaultSelectionDoesNotRewriteProfiles(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "defaults.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers":{"enabled":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","models":[{"id":"chosen"}]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	e := &Engine{store: s, opts: Options{AgentDir: dir}}
	p, _ := s.GetProject(ctx, "proj_botsteam")
	leader, _ := s.GetEmployee(ctx, p.LeaderEmployeeID)
	if leader.ProviderID != "" || leader.ModelID != "" {
		t.Fatal("hardcoded seed", leader)
	}
	leader.ThinkingLevel = "" // exercise undeclared preference, not the explicit seed level
	if _, err := e.ResolveEmployeeModel(ctx, p, leader); !errors.Is(err, ErrModelNotConfigured) {
		t.Fatal("unconfigured coordinator inherited a catalog default", err)
	}
	leader.ProviderID = "explicit"
	leader.ModelID = "leader-model"
	leader.ThinkingLevel = "high"
	if err = s.UpsertEmployee(ctx, leader); err != nil {
		t.Fatal(err)
	}
	child := &core.Employee{ID: "child", ProviderID: "default", ModelID: "claude-sonnet-4", ThinkingLevel: "off", Instructions: "keep", AutoCompact: true, CompactThreshold: 81}
	for _, project := range []*core.Project{p, {ID: core.DirectorylessProjectID(child.ID), Mode: core.ModeDirect, DefaultEmployeeID: child.ID}} {
		if _, err := e.ResolveEmployeeModel(ctx, project, child); !errors.Is(err, ErrModelNotConfigured) {
			t.Fatal("placeholder inherited a model", err)
		}
	}
	child.ProviderID, child.ModelID, child.ThinkingLevel = "enabled", "chosen", ""
	resolved, err := e.ResolveEmployeeModel(ctx, p, child)
	if err != nil || resolved.ModelID != child.ModelID || resolved.ThinkingLevel != "medium" || child.ThinkingLevel != "" {
		t.Fatal("explicit selection should resolve thinking on a copy", resolved, err)
	}
	saved, _ := s.GetEmployee(ctx, leader.ID)
	if saved.ProviderID != "explicit" {
		t.Fatal("profile mutated", saved)
	}
	e.opts.AgentDir = t.TempDir()
	if _, err = e.ResolveEmployeeModel(ctx, nil, &core.Employee{}); !errors.Is(err, ErrModelNotConfigured) {
		t.Fatal("missing config silently substituted or not reported as unconfigured", err)
	}
}
func TestReadyDeliveriesRespectSerializedBounds(t *testing.T) {
	rows := []core.Task{{ID: "running", Status: core.TaskRunning}}
	for i := 0; i < 20; i++ {
		rows = append(rows, core.Task{ID: fmt.Sprintf("child-%d", i), Status: core.TaskCompleted, ResultSummary: strings.Repeat("<>&\"中", 1800), Handoff: &core.HandoffContract{Revision: 3, ChangedFiles: []string{"real/path.go"}, TestEvidence: strings.Repeat("<>&", 240), UnresolvedIssues: "model reported"}})
	}
	deliveries, omitted := readyDeliveries(rows)
	if len(deliveries) == 0 || len(deliveries) > 8 || len(deliveries)+len(omitted) != 20 {
		t.Fatal(len(deliveries), len(omitted))
	}
	raw, _ := json.Marshal(deliveries)
	if len(raw) > 12*1024 {
		t.Fatal("total serialized bound", len(raw))
	}
	for _, d := range deliveries {
		raw, _ := json.Marshal(d)
		if len(raw) > 2048 || !d.Truncated || d.HandoffRevision != 3 || !strings.Contains(d.Source, "not independently verified") {
			t.Fatal(len(raw), d)
		}
	}
}
