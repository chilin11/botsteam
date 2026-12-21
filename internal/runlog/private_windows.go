package runlog

import (
	"os"
	"path/filepath"

	"botsteam/internal/safefile"
)

func makeLogDir(parent *os.Root, name string) error {
	return safefile.CreatePrivateNamedDir(filepath.Join(parent.Name(), name))
}

func privateLogPath(parent *os.Root, name string, st os.FileInfo) bool {
	path := filepath.Join(parent.Name(), name)
	named, err := logLstat(path)
	return err == nil && os.SameFile(st, named) && safefile.CheckPrivateWindowsPath(path, named, st.IsDir()) == nil
}

// Root.Lstat obtains the file ID from an open handle. os.Lstat loads it
// lazily with exclusive sharing, which conflicts with a live spill handle.
func logLstat(path string) (os.FileInfo, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Lstat(filepath.Base(path))
}
