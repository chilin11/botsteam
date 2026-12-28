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
	root                    string
	incomplete, unsupported bool
	untrackedTool           bool
	versions                map[string]store.FileObservation
	reads                   *deliveryReads
	dispatch                *dispatchReads
	pending                 map[string]string // toolCallId -> path while a write/edit is in flight
	seen                    map[string]bool
	files                   []string
	shell                   bool // a shell command succeeded
	shellTried              bool // a shell command ended with an error; it may still have changed files
	shellStarted            bool // a request is not evidence of a successful process exit
	shellUnconfirmed        bool
}

func newObservedChanges(root string) *observedChanges {
	return &observedChanges{root: root, versions: map[string]store.FileObservation{}, pending: map[string]string{}, seen: map[string]bool{}}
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
		ExitCode           *int     `json:"exitCode"`
		ChangedPaths       []string `json:"changedPaths"`
		PathsIncomplete    bool     `json:"pathsIncomplete"`
		FileOutput         *bool    `json:"fileOutput"`
		Args               struct {
			Path   string `json:"path"`
			Action string `json:"action"`
		} `json:"args"`
	}
	if json.Unmarshal(raw, &event) != nil || event.ToolName == "" {
		o.incomplete = true
		return
	}
	if event.PathsIncomplete || strings.Contains(event.ToolCallID, "[bounded]") {
		o.incomplete = true
	}
	if o.reads != nil && (event.ToolName == "read" || event.ToolName == "read_batch") && !strings.Contains(event.ToolCallID, "[bounded]") {
		o.reads.record(kind, event.ToolName, event.ToolCallID, event.IsError || event.OutcomeUnconfirmed, raw)
	}
	untracked := store.UntrackedToolEffect(event.ToolName, event.Args.Action, event.FileOutput)
	if o.dispatch != nil {
		o.dispatch.record(kind, event.ToolName, event.ToolCallID, event.IsError || event.OutcomeUnconfirmed, untracked || event.PathsIncomplete, raw)
	}
	if event.ToolName != "bash" && event.ToolName != "powershell" && untracked {
		o.untrackedTool = true
	}
	switch kind {
	case "tool_execution_start":
		if event.ToolName == "bash" || event.ToolName == "powershell" {
			o.shellStarted = true
		}
		if event.ToolName == "write" || event.ToolName == "edit" || event.ToolName == "apply_patch" {
			if _, duplicate := o.pending[event.ToolCallID]; event.ToolCallID == "" || duplicate {
				o.incomplete = true
			} else {
				o.pending[event.ToolCallID] = event.Args.Path
			}
		}
	case "tool_execution_end":
		path, ok := o.pending[event.ToolCallID]
		delete(o.pending, event.ToolCallID)
		if event.OutcomeUnconfirmed {
			if event.ToolName == "write" || event.ToolName == "edit" || event.ToolName == "apply_patch" {
				o.incomplete = true
			}
			if event.ToolName == "bash" || event.ToolName == "powershell" {
				o.shellStarted = true
				o.shellUnconfirmed = true
			}
			return // no evidence of an edit or successful shell execution
		}
		if event.ToolName == "bash" || event.ToolName == "powershell" {
			if event.IsError || event.ExitCode != nil && *event.ExitCode != 0 {
				o.shellTried = true
			} else {
				o.shell = true
				o.shellUnconfirmed = o.shellUnconfirmed || event.ExitCode == nil
			}
		}
		if event.ToolName == "apply_patch" {
			if event.IsError {
				o.incomplete = true
			}
			for _, p := range event.ChangedPaths {
				o.add(p)
			}
			if !event.IsError && len(event.ChangedPaths) == 0 {
				o.incomplete = true
			}
			return
		}
		if event.IsError || (event.ToolName != "write" && event.ToolName != "edit") {
			return
		}
		if len(event.ChangedPaths) > 0 {
			for _, path := range event.ChangedPaths {
				o.add(path)
			}
		} else if ok && strings.TrimSpace(path) != "" {
			o.add(path)
		} else if event.Args.Path != "" {
			o.add(event.Args.Path)
		} else {
			o.incomplete = true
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
	clean = filepath.ToSlash(clean)
	if o.reads != nil {
		delete(o.reads.windows, clean)
	}
	if len(clean) > 512 || strings.Contains(clean, "[bounded]") || strings.Contains(clean, "[redacted]") || !filepath.IsLocal(clean) || clean == "." {
		o.incomplete = true
		return
	}
	if !o.seen[clean] {
		if len(o.files) >= maxObservedFiles {
			o.incomplete = true
			return
		}
		o.seen[clean] = true
		o.files = append(o.files, clean)
	}
	if o.unsupported {
		return
	}
	observation, ok := observeDeliveryFile(o.root, clean)
	if !ok || !observation.Exists {
		o.incomplete = true
	}
	if ok {
		o.versions[clean] = observation
	} else {
		delete(o.versions, clean)
	}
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
		if o.shell && o.shellTried {
			parts = append(parts, "Some commands failed or were blocked; check which were resolved.")
		}
		if o.shellUnconfirmed {
			parts = append(parts, "Some command events lacked confirmed exits; check final receipts.")
		}
		parts = append(parts, "Command receipts: task_result.command_evidence (exit codes are not suite verdicts; recheck workspace).")
	}
	if o.shell {
		parts = append(parts, shellObservedNote)
	} else if o.shellTried {
		parts = append(parts, shellAttemptedNote)
	} else if o.shellStarted {
		parts = append(parts, "Shell outcome unconfirmed; "+shellUntrackedMarker+".")
	}
	if o.incomplete || o.unsupported || o.untrackedTool || len(o.pending) > 0 {
		parts = append(parts, incompleteObservationNote)
	}
	if !o.shellStarted && !o.shell && !o.shellTried {
		parts = append(parts, "Test results are model-reported only.")
	}
	return strings.Join(parts, " ")
}
