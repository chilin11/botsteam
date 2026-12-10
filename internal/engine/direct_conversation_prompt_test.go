package engine

import (
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestDirectFrontendConversationContract(t *testing.T) {
	front := &core.Employee{Name: "Frontend", Role: "frontend"}
	task := &core.Task{Mode: core.ModeDirect, Title: "Fix the navigation", Description: "Fix the navigation"}
	contracts := []string{"answer without tools, answer directly", "user-visible acknowledgement before the first tool call", "Do not narrate routine calls", "End with the actual answer or outcome"}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"fresh Pi", assignmentBrief(task, nil)},
		{"continued Pi", newTurnPrompt(task, promptPayload{}, nil, "", &core.TaskControl{}, sessionMarker{})},
		{"native ACP", acpTaskBrief(task, nil)},
	} {
		for _, clause := range contracts {
			if !strings.Contains(tc.body, clause) {
				t.Errorf("%s missing %q", tc.name, clause)
			}
		}
	}
	if strings.Contains(systemPrompt(front, false), directConversationInstruction) || strings.Contains(acpRunSystem(front, false), directConversationInstruction) {
		t.Fatal("direct task instructions changed the shared system prompt")
	}
	delegated := *task
	delegated.Mode, delegated.ParentID = core.ModeLeader, "coordinator-task"
	for _, body := range []string{assignmentBrief(&delegated, nil), newTurnPrompt(&delegated, promptPayload{}, nil, "", &core.TaskControl{}, sessionMarker{}), acpTaskBrief(&delegated, nil)} {
		if strings.Contains(body, directConversationInstruction) || !strings.Contains(body, "Fix the navigation") {
			t.Errorf("delegated Frontend should receive its brief without direct-chat instructions: %q", body)
		}
	}
	delegated.Mode = core.ModeDirect
	if directConversationPrefix(&delegated) != "" {
		t.Fatal("a child must not be treated as direct even if its mode is direct")
	}
}
