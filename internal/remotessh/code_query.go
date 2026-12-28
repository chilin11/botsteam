package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"botsteam/internal/codeindex"
	"botsteam/internal/codequery"
)

const (
	queryStart   = "code_query_start"
	queryPoll    = "code_query_poll"
	queryCancel  = "code_query_cancel"
	queryTimeout = 15 * time.Minute // includes the first-use installer; Run bounds the query itself to 90s
)

// Bound native processes independently of the shared protocol worker pool.
var querySlots = make(chan struct{}, 4)
var errQueryBusy = errors.New("remote code query limit reached")

type queryRequest struct {
	Nonce string             `json:"nonce"`
	Token string             `json:"token,omitempty"`
	Query *codequery.Request `json:"query,omitempty"`
}

type queryReply struct {
	Done   bool             `json:"done"`
	Result codequery.Result `json:"result"`
	Error  string           `json:"error,omitempty"`
}

type queryJob struct {
	done   chan struct{}
	cancel context.CancelFunc
	reply  queryReply // published by closing done
}

func validQuery(q *codequery.Request) bool {
	return q != nil && len(q.Operation) > 0 && len(q.Operation) <= 64 && len(q.Args) <= 16<<10 && json.Valid(q.Args)
}

func (s *helperServer) handleCodeQuery(ctx context.Context, f frame) (json.RawMessage, error) {
	var req queryRequest
	if err := decodeToolRequest(f.Body, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	r := s.toolRuns[f.Run]
	s.mu.Unlock()
	if r == nil || req.Nonce != r.request.RunNonce {
		return nil, ErrOffline
	}
	if f.Kind == queryStart {
		if req.Token != "" || !validQuery(req.Query) {
			return nil, errors.New("invalid bounded code query")
		}
		execFn := func(qctx context.Context, root string, q codequery.Request) (codequery.Result, error) {
			if q.Operation == "read_symbol" {
				rootDir, err := os.OpenRoot(root)
				if err != nil {
					return codequery.Result{}, err
				}
				defer rootDir.Close()
				ws := codeindex.Workspace{
					FS:              codeindex.RootFS(rootDir),
					Identity:        fmt.Sprintf("ssh:%d:%s", s.epoch, r.request.Workspace.RootIdentity),
					PermissionScope: "ssh:" + r.request.RunHandle,
				}
				return codequery.RunBuiltinSymbol(qctx, &s.codeIndex, ws, q.Args)
			}
			if s.codeQueryPool != nil {
				scope := codequery.PoolScope{
					ProjectID:       r.request.Workspace.AuthorityID,
					CanonicalRoot:   root,
					FSIdentity:      r.request.Workspace.RootIdentity,
					AuthorityEpoch:  fmt.Sprintf("ssh:%d", s.epoch),
					PermissionScope: "ssh:" + r.request.RunHandle,
				}
				return s.codeQueryPool.RunPrepared(qctx, scope, root, q)
			}
			return codequery.RunPrepared(qctx, root, q)
		}
		token, err := r.startQuery(*req.Query, execFn)
		if err != nil {
			return nil, err
		}
		return marshal(token)
	}
	if req.Query != nil || len(req.Token) != 48 {
		return nil, errors.New("invalid code query token")
	}
	r.mu.Lock()
	job := r.queries[req.Token]
	closed := r.closed || r.ctx.Err() != nil
	r.mu.Unlock()
	if job == nil || closed {
		return nil, ErrOffline
	}
	if f.Kind == queryCancel {
		job.cancel()
		bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		select {
		case <-job.done:
		case <-bounded.Done():
			return nil, ErrCleanupUnknown
		}
	}
	select {
	case <-job.done:
		r.mu.Lock()
		delete(r.queries, req.Token)
		r.mu.Unlock()
		return marshal(job.reply)
	default:
		return marshal(queryReply{})
	}
}

func (r *helperToolRun) startQuery(q codequery.Request, run func(context.Context, string, codequery.Request) (codequery.Result, error)) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return "", ErrOffline
	}
	if len(r.queries) >= 2 { // also bounds uncollected results
		return "", errQueryBusy
	}
	select {
	case querySlots <- struct{}{}:
	default:
		return "", errQueryBusy
	}
	ctx, cancel := context.WithTimeout(r.ctx, queryTimeout)
	token := randomID()
	job := &queryJob{done: make(chan struct{}), cancel: cancel}
	if r.queries == nil {
		r.queries = make(map[string]*queryJob)
	}
	r.queries[token] = job
	go func() {
		defer close(job.done)
		defer func() { <-querySlots }()
		defer cancel()
		// The client cannot name another root. Revalidate the native directory
		// identity captured by tools_begin immediately before executing there.
		ref := r.workspace.ref
		check, err := OpenFileWorkspace(ref.CanonicalRoot, r.server.private)
		if err == nil {
			defer check.Close()
			if check.ref.CanonicalRoot != ref.CanonicalRoot || check.ref.RootIdentity != ref.RootIdentity {
				err = ErrEscape
			} else if err = ctx.Err(); err == nil {
				job.reply.Result, err = run(ctx, ref.CanonicalRoot, q)
			}
		}
		if err != nil {
			job.reply.Result = codequery.Result{}
			job.reply.Error = err.Error()
			if len(job.reply.Error) > 512 {
				job.reply.Error = job.reply.Error[:512]
			}
		}
		job.reply.Done = true
	}()
	return token, nil
}

// CodeQuery starts only on this Run's frozen SSH connection. A lost START
// acknowledgement cannot be replayed; without its token, fence the whole Run.
func (r *ToolRun) CodeQuery(ctx context.Context, q codequery.Request) (codequery.Result, error) {
	var zero codequery.Result
	if !validQuery(&q) {
		return zero, errors.New("invalid bounded code query")
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if r.Offline() {
		return zero, ErrOffline
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout+5*time.Second)
	defer cancel()
	if err := r.Begin(ctx); err != nil {
		return zero, err
	}
	handle := r.request.RunHandle
	req := queryRequest{Nonce: r.request.RunNonce, Query: &q}
	var token string
	err := r.conn.peer.call(ctx, handle, queryStart, req, &token)
	if err != nil && err.Error() == "helper request kind forbidden" {
		return zero, ErrHelperOutdated
	}
	if err != nil && (err.Error() == errQueryBusy.Error() || err.Error() == callbackBusyBeforeStart) {
		return zero, err // explicitly not admitted; nothing to cancel or replay
	}
	if err == nil && token == "" {
		err = ErrCleanupUnknown
	}
	if err == nil {
		req.Query, req.Token = nil, token
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for err == nil {
			var reply queryReply
			err = r.conn.peer.call(ctx, handle, queryPoll, req, &reply)
			if err != nil {
				break
			}
			if reply.Done {
				if reply.Error != "" {
					return zero, remoteError(reply.Error)
				}
				return reply.Result, nil
			}
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-tick.C:
			}
		}
		// An interrupted poll is not proof that the native process exited.
		cleanup, done := context.WithTimeout(context.Background(), 4*time.Second)
		var ack queryReply
		cancelErr := r.conn.peer.call(cleanup, handle, queryCancel, req, &ack)
		done()
		if cancelErr == nil && ack.Done {
			return zero, err
		}
	}
	cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	_, stopErr := r.Stop(cleanup)
	return zero, errors.Join(err, stopErr)
}
