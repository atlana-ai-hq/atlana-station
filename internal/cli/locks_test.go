package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/flock"
	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
	"github.com/atlana-ai-hq/atlana-station/internal/installer"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/source"
)

func scopeGuard(a *App) string {
	return lockfile.GuardPath(installer.LockPath(adapter.ScopeUser, a.Env))
}

// hold takes a lock as another process would and returns how to release it.
func hold(t *testing.T, path string) func() {
	t.Helper()
	l, err := flock.Acquire(path, flock.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(l.Release)
	t.Cleanup(release)
	return release
}

func held(t *testing.T, path string) bool {
	t.Helper()
	l, err := flock.Acquire(path, flock.Options{Log: io.Discard})
	if err != nil && !errors.Is(err, flock.ErrBusy) {
		t.Fatal(err)
	}
	l.Release()
	return err != nil
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// tree lists every path under the dirs with its mode and content.
func tree(t *testing.T, dirs ...string) string {
	t.Helper()
	var b strings.Builder
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			st, err := d.Info()
			if err != nil {
				return err
			}
			var raw []byte
			if st.Mode().IsRegular() {
				if raw, err = os.ReadFile(p); err != nil {
					return err
				}
			}
			fmt.Fprintf(&b, "%s %s %q\n", p, st.Mode(), raw)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

// syncBuffer can be read while a process or goroutine writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitFor(t *testing.T, b *syncBuffer, want string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(b.String(), want) {
			return
		}
	}
	t.Fatalf("no %q in:\n%s", want, b)
}

// TestHelperStation isn't a test: it's the station process that station starts.
func TestHelperStation(t *testing.T) {
	home := os.Getenv("STATION_TEST_HOME")
	if home == "" {
		t.Skip("only runs as a child process")
	}
	app := &App{
		Stdout: os.Stdout, Stderr: os.Stderr, Stdin: strings.NewReader(""),
		Env: adapter.Env{
			Home: home, WorkDir: home,
			LookPath: func(string) (string, error) { return "", errors.New("x") },
			Getenv:   func(string) string { return "" },
		},
		Now: time.Now,
	}
	stopAsTold(app)
	var args []string
	if err := json.Unmarshal([]byte(os.Getenv("STATION_TEST_ARGS")), &args); err != nil {
		t.Fatal(err)
	}
	os.Exit(app.Run(args))
}

func station(t *testing.T, home string, args ...string) (*exec.Cmd, *syncBuffer) {
	t.Helper()
	raw, _ := json.Marshal(args)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperStation$")
	cmd.Env = append(os.Environ(), "STATION_TEST_HOME="+home, "STATION_TEST_ARGS="+string(raw))
	var out syncBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd, &out
}

func TestTwoProcessesInstallOneAfterTheOther(t *testing.T) {
	app, _, _ := newApp(t)
	home := app.Env.Home
	// Both are waiting before either plans, so without the lock they'd race.
	release := hold(t, scopeGuard(app))
	authoring := filepath.Join(filepath.Dir(helloPack), "authoring")
	a, aOut := station(t, home, "install", helloPack, "--only", "skills", "--agent", "claude", "--yes")
	b, bOut := station(t, home, "install", authoring, "--only", "skills", "--agent", "claude", "--yes")
	waitFor(t, aOut, "waiting...")
	waitFor(t, bOut, "waiting...")
	if exists(installer.LockPath(adapter.ScopeUser, app.Env)) {
		t.Fatal("a waiting process wrote the lockfile")
	}
	release()
	if err := a.Wait(); err != nil {
		t.Fatalf("%v\n%s", err, aOut)
	}
	if err := b.Wait(); err != nil {
		t.Fatalf("%v\n%s", err, bOut)
	}
	lock, err := lockfile.Load(installer.LockPath(adapter.ScopeUser, app.Env))
	if err != nil || len(lock.Entries) != 2 {
		t.Fatalf("the lock must hold both packs: %+v, %v", lock, err)
	}
}

