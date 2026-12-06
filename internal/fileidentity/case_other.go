//go:build !darwin && !linux && !windows

package fileidentity

func caseSensitive(string) (sensitive, known bool) { return false, false }
