//go:build !darwin

package worktree

func checkStorage(string) error { return nil }
