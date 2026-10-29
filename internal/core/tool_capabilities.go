package core

import "fmt"

var roleToolGroups = map[string]bool{"files": true, "shell": true, "browser": true, "computer": true, "review": true, "planning": true}

// Nil is the legacy configuration, which leaves the previous toolset intact.
// A non-nil empty list explicitly disables every role tool group.
func AllowsToolCapability(caps []string, group string) bool {
	if !roleToolGroups[group] {
		return false
	}
	if caps == nil {
		return true
	}
	for _, cap := range caps {
		if cap == group {
			return true
		}
	}
	return false
}

func ValidateToolCapabilities(caps []string) error {
	seen := make(map[string]bool, len(caps))
	for _, cap := range caps {
		if !roleToolGroups[cap] || seen[cap] {
			return fmt.Errorf("invalid or duplicate role tool capability %q", cap)
		}
		seen[cap] = true
	}
	return nil
}
