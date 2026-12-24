package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"botsteam/internal/piruntime"
)

// Native questions: agy's ask_question tool arrives as elicitation/create
// (a form of single-choice `qN` fields, each with an optional `qN_other` text
// field), and some prompts arrive as session/request_permission with an
// `interaction_` tool call whose options are answers, not approvals. Both go
// through the engine's question flow; an answer is never a permission grant.

const maxNativeQuestions = 6

var askQuestionKey = regexp.MustCompile(`^q([1-9][0-9]{0,2})(_other)?$`)

// asksUser: only a local Run with an engine question route answers natively.
func (b *bridge) asksUser() bool {
	return b.cfg.ACPAsk != nil && b.cfg.ACPRemoteSocket == ""
}

type nativeQuestion struct {
	n       int
	key     string
	text    string
	options []piruntime.ACPQuestionOption
	values  []string // option i answers with values[i]
	other   bool     // a `qN_other` field takes a custom text answer
}

type elicitField struct {
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	OneOf       []struct {
		Const       *string `json:"const"`
		Title       string  `json:"title"`
		Description string  `json:"description"`
	} `json:"oneOf"`
	Enum []string `json:"enum"`
}

// parseAskQuestion accepts only agy's single-choice ask_question form. Any
// other shape (multi-select, free fields, unknown keys) returns false.
func parseAskQuestion(mode string, schema json.RawMessage) ([]nativeQuestion, bool) {
	if mode != "" && mode != "form" {
		return nil, false
	}
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil || len(s.Properties) == 0 {
		return nil, false
	}
	byN := map[int]*nativeQuestion{}
	others := map[int]bool{}
	for key, raw := range s.Properties {
		m := askQuestionKey.FindStringSubmatch(key)
		if m == nil {
			return nil, false
		}
		n, _ := strconv.Atoi(m[1])
		var f elicitField
		if json.Unmarshal(raw, &f) != nil || f.Type != "string" {
			return nil, false
		}
		if m[2] != "" {
			if len(f.OneOf) > 0 || len(f.Enum) > 0 {
				return nil, false
			}
			others[n] = true
			continue
		}
		q := &nativeQuestion{n: n, key: key, text: strings.TrimSpace(f.Title)}
		if d := strings.TrimSpace(f.Description); d != "" {
			q.text = strings.TrimSpace(q.text + "\n\n" + d)
		}
		switch {
		case len(f.OneOf) > 0 && len(f.Enum) == 0:
			for _, o := range f.OneOf {
				if o.Const == nil {
					return nil, false
				}
				label := strings.TrimSpace(o.Title)
				if label == "" {
					label = strings.TrimSpace(*o.Const)
				}
				q.options = append(q.options, piruntime.ACPQuestionOption{Label: bound(label, 200), Description: bound(strings.TrimSpace(o.Description), 600)})
				q.values = append(q.values, *o.Const)
			}
		case len(f.Enum) > 0 && len(f.OneOf) == 0:
			for _, v := range f.Enum {
				q.options = append(q.options, piruntime.ACPQuestionOption{Label: bound(strings.TrimSpace(v), 200)})
				q.values = append(q.values, v)
			}
		default:
			return nil, false
		}
		if q.text == "" || !askableOptions(q.options) {
			return nil, false
		}
		q.text = bound(q.text, 1200)
		byN[n] = q
	}
	if len(byN) == 0 || len(byN) > maxNativeQuestions {
		return nil, false
	}
	out := make([]nativeQuestion, 0, len(byN))
	for n := range others {
		if byN[n] == nil {
			return nil, false
		}
		byN[n].other = true
	}
	for _, q := range byN {
		out = append(out, *q)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].n < out[j].n })
	return out, true
}

// askableOptions mirrors the engine's question shape: 2–6 unique labels.
func askableOptions(options []piruntime.ACPQuestionOption) bool {
	if len(options) < 2 || len(options) > 6 {
		return false
	}
	seen := map[string]bool{}
	for _, o := range options {
		key := strings.ToLower(o.Label)
		if o.Label == "" || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// liveTurn returns the live turn context, or nil when no turn is running.
func (b *bridge) liveTurn() context.Context {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active || b.turnCtx == nil || b.turnCtx.Err() != nil {
		return nil
	}
	return b.turnCtx
}

// ask serializes native questions (the engine holds one pending question per
// Run) and gives each a Run-unique call ID.
func (b *bridge) ask(ctx context.Context, q piruntime.ACPQuestion) (piruntime.ACPAnswer, error) {
	b.askMu.Lock()
	defer b.askMu.Unlock()
	b.mu.Lock()
	if ctx.Err() != nil || ctx != b.turnCtx {
		b.mu.Unlock()
		return piruntime.ACPAnswer{}, context.Canceled
	}
	b.asking = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if ctx == b.turnCtx {
			b.asking, b.lastProgress = false, time.Now()
		}
		b.mu.Unlock()
	}()
	b.asked++
	return b.cfg.ACPAsk(ctx, fmt.Sprintf("agy-question-%d", b.asked), q)
}

func (b *bridge) elicit(params json.RawMessage) any {
	cancel := map[string]any{"action": "cancel"}
	var p struct {
		SessionID       string          `json:"sessionId"`
		Mode            string          `json:"mode"`
		RequestedSchema json.RawMessage `json:"requestedSchema"`
	}
	if json.Unmarshal(params, &p) != nil || !b.matchesSession(p.SessionID) || !b.asksUser() {
		return cancel
	}
	ctx := b.liveTurn()
	if ctx == nil {
		return cancel
	}
	questions, ok := parseAskQuestion(p.Mode, p.RequestedSchema)
	if !ok {
		return map[string]any{"action": "decline"} // unsupported shape: agy asks in chat
	}
	content := map[string]any{}
	for _, q := range questions {
		a, err := b.ask(ctx, piruntime.ACPQuestion{Question: q.text, Options: q.options})
		switch {
		case err != nil || a.Cancelled:
			return cancel
		case a.Choice >= 0 && a.Choice < len(q.values):
			content[q.key] = q.values[a.Choice]
		case a.Text != "" && q.other:
			content[q.key+"_other"] = a.Text
		default:
			return cancel // a custom answer this field cannot carry
		}
	}
	if ctx.Err() != nil {
		return cancel
	}
	return map[string]any{"action": "accept", "content": content}
}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// interaction answers an `interaction_` choice with the user's pick. It
// never falls back to allow_once: these options are answers, not approvals.
func (b *bridge) interaction(ctx context.Context, title string, options []permissionOption) any {
	cancelled := map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
	if !b.asksUser() {
		return cancelled
	}
	q := piruntime.ACPQuestion{Question: bound(strings.TrimSpace(title), 1200)}
	if q.Question == "" {
		q.Question = "Choose an option."
	}
	for _, o := range options {
		label := strings.TrimSpace(o.Name)
		if label == "" {
			label = strings.TrimSpace(o.OptionID)
		}
		if o.OptionID == "" {
			return cancelled
		}
		q.Options = append(q.Options, piruntime.ACPQuestionOption{Label: bound(label, 200)})
	}
	if !askableOptions(q.Options) {
		return cancelled
	}
	a, err := b.ask(ctx, q)
	if err != nil || a.Cancelled || a.Choice < 0 || a.Choice >= len(options) || ctx.Err() != nil {
		return cancelled
	}
	return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": options[a.Choice].OptionID}}
}
