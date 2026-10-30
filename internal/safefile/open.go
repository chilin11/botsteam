// Package safefile opens bounded-workspace regular files without accepting a
// symlink/type substitution between Lstat and Open. os.Root prevents escapes.
package safefile

import (
	"errors"
	"os"
)

func OpenRegular(root *os.Root, name string) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("regular non-link file required")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|regularOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	opened, statErr := f.Stat()
	after, pathErr := root.Lstat(name)
	if statErr != nil || pathErr != nil || !opened.Mode().IsRegular() || !after.Mode().IsRegular() || !os.SameFile(before, opened) || !os.SameFile(after, opened) {
		f.Close()
		return nil, errors.New("file identity/type changed while opening")
	}
	return f, nil
}
