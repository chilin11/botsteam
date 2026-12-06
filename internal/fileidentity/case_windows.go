package fileidentity

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func caseSensitive(dir string) (sensitive, known bool) {
	f, err := os.Open(dir)
	if err != nil {
		return false, false
	}
	defer f.Close()
	var flags uint32
	err = windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileCaseSensitiveInfo, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
	return flags&1 != 0, err == nil // FILE_CS_FLAG_CASE_SENSITIVE_DIR
}
