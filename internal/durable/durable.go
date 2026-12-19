// Package durable writes files that survive a crash or a power loss: a temp
// file next to the destination, fsync, rename, fsync of the folder (ADR 0025).
package durable

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/flock"
)

// TempPrefix starts the name of every temp file. It can't match .atlana-build.json.
const TempPrefix = ".atlana-tmp-"

// Step is nil outside tests. It runs before each operation ("write", "sync",
// "rename", "remove", "syncdir"); an error fails the operation, ErrSkip makes it
// do nothing, and a panic stops everything there, as a kill would.
var Step func(op, path string) error

// ErrSkip, returned by Step, skips the operation.
var ErrSkip = errors.New("skip")

func step(op, path string, do func() error) error {
	if Step != nil {
		if err := Step(op, path); errors.Is(err, ErrSkip) {
			return nil
		} else if err != nil {
			return err
		}
	}
	return do()
}

// WriteTemp copies r to a new synced temp file in dir, whose name starts with
// prefix. The mode is set before the content, so a temp file with the whole
// content always has the right mode too.
func WriteTemp(dir, prefix string, r io.Reader, mode fs.FileMode) (string, error) {
	var f *os.File
	err := step("write", filepath.Join(dir, prefix), func() (err error) {
		f, err = os.CreateTemp(dir, prefix+"*")
		return err
	})
	if err != nil {
		return "", err
	}
	if f == nil {
		return "", ErrSkip
	}
	defer f.Close() // if it panics; Windows can't delete an open file
	err = f.Chmod(mode)
	if err == nil {
		_, err = io.Copy(f, r)
	}
	if err == nil {
		err = step("sync", f.Name(), func() error { return ignoreUnsupported(f.Sync()) })
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// WriteFile replaces dst, through a temp file that starts with prefix, and syncs its folder.
func WriteFile(dst, prefix string, r io.Reader, mode fs.FileMode) error {
	tmp, err := WriteTemp(filepath.Dir(dst), prefix, r, mode)
	if err != nil {
		return err
	}
	if err := Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return SyncDir(filepath.Dir(dst))
}

// Rename moves tmp over dst. On Windows a program that has dst open (an agent,
// an antivirus) makes it fail for a moment, so it tries again before ErrBusy.
func Rename(tmp, dst string) error {
	return step("rename", dst, func() error {
		return retry(func() error { return os.Rename(tmp, dst) }, inUse, 50*time.Millisecond)
	})
}

// retry repeats do up to 3 times while its error is transient.
func retry(do func() error, transient func(error) bool, wait time.Duration) error {
	err := do()
	for i := 0; i < 3 && err != nil && transient(err); i++ {
		time.Sleep(wait << i)
		err = do()
	}
	if err != nil && transient(err) {
		return fmt.Errorf("%w: %w", flock.ErrBusy, err)
	}
	return err
}

// Remove deletes path; it's fine if it's already gone.
func Remove(path string) error {
	return step("remove", path, func() error {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

// SyncDir makes the renames and removals in dir durable, where the system can.
func SyncDir(dir string) error {
	return step("syncdir", dir, func() error { return syncDir(dir) })
}

// Temps lists the temp files in dir whose name starts with prefix.
func Temps(dir, prefix string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(prefix, TempPrefix) && strings.HasPrefix(e.Name(), prefix) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}
