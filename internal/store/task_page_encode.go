package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"botsteam/internal/core"
)

// EncodeConversationTaskPage applies runtime views outside the store lock, before
// measuring complete turns. The returned bytes include the JSON encoder newline.
func (s *Store) EncodeConversationTaskPage(ctx context.Context, scope TaskPageScope, opt TaskPageOptions, overlay func([]core.Task, map[string]string, map[string]string)) ([]byte, error) {
	p, err := s.readTaskPage(ctx, scope, opt)
	if err != nil {
		return nil, err
	}
	if len(p.Tasks) > 0 {
		ids, err := json.Marshal(p.roots)
		if err != nil {
			return nil, err
		}
		rows, err := s.db.QueryContext(ctx, `SELECT d.root_task_id,d.state FROM json_each(?) a CROSS JOIN task_plan_drafts d ON d.root_task_id=a.value WHERE d.state<>'superseded' ORDER BY d.root_task_id,d.revision`, string(ids))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		states := map[string]string{}
		for rows.Next() {
			var id, state string
			if err := rows.Scan(&id, &state); err != nil {
				return nil, err
			}
			states[id] = state
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		overlay(p.Tasks, states, p.cleanup)
	}
	return p.fitBudget(true)
}

func (p *ConversationTaskPage) FitBudget() error { _, err := p.fitBudget(false); return err }

func (p *ConversationTaskPage) fitBudget(encode bool) ([]byte, error) {
	sizes := make([]int, len(p.roots))
	groups := make([][]int, len(p.roots))
	total := 0
	var ordered []string
	for i := range p.Tasks {
		t := &p.Tasks[i]
		if t.ParentID == "" {
			ordered = append(ordered, t.ID)
		}
		rank, ok := p.priority[t.ID]
		if !ok || rank >= len(sizes) {
			return nil, errors.New("invalid task page rank")
		}
		groups[rank] = append(groups[rank], i)
	}
	// Visit in navigation priority order, but emit in chronological order.
	var encoded [][]byte
	if encode {
		encoded = make([][]byte, len(p.Tasks))
	}
	for rank, group := range groups {
		for _, i := range group {
			data, err := json.Marshal(&p.Tasks[i])
			if err != nil {
				return nil, err
			}
			sizes[rank] += len(data) + 1
			total += len(data) + 1
			if total > maxPageBytes {
				break
			}
			if encode {
				encoded[i] = data
			}
		}
		if total > maxPageBytes {
			break
		}
	}
	if len(ordered) != len(p.roots) {
		return nil, errors.New("incomplete task page")
	}
	for {
		if len(ordered) > 0 {
			p.Page.FirstRootID, p.Page.LastRootID = ordered[0], ordered[len(ordered)-1]
			p.Page.RootCount = len(ordered)
			p.Page.HasBefore = p.Page.FirstOrdinal > 1
			p.Page.HasAfter = p.Page.FirstOrdinal+len(ordered)-1 < p.Scope.TotalRoots
		}
		header := *p
		header.Tasks = []core.Task{}
		data, err := json.Marshal(header)
		if err != nil {
			return nil, err
		}
		// The last task's extra comma accounts for the encoder's newline.
		if len(data)+max(1, total) <= maxPageBytes {
			if !encode {
				p.Tasks = slices.DeleteFunc(p.Tasks, func(t core.Task) bool { return p.priority[t.ID] >= len(ordered) })
				p.roots = p.roots[:len(ordered)]
				return nil, nil
			}
			before, after, ok := bytes.Cut(data, []byte(`"tasks":[]`))
			if !ok {
				return nil, errors.New("invalid task page envelope")
			}
			out := make([]byte, 0, len(data)+max(1, total))
			out = append(out, before...)
			out = append(out, `"tasks":[`...)
			first := true
			for i, t := range p.Tasks {
				if p.priority[t.ID] >= len(ordered) {
					continue
				}
				if !first {
					out = append(out, ',')
				}
				first = false
				out = append(out, encoded[i]...)
			}
			out = append(out, ']')
			out = append(out, after...)
			return append(out, '\n'), nil
		}
		if len(ordered) <= 1 {
			return nil, ErrTurnTooLarge
		}
		last := len(ordered) - 1
		total -= sizes[last]
		if p.priority[ordered[0]] == last {
			ordered = ordered[1:]
			p.Page.FirstOrdinal++
		} else {
			ordered = ordered[:last]
		}
	}
}
