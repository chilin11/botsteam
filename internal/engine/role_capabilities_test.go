package engine

import (
	"botsteam/internal/core"
	"testing"
)

func TestAutomaticReviewRequiresRoleReviewCapability(t *testing.T) {
	rows := []core.Employee{{ID: "disabled", Role: "reviewer", TaskLevel: "principal", ToolCapabilities: []string{}}, {ID: "enabled", Role: "reviewer", TaskLevel: "senior", ToolCapabilities: []string{"review"}}}
	if reviewer := reviewGateMember(rows); reviewer == nil || reviewer.ID != "enabled" {
		t.Fatal("disabled reviewer selected")
	}
	rows[1].ToolCapabilities = []string{"files"}
	if reviewGateMember(rows) != nil {
		t.Fatal("review disabled but still eligible")
	}
	rows[0].ToolCapabilities = nil
	if reviewer := reviewGateMember(rows); reviewer == nil || reviewer.ID != "disabled" {
		t.Fatal("legacy reviewer lost its existing capability")
	}
}
