//go:build !windows

package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMoonsChild is the child side of the tests below: syscall.Exec
// replaces the process, so station moons runs in its own test binary.
func TestMoonsChild(t *testing.T) {
	if os.Getenv("ATLANA_TEST_MOONS_CHILD") != "1" {
		t.Skip("run by the moons hand-off tests")
	}
	var args []string
	if s := os.Getenv("ATLANA_TEST_MOONS_ARGS"); s != "" {
		args = strings.Split(s, "\x1f")
	}
	a := &App{Stdout: os.Stdout, Stderr: os.Stderr, Stdin: os.Stdin}
	os.Exit(a.Run(append([]string{"moons"}, args...)))
}

// runChild runs `station moons args…` in a child with PATH set to path and
// the working directory dir, and returns its exit code and stderr.
func runChild(t *testing.T, path, dir string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMoonsChild$")
	cmd.Dir = dir
	cmd.Env = []string{
		"ATLANA_TEST_MOONS_CHILD=1",
		"ATLANA_TEST_MOONS_ARGS=" + strings.Join(args, "\x1f"),
		"PATH=" + path,
		"HOME=" + t.TempDir(),
		"OUT=" + filepath.Join(dir, "args.txt"),
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, stderr.String()
}

// fakeMoons writes a moons that records its arguments, one per line, and
// exits with 3.
func fakeMoons(t *testing.T, dir string) {
	t.Helper()
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > \"$OUT\"\nexit 3\n"
	if err := os.WriteFile(filepath.Join(dir, "moons"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestMoonsHandOff(t *testing.T) {
	bin, work := t.TempDir(), t.TempDir()
	fakeMoons(t, bin)
	code, stderr := runChild(t, bin, work, "usage", "--by", "model", "two words", "--help")
	if code != 3 {
		t.Fatalf("exit %d, want moons' 3; stderr: %s", code, stderr)
	}
	got, err := os.ReadFile(filepath.Join(work, "args.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "usage\n--by\nmodel\ntwo words\n--help\n"; string(got) != want {
		t.Fatalf("moons got %q, want %q", got, want)
	}
}

func TestMoonsNoArgs(t *testing.T) {
	bin, work := t.TempDir(), t.TempDir()
	fakeMoons(t, bin)
	if code, _ := runChild(t, bin, work); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if got, _ := os.ReadFile(filepath.Join(work, "args.txt")); len(got) != 0 {
		t.Fatalf("moons got arguments %q", got)
	}
}

func TestMoonsNotInstalled(t *testing.T) {
	code, stderr := runChild(t, t.TempDir(), t.TempDir(), "usage")
	if code != 127 || !strings.Contains(stderr, "moons isn't installed") || !strings.Contains(stderr, moonsSite) {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestMoonsRefusesCurrentFolder(t *testing.T) {
	work := t.TempDir()
	fakeMoons(t, work)
	code, stderr := runChild(t, ".", work, "usage")
	if code != 127 || !strings.Contains(stderr, "current folder") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(work, "args.txt")); err == nil {
		t.Fatal("the moons in the current folder ran")
	}
}
