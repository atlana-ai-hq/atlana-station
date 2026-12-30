package installer

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

// installShared installs the packs demo and other, built by the same setup, in
// the same environment, so each owns the same items.
func installShared(t *testing.T, build func(*testing.T) fixture, mod manifest.Module, ids ...string) (a, b fixture) {
	t.Helper()
	a, b = build(t), build(t)
	b.env = a.env
	b.pack.Name = "other"
	for _, f := range []fixture{a, b} {
		f.apply(t, mod, ids...)
	}
	return a, b
}

func (f fixture) apply(t *testing.T, mod manifest.Module, ids ...string) *Plan {
	t.Helper()
	p := f.planScope(t, adapter.ScopeProject, []manifest.Module{mod}, ids...)
	if len(p.Conflicts) != 0 {
		t.Fatal(p.Conflicts)
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f fixture) entry(t *testing.T, agent string, mod manifest.Module) lockfile.Entry {
	t.Helper()
	lock, err := lockfile.Load(LockPath(adapter.ScopeProject, f.env))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Find(f.pack.Name, agent, string(mod))
	return e
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func owns(e lockfile.Entry, path, key string) bool {
	for _, f := range e.Files {
		if key == "" && f.Path == path {
			return true
		}
	}
	for _, k := range e.Keys {
		if key != "" && k.Path == path && k.Name == key {
			return true
		}
	}
	return false
}

// Each module has the item "keep", which stays, and "drop", which leaves the pack.
func setupShared(t *testing.T) fixture {
	t.Helper()
	f := setup(t, "keep", "drop")
	for _, n := range []string{"keep", "drop"} {
		write(t, filepath.Join(f.pack.Dir, "agents", n+".md"), "---\nname: "+n+"\ndescription: d\ntools: [read]\n---\n\nBody.\n")
		write(t, filepath.Join(f.pack.Dir, "commands", n+".md"), "---\ndescription: d\n---\n\nBody.\n")
	}
	write(t, filepath.Join(f.pack.Dir, "mcp.json"), `{"mcpServers": {"keep": {"command": "a"}, "drop": {"command": "b"}}}`)
	both := func() []string { return []string{"keep", "drop"} }
	f.pack.Modules.Agents, f.pack.Modules.Commands, f.pack.Modules.MCP = both(), both(), both()
	return f
}

// dropItem is the pack's next version, without the item "drop".
func dropItem(f fixture) {
	keep := []string{"keep"}
	f.pack.Modules.Skills, f.pack.Modules.Agents, f.pack.Modules.Commands, f.pack.Modules.MCP = keep, keep, keep, keep
}

func TestUpdateKeepsItemsAnotherPackOwns(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mod   manifest.Module
		agent string
		path  string
		key   string
	}{
		{"skill", manifest.ModuleSkills, "claude", ".claude/skills/drop/SKILL.md", ""},
		{"subagent", manifest.ModuleAgents, "claude", ".claude/agents/drop.md", ""},
		{"command", manifest.ModuleCommands, "claude", ".claude/commands/drop.md", ""},
		{"mcp json", manifest.ModuleMCP, "claude", ".mcp.json", "drop"},
		{"mcp toml", manifest.ModuleMCP, "codex", ".codex/config.toml", "drop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := installShared(t, setupShared, tc.mod, tc.agent)
			path := filepath.Join(a.env.WorkDir, filepath.FromSlash(tc.path))
			content, other := read(t, path), b.entry(t, tc.agent, tc.mod)
			if !owns(other, path, tc.key) || !owns(a.entry(t, tc.agent, tc.mod), path, tc.key) {
				t.Fatal("both packs should own the item")
			}

			dropItem(a)
			p := a.apply(t, tc.mod, tc.agent)
			if !exists(path) || read(t, path) != content {
				t.Fatal("the item the other pack owns must stay as it was")
			}
			if ops(p)[OpRemove] != 0 {
				t.Errorf("nothing should be removed: %+v", p.Actions)
			}
			if notes := strings.Join(p.Notes, "\n"); strings.Count(notes, "is also used by pack other ("+tc.agent+"); kept") != 1 {
				t.Errorf("want the note once: %q", notes)
			}
			if got := b.entry(t, tc.agent, tc.mod); !reflect.DeepEqual(got, other) {
				t.Errorf("the other pack's entry changed:\n%+v\n%+v", got, other)
			}
			if e := a.entry(t, tc.agent, tc.mod); owns(e, path, tc.key) || len(e.Files)+len(e.Keys) == 0 {
				t.Errorf("the updated pack should own only what it still has: %+v", e)
			}

			// The last owner drops it: now it goes.
			dropItem(b)
			if p := b.apply(t, tc.mod, tc.agent); ops(p)[OpRemove] != 1 {
				t.Fatalf("want 1 removal: %+v %v", p.Actions, p.Notes)
			}
			if tc.key == "" && exists(path) {
				t.Error("the file should be gone with its last owner")
			}
			if tc.key != "" && (strings.Contains(read(t, path), tc.key) || !strings.Contains(read(t, path), "keep")) {
				t.Errorf("only %s should be gone:\n%s", tc.key, read(t, path))
			}
		})
	}
}

