package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// env is one check's own world: a home, a project and a PATH with only the
// products of its set. Nothing is inherited from the caller, so no token or
// agent config can leak in, and nothing outside dir is written.
type env struct {
	set     Set
	bins    *binaries
	home    string
	project string
	bin     string
	runtime string // short: a socket path has about 100 bytes
}

func newEnv(dir string, s Set, bins *binaries) (*env, error) {
	e := &env{set: s, bins: bins, home: filepath.Join(dir, "home"), project: filepath.Join(dir, "project"), bin: filepath.Join(dir, "bin")}
	for _, d := range []string{e.home, e.project, e.bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	for _, p := range products {
		if at := *s.version(p); at != "" {
			if err := e.link(p, at); err != nil {
				return nil, err
			}
		}
	}
	var err error
	e.runtime, err = os.MkdirTemp("/tmp", "compat")
	return e, err
}

func (e *env) close() { os.RemoveAll(e.runtime) }

// link puts a product's version on the check's PATH, in place of any other.
func (e *env) link(product, at string) error {
	src, err := e.bins.path(product, at)
	if err != nil {
		return err
	}
	dst := filepath.Join(e.bin, product)
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Symlink(src, dst)
}

func (e *env) environ() []string {
	path := []string{e.bin}
	if git, err := exec.LookPath("git"); err == nil {
		path = append(path, filepath.Dir(git))
	}
	return []string{
		"HOME=" + e.home, "PATH=" + strings.Join(append(path, "/usr/bin", "/bin"), ":"),
		"TMPDIR=" + os.TempDir(), "XDG_RUNTIME_DIR=" + e.runtime, "LANG=C", "ATLANA_LANG=en",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=compat", "GIT_COMMITTER_NAME=compat",
		"GIT_AUTHOR_EMAIL=compat@example.com", "GIT_COMMITTER_EMAIL=compat@example.com",
	}
}

func (e *env) command(ctx context.Context, stdin, name string, args ...string) *exec.Cmd {
	if !filepath.IsAbs(name) {
		if p := filepath.Join(e.bin, name); exists(p) {
			name = p
		}
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = e.project, e.environ(), strings.NewReader(stdin)
	return cmd
}

// try runs a command and returns its output, both streams together.
func (e *env) try(stdin, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var out bytes.Buffer
	cmd := e.command(ctx, stdin, name, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("%s %s: %w\n%s", filepath.Base(name), strings.Join(args, " "), err, out.String())
	}
	return out.String(), err
}

// want runs a command that must succeed and print each text.
func (e *env) want(stdin string, texts []string, name string, args ...string) error {
	out, err := e.try(stdin, name, args...)
	if err != nil {
		return err
	}
	for _, t := range texts {
		if !strings.Contains(out, t) {
			return fmt.Errorf("%s %s: no %q in\n%s", name, strings.Join(args, " "), t, out)
		}
	}
	return nil
}

// refuse runs a command that must fail and say why.
func (e *env) refuse(reason, name string, args ...string) error {
	out, err := e.try("", name, args...)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return fmt.Errorf("%s %s succeeded; it must refuse (%s)\n%s", name, strings.Join(args, " "), reason, out)
	case !errors.As(err, &exit) || exit.ExitCode() < 0:
		return err // it didn't run, or was killed
	case !strings.Contains(out, reason):
		return fmt.Errorf("%s %s failed without saying %q:\n%s", name, strings.Join(args, " "), reason, out)
	}
	return nil
}

func write(root string, files map[string]string) error {
	for name, text := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
