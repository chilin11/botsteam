package engine

import (
	"botsteam/internal/core"
	"testing"
)

func TestAutomaticReviewRequiresRoleReviewCapability(t *testing.T) {
	routes := delegationRoutes{}
	rows := []core.Employee{{ID: "disabled", Role: "reviewer", TaskLevel: "principal", ToolCapabilities: []string{}}, {ID: "enabled", Role: "reviewer", TaskLevel: "senior", ToolCapabilities: []string{"review"}}}
	for i := range rows {
		rows[i].ProviderID, rows[i].ModelID = "offline", "fixture"
	}
	if reviewer := routes.selectGateMember(rows, ""); reviewer == nil || reviewer.ID != "enabled" {
		t.Fatal("disabled reviewer selected")
	}
	rows[1].ToolCapabilities = []string{"files"}
	if routes.selectGateMember(rows, "") != nil {
		t.Fatal("review disabled but still eligible")
	}
	rows[0].ToolCapabilities = nil
	if reviewer := routes.selectGateMember(rows, ""); reviewer == nil || reviewer.ID != "disabled" {
		t.Fatal("legacy reviewer lost its existing capability")
	}
	rows[0].Disabled = true
	if routes.selectGateMember(rows, "") != nil {
		t.Fatal("manually disabled reviewer used")
	}
	rows[0].Disabled, rows[0].ModelID = false, ""
	if routes.selectGateMember(rows, "") != nil {
		t.Fatal("unconfigured reviewer used")
	}
}
