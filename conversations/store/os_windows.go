//go:build windows

package store

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"golang.org/x/sys/windows"
)

func init() {
	debug.SetPanicOnFault(true)
}

// RaiseFDLimit is a no-op on Windows because Go uses native Win32 file handles directly rather than libc stdio FDs.
func RaiseFDLimit() {}

func CurrentFDSoftLimit() int {
	return 65536
}

func IsEMFILE(_ error) bool {
	return false
}

func OpenFileRetry(name string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(name, flag, perm)
}

func randomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func WriteInitialFile(dstPath string, data []byte) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(dstPath, data, 0o644)
}

// AtomicWriteFile writes data to a sibling temporary file, optionally flushes buffers, and atomically replaces dstPath
// via MoveFileExW(MOVEFILE_REPLACE_EXISTING) with brief retry backoff against Windows Defender / indexer transient locks.
func AtomicWriteFile(dstPath string, data []byte, syncFile bool) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpPath := dstPath + ".tmp." + randomSuffix()
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if syncFile {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	fromPtr, err := windows.UTF16PtrFromString(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	toPtr, err := windows.UTF16PtrFromString(dstPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	var lastErr error
	for attempt := range 5 {
		lastErr = windows.MoveFileEx(fromPtr, toPtr, windows.MOVEFILE_REPLACE_EXISTING)
		if lastErr == nil {
			return nil
		}
		time.Sleep(time.Duration(attempt+1) * 4 * time.Millisecond)
	}
	_ = os.Remove(tmpPath)
	return lastErr
}
