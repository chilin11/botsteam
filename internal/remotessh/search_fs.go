package remotessh

import (
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"botsteam/internal/permissions"
)

// searchRoot is a per-search handle, not an os.Root.FS: even a link whose
// target is inside the workspace must not give a protected file another name.
type searchRoot struct{ nativeRoot }

func openSearchRoot(canonical, identity string) (*searchRoot, error) {
	n, id, err := openNativeRoot(canonical)
	if err != nil {
		return nil, err
	}
	if id != identity {
		n.close()
		return nil, ErrEscape
	}
	return &searchRoot{n}, nil
}

func (r *searchRoot) open(name string) (*os.File, error) {
	if len(name) > 4096 || strings.Count(name, "/") >= 64 || !fs.ValidPath(name) {
		return nil, ErrEscape
	}
	// Apply the same workbench policy to an explicit start as to the walk,
	// including a start below a directory with a protected suffix.
	for p := name; p != "."; p = path.Dir(p) {
		if permissions.ClassifyPath(p) != permissions.PathNormal {
			return nil, ErrEscape
		}
	}
	return r.openRead(name, true)
}

func (r *searchRoot) Open(name string) (fs.File, error) {
	f, err := r.open(name)
	if err != nil {
		return nil, err
	}
	// Keep directory enumeration on the filtered ReadDir method below.
	return struct{ fs.File }{f}, nil
}

func (r *searchRoot) ReadDir(name string) ([]fs.DirEntry, error) {
	dir, err := r.open(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	// Eager metadata from the pinned directory; no DirEntry.Info lookup by
	// pathname after the handle has been closed.
	infos, err := dir.Readdir(-1)
	if err != nil {
		return nil, err
	}
	entries := make([]fs.DirEntry, 0, len(infos))
	for _, info := range infos {
		if permissions.ClassifyPath(path.Join(name, info.Name())) == permissions.PathNormal {
			entries = append(entries, fs.FileInfoToDirEntry(info))
		}
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}