// Installs and uninstalls at once end as if they had run one after another.
func TestManyProcessesEndAsOneAfterTheOther(t *testing.T) {
	app, _, _ := newApp(t)
	home := app.Env.Home
	packs := filepath.Dir(helloPack)
	if code := app.Run([]string{"install", helloPack, "--agent", "claude,codex", "--yes"}); code != 0 {
		t.Fatal(code)
	}
	release := hold(t, scopeGuard(app))
	var wait []func()
	for _, args := range [][]string{
		{"uninstall", "hello", "--yes"},
		{"install", filepath.Join(packs, "authoring"), "--agent", "claude", "--yes"},
		{"install", filepath.Join(packs, "authoring"), "--agent", "codex", "--yes"},
		{"install", filepath.Join(packs, "atlana-mcp"), "--agent", "claude", "--yes"},
		{"install", filepath.Join(packs, "atlana-mcp"), "--agent", "codex", "--yes"},
		{"install", filepath.Join(packs, "atlana-mcp"), "--agent", "cursor", "--yes"},
	} {
		cmd, out := station(t, home, args...)
		waitFor(t, out, "waiting...")
		wait = append(wait, func() {
			if err := cmd.Wait(); err != nil {
				t.Errorf("%v: %v\n%s", args, err, out)
			}
		})
	}
	release()
	for _, w := range wait {
		w()
	}
	lock, err := lockfile.Load(installer.LockPath(adapter.ScopeUser, app.Env))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range lock.Entries {
		got[e.Pack+" "+e.Agent] = true
	}
	if len(got) != 5 || got["hello claude"] || got["hello codex"] {
		t.Errorf("want 5 installs and no hello: %v", got)
	}
	states, err := installer.Status(app.Env)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range states {
		for path, state := range s.States {
			if state != installer.StateOK {
				t.Errorf("%s: %s", path, state)
			}
		}
	}
}

func TestCtrlCCancelsTheWait(t *testing.T) {
	if runtime.GOOS == "windows" || signal.Ignored(os.Interrupt) {
		t.Skip("can't send an interrupt here")
	}
	app, _, _ := newApp(t)
	hold(t, scopeGuard(app))
	cmd, out := station(t, app.Env.Home, "uninstall", "hello", "--lock-timeout", "none")
	waitFor(t, out, "waiting...")
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("an interrupted wait must not succeed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Ctrl-C didn't stop the wait")
	}
}

func TestParallelFetchesOfOneRepoSerialize(t *testing.T) {
	base, _, _ := newApp(t)
	fakeGitHub(t, base)
	// Each commit has its own skill text; a checkout changed by another run
	// between the plan and the apply would install the wrong one.
	work := t.TempDir()
	bare := strings.TrimPrefix(base.Fetcher.URLs("me", "packs")[0], "file://")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", work, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("clone", "--quiet", bare, ".")
	skill := filepath.Join("skills", "conventional-commit-message", "SKILL.md")
	orig, err := os.ReadFile(filepath.Join(work, "hello", skill))
	if err != nil {
		t.Fatal(err)
	}
	const n = 5
	for i := range n {
		os.WriteFile(filepath.Join(work, "hello", skill), fmt.Appendf(nil, "%s\nversion-%d\n", orig, i), 0o644)
		git("commit", "--quiet", "-am", "v")
		git("tag", fmt.Sprintf("v%d", i))
	}
	git("push", "--quiet", "--tags", "origin")

	var wg sync.WaitGroup
	for i := range n {
		app, out, errb := newApp(t)
		app.Fetcher = base.Fetcher
		wg.Go(func() {
			if code := app.Run([]string{"install", fmt.Sprintf("github:me/packs//hello@v%d", i), "--only", "skills", "--agent", "claude", "--yes"}); code != 0 {
				t.Errorf("v%d: code=%d\n%s%s", i, code, out, errb)
				return
			}
			raw, _ := os.ReadFile(filepath.Join(app.Env.Home, ".claude", skill))
			if !strings.HasSuffix(string(raw), fmt.Sprintf("version-%d\n", i)) {
				t.Errorf("v%d installed another version's skill", i)
			}
		})
	}
	wg.Wait()
}

