//go:build !windows

package durable

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

func inUse(error) bool { return false }

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return nil // pruned since, or a folder we may write to but not read
	}
	if err != nil {
		return err
	}
	defer f.Close()
	return ignoreUnsupported(f.Sync())
}

// ignoreUnsupported drops the error of a filesystem that has no fsync.
func ignoreUnsupported(err error) error {
	for _, e := range []error{syscall.EINVAL, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS} {
		if errors.Is(err, e) {
			return nil
		}
	}
	return err
}
