package safefile

// Windows has no POSIX FIFO or O_NOFOLLOW open flag. os.Root confines reparse
// resolution; OpenRegular verifies the leaf's non-link type and identity before
// returning the handle. Do not pass Unix flags to the Windows CRT.
const regularOpenFlags = 0
