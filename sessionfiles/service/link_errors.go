package service

import (
	"errors"
	"syscall"
)

// isCrossDeviceOrUnsupported: a hard link is impossible here (other volume, or a filesystem without hard links);
// the caller copies instead. Any other link error is a real failure.
func isCrossDeviceOrUnsupported(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case syscall.EXDEV, syscall.EPERM, syscall.ENOTSUP:
		return true
	}
	// Windows: ERROR_NOT_SAME_DEVICE (17), ERROR_NOT_SUPPORTED (50), ERROR_INVALID_FUNCTION (1).
	return errno == 17 || errno == 50 || errno == 1
}
