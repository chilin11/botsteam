package engine

import (
	"botsteam/internal/core"
	"context"
	"encoding/json"
	"testing"
)

func TestDirectConversationCannotBecomeTeamOrDelegate(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	for _, req := range []SubmitTaskRequest{{ProjectID: parent.ProjectID, Title: "bad", Channel: "invalid"}, {ProjectID: parent.ProjectID, Title: "bad", Channel: core.ChannelDirect}, {ProjectID: parent.ProjectID, Title: "bad", Channel: core.ChannelDirect, AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader}} {
		if _, err := e.SubmitTask(ctx, req); err == nil {
			t.Fatal("invalid conversation accepted")
		}
	}
	direct, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: parent.ProjectID, Title: "Talk directly with Leader", Channel: core.ChannelDirect, AssignedEmployeeID: "bot_leader"})
	if err != nil || direct.Mode != core.ModeDirect || direct.Channel != core.ChannelDirect {
		t.Fatal(direct, err)
	}
	if _, err = e.RuntimeTool(ctx, direct.ID, "delegate_task", json.RawMessage(`{"assigned_employee_id":"bot_frontend","title":"not permitted","description":"direct only"}`)); err == nil {
		t.Fatal("direct Leader delegated")
	}
	saved, _ := s.GetTask(ctx, direct.ID)
	if saved.ProjectID != parent.ProjectID || saved.AssignedEmployeeID != "bot_leader" {
		t.Fatal("identity/workspace changed")
	}
}
