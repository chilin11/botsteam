//go:build !windows

package safefile

import "os"

// PrivateRegular reports whether a credential file is private on the host OS.
func PrivateRegular(_ string, st os.FileInfo) bool {
	return st != nil && st.Mode().IsRegular() && st.Mode().Perm()&0077 == 0
}

// CreatePrivateTemp creates an exclusive, mode-0600 sibling before writing.
func CreatePrivateTemp(dir, prefix string) (*os.File, error) {
	return os.CreateTemp(dir, prefix+"*")
}
