//go:build !windows

package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"
)

func init() {
	// Guard against unexpected memory-fault crashes if any read-only mmap is ever touched after external truncation.
	debug.SetPanicOnFault(true)
}

// RaiseFDLimit safely elevates the process RLIMIT_NOFILE soft limit on Linux, macOS, and Android.
// On Darwin (macOS), setting Rlim.Cur above OPEN_MAX (10240) when Rlim.Max is RLIM_INFINITY returns EINVAL,
// so we gracefully try 65536 first and fall back to 10240 if needed.
func RaiseFDLimit() {
	var rlim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rlim); err != nil {
		return
	}
	const targetHigh = uint64(65536)
	const darwinOpenMax = uint64(10240)

	desired := targetHigh
	if rlim.Max > 0 && uint64(rlim.Max) < desired {
		desired = uint64(rlim.Max)
	}
	if uint64(rlim.Cur) >= desired {
		return
	}
	next := rlim
	next.Cur = setRlimVal(desired, rlim.Cur)
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &next); err != nil && runtime.GOOS == "darwin" {
		fallback := darwinOpenMax
		if rlim.Max > 0 && uint64(rlim.Max) < fallback {
			fallback = uint64(rlim.Max)
		}
		if uint64(rlim.Cur) < fallback {
			next.Cur = setRlimVal(fallback, rlim.Cur)
			_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &next)
		}
	}
}

// CurrentFDSoftLimit returns the effective RLIMIT_NOFILE soft limit after RaiseFDLimit(),
// allowing Engine and FDPool to self-scale even when a parent shell hard-capped ulimit -n (e.g. 512).
func CurrentFDSoftLimit() int {
	var rlim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rlim); err != nil || rlim.Cur <= 0 {
		return 10240
	}
	if uint64(rlim.Cur) > 1_000_000 {
		return 1_000_000
	}
	return int(rlim.Cur)
}

func IsEMFILE(err error) bool {
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE)
}

func setRlimVal[T ~uint64 | ~int64](val uint64, _ T) T {
	return T(val)
}

func randomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func OpenFileRetry(name string, flag int, perm os.FileMode) (*os.File, error) {
	var lastErr error
	for attempt := range 6 {
		f, err := os.OpenFile(name, flag, perm)
		if err == nil {
			return f, nil
		}
		lastErr = err
		if !IsEMFILE(err) {
			return nil, err
		}
		time.Sleep(time.Duration(attempt+1) * time.Millisecond)
	}
	return nil, lastErr
}

// WriteInitialFile creates a brand-new file in a freshly created directory without a redundant .tmp + rename
// double-dentry transaction (avoiding APFS container rename serialization during 20,000-session bursts).
func WriteInitialFile(dstPath string, data []byte) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := OpenFileRetry(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(dstPath)
		return err
	}
	return f.Close()
}

// AtomicWriteFile writes data to a sibling temporary file, fsyncs the file, atomically renames it over dstPath,
// and when syncDir is true fsyncs the parent directory FD (required on Linux ext4/XFS so the dentry survives power loss).
func AtomicWriteFile(dstPath string, data []byte, syncDir bool) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpPath := dstPath + ".tmp." + randomSuffix()
	f, err := OpenFileRetry(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if syncDir {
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
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if syncDir {
		if df, err := os.Open(dir); err == nil {
			_ = df.Sync()
			_ = df.Close()
		}
	}
	return nil
}
