package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/durable"
	"github.com/atlana-ai-hq/atlana-station/internal/installer"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
)

// stopAsTold makes a child process stop before its first operation op on a path
// with the given suffix (STATION_TEST_STOP="how op suffix"): "kill" dies there
// as with SIGKILL, "cancel" waits for a signal to end its context, and "pause"
// waits for the file STATION_TEST_GO.
func stopAsTold(app *App) {
	how, rest, _ := strings.Cut(os.Getenv("STATION_TEST_STOP"), " ")
	op, suffix, ok := strings.Cut(rest, " ")
	if !ok {
		return
	}
	stopped := false
	durable.Step = func(o, path string) error {
		if stopped || o != op || !strings.HasSuffix(filepath.ToSlash(path), suffix) {
			return nil
		}
		stopped = true
		fmt.Println("stopped here")
		switch how {
		case "kill":
			p, _ := os.FindProcess(os.Getpid())
			_ = p.Kill()
			select {}
		case "cancel":
			<-app.interrupts.ctx.Done()
		case "pause":
			for !exists(os.Getenv("STATION_TEST_GO")) {
				time.Sleep(5 * time.Millisecond)
			}
		}
		return nil
	}
}

// stopped starts a station that stops at a point, and waits until it's there.
func stopped(t *testing.T, home, stop string, args ...string) (cmd *exec.Cmd, out *syncBuffer, goOn func()) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "go")
	t.Setenv("STATION_TEST_STOP", stop)
	t.Setenv("STATION_TEST_GO", file)
	cmd, out = station(t, home, args...)
	waitFor(t, out, "stopped here")
	os.Unsetenv("STATION_TEST_STOP")
	return cmd, out, func() {
		if err := os.WriteFile(file, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func exitCode(t *testing.T, cmd *exec.Cmd, out *syncBuffer) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		return cmd.ProcessState.ExitCode()
	case <-time.After(30 * time.Second):
		t.Fatalf("it didn't end:\n%s", out)
		return 0
	}
}

func run(t *testing.T, home string, args ...string) (int, string) {
	t.Helper()
	cmd, out := station(t, home, args...)
	return exitCode(t, cmd, out), out.String()
}

var installHello = []string{"install", helloPack, "--only", "skills", "--agent", "claude", "--yes"}

const helloSkill = ".claude/skills/conventional-commit-message/SKILL.md"

func userLock(home string) string {
	return lockfile.UserPath(home, "")
}

func needSignals(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || signal.Ignored(os.Interrupt) {
		t.Skip("can't send an interrupt here")
	}
}

// leftovers lists what a finished change must not leave.
func leftovers(t *testing.T, home string) []string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(tree(t, home), "\n") {
		path, _, _ := strings.Cut(l, " ")
		if b := filepath.Base(path); strings.HasPrefix(b, durable.TempPrefix) || b == ".atlana.lock.pending" {
			out = append(out, path)
		}
	}
	return out
}

func TestRepairAfterAKill(t *testing.T) {
	home := t.TempDir()
	skill := filepath.Join(home, filepath.FromSlash(helloSkill))
	cmd, out, _ := stopped(t, home, "kill rename "+helloSkill, installHello...)
	if code := exitCode(t, cmd, out); code == 0 || exists(skill) || exists(userLock(home)) {
		t.Fatalf("want a process killed before the first file: %d\n%s", code, out)
	}

	broken := tree(t, home)
	if code, s := run(t, home, "status"); code != 0 || !strings.Contains(s, "station repair --scope user") {
		t.Errorf("status must warn: %d\n%s", code, s)
	}
	if code, s := run(t, home, "repair", "--dry-run"); code != 0 || !strings.Contains(s, "SKILL.md") {
		t.Errorf("repair --dry-run: %d\n%s", code, s)
	}
	if tree(t, home) != broken {
		t.Error("status or --dry-run changed something")
	}
	for _, args := range [][]string{installHello, {"uninstall", "hello", "--yes"}} {
		if code, s := run(t, home, args...); code != 1 || !strings.Contains(s, "station repair --scope user") {
			t.Errorf("%s must refuse: %d\n%s", args[0], code, s)
		}
	}

	if code, s := run(t, home, "repair", "--yes"); code != 0 {
		t.Fatalf("repair: %d\n%s", code, s)
	}
	if !exists(skill) || len(leftovers(t, home)) != 0 {
		t.Errorf("left: %v", leftovers(t, home))
	}
	if code, s := run(t, home, "repair"); code != 0 || !strings.Contains(s, "nothing to repair") {
		t.Errorf("second repair: %d\n%s", code, s)
	}
	if code, s := run(t, home, "uninstall", "hello", "--yes"); code != 0 || exists(skill) {
		t.Errorf("uninstall: %d\n%s", code, s)
	}
}

