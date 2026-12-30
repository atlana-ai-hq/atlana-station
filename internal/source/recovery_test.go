package source

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cached returns a fetcher whose cache already holds the repo, and the checkout.
func cached(t *testing.T) (f Fetcher, o Origin, dir string, log *bytes.Buffer) {
	t.Helper()
	url, _, _ := remote(t)
	log = &bytes.Buffer{}
	f = Fetcher{CacheDir: t.TempDir(), Log: log, URLs: func(string, string) []string { return []string{url} }}
	o, _ = Parse("github:me/repo//packs/demo")
	if _, err := f.Fetch(o); err != nil {
		t.Fatal(err)
	}
	return f, o, filepath.Join(f.CacheDir, "github", "me", "repo"), log
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBrokenCloneIsReplaced(t *testing.T) {
	for name, damage := range map[string]func(dir string) error{
		"only a .git folder": func(dir string) error {
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
			return os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
		},
		"no objects":   func(dir string) error { return os.RemoveAll(filepath.Join(dir, ".git", "objects")) },
		"empty HEAD":   func(dir string) error { return os.WriteFile(filepath.Join(dir, ".git", "HEAD"), nil, 0o644) },
		"locked index": func(dir string) error { return os.WriteFile(filepath.Join(dir, ".git", "index.lock"), nil, 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			f, o, dir, log := cached(t)
			if err := damage(dir); err != nil {
				t.Fatal(err)
			}
			r, err := f.Fetch(o)
			if err != nil {
				t.Fatal(err)
			}
			if raw, _ := os.ReadFile(filepath.Join(r.Dir, "v.txt")); string(raw) != "2" {
				t.Errorf("content %q", raw)
			}
			if !strings.Contains(log.String(), "cloning again") {
				t.Errorf("no warning: %q", log)
			}
		})
	}
}

// Cleaning up after a killed clone touches only that repo's temp folders.
func TestKilledCloneIsCleanedUp(t *testing.T) {
	f, o, dir, _ := cached(t)
	parent := filepath.Dir(dir)
	put(t, filepath.Join(parent, "repo.tmp-999", ".git", "HEAD"), "half")
	others := []string{
		filepath.Join(parent, "repo.tmp-notes", "x"),
		filepath.Join(parent, "repo2.tmp-999", "x"),
		filepath.Join(parent, "repo2", "x"),
		filepath.Join(parent, "repo.lck"),
	}
	for _, p := range others {
		put(t, p, "x")
	}
	if _, err := f.Fetch(o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(parent, "repo.tmp-999")); !os.IsNotExist(err) {
		t.Error("the half clone is still there")
	}
	for _, p := range others {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}

// If cloning again fails, what was in the cache stays and no temp folder does.
func TestFailedReclone(t *testing.T) {
	f, o, dir, _ := cached(t)
	put(t, filepath.Join(dir, ".git", "HEAD"), "")
	f.URLs = func(string, string) []string { return []string{"file:///does/not/exist.git"} }
	if _, err := f.Fetch(o); err == nil {
		t.Fatal("want an error")
	}
	if _, err := os.Stat(filepath.Join(dir, "packs", "demo", "v.txt")); err != nil {
		t.Error(err)
	}
	if left, _ := filepath.Glob(dir + tempMark + "*"); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestCanceledFetchLeavesNoHalfClone(t *testing.T) {
	url, _, _ := remote(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := Fetcher{CacheDir: t.TempDir(), Context: ctx, URLs: func(string, string) []string { return []string{url} }}
	o, _ := Parse("github:me/repo")
	if _, err := f.Fetch(o); err == nil {
		t.Fatal("want an error")
	}
	if left, _ := filepath.Glob(filepath.Join(f.CacheDir, "github", "me", "*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}
