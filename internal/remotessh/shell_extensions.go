package remotessh

import (
	"context"
	"encoding/json"
	"time"

	"botsteam/internal/runlog"
)

func (r *helperToolRun) waitShell(ctx context.Context, req ShellRequest) (ShellResult, error) {
	r.mu.Lock()
	job := r.jobs[req.CallID]
	closed := r.closed
	r.mu.Unlock()
	if closed || job == nil || req.WaitMS < 0 || req.WaitMS > 2000 {
		return ShellResult{}, ErrOffline
	}
	var changed <-chan struct{}
	if a := job.auth; a != nil {
		a.mu.Lock()
		changed = a.changed
		different := a.prompts != req.Prompt || a.authenticated != req.Authenticated
		a.mu.Unlock()
		if different {
			return job.snapshot(), nil
		}
	}
	if req.WaitMS == 0 {
		req.WaitMS = 1000
	}
	timer := time.NewTimer(min(time.Duration(req.WaitMS)*time.Millisecond, time.Until(job.deadline)))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ShellResult{}, ctx.Err()
	case <-r.ctx.Done():
		return ShellResult{}, ErrOffline
	case <-job.done:
	case <-job.cancel:
	case <-changed:
	case <-timer.C:
	}
	return job.snapshot(), nil
}

type shellLogRequest struct {
	Nonce     string       `json:"run_nonce"`
	Ref       string       `json:"log_ref"`
	Operation string       `json:"operation"`
	Query     runlog.Query `json:"query"`
}

func (s *helperServer) handleShellLog(ctx context.Context, f frame) (json.RawMessage, error) {
	var req shellLogRequest
	if decodeToolRequest(f.Body, &req) != nil || f.Epoch != s.epoch {
		return nil, runlog.ErrUnavailable
	}
	s.mu.Lock()
	r := s.toolRuns[f.Run]
	s.mu.Unlock()
	if r == nil || r.logs == nil || r.request.RunNonce != req.Nonce || r.ctx.Err() != nil || s.logs.Origin(r.logOwner, req.Ref) == "" {
		return nil, runlog.ErrUnavailable
	}
	var page runlog.Page
	var err error
	switch req.Operation {
	case "read":
		page, err = s.logs.ReadLines(ctx, r.logOwner, req.Ref, req.Query.Offset, req.Query.Limit)
	case "grep":
		page, err = s.logs.Grep(ctx, r.logOwner, req.Ref, req.Query)
	default:
		return nil, runlog.ErrUnavailable
	}
	if err != nil || r.ctx.Err() != nil {
		return nil, runlog.ErrUnavailable
	}
	return marshal(page)
}
func (r *ToolRun) ShellLog(ctx context.Context, op, ref string, q runlog.Query) (runlog.Page, error) {
	var page runlog.Page
	if !r.conn.peer.capabilities.logs {
		return page, ErrHelperOutdated
	}
	if op != "read" && op != "grep" {
		return page, runlog.ErrUnavailable
	}
	if err := r.Begin(ctx); err != nil {
		return page, err
	}
	err := r.conn.peer.call(ctx, r.request.RunHandle, shellLog, shellLogRequest{r.request.RunNonce, ref, op, q}, &page)
	return page, err
}
