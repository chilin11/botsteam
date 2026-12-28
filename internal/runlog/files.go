package runlog

import (
	"fmt"
	"iter"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	shortStatus = regexp.MustCompile(`^(\?\?|!!|[ MADRCUT][ MADRCUT]) (.+)$`)
	longStatus  = regexp.MustCompile(`^(modified|deleted|new file|renamed|copied|both modified|both added|both deleted|typechange):\s+(.+)$`)
	rgLine      = regexp.MustCompile(`^([^:]+):([1-9]\d*:.*)$`)
	rgPlain     = regexp.MustCompile(`^([^:]+[./][^:]*):(.+)$`)
	diffFile    = regexp.MustCompile(`^diff --git a/(.+) b/(.+)$`)
	hunk        = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@(?: .*)?$`)
)

func groupedFiles(kind string, lines iter.Seq[string]) string {
	type group struct {
		key      string
		count    int
		examples []string
	}
	var groups []*group
	lookup := map[string]*group{}
	var total int
	var section string
	for line := range lines {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		var key, example string
		if kind == "rg" {
			m := rgLine.FindStringSubmatch(line)
			if m == nil {
				m = rgPlain.FindStringSubmatch(line)
			}
			if m == nil {
				return ""
			}
			key, example = m[1], m[2]
		} else {
			var state string
			switch {
			case strings.HasPrefix(s, "## "), strings.HasPrefix(s, "On branch "), strings.HasPrefix(s, "Your branch "), strings.HasPrefix(s, "(use "), strings.HasPrefix(s, "no changes added"), strings.HasPrefix(s, "nothing added"):
				continue
			case s == "Changes to be committed:":
				section = "staged"
				continue
			case s == "Changes not staged for commit:":
				section = "unstaged"
				continue
			case s == "Untracked files:":
				section = "untracked"
				continue
			case s == "Unmerged paths:":
				section = "unmerged"
				continue
			case shortStatus.MatchString(line) && line[:2] != "  ":
				state, example = line[:2], line[3:]
				switch state {
				case "??":
					state = "untracked"
				case "!!":
					state = "ignored"
				default:
					state = strings.ReplaceAll(state, " ", ".")
				}
			case longStatus.MatchString(s) && section != "":
				m := longStatus.FindStringSubmatch(s)
				state, example = section+" "+m[1], m[2]
			case section == "untracked" && s != line:
				state, example = section, s
			default:
				return ""
			}
			key = state + " " + path.Dir(example)
		}
		g := lookup[key]
		if g == nil {
			if len(groups) >= 4096 {
				return ""
			}
			g = &group{key: key}
			lookup[key] = g
			groups = append(groups, g)
		}
		total++
		g.count++
		if len(g.examples) < 3 {
			g.examples = append(g.examples, clip(example, 320, false))
		}
	}
	if total == 0 {
		return ""
	}
	index, samples := excerpts{remaining: 7 << 10}, excerpts{remaining: 8 << 10}
	for _, g := range groups {
		index.add(fmt.Sprintf("%s: %d", g.key, g.count))
		for _, sample := range g.examples {
			if kind == "rg" {
				sample = g.key + ":" + sample
			}
			samples.add(sample)
		}
	}
	if kind == "rg" {
		return fmt.Sprintf("rg: files=%d matches=%d\n", len(groups), total) + index.render() + samples.render()
	}
	return fmt.Sprintf("git status: files=%d\n", total) + index.render() + samples.render()
}

func diffSummary(lines iter.Seq[string]) string {
	index, samples := excerpts{remaining: 6 << 10}, excerpts{remaining: 9 << 10}
	var files, added, removed, plus, minus, oldLeft, newLeft int
	var file, location string
	var metadata bool
	finishFile := func() bool {
		if file == "" {
			return true
		}
		if oldLeft != 0 || newLeft != 0 || location == "" && !metadata {
			return false
		}
		index.add(fmt.Sprintf("%s +%d -%d", file, plus, minus))
		added += plus
		removed += minus
		files++
		return true
	}
	for line := range lines {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			m := diffFile.FindStringSubmatch(line)
			if m == nil || !finishFile() {
				return ""
			}
			file, location, metadata, plus, minus = m[2], "", false, 0, 0
			if m[1] != m[2] {
				file = m[1] + " -> " + file
			}
		case file == "":
			return ""
		case strings.HasPrefix(line, "@@ "):
			m := hunk.FindStringSubmatch(line)
			if m == nil || oldLeft != 0 || newLeft != 0 {
				return ""
			}
			oldLeft, newLeft = 1, 1
			if m[1] != "" {
				oldLeft, _ = strconv.Atoi(m[1])
			}
			if m[2] != "" {
				newLeft, _ = strconv.Atoi(m[2])
			}
			location = line
			if plus+minus < 8 {
				samples.add(clip(file, 240, false) + " " + line)
			}
		case location != "":
			if line == `\ No newline at end of file` {
				continue
			}
			if line == "" {
				return ""
			}
			switch line[0] {
			case ' ':
				oldLeft--
				newLeft--
				continue
			case '+':
				newLeft--
				plus++
			case '-':
				oldLeft--
				minus++
			default:
				return ""
			}
			if plus+minus <= 8 || failure.MatchString(line) {
				samples.add(line)
			}
		case strings.HasPrefix(line, "index "), strings.HasPrefix(line, "--- "), strings.HasPrefix(line, "+++ "), strings.HasPrefix(line, "similarity index "), strings.HasPrefix(line, "old mode "), strings.HasPrefix(line, "rename from "):
		case strings.HasPrefix(line, "new file mode "), strings.HasPrefix(line, "deleted file mode "), strings.HasPrefix(line, "new mode "), strings.HasPrefix(line, "rename to "), strings.HasPrefix(line, "Binary files "):
			metadata = true
			samples.add(line)
		default:
			return ""
		}
	}
	if !finishFile() || files == 0 {
		return ""
	}
	return fmt.Sprintf("git diff: files=%d +%d -%d\n", files, added, removed) + index.render() + samples.render()
}
