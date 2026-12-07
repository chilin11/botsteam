//go:build !windows

package safefile

import "os"

// PrivateRegular reports whether a credential file is private on the host OS.
func PrivateRegular(_ string, st os.FileInfo) bool {
	return st != nil && st.Mode().IsRegular() && st.Mode().Perm()&0077 == 0
}

func openPrivateFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}

func makePrivateDir(path string) error { return os.Mkdir(path, 0700) }

func CheckPrivateDir(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return os.ErrPermission
	}
	return nil
}

// CreatePrivateTemp creates an exclusive, mode-0600 sibling before writing.
func CreatePrivateTemp(dir, prefix string) (*os.File, error) {
	return os.CreateTemp(dir, prefix+"*")
}
