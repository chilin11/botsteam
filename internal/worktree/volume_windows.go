package worktree

import (
	"golang.org/x/sys/windows"
	"os"
)

func diskAvailable(dir string) (int64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var n uint64
	err = windows.GetDiskFreeSpaceEx(p, &n, nil, nil)
	return int64(n), err
}
func singleLink(file *os.File, info os.FileInfo) bool {
	var s windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &s) == nil && s.NumberOfLinks == 1 && s.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
