package api

import (
	"botsteam/internal/core"
	"strings"
	"testing"
)

func TestReviewProbePublicationFence(t *testing.T) {
	s := new(Server)
	root := t.TempDir()
	task := &core.Task{ID: "gate", ProjectID: "p"}
	visited := false
	if err := s.ReviewProbe(t.Context(), task, root, func() error {
		visited = true
		if release, ok := s.workspaceGate.enter(workspaceClaim{roots: []string{root}}); ok {
			release()
			t.Fatal("concurrent publisher")
		}
		return nil
	}); err != nil || !visited {
		t.Fatal(visited, err)
	}
	release, ok := s.workspaceGate.enter(workspaceClaim{roots: []string{root}})
	if !ok {
		t.Fatal("claim leaked")
	}
	defer release()
	if err := s.ReviewProbe(t.Context(), task, root, func() error { t.Fatal("publisher already holds root"); return nil }); err == nil {
		t.Fatal("expected busy")
	}
}
func TestReviewProbeFiltersSecrets(t *testing.T) {
	s := new(Server)
	root := t.TempDir()
	for _, x := range []struct{ path, text string }{{".env", "private"}, {"src/credentials.txt", "private"}, {"notes.txt", "password = \"never-show-this-secret\""}, {"file.bin", "\x00x"}, {"../outside", "outside"}} {
		for _, old := range []bool{true, false} {
			a, b := []byte("public"), []byte(x.text)
			if old {
				a, b = b, a
			}
			if diff, reason := s.renderReview(root, x.path, a, b); diff != "" || reason == "" {
				t.Fatal(x.path, reason)
			}
		}
	}
	if diff, reason := s.renderReview(root, "src/a.go", []byte("package a\n"), []byte("package b\n")); !strings.Contains(diff, "+package b") || reason != "" {
		t.Fatal(diff, reason)
	}
}
