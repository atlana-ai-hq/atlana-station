// Package source resolves remote pack sources (github:owner/repo//path@ref)
// to a local directory, using the user's own git.
//
// Authentication is whatever they already have: git credentials, `gh` (as a
// credential helper, if logged in) or SSH. atlana never reads or writes tokens.
package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/durable"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
)

// Origin is a parsed remote source.
type Origin struct {
	Owner, Repo string
	Path        string // subdirectory inside the repo ("" = root)
	Ref         string // branch, tag or commit ("" = default branch)
}

var (
	originRE = regexp.MustCompile(`^github:([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)(//([^@]+))?(@(.+))?$`)
	refRE    = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
)

// IsOrigin says whether s looks like a remote source (and not a local path).
func IsOrigin(s string) bool { return strings.HasPrefix(s, "github:") }

// Parse reads "github:owner/repo[//path][@ref]".
func Parse(s string) (Origin, error) {
	m := originRE.FindStringSubmatch(s)
	if m == nil {
		return Origin{}, i18n.Errorf("invalid source %q (use github:owner/repo//path@ref)", s)
	}
	o := Origin{Owner: m[1], Repo: strings.TrimSuffix(m[2], ".git"), Path: strings.Trim(m[4], "/"), Ref: m[6]}
	if o.Path != "" {
		clean := filepath.ToSlash(filepath.Clean(o.Path))
		if clean == ".." || strings.HasPrefix(clean, "../") || filepath.IsAbs(o.Path) {
			return Origin{}, i18n.Errorf("source %q: the path must stay inside the repo", s)
		}
		o.Path = clean
	}
	if o.Ref != "" && (!refRE.MatchString(o.Ref) || strings.HasPrefix(o.Ref, "-") || strings.Contains(o.Ref, "..")) {
		return Origin{}, i18n.Errorf("source %q: invalid ref", s)
	}
	return o, nil
}

// RepoID returns "github:owner/repo", without path or ref.
func (o Origin) RepoID() string { return "github:" + o.Owner + "/" + o.Repo }

// String returns the canonical form.
func (o Origin) String() string {
	s := o.RepoID()
	if o.Path != "" {
		s += "//" + o.Path
	}
	if o.Ref != "" {
		s += "@" + o.Ref
	}
	return s
}

// Fetcher fetches repos with git.
type Fetcher struct {
	CacheDir string
	// URLs returns the URLs to try, in order (default: GitHub HTTPS, then SSH).
	URLs func(owner, repo string) []string
	// UseGH turns on `gh auth git-credential` as a credential helper.
	UseGH   bool
	Timeout time.Duration
	// Context stops git when it ends; nil = never.
	Context context.Context
	// Log gets warnings; nil = nowhere.
	Log io.Writer
}

// DefaultURLs tries HTTPS (public, credential helper or gh) and then SSH.
func DefaultURLs(owner, repo string) []string {
	return []string{
		fmt.Sprintf("https://github.com/%s/%s.git", owner, repo),
		fmt.Sprintf("git@github.com:%s/%s.git", owner, repo),
	}
}

// Result is a resolved pack.
type Result struct {
	Dir    string // local directory of the pack (repo + Path)
	Commit string // commit exato usado
}

// Pinned returns the source with the exact commit, for the lock.
func (r Result) Pinned(o Origin) string {
	o.Ref = r.Commit
	return o.String()
}

func (f Fetcher) urls(o Origin) []string {
	if f.URLs != nil {
		return f.URLs(o.Owner, o.Repo)
	}
	return DefaultURLs(o.Owner, o.Repo)
}

// git runs a git command that never asks for a password in the terminal.
func (f Fetcher) git(dir string, args ...string) (string, error) {
	timeout := f.Timeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(f.context(), timeout)
	defer cancel()
	var full []string
	if f.UseGH {
		// Adds gh to the helpers the user already has (doesn't replace them).
		full = append(full, "-c", "credential.https://github.com.helper=!gh auth git-credential")
	}
	if dir != "" {
		full = append(full, "-C", dir)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if ctx.Err() != nil {
			msg = "tempo esgotado"
		}
		return "", fmt.Errorf("git %s: %s", args[0], firstLine(msg))
	}
	return strings.TrimSpace(out.String()), nil
}

