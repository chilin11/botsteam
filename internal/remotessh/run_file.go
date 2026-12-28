package remotessh

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"

	"botsteam/internal/permissions"
)

const (
	runFile   = "run_file_v1"
	readLines = "read_lines_v1"
	shellWait = "shell_wait_v1"
	shellLog  = "shell_log_v1"
)

type capabilities struct {
	files, lines, wait, logs                              bool
	readBatch, codeContext, testImpact, gitInspect, patch bool
}

func (c capabilities) has(name string) bool {
	switch name {
	case readBatchV1:
		return c.readBatch
	case codeContextV1:
		return c.codeContext
	case testImpactV1:
		return c.testImpact
	case gitInspectV1:
		return c.gitInspect
	case applyPatchV1:
		return c.patch
	default:
		return false
	}
}

func negotiate(names []string) (c capabilities) {
	for _, name := range names {
		switch name {
		case runFile:
			c.files = true
		case readLines:
			c.lines = true
		case shellWait:
			c.wait = true
		case shellLog:
			c.logs = true
		case readBatchV1:
			c.readBatch = true
		case codeContextV1:
			c.codeContext = true
		case testImpactV1:
			c.testImpact = true
		case gitInspectV1:
			c.gitInspect = true
		case applyPatchV1:
			c.patch = true
		}
	}
	return c
}

// Revalidate the path, then use the already pinned handle for that same native
// directory. Its shared mutex serializes CAS across concurrent Run sessions.
func (r *helperToolRun) verifyRoot() error {
	check, err := OpenFileWorkspace(r.workspace.ref.CanonicalRoot, r.server.private)
	if err != nil {
		return err
	}
	defer check.Close()
	if check.ref != r.workspace.ref {
		return ErrEscape
	}
	return nil
}
func (w *FileWorkspace) targetStamp(p string, create bool) (string, error) {
	if relative(p, false) != nil || permissions.ClassifyPath(p) != permissions.PathApprovalOnce {
		return "", ErrEscape
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.native.stamp(p, create)
}
func (w *remoteWorkspace) modern() bool { return w.run != nil && w.c.peer.capabilities.files }
func (w *remoteWorkspace) request(ctx context.Context, kind string, req fileRequest, out any) error {
	handle := ""
	if w.run != nil {
		handle = w.run.request.RunHandle
	}
	if w.modern() || kind == readLines {
		if w.run == nil {
			return ErrOffline
		}
		if kind != readLines {
			req.Operation, kind = kind, runFile
		}
		req.RunNonce = w.run.request.RunNonce
		w.targetMu.Lock()
		if req.Path == w.targetPath {
			req.Target = w.target
		}
		w.targetMu.Unlock()
	}
	return w.c.peer.call(ctx, handle, kind, req, out)
}
func (r *ToolRun) Owns(io WorkspaceIO) bool {
	w, ok := io.(*remoteWorkspace)
	return ok && w.run == r && w.c == r.conn && w.ref == r.request.Workspace
}

type LinePage struct {
	Path          string `json:"path"`
	Version       string `json:"version"`
	TotalLines    int    `json:"total_lines"`
	Offset        int    `json:"offset"`
	ReturnedLines int    `json:"returned_lines"`
	EndLine       int    `json:"end_line"`
	Content       string `json:"content"`
	Truncated     bool   `json:"truncated"`
}

var errLineRange = errors.New("invalid SSH line range")

func validRange(offset int64, limit int) bool {
	return offset >= 1 && offset <= 1<<31-1 && limit >= 1 && limit <= 2000
}
func sliceLines(f FileSnapshot, offset, limit int) LinePage {
	page := LinePage{Path: f.Path, Version: f.Version, Offset: offset, TotalLines: strings.Count(f.Content, "\n") + 1, EndLine: offset - 1}
	if offset > page.TotalLines {
		return page
	}
	page.ReturnedLines = min(page.TotalLines-offset+1, limit)
	page.EndLine += page.ReturnedLines
	page.Truncated = page.EndLine < page.TotalLines
	content := f.Content
	for i := 1; i < offset; i++ {
		_, content, _ = strings.Cut(content, "\n")
	}
	if page.Truncated {
		rest := content
		for i := 0; i < page.ReturnedLines; i++ {
			_, rest, _ = strings.Cut(rest, "\n")
		}
		content = content[:len(content)-len(rest)-1]
	}
	page.Content = content
	return page
}
func ReadLines(ctx context.Context, io WorkspaceIO, p string, offset, limit int) (LinePage, error) {
	if !validRange(int64(offset), limit) {
		return LinePage{}, errLineRange
	}
	w, ok := io.(*remoteWorkspace)
	if !ok || w.run == nil {
		return LinePage{}, ErrOffline
	}
	var page LinePage
	if w.c.peer.capabilities.lines {
		if err := w.request(ctx, readLines, fileRequest{Workspace: w.ref, Path: p, Offset: int64(offset), Limit: limit}, &page); err != nil {
			return LinePage{}, err
		}
	} else {
		f, err := w.Read(ctx, p)
		if err != nil {
			return LinePage{}, err
		}
		if len(f.Content) > MaxTextBytes || !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0) || digest([]byte(f.Content)) != f.Version {
			return LinePage{}, ErrConflict
		}
		page = sliceLines(f, offset, limit)
	}
	if page.TotalLines < 1 || page.TotalLines > MaxTextBytes+1 || page.Path != p || page.Offset != offset || len(page.Version) != 64 || len(page.Content) > MaxTextBytes || !utf8.ValidString(page.Content) || strings.ContainsRune(page.Content, 0) {
		return LinePage{}, errLineRange
	}
	count := max(0, min(limit, page.TotalLines-offset+1))
	end := offset - 1 + count
	if _, err := hex.DecodeString(page.Version); err != nil || page.ReturnedLines != count || page.EndLine != end || page.Truncated != (end < page.TotalLines) {
		return LinePage{}, errLineRange
	}
	if count == 0 && page.Content != "" || count > 0 && strings.Count(page.Content, "\n") != count-1 || count == page.TotalLines && digest([]byte(page.Content)) != page.Version {
		return LinePage{}, errLineRange
	}
	return page, nil
}
