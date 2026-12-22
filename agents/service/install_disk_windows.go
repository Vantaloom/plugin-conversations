//go:build windows

package service

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// diskFreeBytes is the space available to this user on the volume holding dir.
func diskFreeBytes(dir string) (int64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &free); err != nil {
		return 0, err
	}
	return int64(avail), nil
}

// fileHeldByAnotherProcess: Windows keeps a running program's image (and its loaded DLLs) open without write sharing,
// so opening it for writing fails with a sharing violation. Nothing is written.
func fileHeldByAnotherProcess(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		_ = f.Close()
		return false
	}
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
