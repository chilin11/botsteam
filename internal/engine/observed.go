package engine

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"botsteam/internal/store"
)

const maxObservedFiles = 64
const shellObservedNote = "Shell commands ran; any file effects from shell are not tracked."
const shellAttemptedNote = "Shell commands were attempted but reported errors or were blocked; any file effects from shell are not tracked."

// shellUntrackedMarker is shared by both shell notes; consumers detect shell activity with it.
const shellUntrackedMarker = "any file effects from shell are not tracked"

// observedChanges records project paths written by successful write/edit tool calls.
// It is engine-observed evidence, unlike the model's own final report. Shell commands
// can also modify files; those effects are not tracked and are reported separately.
type observedChanges struct {
	root         string
	pending      map[string]string // toolCallId -> path while a write/edit is in flight
	seen         map[string]bool
	files        []string
	shell        bool // a shell command succeeded
	shellTried   bool // a shell command ended with an error; it may still have changed files
	shellStarted bool // a request is not evidence of a successful process exit
}

func newObservedChanges(root string) *observedChanges {
	return &observedChanges{root: root, pending: map[string]string{}, seen: map[string]bool{}}
}

func (o *observedChanges) record(kind string, raw []byte) {
	if o == nil {
		return
	}
	var event struct {
		ToolName           string   `json:"toolName"`
		ToolCallID         string   `json:"toolCallId"`
		IsError            bool     `json:"isError"`
		OutcomeUnconfirmed bool     `json:"outcomeUnconfirmed"`
		ChangedPaths       []string `json:"changedPaths"`
		Args               struct {
			Path string `json:"path"`
		} `json:"args"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return
	}
	switch kind {
	case "tool_execution_start":
		if event.ToolName == "bash" || event.ToolName == "powershell" {
			o.shellStarted = true
		}
		if (event.ToolName == "write" || event.ToolName == "edit") && event.ToolCallID != "" && strings.TrimSpace(event.Args.Path) != "" {
			o.pending[event.ToolCallID] = event.Args.Path
		}
	case "tool_execution_end":
		path, ok := o.pending[event.ToolCallID]
		delete(o.pending, event.ToolCallID)
		if event.OutcomeUnconfirmed {
			return // no evidence of an edit or successful shell execution
		}
		if event.ToolName == "bash" || event.ToolName == "powershell" {
			if event.IsError {
				o.shellTried = true
			} else {
				o.shell = true
			}
		}
		if event.IsError || (event.ToolName != "write" && event.ToolName != "edit") {
			return
		}
		if len(event.ChangedPaths) > 0 {
			for _, path := range event.ChangedPaths {
				o.add(path)
			}
		} else if ok {
			o.add(path)
		}
	}
}

func (o *observedChanges) add(path string) {
	clean := filepath.Clean(path)
	if filepath.IsAbs(clean) && o.root != "" {
		if rel, err := filepath.Rel(o.root, clean); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			clean = rel
		}
	}
	clean = store.BoundText(filepath.ToSlash(clean), 512)
	if o.seen[clean] || len(o.files) >= maxObservedFiles {
		return
	}
	o.seen[clean] = true
	o.files = append(o.files, clean)
}

// evidence describes only what the engine observed; it never claims tests passed.
func (o *observedChanges) evidence() string {
	if o == nil {
		return ""
	}
	parts := []string{}
	if len(o.files) > 0 {
		parts = append(parts, "Engine observed successful write/edit of the listed changed_files.")
	} else {
		parts = append(parts, "Engine observed no successful write/edit tool calls.")
	}
	if o.shellStarted || o.shell || o.shellTried {
		parts = append(parts, "Command receipts: task_result.command_evidence (exit codes are not suite verdicts; recheck workspace).")
	}
	if o.shell {
		parts = append(parts, shellObservedNote)
	} else if o.shellTried {
		parts = append(parts, shellAttemptedNote)
	} else if o.shellStarted {
		parts = append(parts, "Shell outcome unconfirmed; "+shellUntrackedMarker+".")
	}
	if !o.shellStarted && !o.shell && !o.shellTried {
		parts = append(parts, "Test results are model-reported only.")
	}
	return strings.Join(parts, " ")
}
