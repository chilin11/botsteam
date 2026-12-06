package fileidentity

import "syscall"

func caseSensitive(dir string) (sensitive, known bool) {
	const pcCaseSensitive = 11 // _PC_CASE_SENSITIVE, <sys/unistd.h>
	v, err := syscall.Pathconf(dir, pcCaseSensitive)
	return v == 1, err == nil && (v == 0 || v == 1)
}
