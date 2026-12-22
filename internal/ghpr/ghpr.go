// Package ghpr reads a pull request and its checks through the user's own
// GitHub CLI (gh). It runs only when asked, never polls, never writes to GitHub
// and never sees the account's token: gh keeps its own login.
package ghpr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"botsteam/internal/process"
)

// Reasons a lookup has no pull request to show. The UI words them.
var (
	ErrNoCLI    = errors.New("gh_missing")
	ErrNoLogin  = errors.New("gh_login")
	ErrNoRemote = errors.New("not_github")
	ErrNone     = errors.New("no_pull_request")
	ErrFailed   = errors.New("lookup_failed")
)

const (
	lookupTimeout = 20 * time.Second
	logTimeout    = 40 * time.Second
	maxOutput     = 4 << 20
	// A failed job's log ends with what failed; its tail is enough to start on.
	maxLogs     = 3
	logTailRead = 64 << 10
	logLines    = 100
	logBytes    = 5000
)

type PullRequest struct {
	Number         int     `json:"number"`
	Title          string  `json:"title"`
	URL            string  `json:"url"`
	State          string  `json:"state"` // OPEN, CLOSED or MERGED
	IsDraft        bool    `json:"isDraft"`
	ReviewDecision string  `json:"reviewDecision"`
	Mergeable      string  `json:"mergeable"`
	HeadRefName    string  `json:"headRefName"`
	HeadRefOid     string  `json:"headRefOid"`
	BaseRefName    string  `json:"baseRefName"`
	Checks         []Check `json:"checks"`
}

type Check struct {
	Name     string `json:"name"`
	Workflow string `json:"workflow"`
	Bucket   string `json:"bucket"` // pass, fail, pending, skipping or cancel
	State    string `json:"state"`
	Link     string `json:"link"`
	Log      string `json:"log,omitempty"` // tail of the failed steps, only from Logs
}

var prPath = regexp.MustCompile(`^/([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+)/pull/([1-9][0-9]{0,9})$`)

// ParseURL returns the gh repository ("host/owner/name") of a pull request URL.
func ParseURL(raw string) (repo string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	m := prPath.FindStringSubmatch(u.Path)
	if m == nil {
		return "", false
	}
	return u.Host + "/" + m[1], true
}

