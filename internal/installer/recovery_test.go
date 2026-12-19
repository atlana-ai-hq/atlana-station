package installer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/durable"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// killed is what Step panics with: nothing after it runs, as in a real kill.
type killed struct{}

// runUntil runs do and stops it at its nth operation on files: mode "kill"
// dies before it, "torn" dies halfway through writing a temp file and "fail"
// makes the operation return an error. It says whether it got that far.
func runUntil(t *testing.T, n int, mode string, do func() error) (stopped bool, err error) {
	t.Helper()
	i := 0
	durable.Step = func(op, path string) error {
		if mode == "torn" && op != "sync" {
			return noSync(op, path) // the same as "kill" there
		}
		if i++; i == n {
			stopped = true
			switch mode {
			case "fail":
				return errors.New("injected")
			case "torn":
				if st, err := os.Stat(path); op == "sync" && err == nil {
					if err := os.Truncate(path, st.Size()/2); err != nil {
						t.Error(err)
					}
				}
			}
			panic(killed{})
		}
		return noSync(op, path)
	}
	defer func() {
		durable.Step = noSync
		if r := recover(); r != nil && r != (killed{}) {
			panic(r)
		}
	}()
	err = do() // not "return false, do()": that would reset stopped
	return stopped, err
}

// tree is the project without the backup of the lockfile, which says one
// version less when a run never got to replace it.
func tree(t *testing.T, f fixture) string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(snapshot(t, f.env.WorkDir), "\n") {
		if !strings.Contains(l, ".atlana.lock.bak ") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// saved keeps a copy of the project and returns how to go back to it. Only what
// differs is written again: thousands of runs start from here.
func saved(t *testing.T, f fixture) func() {
	t.Helper()
	type node struct {
		mode fs.FileMode
		raw  string
	}
	read := func() (map[string]node, []string) {
		nodes, order := map[string]node{}, []string(nil)
		err := filepath.WalkDir(f.env.WorkDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			st, err := d.Info()
			if err != nil {
				return err
			}
			n := node{mode: st.Mode()}
			if st.Mode().IsRegular() {
				raw, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				n.raw = string(raw)
			}
			nodes[p], order = n, append(order, p)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return nodes, order
	}
	keep, order := read()
	return func() {
		now, paths := read()
		for _, p := range slices.Backward(paths) {
			if now[p] != keep[p] && !(now[p].mode.IsDir() && keep[p].mode.IsDir()) {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				delete(now, p)
			}
		}
		for _, p := range order {
			n := keep[p]
			if now[p] == n {
				continue
			}
			var err error
			if n.mode.IsDir() {
				err = os.MkdirAll(p, 0o755)
			} else {
				err = os.WriteFile(p, []byte(n.raw), 0o600)
			}
			if err == nil {
				err = os.Chmod(p, n.mode.Perm()) // exact, whatever the umask
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

// diff shows only the lines that differ.
func diff(got, want string) string {
	var out []string
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for _, l := range g {
		if !slices.Contains(w, l) {
			out = append(out, "+ "+l)
		}
	}
	for _, l := range w {
		if !slices.Contains(g, l) {
			out = append(out, "- "+l)
		}
	}
	return strings.Join(out, "\n")
}

var repairPlans = map[string]int{} // how many each test made

// planRepair plans a repair, giving it the pack if it asks and pack isn't nil.
func (f fixture) planRepair(t *testing.T, pack *manifest.Pack) *Plan {
	t.Helper()
	req := RepairRequest{Scope: adapter.ScopeProject, Env: f.env, Now: now}
	// The snapshots are most of the cost of a test with thousands of repairs, so
	// after the first 20 of a test only one in 10 checks that planning is pure.
	repairPlans[t.Name()]++
	check := repairPlans[t.Name()] <= 20 || repairPlans[t.Name()]%10 == 0
	before := ""
	if check {
		before = snapshot(t, f.env.WorkDir)
	}
	p, err := PlanRepair(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Needs) > 0 {
		req.Packs = map[string]*manifest.Pack{}
		for _, s := range p.Needs {
			req.Packs[s] = pack
		}
		if p, err = PlanRepair(req); err != nil {
			t.Fatal(err)
		}
	}
	if check && snapshot(t, f.env.WorkDir) != before {
		t.Fatal("PlanRepair wrote something")
	}
	return p
}

func (f fixture) repair(t *testing.T, pack *manifest.Pack) *Plan {
	t.Helper()
	p := f.planRepair(t, pack)
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f fixture) pendingPath() string {
	return lockfile.PendingPath(LockPath(adapter.ScopeProject, f.env))
}

// checkHooks fails if a hook is visible to the dispatcher, or a config calls
// the dispatcher, without the files they need.
func checkHooks(t *testing.T, f fixture, when string) {
	t.Helper()
	dirs := filepath.Join(f.env.WorkDir, ".atlana", "hooks")
	found, _ := filepath.Glob(filepath.Join(dirs, "*", "*", "*", "hook.yaml"))
	agents := map[string]bool{}
	for _, h := range found {
		if !exists(filepath.Join(filepath.Dir(h), "run.sh")) {
			t.Errorf("%s: %s has no script", when, h)
		}
		rel, _ := filepath.Rel(dirs, h)
		agents[strings.Split(filepath.ToSlash(rel), "/")[0]] = true
	}
	for agent, cfg := range map[string]string{
		"claude": ".claude/settings.json", "codex": ".codex/hooks.json", "cursor": ".cursor/hooks.json",
		"antigravity": ".agents/hooks.json", "opencode": ".opencode/plugins",
	} {
		raw, err := os.ReadFile(filepath.Join(f.env.WorkDir, filepath.FromSlash(cfg)))
		plugins, _ := filepath.Glob(filepath.Join(f.env.WorkDir, filepath.FromSlash(cfg), "*.js"))
		if (err == nil && strings.Contains(string(raw), "hook dispatch") || len(plugins) > 0) && !agents[agent] {
			t.Errorf("%s: %s calls hooks that aren't there", when, cfg)
		}
	}
}

// change is an interruptible operation on a project that is already set up.
type change struct {
	name string
	f    fixture
	plan func(*testing.T) *Plan
}

var everyAgent = []string{"antigravity", "claude", "codex", "crush", "cursor", "opencode"}

var everyModule = []manifest.Module{manifest.ModuleRules, manifest.ModuleSkills, manifest.ModuleAgents, manifest.ModuleHooks, manifest.ModuleCommands, manifest.ModuleMCP}

// fullPack has every module, with skills and servers named alpha/demo and "drop".
func fullPack(t *testing.T) fixture {
	t.Helper()
	f := emptied(t)
	write(t, filepath.Join(f.pack.Dir, "skills", "drop", "SKILL.md"), "---\nname: drop\ndescription: d\n---\n")
	write(t, filepath.Join(f.pack.Dir, "mcp.json"), `{"mcpServers": {"demo": {"command": "npx", "env": {"TOKEN": "${TOKEN}"}}, "drop": {"command": "b"}}}`)
	f.pack.Modules.Skills = []string{"alpha", "drop"}
	f.pack.Modules.MCP = []string{"demo", "drop"}
	return f
}

// nextVersion changes, adds and drops items, and empties the commands and agents modules.
func nextVersion(t *testing.T, f fixture) {
	t.Helper()
	write(t, filepath.Join(f.pack.Dir, "skills", "alpha", "SKILL.md"), "---\nname: alpha\ndescription: v2\n---\n")
	write(t, filepath.Join(f.pack.Dir, "skills", "fresh", "SKILL.md"), "---\nname: fresh\ndescription: new\n---\n")
	write(t, filepath.Join(f.pack.Dir, "hooks", "guard", "run.sh"), "#!/bin/sh\nexit 3\n")
	write(t, filepath.Join(f.pack.Dir, "mcp.json"), `{"mcpServers": {"demo": {"command": "v2"}, "fresh": {"command": "c"}}}`)
	f.pack.Version = "0.2.0"
	f.pack.Modules.Skills = []string{"alpha", "fresh"}
	f.pack.Modules.MCP = []string{"demo", "fresh"}
	f.pack.Modules.Hooks = []string{"guard"}
	f.pack.Modules.Commands, f.pack.Modules.Agents = nil, nil
}

func changes(t *testing.T, ids ...string) []change {
	t.Helper()
	if len(ids) == 0 {
		ids = everyAgent
	}
	install := func(f fixture) func(*testing.T) *Plan {
		return func(t *testing.T) *Plan {
			return f.planScope(t, adapter.ScopeProject, everyModule, ids...)
		}
	}
	uninstall := func(f fixture) func(*testing.T) *Plan {
		return func(t *testing.T) *Plan {
			p, err := PlanUninstall(f.pack.Name, nil, adapter.ScopeProject, f.env)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
	}
	userConfig := func(f fixture) {
		write(t, filepath.Join(f.env.WorkDir, ".claude", "settings.json"), `{"theme": "dark", "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "mine"}]}]}}`)
		write(t, filepath.Join(f.env.WorkDir, ".codex", "config.toml"), "# mine\nmodel = \"x\"\n\n[mcp_servers.mine]\ncommand = \"m\"\n")
		os.Chmod(filepath.Join(f.env.WorkDir, ".codex", "config.toml"), 0o600)
	}
	must := func(f fixture) {
		p := install(f)(t)
		if len(p.Conflicts) > 0 {
			t.Fatal(p.Conflicts)
		}
		if err := Apply(p, now); err != nil {
			t.Fatal(err)
		}
	}

	first := fullPack(t)
	userConfig(first)

	// Another pack owns the same items, so its hashes have to follow.
	shared := func() fixture {
		a, b := fullPack(t), fullPack(t)
		b.env, b.pack.Name = a.env, "other"
		userConfig(a)
		must(a)
		must(b)
		return a
	}
	update := shared()
	nextVersion(t, update)
	alone := fullPack(t)
	must(alone)
	aloneUpdate := fullPack(t)
	must(aloneUpdate)
	nextVersion(t, aloneUpdate)
	aloneUpdate.pack.Modules.MCP, aloneUpdate.pack.Modules.Rules = nil, nil
	sharedOut := shared()
	return []change{
		{"install", first, install(first)},
		{"update", aloneUpdate, install(aloneUpdate)},
		{"update shared", update, install(update)},
		{"uninstall", alone, uninstall(alone)},
		{"uninstall shared", sharedOut, uninstall(sharedOut)},
	}
}

// A run stopped at any point and then repaired ends as one that wasn't stopped.
func TestRepairAfterAnInterruptionAnywhere(t *testing.T) {
	for _, c := range changes(t) {
		t.Run(c.name, func(t *testing.T) {
			reset := saved(t, c.f)
			initial := tree(t, c.f)
			p := c.plan(t)
			if len(p.Conflicts) > 0 {
				t.Fatal(p.Conflicts)
			}
			if err := Apply(p, now); err != nil {
				t.Fatal(err)
			}
			final := tree(t, c.f)
			if strings.Contains(final, durable.TempPrefix) || exists(c.f.pendingPath()) {
				t.Fatalf("left behind:\n%s", final)
			}
			checkHooks(t, c.f, "final")
			for _, mode := range []string{"kill", "torn", "fail"} {
				forward, steps := 0, 0
				for n := 1; ; n++ {
					when := fmt.Sprintf("%s at %d", mode, n)
					reset()
					p := c.plan(t)
					stopped, err := runUntil(t, n, mode, func() error { return Apply(p, now) })
					if !stopped {
						break
					}
					steps++
					if mode == "fail" && err == nil {
						t.Fatalf("%s: no error", when)
					}
					checkHooks(t, c.f, when)
					pending := exists(c.f.pendingPath())
					if pending {
						if _, err := PlanInstall(InstallRequest{Pack: c.f.pack, Agents: agents(t, "claude"), Scope: adapter.ScopeProject, Env: c.f.env}); !errors.Is(err, ErrPendingChange) {
							t.Fatalf("%s: install must refuse: %v", when, err)
						}
					}
					if mode == "fail" && !pending {
						if got := tree(t, c.f); got != initial && got != final {
							t.Fatalf("%s: a failed run without a pending file must leave nothing:\n%s", when, diff(got, initial))
						}
					}
					r := c.f.repair(t, c.f.pack)
					if len(r.Kept)+len(r.Unapplied) > 0 {
						t.Fatalf("%s: kept %v, unapplied %v", when, r.Kept, r.Unapplied)
					}
					got := tree(t, c.f)
					if pending {
						forward++
					}
					if got != final && (pending || got != initial) {
						t.Fatalf("%s (pending %v): wrong repair:\n%s", when, pending, diff(got, final))
					}
					if c.f.planRepair(t, nil).NeedsRepair() {
						t.Fatalf("%s: a second repair has something to do", when)
					}
				}
				// Guards against a harness that stops nothing. A failure before the
				// commit undoes itself, so in that mode fewer steps go forward.
				least := steps / 2
				if mode == "fail" {
					least = steps / 4
				}
				few := 20
				if mode == "torn" {
					few = 2 // an uninstall writes little
				}
				if forward < least || steps < few {
					t.Fatalf("%s: only %d of %d steps were repaired forward", mode, forward, steps)
				}
			}
		})
	}
}

// A repair that is stopped too can be run again.
func TestRepairOfAnInterruptedRepair(t *testing.T) {
	// Every pair of steps is too many: these agents cover files, hooks, JSON, TOML and plugins.
	for i, c := range changes(t, "claude", "codex", "opencode") {
		t.Run(c.name, func(t *testing.T) {
			reset := saved(t, c.f)
			if err := Apply(c.plan(t), now); err != nil {
				t.Fatal(err)
			}
			final := tree(t, c.f)
			for n := 5 + i; ; n += 17 {
				reset()
				p := c.plan(t)
				if stopped, _ := runUntil(t, n, "kill", func() error { return Apply(p, now) }); !stopped {
					break
				}
				if !exists(c.f.pendingPath()) {
					continue
				}
				again := saved(t, c.f)
				for m := 1; ; m += 3 {
					again()
					r := c.f.planRepair(t, c.f.pack)
					mode := []string{"kill", "fail"}[m%2]
					stopped, _ := runUntil(t, m, mode, func() error { return Apply(r, now) })
					if !stopped {
						break
					}
					checkHooks(t, c.f, fmt.Sprintf("%d/%d", n, m))
					c.f.repair(t, c.f.pack)
					if got := tree(t, c.f); got != final {
						t.Fatalf("killed at %d and %d: wrong repair:\n%s", n, m, diff(got, final))
					}
				}
			}
		})
	}
}

// stopAt kills c's Apply right before its nth op, optionally on a given path.
func stopAt(t *testing.T, p *Plan, op, suffix string) {
	t.Helper()
	stopped := false
	func() {
		defer func() {
			durable.Step = noSync
			if r := recover(); r != nil && r != (killed{}) {
				panic(r)
			}
		}()
		durable.Step = func(o, path string) error {
			if o == op && strings.HasSuffix(filepath.ToSlash(path), suffix) {
				stopped = true
				panic(killed{})
			}
			return noSync(o, path)
		}
		_ = Apply(p, now)
	}()
	if !stopped {
		t.Fatalf("never got to %s %s", op, suffix)
	}
}

func TestRepairKeepsWhatSomeoneElseChanged(t *testing.T) {
	a, b := installShared(t, setupShared, manifest.ModuleSkills, "claude")
	for _, f := range []fixture{a, b} {
		f.apply(t, manifest.ModuleMCP, "claude")
	}
	changeItem(t, a, "v2")
	mods := []manifest.Module{manifest.ModuleSkills, manifest.ModuleMCP}
	stopAt(t, a.planScope(t, adapter.ScopeProject, mods, "claude"), "rename", "drop/SKILL.md")

	skill := filepath.Join(a.env.WorkDir, ".claude", "skills", "drop", "SKILL.md")
	cfg := filepath.Join(a.env.WorkDir, ".mcp.json")
	write(t, skill, "mine")
	write(t, cfg, strings.Replace(strings.Replace(read(t, cfg), `"b"`, `"mine"`, 1), "{", `{"theme": "dark",`, 1))
	edited := read(t, cfg)

	p := a.repair(t, a.pack)
	if len(p.Kept) != 2 || len(p.Unapplied) != 0 {
		t.Fatalf("want 2 conflicts: %v %v", p.Kept, p.Unapplied)
	}
	if read(t, skill) != "mine" || read(t, cfg) != edited {
		t.Fatal("the edits must stay")
	}
	for _, f := range []fixture{a, b} {
		if owns(f.entry(t, "claude", manifest.ModuleSkills), skill, "") || owns(f.entry(t, "claude", manifest.ModuleMCP), cfg, "drop") {
			t.Errorf("%s still owns an edited item", f.pack.Name)
		}
		if !owns(f.entry(t, "claude", manifest.ModuleMCP), cfg, "keep") {
			t.Errorf("%s should still own keep", f.pack.Name)
		}
	}
	if a.planRepair(t, nil).NeedsRepair() {
		t.Error("the repair should be over")
	}
	a.uninstall(t)
	b.uninstall(t)
	if read(t, skill) != "mine" || !strings.Contains(read(t, cfg), "mine") {
		t.Error("an uninstall after the repair must keep the edits too")
	}
}

// The user's own additions to a config don't stop the rest of the merge.
func TestRepairMergesIntoAnEditedConfig(t *testing.T) {
	f := fullPack(t)
	mods := []manifest.Module{manifest.ModuleMCP}
	stopAt(t, f.planScope(t, adapter.ScopeProject, mods, "claude", "codex"), "rename", ".mcp.json")
	cfg, toml := filepath.Join(f.env.WorkDir, ".mcp.json"), filepath.Join(f.env.WorkDir, ".codex", "config.toml")
	write(t, cfg, `{"mcpServers": {"mine": {"command": "m"}}}`)
	write(t, toml, "model = \"x\"\n")
	if p := f.repair(t, nil); len(p.Kept)+len(p.Unapplied) != 0 {
		t.Fatalf("%v %v", p.Kept, p.Unapplied)
	}
	for _, want := range []string{"mine", "demo", "drop"} {
		if !strings.Contains(read(t, cfg), `"`+want+`"`) {
			t.Errorf("no %s in\n%s", want, read(t, cfg))
		}
	}
	if got := read(t, toml); !strings.Contains(got, "model = \"x\"") || !strings.Contains(got, "[mcp_servers.demo]") {
		t.Errorf("config.toml:\n%s", got)
	}
	if l := f.lock(t); len(l.Created) != 0 {
		t.Errorf("the user made these files: %v", l.Created)
	}
	f.uninstall(t)
	if !strings.Contains(read(t, cfg), "mine") || read(t, toml) != "model = \"x\"\n" {
		t.Error("the uninstall must leave the user's settings")
	}
}

// Without the temp files and the pack, an install can't go forward; nothing is
// half done, and the lockfile doesn't claim it is.
func TestRepairWithoutThePack(t *testing.T) {
	t.Run("install", func(t *testing.T) {
		f := fullPack(t)
		before := tree(t, f)
		stopAt(t, f.planScope(t, adapter.ScopeProject, everyModule, everyAgent...), "write", hashName("planner.md"))
		p := f.repair(t, nil)
		if len(p.Unapplied) == 0 || len(p.Kept) != 0 || !hasNote(p, "isn't available or changed") {
			t.Fatalf("want items not applied: %v", p.Notes)
		}
		checkHooks(t, f, "repaired")
		if tree(t, f) == before {
			t.Log("nothing was staged yet")
		}
		l := f.lock(t)
		for _, e := range l.Entries {
			for _, file := range e.Files {
				if !exists(file.Path) {
					t.Errorf("the lock claims %s", file.Path)
				}
			}
		}
		f.update(t, "claude") // and the pack can be installed again
	})
	t.Run("update", func(t *testing.T) {
		f := fullPack(t)
		f.env.Exe = "/usr/local/bin/atlana"
		if err := Apply(f.planScope(t, adapter.ScopeProject, everyModule, everyAgent...), now); err != nil {
			t.Fatal(err)
		}
		before := tree(t, f)
		nextVersion(t, f)
		stopAt(t, f.planScope(t, adapter.ScopeProject, everyModule, everyAgent...), "write", hashName("SKILL.md"))
		if p := f.repair(t, nil); len(p.Unapplied) == 0 {
			t.Fatal("want items not applied")
		}
		if got := tree(t, f); got != before {
			t.Fatalf("nothing had been staged, so nothing changes:\n%s", diff(got, before))
		}
	})
	t.Run("uninstall needs none", func(t *testing.T) {
		f := fullPack(t)
		if err := Apply(f.planScope(t, adapter.ScopeProject, everyModule, everyAgent...), now); err != nil {
			t.Fatal(err)
		}
		u, err := PlanUninstall("demo", nil, adapter.ScopeProject, f.env)
		if err != nil {
			t.Fatal(err)
		}
		stopAt(t, u, "remove", "SKILL.md")
		if p := f.planRepair(t, nil); len(p.Needs) != 0 {
			t.Errorf("an uninstall has nothing to fetch: %v", p.Needs)
		}
		f.repair(t, nil)
		if l := f.lock(t); len(l.Entries) != 0 {
			t.Errorf("entries left: %+v", l.Entries)
		}
	})
}

// hashName ends the temp file prefix of a destination with this name.
func hashName(base string) string { return stagePrefix("", base) }

func TestPendingFile(t *testing.T) {
	f := fullPack(t)
	f.env.Getenv = func(k string) string { return map[string]string{"TOKEN": "s3cr3t-value"}[k] }
	secret := "s3cr3t-in-config"
	write(t, filepath.Join(f.env.WorkDir, ".claude", "settings.json"), `{"env": {"KEY": "`+secret+`"}}`)
	stopAt(t, f.planScope(t, adapter.ScopeProject, everyModule, everyAgent...), "rename", "SKILL.md")
	raw := read(t, f.pendingPath())
	for _, no := range []string{secret, "s3cr3t-value", "TOKEN", "npx", "Be nice", f.pack.Dir} {
		if strings.Contains(raw, no) {
			t.Errorf("%q is in the pending file", no)
		}
	}
	if st, _ := os.Stat(f.pendingPath()); st.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Errorf("mode %v", st.Mode())
	}
	lockPath := LockPath(adapter.ScopeProject, f.env)
	p, _, err := loadPending(lockPath, adapter.ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != KindInstall || p.Pack != "demo@0.1.0" || p.LockBase != "" || p.lock().Path != lockPath || len(p.Created) == 0 {
		t.Errorf("unexpected: %+v", p)
	}

	// Anything station didn't write is refused, and nothing is done.
	edit := func(change func(map[string]any)) string {
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		change(m)
		out, _ := json.Marshal(m)
		return string(out)
	}
	outside := filepath.Join(f.env.Home, "x")
	for name, bad := range map[string]string{
		"empty":         "",
		"torn":          raw[:len(raw)/2],
		"trailing":      raw + "{}",
		"unknown field": edit(func(m map[string]any) { m["content"] = "x" }),
		"missing field": edit(func(m map[string]any) { delete(m, "tempDirs") }),
		"version":       edit(func(m map[string]any) { m["version"] = 2 }),
		"scope":         edit(func(m map[string]any) { m["scope"] = "user" }),
		"hash":          edit(func(m map[string]any) { m["actions"].([]any)[0].(map[string]any)["after"] = "zz" }),
		"outside":       edit(func(m map[string]any) { m["actions"].([]any)[0].(map[string]any)["path"] = outside }),
		"outside temps": edit(func(m map[string]any) { m["tempDirs"] = []any{f.env.Home} }),
		"dots": edit(func(m map[string]any) {
			m["actions"].([]any)[0].(map[string]any)["path"] = f.env.WorkDir + "/../x"
		}),
		"another lock": edit(func(m map[string]any) {
			acts := m["actions"].([]any)
			acts[len(acts)-1].(map[string]any)["path"] = outside
		}),
	} {
		write(t, f.pendingPath(), bad)
		before := snapshot(t, f.env.WorkDir)
		if _, err := PlanRepair(RepairRequest{Scope: adapter.ScopeProject, Env: f.env, Now: now}); !errors.Is(err, ErrCorruptPending) {
			t.Errorf("%s: %v", name, err)
		}
		if snapshot(t, f.env.WorkDir) != before {
			t.Errorf("%s: something was written", name)
		}
	}
}

func TestRepairCorruptLock(t *testing.T) {
	for name, content := range map[string]string{"corrupt": `{"version": 1, "entr`, "zero-length": "", "zeros": strings.Repeat("\x00", 64)} {
		for _, backup := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/backup %v", name, backup), func(t *testing.T) {
				f := setupShared(t)
				f.apply(t, manifest.ModuleSkills, "claude")
				f.apply(t, manifest.ModuleAgents, "claude")
				path := LockPath(adapter.ScopeProject, f.env)
				good := read(t, lockfile.BackupPath(path))
				if !backup {
					write(t, lockfile.BackupPath(path), content) // not usable either
				}
				write(t, path, content)

				_, err := PlanInstall(InstallRequest{Pack: f.pack, Agents: agents(t, "claude"), Scope: adapter.ScopeProject, Env: f.env})
				_, uerr := PlanUninstall("demo", nil, adapter.ScopeProject, f.env)
				for _, err := range []error{err, uerr} {
					if !errors.Is(err, lockfile.ErrCorrupt) || !strings.Contains(err.Error(), "station repair --scope project") {
						t.Errorf("want ErrCorrupt and a hint: %v", err)
					}
				}
				entries, err := Status(f.env)
				if err != nil || (len(entries) > 0) != backup || len(Warnings(f.env)) == 0 {
					t.Errorf("status: %v %v %v", entries, err, Warnings(f.env))
				}

				f.repair(t, nil)
				kept, _ := filepath.Glob(path + ".corrupt-*")
				if backup {
					if read(t, path) != good || read(t, lockfile.BackupPath(path)) != good || len(kept) != 0 {
						t.Error("want the backup restored")
					}
				} else if len(f.lock(t).Entries) != 0 || !slices.Equal(kept, []string{path + ".corrupt-20261124T120000Z"}) || read(t, kept[0]) != content {
					t.Errorf("want an empty lock and the old one kept: %v", kept)
				}
				if f.planRepair(t, nil).NeedsRepair() {
					t.Error("a second repair has something to do")
				}
				if !exists(filepath.Join(f.env.WorkDir, ".claude", "skills", "keep", "SKILL.md")) {
					t.Error("installed files stay")
				}
			})
		}
	}
}

// The lockfile got corrupted too, before or after the change replaced it.
func TestRepairInterruptedChangeWithCorruptLock(t *testing.T) {
	for _, c := range changes(t)[1:] {
		for _, at := range []string{"atlana.lock", ".atlana.lock.pending"} {
			t.Run(c.name+"/"+at, func(t *testing.T) {
				reset := saved(t, c.f)
				defer reset() // the next case starts from the same project
				if err := Apply(c.plan(t), now); err != nil {
					t.Fatal(err)
				}
				final := tree(t, c.f)
				reset()
				op := "rename"
				if at != "atlana.lock" {
					op = "remove"
				}
				stopAt(t, c.plan(t), op, at)
				write(t, LockPath(adapter.ScopeProject, c.f.env), "{")
				c.f.repair(t, nil)
				if got := tree(t, c.f); at == "atlana.lock" && got != final {
					t.Fatalf("wrong repair:\n%s", diff(got, final))
				}
				// Once the staged lockfile is gone, only the backup is left:
				// it keeps the other pack's items and the new hashes.
				for _, e := range c.f.lock(t).Entries {
					for _, file := range e.Files {
						if sum, _ := hashFile(file.Path); sum != file.SHA256 {
							t.Errorf("%s: %s isn't what the lock says", e.Key(), file.Path)
						}
					}
				}
			})
		}
	}
}

// Only this scope's own temp files are swept.
func TestRepairSweepsOnlyItsTempFiles(t *testing.T) {
	f := setupShared(t)
	stopAt(t, f.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleSkills}, "claude"), "rename", "SKILL.md")
	dir := filepath.Join(f.env.WorkDir, ".claude", "skills", "keep")
	others := []string{
		filepath.Join(dir, ".atlana-build.json"),
		filepath.Join(dir, durable.TempPrefix+"00000000-x"),                                                 // another scope
		filepath.Join(f.env.WorkDir, ".claude", filepath.Base(lockfile.TempPrefix(f.env.WorkDir))+"nested"), // not in tempDirs
	}
	for _, o := range others {
		write(t, o, "x")
	}
	f.repair(t, nil)
	for _, o := range others {
		if !exists(o) {
			t.Errorf("%s is gone", o)
		}
		os.Remove(o)
	}
	if s := snapshot(t, f.env.WorkDir); strings.Contains(s, durable.TempPrefix) {
		t.Errorf("temp files left:\n%s", s)
	}
}

// A pack file that changes while it's copied stops the run before any write.
func TestSourceChangedWhilePreparingLeavesNothing(t *testing.T) {
	f := setupShared(t)
	p := f.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleSkills}, "claude")
	before := snapshot(t, f.env.WorkDir)
	n := 0
	durable.Step = func(op, path string) error {
		if op == "write" && strings.Contains(path, filepath.Join("skills", "drop")) {
			n++
			write(t, filepath.Join(f.pack.Dir, "skills", "drop", "SKILL.md"), "changed")
		}
		return noSync(op, path)
	}
	defer func() { durable.Step = noSync }()
	if err := Apply(p, now); !errors.Is(err, ErrSourceChanged) || n != 1 {
		t.Fatalf("want ErrSourceChanged: %v (%d)", err, n)
	}
	if after := snapshot(t, f.env.WorkDir); after != before {
		t.Errorf("left behind:\n%s", after)
	}
}

