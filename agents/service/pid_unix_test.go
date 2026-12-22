//go:build !windows

package service

import "syscall"

func isPIDAliveTest(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}
