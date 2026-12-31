package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

var checks = map[string]func(*env) error{
	"pack":              checkPack,
	"catalogue":         checkCatalogue,
	"catalogue-refused": checkCatalogueRefused,
	"moons":             checkMoons,
	"memory":            checkMemory,
	"refusals":          checkRefusals,
	"rollback":          checkRollback,
}

const (
	packName = "basalto-memory"
	settings = `{"theme":"dark"}`
)

// A made-up key in a known shape, in two parts so scanners don't flag it.
var fakeKey = "AKIA" + "COMPATFAKEKEY123"

func (e *env) install() error {
	if err := write(e.home, map[string]string{".claude/settings.json": settings, ".claude/CLAUDE.md": "mine\n"}); err != nil {
		return err
	}
	return e.want("", nil, "station", "install", e.set.pack, "--agent", "claude", "--scope", "user", "--only", "hooks,mcp", "--yes")
}

// uninstalled checks that uninstall took out the pack and nothing else.
func (e *env) uninstalled() error {
	var got map[string]any
	b, err := os.ReadFile(filepath.Join(e.home, ".claude", "settings.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &got); err != nil {
		return err
	}
	// An empty hooks object may stay: it does nothing.
	if h, ok := got["hooks"].(map[string]any); ok && len(h) == 0 {
		delete(got, "hooks")
	}
	if len(got) != 1 || got["theme"] != "dark" {
		return fmt.Errorf("uninstall changed the user's settings: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(e.home, ".claude", "CLAUDE.md")); string(b) != "mine\n" {
		return fmt.Errorf("uninstall changed CLAUDE.md: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(e.home, ".claude.json")); bytes.Contains(b, []byte("basalto")) {
		return fmt.Errorf("uninstall left the MCP server: %s", b)
	}
	return nil
}

// hooks runs what Claude Code would run for a short session.
func (e *env) hooks() error {
	b, err := os.ReadFile(filepath.Join(e.home, ".claude", "settings.json"))
	if err != nil {
		return err
	}
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	for _, h := range []struct {
		event string
		extra map[string]any
	}{
		{"SessionStart", map[string]any{"source": "startup"}},
		{"UserPromptSubmit", map[string]any{"prompt": "Paint the widget teal. The key is " + fakeKey}},
		{"PostToolUse", map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": filepath.Join(e.project, "widget.txt")}}},
		{"PostToolUseFailure", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make widget"}, "error": "Exit code 2\nwidget-press is jammed"}},
		{"SessionEnd", map[string]any{"reason": "other"}},
	} {
		payload := map[string]any{"hook_event_name": h.event, "session_id": "compat-session", "cwd": e.project}
		for k, v := range h.extra {
			payload[k] = v
		}
		in, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		ran := false
		for _, group := range s.Hooks[h.event] {
			for _, c := range group.Hooks {
				ran = true
				if err := e.want(string(in), nil, "/bin/sh", "-c", c.Command); err != nil {
					return fmt.Errorf("%s hook: %w", h.event, err)
				}
			}
		}
		if !ran {
			return fmt.Errorf("the pack installed no %s hook", h.event)
		}
	}
	return nil
}

// remembers checks that recall in a namespace answers with want. The answer
// repeats the question, so want must not be part of it.
func (e *env) remembers(namespace, question, want string) error {
	if strings.Contains(question, want) {
		return fmt.Errorf("the question %q gives away %q", question, want)
	}
	out, err := e.recall(namespace, question)
	if err != nil {
		return err
	}
	if !strings.Contains(out, want) {
		return fmt.Errorf("recall %q doesn't return %q:\n%s", question, want, out)
	}
	if strings.Contains(out, fakeKey) {
		return errors.New("recall returned the key")
	}
	return nil
}

func (e *env) recall(namespace, question string) (string, error) {
	return e.try(question, "basalto", "recall", "--write", namespace, "--read", namespace, "--max-tokens", "800")
}

// checkPack: Station installs Basalto's pack, its hooks record a session, the
// session comes back redacted and only in its namespace, and uninstall leaves
// the user's files as they were.
func checkPack(e *env) error {
	if err := e.install(); err != nil {
		return err
	}
	if err := e.hooks(); err != nil {
		return err
	}
	if err := e.remembers("shared", "teal", "Paint the widget"); err != nil {
		return err
	}
	if err := e.remembers("shared", "jammed", "widget-press"); err != nil {
		return err
	}
	out, err := e.recall("elsewhere", "teal")
	if err != nil {
		return err
	}
	if strings.Contains(out, "Paint") {
		return fmt.Errorf("another namespace can read the session:\n%s", out)
	}
	if err := e.want("", nil, "basalto", "doctor"); err != nil {
		return err
	}
	if err := e.want("", nil, "station", "uninstall", packName, "--scope", "user", "--yes"); err != nil {
		return err
	}
	return e.uninstalled()
}

// catalogue fetches the pinned commit of the public catalogue.
func (e *env) catalogue() (string, error) {
	dir := filepath.Join(e.project, "constellations")
	for _, args := range [][]string{
		{"init", "-q", dir},
		{"-C", dir, "fetch", "-q", "--depth", "1", "https://" + org + "constellations", e.set.Constellations},
		{"-C", dir, "checkout", "-q", "FETCH_HEAD"},
	} {
		if _, err := e.try("", "git", args...); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, "constellations.json"), nil
}

// checkCatalogue: Station accepts the catalogue and every entry in it, and so
// does Moons when the set has one.
func checkCatalogue(e *env) error {
	file, err := e.catalogue()
	if err != nil {
		return err
	}
	for _, p := range []string{"station", "moons"} {
		if *e.set.version(p) == "" {
			continue
		}
		if err := e.want("", nil, p, "constellations", "check", file); err != nil {
			return err
		}
	}
	return nil
}

func checkCatalogueRefused(e *env) error {
	file, err := e.catalogue()
	if err != nil {
		return err
	}
	return e.refuse("'role' not allowed", "station", "constellations", "check", file)
}

// A moon as people write one: init would ask for its provider's login. It uses
// `access`, the newest key of the moon format (Station v0.1.28).
const writer = `apiVersion: moons/v1
name: writer
provider: claude
access: write
role: worker
context: {max_tokens: 60000}
goals: {purpose: Write code., tasks: [write]}
`

const team = `apiVersion: moons/v1
kind: team
orchestrator: {default: lead}
moons:
  - name: lead
    provider: local
    endpoint: http://127.0.0.1:9/v1
    role: orchestrator
    purpose: Plan the work.
    tasks: [Turn a goal into a plan]
  - name: dev
    provider: local
    endpoint: http://127.0.0.1:9/v1
    role: worker
    purpose: Build what the plan asks.
    tasks: [Write the code]
`

// checkMoons: each product accepts the moon files the other one writes, and
// `station moons` hands over to Moons.
func checkMoons(e *env) error {
	if err := write(e.home, map[string]string{"team.yaml": team}); err != nil {
		return err
	}
	if err := e.want("", nil, "moons", "init", "--team", filepath.Join(e.home, "team.yaml")); err != nil {
		return err
	}
	moonsDir := filepath.Join(e.project, ".moons", "moons")
	if err := write(moonsDir, map[string]string{"writer/moon.yaml": writer}); err != nil {
		return err
	}
	for _, name := range []string{"lead", "dev", "writer"} {
		if err := e.want("", nil, "station", "validate", filepath.Join(moonsDir, name)); err != nil {
			return err
		}
	}
	if err := e.want("", nil, "station", "new", "moon", "scribe", "--provider", "local", "--endpoint", "http://127.0.0.1:9/v1",
		"--purpose", "Write notes.", "--task", "Summarize"); err != nil {
		return err
	}
	if !exists(filepath.Join(moonsDir, "scribe", "moon.yaml")) {
		return errors.New("station new moon wrote nothing in .moons/moons/scribe")
	}
	if err := e.want("", nil, "moons", "validate"); err != nil {
		return err
	}
	return e.want("", []string{`"scribe"`, `"state": "ready"`}, "station", "moons", "doctor", "--json")
}

var taskID = regexp.MustCompile(`\(task (t_[0-9a-f]+)`)

// checkMemory: Moons runs a plan's stream as a task whose model, a fake local
// server, gets Basalto's brief and searches Basalto through MCP. The task's
// change is merged, and Basalto imports what the moon's chat logged.
func checkMemory(e *env) error {
	if err := e.want("", nil, "basalto", "record", "decision", "--session", "compat", "--key", "widget.color", "The widget is teal"); err != nil {
		return err
	}
	m := startModel()
	defer m.close()
	head := "apiVersion: moons/v1\nprovider: local\nendpoint: " + m.url() + "\nmodel: fake\ncontext: {max_tokens: 60000}\n"
	if err := write(e.project, map[string]string{
		".moons/moons/lead/moon.yaml":                      head + "name: lead\nrole: orchestrator\ngoals: {purpose: Plan., tasks: [plan]}\n",
		".moons/moons/dev/moon.yaml":                       head + "name: dev\nrole: worker\ngoals: {purpose: Build., tasks: [build]}\nmemory: {mode: shared}\nscripts:\n  - {name: paint, run: sh -c 'echo painted > widget.txt'}\n",
		".plan/plan.yml":                                   "version: 2\n",
		".plan/stories/US-1/README.md":                     "# US-1: Widget\n\n**Depends on:** None\n",
		".plan/stories/US-1/streams/1/README.md":           "# US-1 · Stream 1: Paint\n\n**Depends on:** None\n",
		".plan/stories/US-1/streams/1/milestones/1/1.1.md": "- [ ] Paint the widget\n",
	}); err != nil {
		return err
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "start"}} {
		if _, err := e.try("", "git", args...); err != nil {
			return err
		}
	}
	if err := e.want("", nil, "moons", "validate"); err != nil {
		return err
	}
	stop, err := e.serve()
	if err != nil {
		return err
	}
	defer stop()
	out, err := e.try("", "moons", "roles", "distribute")
	if err != nil {
		return err
	}
	id := taskID.FindStringSubmatch(out)
	if id == nil {
		return fmt.Errorf("moons started no task: %s", out)
	}
	person, err := e.attach()
	if err != nil {
		return err
	}
	defer person.leave()
	// Two questions, the script and Basalto's MCP server; --auto-approve then
	// merges the task when it reports.
	merged := func() bool { return exists(filepath.Join(e.project, "widget.txt")) }
	if !person.approve(30*time.Second, merged) {
		show, _ := e.try("", "moons", "tasks", "show", id[1])
		return fmt.Errorf("the task's change wasn't merged\n%s\n%s", show, m.seen())
	}
	if err := m.check(); err != nil {
		return err
	}
	// A message in the moon's own chat, for the log Basalto imports.
	person.press(" Remember the brass gasket\r")
	logged := func() bool {
		b, _ := os.ReadFile(filepath.Join(e.project, ".moons", "state", "moons", "dev", "log.jsonl"))
		return bytes.Contains(b, []byte("brass gasket")) && bytes.Contains(b, []byte(`"assistant"`))
	}
	if !waitFor(15*time.Second, logged) {
		return errors.New("the message to dev isn't in its log")
	}
	if err := stop(); err != nil {
		return err
	}
	return e.importMoons()
}

// importMoons: Basalto reads the log format Moons writes today.
func (e *env) importMoons() error {
	root := filepath.Join(e.project, ".moons")
	out, err := e.try("", "basalto", "import", "moons", "--root", root)
	if err != nil {
		return err
	}
	if strings.Contains(out, "warning") {
		return fmt.Errorf("basalto can't read everything Moons wrote:\n%s", out)
	}
	return e.remembers("shared", "brass", "gasket")
}

// serve starts `moons serve`; stop ends it and waits.
func (e *env) serve() (stop func() error, err error) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := e.command(ctx, "", "moons", "serve", "--auto-approve")
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stopped := false
	stop = func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			return fmt.Errorf("moons serve: %w\n%s", err, log.String())
		}
		return nil
	}
	socket := func() bool {
		s, _ := filepath.Glob(filepath.Join(e.runtime, "atlana-moons", "*.sock"))
		return len(s) > 0
	}
	if !waitFor(20*time.Second, socket) {
		return nil, fmt.Errorf("moons serve didn't start: %v\n%s", stop(), log.String())
	}
	return stop, nil
}

func waitFor(limit time.Duration, ok func() bool) bool {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return ok()
}

// checkRefusals: a format from the future is refused by name, not misread.
func checkRefusals(e *env) error {
	if err := write(e.project, map[string]string{
		"pack/atlana.yaml":            "apiVersion: atlana/v9\nkind: Pack\nname: future\nversion: 1.0.0\ndescription: From the future.\n",
		".moons/moons/late/moon.yaml": "apiVersion: moons/v9\nname: late\nprovider: local\nendpoint: http://127.0.0.1:9/v1\ngoals: {purpose: P., tasks: [t]}\n",
		"future.json":                 `{"v": 9, "entries": []}`,
	}); err != nil {
		return err
	}
	for _, c := range []struct {
		reason string
		cmd    []string
	}{
		{"apiVersion", []string{"station", "validate", "pack"}},
		{"apiVersion", []string{"station", "validate", ".moons/moons/late"}},
		{"apiVersion", []string{"moons", "validate"}},
		{"/v", []string{"station", "constellations", "check", "future.json"}},
	} {
		if err := e.refuse(c.reason, c.cmd[0], c.cmd[1:]...); err != nil {
			return err
		}
	}
	// Basalto skips log lines it doesn't know, and says so.
	root := filepath.Join(e.project, "later")
	if err := write(root, map[string]string{
		"moons/m/moon.yaml":       "name: m\nmemory: {mode: shared}\n",
		"state/moons/m/log.jsonl": `{"v":9,"ts":"2026-01-01T00:00:00Z","session_id":"s","role":"user","text":"from the future"}` + "\n",
	}); err != nil {
		return err
	}
	return e.want("", []string{"unknown v 9", "0 imported"}, "basalto", "import", "moons", "--root", root)
}

// checkRollback: older versions can take over what the current ones wrote.
func checkRollback(e *env) error {
	if err := e.install(); err != nil {
		return err
	}
	if err := e.hooks(); err != nil {
		return err
	}
	for p, at := range e.set.BackTo {
		if err := e.link(p, at); err != nil {
			return err
		}
	}
	if err := e.remembers("shared", "teal", "Paint the widget"); err != nil {
		return err
	}
	if err := e.want("", []string{packName}, "station", "status"); err != nil {
		return err
	}
	if err := e.want("", nil, "station", "uninstall", packName, "--scope", "user", "--yes"); err != nil {
		return err
	}
	return e.uninstalled()
}