// Files, configs, removals, lock: in this order, synced once per phase.
func TestCommitOrder(t *testing.T) {
	for _, c := range changes(t) {
		var ops []string
		durable.Step = func(op, path string) error {
			ops = append(ops, op+" "+filepath.Base(path))
			return noSync(op, path)
		}
		err := Apply(c.plan(t), now)
		durable.Step = noSync
		if err != nil {
			t.Fatal(err)
		}
		pending, firstRename := slices.Index(ops, "rename .atlana.lock.pending"), slices.IndexFunc(ops, func(s string) bool {
			return strings.HasPrefix(s, "rename ") && !strings.Contains(s, ".atlana.lock.")
		})
		lock, unlink := slices.Index(ops, "rename atlana.lock"), slices.Index(ops, "remove .atlana.lock.pending")
		if pending < 0 || firstRename < pending || lock < firstRename || unlink < lock {
			t.Errorf("%s: pending %d, first rename %d, lock %d, pending removed %d", c.name, pending, firstRename, lock, unlink)
		}
		for i, op := range ops[lock:] {
			if i > 0 && strings.HasPrefix(op, "rename ") {
				t.Errorf("%s: %s after the lock", c.name, op)
			}
		}
	}
}

// A cloned project may carry a pending file and links: following them, a repair
// would write outside the project.
func TestRepairDoesNotLeaveTheProjectThroughALink(t *testing.T) {
	f := setupShared(t)
	stopAt(t, f.planScope(t, adapter.ScopeProject, []manifest.Module{manifest.ModuleSkills}, "claude"), "rename", "SKILL.md")
	claude, outside := filepath.Join(f.env.WorkDir, ".claude"), filepath.Join(t.TempDir(), "claude")
	if err := os.Rename(claude, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, claude); err != nil {
		t.Skip(err)
	}
	before, project := snapshot(t, outside), snapshot(t, f.env.WorkDir)
	_, err := PlanRepair(RepairRequest{Scope: adapter.ScopeProject, Env: f.env, Now: now})
	if !errors.Is(err, ErrCorruptPending) || !strings.Contains(err.Error(), "outside the project") {
		t.Errorf("want a refusal: %v", err)
	}
	if snapshot(t, outside) != before || snapshot(t, f.env.WorkDir) != project {
		t.Error("something was written")
	}

	// A link that stays inside is fine.
	inside := filepath.Join(f.env.WorkDir, "dotclaude")
	if err := errors.Join(os.Remove(claude), os.Rename(outside, inside), os.Symlink(inside, claude)); err != nil {
		t.Fatal(err)
	}
	if p := f.repair(t, nil); len(p.Kept)+len(p.Unapplied) != 0 {
		t.Errorf("%v %v", p.Kept, p.Unapplied)
	}
}

