package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func (s *Server) builtinPermission(run permissions.Run, tool string, input json.RawMessage) (string, string, string, error) {
	return s.builtinPermissionContext(context.Background(), run, tool, input)
}
func (s *Server) builtinPermissionContext(ctx context.Context, run permissions.Run, tool string, input json.RawMessage) (string, string, string, error) {
	if s.store != nil {
		project, err := s.runtimeProject(ctx, run.ProjectID)
		if err != nil {
			return "", "", "", err
		}
		if core.IsDirectorylessProject(project) {
			return "", "", "", store.ErrDirectoryRequired
		}
	}
	if strings.HasPrefix(tool, "mcp__") {
		parts := strings.SplitN(strings.TrimPrefix(tool, "mcp__"), "__", 2)
		if len(parts) != 2 || parts[1] == "" || !json.Valid(input) {
			return "", "", "", errors.New("invalid MCP tool")
		}
		for _, id := range run.MCPServers {
			if parts[0] == id {
				if names, limited := run.MCPAllowedTools[id]; limited && !slices.Contains(names, parts[1]) {
					return "", "", "", errors.New("MCP tool is not enabled in this run's trusted snapshot")
				}
				digest := sha256.Sum256(input)
				return "mcp_execute", "MCP " + id + " / " + permissions.SafeText(parts[1], 256), fmt.Sprintf("MCP tool uses configured host/network access; input SHA256 %x. Not an OS sandbox.", digest[:]), nil
			}
		}
		return "", "", "", errors.New("MCP server is not enabled in this run's trusted snapshot")
	}
	// Native Pi MCP resource tools and tool_search (deferred servers). Read-only
	// toward servers, but still gated: only Runs with an MCP allowlist, and a
	// named server must be in it (control.ts enforces the same).
	if tool == "list_mcp_resources" || tool == "list_mcp_resource_templates" || tool == "read_mcp_resource" || tool == "tool_search" {
		var args struct {
			Server string `json:"server"`
			URI    string `json:"uri"`
			Query  string `json:"query"`
		}
		if len(run.MCPServers) == 0 {
			return "", "", "", errors.New("no MCP server is enabled in this run's trusted snapshot")
		}
		if json.Unmarshal(input, &args) != nil {
			return "", "", "", errors.New("invalid MCP tool input")
		}
		known := args.Server == ""
		for _, id := range run.MCPServers {
			known = known || id == args.Server
		}
		if !known {
			return "", "", "", errors.New("MCP server is not enabled in this run's trusted snapshot")
		}
		if tool == "tool_search" {
			return "mcp_execute", "MCP tool search: " + permissions.SafeText(args.Query, 256), "Loads declarations of already-enabled MCP tools; each loaded tool call is authorized separately.", nil
		}
		target := args.Server
		if _, limited := run.MCPAllowedTools[target]; limited || (target == "" && len(run.MCPAllowedTools) > 0) {
			return "", "", "", errors.New("select an unrestricted MCP server for resource access")
		}
		if target == "" {
			target = strings.Join(run.MCPServers, ", ")
		}
		return "mcp_execute", "MCP " + permissions.SafeText(target, 512) + " / " + tool + " " + permissions.SafeText(args.URI, 1024), "Read-only MCP resource access through the configured server (host/network access). Not an OS sandbox.", nil
	}
	var args struct {
		Path    string `json:"path"`
		Command string `json:"command"`
	}
	if json.Unmarshal(input, &args) != nil {
		return "", "", "", errors.New("invalid tool input")
	}
	digest := sha256.Sum256(input)
	switch tool {
	case "read", "edit", "write":
		path := args.Path
		if filepath.IsAbs(path) {
			rel, err := filepath.Rel(run.Root, path)
			if err != nil {
				return "", "", "", err
			}
			path = rel
		}
		if tool != "read" && instructionFile(path) {
			return "", "", "", errors.New("runtime instruction files are immutable; user-managed changes apply to later runs")
		}
		if err := s.allowedFile(run.Root, path); err != nil {
			return "", "", "", err
		}
		// Reject a root that was replaced by a link after task registration.
		if st, err := os.Lstat(run.Root); err != nil || st.Mode()&os.ModeSymlink != 0 {
			return "", "", "", errors.New("project root changed")
		}
		capability := "file_read"
		if tool != "read" {
			capability = "file_write"
		}
		return capability, filepath.Join(run.Root, path), fmt.Sprintf("%s file; input SHA256 %x. Project permission settings apply.", tool, digest[:]), nil
	case "bash", "powershell":
		return "shell", args.Command, "Shell commands use your OS account and may access files and network outside the project. Not an OS sandbox.", nil
	default:
		return "", "", "", fmt.Errorf("unrecognized native tool %q blocked", tool)
	}
}

func instructionFile(path string) bool {
	switch strings.ToLower(filepath.Base(filepath.Clean(path))) {
	case "agents.md", "agents.override.md", "system.md", "append_system.md", "claude.md", "skill.md":
		return true
	}
	return false
}
