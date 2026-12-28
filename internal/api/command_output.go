package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
)

func isTerminalTaskStatus(st core.TaskStatus) bool {
	return st == core.TaskCompleted || st == core.TaskFailed || st == core.TaskCancelled || st == core.TaskInterrupted
}

func (s *Server) registerCommandOutputRoutes() {
	s.mux.HandleFunc("GET /api/tasks/{id}/command-output", s.handleCommandOutput)
	s.mux.HandleFunc("GET /api/events/window", s.handleEventsWindow)
}

func (s *Server) handleCommandOutput(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	toolCallID := strings.TrimSpace(r.URL.Query().Get("tool_call_id"))
	if taskID == "" || toolCallID == "" {
		writeError(w, http.StatusBadRequest, "task id and tool_call_id required")
		return
	}
	t, err := s.store.GetTask(r.Context(), taskID)
	if err != nil || t == nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	hub := s.engine.CommandOutput()
	if hub == nil {
		writeError(w, http.StatusNotFound, "command output unavailable")
		return
	}
	if err := s.engine.RestoreCommandOutput(r.Context(), taskID, toolCallID); err != nil {
		writeError(w, http.StatusServiceUnavailable, "command output unavailable")
		return
	}
	wantsStream := r.URL.Query().Get("stream") == "1" || strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	if !wantsStream {
		snap, ok := hub.Snapshot(taskID, toolCallID)
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{
				"task_id": taskID, "tool_call_id": toolCallID, "output": "", "done": true, "available": false,
			})
			return
		}
		writeJSON(w, http.StatusOK, snap)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	// If the task is already terminal and no buffer exists for this tool call,
	// emit a completed empty snapshot + done immediately rather than waiting forever.
	if _, exists := hub.Snapshot(taskID, toolCallID); !exists && isTerminalTaskStatus(t.Status) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Accel-Buffering", "no")
		raw, _ := json.Marshal(map[string]any{
			"task_id": taskID, "tool_call_id": toolCallID, "output": "", "done": true, "available": false,
		})
		_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\nevent: done\ndata: {}\n\n", raw)
		flusher.Flush()
		return
	}
	snap, ch, unsub := hub.Subscribe(taskID, toolCallID)
	defer unsub()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	raw, _ := json.Marshal(snap)
	_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", raw)
	flusher.Flush()
	if ch == nil {
		_, _ = fmt.Fprint(w, "event: done\ndata: {}\n\n")
		flusher.Flush()
		return
	}
	hb := time.NewTicker(15 * time.Second)
	defer hb.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case upd, open := <-ch:
			if !open {
				_, _ = fmt.Fprint(w, "event: done\ndata: {}\n\n")
				flusher.Flush()
				return
			}
			var err error
			if upd.Reset {
				// The tool trimmed its output head: replace the client's text.
				d, _ := json.Marshal(map[string]any{"task_id": taskID, "tool_call_id": toolCallID, "output": upd.Output})
				_, err = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", d)
			} else {
				d, _ := json.Marshal(map[string]string{"delta": upd.Delta})
				_, err = fmt.Fprintf(w, "event: delta\ndata: %s\n\n", d)
			}
			if err != nil {
				return
			}
			flusher.Flush()
		case <-hb.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleEventsWindow(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		writeError(w, http.StatusBadRequest, "project_id required")
		return
	}
	if p, err := s.store.GetProject(r.Context(), projectID); err != nil || p == nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	aroundID, err := strconv.ParseInt(r.URL.Query().Get("around_id"), 10, 64)
	if err != nil || aroundID <= 0 {
		writeError(w, http.StatusBadRequest, "around_id required")
		return
	}
	radius, _ := strconv.Atoi(r.URL.Query().Get("radius"))
	convID := strings.TrimSpace(r.URL.Query().Get("conversation_id"))
	win, err := s.store.ListConversationEventsWindow(r.Context(), projectID, convID, aroundID, radius, projectReplayEvent)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, win)
}

func projectReplayEvent(ev core.Event) core.Event {
	if ev.Type == "tool_execution_start" || ev.Type == "tool_execution_end" || ev.Type == "tool_execution_update" || strings.HasPrefix(ev.Type, "permission_") {
		ev.Payload = permissions.RedactAuditText(ev.Payload)
	}
	return engine.ProjectCompactionEvent(ev)
}