// An edit made while the new content is being staged stops the run too.
func TestEditWhilePreparingIsKept(t *testing.T) {
	f := setupShared(t)
	mods := []manifest.Module{manifest.ModuleSkills, manifest.ModuleMCP}
	if err := Apply(f.planScope(t, adapter.ScopeProject, mods, "claude"), now); err != nil {
		t.Fatal(err)
	}
	changeItem(t, f, "v2")
	skill := filepath.Join(f.env.WorkDir, ".claude", "skills", "drop", "SKILL.md")
	for _, path := range []string{skill, filepath.Join(f.env.WorkDir, ".mcp.json"), LockPath(adapter.ScopeProject, f.env)} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			reset := saved(t, f)
			defer reset()
			p := f.planScope(t, adapter.ScopeProject, mods, "claude")
			mine := read(t, path) + "\n"
			edited := ""
			durable.Step = func(op, at string) error {
				// The last file staged is the config, so everything was checked by then.
				if op == "write" && edited == "" && strings.Contains(at, hashName(".mcp.json")) {
					write(t, path, mine)
					edited = snapshot(t, f.env.WorkDir)
				}
				return noSync(op, at)
			}
			defer func() { durable.Step = noSync }()
			err := Apply(p, now)
			if edited == "" {
				t.Fatal("never got to stage the config")
			}
			if !errors.Is(err, ErrStale) && !errors.Is(err, ErrStaleLock) {
				t.Errorf("want a stale plan: %v", err)
			}
			if read(t, path) != mine {
				t.Error("the edit is gone")
			}
			if s := snapshot(t, f.env.WorkDir); strings.Contains(s, durable.TempPrefix) || exists(f.pendingPath()) {
				t.Errorf("left behind:\n%s", s)
			}
		})
	}
}