func (f Fetcher) context() context.Context {
	if f.Context != nil {
		return f.Context
	}
	return context.Background()
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// Access says whether the repo is reachable with the current authentication (git ls-remote).
func (f Fetcher) Access(o Origin) error {
	var errs []string
	for _, u := range f.urls(o) {
		if _, err := f.git("", "ls-remote", "--heads", "--", u); err == nil {
			return nil
		} else {
			errs = append(errs, err.Error())
		}
	}
	return i18n.Errorf("%s: no access: %s", o.RepoID(), strings.Join(errs, "; "))
}

// LockPath is the lock file of o's repo in the cache. Whoever calls Fetch holds
// it, and keeps it while reading the checkout: another Fetch would change it.
func (f Fetcher) LockPath(o Origin) string {
	return filepath.Join(f.CacheDir, "github", o.Owner, o.Repo+".lck")
}

// Fetch clones (or updates) the repo in the cache and checks out the requested ref.
func (f Fetcher) Fetch(o Origin) (Result, error) {
	if f.CacheDir == "" {
		return Result{}, i18n.New("empty cache directory")
	}
	dir := filepath.Join(f.CacheDir, "github", o.Owner, o.Repo)
	f.removeTemps(dir)
	fresh := !f.healthy(dir)
	if fresh {
		if err := f.clone(o, dir); err != nil {
			return Result{}, err
		}
	} else if _, err := f.git(dir, "fetch", "--quiet", "--tags", "--force", "origin"); err != nil {
		return Result{}, i18n.Errorf("couldn't update %s: %w", o.RepoID(), err)
	}

	commit, err := f.checkout(dir, o.Ref)
	if errors.Is(err, errCheckout) && !fresh && f.context().Err() == nil {
		// Objects are missing, or an interrupted git left its index locked.
		if err := f.clone(o, dir); err != nil {
			return Result{}, err
		}
		commit, err = f.checkout(dir, o.Ref)
	}
	if err != nil {
		return Result{}, err
	}
	pack := dir
	if o.Path != "" {
		pack = filepath.Join(dir, filepath.FromSlash(o.Path))
	}
	if st, err := os.Stat(pack); err != nil || !st.IsDir() {
		return Result{}, i18n.Errorf("%s: the path %q doesn't exist in commit %s", o.RepoID(), o.Path, commit[:12])
	}
	return Result{Dir: pack, Commit: commit}, nil
}

// errCheckout is a commit that is known but can't be checked out.
var errCheckout = errors.New("checkout")

type checkoutError struct{ error }

func (checkoutError) Is(target error) bool { return target == errCheckout }

func (f Fetcher) checkout(dir, ref string) (string, error) {
	commit, err := f.resolve(dir, ref)
	if err != nil {
		return "", err
	}
	if _, err := f.git(dir, "checkout", "--quiet", "--force", "--detach", commit); err != nil {
		return "", checkoutError{err}
	}
	return commit, nil
}

// healthy says whether dir holds a whole clone. --git-dir keeps git from
// answering for another repo that contains the cache.
func (f Fetcher) healthy(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return false
	}
	for _, args := range [][]string{{"rev-parse", "--verify", "--quiet", "HEAD^{commit}"}, {"cat-file", "-e", "HEAD^{tree}"}} {
		if _, err := f.git(dir, append([]string{"--git-dir=.git"}, args...)...); err != nil {
			return false
		}
	}
	return true
}

// clone puts a new clone of o at dir. It's made in a temp folder and renamed,
// so dir is never half a clone, and the one there stays if the clone fails.
func (f Fetcher) clone(o Origin, dir string) error {
	if _, err := os.Stat(dir); err == nil && f.Log != nil && f.context().Err() == nil {
		fmt.Fprintln(f.Log, i18n.Sprintf("%s: found a half-finished clone; cloning again", o.RepoID()))
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	tmp := dir + tempMark + strconv.Itoa(os.Getpid())
	defer os.RemoveAll(tmp)
	var errs []string
	for _, u := range f.urls(o) {
		os.RemoveAll(tmp)
		if _, err := f.git("", "clone", "--quiet", "--no-checkout", "--", u, tmp); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		err := os.RemoveAll(dir)
		if err == nil {
			err = durable.Rename(tmp, dir)
		}
		if err != nil {
			return i18n.Errorf("couldn't move the clone of %s into the cache: %v", o.RepoID(), err)
		}
		return nil
	}
	return i18n.Errorf("couldn't clone %s (for private repos, log in with `gh auth login` or set up SSH): %s", o.RepoID(), strings.Join(errs, "; "))
}

// tempMark and a PID follow the repo's name in the folder of an unfinished clone.
const tempMark = ".tmp-"

// removeTemps deletes the clones that other runs didn't finish: the repo is
// locked, so nobody is working on them.
func (f Fetcher) removeTemps(dir string) {
	entries, _ := os.ReadDir(filepath.Dir(dir))
	for _, e := range entries {
		pid, ok := strings.CutPrefix(e.Name(), filepath.Base(dir)+tempMark)
		if _, err := strconv.Atoi(pid); ok && err == nil && e.IsDir() {
			os.RemoveAll(filepath.Join(filepath.Dir(dir), e.Name()))
		}
	}
}

// resolve finds a ref's commit: remote branch, tag or commit; empty = default branch.
func (f Fetcher) resolve(dir, ref string) (string, error) {
	candidates := []string{"origin/HEAD"}
	if ref != "" {
		candidates = []string{"origin/" + ref, "refs/tags/" + ref, ref}
	}
	for _, c := range candidates {
		if sha, err := f.git(dir, "rev-parse", "--verify", "--quiet", c+"^{commit}"); err == nil && sha != "" {
			return sha, nil
		}
	}
	if ref == "" {
		return "", i18n.New("couldn't find the repo's default branch")
	}
	return "", i18n.Errorf("ref %q doesn't exist in the repo", ref)
}