func TestLockOrderIsCacheThenScope(t *testing.T) {
	app, _, errb := newApp(t)
	fakeGitHub(t, app)
	repo := app.Fetcher.LockPath(source.Origin{Owner: "me", Repo: "packs"})
	install := []string{"install", "github:me/packs//hello", "--agent", "claude", "--yes", "--lock-timeout", "0"}

	// With the repo taken, install must stop before it touches the scope lock.
	release := hold(t, repo)
	if code := app.Run(install); code != 1 || !strings.Contains(errb.String(), "is changing github:me/packs") {
		t.Fatalf("code=%d %s", code, errb)
	}
	if exists(scopeGuard(app)) {
		t.Fatal("the scope lock was taken before the cache lock")
	}
	release()

	// With the scope taken, install has already fetched.
	hold(t, scopeGuard(app))
	errb.Reset()
	if code := app.Run(install); code != 1 || !strings.Contains(errb.String(), "atlana.lock; try again later") {
		t.Fatalf("code=%d %s", code, errb)
	}
	if !exists(strings.TrimSuffix(repo, ".lck")) {
		t.Fatal("the repo should be fetched before the scope lock")
	}

	// And the code itself refuses the inverted order.
	other, _, _ := newApp(t)
	lk := &locks{app: other}
	defer lk.release()
	if err := lk.lockScope(installer.LockPath(adapter.ScopeUser, other.Env)); err != nil {
		t.Fatal(err)
	}
	if err := lk.lockRepo(*app.Fetcher, source.Origin{Owner: "me", Repo: "packs"}); !errors.Is(err, errLockOrder) {
		t.Fatalf("cache lock after the scope lock: %v", err)
	}
}

// probe is a Stdin that runs a check when the [y/N] prompt reads the answer.
type probe struct {
	check func()
	io.Reader
}

func (p *probe) Read(b []byte) (int, error) {
	if p.check != nil {
		p.check()
		p.check = nil
	}
	return p.Reader.Read(b)
}

func TestLocksAreHeldThroughThePrompt(t *testing.T) {
	app, out, errb := newApp(t)
	fakeGitHub(t, app)
	pack := app.Fetcher.URLs("me", "packs")
	// The catalogue is another repo, and points to the pack in me/packs.
	work, bare := t.TempDir(), filepath.Join(t.TempDir(), "cat.git")
	os.WriteFile(filepath.Join(work, "constellations.json"), []byte(`{"v":1,"entries":[{"name":"hello","kind":"pack","source":"github:me/packs//hello","description":"A test pack."}]}`), 0o644)
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "--quiet", "-m", "c"}, {"clone", "--quiet", "--bare", ".", bare}} {
		if o, err := exec.Command("git", append([]string{"-C", work}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, o)
		}
	}
	app.Fetcher.URLs = func(_, repo string) []string {
		if repo == "cat" {
			return []string{"file://" + bare}
		}
		return pack
	}
	app.Env.Getenv = func(k string) string {
		return map[string]string{"ATLANA_CONSTELLATIONS": "github:me/cat"}[k]
	}
	app.Interactive = true
	repo := app.Fetcher.LockPath(source.Origin{Owner: "me", Repo: "packs"})
	cat := app.Fetcher.LockPath(source.Origin{Owner: "me", Repo: "cat"})
	asked := false
	app.Stdin = &probe{Reader: strings.NewReader("y\n"), check: func() {
		asked = true
		if !held(t, scopeGuard(app)) || !held(t, repo) {
			t.Error("the prompt must keep the scope and the pack's repo locked")
		}
		if !exists(cat) || held(t, cat) {
			t.Error("the catalogue's lock must be released once it has been read")
		}
	}}
	if code := app.Run([]string{"install", "hello", "--agent", "claude"}); code != 0 || !asked {
		t.Fatalf("code=%d asked=%v\n%s%s", code, asked, out, errb)
	}
	if held(t, scopeGuard(app)) || held(t, repo) {
		t.Error("the locks must be released at the end")
	}
}

func TestDefaultLockTimeout(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		tty  bool
		pf   planFlags
		want time.Duration
	}{
		{true, planFlags{}, flock.Forever},
		{true, planFlags{yes: true}, 60 * time.Second},
		{false, planFlags{}, 60 * time.Second},
		{false, planFlags{yes: true}, 60 * time.Second},
		{false, planFlags{lockTimeout: str("none")}, flock.Forever},
		{true, planFlags{lockTimeout: str("0")}, 0},
		{true, planFlags{lockTimeout: str("30s")}, 30 * time.Second},
	}
	for _, c := range cases {
		lk, err := (&App{Interactive: c.tty}).newLocks(c.pf)
		if err != nil || lk.timeout != c.want {
			t.Errorf("tty=%v %+v: %v, %v; want %v", c.tty, c.pf, lk, err, c.want)
		}
	}
}

