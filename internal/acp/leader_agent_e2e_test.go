package acp_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/sshmcp"
)

const leaderFixtureEnv = "ACPTEST_LEADER_DIR"
const leaderOutcomeEnv = "ACPTEST_LEADER_MEMBER_OUTCOME"
const leaderReviewEnv = "ACPTEST_LEADER_REVIEW"
const reviewFixtureReply = "APPROVE\nRead the delivered manifest."
const workerBrief = "Inspect the file manifest and return your unique receipt."

// Script the model, not the scheduler. agy learns the private MCP endpoint
// solely from its ACP session request and calls it with ordinary MCP JSON-RPC.
func TestACPLeaderAgentProcess(t *testing.T) {
	dir := os.Getenv(leaderFixtureEnv)
	if dir == "" {
		t.Skip("fake agy subprocess")
	}
	outcome := core.TaskStatus(os.Getenv(leaderOutcomeEnv))
	review := os.Getenv(leaderReviewEnv) == "1"
	type obj = map[string]any
	var session, socket, deliverySocket, role, cwd, workerReply string
	out := json.NewEncoder(os.Stdout)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 4096), 8<<20)
	for in.Scan() {
		var m struct {
			ID     json.RawMessage
			Method string
			Params struct {
				CWD        string
				SessionID  string
				MCPServers []struct {
					Name string
					Args []string
				}
				Prompt []struct{ Text string }
			}
		}
		if err := json.Unmarshal(in.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		var result any = obj{}
		switch m.Method {
		case "initialize":
			result = obj{"protocolVersion": 1, "agentInfo": obj{"version": "1.5.20"}, "agentCapabilities": obj{"sessionCapabilities": obj{"resume": obj{}, "close": obj{}}, "_meta": obj{"antigravity": obj{"systemPrompt": obj{"append": true}}}}}
		case "session/new", "session/resume":
			cwd = m.Params.CWD
			for _, server := range m.Params.MCPServers {
				if server.Name == "botsteam-headless-chrome" {
					continue
				}
				if server.Name == sshmcp.MemberServerName && len(server.Args) == 2 && server.Args[0] == "coordinator-mcp-stdio" && deliverySocket == "" {
					deliverySocket = server.Args[1]
					continue
				}
				if server.Name != "botsteam-coordinator" || len(server.Args) != 2 || server.Args[0] != "coordinator-mcp-stdio" || socket != "" {
					t.Fatalf("unexpected MCP server: %+v", server)
				}
				socket = server.Args[1]
			}
			switch {
			case socket == "":
				role, session = "member", "member-session"
			case m.Method == "session/new":
				role, session = "leader", "leader-session"
			default:
				role, session = "resume", m.Params.SessionID
			}
			result = obj{"sessionId": session, "models": obj{"currentModelId": "gemini-b", "availableModels": []obj{{"modelId": "gemini-b", "name": "Gemini B"}}}}
		case "session/prompt":
			if len(m.Params.Prompt) == 0 {
				t.Fatal("empty prompt")
			}
			text := m.Params.Prompt[0].Text
			var message string
			var err error
			switch role {
			case "leader":
				if !strings.Contains(text, "Review the project manifest") {
					err = fmt.Errorf("missing original request")
				} else if review {
					err = fixtureDelegateReview(socket, text)
				} else {
					err = fixtureDelegate(socket)
				}
				message = "Assignment submitted."
			case "member":
				if review && strings.Contains(text, "Inspect the delivered manifest and report its contents") {
					role = "reviewer"
					_, exited := os.Stat(filepath.Join(dir, "member-exited"))
					raw, readErr := os.ReadFile(filepath.Join(cwd, "manifest.txt"))
					if exited != nil || readErr != nil || len(raw) == 0 || !strings.Contains(text, "Read-only task: inspect and report findings only") || !strings.Contains(text, "manifest.txt") || socket != "" {
						err = fmt.Errorf("review did not receive settled file metadata and read-only instructions: exit=%v read=%v", exited, readErr)
					} else {
						err = fixtureReadReviewDelivery(deliverySocket, text, string(raw))
					}
					message = reviewFixtureReply
					break
				}
				if workerReply != "" && regexp.MustCompile(`^supplement_[0-9a-f]{16}\n\nWithin your assigned scope only;`).MatchString(text) {
					message = workerReply
					break
				}
				if !strings.Contains(text, workerBrief) {
					err = fmt.Errorf("missing worker assignment (or missing Leader MCP)")
					break
				}
				if _, err = os.Stat(filepath.Join(dir, "leader-exited")); err != nil {
					err = fmt.Errorf("member prompt before first Leader shutdown: %w", err)
					break
				}
				// Hold the native turn, not an engine lock or artificial run slot.
				if err = os.WriteFile(filepath.Join(dir, "member-started"), nil, 0600); err != nil {
					break
				}
				for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					if _, err = os.Stat(filepath.Join(dir, "release-member")); err == nil {
						break
					}
					if time.Now().After(deadline) {
						break
					}
				}
				message = core.NewID("delivery") // first appears in this subprocess's reply
				if review {
					path := filepath.Join(cwd, "manifest.txt")
					if err = os.WriteFile(path, []byte(message), 0600); err != nil {
						break
					}
					err = out.Encode(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": session, "update": obj{"sessionUpdate": "tool_call", "kind": "edit", "toolCallId": "manifest-write", "status": "completed", "rawInput": obj{"path": path}}}})
					message += longReviewDelivery()
				}
				workerReply = message
			case "resume":
				if outcome == core.TaskCompleted {
					if _, statErr := os.Stat(filepath.Join(dir, "member-exited")); statErr != nil {
						err = fmt.Errorf("Leader resumed before worker shutdown: %w", statErr)
						break
					}
				}
				if session != "leader-session" {
					err = fmt.Errorf("resumed wrong session %q", session)
					break
				}
				if outcome != core.TaskCompleted {
					message, err = fixtureTakeover(socket, text, outcome)
					break
				}
				if review && !strings.Contains(text, "Read the delivered manifest.") {
					err = fmt.Errorf("coordinator resumed without the review delivery")
					break
				}
				// Only the actual prompt (not files or the expected result) supplies
				// the two unpredictable strings the final answer must contain.
				delivery := regexp.MustCompile(`delivery_[0-9a-f]{16}`).FindAllString(text, -1)
				supplement := regexp.MustCompile(`supplement_[0-9a-f]{16}`).FindAllString(text, -1)
				if len(delivery) != 1 || len(supplement) != 1 {
					err = fmt.Errorf("resume prompt: delivery=%q supplements=%v", delivery, supplement)
					break
				}
				message = "Integrated " + delivery[0] + " with " + supplement[0]
			default:
				err = fmt.Errorf("no ACP session")
			}
			if err != nil {
				_ = os.WriteFile(filepath.Join(dir, "fixture-error"), []byte(err.Error()), 0600)
				_ = out.Encode(obj{"jsonrpc": "2.0", "id": m.ID, "error": obj{"code": -32603, "message": err.Error()}})
				continue
			}
			if err = out.Encode(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": session, "update": obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": message}}}}); err != nil {
				t.Fatal(err)
			}
			result = obj{"stopReason": "end_turn"}
		case "session/cancel":
			continue
		case "session/set_model", "session/set_mode", "session/close":
		default:
			t.Fatalf("unexpected ACP method %q", m.Method)
		}
		if m.ID != nil {
			if err := out.Encode(obj{"jsonrpc": "2.0", "id": m.ID, "result": result}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := in.Err(); err != nil {
		t.Fatal(err)
	}
	// EOF is sent by actual bridge shutdown, not by delegation or end_turn.
	if err := os.WriteFile(filepath.Join(dir, role+"-exited"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func fixtureTakeover(socket, text string, outcome core.TaskStatus) (string, error) {
	const prefix = "Delegation update (JSON):\n"
	_, body, found := strings.Cut(text, prefix)
	var update struct {
		Status []struct {
			ID     string          `json:"task_id"`
			Status core.TaskStatus `json:"status"`
		} `json:"delegated_task_statuses"`
		Takeover []struct {
			TaskID string `json:"task_id"`
			Brief  string `json:"brief_including_acceptance"`
		} `json:"leader_takeover_tasks"`
		Control *core.TaskControl `json:"task_control"`
	}
	if !found || json.NewDecoder(strings.NewReader(body)).Decode(&update) != nil || len(update.Status) != 1 || update.Status[0].ID == "" || update.Status[0].Status != outcome {
		return "", fmt.Errorf("missing settled %s child in coordinator update", outcome)
	}
	supplement := regexp.MustCompile(`supplement_[0-9a-f]{16}`).FindString(text)
	if supplement == "" {
		return "", fmt.Errorf("missing queued supplement")
	}
	childID := update.Status[0].ID
	var want string
	switch outcome {
	case core.TaskFailed:
		if len(update.Takeover) != 1 || update.Takeover[0].TaskID != childID || !strings.Contains(update.Takeover[0].Brief, workerBrief) || !strings.Contains(text, "cooling down beyond the retry window") {
			return "", fmt.Errorf("cooldown failure did not hand off the original scope to the coordinator")
		}
		want = "finish the remaining scope yourself"
	case core.TaskCancelled:
		if len(update.Takeover) != 0 || update.Control == nil || !update.Control.DispatchPaused {
			return "", fmt.Errorf("cancelled task was offered for takeover")
		}
		want = "do not take over or redispatch"
	default:
		return "", fmt.Errorf("unexpected child status %s", outcome)
	}
	// A model that tries to redispatch must get the appropriate reason and
	// cannot create a second child. The first dispatch still uses the same MCP.
	args := map[string]any{"assigned_employee_id": "bot_researcher", "title": "Do not repeat", "description": workerBrief, "assessment": map[string]string{"work_class": "standard", "selection_reason": "fixture"}}
	var req, res bytes.Buffer
	if err := json.NewEncoder(&req).Encode(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "delegate_task", "arguments": args}}); err != nil {
		return "", err
	}
	if err := sshmcp.Relay(socket, &req, &res); err != nil {
		return "", err
	}
	if !strings.Contains(res.String(), want) || !strings.Contains(res.String(), `"isError":true`) {
		return "", fmt.Errorf("unexpected redispatch reply: %s", res.String())
	}
	if outcome == core.TaskFailed {
		return "Took over " + childID + " with " + supplement, nil
	}
	return "Respected user stop with " + supplement, nil
}

// Use the same Go relay as coordinator-mcp-stdio; only main's CLI switch and
// spawning the relay binary are bypassed. No caller-supplied task/run identity.
func fixtureDelegate(socket string) error {
	type obj = map[string]any
	args := obj{"assigned_employee_id": "bot_researcher", "title": "Inspect file manifest", "description": workerBrief, "assessment": obj{"work_class": "standard", "selection_reason": "Researcher owns discovery", "required_tools": []string{"files"}}}
	for i := 1; i <= 2; i++ {
		if i == 2 {
			// A different title and a new connection avoid dedup by task or RPC ID.
			// A sealed coordinator must reject any further dispatch in this Run.
			args["title"] = "Inspect the manifest again"
		}
		var req, resp bytes.Buffer
		if err := json.NewEncoder(&req).Encode(obj{"jsonrpc": "2.0", "id": i, "method": "tools/call", "params": obj{"name": "delegate_task", "arguments": args}}); err != nil {
			return err
		}
		if err := sshmcp.Relay(socket, &req, &resp); err != nil {
			return err
		}
		var reply struct {
			ID     int
			Error  json.RawMessage
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal(resp.Bytes(), &reply); err != nil {
			return err
		}
		if reply.ID != i || reply.Error != nil || len(reply.Result.Content) != 1 || reply.Result.IsError != (i == 2) {
			return fmt.Errorf("delegate_task attempt %d: %s", i, resp.String())
		}
		if i == 1 {
			var receipt struct {
				TaskID string `json:"task_id"`
			}
			if err := json.Unmarshal([]byte(reply.Result.Content[0].Text), &receipt); err != nil || receipt.TaskID == "" {
				return fmt.Errorf("missing assignment receipt: %s", resp.String())
			}
		}
	}
	return nil
}

func fixtureDelegateReview(socket, text string) error {
	if strings.Contains(text, `"review_gate_member_id":"bot_reviewer"`) {
		return fmt.Errorf("coordinator advertised an unsupported local ACP gate")
	}
	type obj = map[string]any
	work := obj{"key": "implementation", "assigned_employee_id": "bot_researcher", "title": "Update file manifest", "description": workerBrief, "acceptance": "Save the manifest and report your receipt", "assessment": obj{"work_class": "standard", "selection_reason": "fixture implementation"}}
	submit := func(args obj) (string, error) {
		var req, resp bytes.Buffer
		if err := json.NewEncoder(&req).Encode(obj{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": obj{"name": "delegate_tasks", "arguments": args}}); err != nil {
			return "", err
		}
		err := sshmcp.Relay(socket, &req, &resp)
		return resp.String(), err
	}
	rejected, err := submit(obj{"plan_id": "review-plan", "summary": "Update and review the manifest", "review": true, "reviewer_id": "bot_reviewer", "tasks": []obj{work}})
	if err != nil || !strings.Contains(rejected, `"isError":true`) || !strings.Contains(rejected, "Local ACP automatic review unsupported") {
		return fmt.Errorf("expected explicit gate rejection: %v %s", err, rejected)
	}
	// Separate ordinary assignment: preserve full-delivery and member MCP coverage.
	// It must not be reported as an automatic gate or a native enforcement proof.
	inspect := obj{"key": "inspect", "assigned_employee_id": "bot_reviewer", "title": "Inspect the delivered manifest", "description": "Inspect the delivered manifest and report its contents", "acceptance": "Report the receipt", "read_only": true, "depends_on": []string{"implementation"}, "assessment": obj{"work_class": "routine", "selection_reason": "fixture delivery inspection"}}
	accepted, err := submit(obj{"plan_id": "inspection-plan", "summary": "Exercise dependency delivery", "tasks": []obj{work, inspect}})
	if err != nil || !strings.Contains(accepted, `"isError":false`) || !strings.Contains(accepted, "bot_reviewer") {
		return fmt.Errorf("ordinary member plan not accepted: %v %s", err, accepted)
	}
	return nil
}
