package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"botsteam/internal/permissions"
)

// A run's working checklist (PI-Desktop style TodoWrite): every call replaces
// the whole list, is stored as a durable task event and replayed to the UI
// over SSE, so a reload restores it without another table.
const (
	todoEventType  = "todo_update"
	maxTodos       = 50
	maxTodoContent = 500
)

type todoItem struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority,omitempty"`
}

var todoStatuses = map[string]bool{"pending": true, "in_progress": true, "completed": true, "cancelled": true}
var todoPriorities = map[string]bool{"": true, "high": true, "medium": true, "low": true}

func normalizeTodos(raw json.RawMessage) ([]todoItem, []string, error) {
	var args struct {
		Todos []todoItem `json:"todos"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, nil, errors.New("todo_write needs {todos:[{content,status,priority?}]}")
	}
	if args.Todos == nil {
		return nil, nil, errors.New("todos is required; send [] to clear the checklist")
	}
	if len(args.Todos) > maxTodos {
		return nil, nil, fmt.Errorf("at most %d todos", maxTodos)
	}
	var warnings []string
	inProgress := 0
	for i := range args.Todos {
		t := &args.Todos[i]
		t.Content = strings.Join(strings.Fields(t.Content), " ")
		if t.Content == "" {
			return nil, nil, fmt.Errorf("todo %d has empty content", i+1)
		}
		if utf8.RuneCountInString(t.Content) > maxTodoContent {
			t.Content = string([]rune(t.Content)[:maxTodoContent-1]) + "…"
			warnings = append(warnings, fmt.Sprintf("todo %d content truncated to %d characters", i+1, maxTodoContent))
		}
		if !todoStatuses[t.Status] {
			return nil, nil, fmt.Errorf("todo %d status must be pending, in_progress, completed or cancelled", i+1)
		}
		if !todoPriorities[t.Priority] {
			return nil, nil, fmt.Errorf("todo %d priority must be high, medium or low", i+1)
		}
		if t.Status == "in_progress" {
			inProgress++
		}
	}
	if inProgress > 1 {
		warnings = append(warnings, "keep only one item in_progress at a time")
	}
	return args.Todos, warnings, nil
}

func (s *Server) serveTodoWrite(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	todos, warnings, err := normalizeTodos(raw)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	payload, _ := json.Marshal(map[string]any{"todos": todos})
	ev, err := s.store.RecordEvent(ctx, run.TaskID, run.RunID, todoEventType, string(payload))
	if err != nil {
		writeError(w, 500, "checklist update failed")
		return
	}
	completed, cancelled, current := 0, 0, ""
	for _, t := range todos {
		switch t.Status {
		case "completed":
			completed++
		case "cancelled":
			cancelled++
		case "in_progress":
			if current == "" {
				current = t.Content
			}
		}
	}
	text := fmt.Sprintf("Checklist updated: %d/%d completed", completed, len(todos)-cancelled)
	if current != "" {
		text += "; current: " + current
	}
	if len(todos) == 0 {
		text = "Checklist cleared"
	} else if completed > 0 && completed+cancelled == len(todos) {
		warnings = append(warnings, s.engine.ChecklistWarnings(ctx, run.TaskID)...)
	}
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, 200, map[string]any{"revision": ev.ID, "text": text, "warnings": warnings,
		"summary": map[string]int{"total": len(todos), "completed": completed, "cancelled": cancelled}})
}
