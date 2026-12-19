//go:build windows

package flock

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

const noFollow = 0

const (
	lockfileFailImmediately = 0x1
	lockfileExclusiveLock   = 0x2

	errInvalidFunction = syscall.Errno(1)
	errLockViolation   = syscall.Errno(33)
	errNotSupported    = syscall.Errno(50)
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
)

// region is the locked byte. Windows locks are mandatory, so it's far past the
// PID, which other processes must still be able to read.
func region() *syscall.Overlapped { return &syscall.Overlapped{OffsetHigh: 0x7fffffff} }

func tryLock(f *os.File) error {
	r, _, err := procLockFileEx.Call(f.Fd(), lockfileExclusiveLock|lockfileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(region())))
	if r != 0 {
		return nil
	}
	if errors.Is(err, errLockViolation) || errors.Is(err, syscall.ERROR_IO_PENDING) {
		return errHeld
	}
	return err
}

func unlock(f *os.File) error {
	r, _, err := procUnlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(region())))
	if r != 0 {
		return nil
	}
	return err
}

// unsupported says whether the filesystem has no locks.
func unsupported(err error) bool {
	return errors.Is(err, errNotSupported) || errors.Is(err, errInvalidFunction)
}
