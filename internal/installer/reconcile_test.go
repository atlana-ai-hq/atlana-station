package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/adapter"
	"github.com/atlana-ai-hq/atlana-station/internal/lockfile"
	"github.com/atlana-ai-hq/atlana-station/internal/manifest"
)

func (f fixture) uninstall(t *testing.T, ids ...string) *Plan {
	t.Helper()
	before := snapshot(t, f.env.WorkDir)
	p, err := PlanUninstall(f.pack.Name, ids, adapter.ScopeProject, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot(t, f.env.WorkDir) != before {
		t.Fatal("PlanUninstall wrote something")
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	return p
}

// update installs every module the pack declares, as a plain `install` does.
func (f fixture) update(t *testing.T, ids ...string) *Plan {
	t.Helper()
	before := snapshot(t, f.env.WorkDir)
	p := f.planScope(t, adapter.ScopeProject, nil, ids...)
	if len(p.Conflicts) != 0 {
		t.Fatal(p.Conflicts)
	}
	if snapshot(t, f.env.WorkDir) != before {
		t.Fatal("PlanInstall wrote something")
	}
	if err := Apply(p, now); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f fixture) lock(t *testing.T) *lockfile.Lock {
	t.Helper()
	l, err := lockfile.Load(LockPath(adapter.ScopeProject, f.env))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// setHash makes the pack's entry record sum for an item, as an old lock may do.
func (f fixture) setHash(t *testing.T, agent string, mod manifest.Module, path, key, sum string) {
	t.Helper()
	l := f.lock(t)
	e, _ := l.Find(f.pack.Name, agent, string(mod))
	for i := range e.Files {
		if key == "" && e.Files[i].Path == path {
			e.Files[i].SHA256 = sum
		}
	}
	for i := range e.Keys {
		if key != "" && e.Keys[i].Path == path && e.Keys[i].Name == key {
			e.Keys[i].SHA256 = sum
		}
	}
	l.Put(e)
	if err := l.Save(LockPath(adapter.ScopeProject, f.env)); err != nil {
		t.Fatal(err)
	}
}

func recorded(e lockfile.Entry, path, key string) string {
	for _, f := range e.Files {
		if key == "" && f.Path == path {
			return f.SHA256
		}
	}
	for _, k := range e.Keys {
		if key != "" && k.Path == path && k.Name == key {
			return k.SHA256
		}
	}
	return ""
}

func hasNote(p *Plan, want string) bool { return strings.Contains(strings.Join(p.Notes, "\n"), want) }

// changeItem is the pack's next version, with another content for "drop".
func changeItem(t *testing.T, f fixture, v string) {
	t.Helper()
	write(t, filepath.Join(f.pack.Dir, "skills", "drop", "SKILL.md"), "---\nname: drop\ndescription: "+v+"\n---\n")
	write(t, filepath.Join(f.pack.Dir, "agents", "drop.md"), "---\nname: drop\ndescription: "+v+"\ntools: [read]\n---\n\nBody.\n")
	write(t, filepath.Join(f.pack.Dir, "commands", "drop.md"), "---\ndescription: "+v+"\n---\n\nBody.\n")
	write(t, filepath.Join(f.pack.Dir, "mcp.json"), `{"mcpServers": {"keep": {"command": "a"}, "drop": {"command": "`+v+`"}}}`)
}

type sharedItem struct {
	name, agent string
	mod         manifest.Module
	path, key   string
}

func (i sharedItem) in(f fixture) string {
	return filepath.Join(f.env.WorkDir, filepath.FromSlash(i.path))
}

// edit changes the item by hand from content v.
func (i sharedItem) edit(t *testing.T, f fixture, v string) string {
	t.Helper()
	path := i.in(f)
	old := read(t, path)
	s := strings.Replace(old, v, "mine", 1)
	if s == old {
		t.Fatalf("%s isn't in:\n%s", v, old)
	}
	write(t, path, s)
	return s
}

func (i sharedItem) present(t *testing.T, f fixture) bool {
	t.Helper()
	if !exists(i.in(f)) {
		return false
	}
	return i.key == "" || strings.Contains(read(t, i.in(f)), i.key)
}

var sharedItems = []sharedItem{
	{"skill", "claude", manifest.ModuleSkills, ".claude/skills/drop/SKILL.md", ""},
	{"subagent", "claude", manifest.ModuleAgents, ".claude/agents/drop.md", ""},
	{"command", "claude", manifest.ModuleCommands, ".claude/commands/drop.md", ""},
	{"mcp json", "claude", manifest.ModuleMCP, ".mcp.json", "drop"},
	{"mcp toml", "codex", manifest.ModuleMCP, ".codex/config.toml", "drop"},
}

// Bug 1: entries removed by the same uninstall don't keep a shared file alive.
func TestUninstallFileSharedByTwoAgents(t *testing.T) {
	ids := []string{"codex", "antigravity"}
	item := sharedItem{mod: manifest.ModuleSkills, path: ".agents/skills/drop/SKILL.md"}

	t.Run("both agents", func(t *testing.T) {
		for _, named := range [][]string{nil, ids} {
			f := setupShared(t)
			f.apply(t, item.mod, ids...)
			p := f.uninstall(t, named...)
			if exists(filepath.Join(f.env.WorkDir, ".agents", "skills", "drop")) || hasNote(p, "also used by") {
				t.Fatalf("the files should be gone: %v", p.Notes)
			}
			if l := f.lock(t); len(l.Entries) != 0 {
				t.Fatalf("entries left: %+v", l.Entries)
			}
		}
	})
	t.Run("one agent", func(t *testing.T) {
		f := setupShared(t)
		f.apply(t, item.mod, ids...)
		if p := f.uninstall(t, "codex"); !exists(item.in(f)) || !hasNote(p, "is also used by pack demo (antigravity); kept") {
			t.Fatalf("antigravity still uses it: %v", p.Notes)
		}
		f.uninstall(t, "antigravity")
		if exists(item.in(f)) {
			t.Fatal("the last owner left")
		}
	})
	t.Run("another pack", func(t *testing.T) {
		a, b := installShared(t, setupShared, item.mod, ids...)
		if p := a.uninstall(t); !exists(item.in(a)) || hasNote(p, "pack demo") || !hasNote(p, "pack other (") {
			t.Fatalf("only the other pack is an owner: %v", p.Notes)
		}
		b.uninstall(t)
		if exists(item.in(a)) {
			t.Fatal("the last owners left")
		}
	})
	t.Run("edited", func(t *testing.T) {
		f := setupShared(t)
		f.apply(t, item.mod, ids...)
		write(t, item.in(f), "mine")
		if p := f.uninstall(t); read(t, item.in(f)) != "mine" || !hasNote(p, "was edited after the install; kept") {
			t.Fatalf("the edit must stay: %v", p.Notes)
		}
	})
}

// Bug 2: a pack that updates a shared item updates the hash of every owner.
func TestUpdateReconcilesSharedHashes(t *testing.T) {
	for _, item := range sharedItems {
		for _, how := range []string{"update", "uninstall"} {
			t.Run(item.name+"/"+how, func(t *testing.T) {
				leave := func(f fixture) *Plan {
					if how == "uninstall" {
						return f.uninstall(t)
					}
					dropItem(f)
					return f.apply(t, item.mod, item.agent)
				}
				a, b := installShared(t, setupShared, item.mod, item.agent)
				path := item.in(a)
				changeItem(t, a, "v2")
				a.apply(t, item.mod, item.agent)
				want := recorded(a.entry(t, item.agent, item.mod), path, item.key)
				if got := recorded(b.entry(t, item.agent, item.mod), path, item.key); got != want {
					t.Errorf("the other pack's hash is stale: %s, want %s", got, want)
				}
				leave(a)
				if !item.present(t, a) {
					t.Fatal("the other pack still owns the item")
				}
				if p := leave(b); item.present(t, a) || hasNote(p, "edited") {
					t.Fatalf("the item should be gone with its last owner: %v", p.Notes)
				}
			})
			t.Run(item.name+"/"+how+"/edited", func(t *testing.T) {
				a, b := installShared(t, setupShared, item.mod, item.agent)
				changeItem(t, a, "v2")
				a.apply(t, item.mod, item.agent)
				edited := item.edit(t, a, "v2")
				if p := a.planScope(t, adapter.ScopeProject, []manifest.Module{item.mod}, item.agent); len(p.Conflicts) != 1 {
					t.Errorf("an update over the edit should conflict: %+v", p.Actions)
				}
				for _, f := range []fixture{a, b} {
					var p *Plan
					if how == "uninstall" {
						p = f.uninstall(t)
					} else {
						dropItem(f)
						p = f.apply(t, item.mod, item.agent)
					}
					if !hasNote(p, "edited") {
						t.Errorf("want a note about the edit: %v", p.Notes)
					}
				}
				if item.key == "" && read(t, item.in(a)) != edited || !strings.Contains(read(t, item.in(a)), "mine") {
					t.Fatalf("the edit was lost:\n%s", read(t, item.in(a)))
				}
			})
		}
	}
}

// Two agents of one pack share the file too: updating one refreshes the other.
func TestUpdateOfOneAgentReconcilesTheOther(t *testing.T) {
	f := setupShared(t)
	path := filepath.Join(f.env.WorkDir, ".agents", "skills", "drop", "SKILL.md")
	f.apply(t, manifest.ModuleSkills, "codex", "antigravity")
	changeItem(t, f, "v2")
	f.apply(t, manifest.ModuleSkills, "codex")
	changeItem(t, f, "v3")
	f.apply(t, manifest.ModuleSkills, "antigravity") // no conflict with codex's v2
	dropItem(f)
	f.apply(t, manifest.ModuleSkills, "codex")
	if !exists(path) {
		t.Fatal("antigravity still owns the file")
	}
	f.apply(t, manifest.ModuleSkills, "antigravity")
	if exists(path) {
		t.Fatal("the file should be gone with its last owner")
	}
}

// An edit of a shared item that happens to match a pack's next version is still an edit.
func TestUpdateDoesNotAdoptAnEditOfASharedItem(t *testing.T) {
	for _, item := range sharedItems {
		t.Run(item.name, func(t *testing.T) {
			// What the next version installs, seen in another project.
			next := setupShared(t)
			changeItem(t, next, "v2")
			next.apply(t, item.mod, item.agent)

			a, b := installShared(t, setupShared, item.mod, item.agent)
			edited := read(t, item.in(next))
			write(t, item.in(a), edited)
			changeItem(t, a, "v2")
			if p := a.apply(t, item.mod, item.agent); ops(p)[OpUpdate]+ops(p)[OpCreate] != 0 {
				t.Fatalf("nothing to write: %+v", p.Actions)
			}
			for _, f := range []fixture{a, b} {
				dropItem(f)
				f.apply(t, item.mod, item.agent)
			}
			if !item.present(t, a) {
				t.Fatal("the user's edit was deleted")
			}
		})
	}
}

// The matcher of a shared dispatcher follows the hooks of every pack, so any
// install may rewrite an item other packs own.
func TestHookDispatcherHashIsReconciled(t *testing.T) {
	install := func(t *testing.T) (a, b fixture, settings string) {
		a, b = setupAgentsHooks(t), setupAgentsHooks(t)
		b.env = a.env
		b.pack.Name = "other"
		hook := filepath.Join(b.pack.Dir, "hooks", "guard", "hook.yaml")
		write(t, hook, strings.Replace(read(t, hook), "[edit, write]", "[shell]", 1))
		settings = filepath.Join(a.env.WorkDir, ".agents", "hooks.json")
		a.apply(t, manifest.ModuleHooks, "antigravity")
		before := read(t, settings)
		b.apply(t, manifest.ModuleHooks, "antigravity")
		if read(t, settings) == before {
			t.Fatal("the fixture should change the matcher")
		}
		return a, b, settings
	}
	t.Run("unedited", func(t *testing.T) {
		a, b, settings := install(t)
		b.uninstall(t)
		if !strings.Contains(read(t, settings), "--event pre_tool") {
			t.Fatal("demo still uses the dispatcher")
		}
		if p := a.uninstall(t); exists(settings) || hasNote(p, "edited") {
			t.Fatalf("the dispatcher has no owner left: %v", p.Notes)
		}
	})
	t.Run("edited", func(t *testing.T) {
		a, b, settings := install(t)
		write(t, settings, strings.Replace(read(t, settings), `"matcher": "`, `"matcher": "Mine|`, 1))
		for _, f := range []fixture{b, a} {
			f.pack.Modules.Hooks = []string{"bye"} // guard was the only pre_tool hook
			if p := f.apply(t, manifest.ModuleHooks, "antigravity"); !hasNote(p, "left the pack but was edited; kept") {
				t.Errorf("want a note: %v", p.Notes)
			}
		}
		if !strings.Contains(read(t, settings), "Mine|") {
			t.Fatal("the edit was lost")
		}
	})
}

// A lock written before the fix may hold a stale hash for one of the owners.
func TestOldLockWithStaleHash(t *testing.T) {
	stale := strings.Repeat("0", 64)
	for _, item := range sharedItems {
		t.Run(item.name+"/not provable", func(t *testing.T) {
			f := setupShared(t)
			f.apply(t, item.mod, item.agent)
			f.setHash(t, item.agent, item.mod, item.in(f), item.key, stale)
			dropItem(f)
			if p := f.apply(t, item.mod, item.agent); !item.present(t, f) || !hasNote(p, "left the pack but was edited; kept") {
				t.Fatalf("no entry records this content, so it must stay: %v", p.Notes)
			}
		})
		t.Run(item.name+"/proved by the other owner", func(t *testing.T) {
			a, b := installShared(t, setupShared, item.mod, item.agent)
			b.setHash(t, item.agent, item.mod, item.in(b), item.key, stale)
			dropItem(a)
			a.apply(t, item.mod, item.agent)
			if !item.present(t, a) {
				t.Fatal("the other pack still owns the item")
			}
			dropItem(b)
			if b.apply(t, item.mod, item.agent); item.present(t, b) {
				t.Fatal("demo's entry proved that the content was station's")
			}
		})
		t.Run(item.name+"/update", func(t *testing.T) {
			_, b := installShared(t, setupShared, item.mod, item.agent)
			b.setHash(t, item.agent, item.mod, item.in(b), item.key, stale)
			changeItem(t, b, "v2")
			if b.apply(t, item.mod, item.agent); !strings.Contains(read(t, item.in(b)), "v2") {
				t.Fatal("the item should be updated")
			}
		})
		t.Run(item.name+"/edited", func(t *testing.T) {
			a, b := installShared(t, setupShared, item.mod, item.agent)
			b.setHash(t, item.agent, item.mod, item.in(b), item.key, stale)
			changeItem(t, a, "v2")
			a.apply(t, item.mod, item.agent)
			item.edit(t, a, "v2")
			a.uninstall(t)
			b.uninstall(t)
			if !strings.Contains(read(t, item.in(a)), "mine") {
				t.Fatal("the edit was lost")
			}
		})
	}
	t.Run("two agents uninstalled together", func(t *testing.T) {
		f := setupShared(t)
		path := filepath.Join(f.env.WorkDir, ".agents", "skills", "drop", "SKILL.md")
		f.apply(t, manifest.ModuleSkills, "codex", "antigravity")
		f.setHash(t, "antigravity", manifest.ModuleSkills, path, "", stale)
		if p := f.uninstall(t); exists(path) || hasNote(p, "kept") {
			t.Fatalf("codex's entry proves the content: %v", p.Notes)
		}
	})
}

// emptied is a pack with every module, installed, and its next version with only a skill.
func emptied(t *testing.T) fixture {
	t.Helper()
	f := setupAgentsHooks(t)
	write(t, filepath.Join(f.pack.Dir, "commands", "go.md"), "---\ndescription: d\n---\n\nBody.\n")
	write(t, filepath.Join(f.pack.Dir, "rules", "style.md"), "Be nice.\n")
	f.pack.Modules.Commands = []string{"go"}
	f.pack.Modules.Rules = []string{"rules/style.md"}
	return f
}

func empty(f fixture) {
	f.pack.Modules.Agents, f.pack.Modules.Commands, f.pack.Modules.Rules = nil, nil, nil
	f.pack.Modules.MCP, f.pack.Modules.Hooks = nil, nil
}

// Bug 3: a module the pack no longer declares goes with the update.
func TestUpdateThatEmptiesModules(t *testing.T) {
	for _, id := range []string{"claude", "codex", "cursor", "opencode", "antigravity"} {
		t.Run(id, func(t *testing.T) {
			f := emptied(t)
			mine := filepath.Join(f.env.WorkDir, "mine.txt")
			write(t, mine, "mine")
			f.update(t, id)
			f.apply(t, manifest.ModuleHooks, id)
			old := f.lock(t)
			if len(old.Entries) < 3 {
				t.Fatalf("the fixture should install several modules: %+v", old.Entries)
			}
			empty(f)
			f.update(t, id) // hooks go without --only hooks: nothing runs
			l := f.lock(t)
			if len(l.Entries) != 1 || l.Entries[0].Module != "skills" {
				t.Fatalf("want only the skills entry: %+v", l.Entries)
			}
			for _, e := range old.Entries {
				for _, file := range e.Files {
					if e.Module != "skills" && exists(file.Path) {
						t.Errorf("%s left behind", file.Path)
					}
				}
				for _, k := range e.Keys {
					if exists(k.Path) && strings.Contains(read(t, k.Path), k.Name) {
						t.Errorf("%s left in %s", k.Name, k.Path)
					}
				}
			}
			if !exists(mine) {
				t.Error("the user's file is gone")
			}
			if p := f.update(t, id); p.Changes() != 0 {
				t.Errorf("the second update should change nothing: %+v", p.Actions)
			}
		})
	}
}

func TestUpdateThatEmptiesModulesKeepsSharedAndEdited(t *testing.T) {
	for _, item := range sharedItems {
		if item.mod == manifest.ModuleSkills {
			continue // skills is the module that stays
		}
		clear := func(f fixture) {
			f.pack.Modules.Agents, f.pack.Modules.Commands, f.pack.Modules.MCP = nil, nil, nil
		}
		t.Run(item.name+"/shared", func(t *testing.T) {
			a, b := installShared(t, setupShared, item.mod, item.agent)
			content := read(t, item.in(a))
			clear(a)
			p := a.update(t, item.agent)
			if read(t, item.in(a)) != content || !hasNote(p, "is also used by pack other ("+item.agent+"); kept") {
				t.Errorf("the other pack still owns it: %v", p.Notes)
			}
			if _, ok := a.lock(t).Find("demo", item.agent, string(item.mod)); ok {
				t.Error("the entry should be gone")
			}
			clear(b)
			if b.update(t, item.agent); item.present(t, b) {
				t.Error("the last owner left")
			}
		})
		t.Run(item.name+"/edited", func(t *testing.T) {
			f := setupShared(t)
			changeItem(t, f, "v2")
			f.apply(t, item.mod, item.agent)
			item.edit(t, f, "v2")
			clear(f)
			p := f.update(t, item.agent)
			if !strings.Contains(read(t, item.in(f)), "mine") || !hasNote(p, "left the pack but was edited; kept") {
				t.Errorf("the edit must stay: %v", p.Notes)
			}
			if _, ok := f.lock(t).Find("demo", item.agent, string(item.mod)); ok {
				t.Error("the entry should be gone")
			}
		})
	}
}

// --only limits the cleanup to the modules it names.
func TestEmptiedModuleHonorsOnly(t *testing.T) {
	f := setupShared(t)
	f.update(t, "claude")
	f.pack.Modules.Agents, f.pack.Modules.Commands = nil, nil
	f.apply(t, manifest.ModuleAgents, "claude")
	if exists(filepath.Join(f.env.WorkDir, ".claude", "agents", "drop.md")) {
		t.Error("agents was asked for")
	}
	if !exists(filepath.Join(f.env.WorkDir, ".claude", "commands", "drop.md")) {
		t.Error("commands wasn't asked for")
	}
}

// A config atlana created goes with its last item, unless the user added something.
func TestUpdateThatEmptiesACreatedConfig(t *testing.T) {
	for _, mine := range []bool{false, true} {
		f := setupShared(t)
		f.update(t, "claude")
		cfg := filepath.Join(f.env.WorkDir, ".mcp.json")
		if mine {
			write(t, cfg, strings.Replace(read(t, cfg), "{", `{"theme": "dark",`, 1))
		}
		f.pack.Modules.MCP = nil
		f.update(t, "claude")
		if exists(cfg) != mine {
			t.Errorf("user content %v: config exists %v", mine, exists(cfg))
		}
		if mine && !strings.Contains(read(t, cfg), "dark") {
			t.Error("the user's setting was lost")
		}
		if l := f.lock(t); !mine && len(l.Created) != 0 {
			t.Errorf("created: %v", l.Created)
		}
	}
}

// An Antigravity command is a skill folder, so it can become a skill with the same file.
func TestEmptiedModuleKeepsAFileAnotherModuleNowHas(t *testing.T) {
	f := setupShared(t)
	f.apply(t, manifest.ModuleCommands, "antigravity")
	e := f.entry(t, "antigravity", manifest.ModuleCommands)
	var path string
	for _, file := range e.Files {
		if strings.Contains(file.Path, "drop") {
			path = file.Path
		}
	}
	write(t, filepath.Join(f.pack.Dir, "skills", "drop", "SKILL.md"), read(t, path))
	f.pack.Modules.Commands = nil
	f.pack.Modules.Skills = []string{"drop"}
	f.update(t, "antigravity")
	if _, err := os.Stat(path); err != nil || !owns(f.entry(t, "antigravity", manifest.ModuleSkills), path, "") {
		t.Fatalf("the skill needs the file: %v", err)
	}
}
