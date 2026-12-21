package api

import "testing"

func TestWindowsLaunchableAliases(t *testing.T) {
	for _, name := range []string{"a.exe.", "a.ExE ", "dir/x.hta. . ", `dir\x.cpl..`} {
		if !launchable(name, 0644) {
			t.Errorf("allowed launcher alias %q", name)
		}
	}
	if launchable("notes.exe.txt. ", 0644) {
		t.Error("ordinary text file blocked")
	}
}
