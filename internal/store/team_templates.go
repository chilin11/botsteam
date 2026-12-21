package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
)

// ExplorerTemplate is opt-in portable JSON for the normal preview/import flow.
const ExplorerTemplate = `{
  "format":"botsteam.team", "version":1,
  "roles":[{"name":"Explorer","role":"explorer","task_level":"junior","avatar":"🔎",
    "instructions":"Only accept read_only=true exploration on Pi or controlled SSH MCP, never local ACP. Otherwise stop. Use only read, ls, find and grep for workspace inspection. No writes, shell, plugins, external analyzers or delegation. Return only paths, line numbers, call chains and unverified items. The implementer must personally read the source before making changes.",
    "tool_capabilities":["files"]}]
}`

const TeamTemplateMaxBytes = 256 * 1024

// TeamTemplate is a BotsTeam-only portable description, never a runtime configuration.
type TeamTemplate struct {
	Format  string             `json:"format"`
	Version int                `json:"version"`
	Roles   []TeamTemplateRole `json:"roles"`
}
type TeamTemplateRole struct {
	Name             string   `json:"name"`
	Role             string   `json:"role"`
	TaskLevel        string   `json:"task_level"`
	Avatar           string   `json:"avatar"`
	Instructions     string   `json:"instructions"`
	ToolCapabilities []string `json:"tool_capabilities"`
}
type TeamTemplateDefaults struct {
	ProviderID       string `json:"provider_id"`
	ModelID          string `json:"model_id"`
	ThinkingLevel    string `json:"thinking_level"`
	AutoCompact      bool   `json:"auto_compact"`
	CompactThreshold int    `json:"compact_threshold"`
}

var ErrTeamTemplateConflict = errors.New("team template name conflict")
var ErrTeamTemplateLeader = errors.New("local Coordinator configuration is unavailable")
var templateRolePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

// DecodeTeamTemplate is shared by preview and import. Reject duplicate keys too:
// encoding/json's usual last-key-wins and case-insensitive field matching are not a format contract.
func DecodeTeamTemplate(data []byte) (*TeamTemplate, error) {
	if len(data) > TeamTemplateMaxBytes || !utf8.Valid(data) {
		return nil, errors.New("template must be UTF-8 JSON, at most 256 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := templateJSONValue(dec, 0); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("expected one JSON document")
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if err := templateFields(root, "format", "version", "roles"); err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(root["roles"], &rows); err != nil {
		return nil, err
	}
	for _, raw := range rows {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		if err := templateFields(fields, "name", "role", "task_level", "avatar", "instructions", "tool_capabilities"); err != nil {
			return nil, err
		}
	}
	var t TeamTemplate
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, err
	}
	if err := ValidateTeamTemplate(&t); err != nil {
		return nil, err
	}
	return &t, nil
}
func templateFields(fields map[string]json.RawMessage, keys ...string) error {
	if len(fields) != len(keys) {
		return errors.New("unexpected or missing template fields")
	}
	for _, key := range keys {
		value, ok := fields[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("required non-null field: %s", key)
		}
	}
	return nil
}
func templateJSONValue(dec *json.Decoder, depth int) error {
	if depth > 8 {
		return errors.New("template nesting too deep")
	}
	token, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return errors.New("duplicate or invalid JSON key")
			}
			seen[name] = true
			if err := templateJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for dec.More() {
			if err := templateJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid JSON delimiter")
	}
	_, err = dec.Token()
	return err
}
func ValidateTeamTemplate(t *TeamTemplate) error {
	if t == nil || t.Format != "botsteam.team" || t.Version != 1 {
		return errors.New("expected botsteam.team version 1")
	}
	if len(t.Roles) < 1 || len(t.Roles) > 32 {
		return errors.New("template requires 1–32 roles")
	}
	seen := map[string]bool{}
	for i, r := range t.Roles {
		if r.Name == "" || len(r.Name) > 128 || strings.TrimSpace(r.Name) != r.Name || strings.IndexFunc(r.Name, unicode.IsControl) >= 0 {
			return fmt.Errorf("role %d: invalid name (1–128 UTF-8 bytes, no surrounding whitespace or controls)", i+1)
		}
		key := strings.ToLower(r.Name)
		if seen[key] {
			return fmt.Errorf("%w: %s", ErrTeamTemplateConflict, r.Name)
		}
		seen[key] = true
		if !templateRolePattern.MatchString(r.Role) || r.Role == "leader" {
			return fmt.Errorf("role %d: invalid duty; the Coordinator cannot be imported", i+1)
		}
		switch r.TaskLevel {
		case "principal", "senior", "mid", "junior":
		default:
			return fmt.Errorf("role %d: invalid task_level", i+1)
		}
		if len(r.Avatar) > 256 || len(r.Instructions) > 32768 || strings.ContainsRune(r.Instructions, 0) {
			return fmt.Errorf("role %d: avatar/instructions too long or invalid", i+1)
		}
		if r.ToolCapabilities == nil {
			return errors.New("tool_capabilities must be an explicit array")
		}
		if err := core.ValidateToolCapabilities(r.ToolCapabilities); err != nil {
			return err
		}
	}
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if len(data) > TeamTemplateMaxBytes {
		return errors.New("template exceeds 256 KiB")
	}
	return nil
}

