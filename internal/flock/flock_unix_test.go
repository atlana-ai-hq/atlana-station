//go:build !windows

package flock

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestUnsupportedFilesystemWarnsAndGoesOn(t *testing.T) {
	t.Cleanup(func() { try = tryLock })
	for _, errno := range []syscall.Errno{syscall.ENOLCK, syscall.EOPNOTSUPP} {
		try = func(*os.File) error { return errno }
		dir := t.TempDir()
		var log bytes.Buffer
		l, err := Acquire(filepath.Join(dir, "x.lck"), Options{Log: &log})
		if err != nil || l == nil {
			t.Fatalf("%v: %v", errno, err)
		}
		l.Release()
		if want := "file locking isn't supported on " + dir + "; concurrent runs aren't protected"; strings.TrimSpace(log.String()) != want {
			t.Errorf("%v: log = %q", errno, &log)
		}
	}
	try = func(*os.File) error { return syscall.EIO }
	if _, err := Acquire(filepath.Join(t.TempDir(), "x.lck"), Options{}); err == nil {
		t.Error("other errors must be returned")
	}
}
