package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const hostShellHint = `Use the native shell for everyday commands. Only use botsteam-host-shell HostShell when account isolation blocks keychain codesign, disk images or nested sandbox tests.
HostShell runs outside isolation and follows the normal shell permission policy. Never include secrets or retry a denial.`

func (b *bridge) memberHint() string {
	if b.cfg.Env["BOTSTEAM_REVIEW_ONLY"] == "1" {
		return "Read-only review: botsteam-tools provides task_result, task_history, memory_list, memory_search, skill_list and skill_read. Use only supplied read tools, never commands or writes."
	}
	return memberToolsHint
}

// memberToolsHint is fixed for non-review runs.
// The usage rules are the shared "Memory, history and skills" policy in the
// system prompt (identical for Pi); this only names where the tools live.
const memberToolsHint = `The BotsTeam knowledge tools named in the memory, history and skills policy (memory_list, memory_search, memory_save, memory_forget, skill_list, skill_read, skill_save, task_history) are this Run's botsteam-tools MCP tools: the same memory store and rules as a Pi Bot's. Use memory_list for the directory and memory_search for snippets or full pages. "Memory reference data" appended to a message comes from that same store. task_result is an optional lookup of a saved result: declared upstream deliveries already arrive in full in the assignment; no lookup or acknowledgement is required.`

// Project MCP servers are handed to agy as-is (user decision): BotsTeam does
// not ask, filter tools or arbitrate agy's own permission prompts. agy 1.5.x
// accepts only stdio servers over ACP, so HTTP servers go through this
// binary's stdio relay. A stdio server's cwd and the user's real HOME are
// applied by this binary's exec helper: agy itself runs with the isolated
// account HOME and inside the account sandbox, which the servers inherit.
const (
	mcpLazyCommand  = "mcp-lazy-stdio"
	mcpCatalogEnv   = "BOTSTEAM_MCP_CATALOG"
	mcpExecCommand  = "mcp-exec"
	mcpHTTPCommand  = "mcp-http-stdio"
	mcpHTTPURLEnv   = "BOTSTEAM_MCP_URL"
	mcpHTTPHeadsEnv = "BOTSTEAM_MCP_HEADERS"
	maxProjectMCP   = 32
)

type projectMCPEntry struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	Cwd     string            `json:"cwd"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// projectMCPServers converts the Go-owned project MCP snapshot (the same one a
// Pi Run gets) into ACP stdio entries. Invalid entries are skipped, never
// guessed; reserved botsteam-* names stay BotsTeam's own.
func projectMCPServers(snapshot json.RawMessage) []stdioMCPServer {
	if len(snapshot) == 0 {
		return nil
	}
	var s struct {
		Servers  map[string]projectMCPEntry `json:"mcpServers"`
		Catalogs map[string]json.RawMessage `json:"botsteamCatalogs"`
	}
	if json.Unmarshal(snapshot, &s) != nil || len(s.Servers) == 0 {
		return nil
	}
	helper, err := os.Executable()
	if err != nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	ids := make([]string, 0, len(s.Servers))
	for id := range s.Servers {
		ids = append(ids, id)
	}
	sort.Strings(ids) // stable order: same config, same system prompt
	out := []stdioMCPServer{}
	for _, id := range ids {
		e := s.Servers[id]
		if id == "" || strings.HasPrefix(strings.ToLower(id), "botsteam") || len(out) >= maxProjectMCP {
			continue
		}
		switch e.Type {
		case "stdio":
			if e.Command == "" || (e.Cwd != "" && !filepath.IsAbs(e.Cwd)) {
				continue
			}
			env := mcpEnvList(e.Env)
			// The user's HOME and BotsTeam's PATH, as a Pi Run's MCP gets; agy's
			// own HOME is the isolated account and its env is not guaranteed.
			if _, set := e.Env["HOME"]; !set && home != "" {
				env = append(env, mcpEnv{Name: "HOME", Value: home})
			}
			if _, set := e.Env["PATH"]; !set && os.Getenv("PATH") != "" {
				env = append(env, mcpEnv{Name: "PATH", Value: os.Getenv("PATH")})
			}
			args := append([]string{mcpExecCommand, e.Cwd, e.Command}, e.Args...)
			if catalog := s.Catalogs[id]; len(catalog) > 0 {
				args[0] = mcpLazyCommand
				env = append(env, mcpEnv{Name: mcpCatalogEnv, Value: string(catalog)})
			}
			out = append(out, stdioMCPServer{Name: id, Command: helper, Args: args, Env: env})
		case "http":
			if e.URL == "" {
				continue
			}
			headers, _ := json.Marshal(e.Headers)
			// URL and headers travel in the environment, not argv.
			env := []mcpEnv{{Name: mcpHTTPURLEnv, Value: e.URL}, {Name: mcpHTTPHeadsEnv, Value: string(headers)}}
			out = append(out, stdioMCPServer{Name: id, Command: helper, Args: []string{mcpHTTPCommand}, Env: env})
		}
	}
	return out
}

func mcpEnvList(m map[string]string) []mcpEnv {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []mcpEnv{}
	for _, k := range keys {
		out = append(out, mcpEnv{Name: k, Value: m[k]})
	}
	return out
}
