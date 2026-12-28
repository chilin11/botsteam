package engine

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/readbatch"
	"botsteam/internal/store"
)

// These are navigation hints, never file observations or proof of current contents.
type deliveryReads struct {
	pending map[string]readbatch.FileSpec
	windows map[string][]readbatch.Range
}

func (r *deliveryReads) add(path string, span readbatch.Range) {
	if span[0] < 1 || span[1] < span[0] || span[1] > readbatch.MaxFileBytes+1 || len(path) > 192 ||
		strings.HasPrefix(path, ".") || strings.Contains(path, "/.") || !(ToolItem{Path: path, Status: "ok"}).Safe() {
		return
	}
	if r.windows == nil {
		r.windows = make(map[string][]readbatch.Range)
	}
	prior := r.windows[path]
	if len(prior) == 0 && len(r.windows) >= 64 {
		return
	}
	if len(prior) == 8 {
		prior = prior[1:]
	}
	r.windows[path] = append(prior, span)
}

func (r *deliveryReads) record(kind, name, id string, failed bool, raw []byte) {
	if id == "" || strings.Contains(id, "/") {
		return
	}
	if name == "read" {
		if kind == "tool_execution_start" {
			if r.pending == nil {
				r.pending = make(map[string]readbatch.FileSpec)
			}
			if _, exists := r.pending[id]; exists {
				r.pending[id] = readbatch.FileSpec{}
				return
			}
			var ev struct {
				Args struct{ Path, Offset, Limit string }
			}
			if len(r.pending) >= 64 || json.Unmarshal(raw, &ev) != nil {
				return
			}
			start, count := 1, 2000
			if ev.Args.Offset != "" {
				start, _ = strconv.Atoi(ev.Args.Offset)
			}
			if ev.Args.Limit != "" {
				count, _ = strconv.Atoi(ev.Args.Limit)
			}
			if start > 0 && start <= readbatch.MaxFileBytes && count > 0 && count <= 2000 {
				r.pending[id] = readbatch.FileSpec{Path: ev.Args.Path, Ranges: []readbatch.Range{{start, start + count - 1}}}
			}
		} else if kind == "tool_execution_end" {
			file := r.pending[id]
			delete(r.pending, id)
			if !failed && len(file.Ranges) == 1 {
				r.add(file.Path, file.Ranges[0])
			}
		}
		return
	}
	if kind != "tool_execution_end" || failed {
		return
	}
	var ev struct{ ToolItems []ToolItem }
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	for _, item := range ev.ToolItems {
		if item.Status != "ok" || !item.Safe() {
			continue
		}
		for _, pair := range strings.Split(item.Lines, ", ") {
			a, b, ranged := strings.Cut(pair, "-")
			start, _ := strconv.Atoi(a)
			end := start
			if ranged {
				end, _ = strconv.Atoi(b)
			}
			r.add(item.Path, readbatch.Range{start, end})
		}
	}
}

var deliveryCitation = regexp.MustCompile(`(?:^|[\s\x60"'([{，。；：（、])([\pL\pN_@+-][\pL\pN_@+./-]*\.[a-zA-Z0-9]{1,12})(?:(?::|#L)([0-9]+)(?:-L?([0-9]+))?)?`)

func (r *deliveryReads) cited(reply string) []readbatch.FileSpec {
	if len(r.windows) == 0 || reply == "" || len(reply) > 128<<10 {
		return nil
	}
	var order []string
	lines := make(map[string][]readbatch.Range)
	for _, match := range deliveryCitation.FindAllStringSubmatchIndex(reply, 256) {
		path := reply[match[2]:match[3]]
		if len(r.windows[path]) == 0 {
			continue
		}
		if end := match[1]; end < len(reply) {
			next, _ := utf8.DecodeRuneInString(reply[end:])
			if !unicode.IsSpace(next) && !strings.ContainsRune("`\"')]}:;,.，。；：）、", next) {
				continue
			}
		}
		if _, ok := lines[path]; !ok {
			order = append(order, path)
			lines[path] = nil
		}
		if match[4] >= 0 {
			start, _ := strconv.Atoi(reply[match[4]:match[5]])
			end := start
			if match[6] >= 0 {
				end, _ = strconv.Atoi(reply[match[6]:match[7]])
			}
			lines[path] = append(lines[path], readbatch.Range{start, end})
		}
	}
	var files []readbatch.FileSpec
	for _, path := range order {
		var spans []readbatch.Range
		for _, cite := range lines[path] {
			if cite[1] < cite[0] || cite[1]-cite[0] >= 120 {
				continue
			}
			for _, w := range r.windows[path] {
				if w[0] <= cite[0] && cite[1] <= w[1] {
					spans = append(spans, readbatch.Range{max(w[0], cite[0]-12), min(w[1], cite[1]+12)})
					break
				}
			}
			if len(spans) == readbatch.MaxRanges {
				break
			}
		}
		if len(lines[path]) == 0 {
			for _, w := range r.windows[path] {
				if w[1]-w[0] < 120 {
					spans = []readbatch.Range{w}
				}
			}
		}
		if len(spans) == 0 {
			continue
		}
		merged, err := readbatch.Normalize(spans)
		if err != nil {
			continue
		}
		files = append(files, readbatch.FileSpec{Path: path, Ranges: merged[:min(2, len(merged))]})
		if len(files) == 4 {
			break
		}
	}
	return files
}

