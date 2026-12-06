package acp

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"botsteam/internal/core"
)

// PlanEventType is the private Pi-stream event the engine turns into the same
// durable todo_update a Pi Bot's todo_write records, so an Antigravity member
// shows the same working checklist in the desktop and Android traces.
const PlanEventType = core.ACPPlanEvent

const (
	maxPlanEntries = core.ACPPlanMaxEntries
	maxPlanContent = core.ACPPlanMaxContent
)

type planEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority,omitempty"`
}

// plan maps an ACP "plan" session update (each one replaces the whole list)
// onto todo_write's bounded shape. Unknown statuses or priorities are dropped
// to the nearest valid value rather than forwarded.
func (b *bridge) plan(params json.RawMessage) {
	var p struct {
		Update struct {
			Entries []planEntry `json:"entries"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil || p.Update.Entries == nil {
		return
	}
	todos := make([]planEntry, 0, min(len(p.Update.Entries), maxPlanEntries))
	for _, e := range p.Update.Entries {
		if len(todos) == maxPlanEntries {
			break
		}
		content := strings.Join(strings.Fields(e.Content), " ")
		if content == "" {
			continue
		}
		if utf8.RuneCountInString(content) > maxPlanContent {
			content = string([]rune(content)[:maxPlanContent-1]) + "…"
		}
		status := e.Status
		if status != "in_progress" && status != "completed" {
			status = "pending"
		}
		priority := e.Priority
		if priority != "high" && priority != "medium" && priority != "low" {
			priority = ""
		}
		todos = append(todos, planEntry{Content: content, Status: status, Priority: priority})
	}
	b.emit(map[string]any{"type": PlanEventType, "todos": todos})
}
