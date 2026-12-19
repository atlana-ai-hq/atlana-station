//go:build windows

package durable

import (
	"errors"
	"syscall"
)

const (
	errSharingViolation = syscall.Errno(32)
	errLockViolation    = syscall.Errno(33)
)

func inUse(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errSharingViolation) || errors.Is(err, errLockViolation)
}

// syncDir does nothing: Windows can't sync a folder.
func syncDir(string) error { return nil }

func ignoreUnsupported(err error) error { return err }