func TestLockTimeoutMessages(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.English) })
	pid := os.Getpid()
	for _, c := range []struct {
		lang                         i18n.Lang
		waiting, timedOut, busy, bad string
	}{
		{
			i18n.English, "another station process (pid %d) is changing %s; waiting...", "timed out waiting for the lock on %[2]s (held by pid %[1]d)",
			"another station process (pid %d) is changing %s; try again later", `invalid --lock-timeout "soon": use a duration like 30s, 0 or "none"`,
		},
		{
			i18n.Portuguese, "outro processo do station (pid %d) está alterando %s; aguardando...", "tempo esgotado aguardando o lock de %[2]s (mantido pelo pid %[1]d)",
			"outro processo do station (pid %d) está alterando %s; tente de novo mais tarde", `--lock-timeout inválido "soon": use uma duração como 30s, 0 ou "none"`,
		},
	} {
		i18n.Set(c.lang)
		app, _, errb := newApp(t)
		path := installer.LockPath(adapter.ScopeUser, app.Env)
		release := hold(t, scopeGuard(app))
		run := func(want int, args ...string) string {
			t.Helper()
			errb.Reset()
			if code := app.Run(append([]string{"install", helloPack, "--agent", "claude"}, args...)); code != want {
				t.Fatalf("%v: code=%d, want %d: %s", args, code, want, errb)
			}
			return errb.String()
		}
		waiting := fmt.Sprintf(c.waiting, pid, path)

		got := run(1, "--yes", "--lock-timeout", "100ms")
		if !strings.Contains(got, waiting) || !strings.Contains(got, fmt.Sprintf(c.timedOut, pid, path)) {
			t.Errorf("100ms: %s", got)
		}
		got = run(1, "--yes", "--lock-timeout", "0")
		if !strings.Contains(got, fmt.Sprintf(c.busy, pid, path)) || strings.Contains(got, waiting) {
			t.Errorf("0: %s", got)
		}
		for _, bad := range []string{"soon", "-1s", ""} {
			if got = run(2, "--lock-timeout", bad); !strings.Contains(got, strings.Replace(c.bad, "soon", bad, 1)) {
				t.Errorf("%q: %s", bad, got)
			}
		}

		// "none", and a terminal without the flag, wait until the lock is free.
		time.AfterFunc(200*time.Millisecond, release)
		if got = run(0, "--yes", "--lock-timeout", "none"); !strings.Contains(got, waiting) {
			t.Errorf("none: %s", got)
		}
		release = hold(t, scopeGuard(app))
		time.AfterFunc(200*time.Millisecond, release)
		app.Interactive = true
		if got = run(0); !strings.Contains(got, waiting) {
			t.Errorf("terminal: %s", got)
		}
	}
}

// writeProbe runs a check on the first write that contains want.
type writeProbe struct {
	want  string
	check func()
}

func (p *writeProbe) Write(b []byte) (int, error) {
	if p.check != nil && strings.Contains(string(b), p.want) {
		p.check()
		p.check = nil
	}
	return len(b), nil
}