type deliveryHintBudget struct {
	paths        map[string]bool
	lines, bytes int
}

func visibleCitedReads(root, text string, v *store.DeliveryVersion) []readbatch.FileSpec {
	if v == nil || v.Source != "post_tool_observation" || !filepath.IsAbs(root) || v.Workspace != shortHash(filepath.Clean(root)) || len(v.CitedReads) > 4 {
		return nil
	}
	var reads deliveryReads
	for _, file := range v.CitedReads {
		if len(file.Ranges) > 2 {
			continue
		}
		for _, span := range file.Ranges {
			reads.add(file.Path, span)
		}
	}
	return reads.cited(text)
}

func (b *deliveryHintBudget) take(root string, reply store.TaskFinalReply) *readbatch.Request {
	if len(b.paths) >= 4 {
		return nil
	}
	return b.pack(visibleCitedReads(root, reply.Text, reply.ReadSource))
}

func (b *deliveryHintBudget) pack(files []readbatch.FileSpec) *readbatch.Request {
	var req readbatch.Request
	for _, file := range files {
		if b.paths[file.Path] || len(b.paths) >= 4 {
			continue
		}
		n := 0
		for _, span := range file.Ranges {
			n += span[1] - span[0] + 1
		}
		data, _ := json.Marshal(file)
		if b.lines+n > 240 || b.bytes+len(data)+40 > 768 {
			continue
		}
		if b.paths == nil {
			b.paths = make(map[string]bool)
		}
		b.paths[file.Path] = true
		b.lines += n
		b.bytes += len(data) + 40
		req.Files = append(req.Files, file)
	}
	if len(req.Files) == 0 {
		return nil
	}
	return &req
}

type leaderReadHint struct {
	Read *readbatch.Request `json:"suggested_read_batch"`
	Note string             `json:"read_note"`
}

func leaderReadRoot(task *core.Task, project *core.Project, emp *core.Employee, root string) string {
	if task.ParentID != "" || task.Mode != core.ModeLeader || task.Kind == core.TaskKindReview || emp.Role != "leader" || emp.IsACPEmployee() ||
		!core.AllowsToolCapability(emp.ToolCapabilities, "files") || !core.AllowsToolCapability(emp.ToolCapabilities, "planning") ||
		remoteProject(project) || core.IsDirectorylessProject(project) || !filepath.IsAbs(root) {
		return ""
	}
	return root
}

// Filter each report against its own visible text before merging ranges. Never
// let a citation in one report expose a different member's unreported reads.
func leaderReadBatch(root string, states []childState, deliveries []childDelivery) *leaderReadHint {
	if root == "" || len(deliveries) == 0 {
		return nil
	}
	var files []readbatch.FileSpec
	index := make(map[string]int)
	for _, d := range deliveries {
		if d.Status != core.TaskCompleted || d.HandoffRevision <= 0 || d.Summary == "" {
			continue
		}
		for _, state := range states {
			v := state.readSource
			if state.TaskID != d.TaskID || v == nil || v.HandoffRevision != d.HandoffRevision || state.Applicability != "" || state.PriorDelivery != "" {
				continue
			}
			for _, file := range visibleCitedReads(root, d.Summary, v) {
				if i, ok := index[file.Path]; ok {
					merged, err := readbatch.Normalize(append(files[i].Ranges, file.Ranges...))
					if err == nil && len(merged) <= 2 {
						files[i].Ranges = merged
					}
				} else {
					index[file.Path] = len(files)
					files = append(files, file)
				}
			}
			break
		}
	}
	var budget deliveryHintBudget
	reads := budget.pack(files)
	if reads == nil {
		return nil
	}
	hint := &leaderReadHint{reads, "If verification is needed, use suggested_read_batch with read_batch instead of rediscovery. Lines may move; check current text and versions."}
	packet, _ := json.Marshal(deliveries)
	extra, _ := json.Marshal(hint)
	if len(packet)+len(extra) > 12*1024 {
		return nil
	}
	return hint
}
