// Package fileidentity compares local publication paths. Its paths are lock keys,
// never substitutes for the original path in authorization or file operations.
package fileidentity

import (
	"os"
	"path/filepath"
	"strings"
)

// Local resolves aliases in the existing prefix, including for a future file.
func Local(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	path = absolute
	for dir := path; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			tail, _ := filepath.Rel(dir, path)
			return filepath.Join(real, tail)
		}
		if dir == filepath.Dir(dir) {
			return path
		}
	}
}

// Equal compares names, not the inode of the file being atomically replaced.
// Each differing component belongs to its *parent's* namespace; as-yet
// uncreated directories inherit the nearest existing directory's semantics.
func Equal(a, b string) bool {
	if !strings.EqualFold(a, b) {
		return false
	}
	for a != b {
		pa, pb := filepath.Dir(a), filepath.Dir(b)
		if pa == a { // volume/root differs only in case
			return true
		}
		if filepath.Base(a) != filepath.Base(b) && !aliases(pa, filepath.Base(a), filepath.Base(b)) {
			return false
		}
		a, b = pa, pb
	}
	return true
}

func aliases(parent, a, b string) bool {
	for dir := parent; ; dir = filepath.Dir(dir) {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			if sensitive, known := caseSensitive(dir); known {
				return !sensitive
			}
			// On filesystems without a metadata query, look for positive
			// evidence of case-sensitive lookup without creating a probe.
			if dir == parent && (distinct(dir, a, b) || distinct(dir, b, a)) {
				return false
			}
			f, err := os.Open(dir)
			if err == nil {
				defer f.Close()
				names, _ := f.Readdirnames(32)
				for _, name := range names {
					for i := 0; i < len(name); i++ {
						c := name[i]
						if ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') {
							if distinct(dir, name, name[:i]+string(c^32)+name[i+1:]) {
								return false
							}
							break
						}
					}
				}
			}
			return true // unknown: don't grant competing reservations
		}
		if filepath.Dir(dir) == dir {
			return true
		}
	}
}

// Bracket the lookup: an atomic replacement between stats is not evidence
// that two case variants address independent directory entries.
func distinct(dir, a, b string) bool {
	path := filepath.Join(dir, a)
	x, err := os.Lstat(path)
	if err != nil {
		return false
	}
	y, err := os.Lstat(filepath.Join(dir, b))
	if !(os.IsNotExist(err) || (err == nil && !os.SameFile(x, y))) {
		return false
	}
	x2, err := os.Lstat(path)
	return err == nil && os.SameFile(x, x2)
}
