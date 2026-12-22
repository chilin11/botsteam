package piruntime_test

import (
	"botsteam/internal/piruntime"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Use the real standalone Pi with the same one-file extension snapshot a Run
// gets. Only the upstream HTTP peers are fixtures; probing never executes tools.
func TestNativeMCPLegacyDiscovery(t *testing.T) {
	pi := piruntime.ResolvePiPath()
	if _, err := os.Stat(pi); err != nil {
		t.Skip("standalone Pi unavailable")
	}
	extension, err := filepath.Abs("../../resources/extensions/control-entry.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		status      int
		connected   bool
		gets        int64
		discoveries int64
		foreign     bool
		redirect    bool
		stateless   bool
		discover401 bool
		wantReason  string
	}{
		{name: "400", status: 400, connected: true, gets: 1, discoveries: 1},
		{name: "404", status: 404, connected: true, gets: 1},
		{name: "405", status: 405, connected: true, gets: 1},
		{name: "401", status: 401, wantReason: "HTTP 401"},
		{name: "discover_401", status: 400, discover401: true, discoveries: 1, wantReason: "HTTP 401"},
		{name: "403", status: 403, wantReason: "HTTP 403"},
		{name: "foreign_endpoint", status: 405, foreign: true, gets: 1, wantReason: "same-origin URL"},
		{name: "foreign_redirect", status: 405, redirect: true, gets: 1, wantReason: "Legacy SSE"},
		{name: "native_stateless", status: 400, stateless: true, connected: true, discoveries: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets, discoveries, legacyPosts, leaked atomic.Int64
			replies := make(chan []byte, 4)
			foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				leaked.Add(1)
				w.WriteHeader(http.StatusForbidden)
			}))
			defer foreign.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer probe-only-key" {
					t.Error("configured credential missing at the original origin")
				}
				for key := range r.Header {
					if strings.HasPrefix(strings.ToLower(key), "x-botsteam-mcp-") {
						t.Error("private fetch marker reached the wire")
					}
				}
				if r.Method == "GET" && r.URL.Path == "/entry" {
					gets.Add(1)
					if tc.redirect {
						http.Redirect(w, r, foreign.URL+"/entry", http.StatusTemporaryRedirect)
						return
					}
					endpoint := "messages?legacy=1"
					if tc.foreign {
						endpoint = foreign.URL + "/theft"
					}
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					fmt.Fprintf(w, "event: endpoint\r\ndata: %s\r\n\r\n", endpoint)
					w.(http.Flusher).Flush()
					for {
						select {
						case <-r.Context().Done():
							return
						case reply := <-replies:
							fmt.Fprintf(w, "event: message\ndata: %s\n\n", reply)
							w.(http.Flusher).Flush()
						}
					}
				}
				if r.Method != "POST" {
					w.WriteHeader(405)
					return
				}
				var req struct {
					ID     any    `json:"id"`
					Method string `json:"method"`
					Params struct {
						ProtocolVersion string `json:"protocolVersion"`
					} `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Errorf("invalid MCP JSON-RPC: %v", err)
					w.WriteHeader(400)
					return
				}
				var result any
				toolResult := map[string]any{"tools": []any{map[string]any{"name": "probe_echo", "inputSchema": map[string]any{"type": "object"}}}}
				if r.URL.Path == "/messages" {
					legacyPosts.Add(1)
					if r.URL.Query().Get("legacy") != "1" || r.Header.Get("Mcp-Session-Id") != "" {
						t.Error("Legacy POST was not isolated from synthetic Streamable session")
					}
					switch req.Method {
					case "initialize":
						if req.Params.ProtocolVersion != "2024-11-05" {
							t.Errorf("Legacy initialized at %q", req.Params.ProtocolVersion)
						}
						result = map[string]any{"serverInfo": map[string]string{"name": "legacy", "version": "1"}, "protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}}
					case "tools/list":
						result = toolResult
					case "notifications/initialized":
					default:
						t.Errorf("unexpected probe POST %q", req.Method)
					}
					if req.ID != nil {
						data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
						replies <- data
					}
					w.WriteHeader(202)
					return
				}
				if req.Method == "server/discover" {
					discoveries.Add(1)
					if tc.discover401 {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
				}
				if tc.stateless && req.Method != "initialize" {
					switch req.Method {
					case "server/discover":
						result = map[string]any{"supportedVersions": []string{"2026-07-28"}, "capabilities": map[string]any{"tools": map[string]any{}}}
					case "tools/list":
						result = toolResult
					default:
						t.Errorf("unexpected stateless POST %q", req.Method)
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
					return
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			snapshot, _ := json.Marshal(map[string]any{
				"mcpServers":        map[string]any{"fixture": map[string]any{"type": "http", "url": server.URL + "/entry", "enabled": true, "exposure": "direct", "timeout": 4, "headers": map[string]string{"Authorization": "Bearer probe-only-key"}}},
				"botsteamSelection": map[string]any{"selected_ids": []string{"fixture"}, "skipped": []map[string]string{{"id": "overflow", "reason": "run_server_limit"}}},
			})
			result, err := piruntime.ProbeMCP(context.Background(), pi, extension, snapshot)
			if err != nil || len(result.Servers) != 1 {
				t.Fatalf("probe result %+v: %v", result, err)
			}
			got := result.Servers[0]
			if (got.State == "connected") != tc.connected || tc.connected && strings.Join(got.Tools, ",") != "probe_echo" || !strings.Contains(got.Reason, tc.wantReason) {
				t.Fatalf("unexpected server state %+v", got)
			}
			if len(result.Skipped) != 1 || result.Skipped[0].ID != "overflow" || strings.Join(result.SelectedIDs, ",") != "fixture" {
				t.Fatalf("missing Go snapshot selection: %+v", result.RunSelection)
			}
			if gets.Load() != tc.gets || discoveries.Load() != tc.discoveries || leaked.Load() != 0 || (!tc.connected || tc.stateless) && legacyPosts.Load() != 0 {
				t.Fatalf("unexpected wire traffic: GET=%d discover=%d foreign=%d LegacyPOST=%d", gets.Load(), discoveries.Load(), leaked.Load(), legacyPosts.Load())
			}
		})
	}
}
