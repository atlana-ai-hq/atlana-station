// Package flock is an exclusive lock between station processes, held on a side
// file (ADR 0025). The file holds the PID of the holder and is never deleted:
// deleting it would let two processes lock two different files. The system
// drops the lock when the holder exits, so a crash never leaves it taken.
package flock

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
)

// Forever is the Timeout that never gives up.
const Forever time.Duration = -1

// poll is how often a waiting process tries again.
const poll = 50 * time.Millisecond

// ErrBusy matches (errors.Is) every error about a lock another process holds.
var ErrBusy = i18n.Sentinel("another station process is changing this scope; try again later")

// busyError is ErrBusy with the details of who holds what.
type busyError struct{ msg string }

func (e *busyError) Error() string        { return e.msg }
func (e *busyError) Is(target error) bool { return target == ErrBusy }

// errHeld is returned by tryLock when someone else has the lock.
var errHeld = errors.New("lock held")

// try is tryLock; tests replace it to simulate filesystems without locks.
var try = tryLock

// Options says how to wait and what to tell the user.
type Options struct {
	What    string        // what the lock protects, for messages
	Timeout time.Duration // 0 fails at once; Forever never gives up
	Log     io.Writer     // gets the waiting line and warnings
}

// Lock is a held lock.
type Lock struct{ f *os.File }

// Acquire takes the lock at path, creating the file if needed. On a filesystem
// without locks it warns and returns a Lock that protects nothing.
func Acquire(path string, o Options) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(o.Timeout)
	told := false
	for {
		err := try(f)
		if err == nil {
			// The PID is only information for whoever waits: an error here doesn't matter.
			if f.Truncate(0) == nil {
				_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
			}
			return &Lock{f}, nil
		}
		if unsupported(err) {
			f.Close()
			fmt.Fprintln(o.Log, i18n.Sprintf("file locking isn't supported on %s; concurrent runs aren't protected", filepath.Dir(path)))
			return &Lock{}, nil
		}
		if !errors.Is(err, errHeld) {
			f.Close()
			return nil, &fs.PathError{Op: "lock", Path: path, Err: err}
		}
		if o.Timeout == 0 {
			defer f.Close()
			return nil, &busyError{i18n.Sprintf("another station process (pid %d) is changing %s; try again later", holder(f), o.What)}
		}
		if o.Timeout > 0 && !time.Now().Before(deadline) {
			defer f.Close()
			return nil, &busyError{i18n.Sprintf("timed out waiting for the lock on %s (held by pid %d)", o.What, holder(f))}
		}
		if !told {
			told = true
			fmt.Fprintln(o.Log, i18n.Sprintf("another station process (pid %d) is changing %s; waiting...", holder(f), o.What))
		}
		time.Sleep(poll)
	}
}

// Release drops the lock and leaves the file in place.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	// Emptied while still held, so nobody reads the PID of a process that is gone.
	_ = l.f.Truncate(0)
	_ = unlock(l.f)
	l.f.Close()
	l.f = nil
}

// open opens the lock file without following links: a project can come from
// someone else, and a link there would make us overwrite its target.
func open(path string) (*os.File, error) {
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return nil, i18n.Errorf("%s isn't a regular file; remove it and run again", path)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|noFollow, 0o644)
	if errors.Is(err, fs.ErrPermission) {
		// Created by another user of a shared folder: reading is enough to lock it.
		if ro, roErr := os.OpenFile(path, os.O_RDONLY|noFollow, 0); roErr == nil {
			return ro, nil
		}
	}
	return f, err
}

// holder reads the PID in the lock file; 0 if it isn't known. The holder writes
// it right after locking, so an empty file is read again for a moment.
func holder(f *os.File) int {
	for i := 0; ; i++ {
		buf := make([]byte, 32)
		n, _ := f.ReadAt(buf, 0)
		pid, err := strconv.Atoi(strings.TrimSpace(string(buf[:n])))
		if err == nil || i == 5 {
			return pid
		}
		time.Sleep(5 * time.Millisecond)
	}
}
