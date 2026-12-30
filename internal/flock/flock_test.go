package flock

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAcquireExcludesAndRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "x.lck")
	l, err := Acquire(path, Options{What: "x", Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); strings.TrimSpace(string(raw)) != strconv.Itoa(os.Getpid()) {
		t.Errorf("the lock file must hold the PID, got %q", raw)
	}
	_, err = Acquire(path, Options{What: "x", Log: io.Discard})
	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), strconv.Itoa(os.Getpid())) {
		t.Fatalf("second Acquire = %v", err)
	}
	time.AfterFunc(150*time.Millisecond, l.Release)
	var log bytes.Buffer
	l2, err := Acquire(path, Options{What: "x", Timeout: Forever, Log: &log})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(log.String(), "waiting...") != 1 {
		t.Errorf("want one waiting line, got %q", &log)
	}
	l2.Release()
	l2.Release() // harmless
	if _, err := os.Stat(path); err != nil {
		t.Error("the lock file must never be deleted")
	}
}

func TestAcquireRefusesLinks(t *testing.T) {
	dir := t.TempDir()
	target, path := filepath.Join(dir, "target"), filepath.Join(dir, "x.lck")
	os.WriteFile(target, []byte("mine"), 0o644)
	if err := os.Symlink(target, path); err != nil {
		t.Skip(err)
	}
	if _, err := Acquire(path, Options{Log: io.Discard}); err == nil {
		t.Fatal("a link must be refused")
	}
	if raw, _ := os.ReadFile(target); string(raw) != "mine" {
		t.Fatalf("the link's target changed: %q", raw)
	}
}

func TestAcquireReadOnlyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lck")
	os.WriteFile(path, nil, 0o444)
	l, err := Acquire(path, Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	if _, err := Acquire(path, Options{Log: io.Discard}); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
}
