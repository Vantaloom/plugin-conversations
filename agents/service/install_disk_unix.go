//go:build !windows

package service

import "golang.org/x/sys/unix"

// diskFreeBytes is the space available to this user on the volume holding dir.
func diskFreeBytes(dir string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil // Bsize is int64 on Linux, uint32 on macOS
}

// fileHeldByAnotherProcess: on Unix a running program's file can be replaced (the process keeps its inode), so an
// open file never blocks an install.
func fileHeldByAnotherProcess(string) bool { return false }