func TestDryRunTakesOnlyTheCacheLock(t *testing.T) {
	app, out, errb := newApp(t)
	fakeGitHub(t, app)
	repo := app.Fetcher.LockPath(source.Origin{Owner: "me", Repo: "packs"})
	dryRun := []string{"install", "github:me/packs//hello", "--agent", "claude", "--dry-run"}

	// An install of another scope is using the repo: it stops at its prompt.
	other, _, otherErr := newApp(t)
	other.Fetcher, other.Interactive = app.Fetcher, true
	hold(t, scopeGuard(app)) // a dry-run must not wait for the scope
	before := tree(t, app.Env.Home, app.Env.WorkDir)
	other.Stdin = &probe{Reader: strings.NewReader("y\n"), check: func() {
		if code := app.Run(append(dryRun, "--lock-timeout", "0")); code != 1 || !strings.Contains(errb.String(), "is changing github:me/packs; try again later") {
			t.Errorf("a dry-run must not touch a repo in use: code=%d\n%s%s", code, out, errb)
		}
	}}
	if code := other.Run([]string{"install", "github:me/packs//hello", "--agent", "claude"}); code != 0 {
		t.Fatalf("code=%d %s", code, otherErr)
	}

	// It waits for the repo, then keeps it locked while it reads the pack.
	release := hold(t, repo)
	time.AfterFunc(200*time.Millisecond, release)
	errb.Reset()
	fetched := &writeProbe{want: "Source: ", check: func() {
		if !held(t, repo) {
			t.Error("the repo must stay locked until the plan has been computed")
		}
	}}
	planned := &writeProbe{want: "nothing was changed", check: func() {
		if held(t, repo) {
			t.Error("the repo must be released once the plan has been computed")
		}
	}}
	app.Stdout = io.MultiWriter(fetched, planned)
	if code := app.Run(dryRun); code != 0 || !strings.Contains(errb.String(), "is changing github:me/packs; waiting...") {
		t.Fatalf("code=%d %s", code, errb)
	}
	if fetched.check != nil || planned.check != nil {
		t.Error("the dry-run didn't get to the end")
	}
	if after := tree(t, app.Env.Home, app.Env.WorkDir); after != before {
		t.Errorf("a dry-run changed the scope:\n%s\n→\n%s", before, after)
	}
}

func TestReadOnlyCommandsTakeNoLocks(t *testing.T) {
	app, out, errb := newApp(t, "claude")
	fakeGitHub(t, app)
	repo := app.Fetcher.LockPath(source.Origin{Owner: "me", Repo: "packs"})
	mcp := func(tool, args string) []string {
		app.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + "}}\n")
		return []string{"mcp"}
	}
	check := func(when string) {
		t.Helper()
		for _, scope := range []string{"user", "project"} {
			for _, args := range [][]string{
				{"install", helloPack, "--dry-run", "--scope", scope},
				{"uninstall", "hello", "--dry-run", "--scope", scope},
				{"status"},
				{"doctor"},
				mcp("plan_uninstall", `{"pack":"hello","scope":"`+scope+`"}`),
				mcp("status", `{}`),
				mcp("doctor", `{}`),
			} {
				before := tree(t, app.Env.Home, app.Env.WorkDir)
				app.Run(args)
				if after := tree(t, app.Env.Home, app.Env.WorkDir); after != before {
					t.Errorf("%s: %v changed the scope:\n%s\n→\n%s", when, args, before, after)
				}
			}
		}
		if exists(repo) {
			t.Fatalf("%s: the cache lock was taken", when)
		}
	}
	check("empty")
	if strings.Contains(tree(t, app.Env.Home, app.Env.WorkDir), ".lck") {
		t.Fatal("a lock file was created")
	}
	if code := app.Run([]string{"install", helloPack, "--yes"}); code != 0 {
		t.Fatal(errb)
	}
	check("installed")

	// None of them waits for the scope; MCP waits only for the cache and
	// keeps it locked until the plan has been computed.
	hold(t, scopeGuard(app))
	check("scope locked")
	before := tree(t, app.Env.Home, app.Env.WorkDir)
	release := hold(t, repo)
	time.AfterFunc(200*time.Millisecond, release)
	out.Reset()
	planLocked := false // at the last read of the environment, which the plan makes
	app.Env.Getenv = func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			planLocked = held(t, repo)
		}
		return ""
	}
	if code := app.Run(mcp("plan_install", `{"pack":"github:me/packs//hello"}`)); code != 0 {
		t.Fatal(errb)
	}
	if !planLocked {
		t.Error("MCP must keep the repo locked until the plan has been computed")
	}
	if got := out.String(); !strings.Contains(got, "is changing github:me/packs; waiting...") || !strings.Contains(got, "nothing was changed") {
		t.Errorf("mcp plan_install: %s", got)
	}
	if held(t, repo) {
		t.Error("MCP must release the cache lock")
	}
	if after := tree(t, app.Env.Home, app.Env.WorkDir); after != before {
		t.Error("MCP changed the scope")
	}
}