type TemplateThinking func(provider, model, level string) string

// Both methods check the same snapshot rules; import checks again within its write transaction.
func (s *Store) PreviewTeamTemplate(ctx context.Context, t *TeamTemplate, resolve TemplateThinking) (*TeamTemplateDefaults, error) {
	if err := ValidateTeamTemplate(t); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return templateDefaults(ctx, tx, t, resolve)
}
func templateDefaults(ctx context.Context, tx *sql.Tx, t *TeamTemplate, resolve TemplateThinking) (*TeamTemplateDefaults, error) {
	var d TeamTemplateDefaults
	err := tx.QueryRowContext(ctx, `SELECT provider_id, model_id, thinking_level, auto_compact, compact_threshold FROM employees WHERE id = 'bot_leader'`).Scan(&d.ProviderID, &d.ModelID, &d.ThinkingLevel, &d.AutoCompact, &d.CompactThreshold)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTeamTemplateLeader
	}
	if err != nil {
		return nil, err
	}
	if resolve != nil {
		d.ThinkingLevel = resolve(d.ProviderID, d.ModelID, d.ThinkingLevel)
	}
	if d.CompactThreshold <= 0 {
		d.CompactThreshold = 75
	}
	rows, err := tx.QueryContext(ctx, `SELECT name FROM employees`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, role := range t.Roles {
		if names[strings.ToLower(role.Name)] {
			return nil, fmt.Errorf("%w: %s (entire batch rejected)", ErrTeamTemplateConflict, role.Name)
		}
	}
	return &d, nil
}
func (s *Store) ImportTeamTemplate(ctx context.Context, t *TeamTemplate, resolve TemplateThinking) ([]core.Employee, error) {
	if err := ValidateTeamTemplate(t); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	defaults, err := templateDefaults(ctx, tx, t, resolve)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	employees := make([]core.Employee, 0, len(t.Roles))
	for _, r := range t.Roles {
		e := core.Employee{ID: core.NewID("bot"), Name: r.Name, Role: r.Role, TaskLevel: r.TaskLevel, Avatar: r.Avatar, Instructions: r.Instructions, ToolCapabilities: r.ToolCapabilities, ProviderID: defaults.ProviderID, ModelID: defaults.ModelID, ThinkingLevel: defaults.ThinkingLevel, AutoCompact: defaults.AutoCompact, CompactThreshold: defaults.CompactThreshold, CreatedAt: now, UpdatedAt: now}
		if e.Avatar == "" {
			e.Avatar = "🤖"
		}
		caps, _ := json.Marshal(e.ToolCapabilities)
		_, err := tx.ExecContext(ctx, `INSERT INTO employees (id, name, role, avatar, task_level, provider_id, model_id, thinking_level, instructions, auto_compact, compact_threshold, created_at, updated_at, tool_capabilities) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, e.ID, e.Name, e.Role, e.Avatar, e.TaskLevel, e.ProviderID, e.ModelID, e.ThinkingLevel, e.Instructions, e.AutoCompact, e.CompactThreshold, e.CreatedAt, e.UpdatedAt, string(caps))
		if err != nil {
			return nil, err
		}
		employees = append(employees, e)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return employees, nil
}
