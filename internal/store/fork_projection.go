package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"botsteam/internal/core"
)

const maxForkProjection = 16 << 20

type forkTaskCopy struct {
	oldID, title, description string
	created                   time.Time
}

type forkMessageCopy struct {
	taskID, runID, text, payload string
	steer                        bool
	at                           time.Time
	anchor                       ForkAnchor
}

// CommitFork publishes a separately prepared immutable seed and the visible
// projection in one SQLite transaction. Attachment IDs are independently
// authorized immutable hard links; deletion of either owner cannot break the
// other's blob. Files staged by a failed transaction are unlinked.
func (s *Store) CommitFork(ctx context.Context, in ForkCommit) (*ForkResult, error) {
	if !ValidForkRequest(in.SourceTaskID, in.EventID, in.RequestID) || in.ConversationID == "" || !boundForkBody(in.Body) || in.EntryID == "" || in.SeedDirectory == "" || in.SeedSessionID == "" || len(in.SeedSHA256) != 64 {
		return nil, ErrForkInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The attachment root derives from the DB path; open it before the one-connection
	// transaction. An in-memory DB is fine if there are no attachments to copy.
	root, rootErr := s.attachmentRoot(ctx)
	if root != nil {
		defer root.Close()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if old, err := forkReplay(ctx, tx, in.SourceTaskID, in.EventID, in.RequestID); old != nil || err != nil {
		return old, err
	}
	source, err := forkCandidate(ctx, tx, in.SourceTaskID, in.EventID)
	if err != nil {
		return nil, err
	}
	if source.Anchor != in.SourceAnchor {
		return nil, ErrForkContext
	}
	tasks, messages, err := forkVisible(ctx, tx, source, in.Body, in.EntryID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	t := source.Task
	if _, err = tx.ExecContext(ctx, `INSERT INTO conversations(id,project_id,title,title_source,archived,created_at,updated_at) VALUES(?,?,?,?,0,?,?)`, in.ConversationID, t.ProjectID, ConversationTitle("分支 · "+t.Title), core.TitleSourceDefault, now, now); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO conversation_forks(conversation_id,employee_id,source_task_id,source_event_id,source_conversation_id,request_id,seed_directory,seed_session_id,seed_sha256) VALUES(?,?,?,?,?,?,?,?,?)`, in.ConversationID, t.AssignedEmployeeID, t.ID, in.EventID, t.ConversationID, in.RequestID, in.SeedDirectory, in.SeedSessionID, in.SeedSHA256); err != nil {
		return nil, err
	}
	if err = copyForkModel(ctx, tx, t, in.ConversationID, in.Model); err != nil {
		return nil, err
	}
	var linked []string
	committed := false
	defer func() {
		if !committed && root != nil {
			for _, id := range linked {
				_ = root.Remove(id)
			}
		}
	}()
	idMap := map[string]string{}
	for _, copy := range tasks {
		id := core.NewID("task")
		idMap[copy.oldID] = id
		if _, err = tx.ExecContext(ctx, `INSERT INTO tasks(id,project_id,parent_id,title,description,assigned_employee_id,mode,status,created_at,updated_at,channel,conversation_id) VALUES(?,?,'',?,?,?,'direct','completed',?,?,'project',?)`, id, t.ProjectID, copy.title, copy.description, t.AssignedEmployeeID, copy.created, source.Event.CreatedAt, in.ConversationID); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO fork_history_tasks(task_id) VALUES(?)`, id); err != nil {
			return nil, err
		}
		if err = copyForkAttachments(ctx, tx, root, rootErr, t.ProjectID, in.ConversationID, t.AssignedEmployeeID, copy.oldID, id, &linked); err != nil {
			return nil, err
		}
	}
	runs := map[string]string{}
	for _, m := range messages {
		taskID := idMap[m.taskID]
		if taskID == "" {
			return nil, ErrForkContext
		}
		runKey := m.taskID + "\x00" + m.runID
		runID := runs[runKey]
		if runID == "" {
			runID = core.NewID("forkmsg")
			runs[runKey] = runID
		}
		projection := []struct{ typ, payload string }{
			{"assistant_message_start", m.payload}, {"text_delta", m.text}, {"assistant_message_end", m.payload},
		}
		if m.steer {
			// Legacy UI expects the delivered user message as a pair of events.
			// Only the visible text gets copied, never the actual steer queue/receipt.
			id := core.NewID("forkuser")
			body, _ := json.Marshal(map[string]string{"id": id, "message": m.text})
			state, _ := json.Marshal(map[string]string{"id": id})
			projection = []struct{ typ, payload string }{{"steer_queued", string(body)}, {"steer_delivered", string(state)}}
		}
		for _, event := range projection {
			row, e := tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,?,?,?)`, taskID, runID, event.typ, event.payload, m.at)
			if e != nil {
				return nil, e
			}
			if event.typ == "assistant_message_end" && m.anchor.Digest != "" {
				id, e := row.LastInsertId()
				if e != nil {
					return nil, e
				}
				// Remap the witness to this seed; a projected reply that is not part of
				// the actual ancestor chain still fails safely on a later fork of it.
				if _, e = tx.ExecContext(ctx, `INSERT INTO fork_message_anchors(event_id,session_directory,session_id,digest,entry_id) VALUES(?,?,?,?,?)`, id, in.SeedDirectory, in.SeedSessionID, m.anchor.Digest, m.anchor.EntryID); e != nil {
					return nil, e
				}
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fork_message_anchors SET entry_id=? WHERE event_id=?`, in.EntryID, in.EventID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	return &ForkResult{ConversationID: in.ConversationID, ProjectID: t.ProjectID, EmployeeID: t.AssignedEmployeeID, Source: ForkOrigin{TaskID: t.ID, ConversationID: t.ConversationID, EventID: in.EventID}}, nil
}

func forkVisible(ctx context.Context, tx *sql.Tx, c *ForkCandidate, body, entryID string) ([]forkTaskCopy, []forkMessageCopy, error) {
	scope, args := forkScope(c.Task)
	scope += ` AND (t.created_at<a.created_at OR (t.created_at=a.created_at AND t.id<=a.id))`
	args = append([]any{c.Task.ID}, args...)
	rows, err := tx.QueryContext(ctx, `SELECT t.id,t.title,t.description,t.created_at FROM tasks t JOIN tasks a ON a.id=? WHERE `+scope+` ORDER BY t.created_at,t.id LIMIT 10001`, args...)
	if err != nil {
		return nil, nil, err
	}
	var tasks []forkTaskCopy
	budget := 0
	for rows.Next() {
		var t forkTaskCopy
		if err = rows.Scan(&t.oldID, &t.title, &t.description, &t.created); err != nil {
			rows.Close()
			return nil, nil, err
		}
		budget += len(t.title) + len(t.description)
		if budget > maxForkProjection {
			rows.Close()
			return nil, nil, ErrForkContext
		}
		tasks = append(tasks, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	if len(tasks) > 10000 {
		return nil, nil, ErrForkContext
	}
	args = append(args, c.Event.ID)
	rows, err = tx.QueryContext(ctx, `SELECT e.id,e.task_id,e.run_id,e.type,e.payload,e.created_at,COALESCE(w.digest,''),COALESCE(w.entry_id,'')
 FROM tasks t JOIN tasks a ON a.id=? JOIN events e ON e.task_id=t.id LEFT JOIN fork_message_anchors w ON w.event_id=e.id
 WHERE `+scope+` AND e.id<=? AND e.type IN ('assistant_message_start','assistant_message_end','text_delta','task_completed','steer_queued','steer_delivered') ORDER BY e.id LIMIT 50001`, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	type pending struct {
		text  strings.Builder
		ended int
	}
	buffers := map[string]*pending{}
	queued := map[string]string{}
	var messages []forkMessageCopy
	found := false
	count := 0
	for rows.Next() {
		count++
		if count > 50000 {
			return nil, nil, ErrForkContext
		}
		var id int64
		var m forkMessageCopy
		var typ, payload string
		if err = rows.Scan(&id, &m.taskID, &m.runID, &typ, &payload, &m.at, &m.anchor.Digest, &m.anchor.EntryID); err != nil {
			return nil, nil, err
		}
		budget += len(payload)
		if budget > maxForkProjection {
			return nil, nil, ErrForkContext
		}
		if typ == "steer_queued" || typ == "steer_delivered" {
			var steer struct{ ID, Message string }
			if json.Unmarshal([]byte(payload), &steer) != nil || steer.ID == "" {
				continue
			}
			key := m.taskID + "\x00" + steer.ID
			if typ == "steer_queued" {
				queued[key] = steer.Message
			} else if text := queued[key]; strings.TrimSpace(text) != "" {
				m.text, m.steer = text, true
				messages = append(messages, m)
				delete(queued, key)
			}
			continue
		}
		k := m.taskID + "\x00" + m.runID
		p := buffers[k]
		if p == nil {
			p = &pending{}
			buffers[k] = p
		}
		switch typ {
		case "assistant_message_start":
			p.text.Reset()
		case "text_delta":
			p.text.WriteString(payload)
		case "assistant_message_end":
			if id == c.Event.ID {
				p.text.Reset()
				p.text.WriteString(body)
				found = true
			}
			if strings.TrimSpace(p.text.String()) != "" {
				var index struct {
					Index int `json:"index"`
				}
				if json.Unmarshal([]byte(payload), &index) != nil || index.Index <= 0 {
					return nil, nil, ErrForkContext
				}
				if id == c.Event.ID {
					m.anchor.EntryID = entryID
				}
				m.payload, m.text = payload, p.text.String()
				messages = append(messages, m)
				p.ended++
			}
			p.text.Reset()
		case "task_completed":
			// Pre-boundary UI history can carry a final reply but cannot itself be a
			// fork target. Do not duplicate an already projected speech segment.
			if p.ended == 0 && m.taskID != c.Task.ID {
				var old struct {
					Reply string `json:"reply"`
				}
				if json.Unmarshal([]byte(payload), &old) == nil {
					if strings.TrimSpace(old.Reply) != "" {
						p.text.Reset()
						p.text.WriteString(old.Reply)
					}
					if strings.TrimSpace(p.text.String()) != "" {
						m.text, m.payload = p.text.String(), `{"index":1}`
						messages = append(messages, m)
						p.ended++
					}
				}
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, ErrForkContext
	}
	return tasks, messages, nil
}

func copyForkModel(ctx context.Context, tx *sql.Tx, t core.Task, dst string, observed *core.ModelSelection) error {
	var sourceSelection string
	err := tx.QueryRowContext(ctx, `SELECT selection_json FROM task_model_snapshots WHERE task_id=?`, t.ID).Scan(&sourceSelection)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if sourceSelection == "" && t.ConversationID != "" {
		var raw string
		err = tx.QueryRowContext(ctx, `SELECT models_json FROM conversation_model_settings WHERE conversation_id=?`, t.ConversationID).Scan(&raw)
		if err == nil {
			var byBot map[string]core.ModelSelection
			if e := json.Unmarshal([]byte(raw), &byBot); e != nil {
				return e
			}
			if selected, ok := byBot[t.AssignedEmployeeID]; ok {
				encoded, _ := json.Marshal(selected)
				sourceSelection = string(encoded)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	var selected core.ModelSelection
	if sourceSelection != "" {
		if err = json.Unmarshal([]byte(sourceSelection), &selected); err != nil {
			return err
		}
	} else if observed != nil {
		selected = *observed
	}
	if selected.ProviderID == "" || selected.ModelID == "" {
		return nil
	}
	if selected.ThinkingLevel == "" {
		selected.ThinkingLevel = "off"
	}
	encoded, err := json.Marshal(map[string]core.ModelSelection{t.AssignedEmployeeID: selected})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_model_settings(conversation_id,models_json,revision) VALUES(?,?,1)`, dst, string(encoded))
	return err
}

func copyForkAttachments(ctx context.Context, tx *sql.Tx, root *os.Root, rootErr error, project, conversation, employee, oldTask, newTask string, linked *[]string) error {
	type item struct {
		id   string
		size int64
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,size FROM attachments WHERE task_id=? ORDER BY ordinal`, oldTask)
	if err != nil {
		return err
	}
	var source []item
	for rows.Next() {
		var i item
		if err = rows.Scan(&i.id, &i.size); err != nil {
			rows.Close()
			return err
		}
		source = append(source, i)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, a := range source {
		if rootErr != nil {
			return rootErr
		}
		if !validAttachmentID(a.id) || a.size < 1 || a.size > core.MaxAttachmentBytes {
			return ErrForkContext
		}
		st, err := root.Lstat(a.id)
		if err != nil || !st.Mode().IsRegular() || !privateAttachmentMode(st.Mode()) || st.Size() != a.size {
			return ErrForkContext
		}
		var entropy [24]byte
		if _, err = rand.Read(entropy[:]); err != nil {
			return err
		}
		id := "att_" + hex.EncodeToString(entropy[:])
		if err = root.Link(a.id, id); err != nil {
			return err
		}
		*linked = append(*linked, id)
		after, err := root.Lstat(id)
		if err != nil || !os.SameFile(st, after) {
			return ErrForkContext
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO attachments(id,project_id,conversation_id,channel,employee_id,name,mime_type,size,kind,extracted_text,digest,task_id,ordinal,created_at,workspace_path)
 SELECT ?,?,?,'project',?,name,mime_type,size,kind,extracted_text,digest,?,ordinal,created_at,'' FROM attachments WHERE id=? AND task_id=?`, id, project, conversation, employee, newTask, a.id, oldTask); err != nil {
			return err
		}
	}
	return nil
}
