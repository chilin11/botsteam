package fileidentity

import (
	"os"

	"golang.org/x/sys/unix"
)

func caseSensitive(dir string) (sensitive, known bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return false, false
	}
	switch uint32(st.Type) {
	case unix.EXT4_SUPER_MAGIC, unix.F2FS_SUPER_MAGIC:
		f, err := os.Open(dir)
		if err != nil {
			return false, false
		}
		defer f.Close()
		flags, err := unix.IoctlGetInt(int(f.Fd()), unix.FS_IOC_GETFLAGS)
		const fsCasefold = 0x40000000 // FS_CASEFOLD_FL, <linux/fs.h>
		return flags&fsCasefold == 0, err == nil
	case unix.EXFAT_SUPER_MAGIC, unix.MSDOS_SUPER_MAGIC:
		return false, true
	case unix.BTRFS_SUPER_MAGIC, unix.TMPFS_MAGIC:
		return true, true
	}
	return false, false
}
