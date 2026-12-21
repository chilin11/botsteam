package engine

import (
	"strings"
	"time"
)

// CommandDefaultTimeout bounds a local Bash call that names no timeout, so a
// forgotten foreground server or prompt cannot hold the turn for hours.
const CommandDefaultTimeout = 10 * time.Minute

// LocalBashDetachGuidance explains, before approval or launch, why a local
// command that tries to outlive its call cannot work: the supervisor stops the
// whole process group when the command returns, so trailing `&`, nohup and
// disown silently kill the process, and setsid escapes supervision entirely.
// It is model guidance, not a security boundary; "" means no detach pattern.
func LocalBashDetachGuidance(command string) string {
	skeleton := shellSkeleton(command)
	var why string
	switch {
	case detachWrapper(skeleton) != "":
		why = "uses " + detachWrapper(skeleton)
	case endsInBackground(skeleton):
		why = "ends with a background job (&)"
	default:
		return ""
	}
	return "Not run: this command " + why + ". Local Bash cannot leave processes running; when the command returns, its whole process group is stopped, so &, nohup and disown do not keep a server alive, and setsid (escaping supervision) is refused. " +
		"Instead: for a one-off check, start, use and stop it in ONE command (e.g. `server & pid=$!; sleep 2; curl -fsS http://127.0.0.1:PORT/; kill $pid`); " +
		"for a server needed across calls (e.g. Browser testing), use the preview_service tool (load it with tool_search if needed), then navigate to its URL; " +
		"for a long build or test, run it in the foreground with a larger timeout."
}

// shellSkeleton blanks quoted text, escapes, comments and heredoc bodies so
// the detach checks only see shell syntax, never data such as `echo "a &"`.
func shellSkeleton(command string) string {
	var out strings.Builder
	var heredocs []heredoc
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case c == '\\':
			out.WriteString("  ")
			i++
		case c == '\'':
			end := strings.IndexByte(command[i+1:], '\'')
			if end < 0 {
				end = len(command) - i - 1
			}
			out.WriteString(strings.Repeat(" ", end+2))
			i += end + 1
		case c == '"':
			j := i + 1
			for ; j < len(command) && command[j] != '"'; j++ {
				if command[j] == '\\' {
					j++
				}
			}
			out.WriteString(strings.Repeat(" ", min(j, len(command)-1)-i+1))
			i = j
		case c == '#' && (i == 0 || strings.IndexByte(" \t\n;&|()", command[i-1]) >= 0):
			for i+1 < len(command) && command[i+1] != '\n' {
				i++
			}
		case c == '<' && strings.HasPrefix(command[i:], "<<") && !strings.HasPrefix(command[i:], "<<<"):
			h, next := parseHeredoc(command, i+2)
			if h.delimiter != "" {
				heredocs = append(heredocs, h)
			}
			out.WriteString("<<")
			i = next - 1
		case c == '\n' && len(heredocs) > 0:
			out.WriteByte('\n')
			i = skipHeredocBodies(command, i+1, heredocs) - 1
			heredocs = nil
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}

type heredoc struct {
	delimiter string
	tabs      bool
}

func parseHeredoc(command string, i int) (heredoc, int) {
	h := heredoc{}
	if i < len(command) && command[i] == '-' {
		h.tabs = true
		i++
	}
	for i < len(command) && (command[i] == ' ' || command[i] == '\t') {
		i++
	}
	start := i
	for i < len(command) && strings.IndexByte(" \t\n;&|()<>", command[i]) < 0 {
		i++
	}
	h.delimiter = strings.NewReplacer("'", "", `"`, "", `\`, "").Replace(command[start:i])
	return h, i
}

// skipHeredocBodies returns the offset after the last pending body's delimiter line.
func skipHeredocBodies(command string, i int, pending []heredoc) int {
	for _, h := range pending {
		for i < len(command) {
			end := strings.IndexByte(command[i:], '\n')
			line, next := command[i:], len(command)
			if end >= 0 {
				line, next = command[i:i+end], i+end+1
			}
			i = next
			if h.tabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == h.delimiter {
				break
			}
		}
	}
	return i
}

// detachWrapper names nohup/setsid/disown used as a command word, skipping
// variable assignments and transparent prefixes (exec, sudo, env, ...).
func detachWrapper(skeleton string) string {
	start := true
	prefixes := map[string]bool{"exec": true, "command": true, "builtin": true, "time": true, "sudo": true, "env": true, "nice": true, "then": true, "do": true, "else": true, "elif": true, "!": true}
	for _, field := range strings.FieldsFunc(spaceOperators(skeleton), func(r rune) bool { return r == ' ' || r == '\t' }) {
		switch {
		case field == "\n" || strings.Trim(field, ";&|(){}") == "":
			start = true
		case !start:
		case field == "nohup" || field == "setsid" || field == "disown":
			return field
		case prefixes[field] || strings.HasPrefix(field, "-") || isAssignment(field):
		default:
			start = false
		}
	}
	return ""
}

func spaceOperators(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(";&|(){}\n", s[i]) >= 0 {
			out.WriteByte(' ')
			out.WriteByte(s[i])
			out.WriteByte(' ')
			continue
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

func isAssignment(field string) bool {
	name, _, ok := strings.Cut(field, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// endsInBackground reports a final `&` (not `&&`), including inside a
// trailing subshell or group: nothing waits for that job before the call ends.
func endsInBackground(skeleton string) bool {
	trimmed := strings.TrimRight(skeleton, " \t\r\n)}")
	return strings.HasSuffix(trimmed, "&") && !strings.HasSuffix(trimmed, "&&") && !strings.HasSuffix(trimmed, "|&") && !strings.HasSuffix(trimmed, ">&")
}
