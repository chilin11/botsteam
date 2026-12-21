//go:build !windows

package runlog

import "os"

func makeLogDir(parent *os.Root, name string) error            { return parent.Mkdir(name, 0700) }
func privateLogPath(_ *os.Root, _ string, st os.FileInfo) bool { return st.Mode().Perm()&0077 == 0 }

func logLstat(path string) (os.FileInfo, error) { return os.Lstat(path) }