// A dropped item nobody else owns goes, even next to a shared one.
func TestUpdateRemovesUnsharedItems(t *testing.T) {
	for _, mod := range []manifest.Module{manifest.ModuleSkills, manifest.ModuleMCP} {
		t.Run(string(mod), func(t *testing.T) {
			a, b := setupShared(t), setupShared(t)
			b.env = a.env
			b.pack.Name = "other"
			dropItem(b)
			a.apply(t, mod, "claude")
			b.apply(t, mod, "claude")
			dropItem(a)
			if p := a.apply(t, mod, "claude"); ops(p)[OpRemove] == 0 {
				t.Fatalf("want drop removed: %+v %v", p.Actions, p.Notes)
			}
			if exists(filepath.Join(a.env.WorkDir, ".claude", "skills", "drop")) {
				t.Error("the unshared skill should be gone")
			}
			if cfg := filepath.Join(a.env.WorkDir, ".mcp.json"); exists(cfg) && strings.Contains(read(t, cfg), "drop") {
				t.Error("the unshared server should be gone")
			}
		})
	}
}

// Codex and Antigravity read the same .agents/skills in a project.
func TestUpdateOfFileSharedByTwoAgents(t *testing.T) {
	ids := []string{"codex", "antigravity"}
	skill := func(f fixture) string {
		return filepath.Join(f.env.WorkDir, ".agents", "skills", "drop", "SKILL.md")
	}

	// Both entries drop the file in the same plan: neither keeps it alive.
	f := setupShared(t)
	f.apply(t, manifest.ModuleSkills, ids...)
	if !owns(f.entry(t, "codex", manifest.ModuleSkills), skill(f), "") || !owns(f.entry(t, "antigravity", manifest.ModuleSkills), skill(f), "") {
		t.Fatal("both agents should own the file")
	}
	dropItem(f)
	if p := f.apply(t, manifest.ModuleSkills, ids...); exists(skill(f)) || strings.Contains(strings.Join(p.Notes, "\n"), "also used by") {
		t.Fatalf("the file should be gone: %v", p.Notes)
	}

	// With another pack, it stays until that one drops it too.
	a, b := installShared(t, setupShared, manifest.ModuleSkills, ids...)
	dropItem(a)
	a.apply(t, manifest.ModuleSkills, ids...)
	if !exists(skill(a)) {
		t.Fatal("the other pack still owns the file")
	}
	dropItem(b)
	b.apply(t, manifest.ModuleSkills, ids...)
	if exists(skill(a)) {
		t.Fatal("the file should be gone with its last owners")
	}

	// Updating only one agent keeps the file for the other.
	g := setupShared(t)
	g.apply(t, manifest.ModuleSkills, ids...)
	dropItem(g)
	g.apply(t, manifest.ModuleSkills, "codex")
	if !exists(skill(g)) || !owns(g.entry(t, "antigravity", manifest.ModuleSkills), skill(g), "") {
		t.Fatal("antigravity still owns the file")
	}
}

func TestUpdateKeepsHookDispatcherAnotherPackOwns(t *testing.T) {
	a, b := installShared(t, setupAgentsHooks, manifest.ModuleHooks, "claude")
	settings := filepath.Join(a.env.WorkDir, ".claude", "settings.json")
	script := func(pack string) string {
		return filepath.Join(a.env.WorkDir, ".atlana", "hooks", "claude", pack, "bye", "run.sh")
	}
	content, other := read(t, settings), b.entry(t, "claude", manifest.ModuleHooks)

	a.pack.Modules.Hooks = []string{"guard"} // bye was the only stop hook
	a.apply(t, manifest.ModuleHooks, "claude")
	if got := read(t, settings); got != content {
		t.Fatalf("the other pack still uses the dispatcher:\n%s", got)
	}
	if exists(script("demo")) || !exists(script("other")) {
		t.Error("only the updated pack's script should go")
	}
	if got := b.entry(t, "claude", manifest.ModuleHooks); !reflect.DeepEqual(got, other) {
		t.Errorf("the other pack's entry changed:\n%+v\n%+v", got, other)
	}
	if owns(a.entry(t, "claude", manifest.ModuleHooks), settings, "Stop") {
		t.Error("the updated pack shouldn't own Stop anymore")
	}

	b.pack.Modules.Hooks = []string{"guard"}
	b.apply(t, manifest.ModuleHooks, "claude")
	if got := read(t, settings); strings.Contains(got, "--event stop") || !strings.Contains(got, "--event pre_tool") {
		t.Errorf("only the stop dispatcher should be gone:\n%s", got)
	}
}

func TestUninstallKeepsItemsAnotherPackOwns(t *testing.T) {
	for _, mod := range []manifest.Module{manifest.ModuleSkills, manifest.ModuleMCP} {
		t.Run(string(mod), func(t *testing.T) {
			a, b := installShared(t, setupShared, mod, "claude")
			path := filepath.Join(a.env.WorkDir, ".claude", "skills", "drop", "SKILL.md")
			if mod == manifest.ModuleMCP {
				path = filepath.Join(a.env.WorkDir, ".mcp.json")
			}
			content, other := read(t, path), b.entry(t, "claude", mod)
			for _, pack := range []string{"demo", "other"} {
				u, err := PlanUninstall(pack, nil, adapter.ScopeProject, a.env)
				if err != nil {
					t.Fatal(err)
				}
				if err := Apply(u, now); err != nil {
					t.Fatal(err)
				}
				if pack == "other" {
					break
				}
				if ops(u)[OpRemove] != 0 || !strings.Contains(strings.Join(u.Notes, "\n"), "is also used by pack other (claude); kept") {
					t.Errorf("want only notes: %+v %v", u.Actions, u.Notes)
				}
				if read(t, path) != content || !reflect.DeepEqual(b.entry(t, "claude", mod), other) {
					t.Error("the other pack's item and entry must stay as they were")
				}
			}
			if exists(path) {
				t.Error("the last uninstall should remove it")
			}
		})
	}
}
