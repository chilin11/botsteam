//go:build windows

package acp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

type windowsFileID struct{ volume, high, low uint32 }

func windowsOpenPath(path string, dir bool, access, share uint32) (*os.File, windowsFileID, error) {
	var id windowsFileID
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, id, err
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if dir {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, id, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	kind, kindErr := windows.GetFileType(h)
	if err = windows.GetFileInformationByHandle(h, &info); err != nil || kindErr != nil || kind != windows.FILE_TYPE_DISK ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir {
		_ = windows.CloseHandle(h)
		return nil, id, errors.New("unsafe Antigravity file or directory")
	}
	return os.NewFile(uintptr(h), path), windowsFileID{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}, nil
}

// Lock one component at a time from the volume root towards the leaf. Flags
// on the leaf alone do not prevent traversal through a junction in an ancestor.
func windowsPinDirs(dir string, share uint32) ([]*os.File, error) {
	return windowsPinDirChain(dir, share, false)
}

func windowsPinDirChain(dir string, share uint32, create bool) ([]*os.File, error) {
	if !filepath.IsAbs(dir) || !strings.EqualFold(dir, filepath.Clean(dir)) {
		return nil, errors.New("invalid Antigravity directory path")
	}
	var paths []string
	for p := dir; ; p = filepath.Dir(p) {
		paths = append(paths, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	var files []*os.File
	for i := len(paths) - 1; i >= 0; i-- {
		p := paths[i]
		f, _, err := windowsOpenPath(p, true, windows.FILE_READ_ATTRIBUTES, share)
		if create && i < len(paths)-1 && errors.Is(err, os.ErrNotExist) {
			if mkdirErr := os.Mkdir(p, 0700); mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) {
				windowsCloseFiles(files)
				return nil, mkdirErr
			}
			f, _, err = windowsOpenPath(p, true, windows.FILE_READ_ATTRIBUTES, share)
		}
		if err != nil {
			windowsCloseFiles(files)
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

func windowsCloseFiles(files []*os.File) {
	for i := len(files) - 1; i >= 0; i-- {
		_ = files[i].Close()
	}
}
