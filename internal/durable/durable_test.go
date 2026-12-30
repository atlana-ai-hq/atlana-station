package durable

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/flock"
)

func TestWriteFileSyncsInOrder(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "f")
	var ops []string
	Step = func(op, _ string) error { ops = append(ops, op); return nil }
	defer func() { Step = nil }()
	if err := WriteFile(dst, TempPrefix+"x-", strings.NewReader("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if want := []string{"write", "sync", "rename", "syncdir"}; !reflect.DeepEqual(ops, want) {
		t.Errorf("ops = %v, want %v", ops, want)
	}
	if b, _ := os.ReadFile(dst); string(b) != "new" {
		t.Errorf("content = %q", b)
	}
	if left, _ := Temps(dir, TempPrefix); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestFailedStepLeavesNoTemp(t *testing.T) {
	boom := errors.New("boom")
	for _, at := range []string{"write", "sync", "rename"} {
		dir := t.TempDir()
		dst := filepath.Join(dir, "f")
		os.WriteFile(dst, []byte("old"), 0o644)
		Step = func(op, _ string) error {
			if op == at {
				return boom
			}
			return nil
		}
		err := WriteFile(dst, TempPrefix+"x-", strings.NewReader("new"), 0o644)
		Step = nil
		if b, _ := os.ReadFile(dst); !errors.Is(err, boom) || string(b) != "old" {
			t.Errorf("%s: err=%v content=%q", at, err, b)
		}
		if left, _ := os.ReadDir(dir); len(left) != 1 {
			t.Errorf("%s: left behind: %v", at, left)
		}
	}
}

func TestRetry(t *testing.T) {
	inUse := errors.New("in use")
	transient := func(err error) bool { return errors.Is(err, inUse) }
	for _, c := range []struct{ failures, calls int }{{0, 1}, {3, 4}, {9, 4}} {
		calls := 0
		err := retry(func() error {
			if calls++; calls <= c.failures {
				return inUse
			}
			return nil
		}, transient, 0)
		if calls != c.calls || errors.Is(err, flock.ErrBusy) != (c.failures > 3) {
			t.Errorf("%d failures: %d calls, %v", c.failures, calls, err)
		}
	}
	other := errors.New("other")
	if err := retry(func() error { return other }, transient, 0); err != other {
		t.Errorf("a permanent error is returned as it is: %v", err)
	}
}

func TestTempsNeverMatchOtherFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{".atlana-build.json", ".atlana-123", ".atlana-tmp-a-1", ".atlana-tmp-b-1"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	for prefix, want := range map[string]int{TempPrefix: 2, TempPrefix + "a-": 1, ".atlana-": 0, "": 0} {
		if got, err := Temps(dir, prefix); err != nil || len(got) != want {
			t.Errorf("Temps(%q) = %v, %v", prefix, got, err)
		}
	}
}