// Find reads the pull request selector names (a pull request URL or a branch),
// or the one of root's current branch when selector is empty.
func Find(ctx context.Context, root, selector string) (*PullRequest, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	var (
		wg                 sync.WaitGroup
		pr                 PullRequest
		checks             = []Check{}
		viewErr, checksErr error
	)
	args := func(fields string, command ...string) []string {
		command = append(command, "--json", fields)
		if selector != "" {
			command = append(command, "--", selector)
		}
		return command
	}
	read := func(out any, args []string) error {
		raw, err := run(ctx, root, args...)
		if err == nil && json.Unmarshal(raw, out) != nil {
			err = ErrFailed
		}
		return err
	}
	wg.Go(func() {
		viewErr = read(&pr, args("number,title,url,state,isDraft,reviewDecision,mergeable,headRefName,headRefOid,baseRefName", "pr", "view"))
	})
	// gh itself drops superseded reruns here, which the plain rollup does not.
	wg.Go(func() { checksErr = read(&checks, args("name,workflow,bucket,state,link", "pr", "checks")) })
	wg.Wait()
	if viewErr != nil {
		return nil, viewErr
	}
	if checksErr != nil && !strings.Contains(checksErr.Error(), "no checks reported") {
		return nil, checksErr
	}
	if _, ok := ParseURL(pr.URL); !ok {
		return nil, ErrFailed
	}
	// What needs attention first; gh's newest-first order otherwise.
	order := []string{"fail", "cancel", "pending"}
	rank := func(c Check) int {
		if i := slices.Index(order, c.Bucket); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(checks, func(a, b Check) int { return rank(a) - rank(b) })
	pr.Checks = checks
	return &pr, nil
}

// Failed reports a check that ran and did not pass.
func (c Check) Failed() bool { return c.Bucket == "fail" || c.Bucket == "cancel" }

var jobLink = regexp.MustCompile(`/actions/runs/[0-9]+/job/([0-9]+)$`)

// Logs adds the end of the failed steps' log to the first failed GitHub Actions
// checks. A log that cannot be read (still running, expired, another CI) stays empty.
func Logs(ctx context.Context, root string, pr *PullRequest) {
	repo, ok := ParseURL(pr.URL)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, logTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for i, left := 0, maxLogs; i < len(pr.Checks) && left > 0; i++ {
		check := &pr.Checks[i]
		job := jobLink.FindStringSubmatch(check.Link)
		if !check.Failed() || job == nil {
			continue
		}
		left--
		wg.Go(func() {
			out := &tail{limit: logTailRead}
			if runTo(ctx, root, out, "run", "view", "--log-failed", "--job", job[1], "-R", repo) == nil {
				check.Log = cleanLog(out.buf, out.cut)
			}
		})
	}
	wg.Wait()
}

var (
	logStamp = regexp.MustCompile(`^\x{FEFF}?[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:.]+Z `)
	ansi     = regexp.MustCompile(`(?:\x1b|\^\[)\[[0-9;?]*[A-Za-z]`)
)

// cleanLog keeps the last lines of `job<TAB>step<TAB>time text` output as plain text.
func cleanLog(raw []byte, cut bool) string {
	lines := strings.Split(strings.TrimSpace(strings.ToValidUTF8(string(raw), "\uFFFD")), "\n")
	if cut && len(lines) > 1 {
		lines = lines[1:] // the first line starts mid-way
	}
	lines = lines[max(0, len(lines)-logLines):]
	size := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if parts := strings.SplitN(line, "\t", 3); len(parts) == 3 {
			line = parts[2]
		}
		line = strings.TrimRight(ansi.ReplaceAllString(logStamp.ReplaceAllString(line, ""), ""), " \r\t")
		if len(line) > 500 {
			line = strings.ToValidUTF8(line[:500], "") + "…"
		}
		if size += len(line) + 1; size > logBytes {
			lines = lines[i+1:]
			break
		}
		lines[i] = line
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

type tail struct {
	limit int
	buf   []byte
	cut   bool
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*t.limit {
		t.trim()
	}
	return len(p), nil
}

func (t *tail) trim() {
	if extra := len(t.buf) - t.limit; extra > 0 {
		t.buf, t.cut = append(t.buf[:0], t.buf[extra:]...), true
	}
}

func run(ctx context.Context, root string, args ...string) ([]byte, error) {
	out := &tail{limit: maxOutput}
	err := runTo(ctx, root, out, args...)
	if err == nil && out.cut {
		err = ErrFailed
	}
	return out.buf, err
}

func runTo(ctx context.Context, root string, out *tail, args ...string) error {
	path, err := exec.LookPath("gh")
	if err != nil {
		return ErrNoCLI
	}
	stderr := &tail{limit: 4096}
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr, cmd.Env = root, out, stderr, environment(os.Environ())
	proc, err := process.Start(cmd)
	if err != nil {
		return ErrFailed
	}
	select {
	case <-ctx.Done():
		proc.RequestStop()
	case <-proc.Done():
	}
	err = proc.Wait()
	if ctx.Err() != nil {
		return errors.Join(ErrFailed, errors.New("GitHub did not answer in time"))
	}
	out.trim()
	if err != nil {
		return classify(err, string(bytes.TrimSpace(stderr.buf)))
	}
	return nil
}

// The user's environment (HOME, proxies, GH_TOKEN, keychain access) minus this
// App's private values and anything that would point gh at another repository.
func environment(env []string) []string {
	out := make([]string, 0, len(env)+5)
	for _, pair := range env {
		key, _, _ := strings.Cut(strings.ToUpper(pair), "=")
		if strings.HasPrefix(key, "BOTSTEAM_") || strings.HasPrefix(key, "GIT_") || key == "GH_REPO" || key == "GH_DEBUG" || key == "GH_FORCE_TTY" || key == "DEBUG" || key == "CLICOLOR_FORCE" {
			continue
		}
		out = append(out, pair)
	}
	return append(out, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1", "GH_PAGER=cat", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
}

func classify(err error, message string) error {
	var exit *exec.ExitError
	lower := strings.ToLower(message)
	has := func(parts ...string) bool {
		return slices.ContainsFunc(parts, func(part string) bool { return strings.Contains(lower, part) })
	}
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 4, has("gh auth login", "bad credentials", "http 401"):
		// The unknown-host message also mentions gh auth login.
		if has("none of the git remotes") {
			return ErrNoRemote
		}
		return ErrNoLogin
	case has("no git remotes", "none of the git remotes", "not a git repository"):
		return ErrNoRemote
	case has("no pull requests found", "not on any branch", "could not determine current branch"):
		return ErrNone
	}
	first, _, _ := strings.Cut(message, "\n")
	return errors.Join(ErrFailed, errors.New(first))
}
