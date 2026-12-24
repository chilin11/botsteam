package acp

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const minACPQuotaVersion = "1.5.31"

var quotaCommandUnavailable = QuotaError{"unavailable", "acp_usage_unavailable", "Antigravity did not advertise the /usage command. No prompt was sent."}

func (h *Manager) canRetryQuotaViaACP(cached *QuotaSnapshot, version string) bool {
	if cached == nil || cached.LastViaACP || !h.ManagedQuota() || !versionAtLeast(version, minACPQuotaVersion) {
		return false
	}
	reason := cached.ReasonCode
	if cached.LastError != nil {
		reason = cached.LastError.ReasonCode
	}
	switch reason {
	case quotaNetwork.ReasonCode, quotaTimedOut.ReasonCode, quotaUnreadable.ReasonCode, quotaFailed.ReasonCode:
		return true
	}
	return false
}

// The reader may deliver command lists before session/new returns. Keep the
// latest list only; never interpret a message or a different session as consent.
type quotaUpdates struct {
	mu                              sync.Mutex
	wake                            chan struct{}
	session, advertisedFor          string
	available, collecting, overflow bool
	text                            strings.Builder
}

func (q *quotaUpdates) handle(method string, raw json.RawMessage, reply func(any, *RPCError)) {
	if method != "session/update" {
		reply(nil, &RPCError{Code: -32601, Message: "not supported during quota checks"})
		return
	}
	var msg struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind     string                  `json:"sessionUpdate"`
			Commands []struct{ Name string } `json:"availableCommands"`
			Content  json.RawMessage         `json:"content"`
		} `json:"update"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.SessionID == "" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.session != "" && msg.SessionID != q.session {
		return
	}
	switch msg.Update.Kind {
	case "available_commands_update":
		q.advertisedFor, q.available = msg.SessionID, false
		for _, c := range msg.Update.Commands {
			if c.Name == "usage" {
				q.available = true
				break
			}
		}
		select {
		case q.wake <- struct{}{}:
		default:
		}
	case "agent_message_chunk":
		var content struct{ Type, Text string }
		if !q.collecting || q.overflow || json.Unmarshal(msg.Update.Content, &content) != nil || content.Type != "text" {
			return
		}
		if len(content.Text) > quotaStdoutMax-q.text.Len() {
			q.overflow = true
			return
		}
		q.text.WriteString(content.Text)
	}
}

func (q *quotaUpdates) begin(ctx context.Context, id string, done <-chan struct{}) bool {
	wait, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		q.mu.Lock()
		q.session = id
		if q.advertisedFor == id {
			allowed := q.available && wait.Err() == nil
			q.collecting = allowed
			q.mu.Unlock()
			return allowed
		}
		q.mu.Unlock()
		select {
		case <-q.wake:
		case <-wait.Done():
			return false
		case <-done:
			return false
		}
	}
}

func quotaACPFailure(err error) (*QuotaError, error) {
	switch {
	case errors.Is(err, ErrSuspended), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return nil, err
	case authRequired(err):
		return &quotaSignedOut, nil
	default:
		return &quotaFailed, nil
	}
}

func (h *Manager) probeACPQuota(ctx context.Context) (groups []QuotaGroup, failure *QuotaError, err error) {
	updates := &quotaUpdates{wake: make(chan struct{}, 1)}
	p, err := h.startMode(ctx, "", updates.handle, startOptions{quota: true})
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if stopErr := p.stop(); stopErr != nil {
			groups, failure, err = nil, nil, errors.Join(stopErr, err)
		}
	}()
	if !versionAtLeast(p.version, minACPQuotaVersion) {
		return nil, &quotaCommandUnavailable, nil
	}
	var session newSessionResult
	if err = p.conn.Call(ctx, "session/new", map[string]any{"cwd": p.tmp, "mcpServers": []any{}}, &session); err != nil {
		failure, err = quotaACPFailure(err)
		return nil, failure, err
	}
	id := session.SessionID
	if !safeSessionID.MatchString(id) {
		return nil, &quotaFailed, nil
	}
	if p.close {
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = p.conn.Call(cleanup, "session/close", map[string]string{"sessionId": id}, nil)
		}()
	}
	if !updates.begin(ctx, id, p.conn.done) {
		return nil, &quotaCommandUnavailable, nil
	}
	var result struct {
		StopReason string `json:"stopReason"`
	}
	params := map[string]any{"sessionId": id, "prompt": []map[string]string{{"type": "text", "text": "/usage"}}}
	if err = p.conn.Call(ctx, "session/prompt", params, &result); err != nil {
		failure, err = quotaACPFailure(err)
		return nil, failure, err
	}
	updates.mu.Lock()
	updates.collecting = false
	raw, overflow := updates.text.String(), updates.overflow
	updates.mu.Unlock()
	if result.StopReason != "end_turn" || overflow {
		return nil, &quotaUnreadable, nil
	}
	groups = parseACPQuota(raw)
	if len(groups) == 0 {
		return nil, &quotaUnreadable, nil
	}
	return groups, nil, nil
}

var acpQuotaLine = regexp.MustCompile(`(?i)^[-*] (Five Hour|Weekly) Limit Remaining:\s*(?:([0-9]{1,3}(?:\.[0-9]+)?)%|(disabled|paused))(?: \(resets (\d{4}-\d\d-\d\d \d\d:\d\d)(?: ([^()]{1,64}))?\))?$`)

var acpQuotaOffset = regexp.MustCompile(`^(?:(?:UTC|GMT))?([+-])(\d{1,2})(?::?(\d{2}))?$`)

// parseACPQuotaReset parses agy's reset timestamp. An invalid calendar date
// rejects the report; an unrecognized zone omits only resets_at.
func parseACPQuotaReset(stamp, tz string) (*time.Time, bool) {
	if _, err := time.Parse("2006-01-02 15:04", stamp); err != nil {
		return nil, false
	}
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return nil, true
	}
	var loc *time.Location
	requireZoneMatch := false
	switch strings.ToUpper(tz) {
	case "UTC", "GMT", "Z":
		loc = time.UTC
	default:
		if m := acpQuotaOffset.FindStringSubmatch(strings.ToUpper(tz)); m != nil {
			hours, _ := strconv.Atoi(m[2])
			mins := 0
			if m[3] != "" {
				mins, _ = strconv.Atoi(m[3])
			}
			if hours > 14 || mins > 59 || (hours == 14 && mins > 0) {
				return nil, true
			}
			offset := (hours*60 + mins) * 60
			if m[1] == "-" {
				offset = -offset
			}
			loc = time.FixedZone("", offset)
		} else {
			// agy may use the host's zone abbreviation. Go parses an unknown
			// abbreviation as offset zero, so verify the zone before showing a time.
			loc = time.Local
			requireZoneMatch = true
		}
	}
	reset, err := time.ParseInLocation("2006-01-02 15:04", stamp, loc)
	if err != nil {
		return nil, false
	}
	if requireZoneMatch {
		if zone, _ := reset.Zone(); zone != tz {
			return nil, true
		}
	}
	if reset.Unix() <= 0 {
		return nil, true
	}
	utc := reset.UTC()
	return &utc, true
}

// Only project known quota rows. Session context and token counters also
// contain percentages and must never be mistaken for subscription quota.
func parseACPQuota(text string) []QuotaGroup {
	var groups []QuotaGroup
	var group *QuotaGroup
	var family string
	inQuota := false
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			if inQuota {
				break
			}
			inQuota = line == "### Quota"
			continue
		}
		if !inQuota {
			continue
		}
		line = strings.ReplaceAll(line, "**", "")
		match := acpQuotaLine.FindStringSubmatch(line)
		if match == nil {
			if line == "" {
				continue
			}
			group = nil
			var name string
			heading := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(line, "- "), "* "), ":")
			switch strings.ToLower(heading) {
			case "gemini models":
				family, name = "gemini", "Gemini Models"
			case "claude and gpt models":
				family, name = "3p", "Claude and GPT models"
			case "all models":
				family, name = "all", "All Models"
			default:
				continue
			}
			if seen[family] {
				return nil
			}
			seen[family] = true
			groups = append(groups, QuotaGroup{Name: name})
			group = &groups[len(groups)-1]
			continue
		}
		if group == nil {
			continue
		}
		bucket := QuotaBucket{Window: "5h", WindowMins: 300, Disabled: match[3] != ""}
		if !bucket.Disabled {
			percent, err := strconv.ParseFloat(match[2], 64)
			if err != nil || percent > 100 {
				return nil
			}
			bucket.RemainingPercent = percent
		}
		if strings.EqualFold(match[1], "Weekly") {
			bucket.Window, bucket.WindowMins = "weekly", 7*24*60
		}
		bucket.ID = family + "-" + bucket.Window
		if seen[bucket.ID] {
			return nil
		}
		seen[bucket.ID] = true
		if match[4] != "" {
			reset, ok := parseACPQuotaReset(match[4], match[5])
			if !ok {
				return nil
			}
			if !bucket.Disabled {
				bucket.ResetsAt = reset
			}
		}
		if bucket.Window == "5h" {
			group.Buckets = append([]QuotaBucket{bucket}, group.Buckets...)
		} else {
			group.Buckets = append(group.Buckets, bucket)
		}
	}
	for _, g := range groups {
		if len(g.Buckets) == 0 {
			return nil
		}
	}
	return groups
}