func TestRepairKeepsEditsAndExits3(t *testing.T) {
	home := t.TempDir()
	skill := filepath.Join(home, filepath.FromSlash(helloSkill))
	cmd, out, _ := stopped(t, home, "kill rename "+helloSkill, installHello...)
	exitCode(t, cmd, out)
	if err := os.WriteFile(skill, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, s := run(t, home, "repair", "--yes"); code != 3 || !strings.Contains(s, "kept") {
		t.Errorf("want exit 3: %d\n%s", code, s)
	}
	if raw, _ := os.ReadFile(skill); string(raw) != "mine" {
		t.Errorf("the edit is gone: %q", raw)
	}
	if code, s := run(t, home, "repair", "--yes"); code != 0 {
		t.Errorf("the conflict was reported already: %d\n%s", code, s)
	}
	if code, s := run(t, home, "uninstall", "hello", "--yes"); code == 0 && !exists(skill) {
		t.Errorf("uninstall deleted the edit: %s", s)
	}
}

func TestRepairRestoresACorruptLock(t *testing.T) {
	app, _, _ := newApp(t)
	home := app.Env.Home
	authoring := filepath.Join(filepath.Dir(helloPack), "authoring")
	for _, pack := range []string{helloPack, authoring} {
		if code, s := run(t, home, "install", pack, "--only", "skills", "--agent", "claude", "--yes"); code != 0 {
			t.Fatal(s)
		}
	}
	if err := os.WriteFile(userLock(home), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, s := run(t, home, installHello...); code != 1 || !strings.Contains(s, "station repair --scope user") {
		t.Errorf("install must refuse: %d\n%s", code, s)
	}
	if code, s := run(t, home, "repair", "--yes"); code != 0 {
		t.Fatalf("%d\n%s", code, s)
	}
	lock, err := lockfile.Load(installer.LockPath(adapter.ScopeUser, app.Env))
	if err != nil || len(lock.Entries) != 1 || lock.Entries[0].Pack != "hello" {
		t.Errorf("want the backup, from before the last install: %+v %v", lock, err)
	}
}

// Ctrl+C while preparing undoes everything; SIGTERM is the same.
func TestInterruptBeforeTheCommit(t *testing.T) {
	needSignals(t)
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		home := t.TempDir()
		// The new lockfile is staged by then, so there's something to clean up.
		cmd, out, _ := stopped(t, home, "cancel rename .atlana.lock.pending", installHello...)
		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		if code := exitCode(t, cmd, out); code != 130 || !strings.Contains(out.String(), "interrupted; nothing was changed") {
			t.Errorf("%v: want exit 130, got %d\n%s", sig, code, out)
		}
		if exists(filepath.Join(home, ".claude")) || exists(userLock(home)) || len(leftovers(t, home)) != 0 {
			t.Errorf("%v: left behind:\n%s", sig, tree(t, home))
		}
	}
}

// Ctrl+C during the commit lets it finish.
func TestInterruptDuringTheCommit(t *testing.T) {
	needSignals(t)
	home := t.TempDir()
	cmd, out, goOn := stopped(t, home, "pause rename "+helloSkill, installHello...)
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "press Ctrl+C again to force")
	goOn()
	if code := exitCode(t, cmd, out); code != 0 {
		t.Errorf("want it to finish: %d\n%s", code, out)
	}
	if !exists(filepath.Join(home, filepath.FromSlash(helloSkill))) || !exists(userLock(home)) || len(leftovers(t, home)) != 0 {
		t.Errorf("not finished:\n%s", tree(t, home))
	}
}

// A second Ctrl+C stops at once, and repair finishes the change.
func TestSecondInterruptLeavesTheChangeForRepair(t *testing.T) {
	needSignals(t)
	home := t.TempDir()
	cmd, out, _ := stopped(t, home, "pause rename "+helloSkill, installHello...)
	for i := range 2 {
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			waitFor(t, out, "press Ctrl+C again to force")
		}
	}
	if code := exitCode(t, cmd, out); code != 130 {
		t.Errorf("want exit 130, got %d\n%s", code, out)
	}
	if !exists(lockfile.PendingPath(userLock(home))) {
		t.Fatal("the pending file must stay")
	}
	if code, s := run(t, home, "repair", "--yes"); code != 0 || !exists(filepath.Join(home, filepath.FromSlash(helloSkill))) {
		t.Errorf("repair: %d\n%s", code, s)
	}
}

func TestRepairUsage(t *testing.T) {
	for _, args := range [][]string{{"repair", "hello"}, {"repair", "--scope", "x"}} {
		app, _, _ := newApp(t)
		if code := app.Run(args); code != 2 {
			t.Errorf("%v: code=%d", args, code)
		}
	}
	app, _, _ := newApp(t)
	if code := app.Run([]string{"repair"}); code != 0 {
		t.Errorf("nothing to repair is fine: %d", code)
	}
	if _, err := os.Stat(userLock(app.Env.Home)); !errors.Is(err, os.ErrNotExist) {
		t.Error("it made a lockfile")
	}
}

func TestTipToIgnoreLocalState(t *testing.T) {
	app, out, _ := newApp(t)
	const tip = "tip: add these to .gitignore"
	install := func(scope string) string {
		t.Helper()
		out.Reset()
		if code := app.Run(append(installHello, "--scope", scope)); code != 0 {
			t.Fatal(code)
		}
		app.Run([]string{"uninstall", "hello", "--yes", "--scope", scope})
		return out.String()
	}
	if strings.Contains(install("project"), tip) {
		t.Error("no tip outside Git")
	}
	if err := os.Mkdir(filepath.Join(app.Env.WorkDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(install("project"), tip) {
		t.Error("want the tip in a Git project")
	}
	if strings.Contains(install("user"), tip) {
		t.Error("the user scope isn't in the project")
	}
	if err := os.WriteFile(filepath.Join(app.Env.WorkDir, ".gitignore"), []byte(".atlana.lock.*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(install("project"), tip) {
		t.Error("it's ignored already")
	}
}
