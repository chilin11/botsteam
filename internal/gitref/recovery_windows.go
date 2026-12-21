package gitref

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func restoreFileID(path string, info os.FileInfo) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	var id windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &id); err != nil {
		return "", err
	}
	pinned, err := f.Stat()
	if err != nil || !pinned.IsDir() || !os.SameFile(info, pinned) || id.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (id.FileIndexHigh == 0 && id.FileIndexLow == 0) {
		return "", ErrNotGit
	}
	return fmt.Sprintf("%08x:%08x%08x", id.VolumeSerialNumber, id.FileIndexHigh, id.FileIndexLow), nil
}
